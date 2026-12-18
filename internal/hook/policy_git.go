package hook

import (
	"fmt"
	"strings"
)

var (
	gitSimpleReadOnlySubcommands = map[string]bool{
		"status":        true,
		"log":           true,
		"show":          true,
		"diff":          true,
		"rev-parse":     true,
		"ls-files":      true,
		"ls-tree":       true,
		"merge-base":    true,
		"cat-file":      true,
		"describe":      true,
		"shortlog":      true,
		"blame":         true,
		"grep":          true,
		"rev-list":      true,
		"diff-tree":     true,
		"diff-index":    true,
		"diff-files":    true,
		"name-rev":      true,
		"show-ref":      true,
		"for-each-ref":  true,
		"count-objects": true,
		"check-ignore":  true,
		"ls-remote":     true,
	}

	dangerousGitConfigKeys = map[string]bool{
		"core.fsmonitor":            true,
		"core.pager":                true,
		"core.sshcommand":           true,
		"core.editor":               true,
		"core.hookspath":            true,
		"core.askpass":              true,
		"core.gitproxy":             true,
		"core.alternaterefscommand": true,
		"diff.external":             true,
		"credential.helper":         true,
		"sequence.editor":           true,
		"gpg.program":               true,
		"web.browser":               true,
		"include.path":              true,
		"protocol.ext.allow":        true,
	}
)

func isReadOnlyGit(args []string) (bool, string) {
	i, sawVersion, ok, reason := parseGitGlobalFlags(args)
	if !ok {
		return false, reason
	}
	if i >= len(args) {
		if sawVersion {
			return true, ""
		}
		return false, "git missing subcommand"
	}

	sub := args[i]
	subArgs := args[i+1:]

	if gitSimpleReadOnlySubcommands[sub] {
		return isReadOnlyGitSimple(sub, subArgs)
	}

	switch sub {
	case "worktree":
		if len(subArgs) > 0 && subArgs[0] == "list" {
			return true, ""
		}
		return false, "only read-only 'git worktree list' is allowed"
	case "branch":
		return isReadOnlyGitBranch(subArgs)
	case "tag":
		return isReadOnlyGitTag(subArgs)
	case "remote":
		if len(subArgs) == 0 {
			return true, ""
		}
		first := subArgs[0]
		if first == "-v" || first == "--verbose" || first == "show" || first == "get-url" {
			return true, ""
		}
		return false, fmt.Sprintf("git remote %q is not read-only", first)
	default:
		return false, fmt.Sprintf("git subcommand %q is not in read-only allowlist", sub)
	}
}

func parseGitGlobalFlags(args []string) (nextIdx int, sawVersion bool, ok bool, reason string) {
	i := 0
	for i < len(args) {
		a := args[i]
		if !strings.HasPrefix(a, "-") || a == "-" {
			break
		}
		switch {
		case a == "--no-pager" || a == "-P" || a == "-p" || a == "--paginate" ||
			a == "--bare" || a == "--no-replace-objects" || a == "--literal-pathspecs" ||
			a == "--glob-pathspecs" || a == "--noglob-pathspecs" || a == "--icase-pathspecs" ||
			a == "--no-optional-locks" || a == "--help":
			i++
		case a == "--version" || a == "-v":
			sawVersion = true
			i++
		case a == "-C" || a == "--git-dir" || a == "--work-tree" || a == "--namespace":
			if i+1 >= len(args) {
				return 0, false, false, fmt.Sprintf("git flag %s missing argument", a)
			}
			i += 2
		case strings.HasPrefix(a, "--git-dir=") || strings.HasPrefix(a, "--work-tree=") ||
			strings.HasPrefix(a, "--namespace="):
			i++
		case a == "-c":
			if i+1 >= len(args) {
				return 0, false, false, "git -c missing config argument"
			}
			if isDangerousGitConfig(args[i+1]) {
				return 0, false, false, fmt.Sprintf("git config override %q is not allowed in read-only phase", args[i+1])
			}
			i += 2
		case strings.HasPrefix(a, "-c") && len(a) > 2:
			cfg := a[2:]
			if isDangerousGitConfig(cfg) {
				return 0, false, false, fmt.Sprintf("git config override %q is not allowed in read-only phase", cfg)
			}
			i++
		case a == "--config-env" || strings.HasPrefix(a, "--config-env="):
			return 0, false, false, "git --config-env is not allowed in read-only phase"
		default:
			return 0, false, false, fmt.Sprintf("unsupported git global flag %q", a)
		}
	}
	return i, sawVersion, true, ""
}

