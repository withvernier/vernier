package hook

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// InboxSignalFunc fetches concise non-private decision/inbox signals from vrn-desk
// without mutating the user's ack cursor.
type InboxSignalFunc func(ctx context.Context) ([]string, error)

// PreToolFunc evaluates write-scope and PreToolUse policy before a tool executes.
type PreToolFunc func(ctx context.Context, ev HookEvent) (LifecycleResult, error)

// ReportCheckOutcomeFunc sends authoritative Stop-gate check outcomes to vrn-desk.
type ReportCheckOutcomeFunc func(ctx context.Context, report StopGateReport) error

// LifecycleConfig supplies dependencies for the 5-event hook dispatcher.
type LifecycleConfig struct {
	WorkDir              string
	Task                 string
	TaskKey              string
	RunID                int64
	Part                 string
	Plan                 int
	Repo                 string
	Branch               string
	HeadSHA              string
	Phase                Phase
	HoldActive           bool
	AllowedPaths         []string
	CoEdit               *CoEditTracker
	Trajectory           *TrajectoryTracker
	SessionStartFunc     InboxSignalFunc
	InboxSignalFunc      InboxSignalFunc
	PendingAttentionFunc PendingAttentionFunc
	PreToolFunc          PreToolFunc
	// DeferShellPolicy delegates phase- and scope-dependent shell policy checks
	// to PreToolFunc (which resolves active run bindings and allowedPaths).
	// Unconditional secret, dynamic-command, and harness-perimeter checks still
	// execute before PreToolFunc; ignored fail-closed when PreToolFunc is nil.
	DeferShellPolicy       bool
	StopGate               StopGateConfig
	ReportCheckOutcomeFunc ReportCheckOutcomeFunc
}

// HandleEvent dispatches one of the five lifecycle hook events:
// session_start, before_turn, pre_tool, post_tool, stop.
func HandleEvent(ctx context.Context, cfg LifecycleConfig, ev HookEvent) (LifecycleResult, error) {
	h, err := ParseHarness(string(ev.Harness))
	if err != nil {
		return LifecycleResult{}, err
	}
	kind, err := ParseEventKind(string(ev.Event))
	if err != nil {
		return LifecycleResult{}, err
	}
	ev.Harness = h
	ev.Event = kind

	workDir := strings.TrimSpace(ev.WorkDir)
	if workDir == "" {
		workDir = strings.TrimSpace(cfg.WorkDir)
	}

	switch kind {
	case EventSessionStart:
		return handleSessionStart(ctx, cfg, workDir), nil
	case EventBeforeTurn:
		return handleBeforeTurn(ctx, cfg, ev, workDir), nil
	case EventPreTool:
		return handlePreTool(ctx, cfg, ev, workDir), nil
	case EventPostTool:
		return handlePostTool(ctx, cfg, ev, workDir)
	case EventStop:
		return handleStop(ctx, cfg, workDir), nil
	case EventGitPreCommit, EventGitPrePush:
		return handleGitHook(ctx, cfg, ev, workDir), nil
	default:
		return LifecycleResult{}, fmt.Errorf("неподдерживаемое событие хука %q", ev.Event)
	}
}

func handleSessionStart(ctx context.Context, cfg LifecycleConfig, workDir string) LifecycleResult {
	res := LifecycleResult{Allowed: true}

	signalFn := cfg.SessionStartFunc
	if signalFn == nil {
		signalFn = cfg.InboxSignalFunc
	}
	if signalFn != nil {
		if signals, err := signalFn(ctx); err == nil {
			res.InjectContext = append(res.InjectContext, cleanLines(signals)...)
		}
	}

	if cfg.CoEdit != nil && workDir != "" {
		if conflicts, err := cfg.CoEdit.DetectConflicts(workDir); err == nil && len(conflicts) > 0 {
			res.CoEdits = conflicts
			res.InjectContext = append(res.InjectContext, FormatConflicts(conflicts))
		}
	}
	return res
}

