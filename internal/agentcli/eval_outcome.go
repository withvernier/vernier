package agentcli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"vernier/internal/eval"
)

const (
	evalOutcomeSource      = "evaluate"
	evalOutcomeMaxPayload  = 128 << 10
	evalOutcomeMaxExcerpt  = 2048
	evalOutcomeSyncTimeout = 5 * time.Second
)

var evalOutcomeClientFn = func() client {
	return local(resolveEvalDeskPort())
}

type evalOutcomeWireCheck struct {
	CheckKey      string `json:"check_key"`
	Passed        bool   `json:"passed"`
	ExitCode      int    `json:"exit_code"`
	DurationMS    int64  `json:"duration_ms"`
	EvidenceRef   string `json:"evidence_ref"`
	OutputExcerpt string `json:"output_excerpt,omitempty"`
}

func resolveEvalDeskPort() int {
	raw := strings.TrimSpace(os.Getenv("VRN_PORT"))
	if raw != "" {
		if p, err := strconv.Atoi(raw); err == nil && p > 0 && p <= 65535 {
			return p
		}
	}
	return 8791
}

// recordEvalReportOutcome persists a verified isolated evaluation outcome to vrn-desk
// when evaluate runs on the active worktree HEAD of a bound work_run.
func recordEvalReportOutcome(ctx context.Context, dir string, report eval.Report) bool {
	if !report.Passed || report.DirtyAfterEval || len(report.Checks) == 0 {
		return false
	}
	evidenceRef := formatEvalEvidenceRef(report.EvidenceSHA256)
	if evidenceRef == "" {
		return false
	}
	checks := make([]evalOutcomeWireCheck, 0, len(report.Checks))
	for i, item := range report.Checks {
		checks = append(checks, evalOutcomeWireCheck{
			CheckKey:      fmt.Sprintf("eval-%d", i+1),
			Passed:        item.Passed,
			ExitCode:      item.ExitCode,
			DurationMS:    max(item.DurationMS, 0),
			EvidenceRef:   evidenceRef,
			OutputExcerpt: trimEvalExcerpt(item.Output, evalOutcomeMaxExcerpt),
		})
	}
	return postEvalOutcomeForActiveRun(ctx, dir, report.CommitSHA, report.TreeSHA, checks)
}

// recordRegressionReportOutcome persists a verified regression evaluation outcome to vrn-desk
// when regression evaluation passes on the active worktree HEAD of a bound work_run.
func recordRegressionReportOutcome(ctx context.Context, dir string, report eval.RegressionReport) bool {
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
	}}
	return postEvalOutcomeForActiveRun(ctx, dir, report.Head.CommitSHA, report.Head.TreeSHA, checks)
}

func postEvalOutcomeForActiveRun(ctx context.Context, dir, commitSHA, treeSHA string, checks []evalOutcomeWireCheck) bool {
	commitSHA = strings.TrimSpace(commitSHA)
	treeSHA = strings.TrimSpace(treeSHA)
	if !fullSHAPattern.MatchString(commitSHA) || !fullSHAPattern.MatchString(treeSHA) || len(checks) == 0 {
		return false
	}
	absDir := resolveEvalWorkDir(dir)
	if absDir == "" {
		return false
	}

	c := evalOutcomeClientFn()
	for attempt := 0; attempt < 2; attempt++ {
		reqCtx, cancel := context.WithTimeout(ctx, evalOutcomeSyncTimeout)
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
	c client,
	absDir, commitSHA, treeSHA string,
	checks []evalOutcomeWireCheck,
) (recorded bool, retryable bool) {
	bound, _, _, stateErr, runErr := c.resolveHookRunWithTaint(ctx, absDir, "", "", "", 0)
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
		Recorded int   `json:"recorded"`
		Run      int64 `json:"run"`
		Part     string `json:"part"`
	}
	if err := c.requestForPart(ctx, "POST", "/api/check-outcome", raw, &reply, bound.Part); err != nil {
		if strings.Contains(err.Error(), "снимок устарел") {
			return false, true
		}
		return false, false
	}
	return reply.Recorded == len(checks) && reply.Run == bound.RunID && reply.Part == bound.Part, false
}

func resolveEvalWorkDir(dir string) string {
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
