package codecheck

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"vernier/internal/agentcli/deskclient"
	"vernier/internal/agentcli/hooks"
	"vernier/internal/eval"
)

const (
	evalOutcomeSource      = "evaluate"
	evalOutcomeMaxPayload  = 128 << 10
	evalOutcomeMaxExcerpt  = 2048
	EvalOutcomeSyncTimeout = 5 * time.Second
)

type evalOutcomeWireCheck struct {
	CheckKey      string             `json:"check_key"`
	Passed        bool               `json:"passed"`
	ExitCode      int                `json:"exit_code"`
	DurationMS    int64              `json:"duration_ms"`
	EvidenceRef   string             `json:"evidence_ref"`
	OutputExcerpt string             `json:"output_excerpt,omitempty"`
	Command       string             `json:"command,omitempty"`
	Facts         *eval.TestRunFacts `json:"facts,omitempty"`
}

// recordEvalReportOutcome persists a verified isolated evaluation outcome to vrn-desk
// when evaluate runs on the active worktree HEAD of a bound work_run.
func RecordEvalReportOutcome(c deskclient.Client, ctx context.Context, dir string, report eval.Report) bool {
	if !report.Passed || report.DirtyAfterEval || len(report.Checks) == 0 {
		return false
	}
	evidenceRef := formatEvalEvidenceRef(report.EvidenceSHA256)
	if evidenceRef == "" {
		return false
	}
	checks := make([]evalOutcomeWireCheck, 0, len(report.Checks))
	for i, item := range report.Checks {
		obs := eval.ObserveCheck(item)
		checks = append(checks, evalOutcomeWireCheck{
			CheckKey:      fmt.Sprintf("eval-%d", i+1),
			Passed:        item.Passed,
			ExitCode:      item.ExitCode,
			DurationMS:    max(item.DurationMS, 0),
			EvidenceRef:   evidenceRef,
			OutputExcerpt: trimEvalExcerpt(item.Output, evalOutcomeMaxExcerpt),
			Command:       obs.Command,
			Facts:         obs.FactsV1,
		})
	}
	return postEvalOutcomeForActiveRun(c, ctx, dir, report.CommitSHA, report.TreeSHA, checks)
}

// recordRegressionReportOutcome persists a verified regression evaluation outcome to vrn-desk
// when regression evaluation passes on the active worktree HEAD of a bound work_run.
func RecordRegressionReportOutcome(c deskclient.Client, ctx context.Context, dir string, report eval.RegressionReport) bool {
	if !report.Passed || report.Verdict != eval.VerdictConfirmed || report.HeadRun.DirtyAfterEval || report.BaseRun.DirtyAfterEval {
		return false
	}
	evidenceRef := formatEvalEvidenceRef(report.EvidenceSHA256)
	if evidenceRef == "" {
		return false
	}
	checks := []evalOutcomeWireCheck{{
		CheckKey:      "eval-regression",
		Passed:        true,
		ExitCode:      0,
		DurationMS:    max(report.HeadRun.DurationMS, 0),
		EvidenceRef:   evidenceRef,
		OutputExcerpt: trimEvalExcerpt(report.HeadRun.Output, evalOutcomeMaxExcerpt),
		Command:       strings.TrimSpace(report.HeadRun.Command),
		Facts:         regressionRunFacts(report),
	}}
	return postEvalOutcomeForActiveRun(c, ctx, dir, report.Head.CommitSHA, report.Head.TreeSHA, checks)
}

func regressionRunFacts(report eval.RegressionReport) *eval.TestRunFacts {
	var pkgs []string
	if pkg := strings.TrimSpace(report.Package); pkg != "" {
		pkgs = []string{pkg}
	} else if len(report.TestFiles) > 0 {
		pkgs = make([]string, 0, len(report.TestFiles))
		for _, f := range report.TestFiles {
			if trimmed := strings.TrimSpace(f); trimmed != "" {
				pkgs = append(pkgs, trimmed)
			}
		}
	}
	return &eval.TestRunFacts{
		TestsRun:        1,
		TestsPassed:     1,
		RunnerCompleted: true,
		Packages:        pkgs,
	}
}

func postEvalOutcomeForActiveRun(c deskclient.Client, ctx context.Context, dir, commitSHA, treeSHA string, checks []evalOutcomeWireCheck) bool {
	commitSHA = strings.TrimSpace(commitSHA)
	treeSHA = strings.TrimSpace(treeSHA)
	if !deskclient.FullSHAPattern.MatchString(commitSHA) || !deskclient.FullSHAPattern.MatchString(treeSHA) || len(checks) == 0 {
		return false
	}
	absDir := ResolveEvalWorkDir(dir)
	if absDir == "" {
		return false
	}

	for attempt := 0; attempt < 2; attempt++ {
		reqCtx, cancel := context.WithTimeout(ctx, EvalOutcomeSyncTimeout)
		recorded, retryable := tryPostEvalOutcomeOnce(reqCtx, c, absDir, commitSHA, treeSHA, checks)
		cancel()
		if recorded {
			return true
		}
		if !retryable {
			return false
		}
	}
	return false
}