func handleBeforeTurn(ctx context.Context, cfg LifecycleConfig, ev HookEvent, workDir string) LifecycleResult {
	res := LifecycleResult{Allowed: true, InvocationNum: ev.InvocationNum}
	if ev.Harness == HarnessAgy && ev.InvocationNum > 0 {
		if cfg.Trajectory != nil {
			if warn := cfg.Trajectory.RotWarning(); warn != "" {
				res.InjectContext = append(res.InjectContext, warn)
			}
		}
		appendPendingAttentionContext(ctx, cfg, &res)
		return res
	}
	if cfg.InboxSignalFunc != nil {
		if signals, err := cfg.InboxSignalFunc(ctx); err == nil {
			res.InjectContext = append(res.InjectContext, cleanLines(signals)...)
		}
	}
	appendPendingAttentionContext(ctx, cfg, &res)
	if cfg.CoEdit != nil && workDir != "" {
		if conflicts, err := cfg.CoEdit.DetectConflicts(workDir); err == nil && len(conflicts) > 0 {
			res.CoEdits = conflicts
			res.InjectContext = append(res.InjectContext, FormatConflicts(conflicts))
		}
	}
	if cfg.Trajectory != nil {
		if warn := cfg.Trajectory.RotWarning(); warn != "" {
			res.InjectContext = append(res.InjectContext, warn)
		}
	}
	return res
}

func handleGitHook(ctx context.Context, cfg LifecycleConfig, ev HookEvent, workDir string) LifecycleResult {
	if ev.WorkDir == "" {
		ev.WorkDir = workDir
	}
	if cfg.PreToolFunc != nil {
		res, err := cfg.PreToolFunc(ctx, ev)
		if err != nil {
			return LifecycleResult{Allowed: false, Reason: err.Error()}
		}
		return res
	}
	return LifecycleResult{Allowed: true}
}

func handlePreTool(ctx context.Context, cfg LifecycleConfig, ev HookEvent, workDir string) LifecycleResult {
	res := evalPreTool(ctx, cfg, ev, workDir)
	if cfg.Trajectory == nil {
		return res
	}
	if !res.Allowed && !res.Ask {
		if diags := cfg.Trajectory.Record(TrajectoryEvent{
			Kind:       TrajectoryKindDeny,
			Target:     trajectoryTargetFromEvent(ev, workDir),
			ReasonCode: ClassifyDenyCode(res.Reason),
		}); len(diags) > 0 {
			if msg := FormatDiagnostics(diags); msg != "" {
				res.InjectContext = append(res.InjectContext, msg)
			}
		}
		return res
	}
	if res.Allowed {
		observePreToolTrajectory(cfg.Trajectory, ev, workDir)
	}
	return res
}

func observePreToolTrajectory(tracker *TrajectoryTracker, ev HookEvent, workDir string) {
	if len(ev.FilePaths) > 0 && isExplicitReadTool(ev.ToolName) {
		tracker.ObserveReadPaths(normalizeLifecycleTargets(ev.FilePaths, workDir))
	} else if strings.TrimSpace(ev.Command) != "" {
		if reads := ShellCommandReadTargets(ev.Command, workDir); len(reads) > 0 {
			tracker.ObserveReadPaths(reads)
		}
	}
	if workDir == "" {
		return
	}
	var writeCandidates []string
	if len(ev.FilePaths) > 0 && isWriteTool(ev.ToolName) {
		writeCandidates = append(writeCandidates, ev.FilePaths...)
	}
	if strings.TrimSpace(ev.Command) != "" {
		if targets, _ := shellCommandMutationTargets(ev.Command, workDir); len(targets) > 0 {
			writeCandidates = append(writeCandidates, targets...)
		}
	}
	var newPaths []string
	for _, p := range writeCandidates {
		if !fileExistsOnDisk(workDir, p) {
			if norm := normalizeLifecycleTarget(p, workDir); norm != "" {
				newPaths = append(newPaths, norm)
			}
		}
	}
	if len(newPaths) > 0 {
		tracker.ObserveNewPaths(newPaths)
	}
}

