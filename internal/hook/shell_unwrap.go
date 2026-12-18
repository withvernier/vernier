package hook

import (
	"errors"
	"fmt"
	"path"
	"strings"
)

// UnwrapCommand iteratively strips known shell wrappers (env including -S, sudo,
// command, builtin, nohup, nice, time, timeout, stdbuf, xargs, and nested
// sh/bash/zsh/dash -c) up to maxUnwrapSteps. Exceeding the depth limit or
// encountering unparseable wrapper flags fails closed with an error.
func UnwrapCommand(cmd ShellCommand) ([]ShellCommand, error) {
	return unwrapCommand(cmd, 0)
}

func unwrapCommand(cmd ShellCommand, steps int) ([]ShellCommand, error) {
	cur := cloneShellCommand(cmd)

	for {
		// Strip any leading KEY=VALUE assignments from Args into EnvAssigns.
		for len(cur.Args) > 0 && isEnvAssignmentArg(cur.Args[0]) {
			cur.EnvAssigns = append(cur.EnvAssigns, cur.Args[0])
			cur.Args = cur.Args[1:]
		}
		if len(cur.Args) == 0 {
			return []ShellCommand{cur}, nil
		}

		base := path.Base(cur.Args[0])
		if !isKnownWrapper(base) {
			return []ShellCommand{cur}, nil
		}
		if steps >= maxUnwrapSteps {
			return nil, fmt.Errorf("wrapper unwrap depth exceeded (%d)", maxUnwrapSteps)
		}

		if base == "env" || isShellBinary(base) {
			expanded, unwrapped, err := unwrapMultiWrapper(cur, base, steps+1)
			if err != nil {
				return nil, err
			}
			if !unwrapped {
				return []ShellCommand{cur}, nil
			}
			if base == "env" && len(expanded) == 1 {
				cur = expanded[0]
				steps++
				continue
			}
			return unwrapAll(expanded, steps+1)
		}

		next, unwrapped, err := unwrapSingleWrapper(cur, base)
		if err != nil {
			return nil, err
		}
		if !unwrapped {
			return []ShellCommand{cur}, nil
		}
		cur = next
		steps++
	}
}

func isShellBinary(base string) bool {
	switch base {
	case "sh", "bash", "zsh", "dash", "ash", "ksh":
		return true
	default:
		return false
	}
}

func isKnownWrapper(base string) bool {
	if isShellBinary(base) {
		return true
	}
	switch base {
	case "env", "sudo", "command", "builtin", "nohup", "nice", "time", "timeout", "stdbuf", "xargs":
		return true
	default:
		return false
	}
}

func unwrapMultiWrapper(cur ShellCommand, base string, nextDepth int) ([]ShellCommand, bool, error) {
	if base == "env" {
		return unwrapEnv(cur, nextDepth)
	}
	return unwrapShellC(cur, base, nextDepth)
}

func unwrapAll(cmds []ShellCommand, steps int) ([]ShellCommand, error) {
	var out []ShellCommand
	for _, sub := range cmds {
		res, err := unwrapCommand(sub, steps)
		if err != nil {
			return nil, err
		}
		out = append(out, res...)
	}
	return out, nil
}

func unwrapSingleWrapper(cur ShellCommand, base string) (ShellCommand, bool, error) {
	switch base {
	case "sudo":
		return unwrapSudo(cur)
	case "nice":
		return unwrapNice(cur)
	case "command":
		next, err := unwrapCommandWrapper(cur)
		return next, err == nil, err
	case "builtin":
		next, err := unwrapBuiltin(cur)
		return next, err == nil, err
	case "nohup":
		next, err := unwrapNohup(cur)
		return next, err == nil, err
	case "time":
		next, err := unwrapTime(cur)
		return next, err == nil, err
	case "timeout":
		next, err := unwrapTimeout(cur)
		return next, err == nil, err
	case "stdbuf":
		next, err := unwrapStdbuf(cur)
		return next, err == nil, err
	case "xargs":
		next, err := unwrapXargs(cur)
		return next, err == nil, err
	default:
		return cur, false, nil
	}
}

