package hook

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
)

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
