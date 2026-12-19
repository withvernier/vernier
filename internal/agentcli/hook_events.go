package agentcli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"vernier/internal/agentcli/workflow"
	"vernier/internal/gitcheck"
	"vernier/internal/hook"
	"vernier/internal/openspec"
	"vernier/internal/security"
)

func (c client) hookGitCheck(ctx context.Context, workDir string, ev hook.HookEvent) (hook.LifecycleResult, error) {
	dir := strings.TrimSpace(workDir)
	if dir == "" {
		dir = strings.TrimSpace(ev.WorkDir)
	}
	if dir == "" {
		if cwd, err := os.Getwd(); err == nil {
			dir = cwd
		}
	}

	branch, err := workflow.GitCurrentBranch(ctx, dir)
	if err != nil {
		return hook.LifecycleResult{
			Allowed: false,
			Reason:  fmt.Sprintf("git-хук (%s): fail-closed: не удалось определить текущую ветку: %v", ev.Event, err),
		}, nil
	}
	if workflow.IsTargetMainBranch(branch) {
		if os.Getenv("VRN_ALLOW_DIRECT_MAIN") != "1" {
			return hook.LifecycleResult{
				Allowed: false,
				Reason: fmt.Sprintf(
					"прямая операция git (%s) в ветку %s заблокирована Vernier; используйте vrn pair start или vrn agent start (аварийный обход оператора: VRN_ALLOW_DIRECT_MAIN=1)",
					ev.Event, branch,
				),
			}, nil
		}
	}

	switch ev.Event {
	case hook.EventGitPreCommit:
		return hookGitPreCommitCheck(ctx, dir)
	case hook.EventGitPrePush:
		return hookGitPrePushCheck(dir, ev.ToolPayload)
	default:
		return hook.LifecycleResult{
			Allowed: false,
			Reason:  fmt.Sprintf("git-хук: fail-closed: неподдерживаемое событие %q", ev.Event),
		}, nil
	}
}

func hookGitPreCommitCheck(ctx context.Context, dir string) (hook.LifecycleResult, error) {
	namesOut, err := workflow.RunGitCommandOutput(ctx, dir, "diff", "--cached", "--name-only")
	if err != nil {
		return hook.LifecycleResult{
			Allowed: false,
			Reason:  fmt.Sprintf("pre-commit: fail-closed: не удалось получить список staged-файлов: %v", err),
		}, nil
	}
	for line := range strings.SplitSeq(string(namesOut), "\n") {
		p := strings.TrimSpace(line)
		if p == "" {
			continue
		}
		if m, blocked := hook.CheckSensitivePath(p); blocked {
			return hook.LifecycleResult{Allowed: false, Reason: "pre-commit: " + m.Reason}, nil
		}
	}
	diffOut, err := workflow.RunGitCommandOutput(ctx, dir, "diff", "--cached", "--unified=0")
	if err != nil {
		return hook.LifecycleResult{
			Allowed: false,
			Reason:  fmt.Sprintf("pre-commit: fail-closed: не удалось получить staged-дифф: %v", err),
		}, nil
	}
	if len(diffOut) > 0 {
		var added strings.Builder
		for line := range strings.SplitSeq(string(diffOut), "\n") {
			if strings.HasPrefix(line, "+") && !strings.HasPrefix(line, "+++") {
				added.WriteString(strings.TrimPrefix(line, "+"))
				added.WriteByte('\n')
			}
		}
		if added.Len() > 0 {
			if m, matched, err := hook.CheckContentSecrets(ctx, added.String()); err != nil {
				return hook.LifecycleResult{
					Allowed: false,
					Reason:  "pre-commit: проверка staged-диффа на секреты завершилась ошибкой; коммит отклонён",
				}, nil
			} else if matched {
				return hook.LifecycleResult{Allowed: false, Reason: "pre-commit: " + m.Reason}, nil
			}
		}
	}
	return hook.LifecycleResult{Allowed: true}, nil
}

