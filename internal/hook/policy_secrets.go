package hook

import (
	"context"
	"path"
	"strings"
)

func checkUnwrappedSecrets(rawCmd string, unwrapped []ShellCommand) (PolicyDecision, bool) {
	for _, cmd := range unwrapped {
		if m, blocked := checkCommandSecrets(cmd); blocked {
			return deny(RuleSecretReadDenied, m.Reason), true
		}
	}
	m, matched, err := CheckContentSecrets(context.Background(), rawCmd)
	if err != nil {
		return deny(RuleSecretContentDenied, "secret detector unavailable; command denied fail-closed"), true
	}
	if matched {
		return deny(RuleSecretContentDenied, m.Reason), true
	}
	return PolicyDecision{}, false
}

func checkCommandSecrets(cmd ShellCommand) (SecretMatch, bool) {
	if m, blocked := checkEnvAssignSecrets(cmd.EnvAssigns); blocked {
		return m, true
	}
	if m, blocked := checkArgSecrets(cmd.Args); blocked {
		return m, true
	}
	if m, blocked := checkRedirectionSecrets(cmd.Redirections); blocked {
		return m, true
	}
	return checkInlineScriptSecrets(cmd.Args)
}

func checkEnvAssignSecrets(assigns []string) (SecretMatch, bool) {
	for _, assign := range assigns {
		_, val, ok := strings.Cut(assign, "=")
		if !ok {
			continue
		}
		if m, matched := CheckSensitivePath(val); matched {
			return m, true
		}
	}
	return SecretMatch{}, false
}

func checkArgSecrets(args []string) (SecretMatch, bool) {
	for _, arg := range args {
		if m, matched := CheckSensitivePath(arg); matched {
			return m, true
		}
	}
	return SecretMatch{}, false
}

func checkRedirectionSecrets(redirs []Redirection) (SecretMatch, bool) {
	for _, redir := range redirs {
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
	return SecretMatch{}, false
}

// checkInlineScriptSecrets scans inline interpreter script bodies (e.g. python3 -c "open('.env').read()")
// and sed scripts (e.g. sed '1r .env' main.go, sed 's/a/b/w .env' main.go).
func checkInlineScriptSecrets(args []string) (SecretMatch, bool) {
	if len(args) <= 1 {
		return SecretMatch{}, false
	}
	base := path.Base(args[0])
	if interpreterCommands[base] {
		return checkInterpreterArgSecrets(args[1:])
	}
	if base == "sed" {
		return checkSedSecrets(args[1:])
	}
	return SecretMatch{}, false
}

func checkInterpreterArgSecrets(args []string) (SecretMatch, bool) {
	for _, arg := range args {
		if m, matched := checkInlineTokenSecrets(arg); matched {
			return m, true
		}
	}
	return SecretMatch{}, false
}

func checkInlineTokenSecrets(script string) (SecretMatch, bool) {
	for _, frag := range splitInlineScriptTokens(script) {
		if m, matched := CheckSensitivePath(strings.TrimLeft(frag, "><=@")); matched {
			return m, true
		}
	}
	return SecretMatch{}, false
}

func checkSedSecrets(args []string) (SecretMatch, bool) {
	parsed := parseSedArgs(args)
	if m, matched := checkArgSecrets(parsed.scriptFiles); matched {
		return m, true
	}
	for _, sc := range parsed.scripts {
		if m, matched := checkSedScriptSecrets(sc); matched {
			return m, true
		}
	}
	return SecretMatch{}, false
}

func checkSedScriptSecrets(script string) (SecretMatch, bool) {
	info := inspectSedScript(script)
	if m, matched := checkArgSecrets(info.readTargets); matched {
		return m, true
	}
	if m, matched := checkArgSecrets(info.writeTargets); matched {
		return m, true
	}
	for _, body := range info.execBodies {
		if m, matched := checkInlineTokenSecrets(body); matched {
			return m, true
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