func evalPreTool(ctx context.Context, cfg LifecycleConfig, ev HookEvent, workDir string) LifecycleResult {
	res := LifecycleResult{Allowed: true}

	// Unconditionally deny access to sensitive files across all tools and phases.
	for _, p := range ev.FilePaths {
		if m, blocked := CheckSensitivePath(p); blocked {
			res.Allowed = false
			res.Reason = m.Reason
			return res
		}
	}

	if cmdRes, denied := evalPreToolCommand(ctx, cfg, ev.Command, workDir); denied {
		return cmdRes
	}
	if cfg.HoldActive && strings.TrimSpace(ev.Command) != "" {
		phase := cfg.Phase
		if phase == "" {
			phase = PhaseImplement
		}
		if dec := EvaluatePreToolPolicy(PolicyInput{Phase: phase, Command: ev.Command, WorkDir: workDir, AllowedPaths: cfg.AllowedPaths, HoldActive: true}); !dec.Allowed {
			return LifecycleResult{Allowed: false, Reason: dec.Reason}
		}
	}
	if isChiefCoordinatorRole("") && isWriteTool(ev.ToolName) && (strings.TrimSpace(ev.Command) == "" || len(ev.FilePaths) > 0) {
		return LifecycleResult{Allowed: false, Reason: "VRN_COORDINATOR_ROLE=chief: запись файлов и мутирующие инструменты запрещены (режим строго read-only)"}
	}
	if cfg.HoldActive && isWriteTool(ev.ToolName) && (strings.TrimSpace(ev.Command) == "" || len(ev.FilePaths) > 0) {
		return LifecycleResult{Allowed: false, Reason: "активен hold запуска (hold_active=true): запись файлов и мутирующие инструменты запрещены fail-closed"}
	}
	if len(ev.FilePaths) > 0 && isWriteTool(ev.ToolName) {
		if cfg.Phase == PhaseSpec || cfg.Phase == PhaseReview {
			return LifecycleResult{Allowed: false, Reason: fmt.Sprintf("запись файлов запрещена в фазе %s", cfg.Phase)}
		}
		for _, p := range ev.FilePaths {
			if reason, blocked := CheckHarnessPerimeterPath(p); blocked {
				return LifecycleResult{Allowed: false, Reason: reason}
			}
		}
	}
	if scanText := extractAddedSecretScanText(ev.ToolPayload); strings.TrimSpace(scanText) != "" && isWriteTool(ev.ToolName) {
		if m, matched, err := CheckContentSecrets(ctx, scanText); err != nil {
			res.Allowed = false
			res.Reason = "проверка содержимого инструмента на секреты завершилась ошибкой; выполнение отклонено"
			return res
		} else if matched {
			res.Allowed = false
			res.Reason = m.Reason
			return res
		}
	}

	if cfg.CoEdit != nil && workDir != "" && len(ev.FilePaths) > 0 && isWriteTool(ev.ToolName) {
		conflicts, err := cfg.CoEdit.DetectConflictsForPaths(workDir, ev.FilePaths)
		if err != nil {
			res.Allowed = false
			res.Reason = err.Error()
			return res
		}
		if len(conflicts) > 0 {
			msg := FormatConflicts(conflicts)
			res.Allowed = false
			res.Reason = msg
			res.CoEdits = conflicts
			res.InjectContext = append(res.InjectContext, msg)
			return res
		}
	}

	if cfg.PreToolFunc != nil {
		preRes, err := cfg.PreToolFunc(ctx, ev)
		if err != nil {
			res.Allowed = false
			res.Reason = err.Error()
			return res
		}
		res.Allowed = preRes.Allowed
		res.Ask = preRes.Ask
		if strings.TrimSpace(preRes.Reason) != "" {
			res.Reason = preRes.Reason
		}
		if len(preRes.InjectContext) > 0 {
			res.InjectContext = append(res.InjectContext, cleanLines(preRes.InjectContext)...)
		}
		if len(preRes.CoEdits) > 0 {
			res.CoEdits = append(res.CoEdits, preRes.CoEdits...)
		}
	}

	if (res.Allowed || res.Ask) && cfg.CoEdit != nil && workDir != "" && strings.TrimSpace(ev.Command) != "" {
		if targets, opaque := shellCommandMutationTargets(ev.Command, workDir); len(targets) > 0 || opaque {
			if err := cfg.CoEdit.PrepareShellConflicts(workDir); err != nil {
				res.Allowed = false
				res.Ask = false
				res.Reason = err.Error()
				return res
			}
		}
	}

	return res
}