func isReadOnlyGitSimple(sub string, subArgs []string) (bool, string) {
	for _, a := range subArgs {
		if a == "--" {
			break
		}
		if a == "--output" || strings.HasPrefix(a, "--output=") {
			return false, fmt.Sprintf("git %s --output writes to disk", sub)
		}
		if a == "--ext-diff" {
			return false, fmt.Sprintf("git %s --ext-diff executes external command", sub)
		}
		if sub == "grep" && (a == "-O" || strings.HasPrefix(a, "-O") ||
			a == "--open-files-in-pager" || strings.HasPrefix(a, "--open-files-in-pager=")) {
			return false, "git grep -O/--open-files-in-pager executes external pager"
		}
	}
	return true, ""
}

func isReadOnlyGitBranch(subArgs []string) (bool, string) {
	hasListMode := false
	positional := 0
	for j := 0; j < len(subArgs); j++ {
		a := subArgs[j]
		if a == "--" {
			positional += len(subArgs) - j - 1
			break
		}
		if strings.HasPrefix(a, "--") {
			switch {
			case a == "--delete" || a == "--move" || a == "--copy" || a == "--force" ||
				a == "--edit-description" || a == "--set-upstream-to" ||
				strings.HasPrefix(a, "--set-upstream-to=") || a == "--unset-upstream" ||
				a == "--create-reflog" || a == "--track" || strings.HasPrefix(a, "--track="):
				return false, fmt.Sprintf("mutating git branch flag %q is not read-only", a)
			case a == "--list":
				hasListMode = true
			case a == "--contains" || a == "--no-contains" || a == "--merged" ||
				a == "--no-merged" || a == "--points-at":
				hasListMode = true
				if j+1 < len(subArgs) && !strings.HasPrefix(subArgs[j+1], "-") {
					j++
				}
			case strings.HasPrefix(a, "--contains=") || strings.HasPrefix(a, "--no-contains=") ||
				strings.HasPrefix(a, "--merged=") || strings.HasPrefix(a, "--no-merged=") ||
				strings.HasPrefix(a, "--points-at="):
				hasListMode = true
			case a == "--all" || a == "--remotes" || a == "--verbose" || a == "--show-current" ||
				a == "--color" || a == "--no-color" || a == "--column" || a == "--no-column" ||
				a == "--abbrev" || a == "--no-abbrev" || a == "--ignore-case" ||
				strings.HasPrefix(a, "--sort=") || strings.HasPrefix(a, "--format=") ||
				strings.HasPrefix(a, "--color=") || strings.HasPrefix(a, "--abbrev="):
				continue
			default:
				return false, fmt.Sprintf("unsupported git branch flag %q", a)
			}
			continue
		}
		if strings.HasPrefix(a, "-") && len(a) > 1 {
			for k := 1; k < len(a); k++ {
				switch a[k] {
				case 'd', 'D', 'm', 'M', 'c', 'C', 'f', 'u', 't':
					return false, fmt.Sprintf("mutating git branch flag -%c is not read-only", a[k])
				case 'l':
					hasListMode = true
				case 'a', 'r', 'v', 'i':
					continue
				default:
					return false, fmt.Sprintf("unsupported git branch flag -%c", a[k])
				}
			}
			continue
		}
		positional++
	}
	if positional > 0 && !hasListMode {
		return false, "git branch with positional arguments creates a branch"
	}
	return true, ""
}

