package hook

import (
	"errors"
	"fmt"
	"strings"
)

func unwrapBuiltin(cmd ShellCommand) (ShellCommand, error) {
	args := cmd.Args[1:]
	if len(args) > 0 && args[0] == "--" {
		args = args[1:]
	}
	if len(args) == 0 {
		return ShellCommand{}, errors.New("builtin wrapper missing target command")
	}
	next := cloneShellCommand(cmd)
	next.UnwrappedFrom = append(next.UnwrappedFrom, "builtin")
	next.Args = append([]string(nil), args...)
	return next, nil
}

func unwrapCommandWrapper(cmd ShellCommand) (ShellCommand, error) {
	args := cmd.Args[1:]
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
		for j := 1; j < len(a); j++ {
			switch a[j] {
			case 'p', 'v', 'V':
				continue
			default:
				return ShellCommand{}, fmt.Errorf("unsupported command flag -%c", a[j])
			}
		}
		i++
	}
	if i >= len(args) {
		return ShellCommand{}, errors.New("command wrapper missing target command")
	}
	next := cloneShellCommand(cmd)
	next.Args = append([]string(nil), args[i:]...)
	next.UnwrappedFrom = append(next.UnwrappedFrom, "command")
	return next, nil
}

func unwrapNohup(cmd ShellCommand) (ShellCommand, error) {
	args := cmd.Args[1:]
	i := 0
	if i < len(args) && args[i] == "--" {
		i++
	} else if i < len(args) && strings.HasPrefix(args[i], "-") && args[i] != "-" {
		return ShellCommand{}, fmt.Errorf("unsupported nohup flag %q", args[i])
	}
	if i >= len(args) {
		return ShellCommand{}, errors.New("nohup wrapper missing target command")
	}
	next := cloneShellCommand(cmd)
	next.Args = append([]string(nil), args[i:]...)
	next.UnwrappedFrom = append(next.UnwrappedFrom, "nohup")
	return next, nil
}

func unwrapNice(cmd ShellCommand) (ShellCommand, bool, error) {
	args := cmd.Args[1:]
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
		switch {
		case a == "-n" || a == "--adjustment":
			if i+1 >= len(args) {
				return ShellCommand{}, false, fmt.Errorf("nice flag %s missing argument", a)
			}
			i += 2
		case strings.HasPrefix(a, "--adjustment="):
			i++
		case strings.HasPrefix(a, "-n") && len(a) > 2:
			i++
		case isNiceNumericFlag(a):
			i++
		default:
			return ShellCommand{}, false, fmt.Errorf("unsupported nice flag %q", a)
		}
	}
	if i >= len(args) {
		// Bare `nice` prints niceness.
		return ShellCommand{}, false, nil
	}
	next := cloneShellCommand(cmd)
	next.Args = append([]string(nil), args[i:]...)
	next.UnwrappedFrom = append(next.UnwrappedFrom, "nice")
	return next, true, nil
}

func isNiceNumericFlag(a string) bool {
	if len(a) < 2 || a[0] != '-' {
		return false
	}
	rest := a[1:]
	if strings.HasPrefix(rest, "-") || strings.HasPrefix(rest, "+") {
		rest = rest[1:]
	}
	if rest == "" {
		return false
	}
	for i := 0; i < len(rest); i++ {
		if rest[i] < '0' || rest[i] > '9' {
			return false
		}
	}
	return true
}

func unwrapTime(cmd ShellCommand) (ShellCommand, error) {
	args := cmd.Args[1:]
	redirs := append([]Redirection(nil), cmd.Redirections...)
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
		switch {
		case a == "-p" || a == "-l" || a == "-v" || a == "-h" || a == "-a" ||
			a == "--portability" || a == "--verbose" || a == "--append":
			i++
		case a == "-f" || a == "--format":
			if i+1 >= len(args) {
				return ShellCommand{}, fmt.Errorf("time flag %s missing argument", a)
			}
			i += 2
		case strings.HasPrefix(a, "--format="):
			i++
		case a == "-o" || a == "--output":
			if i+1 >= len(args) {
				return ShellCommand{}, fmt.Errorf("time flag %s missing argument", a)
			}
			target := args[i+1]
			redirs = append(redirs, Redirection{
				Op:     a,
				Raw:    target,
				Target: target,
				Writes: !isDevNull(target),
			})
			i += 2
		case strings.HasPrefix(a, "--output="):
			target := strings.TrimPrefix(a, "--output=")
			redirs = append(redirs, Redirection{
				Op:     "--output",
				Raw:    target,
				Target: target,
				Writes: !isDevNull(target),
			})
			i++
		default:
			return ShellCommand{}, fmt.Errorf("unsupported time flag %q", a)
		}
	}
	if i >= len(args) {
		return ShellCommand{}, errors.New("time wrapper missing target command")
	}
	next := cloneShellCommand(cmd)
	next.Redirections = redirs
	next.Args = append([]string(nil), args[i:]...)
	next.UnwrappedFrom = append(next.UnwrappedFrom, "time")
	return next, nil
}