func handlePostTool(ctx context.Context, cfg LifecycleConfig, ev HookEvent, workDir string) (LifecycleResult, error) {
	res := LifecycleResult{Allowed: true}
	if ev.ToolSucceeded && cfg.CoEdit != nil && workDir != "" {
		switch {
		case len(ev.FilePaths) > 0 && isWriteTool(ev.ToolName):
			if err := cfg.CoEdit.RecordWrites(workDir, ev.FilePaths); err != nil {
				return LifecycleResult{}, err
			}
		case len(ev.FilePaths) > 0 && isExplicitReadTool(ev.ToolName):
			if err := cfg.CoEdit.AcknowledgeReads(workDir, ev.FilePaths); err != nil {
				return LifecycleResult{}, err
			}
		}
		if strings.TrimSpace(ev.Command) != "" {
			if targets, opaque := shellCommandMutationTargets(ev.Command, workDir); len(targets) > 0 || opaque {
				if err := cfg.CoEdit.SyncAfterShell(workDir, targets, cfg.AllowedPaths, opaque); err != nil {
					return LifecycleResult{}, err
				}
			}
		}
	}
	if cfg.Trajectory != nil {
		if diags := recordPostToolTrajectory(cfg.Trajectory, ev, workDir); len(diags) > 0 {
			if msg := FormatDiagnostics(diags); msg != "" {
				res.InjectContext = append(res.InjectContext, msg)
			}
		}
	}
	if ev.Harness == HarnessCodex || ev.Harness == HarnessClaude {
		appendPendingAttentionContext(ctx, cfg, &res)
	}
	return res, nil
}

func recordPostToolTrajectory(tracker *TrajectoryTracker, ev HookEvent, workDir string) []TrajectoryDiagnostic {
	succeeded := ev.ToolSucceeded
	if len(ev.FilePaths) > 0 && isExplicitReadTool(ev.ToolName) {
		targets := normalizeLifecycleTargets(ev.FilePaths, workDir)
		var diags []TrajectoryDiagnostic
		for _, target := range targets {
			diags = append(diags, tracker.Record(TrajectoryEvent{
				Kind:      TrajectoryKindRead,
				Target:    target,
				Succeeded: &succeeded,
			})...)
		}
		if len(targets) == 0 {
			diags = append(diags, tracker.Record(TrajectoryEvent{Kind: TrajectoryKindRead, Succeeded: &succeeded})...)
		}
		return diags
	}
	if len(ev.FilePaths) > 0 && isWriteTool(ev.ToolName) {
		return recordPostToolWriteTargets(tracker, ev.FilePaths, workDir, succeeded)
	}
	if strings.TrimSpace(ev.Command) != "" {
		return recordPostToolShellCommand(tracker, ev, workDir, succeeded)
	}
	if target := trajectoryTargetFromEvent(ev, workDir); target != "" || strings.TrimSpace(ev.ToolName) != "" {
		return tracker.Record(TrajectoryEvent{
			Kind:      TrajectoryKindTool,
			Target:    target,
			Succeeded: &succeeded,
		})
	}
	return nil
}