func isReadOnlyGitTag(subArgs []string) (bool, string) {
	hasListOrVerify := false
	positional := 0
	for j := 0; j < len(subArgs); j++ {
		a := subArgs[j]
		if a == "--" {
			positional += len(subArgs) - j - 1
			break
		}
		if strings.HasPrefix(a, "--") {
			switch {
			case a == "--list" || a == "--verify":
				hasListOrVerify = true
			case a == "--contains" || a == "--no-contains" || a == "--merged" ||
				a == "--no-merged" || a == "--points-at":
				hasListOrVerify = true
				if j+1 < len(subArgs) && !strings.HasPrefix(subArgs[j+1], "-") {
					j++
				}
			case strings.HasPrefix(a, "--contains=") || strings.HasPrefix(a, "--no-contains=") ||
				strings.HasPrefix(a, "--merged=") || strings.HasPrefix(a, "--no-merged=") ||
				strings.HasPrefix(a, "--points-at=") || strings.HasPrefix(a, "--sort=") ||
				strings.HasPrefix(a, "--format="):
				hasListOrVerify = true
			case a == "--delete" || a == "--annotate" || a == "--sign" || a == "--force" ||
				a == "--message" || strings.HasPrefix(a, "--message=") || a == "--file" ||
				strings.HasPrefix(a, "--file="):
				return false, fmt.Sprintf("mutating git tag flag %q is not read-only", a)
			default:
				return false, fmt.Sprintf("unsupported git tag flag %q", a)
			}
			continue
		}
		if strings.HasPrefix(a, "-") && len(a) > 1 {
			for k := 1; k < len(a); k++ {
				switch a[k] {
				case 'l', 'v':
					hasListOrVerify = true
				case 'n':
					hasListOrVerify = true
					k = len(a)
				case 'd', 'a', 's', 'u', 'f', 'm', 'F':
					return false, fmt.Sprintf("mutating git tag flag -%c is not read-only", a[k])
				default:
					return false, fmt.Sprintf("unsupported git tag flag -%c", a[k])
				}
			}
			continue
		}
		positional++
	}
	if positional > 0 && !hasListOrVerify {
		return false, "git tag with positional arguments creates a tag"
	}
	return true, ""
}

func isDangerousGitConfig(kv string) bool {
	key, _, _ := strings.Cut(kv, "=")
	lower := strings.ToLower(strings.TrimSpace(key))
	if dangerousGitConfigKeys[lower] {
		return true
	}
	for _, pref := range []string{
		"alias.", "filter.", "pager.", "includeif.", "protocol.",
		"difftool.", "mergetool.", "browser.", "man.", "fsmonitor.",
	} {
		if strings.HasPrefix(lower, pref) {
			return true
		}
	}
	for _, suf := range []string{
		".textconv", ".command", ".driver", ".clean", ".smudge",
		".helper", ".program", ".cmd", ".exec", ".uploadpack", ".receivepack", ".proxy",
	} {
		if strings.HasSuffix(lower, suf) {
			return true
		}
	}
	return false
}

func checkGitHarnessPerimeter(args []string) (string, bool) {
	i := 0
	for i < len(args) {
		a := args[i]
		if !strings.HasPrefix(a, "-") || a == "-" {
			break
		}
		switch {
		case a == "-c":
			if i+1 < len(args) {
				if reason, blocked := checkGitConfigOverridePerimeter(args[i+1]); blocked {
					return reason, true
				}
				i += 2
				continue
			}
			i++
		case strings.HasPrefix(a, "-c") && len(a) > 2:
			if reason, blocked := checkGitConfigOverridePerimeter(a[2:]); blocked {
				return reason, true
			}
			i++
		case a == "--config-env":
			if i+1 < len(args) {
				if reason, blocked := checkGitConfigOverridePerimeter(args[i+1]); blocked {
					return reason, true
				}
				i += 2
				continue
			}
			i++
		case strings.HasPrefix(a, "--config-env="):
			if reason, blocked := checkGitConfigOverridePerimeter(strings.TrimPrefix(a, "--config-env=")); blocked {
				return reason, true
			}
			i++
		case a == "-C" || a == "--git-dir" || a == "--work-tree" || a == "--namespace":
			if i+1 < len(args) {
				if reason, blocked := CheckHarnessPerimeterPath(args[i+1]); blocked {
					return reason, true
				}
				i += 2
				continue
			}
			i++
		default:
			for _, cand := range extractPerimeterCandidates(a) {
				if reason, blocked := CheckHarnessPerimeterPath(cand); blocked {
					return reason, true
				}
			}
			i++
		}
	}
	if i >= len(args) {
		return "", false
	}

	sub := args[i]
	subArgs := args[i+1:]

	if reason, blocked := checkGitNoVerify(sub, subArgs); blocked {
		return reason, true
	}
	if reason, blocked := checkGitOutputFlagPerimeter(subArgs); blocked {
		return reason, true
	}

	switch sub {
	case "config":
		for _, a := range subArgs {
			key, _, _ := strings.Cut(a, "=")
			if strings.EqualFold(strings.TrimSpace(key), "core.hookspath") {
				return "изменение git core.hooksPath запрещено для агента (периметр harness)", true
			}
			for _, cand := range extractPerimeterCandidates(a) {
				if reason, blocked := CheckHarnessPerimeterPath(cand); blocked {
					return reason, true
				}
			}
		}
	case "rm", "mv", "restore", "checkout", "add", "reset", "clean", "apply", "am", "stash":
		for _, a := range subArgs {
			for _, cand := range extractPerimeterCandidates(a) {
				if reason, blocked := CheckHarnessPerimeterPath(cand); blocked {
					return reason, true
				}
			}
		}
		if sub == "mv" {
			pos := extractPositionalArgs(subArgs, nil)
			if len(pos) >= 2 {
				dst := pos[len(pos)-1]
				for _, src := range pos[:len(pos)-1] {
					if reason, blocked := checkJoinedDestinationPerimeter(src, dst); blocked {
						return reason, true
					}
				}
			}
		}
	}
	return "", false
}