func tryPostEvalOutcomeOnce(
	ctx context.Context,
	c deskclient.Client,
	absDir, commitSHA, treeSHA string,
	checks []evalOutcomeWireCheck,
) (recorded bool, retryable bool) {
	bound, _, _, stateErr, runErr := hooks.ResolveRunWithTaint(ctx, c, absDir, "", "", "", 0)
	if stateErr != nil || runErr != nil || bound == nil {
		return false, false
	}
	if bound.HeadSHA != "" && !strings.EqualFold(strings.TrimSpace(bound.HeadSHA), commitSHA) {
		return false, false
	}

	payload := object{
		"rev":      bound.Rev,
		"task":     bound.TaskID,
		"plan":     bound.Plan,
		"part":     bound.Part,
		"run":      bound.RunID,
		"repo":     bound.Repo,
		"root":     bound.Root,
		"branch":   bound.Branch,
		"sha":      commitSHA,
		"tree_sha": treeSHA,
		"source":   evalOutcomeSource,
		"checks":   checks,
	}
	if bound.Holder != "" {
		payload["holder"] = bound.Holder
	}
	raw, err := json.Marshal(payload)
	if err != nil || len(raw) > evalOutcomeMaxPayload {
		return false, false
	}

	var reply struct {
		Recorded int    `json:"recorded"`
		Run      int64  `json:"run"`
		Part     string `json:"part"`
	}
	if err := c.RequestForPart(ctx, "POST", "/api/check-outcome", raw, &reply, bound.Part); err != nil {
		if strings.Contains(err.Error(), "снимок устарел") {
			return false, true
		}
		if hasExtendedOutcomeFields(checks) && isUnsupportedOutcomeFieldError(err) {
			return retryPostLegacyEvalOutcome(ctx, c, payload, bound.Part, checks)
		}
		return false, false
	}
	return reply.Recorded == len(checks) && reply.Run == bound.RunID && reply.Part == bound.Part, false
}

func hasExtendedOutcomeFields(checks []evalOutcomeWireCheck) bool {
	for _, ch := range checks {
		if ch.Command != "" || ch.Facts != nil {
			return true
		}
	}
	return false
}

func isUnsupportedOutcomeFieldError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "unexpected property") ||
		strings.Contains(msg, "unknown field") ||
		strings.Contains(msg, "http 422") ||
		strings.Contains(msg, "validation failed")
}

func retryPostLegacyEvalOutcome(ctx context.Context, c deskclient.Client, payload object, part string, checks []evalOutcomeWireCheck) (bool, bool) {
	legacy := make([]evalOutcomeWireCheck, len(checks))
	for i, ch := range checks {
		ch.Command = ""
		ch.Facts = nil
		legacy[i] = ch
	}
	payload["checks"] = legacy
	raw, err := json.Marshal(payload)
	if err != nil || len(raw) > evalOutcomeMaxPayload {
		return false, false
	}
	var reply struct {
		Recorded int    `json:"recorded"`
		Run      int64  `json:"run"`
		Part     string `json:"part"`
	}
	if err := c.RequestForPart(ctx, "POST", "/api/check-outcome", raw, &reply, part); err != nil {
		if strings.Contains(err.Error(), "снимок устарел") {
			return false, true
		}
		return false, false
	}
	return reply.Recorded == len(legacy) && reply.Part == part, false
}

func ResolveEvalWorkDir(dir string) string {
	trimmed := strings.TrimSpace(dir)
	if trimmed == "" {
		trimmed = "."
	}
	abs, err := filepath.Abs(trimmed)
	if err != nil {
		return ""
	}
	if realPath, err := filepath.EvalSymlinks(abs); err == nil && realPath != "" {
		return realPath
	}
	return abs
}

func formatEvalEvidenceRef(sha256Hex string) string {
	trimmed := strings.TrimSpace(sha256Hex)
	if trimmed == "" {
		return ""
	}
	if strings.HasPrefix(trimmed, "sha256:") {
		return trimmed
	}
	return "sha256:" + trimmed
}

func trimEvalExcerpt(s string, maxBytes int) string {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\x00", ""))
	if len(s) <= maxBytes {
		return s
	}
	return strings.ToValidUTF8(s[:maxBytes], "")
}