func recordPostToolWriteTargets(tracker *TrajectoryTracker, rawPaths []string, workDir string, succeeded bool) []TrajectoryDiagnostic {
	var diags []TrajectoryDiagnostic
	seen := make(map[string]struct{}, len(rawPaths))
	for _, p := range rawPaths {
		target := normalizeLifecycleTarget(p, workDir)
		if target == "" {
			continue
		}
		if _, dup := seen[target]; dup {
			continue
		}
		seen[target] = struct{}{}
		diags = append(diags, tracker.Record(TrajectoryEvent{
			Kind:        TrajectoryKindEdit,
			Target:      target,
			Succeeded:   &succeeded,
			FileExisted: fileExistsOnDisk(workDir, p),
		})...)
	}
	return diags
}

func recordPostToolShellCommand(tracker *TrajectoryTracker, ev HookEvent, workDir string, succeeded bool) []TrajectoryDiagnostic {
	if succeeded {
		if reads := ShellCommandReadTargets(ev.Command, workDir); len(reads) > 0 {
			tracker.ObserveReadPaths(reads)
		}
	}
	if IsTestShellCommand(ev.Command) {
		return tracker.Record(TrajectoryEvent{
			Kind:      TrajectoryKindTest,
			Target:    trajectoryTargetFromEvent(ev, workDir),
			Succeeded: &succeeded,
		})
	}
	if succeeded {
		if targets, _ := shellCommandMutationTargets(ev.Command, workDir); len(targets) > 0 {
			return recordPostToolWriteTargets(tracker, targets, workDir, true)
		}
	}
	return tracker.Record(TrajectoryEvent{
		Kind:      TrajectoryKindTool,
		Target:    trajectoryTargetFromEvent(ev, workDir),
		Succeeded: &succeeded,
	})
}

func normalizeLifecycleTargets(rawPaths []string, workDir string) []string {
	seen := make(map[string]struct{}, len(rawPaths))
	out := make([]string, 0, len(rawPaths))
	for _, p := range rawPaths {
		target := normalizeLifecycleTarget(p, workDir)
		if target == "" {
			continue
		}
		if _, dup := seen[target]; dup {
			continue
		}
		seen[target] = struct{}{}
		out = append(out, target)
	}
	return out
}

func fileExistsOnDisk(workDir, raw string) bool {
	p := strings.TrimSpace(raw)
	if p == "" {
		return false
	}
	if !filepath.IsAbs(p) && workDir != "" {
		p = filepath.Join(workDir, filepath.FromSlash(p))
	}
	info, err := os.Stat(p)
	return err == nil && !info.IsDir()
}

func normalizeLifecycleTarget(raw, workDir string) string {
	p := strings.TrimSpace(raw)
	if p == "" {
		return ""
	}
	if workDir != "" && filepath.IsAbs(p) {
		if rel, err := filepath.Rel(workDir, p); err == nil && rel != "." && !strings.HasPrefix(rel, "..") {
			p = rel
		}
	}
	return normalizeTrajectoryTarget(p)
}

func trajectoryTargetFromEvent(ev HookEvent, workDir string) string {
	for _, p := range ev.FilePaths {
		if target := normalizeLifecycleTarget(p, workDir); target != "" {
			return target
		}
	}
	if name := strings.TrimSpace(ev.ToolName); name != "" {
		return name
	}
	if cmd := strings.TrimSpace(ev.Command); cmd != "" {
		if fields := strings.Fields(cmd); len(fields) > 0 {
			return fields[0]
		}
	}
	return ""
}

func handleStop(ctx context.Context, cfg LifecycleConfig, workDir string) LifecycleResult {
	stopCfg := cfg.StopGate
	if strings.TrimSpace(stopCfg.WorkRoot) == "" {
		stopCfg.WorkRoot = workDir
	}

	report := RunStopGate(ctx, stopCfg)
	res := LifecycleResult{
		Allowed:    true,
		StopReport: &report,
	}

	var reportErr error
	if cfg.ReportCheckOutcomeFunc != nil {
		reportErr = cfg.ReportCheckOutcomeFunc(ctx, report)
	}

	if !report.Passed {
		res.BlockStop = true
		reason, details := FormatStopFailure(report)
		if reportErr != nil {
			note := fmt.Sprintf("Также не удалось записать check_outcome в vrn-desk: %v", reportErr)
			reason = reason + "; " + note
			details = details + "\n" + note
		}
		res.Reason = reason
		res.InjectContext = append(res.InjectContext, details)
		applyStopPendingAttention(ctx, cfg, &res)
		return res
	}

	if reportErr != nil {
		res.BlockStop = true
		msg := fmt.Sprintf("Не удалось зафиксировать авторитетный check_outcome в vrn-desk: %v", reportErr)
		res.Reason = msg
		res.InjectContext = append(res.InjectContext, msg)
	}

	applyStopPendingAttention(ctx, cfg, &res)
	return res
}