func hookGitPrePushCheck(dir, toolPayload string) (hook.LifecycleResult, error) {
	if os.Getenv("VRN_ALLOW_DIRECT_MAIN") != "1" {
		if branch, blocked := workflow.ProtectedPrePushRemoteBranch(toolPayload); blocked {
			return hook.LifecycleResult{
				Allowed: false,
				Reason: fmt.Sprintf(
					"прямой git push в защищённую ветку %s (refs/heads/%s) заблокирован Vernier; используйте vrn pair start или vrn agent start (аварийный обход оператора: VRN_ALLOW_DIRECT_MAIN=1)",
					branch, branch,
				),
			}, nil
		}
	}
	archPath := filepath.Join(dir, "openspec", "architecture.yaml")
	if _, err := os.Stat(archPath); err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return hook.LifecycleResult{
				Allowed: false,
				Reason:  fmt.Sprintf("pre-push: fail-closed: не удалось проверить openspec/architecture.yaml: %v", err),
			}, nil
		}
		return hook.LifecycleResult{Allowed: true}, nil
	}
	catalog, err := openspec.Load(dir)
	if err != nil {
		return hook.LifecycleResult{
			Allowed: false,
			Reason:  fmt.Sprintf("pre-push: ошибка OpenSpec/C4: %v", err),
		}, nil
	}
	if len(catalog.Architecture.Components) > 0 {
		rep, err := openspec.CheckReflexion(dir, catalog.Architecture)
		if err != nil {
			return hook.LifecycleResult{
				Allowed: false,
				Reason:  fmt.Sprintf("pre-push: ошибка Reflexion AST: %v", err),
			}, nil
		}
		if !rep.OK {
			parts := make([]string, 0, len(rep.Divergences))
			for _, d := range rep.Divergences {
				parts = append(parts, fmt.Sprintf("%s->%s", d.From, d.To))
			}
			return hook.LifecycleResult{
				Allowed: false,
				Reason:  fmt.Sprintf("pre-push: обнаружены расхождения Reflexion AST (%d): %s", len(rep.Divergences), strings.Join(parts, ", ")),
			}, nil
		}
	}
	return hook.LifecycleResult{Allowed: true}, nil
}

