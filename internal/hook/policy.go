package hook

import (
	"fmt"
	"os"
	"path"
	"strings"
)

// Phase represents the lifecycle phase under which a PreToolUse shell policy is evaluated.
type Phase string

const (
	PhaseSpec      Phase = "spec"
	PhaseReview    Phase = "review"
	PhaseImplement Phase = "implement"
)

const (
	RuleAllow                  = "allow"
	RuleInvalidPhase           = "invalid_phase"
	RuleInvalidCommand         = "invalid_command"
	RuleDynamicCommand         = "dynamic_command"
	RuleSecretReadDenied       = "secret_read_denied"
	RuleSecretContentDenied    = "secret_content_denied"
	RulePhaseReadOnly          = "phase_read_only"
	RuleProtectedContractPath  = "protected_contract_path"
	RuleWriteScopeDenied       = "write_scope_denied"
	RuleHarnessPerimeterDenied = "harness_perimeter_denied"
	RuleChiefReadOnly          = "chief_read_only"
	RuleRunHoldActive          = "run_hold_active"

	EnvCoordinatorRole   = "VRN_COORDINATOR_ROLE"
	CoordinatorRoleChief = "chief"
)

// PolicyInput captures the inputs needed to evaluate a shell PreToolUse policy decision.
type PolicyInput struct {
	Phase           Phase
	Command         string
	WorkDir         string
	BoundRoot       string
	AllowedPaths    []string
	CoordinatorRole string
	HoldActive      bool
}

// PolicyDecision is the deterministic, fail-closed result of EvaluatePreToolPolicy.
type PolicyDecision struct {
	Allowed bool
	Rule    string
	Reason  string
}

var (
	shellBypassBuiltins = map[string]bool{
		"eval":   true,
		"exec":   true,
		"source": true,
		".":      true,
	}

	dangerousEnvVars = map[string]bool{
		"LD_PRELOAD":            true,
		"LD_LIBRARY_PATH":       true,
		"DYLD_INSERT_LIBRARIES": true,
		"DYLD_LIBRARY_PATH":     true,
		"DYLD_FRAMEWORK_PATH":   true,
		"BASH_ENV":              true,
		"ENV":                   true,
		"GIT_EXTERNAL_DIFF":     true,
		"GIT_SSH":               true,
		"GIT_SSH_COMMAND":       true,
		"GIT_EXEC_PATH":         true,
		"GIT_CONFIG_PARAMETERS": true,
		"GIT_CONFIG_COUNT":      true,
		"GIT_PAGER":             true,
		"GIT_EDITOR":            true,
		"GIT_SEQUENCE_EDITOR":   true,
		"NODE_OPTIONS":          true,
		"PYTHONPATH":            true,
		"PERL5OPT":              true,
		"RUBYOPT":               true,
		"IFS":                   true,
		"PROMPT_COMMAND":        true,
		"VRN_ALLOW_DIRECT_MAIN": true,
		"VRN_HOOK_UNBOUND_MAIN": true,
		"VRN_COORDINATOR_ROLE":  true,
	}

	standardBinPrefixes = []string{
		"/bin/",
		"/usr/bin/",
		"/usr/local/bin/",
		"/opt/homebrew/bin/",
	}

	simpleReadOnlyCommands = map[string]bool{
		"ls":       true,
		"pwd":      true,
		"cat":      true,
		"head":     true,
		"tail":     true,
		"wc":       true,
		"grep":     true,
		"stat":     true,
		"file":     true,
		"which":    true,
		"dirname":  true,
		"basename": true,
		"realpath": true,
		"readlink": true,
		"cut":      true,
		"tr":       true,
		"jq":       true,
		"diff":     true,
		"cmp":      true,
		"tree":     true,
		"echo":     true,
		"printf":   true,
		"true":     true,
		"false":    true,
		"test":     true,
		"[":        true,
	}

	interpreterCommands = map[string]bool{
		"python":  true,
		"python3": true,
		"node":    true,
		"perl":    true,
		"ruby":    true,
		"php":     true,
		"lua":     true,
		"awk":     true,
		"gawk":    true,
		"mawk":    true,
	}

	findMutatingFlags = map[string]bool{
		"-exec":    true,
		"-execdir": true,
		"-ok":      true,
		"-okdir":   true,
		"-delete":  true,
		"-fprint":  true,
		"-fprint0": true,
		"-fprintf": true,
		"-fls":     true,
	}
)

