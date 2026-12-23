package factsheet

import (
	"path"
	"regexp"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

var unexpandedShellVarRe = regexp.MustCompile(`\$(?:\{[A-Za-z_][A-Za-z0-9_]*\}|[A-Za-z_][A-Za-z0-9_]*)`)

func parseCommandPackages(command, goModule string) []string {
	return parseCommandPackagesWithMode(command, goModule, false)
}

func parseCommandPackagesWithMode(command, goModule string, skipGo bool) []string {
	if strings.TrimSpace(command) == "" {
		return nil
	}
	file, err := syntax.NewParser().Parse(strings.NewReader(command), "")
	if err != nil {
		return nil
	}
	type cwdFrame struct {
		restore bool
		cwd     string
	}
	var (
		out   []string
		stack []cwdFrame
		cwd   string
	)
	syntax.Walk(file, func(n syntax.Node) bool {
		if n == nil {
			top := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			if top.restore {
				cwd = top.cwd
			}
			return false
		}
		switch n.(type) {
		case *syntax.Subshell, *syntax.CmdSubst, *syntax.ProcSubst:
			stack = append(stack, cwdFrame{restore: true, cwd: cwd})
			return true
		}
		call, ok := n.(*syntax.CallExpr)
		if !ok || len(call.Args) == 0 {
			stack = append(stack, cwdFrame{})
			return true
		}
		words := stripCommandWrappers(extractShellWords(call.Args, command))
		if len(words) == 0 {
			stack = append(stack, cwdFrame{})
			return true
		}
		if words[0] == "cd" && len(words) >= 2 {
			cwd = joinShellCwd(cwd, words[1])
			return false
		}
		out = append(out, extractTestCmdPackages(words, cwd, goModule, skipGo)...)
		stack = append(stack, cwdFrame{})
		return true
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

func extractTestCmdPackages(words []string, cwd, goModule string, skipGo bool) []string {
	cmd := path.Base(words[0])
	switch cmd {
	case "go":
		if skipGo {
			return nil
		}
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
	"-asmflags": true, "-bench": true, "-benchtime": true, "-blockprofile": true,
	"-blockprofilerate": true, "-buildvcs": true, "-C": true, "-compiler": true,
	"-count": true, "-covermode": true, "-coverpkg": true, "-coverprofile": true,
	"-cpu": true, "-cpuprofile": true, "-exec": true, "-fuzz": true,
	"-fuzzminimizetime": true, "-fuzztime": true, "-gccgoflags": true, "-gcflags": true,
	"-gocoverdir": true, "-installsuffix": true, "-ldflags": true, "-list": true,
	"-memprofile": true, "-memprofilerate": true, "-mod": true, "-modfile": true,
	"-mutexprofile": true, "-mutexprofilefraction": true, "-o": true, "-outputdir": true,
	"-overlay": true, "-p": true, "-parallel": true, "-pkgdir": true,
	"-run": true, "-shuffle": true, "-skip": true, "-tags": true,
	"-timeout": true, "-toolexec": true, "-trace": true, "-vet": true,
}

var jsTestValueFlags = map[string]bool{
	"-t": true, "--test-name-pattern": true, "--filter": true, "--config": true,
	"-c": true, "--reporter": true, "--reporter-outfile": true, "--cwd": true,
	"--timeout": true, "--bail": true, "--max-concurrency": true, "--rerun-each": true,
	"--seed": true, "--preload": true, "-r": true,
}

func normalizeGoFlag(flag string) string {
	if strings.HasPrefix(flag, "--") && len(flag) > 2 {
		flag = flag[1:]
	}
	if rest, ok := strings.CutPrefix(flag, "-test."); ok {
		return "-" + rest
	}
	return flag
}

func containsUnexpandedShellVar(token string) bool {
	return unexpandedShellVarRe.MatchString(token)
}

func extractGoTestPackages(args []string, cwd, goModule string) []string {
	dir := cwd
	if len(args) >= 2 && (args[0] == "-C" || args[0] == "--C") {
		dir = joinShellCwd(dir, args[1])
		args = args[2:]
	} else if len(args) >= 1 && (strings.HasPrefix(args[0], "-C=") || strings.HasPrefix(args[0], "--C=")) {
		_, val, _ := strings.Cut(args[0], "=")
		dir = joinShellCwd(dir, val)
		args = args[1:]
	}
	if len(args) == 0 || args[0] != "test" {
		return nil
	}
	var pkgs []string
	sawUnexpandedVar := false
	for i := 1; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			break
		}
		if strings.HasPrefix(a, "-") {
			if !strings.Contains(a, "=") && goTestValueFlags[normalizeGoFlag(a)] && i+1 < len(args) {
				i++
			}
			continue
		}
		if containsUnexpandedShellVar(a) {
			sawUnexpandedVar = true
			continue
		}
		pkgs = append(pkgs, qualifyWithCwd(dir, normalizeEvalPattern(a, goModule)))
	}
	if len(pkgs) == 0 {
		if sawUnexpandedVar {
			return nil
		}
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
	sawUnexpandedVar := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			continue
		}
		if strings.HasPrefix(a, "-") {
			if !strings.Contains(a, "=") && jsTestValueFlags[a] && i+1 < len(args) {
				i++
			}
			continue
		}
		if containsUnexpandedShellVar(a) {
			sawUnexpandedVar = true
			continue
		}
		p := qualifyWithCwd(cwd, strings.TrimPrefix(a, "./"))
		pkgs = append(pkgs, p)
		if !strings.Contains(path.Base(p), ".") && !strings.HasSuffix(p, "/...") {
			pkgs = append(pkgs, p+"/...")
		}
	}
	if len(pkgs) == 0 {
		if sawUnexpandedVar {
			return nil
		}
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
