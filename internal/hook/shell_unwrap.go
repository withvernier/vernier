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
	expanded, err := unwrapScopedCommand(scopedCommand{cmd: cmd}, 0, newScopeIDAlloc())
	if err != nil {
		return nil, err
	}
	return extractShellCommands(expanded), nil
}

func unwrapScopedCommand(sc scopedCommand, steps int, alloc func() int) ([]scopedCommand, error) {
	cur := cloneScopedCommand(sc)
	for {
		for len(cur.cmd.Args) > 0 && isEnvAssignmentArg(cur.cmd.Args[0]) {
			cur.cmd.EnvAssigns = append(cur.cmd.EnvAssigns, cur.cmd.Args[0])
			cur.cmd.Args = cur.cmd.Args[1:]
		}
		if len(cur.cmd.Args) == 0 {
			return []scopedCommand{cur}, nil
		}
		base := path.Base(cur.cmd.Args[0])
		if !isKnownWrapper(base) {
			return []scopedCommand{cur}, nil
		}
		if steps >= maxUnwrapSteps {
			return nil, fmt.Errorf("wrapper unwrap depth exceeded (%d)", maxUnwrapSteps)
		}
		if base == "env" || isShellBinary(base) {
			expanded, unwrapped, err := unwrapMultiWrapperScoped(cur, base, steps+1, alloc)
			if err != nil || !unwrapped {
				return []scopedCommand{cur}, err
			}
			if base == "env" && len(expanded) == 1 && !expanded[0].isDirInit && len(expanded[0].scopePath) == len(cur.scopePath) {
				cur = expanded[0]
				steps++
				continue
			}
			return unwrapAllScoped(expanded, steps+1, alloc)
		}
		next, unwrapped, err := unwrapSingleWrapperScoped(cur, base)
		if err != nil || !unwrapped {
			return []scopedCommand{cur}, err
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

func unwrapMultiWrapperScoped(cur scopedCommand, base string, nextDepth int, alloc func() int) ([]scopedCommand, bool, error) {
	if base == "env" {
		return unwrapEnvScoped(cur, nextDepth, alloc)
	}
	return unwrapShellCScoped(cur, base, nextDepth, alloc)
}

func unwrapAllScoped(cmds []scopedCommand, steps int, alloc func() int) ([]scopedCommand, error) {
	var out []scopedCommand
	for _, sub := range cmds {
		if sub.isDirInit {
			out = append(out, sub)
			continue
		}
		res, err := unwrapScopedCommand(sub, steps, alloc)
		if err != nil {
			return nil, err
		}
		out = append(out, res...)
	}
	return out, nil
}

func unwrapSingleWrapperScoped(cur scopedCommand, base string) (scopedCommand, bool, error) {
	if base == "sudo" {
		return unwrapSudoScoped(cur)
	}
	nextCmd, unwrapped, err := unwrapSingleWrapper(cur.cmd, base)
	if err != nil || !unwrapped {
		return cur, unwrapped, err
	}
	next := cloneScopedCommand(cur)
	next.cmd = nextCmd
	return next, true, nil
}

func unwrapSingleWrapper(cur ShellCommand, base string) (ShellCommand, bool, error) {
	switch base {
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
	c := ShellCommand{Raw: cmd.Raw, HasSubshell: cmd.HasSubshell}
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

func requireNonEmptyDir(wrapper, flag, val string) (string, error) {
	if strings.TrimSpace(val) == "" {
		return "", fmt.Errorf("%s flag %s empty directory argument", wrapper, flag)
	}
	return val, nil
}

type envFlagStep struct {
	advance  int
	chdir    string
	split    bool
	splitVal string
	rest     []string
}

func parseEnvLongFlag(args []string, i int) (envFlagStep, error) {
	a := args[i]
	switch {
	case a == "--ignore-environment" || a == "--null" || a == "--debug" ||
		a == "--default-signal" || a == "--ignore-signal" || a == "--block-signal" ||
		strings.HasPrefix(a, "--default-signal=") || strings.HasPrefix(a, "--ignore-signal=") ||
		strings.HasPrefix(a, "--block-signal=") || strings.HasPrefix(a, "--unset=") ||
		strings.HasPrefix(a, "--argv0="):
		return envFlagStep{advance: 1}, nil
	case a == "--unset" || a == "--argv0":
		if i+1 >= len(args) {
			return envFlagStep{}, fmt.Errorf("env flag %s missing argument", a)
		}
		return envFlagStep{advance: 2}, nil
	case a == "--chdir":
		if i+1 >= len(args) {
			return envFlagStep{}, fmt.Errorf("env flag %s missing argument", a)
		}
		dir, err := requireNonEmptyDir("env", a, args[i+1])
		return envFlagStep{advance: 2, chdir: dir}, err
	case strings.HasPrefix(a, "--chdir="):
		dir, err := requireNonEmptyDir("env", "--chdir", strings.TrimPrefix(a, "--chdir="))
		return envFlagStep{advance: 1, chdir: dir}, err
	case a == "--split-string":
		if i+1 >= len(args) {
			return envFlagStep{}, errors.New("env --split-string missing argument")
		}
		return envFlagStep{split: true, splitVal: args[i+1], rest: args[i+2:]}, nil
	case strings.HasPrefix(a, "--split-string="):
		return envFlagStep{split: true, splitVal: strings.TrimPrefix(a, "--split-string="), rest: args[i+1:]}, nil
	default:
		return envFlagStep{}, fmt.Errorf("unsupported env flag %q", a)
	}
}

func parseEnvShortFlags(args []string, i int) (envFlagStep, error) {
	flags := args[i][1:]
	for j := 0; j < len(flags); j++ {
		f := flags[j]
		switch f {
		case 'i', '0', 'v':
			continue
		case 'u', 'C', 'P', 'a':
			val, adv, err := readShortFlagVal("env", f, flags, j, args, i)
			if err != nil {
				return envFlagStep{}, err
			}
			if f == 'C' {
				dir, err := requireNonEmptyDir("env", "-C", val)
				return envFlagStep{advance: adv, chdir: dir}, err
			}
			return envFlagStep{advance: adv}, nil
		case 'S':
			if j+1 < len(flags) {
				return envFlagStep{split: true, splitVal: flags[j+1:], rest: args[i+1:]}, nil
			}
			if i+1 >= len(args) {
				return envFlagStep{}, errors.New("env -S missing argument")
			}
			return envFlagStep{split: true, splitVal: args[i+1], rest: args[i+2:]}, nil
		default:
			return envFlagStep{}, fmt.Errorf("unsupported env flag -%c", f)
		}
	}
	return envFlagStep{advance: 1}, nil
}

func readShortFlagVal(wrapper string, f byte, flags string, j int, args []string, i int) (string, int, error) {
	if j+1 < len(flags) {
		return flags[j+1:], 1, nil
	}
	if i+1 >= len(args) {
		return "", 0, fmt.Errorf("%s flag -%c missing argument", wrapper, f)
	}
	return args[i+1], 2, nil
}

func unwrapEnvScoped(cur scopedCommand, depth int, alloc func() int) ([]scopedCommand, bool, error) {
	args := cur.cmd.Args[1:]
	envAssigns := append([]string(nil), cur.cmd.EnvAssigns...)
	var chdir string
	i := 0
	for i < len(args) {
		a := args[i]
		if a == "--" {
			i++
			break
		}
		if a == "-" {
			i++
			continue
		}
		if !strings.HasPrefix(a, "-") {
			break
		}
		var (
			step envFlagStep
			err  error
		)
		if strings.HasPrefix(a, "--") {
			step, err = parseEnvLongFlag(args, i)
		} else {
			step, err = parseEnvShortFlags(args, i)
		}
		if err != nil {
			return nil, false, err
		}
		if step.chdir != "" {
			chdir = step.chdir
		}
		if step.split {
			return expandEnvSplitStringScoped(cur, envAssigns, chdir, step.splitVal, step.rest, depth, alloc)
		}
		i += step.advance
	}
	for i < len(args) && isEnvAssignmentArg(args[i]) {
		envAssigns = append(envAssigns, args[i])
		i++
	}
	if i >= len(args) {
		return nil, false, nil
	}
	next := cloneScopedCommand(cur)
	next.cmd.EnvAssigns = envAssigns
	next.cmd.Args = append([]string(nil), args[i:]...)
	next.cmd.UnwrappedFrom = append(next.cmd.UnwrappedFrom, "env")
	if chdir != "" {
		next.wrapperDirs = append(next.wrapperDirs, wrapperDirChange{dir: chdir})
	}
	return []scopedCommand{next}, true, nil
}

func expandEnvSplitStringScoped(cur scopedCommand, envAssigns []string, chdir, splitStr string, rest []string, depth int, alloc func() int) ([]scopedCommand, bool, error) {
	if strings.TrimSpace(splitStr) == "" {
		return nil, false, errors.New("env -S with empty string")
	}
	subCmds, err := tokenizeShellScoped(splitStr, depth, alloc)
	if err != nil {
		return nil, false, fmt.Errorf("env -S parse error: %w", err)
	}
	if len(subCmds) == 0 {
		return nil, false, errors.New("env -S produced no commands")
	}
	reparseEnv := len(subCmds) == 1 && len(subCmds[0].cmd.Args) > 0 && strings.HasPrefix(subCmds[0].cmd.Args[0], "-")
	childScope := appendScopeID(cur.scopePath, alloc())
	wrapperDirs := cloneWrapperDirs(cur.wrapperDirs)
	if chdir != "" {
		wrapperDirs = append(wrapperDirs, wrapperDirChange{dir: chdir})
	}
	for idx := range subCmds {
		subCmds[idx].scopePath = prefixScopePath(childScope, subCmds[idx].scopePath)
		if reparseEnv {
			subCmds[idx].cmd.UnwrappedFrom = append([]string(nil), cur.cmd.UnwrappedFrom...)
			subCmds[idx].cmd.Args = append([]string{"env"}, subCmds[idx].cmd.Args...)
		} else {
			subCmds[idx].cmd.UnwrappedFrom = append(append([]string(nil), cur.cmd.UnwrappedFrom...), "env")
		}
		if len(envAssigns) > 0 {
			combined := make([]string, 0, len(envAssigns)+len(subCmds[idx].cmd.EnvAssigns))
			combined = append(combined, envAssigns...)
			combined = append(combined, subCmds[idx].cmd.EnvAssigns...)
			subCmds[idx].cmd.EnvAssigns = combined
		}
		if cur.cmd.HasSubshell {
			subCmds[idx].cmd.HasSubshell = true
		}
	}
	last := len(subCmds) - 1
	if len(rest) > 0 {
		subCmds[last].cmd.Args = append(subCmds[last].cmd.Args, rest...)
	}
	if len(cur.cmd.Redirections) > 0 {
		subCmds[last].cmd.Redirections = append(subCmds[last].cmd.Redirections, cur.cmd.Redirections...)
	}
	if len(wrapperDirs) > 0 {
		initCmd := scopedCommand{scopePath: childScope, wrapperDirs: wrapperDirs, isDirInit: true}
		return append([]scopedCommand{initCmd}, subCmds...), true, nil
	}
	return subCmds, true, nil
}

type sudoFlagStep struct {
	advance int
	chdir   string
	chroot  string
	keepRaw bool
}

var sudoLongBoolFlags = map[string]bool{
	"--askpass": true, "--background": true, "--preserve-env": true, "--set-home": true,
	"--reset-timestamp": true, "--remove-timestamp": true, "--non-interactive": true,
	"--preserve-groups": true, "--stdin": true, "--validate": true, "--login": true, "--shell": true,
}

var sudoLongValFlags = map[string]bool{
	"--user": true, "--group": true, "--close-from": true, "--host": true,
	"--prompt": true, "--role": true, "--type": true, "--command-timeout": true, "--other-user": true,
}

func parseSudoLongFlag(args []string, i int) (sudoFlagStep, error) {
	a := args[i]
	if a == "--edit" || a == "--list" {
		return sudoFlagStep{keepRaw: true}, nil
	}
	if sudoLongBoolFlags[a] || strings.HasPrefix(a, "--preserve-env=") {
		return sudoFlagStep{advance: 1}, nil
	}
	if key, val, hasEq := strings.Cut(a, "="); hasEq {
		if key == "--chdir" {
			dir, err := requireNonEmptyDir("sudo", "--chdir", val)
			return sudoFlagStep{advance: 1, chdir: dir}, err
		}
		if key == "--chroot" {
			dir, err := requireNonEmptyDir("sudo", "--chroot", val)
			return sudoFlagStep{advance: 1, chroot: dir}, err
		}
		if sudoLongValFlags[key] {
			return sudoFlagStep{advance: 1}, nil
		}
		return sudoFlagStep{}, fmt.Errorf("unsupported sudo flag %q", a)
	}
	if a == "--chdir" || a == "--chroot" {
		if i+1 >= len(args) {
			return sudoFlagStep{}, fmt.Errorf("sudo flag %s missing argument", a)
		}
		dir, err := requireNonEmptyDir("sudo", a, args[i+1])
		if a == "--chdir" {
			return sudoFlagStep{advance: 2, chdir: dir}, err
		}
		return sudoFlagStep{advance: 2, chroot: dir}, err
	}
	if sudoLongValFlags[a] {
		if i+1 >= len(args) {
			return sudoFlagStep{}, fmt.Errorf("sudo flag %s missing argument", a)
		}
		return sudoFlagStep{advance: 2}, nil
	}
	return sudoFlagStep{}, fmt.Errorf("unsupported sudo flag %q", a)
}

func parseSudoShortFlags(args []string, i int) (sudoFlagStep, error) {
	flags := args[i][1:]
	for j := 0; j < len(flags); j++ {
		f := flags[j]
		switch f {
		case 'A', 'b', 'E', 'H', 'k', 'K', 'n', 'P', 'S', 'v', 'i', 's':
			continue
		case 'e', 'l':
			return sudoFlagStep{keepRaw: true}, nil
		case 'u', 'g', 'C', 'h', 'p', 'r', 't', 'T', 'U', 'D', 'R':
			val, adv, err := readShortFlagVal("sudo", f, flags, j, args, i)
			if err != nil {
				return sudoFlagStep{}, err
			}
			if f == 'D' || f == 'R' {
				dir, err := requireNonEmptyDir("sudo", "-"+string(f), val)
				if f == 'D' {
					return sudoFlagStep{advance: adv, chdir: dir}, err
				}
				return sudoFlagStep{advance: adv, chroot: dir}, err
			}
			return sudoFlagStep{advance: adv}, nil
		default:
			return sudoFlagStep{}, fmt.Errorf("unsupported sudo flag -%c", f)
		}
	}
	return sudoFlagStep{advance: 1}, nil
}

func unwrapSudoScoped(cur scopedCommand) (scopedCommand, bool, error) {
	args := cur.cmd.Args[1:]
	envAssigns := append([]string(nil), cur.cmd.EnvAssigns...)
	var chdir, chroot string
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
		var (
			step sudoFlagStep
			err  error
		)
		if strings.HasPrefix(a, "--") {
			step, err = parseSudoLongFlag(args, i)
		} else {
			step, err = parseSudoShortFlags(args, i)
		}
		if err != nil {
			return scopedCommand{}, false, err
		}
		if step.keepRaw {
			return scopedCommand{}, false, nil
		}
		if step.chdir != "" {
			chdir = step.chdir
		}
		if step.chroot != "" {
			chroot = step.chroot
		}
		i += step.advance
	}
	for i < len(args) && isEnvAssignmentArg(args[i]) {
		envAssigns = append(envAssigns, args[i])
		i++
	}
	if i >= len(args) {
		return scopedCommand{}, false, nil
	}
	next := cloneScopedCommand(cur)
	next.cmd.EnvAssigns = envAssigns
	next.cmd.Args = append([]string(nil), args[i:]...)
	next.cmd.UnwrappedFrom = append(next.cmd.UnwrappedFrom, "sudo")
	if chroot != "" {
		next.wrapperDirs = append(next.wrapperDirs, wrapperDirChange{dir: chroot, chroot: true})
	}
	if chdir != "" {
		next.wrapperDirs = append(next.wrapperDirs, wrapperDirChange{dir: chdir})
	}
	return next, true, nil
}

func unwrapShellCScoped(cur scopedCommand, shellName string, depth int, alloc func() int) ([]scopedCommand, bool, error) {
	args := cur.cmd.Args[1:]
	i, foundC, err := scanShellCFlags(args, shellName)
	if err != nil || !foundC {
		return nil, false, err
	}
	if i < len(args) && args[i] == "--" {
		i++
	}
	if i >= len(args) {
		return nil, false, fmt.Errorf("%s -c missing script argument", shellName)
	}
	subCmds, err := tokenizeShellScoped(args[i], depth, alloc)
	if err != nil {
		return nil, false, fmt.Errorf("%s -c parse error: %w", shellName, err)
	}
	if len(subCmds) == 0 {
		return nil, false, fmt.Errorf("%s -c produced no commands", shellName)
	}
	outerAssigns := append([]string(nil), cur.cmd.EnvAssigns...)
	for idx, val := range args[i+1:] {
		outerAssigns = append(outerAssigns, fmt.Sprintf("ARG_%d=%s", idx, val))
	}
	childScope := appendScopeID(cur.scopePath, alloc())
	for idx := range subCmds {
		subCmds[idx].scopePath = prefixScopePath(childScope, subCmds[idx].scopePath)
		subCmds[idx].cmd.UnwrappedFrom = append(append([]string(nil), cur.cmd.UnwrappedFrom...), shellName)
		if len(outerAssigns) > 0 {
			combined := make([]string, 0, len(outerAssigns)+len(subCmds[idx].cmd.EnvAssigns))
			combined = append(combined, outerAssigns...)
			combined = append(combined, subCmds[idx].cmd.EnvAssigns...)
			subCmds[idx].cmd.EnvAssigns = combined
		}
		if cur.cmd.HasSubshell {
			subCmds[idx].cmd.HasSubshell = true
		}
	}
	if len(cur.cmd.Redirections) > 0 {
		last := len(subCmds) - 1
		subCmds[last].cmd.Redirections = append(subCmds[last].cmd.Redirections, cur.cmd.Redirections...)
	}
	if len(cur.wrapperDirs) > 0 {
		initCmd := scopedCommand{scopePath: childScope, wrapperDirs: cloneWrapperDirs(cur.wrapperDirs), isDirInit: true}
		return append([]scopedCommand{initCmd}, subCmds...), true, nil
	}
	return subCmds, true, nil
}

func scanShellCFlags(args []string, shellName string) (int, bool, error) {
	i := 0
	foundC := false
	for i < len(args) {
		a := args[i]
		if a == "--" {
			return i + 1, foundC, nil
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
				return 0, false, fmt.Errorf("unsupported %s flag %q", shellName, a)
			}
		}
		if a == "-o" || a == "+o" {
			if i+1 >= len(args) {
				return 0, false, fmt.Errorf("%s flag %s missing argument", shellName, a)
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
				return 0, false, fmt.Errorf("unsupported %s flag -%c", shellName, a[j])
			}
		}
		i++
		if foundC {
			break
		}
	}
	return i, foundC, nil
}