// EvaluatePreToolPolicy evaluates a shell command against phase-aware PreToolUse
// security invariants using a strict fail-closed model.
func EvaluatePreToolPolicy(in PolicyInput) PolicyDecision {
	if dec, denied := validatePolicyPhase(in.Phase); denied {
		return dec
	}
	scoped, dec, denied := parseAndUnwrapScopedCommand(in.Command)
	if denied {
		return dec
	}
	// Invariant 1: Reject dynamic command names and shell bypass builtins fail-closed.
	if dec, denied := checkDynamicCommandsScoped(scoped); denied {
		return dec
	}
	// Invariant 2: Unconditionally deny sensitive file access and embedded secrets in ALL phases.
	if dec, denied := checkScopedSecrets(in.Command, scoped, in.WorkDir, in.BoundRoot); denied {
		return dec
	}
	// Invariant 2b: Unconditionally protect harness perimeter (operator ctx commands,
	// bypass env vars, and harness config/rules/skills/.git/hooks files) in ALL phases.
	if dec, denied := checkScopedHarnessPerimeter(in.Command, scoped, in.WorkDir, in.BoundRoot); denied {
		return dec
	}
	// Invariant 2c: Chief Coordinator role (VRN_COORDINATOR_ROLE=chief) is strictly read-only fail-closed in all phases.
	if isChiefCoordinatorRole(in.CoordinatorRole) {
		return evaluateChiefPolicyScoped(scoped)
	}
	// Invariant 2d: Active operator hold (ADR-0062/0063) enforces fail-closed read-only mode.
	if in.HoldActive {
		if dec := evaluateReadOnlyPhasePolicyScoped(in.Phase, scoped); !dec.Allowed {
			return deny(RuleRunHoldActive, "активен hold запуска (hold_active=true): "+dec.Reason)
		}
		return allow("read-only command allowed while run hold is active")
	}
	// Invariant 3: Phases spec and review allow strictly read-only commands and vrn-agent.
	if in.Phase == PhaseSpec || in.Phase == PhaseReview {
		return evaluateReadOnlyPhasePolicyScoped(in.Phase, scoped)
	}
	// Invariant 4: Phase implement protects contract paths and enforces AllowedPaths write scope.
	return evaluateImplementPhasePolicyScoped(scoped, in.WorkDir, in.BoundRoot, in.AllowedPaths)
}

func validatePolicyPhase(phase Phase) (PolicyDecision, bool) {
	switch phase {
	case PhaseSpec, PhaseReview, PhaseImplement:
		return PolicyDecision{}, false
	default:
		return deny(RuleInvalidPhase, fmt.Sprintf("unknown phase %q", phase)), true
	}
}

func parseAndUnwrapScopedCommand(rawCmd string) ([]scopedCommand, PolicyDecision, bool) {
	if strings.TrimSpace(rawCmd) == "" {
		return nil, deny(RuleInvalidCommand, "empty shell command"), true
	}
	alloc := newScopeIDAlloc()
	parsed, err := tokenizeShellScoped(rawCmd, 0, alloc)
	if err != nil {
		return nil, deny(RuleInvalidCommand, err.Error()), true
	}
	if len(parsed) == 0 {
		return nil, deny(RuleInvalidCommand, "no command parsed"), true
	}
	unwrapped := make([]scopedCommand, 0, len(parsed))
	for _, sc := range parsed {
		expanded, err := unwrapScopedCommand(sc, 0, alloc)
		if err != nil {
			return nil, deny(RuleInvalidCommand, err.Error()), true
		}
		unwrapped = append(unwrapped, expanded...)
	}
	if len(unwrapped) == 0 {
		return nil, deny(RuleInvalidCommand, "no command after unwrapping"), true
	}
	return unwrapped, PolicyDecision{}, false
}

func parseAndUnwrapScopedForOperatorCtx(rawCmd string) ([]scopedCommand, string, bool) {
	alloc := newScopeIDAlloc()
	parsed, err := tokenizeShellScoped(rawCmd, 0, alloc)
	if err != nil {
		return nil, fmt.Sprintf("не удалось разобрать shell-команду (%v); выполнение отклонено fail-closed", err), true
	}
	if len(parsed) == 0 {
		return nil, "не удалось выделить shell-команду; выполнение отклонено fail-closed", true
	}
	unwrapped := make([]scopedCommand, 0, len(parsed))
	for _, sc := range parsed {
		expanded, err := unwrapScopedCommand(sc, 0, alloc)
		if err != nil {
			return nil, fmt.Sprintf("не удалось развернуть обёртку shell-команды (%v); выполнение отклонено fail-closed", err), true
		}
		unwrapped = append(unwrapped, expanded...)
	}
	return unwrapped, "", false
}