func isExplicitReadTool(toolName string) bool {
	name := strings.ToLower(strings.TrimSpace(toolName))
	return name == "read" || name == "read_file" || name == "view_file"
}

func isWriteTool(toolName string) bool {
	name := strings.ToLower(strings.TrimSpace(toolName))
	if name == "" {
		return true
	}
	switch name {
	case "read", "read_file", "view_file", "view_file_outline", "view_code_item",
		"cat", "grep", "grep_search", "find", "find_by_name", "list_dir", "ls", "glob":
		return false
	default:
		// Fail-closed: any tool outside the explicit read-only allowlist
		// (e.g. apply_diff, append_file, update_file, insert_lines, put_file, unknown tools)
		// is classified as a write/mutating tool.
		return true
	}
}

// ClassifyDenyCode maps a hook denial reason to a bounded, stable machine-readable rule code.
func ClassifyDenyCode(reason string) string {
	lower := strings.ToLower(strings.TrimSpace(reason))
	switch {
	case lower == "":
		return "hook_denied"
	case strings.Contains(lower, "vrn_coordinator_role=chief") || strings.Contains(lower, "chief"):
		return RuleChiefReadOnly
	case strings.Contains(lower, "hold_active") || strings.Contains(lower, "hold запуска"):
		return RuleRunHoldActive
	case strings.Contains(lower, "operator.token") || strings.Contains(lower, "connector.token") || strings.Contains(lower, ".env"):
		return RuleSecretReadDenied
	case strings.Contains(lower, "секрет") || strings.Contains(lower, "secret"):
		return RuleSecretContentDenied
	case strings.Contains(lower, "hooks.json") || strings.Contains(lower, "vrn.rules") || strings.Contains(lower, "периметр") || strings.Contains(lower, "operator-only") || strings.Contains(lower, "vrn setup") || strings.Contains(lower, "vrn init"):
		return RuleHarnessPerimeterDenied
	case strings.Contains(lower, "запись файлов запрещена в фазе") || strings.Contains(lower, "read-only"):
		return RulePhaseReadOnly
	case strings.Contains(lower, "совместного редактирования") || strings.Contains(lower, "изменён на диске") || strings.Contains(lower, "co-edit"):
		return "coedit_conflict"
	case strings.Contains(lower, "taint") || strings.Contains(lower, "зараж"):
		return "taint_blocked"
	case strings.Contains(lower, "вне области") || strings.Contains(lower, "write-scope") || strings.Contains(lower, "path_hints") || strings.Contains(lower, "check-write") || strings.Contains(lower, "allowed_paths") || strings.Contains(lower, "outside allowed"):
		return RuleWriteScopeDenied
	case strings.Contains(lower, "protected contract") || strings.Contains(lower, "protected path"):
		return RuleProtectedContractPath
	case strings.Contains(lower, "dynamic") || strings.Contains(lower, "bypass builtin"):
		return RuleDynamicCommand
	case strings.Contains(lower, "empty shell command") || strings.Contains(lower, "unterminated") || strings.Contains(lower, "invalid"):
		return RuleInvalidCommand
	case strings.Contains(lower, "main") && strings.Contains(lower, "worktree"):
		return "unbound_main"
	case strings.Contains(lower, "fail-closed"):
		return "fail_closed"
	default:
		return "hook_denied"
	}
}