func unwrapTimeout(cmd ShellCommand) (ShellCommand, error) {
	args := cmd.Args[1:]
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
		switch {
		case a == "--foreground" || a == "--preserve-status" || a == "-v" || a == "--verbose":
			i++
		case a == "-s" || a == "--signal" || a == "-k" || a == "--kill-after":
			if i+1 >= len(args) {
				return ShellCommand{}, fmt.Errorf("timeout flag %s missing argument", a)
			}
			i += 2
		case strings.HasPrefix(a, "--signal=") || strings.HasPrefix(a, "--kill-after=") ||
			(strings.HasPrefix(a, "-s") && len(a) > 2) ||
			(strings.HasPrefix(a, "-k") && len(a) > 2):
			i++
		default:
			return ShellCommand{}, fmt.Errorf("unsupported timeout flag %q", a)
		}
	}
	// Positional duration argument followed by target command.
	if i+1 >= len(args) {
		return ShellCommand{}, errors.New("timeout wrapper missing duration or target command")
	}
	i++ // skip duration
	next := cloneShellCommand(cmd)
	next.Args = append([]string(nil), args[i:]...)
	next.UnwrappedFrom = append(next.UnwrappedFrom, "timeout")
	return next, nil
}

func unwrapStdbuf(cmd ShellCommand) (ShellCommand, error) {
	args := cmd.Args[1:]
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
		switch {
		case a == "-i" || a == "-o" || a == "-e" ||
			a == "--input" || a == "--output" || a == "--error":
			if i+1 >= len(args) {
				return ShellCommand{}, fmt.Errorf("stdbuf flag %s missing argument", a)
			}
			i += 2
		case strings.HasPrefix(a, "--input=") || strings.HasPrefix(a, "--output=") ||
			strings.HasPrefix(a, "--error=") ||
			(len(a) > 2 && (a[1] == 'i' || a[1] == 'o' || a[1] == 'e')):
			i++
		default:
			return ShellCommand{}, fmt.Errorf("unsupported stdbuf flag %q", a)
		}
	}
	if i >= len(args) {
		return ShellCommand{}, errors.New("stdbuf wrapper missing target command")
	}
	next := cloneShellCommand(cmd)
	next.Args = append([]string(nil), args[i:]...)
	next.UnwrappedFrom = append(next.UnwrappedFrom, "stdbuf")
	return next, nil
}

func unwrapXargs(cmd ShellCommand) (ShellCommand, error) {
	args := cmd.Args[1:]
	redirs := append([]Redirection(nil), cmd.Redirections...)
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
			case a == "--null" || a == "--no-run-if-empty" || a == "--verbose" ||
				a == "--interactive" || a == "--exit" || a == "--open-tty":
				i++
			case a == "--replace" || a == "--max-lines" || a == "--max-args" ||
				a == "--max-procs" || a == "--max-chars" || a == "--delimiter" || a == "--eof":
				if i+1 >= len(args) {
					return ShellCommand{}, fmt.Errorf("xargs flag %s missing argument", a)
				}
				i += 2
			case strings.HasPrefix(a, "--replace=") || strings.HasPrefix(a, "--max-lines=") ||
				strings.HasPrefix(a, "--max-args=") || strings.HasPrefix(a, "--max-procs=") ||
				strings.HasPrefix(a, "--max-chars=") || strings.HasPrefix(a, "--delimiter=") ||
				strings.HasPrefix(a, "--eof="):
				i++
			case a == "--arg-file":
				if i+1 >= len(args) {
					return ShellCommand{}, errors.New("xargs --arg-file missing argument")
				}
				target := args[i+1]
				redirs = append(redirs, Redirection{Op: "<", Raw: target, Target: target, Writes: false})
				i += 2
			case strings.HasPrefix(a, "--arg-file="):
				target := strings.TrimPrefix(a, "--arg-file=")
				redirs = append(redirs, Redirection{Op: "<", Raw: target, Target: target, Writes: false})
				i++
			default:
				return ShellCommand{}, fmt.Errorf("unsupported xargs flag %q", a)
			}
			continue
		}

		flags := a[1:]
		for j := 0; j < len(flags); j++ {
			f := flags[j]
			switch f {
			case '0', 'r', 't', 'p', 'x', 'o':
				continue
			case 'a':
				var target string
				if j+1 < len(flags) {
					target = flags[j+1:]
				} else {
					if i+1 >= len(args) {
						return ShellCommand{}, errors.New("xargs -a missing argument")
					}
					i++
					target = args[i]
				}
				redirs = append(redirs, Redirection{Op: "<", Raw: target, Target: target, Writes: false})
				j = len(flags)
			case 'I', 'L', 'n', 'P', 's', 'd', 'E', 'e', 'J':
				if j+1 < len(flags) {
					j = len(flags)
				} else {
					if i+1 >= len(args) {
						return ShellCommand{}, fmt.Errorf("xargs flag -%c missing argument", f)
					}
					i++
				}
				j = len(flags)
			default:
				return ShellCommand{}, fmt.Errorf("unsupported xargs flag -%c", f)
			}
		}
		i++
	}

	next := cloneShellCommand(cmd)
	next.Redirections = redirs
	next.UnwrappedFrom = append(next.UnwrappedFrom, "xargs")
	if i >= len(args) {
		next.Args = []string{"echo"}
	} else {
		next.Args = append([]string(nil), args[i:]...)
	}
	return next, nil
}