func extractShellCommands(scoped []scopedCommand) []ShellCommand {
	out := make([]ShellCommand, 0, len(scoped))
	for _, sc := range scoped {
		if !sc.isDirInit {
			out = append(out, sc.cmd)
		}
	}
	return out
}

func checkDynamicCommandsScoped(scoped []scopedCommand) (PolicyDecision, bool) {
	for _, sc := range scoped {
		if sc.isDirInit || len(sc.cmd.Args) == 0 {
			continue
		}
		prog := sc.cmd.Args[0]
		if strings.ContainsAny(prog, "$`") {
			return deny(RuleDynamicCommand, fmt.Sprintf("dynamic command name %q is not allowed", prog)), true
		}
		if shellBypassBuiltins[prog] {
			return deny(RuleDynamicCommand, fmt.Sprintf("shell bypass builtin %q is not allowed", prog)), true
		}
	}
	return PolicyDecision{}, false
}

func checkScopedSecrets(rawCmd string, scoped []scopedCommand, workDir, boundRoot string) (PolicyDecision, bool) {
	tracker := newDirScopeTracker(workDir, boundRoot)
	for _, sc := range scoped {
		tracker.syncScope(sc.scopePath)
		if sc.isDirInit {
			tracker.current().applyWrapperDirs(sc.wrapperDirs)
			continue
		}
		cmdState := tracker.current().clone()
		cmdState.applyWrapperDirs(sc.wrapperDirs)
		if dir := cmdState.checkDir(); dir != "" {
			if m, blocked := checkCommandSecretsWithDir(sc.cmd, dir, cmdState.chroot); blocked {
				return deny(RuleSecretReadDenied, m.Reason), true
			}
		}
		if isDirChangeCommand(sc.cmd) && len(sc.wrapperDirs) == 0 {
			tracker.current().applyDirChange(sc.cmd.Args)
		}
	}
	return checkUnwrappedSecrets(rawCmd, extractShellCommands(scoped))
}

func checkScopedHarnessPerimeter(rawCmd string, scoped []scopedCommand, workDir, boundRoot string) (PolicyDecision, bool) {
	if reason, blocked := checkHarnessBypassEnv(rawCmd, extractShellCommands(scoped)); blocked {
		return deny(RuleHarnessPerimeterDenied, reason), true
	}
	if reason, blocked := checkScopedHarnessPerimeterCommands(scoped, workDir, boundRoot); blocked {
		return deny(RuleHarnessPerimeterDenied, reason), true
	}
	return PolicyDecision{}, false
}

func checkScopedHarnessPerimeterCommands(scoped []scopedCommand, workDir, boundRoot string) (string, bool) {
	tracker := newDirScopeTracker(workDir, boundRoot)
	for _, sc := range scoped {
		tracker.syncScope(sc.scopePath)
		if sc.isDirInit {
			tracker.current().applyWrapperDirs(sc.wrapperDirs)
			continue
		}
		if reason, blocked := checkCommandHarnessPerimeter(sc.cmd); blocked {
			return reason, true
		}
		cmdState := tracker.current().clone()
		cmdState.applyWrapperDirs(sc.wrapperDirs)
		if dir := cmdState.checkDir(); dir != "" || cmdState.chroot {
			if reason, blocked := checkCommandHarnessPerimeterWithDir(sc.cmd, dir, cmdState.chroot); blocked {
				return reason, true
			}
		}
		if isDirChangeCommand(sc.cmd) && len(sc.wrapperDirs) == 0 {
			tracker.current().applyDirChange(sc.cmd.Args)
		}
	}
	return "", false
}

func evaluateChiefPolicyScoped(scoped []scopedCommand) PolicyDecision {
	for _, sc := range scoped {
		if sc.isDirInit {
			continue
		}
		if ok, reason := isChiefReadOnlyCommand(sc.cmd); !ok {
			return deny(RuleChiefReadOnly, "VRN_COORDINATOR_ROLE=chief: "+reason)
		}
	}
	return allow("read-only command allowed for chief coordinator")
}

func evaluateReadOnlyPhasePolicyScoped(phase Phase, scoped []scopedCommand) PolicyDecision {
	for _, sc := range scoped {
		if sc.isDirInit {
			continue
		}
		if ok, reason := isReadOnlyCommand(sc.cmd); !ok {
			return deny(RulePhaseReadOnly, reason)
		}
	}
	return allow("read-only command allowed in " + string(phase) + " phase")
}