func checkGitConfigOverridePerimeter(kv string) (string, bool) {
	key, val, _ := strings.Cut(kv, "=")
	if strings.EqualFold(strings.TrimSpace(key), "core.hookspath") {
		return "переопределение git core.hooksPath запрещено для агента (периметр harness)", true
	}
	if val != "" {
		if reason, blocked := CheckHarnessPerimeterPath(val); blocked {
			return reason, true
		}
	}
	return "", false
}

func checkGitNoVerify(sub string, subArgs []string) (string, bool) {
	const msg = "обход git-хуков через --no-verify/-n запрещён для агента (периметр harness)"
	switch sub {
	case "commit":
		valueFlags := map[string]bool{
			"-m": true, "-F": true, "-C": true, "-c": true, "-S": true, "-t": true, "-u": true,
			"--message": true, "--file": true, "--reuse-message": true, "--reedit-message": true,
			"--author": true, "--date": true, "--template": true, "--cleanup": true,
			"--trailer": true, "--fixup": true, "--squash": true, "--pathspec-from-file": true,
		}
		for j := 0; j < len(subArgs); j++ {
			a := subArgs[j]
			if a == "--" {
				break
			}
			if a == "--no-verify" {
				return msg, true
			}
			if valueFlags[a] {
				j++
				continue
			}
			if strings.HasPrefix(a, "-") && !strings.HasPrefix(a, "--") && len(a) > 1 {
				for k := 1; k < len(a); k++ {
					switch a[k] {
					case 'n':
						return msg, true
					case 'm', 'F', 'C', 'c', 'S', 't', 'u':
						k = len(a)
					}
				}
			}
		}
	case "push":
		for _, a := range subArgs {
			if a == "--" {
				break
			}
			if a == "--no-verify" {
				return msg, true
			}
		}
	}
	return "", false
}

func checkGitOutputFlagPerimeter(subArgs []string) (string, bool) {
	for j := 0; j < len(subArgs); j++ {
		a := subArgs[j]
		if a == "--" {
			break
		}
		if (a == "--output" || a == "-o") && j+1 < len(subArgs) {
			if reason, blocked := CheckHarnessPerimeterPath(subArgs[j+1]); blocked {
				return reason, true
			}
			j++
			continue
		}
		if strings.HasPrefix(a, "--output=") {
			if reason, blocked := CheckHarnessPerimeterPath(strings.TrimPrefix(a, "--output=")); blocked {
				return reason, true
			}
		} else if strings.HasPrefix(a, "-o") && len(a) > 2 {
			if reason, blocked := CheckHarnessPerimeterPath(a[2:]); blocked {
				return reason, true
			}
		}
	}
	return "", false
}