func (c client) hookPreToolCheck(ctx context.Context, workDir, taskFlag, partFlag, holderFlag string, runFlag int64, ev hook.HookEvent) (hook.LifecycleResult, error) {
	if ev.Event == hook.EventGitPreCommit || ev.Event == hook.EventGitPrePush {
		return c.hookGitCheck(ctx, workDir, ev)
	}
	hasCmd := strings.TrimSpace(ev.Command) != ""
	hasPaths := len(ev.FilePaths) > 0
	if !hasCmd && !hasPaths {
		return hook.LifecycleResult{Allowed: true}, nil
	}

	bound, s, taintByRun, resolvedFromHint, stateErr, runErr := c.resolveHookRunForPreTool(ctx, workDir, taskFlag, partFlag, holderFlag, runFlag, ev)
	if stateErr != nil {
		if taskFlag != "" || runFlag > 0 || isBoundProjectWorktree(workDir) {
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

	phase, allowedPaths := resolveRunPhaseAndPaths(s, bound)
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

	payload := object{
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
	if err := c.requestForPart(ctx, "POST", "/api/check-write", raw, &reply, bound.Part); err != nil {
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

func evalUnboundShellPolicy(ev hook.HookEvent, workDir string) (hook.LifecycleResult, bool) {
	if strings.TrimSpace(ev.Command) == "" {
		return hook.LifecycleResult{}, false
	}
	dec := hook.EvaluatePreToolPolicy(hook.PolicyInput{
		Phase:   hook.PhaseImplement,
		Command: ev.Command,
		WorkDir: workDir,
	})
	if !dec.Allowed {
		return hook.LifecycleResult{Allowed: false, Reason: dec.Reason}, true
	}
	return hook.LifecycleResult{}, false
}

func checkUnboundMainBranch(ctx context.Context, workDir string, ev hook.HookEvent) (hook.LifecycleResult, bool) {
	if !isBoundProjectWorktree(workDir) {
		return hook.LifecycleResult{}, false
	}
	branch, err := workflow.GitCurrentBranch(ctx, workDir)
	if err != nil {
		if ok, _ := workflow.IsUnboundMainReadOnly(ev, workDir); ok {
			return hook.LifecycleResult{}, false
		}
		return hook.LifecycleResult{
			Allowed: false,
			Reason:  fmt.Sprintf("fail-closed: не удалось определить текущую ветку git в привязанном worktree: %v", err),
		}, true
	}
	if !workflow.IsTargetMainBranch(branch) {
		return hook.LifecycleResult{}, false
	}
	ok, reason := workflow.IsUnboundMainReadOnly(ev, workDir)
	if ok {
		return hook.LifecycleResult{}, false
	}
	msg := fmt.Sprintf("запись в защищённую ветку %s без активного запуска запрещена; откройте интерактивную сессию vrn pair start или задачу vrn agent start", branch)
	if reason != "" {
		msg = fmt.Sprintf("запись в защищённую ветку %s без активного запуска запрещена (read-only проверка: %s); используйте read-only команды или откройте интерактивную сессию vrn pair start или задачу vrn agent start", branch, reason)
	}
	if strings.EqualFold(strings.TrimSpace(os.Getenv("VRN_HOOK_UNBOUND_MAIN")), "ask") {
		return hook.LifecycleResult{Allowed: false, Ask: true, Reason: msg}, true
	}
	return hook.LifecycleResult{Allowed: false, Reason: msg}, true
}

func (c client) hookReportCheckOutcome(ctx context.Context, workDir, taskFlag, partFlag, holderFlag string, runFlag int64, required bool, report hook.StopGateReport) error {
	bound, _, _, stateErr, runErr := c.resolveHookRunWithTaint(ctx, workDir, taskFlag, partFlag, holderFlag, runFlag)
	if stateErr != nil {
		if required || isBoundProjectWorktree(workDir) {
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

	payload := object{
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
	if err := c.requestForPart(ctx, "POST", "/api/check-outcome", raw, &reply, bound.Part); err != nil {
		return err
	}
	if reply.Recorded != len(checks) || reply.Run != bound.RunID || reply.Part != bound.Part {
		return errors.New("vrn-desk не подтвердил запись результатов Stop-gate")
	}
	return nil
}

func (c client) resolveHookRunForPreTool(
	ctx context.Context,
	workDir, taskFlag, partFlag, holderFlag string,
	runFlag int64,
	ev hook.HookEvent,
) (*hookRunBinding, state, map[int64]security.TaintState, bool, error, error) {
	bound, s, taintByRun, stateErr, runErr := c.resolveHookRunWithTaint(ctx, workDir, taskFlag, partFlag, holderFlag, runFlag)
	if stateErr != nil || runErr == nil || taskFlag != "" || runFlag > 0 {
		return bound, s, taintByRun, false, stateErr, runErr
	}

	resolvedFiles := workflow.ResolveHookEventFilePaths(workDir, ev.FilePaths)
	cdDirs, hasCd := workflow.ExtractHookCdDirs(workDir, ev.Command)
	hasCmd := strings.TrimSpace(ev.Command) != ""

	candidates := workflow.CollectHookHintDirs(workDir, resolvedFiles, cdDirs)
	for _, candDir := range candidates {
		cb, cs, ct, cStateErr, cRunErr := c.resolveHookRunWithTaint(ctx, candDir, taskFlag, partFlag, holderFlag, runFlag)
		if cStateErr != nil {
			return nil, state{}, nil, false, cStateErr, nil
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