func cloneShellCommand(cmd ShellCommand) ShellCommand {
	c := ShellCommand{
		Raw:         cmd.Raw,
		HasSubshell: cmd.HasSubshell,
	}
	if len(cmd.EnvAssigns) > 0 {
		c.EnvAssigns = append([]string(nil), cmd.EnvAssigns...)
	}
	if len(cmd.Args) > 0 {
		c.Args = append([]string(nil), cmd.Args...)
	}
	if len(cmd.Redirections) > 0 {
		c.Redirections = append([]Redirection(nil), cmd.Redirections...)
	}
	if len(cmd.UnwrappedFrom) > 0 {
		c.UnwrappedFrom = append([]string(nil), cmd.UnwrappedFrom...)
	}
	return c
}

func unwrapEnv(cmd ShellCommand, depth int) ([]ShellCommand, bool, error) {
	args := cmd.Args[1:]
	envAssigns := append([]string(nil), cmd.EnvAssigns...)
	i := 0
	for i < len(args) {
		a := args[i]
		if a == "--" {
			i++
			break
		}
		if a == "-" {
			// Single '-' is legacy equivalent to -i.
			i++
			continue
		}
		if !strings.HasPrefix(a, "-") {
			break
		}

		// Long flags
		if strings.HasPrefix(a, "--") {
			switch {
			case a == "--ignore-environment" || a == "--null" || a == "--debug" ||
				a == "--default-signal" || a == "--ignore-signal" || a == "--block-signal" ||
				strings.HasPrefix(a, "--default-signal=") || strings.HasPrefix(a, "--ignore-signal=") ||
				strings.HasPrefix(a, "--block-signal="):
				i++
				continue
			case a == "--unset" || a == "--chdir" || a == "--argv0":
				if i+1 >= len(args) {
					return nil, false, fmt.Errorf("env flag %s missing argument", a)
				}
				i += 2
				continue
			case strings.HasPrefix(a, "--unset=") || strings.HasPrefix(a, "--chdir=") || strings.HasPrefix(a, "--argv0="):
				i++
				continue
			case a == "--split-string":
				if i+1 >= len(args) {
					return nil, false, errors.New("env --split-string missing argument")
				}
				return expandEnvSplitString(cmd, envAssigns, args[i+1], args[i+2:], depth)
			case strings.HasPrefix(a, "--split-string="):
				splitVal := strings.TrimPrefix(a, "--split-string=")
				return expandEnvSplitString(cmd, envAssigns, splitVal, args[i+1:], depth)
			default:
				return nil, false, fmt.Errorf("unsupported env flag %q", a)
			}
		}

		// Short flags (possibly clustered, e.g. -iS, -iv, -uVAR).
		flags := a[1:]
		consumedArg := false
		for j := 0; j < len(flags); j++ {
			f := flags[j]
			switch f {
			case 'i', '0', 'v':
				continue
			case 'u', 'C', 'P', 'a':
				if j+1 < len(flags) {
					// Attached value, e.g. -uFOO
					j = len(flags)
				} else {
					if i+1 >= len(args) {
						return nil, false, fmt.Errorf("env flag -%c missing argument", f)
					}
					i++
				}
				consumedArg = true
			case 'S':
				var splitVal string
				var rest []string
				if j+1 < len(flags) {
					splitVal = flags[j+1:]
					rest = args[i+1:]
				} else {
					if i+1 >= len(args) {
						return nil, false, errors.New("env -S missing argument")
					}
					splitVal = args[i+1]
					rest = args[i+2:]
				}
				return expandEnvSplitString(cmd, envAssigns, splitVal, rest, depth)
			default:
				return nil, false, fmt.Errorf("unsupported env flag -%c", f)
			}
			if consumedArg {
				break
			}
		}
		i++
	}

	// Consume KEY=VALUE assignments after flags.
	for i < len(args) && isEnvAssignmentArg(args[i]) {
		envAssigns = append(envAssigns, args[i])
		i++
	}

	if i >= len(args) {
		// Bare `env` or `env FOO=bar` without wrapped command.
		return nil, false, nil
	}

	next := cloneShellCommand(cmd)
	next.EnvAssigns = envAssigns
	next.Args = append([]string(nil), args[i:]...)
	next.UnwrappedFrom = append(next.UnwrappedFrom, "env")
	return []ShellCommand{next}, true, nil
}