func evaluateImplementPhasePolicyScoped(scoped []scopedCommand, workDir, boundRoot string, allowedPaths []string) PolicyDecision {
	tracker := newDirScopeTracker(workDir, boundRoot)
	for _, sc := range scoped {
		tracker.syncScope(sc.scopePath)
		if sc.isDirInit {
			tracker.current().applyWrapperDirs(sc.wrapperDirs)
			continue
		}
		cmdState := tracker.current().clone()
		cmdState.applyWrapperDirs(sc.wrapperDirs)
		if isDirChangeCommand(sc.cmd) {
			if len(sc.cmd.Redirections) > 0 {
				if dec, denied := checkImplementWrites(sc.cmd, cmdState, allowedPaths); denied {
					return dec
				}
			}
			if cmdState.chroot {
				return deny(RuleWriteScopeDenied, "sudo chroot (-R/--chroot) is not allowed in implement phase")
			}
			if len(sc.wrapperDirs) == 0 {
				tracker.current().applyDirChange(sc.cmd.Args)
			}
			continue
		}
		if dec, denied := checkImplementWrites(sc.cmd, cmdState, allowedPaths); denied {
			return dec
		}
		if cmdState.chroot {
			return deny(RuleWriteScopeDenied, "sudo chroot (-R/--chroot) is not allowed in implement phase")
		}
	}
	return allow("command allowed in implement phase")
}

func allow(reason string) PolicyDecision {
	return PolicyDecision{
		Allowed: true,
		Rule:    RuleAllow,
		Reason:  reason,
	}
}

func deny(rule, reason string) PolicyDecision {
	return PolicyDecision{
		Allowed: false,
		Rule:    rule,
		Reason:  reason,
	}
}

func isCtxAgentCommand(args []string) bool {
	if len(args) == 0 {
		return false
	}
	if _, blocked := checkOperatorCtxArgs(args); blocked {
		return false
	}
	prog := args[0]
	cleaned := path.Clean(prog)
	base := path.Base(cleaned)

	if base == "vrn-agent" {
		if cleaned == "vrn-agent" || cleaned == "bin/vrn-agent" || strings.HasPrefix(prog, "/") {
			return true
		}
		return false
	}

	if base == "vrn" && len(args) >= 2 && args[1] == "agent" {
		if cleaned == "vrn" || cleaned == "bin/vrn" || strings.HasPrefix(prog, "/") {
			return true
		}
	}
	return false
}

// CheckHarnessPerimeterPath reports whether rawPath points to a protected harness
// configuration, rules, or skill file that an agent MUST NOT modify.
func CheckHarnessPerimeterPath(rawPath string) (string, bool) {
	trimmed := strings.TrimSpace(rawPath)
	if trimmed == "" {
		return "", false
	}
	candidates := []string{strings.ReplaceAll(trimmed, "\\", "/")}
	if deob := deobfuscateShellToken(trimmed); deob != trimmed {
		candidates = append(candidates, strings.ReplaceAll(deob, "\\", "/"))
	}
	for _, cand := range candidates {
		if reason, blocked := matchHarnessPerimeterNorm(cand); blocked {
			return reason, true
		}
	}
	return "", false
}

func matchHarnessPerimeterNorm(raw string) (string, bool) {
	norm := strings.ToLower(path.Clean(raw))
	norm = strings.TrimPrefix(norm, "./")

	checkSuffix := func(target string) bool {
		return norm == target || strings.HasSuffix(norm, "/"+target)
	}
	checkDir := func(dir string) bool {
		return norm == dir ||
			strings.HasPrefix(norm, dir+"/") ||
			strings.HasSuffix(norm, "/"+dir) ||
			strings.Contains(norm, "/"+dir+"/")
	}

	switch {
	case checkSuffix(".agents/hooks.json"):
		return "изменение .agents/hooks.json запрещено для агента (периметр harness)", true
	case checkSuffix(".codex/hooks.json"):
		return "изменение .codex/hooks.json запрещено для агента (периметр harness)", true
	case checkSuffix(".codex/rules/vrn.rules"):
		return "изменение .codex/rules/vrn.rules запрещено для агента (периметр harness)", true
	case checkDir(".codex/skills/vernier"):
		return "изменение установленного навыка .codex/skills/vernier запрещено для агента (периметр harness)", true
	case checkDir(".vernier/prompts"):
		return "изменение каталога промптов .vernier/prompts запрещено для агента (периметр harness)", true
	case checkDir(".gemini/config/skills/vernier"):
		return "изменение установленного навыка .gemini/config/skills/vernier запрещено для агента (периметр harness)", true
	case checkDir(".git/hooks"):
		return "изменение .git/hooks запрещено для агента (периметр harness)", true
	default:
		return "", false
	}
}

