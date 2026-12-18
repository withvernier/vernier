package hook

import (
	"context"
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

	EnvCoordinatorRole   = "VRN_COORDINATOR_ROLE"
	CoordinatorRoleChief = "chief"
)

// PolicyInput captures the inputs needed to evaluate a shell PreToolUse policy decision.
type PolicyInput struct {
	Phase           Phase
	Command         string
	WorkDir         string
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
	switch in.Phase {
	case PhaseSpec, PhaseReview, PhaseImplement:
	default:
		return deny(RuleInvalidPhase, fmt.Sprintf("unknown phase %q", in.Phase))
	}

	if strings.TrimSpace(in.Command) == "" {
		return deny(RuleInvalidCommand, "empty shell command")
	}

	parsed, err := TokenizeShell(in.Command)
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

	// Invariant 1: Reject dynamic command names and shell bypass builtins fail-closed.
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

	// Invariant 2: Unconditionally deny sensitive file access and embedded secrets in ALL phases.
	for _, cmd := range unwrapped {
		if m, blocked := checkCommandSecrets(cmd); blocked {
			return deny(RuleSecretReadDenied, m.Reason)
		}
	}
	if m, matched, err := CheckContentSecrets(context.Background(), in.Command); err != nil {
		return deny(RuleSecretContentDenied, "secret detector unavailable; command denied fail-closed")
	} else if matched {
		return deny(RuleSecretContentDenied, m.Reason)
	}

	// Invariant 2b: Unconditionally protect harness perimeter (operator ctx commands,
	// bypass env vars, and harness config/rules/skills/.git/hooks files) in ALL phases.
	if reason, blocked := checkHarnessBypassEnv(in.Command, unwrapped); blocked {
		return deny(RuleHarnessPerimeterDenied, reason)
	}
	for _, cmd := range unwrapped {
		if reason, blocked := checkCommandHarnessPerimeter(cmd); blocked {
			return deny(RuleHarnessPerimeterDenied, reason)
		}
	}

	// Invariant 2c: Chief Coordinator role (VRN_COORDINATOR_ROLE=chief) is strictly read-only fail-closed in all phases.
	if isChiefCoordinatorRole(in.CoordinatorRole) {
		for _, cmd := range unwrapped {
			if ok, reason := isChiefReadOnlyCommand(cmd); !ok {
				return deny(RuleChiefReadOnly, "VRN_COORDINATOR_ROLE=chief: "+reason)
			}
		}
		return allow("read-only command allowed for chief coordinator")
	}

	// Invariant 3: Phases spec and review allow strictly read-only commands and vrn-agent.
	if in.Phase == PhaseSpec || in.Phase == PhaseReview {
		for _, cmd := range unwrapped {
			ok, reason := isReadOnlyCommand(cmd)
			if !ok {
				return deny(RulePhaseReadOnly, reason)
			}
		}
		return allow("read-only command allowed in " + string(in.Phase) + " phase")
	}

	// Invariant 4: Phase implement protects contract paths and enforces AllowedPaths write scope.
	for _, cmd := range unwrapped {
		if dec, denied := checkImplementWrites(cmd, in.WorkDir, in.AllowedPaths); denied {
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

func checkCommandSecrets(cmd ShellCommand) (SecretMatch, bool) {
	for _, assign := range cmd.EnvAssigns {
		if _, val, ok := strings.Cut(assign, "="); ok {
			if m, matched := CheckSensitivePath(val); matched {
				return m, true
			}
		}
	}

	for _, arg := range cmd.Args {
		if m, matched := CheckSensitivePath(arg); matched {
			return m, true
		}
	}

	for _, redir := range cmd.Redirections {
		if redir.Op == "<<" || redir.Op == "<<-" || redir.Op == "<<<" {
			continue
		}
		if m, matched := CheckSensitivePath(redir.Target); matched {
			return m, true
		}
		if redir.Raw != redir.Target {
			if m, matched := CheckSensitivePath(redir.Raw); matched {
				return m, true
			}
		}
	}

	// Also scan inline interpreter script bodies (e.g. python3 -c "open('.env').read()")
	// and sed scripts (e.g. sed '1r .env' main.go, sed 's/a/b/w .env' main.go).
	if len(cmd.Args) > 1 {
		base := path.Base(cmd.Args[0])
		if interpreterCommands[base] {
			for _, arg := range cmd.Args[1:] {
				for _, frag := range splitInlineScriptTokens(arg) {
					if m, matched := CheckSensitivePath(strings.TrimLeft(frag, "><=@")); matched {
						return m, true
					}
				}
			}
		} else if base == "sed" {
			parsed := parseSedArgs(cmd.Args[1:])
			for _, f := range parsed.scriptFiles {
				if m, matched := CheckSensitivePath(f); matched {
					return m, true
				}
			}
			for _, sc := range parsed.scripts {
				info := inspectSedScript(sc)
				for _, t := range append(append([]string(nil), info.readTargets...), info.writeTargets...) {
					if m, matched := CheckSensitivePath(t); matched {
						return m, true
					}
				}
				for _, body := range info.execBodies {
					for _, frag := range splitInlineScriptTokens(body) {
						if m, matched := CheckSensitivePath(strings.TrimLeft(frag, "><=@")); matched {
							return m, true
						}
					}
				}
			}
		}
	}

	return SecretMatch{}, false
}

func splitInlineScriptTokens(script string) []string {
	return strings.FieldsFunc(script, func(r rune) bool {
		switch r {
		case ' ', '\t', '\n', '\r', '\'', '"', '(', ')', '[', ']', '{', '}', ',', ';', '`':
			return true
		default:
			return false
		}
	})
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
	for len(rest) > 0 {
		a := rest[0]
		if a == "-port" || a == "--port" {
			if len(rest) >= 2 {
				rest = rest[2:]
				continue
			}
			break
		}
		if strings.HasPrefix(a, "-port=") || strings.HasPrefix(a, "--port=") {
			rest = rest[1:]
			continue
		}
		break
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
	case "setup", "init", "hook", "backup", "desk", "pair", "close", "open", "status":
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