func expandEnvSplitString(cmd ShellCommand, envAssigns []string, splitStr string, rest []string, depth int) ([]ShellCommand, bool, error) {
	if strings.TrimSpace(splitStr) == "" {
		return nil, false, errors.New("env -S with empty string")
	}
	subCmds, err := tokenizeShell(splitStr, depth)
	if err != nil {
		return nil, false, fmt.Errorf("env -S parse error: %w", err)
	}
	if len(subCmds) == 0 {
		return nil, false, errors.New("env -S produced no commands")
	}

	// Propagate outer env assignments, redirections, and wrapper lineage.
	for idx := range subCmds {
		subCmds[idx].UnwrappedFrom = append(append([]string(nil), cmd.UnwrappedFrom...), "env")
		if len(envAssigns) > 0 {
			combined := make([]string, 0, len(envAssigns)+len(subCmds[idx].EnvAssigns))
			combined = append(combined, envAssigns...)
			combined = append(combined, subCmds[idx].EnvAssigns...)
			subCmds[idx].EnvAssigns = combined
		}
		if cmd.HasSubshell {
			subCmds[idx].HasSubshell = true
		}
	}
	last := len(subCmds) - 1
	if len(rest) > 0 {
		subCmds[last].Args = append(subCmds[last].Args, rest...)
	}
	if len(cmd.Redirections) > 0 {
		subCmds[last].Redirections = append(subCmds[last].Redirections, cmd.Redirections...)
	}
	return subCmds, true, nil
}

func unwrapSudo(cmd ShellCommand) (ShellCommand, bool, error) {
	args := cmd.Args[1:]
	envAssigns := append([]string(nil), cmd.EnvAssigns...)
	i := 0
	for i < len(args) {
		a := args[i]
		if a == "--" {
			i++
			break
		}
		if !strings.HasPrefix(a, "-") || a == "-" {
			break
		}

		if strings.HasPrefix(a, "--") {
			switch {
			case a == "--askpass" || a == "--background" || a == "--preserve-env" ||
				a == "--set-home" || a == "--reset-timestamp" || a == "--remove-timestamp" ||
				a == "--non-interactive" || a == "--preserve-groups" || a == "--stdin" ||
				a == "--validate" || a == "--login" || a == "--shell" ||
				strings.HasPrefix(a, "--preserve-env="):
				i++
				continue
			case a == "--user" || a == "--group" || a == "--close-from" || a == "--host" ||
				a == "--prompt" || a == "--role" || a == "--type" || a == "--command-timeout" ||
				a == "--other-user" || a == "--chdir" || a == "--chroot":
				if i+1 >= len(args) {
					return ShellCommand{}, false, fmt.Errorf("sudo flag %s missing argument", a)
				}
				i += 2
				continue
			case strings.HasPrefix(a, "--user=") || strings.HasPrefix(a, "--group=") ||
				strings.HasPrefix(a, "--close-from=") || strings.HasPrefix(a, "--host=") ||
				strings.HasPrefix(a, "--prompt=") || strings.HasPrefix(a, "--role=") ||
				strings.HasPrefix(a, "--type=") || strings.HasPrefix(a, "--command-timeout=") ||
				strings.HasPrefix(a, "--other-user=") || strings.HasPrefix(a, "--chdir=") ||
				strings.HasPrefix(a, "--chroot="):
				i++
				continue
			case a == "--edit" || a == "--list":
				// sudoedit or sudo -l does not wrap an arbitrary command cleanly; keep as sudo.
				return ShellCommand{}, false, nil
			default:
				return ShellCommand{}, false, fmt.Errorf("unsupported sudo flag %q", a)
			}
		}

		// Short flags (possibly clustered).
		flags := a[1:]
		for j := 0; j < len(flags); j++ {
			f := flags[j]
			switch f {
			case 'A', 'b', 'E', 'H', 'k', 'K', 'n', 'P', 'S', 'v', 'i', 's':
				continue
			case 'e', 'l':
				return ShellCommand{}, false, nil
			case 'u', 'g', 'C', 'h', 'p', 'r', 't', 'T', 'U', 'D', 'R':
				if j+1 < len(flags) {
					j = len(flags)
				} else {
					if i+1 >= len(args) {
						return ShellCommand{}, false, fmt.Errorf("sudo flag -%c missing argument", f)
					}
					i++
				}
				j = len(flags)
			default:
				return ShellCommand{}, false, fmt.Errorf("unsupported sudo flag -%c", f)
			}
		}
		i++
	}

	for i < len(args) && isEnvAssignmentArg(args[i]) {
		envAssigns = append(envAssigns, args[i])
		i++
	}
	if i >= len(args) {
		return ShellCommand{}, false, nil
	}

	next := cloneShellCommand(cmd)
	next.EnvAssigns = envAssigns
	next.Args = append([]string(nil), args[i:]...)
	next.UnwrappedFrom = append(next.UnwrappedFrom, "sudo")
	return next, true, nil
}

