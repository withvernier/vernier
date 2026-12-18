package hook

import (
	"context"
	"fmt"
	"os"
	"path"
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
	WorkDir          string
	Task             string
	RunID            int64
	Part             string
	Plan             int
	Repo             string
	Branch           string
	HeadSHA          string
	Phase            Phase
	AllowedPaths     []string
	CoEdit           *CoEditTracker
	Trajectory       *TrajectoryTracker
	SessionStartFunc InboxSignalFunc
	InboxSignalFunc  InboxSignalFunc
	PreToolFunc      PreToolFunc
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
		return handlePostTool(cfg, ev, workDir)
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
		return res
	}
	if cfg.InboxSignalFunc != nil {
		if signals, err := cfg.InboxSignalFunc(ctx); err == nil {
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
	if cfg.Trajectory != nil && !res.Allowed && !res.Ask {
		if diags := cfg.Trajectory.Record(TrajectoryEvent{
			Kind:   TrajectoryKindDeny,
			Target: trajectoryTargetFromEvent(ev, workDir),
		}); len(diags) > 0 {
			if msg := FormatDiagnostics(diags); msg != "" {
				res.InjectContext = append(res.InjectContext, msg)
			}
		}
	}
	return res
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
	if isChiefCoordinatorRole("") && isWriteTool(ev.ToolName) && (strings.TrimSpace(ev.Command) == "" || len(ev.FilePaths) > 0) {
		return LifecycleResult{Allowed: false, Reason: "VRN_COORDINATOR_ROLE=chief: запись файлов и мутирующие инструменты запрещены (режим строго read-only)"}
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
	if strings.TrimSpace(ev.ToolPayload) != "" && isWriteTool(ev.ToolName) {
		if m, matched, err := CheckContentSecrets(ctx, ev.ToolPayload); err != nil {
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

func evalPreToolCommand(ctx context.Context, cfg LifecycleConfig, command, workDir string) (LifecycleResult, bool) {
	if strings.TrimSpace(command) == "" {
		return LifecycleResult{}, false
	}
	if m, matched, err := CheckContentSecrets(ctx, command); err != nil {
		return LifecycleResult{
			Allowed: false,
			Reason:  "проверка команды на секреты завершилась ошибкой; выполнение отклонено",
		}, true
	} else if matched {
		return LifecycleResult{Allowed: false, Reason: m.Reason}, true
	}
	if cfg.DeferShellPolicy && cfg.PreToolFunc != nil {
		dec := checkUnconditionalShellPolicy(command)
		if !dec.Allowed {
			return LifecycleResult{Allowed: false, Reason: dec.Reason}, true
		}
		return LifecycleResult{}, false
	}
	phase := cfg.Phase
	if phase == "" {
		phase = PhaseImplement
	}
	dec := EvaluatePreToolPolicy(PolicyInput{
		Phase:        phase,
		Command:      command,
		WorkDir:      workDir,
		AllowedPaths: cfg.AllowedPaths,
	})
	if !dec.Allowed {
		return LifecycleResult{Allowed: false, Reason: dec.Reason}, true
	}
	return LifecycleResult{}, false
}

func checkUnconditionalShellPolicy(command string) PolicyDecision {
	if strings.TrimSpace(command) == "" {
		return deny(RuleInvalidCommand, "empty shell command")
	}
	parsed, err := TokenizeShell(command)
	if err != nil {
		return deny(RuleInvalidCommand, err.Error())
	}
	if len(parsed) == 0 {
		return deny(RuleInvalidCommand, "no command parsed")
	}
	unwrapped := make([]ShellCommand, 0, len(parsed))
	for _, cmd := range parsed {
		expanded, err := UnwrapCommand(cmd)
		if err != nil {
			return deny(RuleInvalidCommand, err.Error())
		}
		unwrapped = append(unwrapped, expanded...)
	}
	if len(unwrapped) == 0 {
		return deny(RuleInvalidCommand, "no command after unwrapping")
	}
	for _, cmd := range unwrapped {
		if len(cmd.Args) == 0 {
			continue
		}
		prog := cmd.Args[0]
		if strings.ContainsAny(prog, "$`") {
			return deny(RuleDynamicCommand, fmt.Sprintf("dynamic command name %q is not allowed", prog))
		}
		if shellBypassBuiltins[prog] {
			return deny(RuleDynamicCommand, fmt.Sprintf("shell bypass builtin %q is not allowed", prog))
		}
	}
	for _, cmd := range unwrapped {
		if m, blocked := checkCommandSecrets(cmd); blocked {
			return deny(RuleSecretReadDenied, m.Reason)
		}
	}
	if reason, blocked := checkHarnessBypassEnv(command, unwrapped); blocked {
		return deny(RuleHarnessPerimeterDenied, reason)
	}
	for _, cmd := range unwrapped {
		if reason, blocked := checkCommandHarnessPerimeter(cmd); blocked {
			return deny(RuleHarnessPerimeterDenied, reason)
		}
	}
	return allow("unconditional shell invariants passed")
}

func handlePostTool(cfg LifecycleConfig, ev HookEvent, workDir string) (LifecycleResult, error) {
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
	if cfg.Trajectory != nil && ev.ToolSucceeded {
		var diags []TrajectoryDiagnostic
		if len(ev.FilePaths) > 0 && isWriteTool(ev.ToolName) {
			seen := make(map[string]struct{}, len(ev.FilePaths))
			for _, p := range ev.FilePaths {
				target := normalizeLifecycleTarget(p, workDir)
				if target == "" {
					continue
				}
				if _, dup := seen[target]; dup {
					continue
				}
				seen[target] = struct{}{}
				diags = append(diags, cfg.Trajectory.Record(TrajectoryEvent{Kind: TrajectoryKindEdit, Target: target})...)
			}
		} else if target := trajectoryTargetFromEvent(ev, workDir); target != "" || strings.TrimSpace(ev.ToolName) != "" {
			diags = append(diags, cfg.Trajectory.Record(TrajectoryEvent{Kind: TrajectoryKindTool, Target: target})...)
		}
		if len(diags) > 0 {
			if msg := FormatDiagnostics(diags); msg != "" {
				res.InjectContext = append(res.InjectContext, msg)
			}
		}
	}
	return res, nil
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
		return res
	}

	if reportErr != nil {
		res.BlockStop = true
		msg := fmt.Sprintf("Не удалось зафиксировать авторитетный check_outcome в vrn-desk: %v", reportErr)
		res.Reason = msg
		res.InjectContext = append(res.InjectContext, msg)
	}

	return res
}

func isExplicitReadTool(toolName string) bool {
	name := strings.ToLower(strings.TrimSpace(toolName))
	return name == "read" || name == "read_file" || name == "view_file"
}

func shellCommandMutationTargets(command, workDir string) ([]string, bool) {
	parsed, err := TokenizeShell(command)
	if err != nil || len(parsed) == 0 {
		return nil, false
	}
	var targets []string
	opaque, effectiveDir := false, workDir
	for _, cmd := range parsed {
		expanded, err := UnwrapCommand(cmd)
		if err != nil {
			return nil, false
		}
		for _, sub := range expanded {
			if len(sub.Args) >= 2 && sub.Args[0] == "cd" && !strings.HasPrefix(sub.Args[1], "-") {
				nextDir := sub.Args[1]
				if !filepath.IsAbs(nextDir) && effectiveDir != "" {
					nextDir = filepath.Join(effectiveDir, nextDir)
				}
				effectiveDir = filepath.Clean(nextDir)
				continue
			}
			cmdTargets, cmdOpaque := extractWriteTargets(sub)
			for _, t := range cmdTargets {
				if effectiveDir != "" && effectiveDir != workDir && !filepath.IsAbs(t) && t != "." && t != "./" && !strings.HasPrefix(t, "~/") {
					t = filepath.Join(effectiveDir, t)
				}
				targets = append(targets, t)
			}
			opaque = opaque || cmdOpaque
		}
	}
	return targets, opaque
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

func extractFormatterWriteTargets(base string, args []string) ([]string, bool) {
	switch base {
	case "prettier":
		if !hasFlagBeforeDash(args, "-w", "--write") {
			return nil, false
		}
		pos := extractPositionalArgs(args, map[string]bool{"--config": true, "--ignore-path": true, "--parser": true, "--tab-width": true, "--print-width": true, "--plugin": true, "--cache-location": true, "--loglevel": true, "--stdin-filepath": true})
		return pos, len(pos) == 0
	case "biome":
		if !hasFlagBeforeDash(args, "--write", "--apply", "--apply-unsafe") {
			return nil, false
		}
		pos := extractPositionalArgs(args, map[string]bool{"--config-path": true, "--stdin-file-path": true, "--diagnostic-level": true, "--max-diagnostics": true, "--reporter": true, "--since": true})
		if len(pos) > 0 {
			if pos[0] != "format" && pos[0] != "check" && pos[0] != "lint" && pos[0] != "migrate" {
				return nil, false
			}
			pos = pos[1:]
		}
		return pos, len(pos) == 0
	case "eslint":
		targets := extractOutputFlagTargets(args, "-o", "--output-file")
		if !hasFlagBeforeDash(args, "--fix") {
			return targets, false
		}
		pos := extractPositionalArgs(args, map[string]bool{"-c": true, "--config": true, "--ext": true, "-f": true, "--format": true, "-o": true, "--output-file": true, "--fix-type": true, "--ignore-path": true, "--cache-location": true, "--parser": true, "--rule": true, "--plugin": true, "--max-warnings": true})
		return append(targets, pos...), len(pos) == 0
	case "sqlc":
		pos := extractPositionalArgs(args, map[string]bool{"-f": true, "--file": true})
		return nil, len(pos) > 0 && pos[0] == "generate"
	case "orval":
		if hasFlagBeforeDash(args, "-h", "--help", "-V", "--version") {
			return nil, false
		}
		return extractOutputFlagTargets(args, "-o", "--output"), true
	}
	return nil, false
}

func collectShellSyncTargets(root string, tracked map[string]TrackedFile, explicitTargets, allowedPaths []string, syncAllowedTracked bool, pre map[string]bool) map[string]string {
	canSync := func(rel string) bool {
		return !pre[rel] && (len(allowedPaths) == 0 || pathAllowedByScope(rel, allowedPaths))
	}
	refresh := make(map[string]string)
	addTracked := func(match func(string) bool) {
		for rel := range tracked {
			if match(rel) && canSync(rel) {
				if _, exists := refresh[rel]; !exists {
					refresh[rel] = ""
				}
			}
		}
	}
	for _, raw := range explicitTargets {
		switch trimmed := strings.TrimSpace(raw); {
		case trimmed == "":
		case trimmed == "." || trimmed == "./" || trimmed == "./...":
			addTracked(func(string) bool { return true })
		case strings.HasSuffix(trimmed, "/..."):
			pref := strings.TrimPrefix(strings.TrimSuffix(trimmed, "/..."), "./")
			addTracked(func(rel string) bool { return rel == pref || strings.HasPrefix(rel, pref+"/") })
		case strings.ContainsAny(trimmed, "*?["):
			pat := strings.TrimPrefix(filepath.ToSlash(trimmed), "./")
			addTracked(func(rel string) bool {
				if ok, _ := path.Match(pat, rel); ok {
					return true
				}
				before, _, hasDouble := strings.Cut(pat, "**")
				pref := strings.TrimSuffix(before, "/")
				return hasDouble && (pref == "" || rel == pref || strings.HasPrefix(rel, pref+"/"))
			})
		default:
			rel, abs, err := resolveSafeWorkPath(root, trimmed)
			if err != nil || !canSync(rel) {
				continue
			}
			if info, statErr := os.Lstat(abs); statErr == nil && info.IsDir() {
				addTracked(func(tRel string) bool { return tRel == rel || strings.HasPrefix(tRel, rel+"/") })
			} else {
				refresh[rel] = abs
			}
		}
	}
	if syncAllowedTracked {
		if len(allowedPaths) > 0 {
			addTracked(func(rel string) bool { return pathAllowedByScope(rel, allowedPaths) })
		} else {
			addTracked(func(string) bool { return true })
		}
	}
	return refresh
}
