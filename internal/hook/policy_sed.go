package hook

import (
	"fmt"
	"strings"
)

var readOnlySedLongFlags = map[string]bool{
	"--quiet":           true,
	"--silent":          true,
	"--regexp-extended": true,
	"--posix":           true,
	"--unbuffered":      true,
	"--null-data":       true,
}

func isReadOnlySed(args []string) (bool, string) {
	var scripts []string
	hasExplicitScript := false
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
		var sc, reason string
		var hasScript bool
		if strings.HasPrefix(a, "--") {
			sc, hasScript, i, reason = parseReadOnlySedLongFlag(args, i)
		} else {
			sc, hasScript, i, reason = parseReadOnlySedShortFlags(args, i)
		}
		if reason != "" {
			return false, reason
		}
		if hasScript {
			scripts = append(scripts, sc)
			hasExplicitScript = true
		}
	}

	if !hasExplicitScript {
		if i >= len(args) {
			return false, "sed missing script"
		}
		scripts = append(scripts, args[i])
	}

	for _, sc := range scripts {
		if !sedScriptIsReadOnly(sc) {
			return false, fmt.Sprintf("sed script %q contains write or execute command", sc)
		}
	}
	return true, ""
}

func parseReadOnlySedLongFlag(args []string, i int) (string, bool, int, string) {
	a := args[i]
	switch {
	case a == "--in-place" || strings.HasPrefix(a, "--in-place="):
		return "", false, i, "sed --in-place mutates files"
	case a == "--file" || strings.HasPrefix(a, "--file="):
		return "", false, i, "sed --file cannot be verified as read-only"
	case a == "--expression":
		if i+1 >= len(args) {
			return "", false, i, "sed --expression missing script"
		}
		return args[i+1], true, i + 2, ""
	case strings.HasPrefix(a, "--expression="):
		return strings.TrimPrefix(a, "--expression="), true, i + 1, ""
	case readOnlySedLongFlags[a]:
		return "", false, i + 1, ""
	default:
		return "", false, i, fmt.Sprintf("unsupported sed flag %q", a)
	}
}

func parseReadOnlySedShortFlags(args []string, i int) (string, bool, int, string) {
	// Short flags (may be clustered, e.g. -ni, -nE, -i.bak).
	flags := args[i][1:]
	for j := 0; j < len(flags); j++ {
		f := flags[j]
		switch f {
		case 'i':
			return "", false, i, "sed -i mutates files in-place"
		case 'f':
			return "", false, i, "sed -f cannot be verified as read-only"
		case 'e':
			if j+1 < len(flags) {
				return flags[j+1:], true, i + 1, ""
			}
			if i+1 >= len(args) {
				return "", false, i, "sed -e missing script"
			}
			return args[i+1], true, i + 2, ""
		case 'n', 'E', 'r', 'u', 'z', 'l':
			continue
		default:
			return "", false, i, fmt.Sprintf("unsupported sed flag -%c", f)
		}
	}
	return "", false, i + 1, ""
}

type sedParsedArgs struct {
	scripts, scriptFiles, positional []string
	inPlace, hasFileFlag             bool
}

func parseSedArgs(args []string) sedParsedArgs {
	var parsed sedParsedArgs
	hasScriptFlag := false

	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			parsed.positional = append(parsed.positional, args[i+1:]...)
			break
		}
		if !strings.HasPrefix(a, "-") || a == "-" {
			parsed.positional = append(parsed.positional, args[i:]...)
			break
		}
		var flagHasScript bool
		if strings.HasPrefix(a, "--") {
			i, flagHasScript = parseSedLongArg(args, i, &parsed)
		} else {
			i, flagHasScript = parseSedShortArgs(args, i, &parsed)
		}
		if flagHasScript {
			hasScriptFlag = true
		}
	}

	if !hasScriptFlag && len(parsed.positional) > 0 {
		parsed.scripts = append(parsed.scripts, parsed.positional[0])
		parsed.positional = parsed.positional[1:]
	}
	return parsed
}

