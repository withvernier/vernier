package factsheet

import (
	"path"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

func parseCommandPackages(command, goModule string) []string {
	if strings.TrimSpace(command) == "" {
		return nil
	}
	file, err := syntax.NewParser().Parse(strings.NewReader(command), "")
	if err != nil {
		return nil
	}
	var out []string
	cwd := ""
	syntax.Walk(file, func(n syntax.Node) bool {
		call, ok := n.(*syntax.CallExpr)
		if !ok || len(call.Args) == 0 {
			return true
		}
		words := stripCommandWrappers(extractShellWords(call.Args, command))
		if len(words) == 0 {
			return true
		}
		if words[0] == "cd" && len(words) >= 2 {
			cwd = joinShellCwd(cwd, words[1])
			return false
		}
		out = append(out, extractTestCmdPackages(words, cwd, goModule)...)
		return false
	})
	return out
}

func extractShellWords(args []*syntax.Word, command string) []string {
	out := make([]string, 0, len(args))
	for _, w := range args {
		if w == nil {
			continue
		}
		raw := command[w.Pos().Offset():w.End().Offset()]
		out = append(out, strings.Trim(raw, `"'`))
	}
	return out
}

func stripCommandWrappers(words []string) []string {
	for len(words) > 0 {
		switch words[0] {
		case "env", "command", "exec":
			words = words[1:]
			for len(words) > 0 && (strings.Contains(words[0], "=") || strings.HasPrefix(words[0], "-")) {
				words = words[1:]
			}
		default:
			if strings.Contains(words[0], "=") && !strings.HasPrefix(words[0], "-") {
				words = words[1:]
				continue
			}
			return words
		}
	}
	return words
}

func joinShellCwd(cwd, next string) string {
	next = strings.TrimPrefix(strings.TrimSuffix(next, "/"), "./")
	if next == "" || next == "." {
		return cwd
	}
	if cwd == "" {
		return next
	}
	return path.Clean(cwd + "/" + next)
}

func extractTestCmdPackages(words []string, cwd, goModule string) []string {
	cmd := path.Base(words[0])
	switch cmd {
	case "go":
		return extractGoTestPackages(words[1:], cwd, goModule)
	case "bun", "vitest", "jest", "npm", "pnpm", "yarn":
		return extractJSTestPackages(cmd, words[1:], cwd)
	case "make":
		return extractMakeTestPackages(words[1:])
	default:
		return nil
	}
}

var goTestValueFlags = map[string]bool{
	"-run": true, "-skip": true, "-bench": true, "-timeout": true, "-count": true,
	"-tags": true, "-cpu": true, "-parallel": true, "-coverpkg": true,
	"-coverprofile": true, "-covermode": true, "-o": true, "-vet": true,
	"-fuzz": true, "-fuzztime": true, "-ldflags": true, "-gcflags": true,
	"-exec": true, "-outputdir": true, "-C": true,
}

func extractGoTestPackages(args []string, cwd, goModule string) []string {
	dir := cwd
	if len(args) >= 2 && args[0] == "-C" {
		dir = joinShellCwd(dir, args[1])
		args = args[2:]
	} else if len(args) >= 1 && strings.HasPrefix(args[0], "-C=") {
		dir = joinShellCwd(dir, strings.TrimPrefix(args[0], "-C="))
		args = args[1:]
	}
	if len(args) == 0 || args[0] != "test" {
		return nil
	}
	var pkgs []string
	for i := 1; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			break
		}
		if strings.HasPrefix(a, "-") {
			if !strings.Contains(a, "=") && goTestValueFlags[a] && i+1 < len(args) {
				i++
			}
			continue
		}
		pkgs = append(pkgs, qualifyWithCwd(dir, normalizeEvalPattern(a, goModule)))
	}
	if len(pkgs) == 0 {
		if dir == "" {
			return []string{"."}
		}
		return []string{dir}
	}
	return pkgs
}

func extractJSTestPackages(cmd string, args []string, cwd string) []string {
	if cmd == "bun" || cmd == "npm" || cmd == "pnpm" || cmd == "yarn" {
		if len(args) == 0 || args[0] != "test" {
			return nil
		}
		args = args[1:]
	} else if len(args) > 0 && args[0] == "run" {
		args = args[1:]
	}
	var pkgs []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if strings.HasPrefix(a, "-") {
			if !strings.Contains(a, "=") && (a == "-t" || a == "--filter" || a == "--config" || a == "-c") && i+1 < len(args) {
				i++
			}
			continue
		}
		p := qualifyWithCwd(cwd, strings.TrimPrefix(a, "./"))
		pkgs = append(pkgs, p)
		if !strings.Contains(path.Base(p), ".") && !strings.HasSuffix(p, "/...") {
			pkgs = append(pkgs, p+"/...")
		}
	}
	if len(pkgs) == 0 {
		if cwd == "" {
			return []string{"..."}
		}
		return []string{cwd + "/..."}
	}
	return pkgs
}

func extractMakeTestPackages(args []string) []string {
	var pkgs []string
	for _, a := range args {
		switch a {
		case "test", "test-go":
			pkgs = append(pkgs, "...")
		case "test-web":
			pkgs = append(pkgs, "web/...")
		}
	}
	return pkgs
}

func qualifyWithCwd(cwd, pkg string) string {
	if cwd == "" || pkg == "" {
		return pkg
	}
	if pkg == "..." {
		return cwd + "/..."
	}
	if pkg == "." {
		return cwd
	}
	return path.Clean(cwd + "/" + pkg)
}