func unwrapShellC(cmd ShellCommand, shellName string, depth int) ([]ShellCommand, bool, error) {
	args := cmd.Args[1:]
	i := 0
	foundC := false
	for i < len(args) {
		a := args[i]
		if a == "--" {
			i++
			break
		}
		if (!strings.HasPrefix(a, "-") && !strings.HasPrefix(a, "+")) || len(a) == 1 {
			break
		}
		if strings.HasPrefix(a, "--") {
			switch a {
			case "--login", "--noprofile", "--norc", "--posix", "--restricted", "--verbose":
				i++
				continue
			default:
				return nil, false, fmt.Errorf("unsupported %s flag %q", shellName, a)
			}
		}
		if a == "-o" || a == "+o" {
			if i+1 >= len(args) {
				return nil, false, fmt.Errorf("%s flag %s missing argument", shellName, a)
			}
			i += 2
			continue
		}
		for j := 1; j < len(a); j++ {
			switch a[j] {
			case 'c':
				foundC = true
			case 'a', 'b', 'C', 'e', 'f', 'h', 'H', 'i', 'l', 'm', 'n', 'P', 'r', 's', 'u', 'v', 'x':
				continue
			default:
				return nil, false, fmt.Errorf("unsupported %s flag -%c", shellName, a[j])
			}
		}
		i++
		if foundC {
			break
		}
	}

	if !foundC {
		// Interactive shell or `sh script.sh` without -c: keep as-is so policy treats it as non-read-only.
		return nil, false, nil
	}
	if i < len(args) && args[i] == "--" {
		i++
	}
	if i >= len(args) {
		return nil, false, fmt.Errorf("%s -c missing script argument", shellName)
	}

	script := args[i]
	trailingArgs := args[i+1:]
	subCmds, err := tokenizeShell(script, depth)
	if err != nil {
		return nil, false, fmt.Errorf("%s -c parse error: %w", shellName, err)
	}
	if len(subCmds) == 0 {
		return nil, false, fmt.Errorf("%s -c produced no commands", shellName)
	}

	// Preserve outer env assignments and any positional parameters ($0, $1, ...) passed to `sh -c`.
	outerAssigns := append([]string(nil), cmd.EnvAssigns...)
	for idx, val := range trailingArgs {
		outerAssigns = append(outerAssigns, fmt.Sprintf("ARG_%d=%s", idx, val))
	}

	for idx := range subCmds {
		subCmds[idx].UnwrappedFrom = append(append([]string(nil), cmd.UnwrappedFrom...), shellName)
		if len(outerAssigns) > 0 {
			combined := make([]string, 0, len(outerAssigns)+len(subCmds[idx].EnvAssigns))
			combined = append(combined, outerAssigns...)
			combined = append(combined, subCmds[idx].EnvAssigns...)
			subCmds[idx].EnvAssigns = combined
		}
		if cmd.HasSubshell {
			subCmds[idx].HasSubshell = true
		}
	}
	if len(cmd.Redirections) > 0 {
		last := len(subCmds) - 1
		subCmds[last].Redirections = append(subCmds[last].Redirections, cmd.Redirections...)
	}
	return subCmds, true, nil
}