func parseSedLongArg(args []string, i int, parsed *sedParsedArgs) (int, bool) {
	a := args[i]
	switch {
	case a == "--in-place" || strings.HasPrefix(a, "--in-place="):
		parsed.inPlace = true
		return i, false
	case a == "--expression":
		if i+1 < len(args) {
			parsed.scripts = append(parsed.scripts, args[i+1])
			i++
		}
		return i, true
	case strings.HasPrefix(a, "--expression="):
		parsed.scripts = append(parsed.scripts, strings.TrimPrefix(a, "--expression="))
		return i, true
	case a == "--file":
		parsed.hasFileFlag = true
		if i+1 < len(args) {
			parsed.scriptFiles = append(parsed.scriptFiles, args[i+1])
			i++
		}
		return i, true
	case strings.HasPrefix(a, "--file="):
		parsed.hasFileFlag = true
		parsed.scriptFiles = append(parsed.scriptFiles, strings.TrimPrefix(a, "--file="))
		return i, true
	default:
		return i, false
	}
}

func parseSedShortArgs(args []string, i int, parsed *sedParsedArgs) (int, bool) {
	flags := args[i][1:]
	for j := 0; j < len(flags); j++ {
		switch flags[j] {
		case 'i':
			parsed.inPlace = true
			return consumeSedInPlaceSuffix(args, i, flags, j), false
		case 'e':
			val, ok, next := consumeSedFlagValue(args, i, flags, j)
			if ok {
				parsed.scripts = append(parsed.scripts, val)
			}
			return next, true
		case 'f':
			parsed.hasFileFlag = true
			val, ok, next := consumeSedFlagValue(args, i, flags, j)
			if ok {
				parsed.scriptFiles = append(parsed.scriptFiles, val)
			}
			return next, true
		}
	}
	return i, false
}

func consumeSedInPlaceSuffix(args []string, i int, flags string, j int) int {
	if j+1 < len(flags) || i+1 >= len(args) {
		return i
	}
	next := args[i+1]
	if next == "" || (strings.HasPrefix(next, ".") && i+3 < len(args)) {
		return i + 1
	}
	return i
}

func consumeSedFlagValue(args []string, i int, flags string, j int) (string, bool, int) {
	if j+1 < len(flags) {
		return flags[j+1:], true, i
	}
	if i+1 < len(args) {
		return args[i+1], true, i + 1
	}
	return "", false, i
}

type sedScriptInfo struct {
	readTargets, writeTargets, execBodies []string
	hasWrite, hasExec, hasRead, malformed bool
}

func appendSedPathTarget(dst []string, raw string) []string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return dst
	}
	dst = append(dst, trimmed)
	if before, _, ok := strings.Cut(trimmed, ";"); ok {
		if b := strings.TrimSpace(before); b != "" {
			dst = append(dst, b)
		}
	}
	if before := strings.TrimSpace(strings.TrimRight(trimmed, "}")); before != "" && before != trimmed {
		dst = append(dst, before)
	}
	return dst
}

func inspectSedScript(script string) sedScriptInfo {
	var info sedScriptInfo
	i := 0
	for i < len(script) {
		i = skipSedSeparators(script, i)
		if i >= len(script) {
			break
		}
		i = skipSedAddress(script, i)
		if i >= len(script) {
			break
		}
		i = skipSedCommandPrefix(script, i)
		if i >= len(script) {
			break
		}

		cmd := script[i]
		i++
		var malformed bool
		i, malformed = inspectSedCommand(script, i, cmd, &info)
		if malformed {
			info.malformed = true
			return info
		}
	}
	return info
}

