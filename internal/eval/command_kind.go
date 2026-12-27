package eval

import (
	"context"
	"path/filepath"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

type skipWebModulesCtxKey struct{}

func withSkipWebModulesIf(ctx context.Context, skip bool) context.Context {
	if !skip {
		return ctx
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, skipWebModulesCtxKey{}, true)
}

func runEvalCommands(ctx context.Context, dir string, env, commands []string, failFast bool) ([]CheckResult, bool) {
	checks := make([]CheckResult, 0, len(commands))
	allPassed := true
	for _, cmdStr := range commands {
		res := runSingleCommand(ctx, dir, env, cmdStr)
		checks = append(checks, res)
		if !res.Passed {
			allPassed = false
			if failFast {
				break
			}
		}
	}
	return checks, allPassed
}

func shouldSkipWebModules(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	v, _ := ctx.Value(skipWebModulesCtxKey{}).(bool)
	return v
}

// commandsSkipWebNodeModules returns true only when every command in the slice
// parses cleanly as a simple static non-JS command (git read-only, go test/vet/
// build/list/doc/version/env without -exec/-toolexec/-vettool, golangci-lint,
// or vrn agent read-only checks). Any unrecognized command or dynamic shell
// construct fails closed to false so full web/node_modules bootstrap runs.
func commandsSkipWebNodeModules(commands []string) bool {
	if len(commands) == 0 {
		return false
	}
	for _, rawCmd := range commands {
		if !commandNeedsNoWebModules(rawCmd) {
			return false
		}
	}
	return true
}

func commandNeedsNoWebModules(rawCmd string) bool {
	trimmed := strings.TrimSpace(rawCmd)
	if trimmed == "" {
		return false
	}
	file, err := syntax.NewParser().Parse(strings.NewReader(trimmed), "")
	if err != nil || len(file.Stmts) == 0 {
		return false
	}
	for _, stmt := range file.Stmts {
		if !stmtNeedsNoWebModules(stmt) {
			return false
		}
	}
	return true
}

func stmtNeedsNoWebModules(stmt *syntax.Stmt) bool {
	if stmt == nil || stmt.Cmd == nil || stmt.Background || stmt.Coprocess || stmt.Negated || len(stmt.Redirs) > 0 {
		return false
	}
	switch cmd := stmt.Cmd.(type) {
	case *syntax.BinaryCmd:
		if cmd.Op != syntax.AndStmt {
			return false
		}
		return stmtNeedsNoWebModules(cmd.X) && stmtNeedsNoWebModules(cmd.Y)
	case *syntax.CallExpr:
		return callExprNeedsNoWebModules(cmd)
	default:
		return false
	}
}

func callExprNeedsNoWebModules(call *syntax.CallExpr) bool {
	if call == nil || len(call.Args) == 0 {
		return false
	}
	for _, assign := range call.Assigns {
		if assign == nil || assign.Array != nil || assign.Append || assign.Index != nil {
			return false
		}
		if assign.Value != nil {
			if _, ok := staticWordString(assign.Value); !ok {
				return false
			}
		}
	}
	argv := make([]string, 0, len(call.Args))
	for _, w := range call.Args {
		s, ok := staticWordString(w)
		if !ok {
			return false
		}
		argv = append(argv, s)
	}
	return argvNeedsNoWebModules(argv)
}

func staticWordString(w *syntax.Word) (string, bool) {
	if w == nil || len(w.Parts) == 0 {
		return "", false
	}
	var b strings.Builder
	for _, part := range w.Parts {
		switch p := part.(type) {
		case *syntax.Lit:
			b.WriteString(p.Value)
		case *syntax.SglQuoted:
			b.WriteString(p.Value)
		case *syntax.DblQuoted:
			for _, inner := range p.Parts {
				lit, ok := inner.(*syntax.Lit)
				if !ok {
					return "", false
				}
				b.WriteString(lit.Value)
			}
		default:
			return "", false
		}
	}
	return b.String(), true
}

func argvNeedsNoWebModules(argv []string) bool {
	if len(argv) < 2 {
		return false
	}
	bin := filepath.Base(argv[0])
	switch bin {
	case "git":
		return gitArgvNeedsNoWebModules(argv[1:])
	case "go":
		return goArgvNeedsNoWebModules(argv[1:])
	case "golangci-lint":
		return argv[1] == "run" || argv[1] == "version"
	case "vrn":
		return len(argv) >= 3 && argv[1] == "agent" && isVrnReadOnlySubcmd(argv[2])
	case "vrn-agent":
		return isVrnReadOnlySubcmd(argv[1])
	default:
		return false
	}
}

func gitArgvNeedsNoWebModules(args []string) bool {
	i := 0
	for i < len(args) {
		a := args[i]
		if a == "-c" || a == "-C" || a == "--git-dir" || a == "--work-tree" {
			i += 2
			continue
		}
		if a == "--no-pager" || a == "--no-replace-objects" || a == "--bare" ||
			strings.HasPrefix(a, "--git-dir=") || strings.HasPrefix(a, "--work-tree=") ||
			strings.HasPrefix(a, "-C") && len(a) > 2 {
			i++
			continue
		}
		break
	}
	if i >= len(args) {
		return false
	}
	switch args[i] {
	case "diff", "status", "rev-parse", "log", "show", "ls-files", "ls-tree", "cat-file", "merge-base", "check-ignore":
		return true
	default:
		return false
	}
}

func goArgvNeedsNoWebModules(args []string) bool {
	i := 0
	if i < len(args) && args[i] == "-C" {
		i += 2
	} else if i < len(args) && strings.HasPrefix(args[i], "-C=") {
		i++
	}
	if i >= len(args) {
		return false
	}
	switch args[i] {
	case "test", "vet", "build", "list", "doc", "version", "env":
	default:
		return false
	}
	for _, a := range args[i+1:] {
		if a == "-exec" || strings.HasPrefix(a, "-exec=") ||
			a == "-toolexec" || strings.HasPrefix(a, "-toolexec=") ||
			a == "-vettool" || strings.HasPrefix(a, "-vettool=") {
			return false
		}
	}
	return true
}

func isVrnReadOnlySubcmd(sub string) bool {
	switch sub {
	case "spec", "arch", "test-guard", "code", "adr", "doctor":
		return true
	default:
		return false
	}
}
