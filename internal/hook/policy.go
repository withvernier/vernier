package hook

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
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
	unwrapped, dec, denied := parseAndUnwrapCommand(in.Command)
	if denied {
		return dec
	}
	// Invariant 1: Reject dynamic command names and shell bypass builtins fail-closed.
	if dec, denied := checkDynamicCommands(unwrapped); denied {
		return dec
	}
	// Invariant 2: Unconditionally deny sensitive file access and embedded secrets in ALL phases.
	if dec, denied := checkUnwrappedSecrets(in.Command, unwrapped); denied {
		return dec
	}
	// Invariant 2b: Unconditionally protect harness perimeter (operator ctx commands,
	// bypass env vars, and harness config/rules/skills/.git/hooks files) in ALL phases.
	if dec, denied := checkUnwrappedHarnessPerimeter(in.Command, unwrapped); denied {
		return dec
	}
	// Invariant 2c: Chief Coordinator role (VRN_COORDINATOR_ROLE=chief) is strictly read-only fail-closed in all phases.
	if isChiefCoordinatorRole(in.CoordinatorRole) {
		return evaluateChiefPolicy(unwrapped)
	}
	// Invariant 3: Phases spec and review allow strictly read-only commands and vrn-agent.
	if in.Phase == PhaseSpec || in.Phase == PhaseReview {
		return evaluateReadOnlyPhasePolicy(in.Phase, unwrapped)
	}
	// Invariant 4: Phase implement protects contract paths and enforces AllowedPaths write scope.
	return evaluateImplementPhasePolicy(unwrapped, in.WorkDir, in.BoundRoot, in.AllowedPaths)
}

func validatePolicyPhase(phase Phase) (PolicyDecision, bool) {
	switch phase {
	case PhaseSpec, PhaseReview, PhaseImplement:
		return PolicyDecision{}, false
	default:
		return deny(RuleInvalidPhase, fmt.Sprintf("unknown phase %q", phase)), true
	}
}