func inspectSedCommand(script string, i int, cmd byte, info *sedScriptInfo) (int, bool) {
	switch cmd {
	case 'w', 'W':
		info.hasWrite = true
		raw, next := scanSedLine(script, i)
		info.writeTargets = appendSedPathTarget(info.writeTargets, raw)
		return next, false
	case 'r', 'R':
		info.hasRead = true
		raw, next := scanSedLine(script, i)
		info.readTargets = appendSedPathTarget(info.readTargets, raw)
		return next, false
	case 'e':
		info.hasExec = true
		raw, next := scanSedLine(script, i)
		if body := strings.TrimSpace(raw); body != "" {
			info.execBodies = append(info.execBodies, body)
		}
		return next, false
	case 's', 'y':
		return inspectSedSubstitute(script, i, info)
	case '#':
		_, next := scanSedLine(script, i)
		return next, false
	case 'a', 'c', 'i', 'b', 't', 'T', ':':
		return scanSedSimpleArg(script, i), false
	default:
		// Single-char commands (p, d, D, n, N, q, Q, g, G, h, H, x, l, =, P, etc.)
		return i, false
	}
}

func inspectSedSubstitute(script string, i int, info *sedScriptInfo) (int, bool) {
	if i >= len(script) {
		return i, true
	}
	delim := script[i]
	i++
	var closed bool
	i, closed = skipSedDelimited(script, i, delim)
	if !closed {
		return i, true
	}
	i, closed = skipSedDelimited(script, i, delim)
	if !closed {
		return i, true
	}
	return inspectSedSubstituteFlags(script, i, info), false
}

func inspectSedSubstituteFlags(script string, i int, info *sedScriptInfo) int {
	for i < len(script) && script[i] != ';' && script[i] != '\n' && script[i] != '}' {
		fl := script[i]
		i++
		switch fl {
		case 'e':
			info.hasExec = true
		case 'w', 'W':
			info.hasWrite = true
			var raw string
			raw, i = scanSedLine(script, i)
			info.writeTargets = appendSedPathTarget(info.writeTargets, raw)
			return i
		}
	}
	return i
}

func skipSedSeparators(s string, i int) int {
	for i < len(s) && (s[i] == ' ' || s[i] == '\t' || s[i] == '\n' || s[i] == ';') {
		i++
	}
	return i
}

func skipSedCommandPrefix(s string, i int) int {
	for i < len(s) && (s[i] == ' ' || s[i] == '\t' || s[i] == '!' || s[i] == '{' || s[i] == '}') {
		i++
	}
	return i
}

func scanSedLine(s string, i int) (string, int) {
	start := i
	for i < len(s) && s[i] != '\n' {
		i++
	}
	return s[start:i], i
}

func scanSedSimpleArg(s string, i int) int {
	for i < len(s) && s[i] != '\n' && s[i] != ';' {
		i++
	}
	return i
}

func sedScriptIsReadOnly(script string) bool {
	info := inspectSedScript(script)
	return !info.hasWrite && !info.hasExec && !info.hasRead && !info.malformed
}

func skipSedAddress(s string, i int) int {
	for range 2 {
		for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
			i++
		}
		if i >= len(s) {
			return i
		}
		switch {
		case s[i] >= '0' && s[i] <= '9':
			for i < len(s) && s[i] >= '0' && s[i] <= '9' {
				i++
			}
		case s[i] == '$':
			i++
		case s[i] == '/':
			i, _ = skipSedDelimited(s, i+1, '/')
		case s[i] == '\\' && i+1 < len(s):
			i, _ = skipSedDelimited(s, i+2, s[i+1])
		default:
			return i
		}
		for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
			i++
		}
		if i < len(s) && s[i] == ',' {
			i++
			continue
		}
		break
	}
	return i
}

func skipSedDelimited(s string, i int, delim byte) (int, bool) {
	for i < len(s) {
		if s[i] == '\\' && i+1 < len(s) {
			i += 2
			continue
		}
		if s[i] == delim {
			return i + 1, true
		}
		i++
	}
	return i, false
}