func checkHarnessBypassEnv(rawCmd string, unwrapped []ShellCommand) (string, bool) {
	const msg = "переменные обхода VRN_ALLOW_DIRECT_MAIN и VRN_HOOK_UNBOUND_MAIN запрещены для агента (периметр harness)"
	if strings.Contains(rawCmd, "VRN_ALLOW_DIRECT_MAIN") || strings.Contains(rawCmd, "VRN_HOOK_UNBOUND_MAIN") {
		return msg, true
	}
	for _, cmd := range unwrapped {
		for _, assign := range cmd.EnvAssigns {
			if strings.Contains(assign, "VRN_ALLOW_DIRECT_MAIN") || strings.Contains(assign, "VRN_HOOK_UNBOUND_MAIN") {
				return msg, true
			}
		}
		for _, arg := range cmd.Args {
			if strings.Contains(arg, "VRN_ALLOW_DIRECT_MAIN") || strings.Contains(arg, "VRN_HOOK_UNBOUND_MAIN") {
				return msg, true
			}
		}
	}
	return "", false
}

// CheckOperatorCtxCommand parses a shell command line and reports whether any
// command in it invokes an operator-only `vrn` operation or writes to a harness perimeter file.
// Unparseable or un-unwrappable commands fail closed.
func CheckOperatorCtxCommand(rawCmd string) (string, bool) {
	if strings.TrimSpace(rawCmd) == "" {
		return "", false
	}
	if reason, blocked := checkHarnessBypassEnv(rawCmd, nil); blocked {
		return reason, true
	}
	scoped, reason, blocked := parseAndUnwrapScopedForOperatorCtx(rawCmd)
	if blocked {
		return reason, true
	}
	return checkScopedHarnessPerimeterCommands(scoped, "", "")
}

func checkOperatorCtxShellCommand(cmd ShellCommand) (string, bool) {
	return checkOperatorCtxArgs(cmd.Args)
}

func skipCtxPortFlags(rest []string) []string {
	for len(rest) > 0 && strings.HasPrefix(rest[0], "-") {
		k, _, hasEq := strings.Cut(strings.TrimPrefix(strings.TrimPrefix(rest[0], "-"), "-"), "=")
		switch k {
		case "port", "server", "project", "remote-project", "token", "ca-cert", "profile", "remote-profile", "lang":
			if hasEq {
				rest = rest[1:]
				continue
			}
			if len(rest) >= 2 {
				rest = rest[2:]
				continue
			}
		}
		return rest
	}
	return rest
}

func checkOperatorCtxArgs(args []string) (string, bool) {
	if len(args) == 0 {
		return "", false
	}
	base := path.Base(path.Clean(strings.ReplaceAll(args[0], "\\", "/")))
	if base != "vrn" && base != "vrn-agent" {
		return "", false
	}
	rest := skipCtxPortFlags(args[1:])
	if len(rest) == 0 {
		return "", false
	}
	// Unwrap optional `agent` subcommand so `vrn agent setup` / `vrn agent worktree prune` are also caught.
	if base == "vrn" && rest[0] == "agent" {
		rest = skipCtxPortFlags(rest[1:])
		if len(rest) == 0 {
			return "", false
		}
	}

	sub := rest[0]
	switch sub {
	case "setup", "init", "hook", "backup", "desk", "demo", "pair", "close", "open", "status", "login", "logout":
		return fmt.Sprintf("операторская команда \"vrn %s\" запрещена для агента (периметр harness)", sub), true
	case "worktree":
		for _, a := range rest[1:] {
			if a == "prune" || a == "-prune" || a == "--prune" {
				return `операторская команда "vrn worktree prune" запрещена для агента (периметр harness)`, true
			}
		}
	}
	return "", false
}

func isChiefCoordinatorRole(explicit string) bool {
	role := strings.TrimSpace(explicit)
	if role == "" {
		role = strings.TrimSpace(os.Getenv(EnvCoordinatorRole))
	}
	return strings.EqualFold(role, CoordinatorRoleChief)
}

func isStandardBinPath(prog string) bool {
	cleaned := path.Clean(prog)
	for _, pref := range standardBinPrefixes {
		if strings.HasPrefix(cleaned, pref) && !strings.Contains(strings.TrimPrefix(cleaned, pref), "/") {
			return true
		}
	}
	return false
}
