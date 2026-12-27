package hook

import (
	"fmt"
	"strings"
)

func isExtraReadOnlyCommand(base string, args []string) (handled bool, ok bool, reason string) {
	switch base {
	case "javap":
		ok, reason = isReadOnlyJavap(args)
		return true, ok, reason
	case "nl":
		return true, true, ""
	case "cd":
		ok, reason = isReadOnlyCd(args)
		return true, ok, reason
	case "bun":
		ok, reason = isReadOnlyBun(args)
		return true, ok, reason
	case "golangci-lint":
		ok, reason = isReadOnlyGolangciLint(args)
		return true, ok, reason
	case "kubectl":
		ok, reason = isReadOnlyKubectl(args)
		return true, ok, reason
	default:
		return false, false, ""
	}
}

func isReadOnlyJavap(args []string) (bool, string) {
	for _, a := range args {
		if a == "--" {
			break
		}
		if strings.HasPrefix(a, "-J") {
			return false, fmt.Sprintf("javap JVM option %q is not allowed in read-only mode", a)
		}
	}
	return true, ""
}

func isReadOnlyCd(args []string) (bool, string) {
	var pos []string
	endOpts := false
	for _, a := range args {
		if !endOpts && a == "--" {
			endOpts = true
			continue
		}
		if !endOpts && strings.HasPrefix(a, "-") && len(a) > 1 {
			switch a {
			case "-L", "-P", "-e", "-@":
				continue
			default:
				return false, fmt.Sprintf("unsupported cd flag %q", a)
			}
		}
		pos = append(pos, a)
	}
	if len(pos) > 1 {
		return false, "cd accepts at most one target directory in read-only mode"
	}
	if len(pos) == 1 && strings.ContainsAny(pos[0], "$`\x00") {
		return false, "cd target contains dynamic shell expansion"
	}
	return true, ""
}

func isReadOnlyBun(args []string) (bool, string) {
	if len(args) == 0 {
		return false, "bun missing subcommand"
	}
	sub, rest := args[0], args[1:]
	switch sub {
	case "--version", "-v":
		if len(rest) == 0 {
			return true, ""
		}
		return false, fmt.Sprintf("bun %s does not accept extra arguments in read-only mode", sub)
	case "test":
		return isReadOnlyBunTest(rest)
	case "run":
		return isReadOnlyBunRun(rest)
	default:
		return false, fmt.Sprintf("bun subcommand %q is not in read-only allowlist", sub)
	}
}

func isReadOnlyBunTest(args []string) (bool, string) {
	for _, a := range args {
		if a == "--" {
			break
		}
		if !strings.HasPrefix(a, "-") || a == "-" {
			continue
		}
		flagName, _, _ := strings.Cut(a, "=")
		lower := strings.ToLower(flagName)
		switch lower {
		case "-u", "--update-snapshots",
			"--coverage-dir", "--coverage-reporter",
			"--reporter-outfile", "--junit-outfile",
			"-o", "--outfile", "--output", "--output-file",
			"-w", "--write", "--fix",
			"-r", "--preload",
			"-c", "--config", "--env-file",
			"-e", "--eval", "-p", "--print":
			return false, fmt.Sprintf("bun test flag %q writes files or executes arbitrary code", a)
		}
		if !strings.HasPrefix(a, "--") && strings.ContainsAny(flagName[1:], "uorcepw") {
			return false, fmt.Sprintf("bun test flag %q writes files or executes arbitrary code", a)
		}
	}
	return true, ""
}

func isReadOnlyBunRun(args []string) (bool, string) {
	if len(args) == 0 {
		return false, "bun run missing script name"
	}
	script := args[0]
	switch script {
	case "lint", "typecheck", "check":
	default:
		return false, fmt.Sprintf("bun run script %q is not in read-only allowlist", script)
	}
	for _, a := range args[1:] {
		if !strings.HasPrefix(a, "-") || a == "-" || a == "--" {
			continue
		}
		flagName, _, _ := strings.Cut(a, "=")
		lower := strings.ToLower(flagName)
		switch lower {
		case "-w", "--write",
			"--fix", "--fix-type",
			"--unsafe", "--apply", "--apply-unsafe",
			"-u", "--update", "--update-snapshots",
			"-o", "--out", "--outfile", "--out-file", "--output", "--output-file",
			"--outdir", "--out-dir",
			"--emit", "--emit-declaration-only", "--emitdeclarationonly",
			"--declaration", "--tsbuildinfofile",
			"-r", "--preload", "-c", "--config", "--env-file":
			return false, fmt.Sprintf("bun run %s flag %q is not read-only", script, a)
		}
		if !strings.HasPrefix(a, "--") && strings.ContainsAny(flagName[1:], "wou") {
			return false, fmt.Sprintf("bun run %s flag %q is not read-only", script, a)
		}
	}
	return true, ""
}

func isReadOnlyGolangciLint(args []string) (bool, string) {
	if len(args) == 0 {
		return false, "golangci-lint missing subcommand"
	}
	sub, rest := args[0], args[1:]
	switch sub {
	case "version", "--version":
		if len(rest) == 0 {
			return true, ""
		}
		return false, fmt.Sprintf("golangci-lint %s does not accept extra arguments in read-only mode", sub)
	case "run":
	default:
		return false, fmt.Sprintf("golangci-lint subcommand %q is not in read-only allowlist", sub)
	}
	for i := 0; i < len(rest); i++ {
		a := rest[i]
		if a == "--" {
			break
		}
		if !strings.HasPrefix(a, "-") || a == "-" {
			continue
		}
		flagName, flagVal, hasEq := strings.Cut(a, "=")
		lower := strings.ToLower(flagName)
		switch lower {
		case "--fix":
			return false, fmt.Sprintf("golangci-lint run flag %q mutates files", a)
		case "--cpu-profile-path", "--mem-profile-path", "--trace-path":
			return false, fmt.Sprintf("golangci-lint run flag %q writes output files", a)
		case "--out-format":
			val := flagVal
			if !hasEq {
				if i+1 >= len(rest) {
					return false, "golangci-lint run --out-format missing value"
				}
				i++
				val = rest[i]
			}
			if golangciOutFormatWritesFile(val) {
				return false, fmt.Sprintf("golangci-lint run --out-format %q writes to a file", val)
			}
		default:
			if strings.HasPrefix(lower, "--output.") && strings.HasSuffix(lower, ".path") {
				val := flagVal
				if !hasEq {
					if i+1 >= len(rest) {
						return false, fmt.Sprintf("golangci-lint run %s missing value", flagName)
					}
					i++
					val = rest[i]
				}
				if !isStdoutOrStderrTarget(val) {
					return false, fmt.Sprintf("golangci-lint run %s=%q writes to a file", flagName, val)
				}
			}
		}
	}
	return true, ""
}

func golangciOutFormatWritesFile(val string) bool {
	for part := range strings.SplitSeq(val, ",") {
		if _, target, hasColon := strings.Cut(strings.TrimSpace(part), ":"); hasColon {
			if !isStdoutOrStderrTarget(target) {
				return true
			}
		}
	}
	return false
}

func isStdoutOrStderrTarget(target string) bool {
	switch strings.ToLower(strings.TrimSpace(target)) {
	case "stdout", "stderr":
		return true
	default:
		return false
	}
}
