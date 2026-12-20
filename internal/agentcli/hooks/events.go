package hooks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"vernier/internal/agentcli/deskclient"
	"vernier/internal/agentcli/workflow"
	"vernier/internal/gitcheck"
	"vernier/internal/hook"
	"vernier/internal/openspec"
	"vernier/internal/security"
)

func PreToolCheck(ctx context.Context, c deskclient.Client, workDir, taskFlag, partFlag, holderFlag string, runFlag int64, ev hook.HookEvent) (hook.LifecycleResult, error) {
	if ev.Event == hook.EventGitPreCommit || ev.Event == hook.EventGitPrePush {
		return GitCheck(ctx, workDir, ev)
	}
	hasCmd := strings.TrimSpace(ev.Command) != ""
	hasPaths := len(ev.FilePaths) > 0
	if !hasCmd && !hasPaths {
		return hook.LifecycleResult{Allowed: true}, nil
	}

	bound, s, taintByRun, resolvedFromHint, stateErr, runErr := resolveHookRunForPreTool(ctx, c, workDir, taskFlag, partFlag, holderFlag, runFlag, ev)
	if stateErr != nil {
		if taskFlag != "" || runFlag > 0 || IsBoundProjectWorktree(workDir) {
			return hook.LifecycleResult{
				Allowed: false,
				Reason:  fmt.Sprintf("fail-closed: не удалось проверить политику и taint активного запуска: %v", stateErr),
			}, nil
		}
		if res, denied := evalUnboundShellPolicy(ev, workDir); denied {
			return res, nil
		}
		return hook.LifecycleResult{Allowed: true}, nil
	}
	if runErr != nil {
		if taskFlag != "" || runFlag > 0 {
			return hook.LifecycleResult{Allowed: false, Reason: runErr.Error()}, nil
		}
		if res, denied := evalUnboundShellPolicy(ev, workDir); denied {
			return res, nil
		}
		if res, denied := checkUnboundMainBranch(ctx, workDir, ev); denied {
			return res, nil
		}
		return hook.LifecycleResult{Allowed: true}, nil
	}

	phase, allowedPaths := ResolveRunPhaseAndPaths(s, bound)
	taintState, hasTaintInfo := taintByRun[bound.RunID]
	if !hasTaintInfo {
		taintState = security.TaintState{Corrupted: true}
	}

	if hasCmd {
		polDir := bound.Root
		if polDir == "" {
			polDir = workDir
		}
		dec := hook.EvaluatePreToolPolicy(hook.PolicyInput{
			Phase:        phase,
			Command:      ev.Command,
			WorkDir:      polDir,
			AllowedPaths: allowedPaths,
		})
		if !dec.Allowed {
			return hook.LifecycleResult{Allowed: false, Reason: dec.Reason}, nil
		}
		if taintState.IsActiveTaint() && !workflow.IsShellCommandReadOnlyForTaint(ev.Command, polDir) {
			tDec := security.Evaluate(taintState, security.ActionWrite)
			return hook.LifecycleResult{Allowed: false, Reason: tDec.Reason}, nil
		}
	}

	if !hasPaths || workflow.IsReadOnlyToolName(ev.ToolName) {
		return hook.LifecycleResult{Allowed: true}, nil
	}

	checkPaths := ev.FilePaths
	if resolvedFromHint {
		checkPaths = workflow.PrepareCheckWritePathsForBoundRoot(workDir, bound.Root, ev.FilePaths)
	}

	payload := deskclient.Object{
		"rev":    bound.Rev,
		"task":   bound.TaskID,
		"plan":   bound.Plan,
		"part":   bound.Part,
		"run":    bound.RunID,
		"repo":   bound.Repo,
		"root":   bound.Root,
		"branch": bound.Branch,
		"sha":    bound.HeadSHA,
		"paths":  checkPaths,
	}
	if bound.Holder != "" {
		payload["holder"] = bound.Holder
	}
	raw, err := json.Marshal(payload)
	if err != nil || len(raw) > 128<<10 {
		return hook.LifecycleResult{Allowed: false, Reason: "запрос check-write превышает 128 КиБ"}, nil
	}

	var reply struct {
		Allowed   bool                `json:"allowed"`
		Rev       int64               `json:"rev"`
		Run       int64               `json:"run"`
		Part      string              `json:"part"`
		PathHints []openspec.PathHint `json:"path_hints,omitempty"`
	}
	if err := c.RequestForPart(ctx, "POST", "/api/check-write", raw, &reply, bound.Part); err != nil {
		return hook.LifecycleResult{
			Allowed: false,
			Reason:  enrichHookWriteDenialReason(err.Error(), bound.Root, workDir, checkPaths),
		}, nil
	}
	if !reply.Allowed {
		reason := fmt.Sprintf("запись для %s отклонена vrn-desk", bound.Part)
		return hook.LifecycleResult{
			Allowed: false,
			Reason:  enrichHookWriteDenialReason(reason, bound.Root, workDir, checkPaths),
		}, nil
	}
	return hook.LifecycleResult{Allowed: true}, nil
}