func parseAndUnwrapCommand(rawCmd string) ([]ShellCommand, PolicyDecision, bool) {
	if strings.TrimSpace(rawCmd) == "" {
		return nil, deny(RuleInvalidCommand, "empty shell command"), true
	}
	parsed, err := TokenizeShell(rawCmd)
	if err != nil {
		return nil, deny(RuleInvalidCommand, err.Error()), true
	}
	if len(parsed) == 0 {
		return nil, deny(RuleInvalidCommand, "no command parsed"), true
	}
	unwrapped := make([]ShellCommand, 0, len(parsed))
	for _, cmd := range parsed {
		expanded, err := UnwrapCommand(cmd)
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

func checkDynamicCommands(unwrapped []ShellCommand) (PolicyDecision, bool) {
	for _, cmd := range unwrapped {
		if len(cmd.Args) == 0 {
			continue
		}
		prog := cmd.Args[0]
		if strings.ContainsAny(prog, "$`") {
			return deny(RuleDynamicCommand, fmt.Sprintf("dynamic command name %q is not allowed", prog)), true
		}
		if shellBypassBuiltins[prog] {
			return deny(RuleDynamicCommand, fmt.Sprintf("shell bypass builtin %q is not allowed", prog)), true
		}
	}
	return PolicyDecision{}, false
}

func checkUnwrappedHarnessPerimeter(rawCmd string, unwrapped []ShellCommand) (PolicyDecision, bool) {
	if reason, blocked := checkHarnessBypassEnv(rawCmd, unwrapped); blocked {
		return deny(RuleHarnessPerimeterDenied, reason), true
	}
	for _, cmd := range unwrapped {
		if reason, blocked := checkCommandHarnessPerimeter(cmd); blocked {
			return deny(RuleHarnessPerimeterDenied, reason), true
		}
	}
	return PolicyDecision{}, false
}

func evaluateChiefPolicy(unwrapped []ShellCommand) PolicyDecision {
	for _, cmd := range unwrapped {
		if ok, reason := isChiefReadOnlyCommand(cmd); !ok {
			return deny(RuleChiefReadOnly, "VRN_COORDINATOR_ROLE=chief: "+reason)
		}
	}
	return allow("read-only command allowed for chief coordinator")
}

func evaluateReadOnlyPhasePolicy(phase Phase, unwrapped []ShellCommand) PolicyDecision {
	for _, cmd := range unwrapped {
		if ok, reason := isReadOnlyCommand(cmd); !ok {
			return deny(RulePhaseReadOnly, reason)
		}
	}
	return allow("read-only command allowed in " + string(phase) + " phase")
}

type dirStackEntry struct {
	dir     string
	unknown bool
}

type shellDirState struct {
	boundRoot, effectiveDir string
	stack                   []dirStackEntry
	unknown                 bool
	savedSub                *shellDirState
}

func newShellDirState(workDir, boundRoot string) shellDirState {
	wd, br := strings.TrimSpace(workDir), strings.TrimSpace(boundRoot)
	if br == "" {
		br = wd
	} else if wd == "" {
		wd = br
	}
	if br != "" {
		br, wd = filepath.Clean(br), filepath.Clean(wd)
	}
	return shellDirState{boundRoot: br, effectiveDir: wd}
}

func (s *shellDirState) applyDirChange(args []string) {
	base := path.Base(args[0])
	if base == "popd" {
		if len(args) > 1 || len(s.stack) == 0 {
			s.unknown = true
			return
		}
		top := s.stack[len(s.stack)-1]
		s.stack, s.effectiveDir, s.unknown = s.stack[:len(s.stack)-1], top.dir, top.unknown
		return
	}
	if base == "pushd" {
		s.stack = append(s.stack, dirStackEntry{dir: s.effectiveDir, unknown: s.unknown})
	}
	var pos []string
	endOpts := false
	for _, a := range args[1:] {
		if !endOpts && a == "--" {
			endOpts = true
		} else if !endOpts && len(a) > 1 && (a[0] == '-' || a[0] == '+') {
			if a != "-L" && a != "-P" && a != "-e" && a != "-@" {
				s.unknown = true
				return
			}
		} else {
			pos = append(pos, a)
		}
	}
	if len(pos) != 1 || pos[0] == "-" {
		s.unknown = true
		return
	}
	s.cdTo(pos[0])
}

func (s *shellDirState) cdTo(target string) {
	norm := NormalizeTokenPath(strings.TrimSpace(target))
	if norm == "" || norm == "~" || strings.HasPrefix(norm, "~/") || strings.ContainsAny(norm, "$`\x00") {
		s.unknown = true
		return
	}
	if strings.HasPrefix(norm, "/") {
		s.effectiveDir, s.unknown = filepath.Clean(norm), false
		return
	}
	if s.unknown {
		return
	}
	if s.boundRoot != "" {
		s.effectiveDir = filepath.Clean(filepath.Join(s.effectiveDir, filepath.FromSlash(norm)))
		return
	}
	if joined := path.Clean(path.Join(s.effectiveDir, norm)); joined == "." {
		s.effectiveDir = ""
	} else {
		s.effectiveDir = joined
	}
}

func evaluateImplementPhasePolicy(unwrapped []ShellCommand, workDir, boundRoot string, allowedPaths []string) PolicyDecision {
	dirState := newShellDirState(workDir, boundRoot)
	for _, cmd := range unwrapped {
		if !cmd.HasSubshell && dirState.savedSub != nil {
			dirState = *dirState.savedSub
		}
		if len(cmd.Args) > 0 && (path.Base(cmd.Args[0]) == "cd" || path.Base(cmd.Args[0]) == "pushd" || path.Base(cmd.Args[0]) == "popd") {
			if len(cmd.Redirections) > 0 {
				if dec, denied := checkImplementWrites(cmd, dirState, allowedPaths); denied {
					return dec
				}
			}
			if cmd.HasSubshell && dirState.savedSub == nil {
				snap := dirState
				snap.savedSub = nil
				snap.stack = append([]dirStackEntry(nil), dirState.stack...)
				dirState.savedSub = &snap
			}
			dirState.applyDirChange(cmd.Args)
			continue
		}
		if dec, denied := checkImplementWrites(cmd, dirState, allowedPaths); denied {
			return dec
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
	parsed, err := TokenizeShell(rawCmd)
	if err != nil {
		return fmt.Sprintf("не удалось разобрать shell-команду (%v); выполнение отклонено fail-closed", err), true
	}
	if len(parsed) == 0 {
		return "не удалось выделить shell-команду; выполнение отклонено fail-closed", true
	}
	for _, cmd := range parsed {
		expanded, err := UnwrapCommand(cmd)
		if err != nil {
			return fmt.Sprintf("не удалось развернуть обёртку shell-команды (%v); выполнение отклонено fail-closed", err), true
		}
		for _, sub := range expanded {
			if reason, blocked := checkCommandHarnessPerimeter(sub); blocked {
				return reason, true
			}
		}
	}
	return "", false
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