func ReportCheckOutcome(ctx context.Context, c deskclient.Client, workDir, taskFlag, partFlag, holderFlag string, runFlag int64, required bool, report hook.StopGateReport) error {
	bound, _, _, stateErr, runErr := ResolveRunWithTaint(ctx, c, workDir, taskFlag, partFlag, holderFlag, runFlag)
	if stateErr != nil {
		if required || IsBoundProjectWorktree(workDir) {
			return fmt.Errorf("fail-closed: vrn-desk недоступен при проверке Stop-gate в привязанном worktree: %w", stateErr)
		}
		return nil
	}
	if runErr != nil {
		if required {
			return runErr
		}
		return nil
	}

	type wireCheck struct {
		CheckKey      string `json:"check_key"`
		Passed        bool   `json:"passed"`
		ExitCode      int    `json:"exit_code"`
		DurationMS    int64  `json:"duration_ms"`
		EvidenceRef   string `json:"evidence_ref"`
		OutputExcerpt string `json:"output_excerpt,omitempty"`
	}
	checks := make([]wireCheck, 0, len(report.Checks))
	for _, item := range report.Checks {
		checks = append(checks, wireCheck{
			CheckKey:      item.ID,
			Passed:        item.Passed,
			ExitCode:      item.ExitCode,
			DurationMS:    item.DurationMS,
			EvidenceRef:   item.EvidenceRef,
			OutputExcerpt: item.OutputExcerpt,
		})
	}

	treeDir := workDir
	if treeDir == "" {
		treeDir = bound.Root
	}
	var treeSHA string
	if treeDir != "" {
		if sha, err := gitcheck.WorktreeTreeSHA(ctx, treeDir); err == nil {
			treeSHA = sha
		}
	}

	payload := deskclient.Object{
		"rev":    bound.Rev,
		"task":   bound.TaskID,
		"plan":   bound.Plan,
		"part":   bound.Part,
		"run":    bound.RunID,
		"repo":   bound.Repo,
		"root":   bound.Root,
		"branch": bound.Branch,
		"sha":    bound.HeadSHA,
		"source": "stop_gate",
		"checks": checks,
	}
	if treeSHA != "" {
		payload["tree_sha"] = treeSHA
	}
	if bound.Holder != "" {
		payload["holder"] = bound.Holder
	}

	raw, err := json.Marshal(payload)
	if err != nil || len(raw) > 128<<10 {
		return errors.New("результат Stop-gate превышает 128 КиБ")
	}

	var reply struct {
		Recorded int    `json:"recorded"`
		Passed   bool   `json:"passed"`
		Rev      int64  `json:"rev"`
		Run      int64  `json:"run"`
		Part     string `json:"part"`
	}
	if err := c.RequestForPart(ctx, "POST", "/api/check-outcome", raw, &reply, bound.Part); err != nil {
		return err
	}
	if reply.Recorded != len(checks) || reply.Run != bound.RunID || reply.Part != bound.Part {
		return errors.New("vrn-desk не подтвердил запись результатов Stop-gate")
	}
	return nil
}

func resolveHookRunForPreTool(
	ctx context.Context,
	c deskclient.Client,
	workDir, taskFlag, partFlag, holderFlag string,
	runFlag int64,
	ev hook.HookEvent,
) (*RunBinding, deskclient.State, map[int64]security.TaintState, bool, error, error) {
	bound, s, taintByRun, stateErr, runErr := ResolveRunWithTaint(ctx, c, workDir, taskFlag, partFlag, holderFlag, runFlag)
	if stateErr != nil || runErr == nil || taskFlag != "" || runFlag > 0 {
		return bound, s, taintByRun, false, stateErr, runErr
	}

	resolvedFiles := workflow.ResolveHookEventFilePaths(workDir, ev.FilePaths)
	cdDirs, hasCd := workflow.ExtractHookCdDirs(workDir, ev.Command)
	hasCmd := strings.TrimSpace(ev.Command) != ""

	candidates := workflow.CollectHookHintDirs(workDir, resolvedFiles, cdDirs)
	for _, candDir := range candidates {
		cb, cs, ct, cStateErr, cRunErr := ResolveRunWithTaint(ctx, c, candDir, taskFlag, partFlag, holderFlag, runFlag)
		if cStateErr != nil {
			return nil, deskclient.State{}, nil, false, cStateErr, nil
		}
		if cRunErr != nil || cb == nil {
			continue
		}
		if !workflow.HookEventContainedInRoot(cb.Root, resolvedFiles, hasCmd, cdDirs, hasCd) {
			continue
		}
		return cb, cs, ct, true, nil, nil
	}
	return nil, s, taintByRun, false, nil, runErr
}

func enrichHookWriteDenialReason(reason, boundRoot, workDir string, paths []string) string {
	dir := strings.TrimSpace(boundRoot)
	if dir == "" {
		dir = strings.TrimSpace(workDir)
	}
	out := strings.TrimSpace(reason)
	if !strings.Contains(out, "path_hints:") {
		if hints := openspec.ResolvePathHintsFromDir(dir, paths); len(hints) > 0 {
			if out != "" && !strings.HasSuffix(out, ".") {
				out += "."
			}
			out += " " + openspec.FormatPathHintsSummary(hints)
		}
	}
	if !strings.Contains(out, "vrn agent discover") {
		if out != "" && !strings.HasSuffix(out, ".") {
			out += "."
		}
		out += " Для находки вне write-scope используйте vrn agent discover."
	}
	return out
}
