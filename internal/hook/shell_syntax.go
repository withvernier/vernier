package hook

import (
	"fmt"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

type shConv struct {
	src        string
	procWrites []Redirection
	scope      *shellScopeBuilder
}

func (p *shConv) recordScope() {
	if p.scope != nil {
		p.scope.record()
	}
}

func (p *shConv) stmts(list []*syntax.Stmt, depth int) ([]ShellCommand, error) {
	if p.scope != nil {
		p.scope.enter()
		defer p.scope.exit()
	}
	return p.stmtsInSameScope(list, depth)
}

func (p *shConv) stmtsInSameScope(list []*syntax.Stmt, depth int) ([]ShellCommand, error) {
	if depth > maxShellDepth {
		return nil, depthErr()
	}
	var out []ShellCommand
	for _, st := range list {
		cmds, err := p.stmt(st, depth)
		if err != nil {
			return nil, err
		}
		out = append(out, cmds...)
	}
	return out, nil
}

func (p *shConv) stmt(st *syntax.Stmt, depth int) ([]ShellCommand, error) {
	if st == nil {
		return nil, fmt.Errorf("empty shell command")
	}
	var cmds []ShellCommand
	var err error
	if st.Cmd == nil {
		if len(st.Redirs) == 0 {
			return nil, fmt.Errorf("empty shell command")
		}
		cmds, err = p.call(&syntax.CallExpr{}, st.Redirs, depth)
	} else {
		cmds, err = p.command(st.Cmd, st.Redirs, depth)
	}
	if err != nil {
		return nil, err
	}
	if len(cmds) > 0 {
		if raw := strings.TrimSpace(p.slice(st)); raw != "" {
			cmds[len(cmds)-1].Raw = raw
		}
	}
	return cmds, nil
}

func (p *shConv) command(cmd syntax.Command, redirs []*syntax.Redirect, depth int) ([]ShellCommand, error) {
	switch c := cmd.(type) {
	case *syntax.CallExpr:
		return p.call(c, redirs, depth)
	case *syntax.BinaryCmd:
		return p.binary(c, redirs, depth)
	case *syntax.Subshell:
		return p.nested(c.Stmts, redirs, depth, true)
	case *syntax.Block:
		return p.nested(c.Stmts, redirs, depth, false)
	case *syntax.TimeClause:
		return p.timeClause(c, redirs, depth)
	case *syntax.IfClause:
		return p.ifClause(c, redirs, depth)
	case *syntax.WhileClause:
		return p.whileClause(c, redirs, depth)
	case *syntax.ForClause:
		return p.forClause(c, redirs, depth)
	case *syntax.CaseClause:
		return p.caseClause(c, redirs, depth)
	case *syntax.FuncDecl:
		return p.bodyWithRedirs(c.Body, redirs, depth)
	case *syntax.DeclClause:
		return p.decl(c, redirs, depth)
	case *syntax.TestClause:
		return p.testClause(c, redirs, depth)
	case *syntax.ArithmCmd:
		return p.arithmCmd(c, redirs, depth)
	case *syntax.LetClause:
		return p.letClause(c, redirs, depth)
	case *syntax.CoprocClause:
		return p.bodyWithRedirs(c.Stmt, redirs, depth)
	case *syntax.TestDecl:
		return p.bodyWithRedirs(c.Body, redirs, depth)
	default:
		return nil, fmt.Errorf("unsupported shell command %T", cmd)
	}
}

func (p *shConv) bodyWithRedirs(body *syntax.Stmt, redirs []*syntax.Redirect, depth int) ([]ShellCommand, error) {
	cmds, err := p.stmt(body, depth)
	if err != nil {
		return nil, err
	}
	return p.attach(cmds, redirs, depth)
}

func (p *shConv) call(call *syntax.CallExpr, redirs []*syntax.Redirect, depth int) ([]ShellCommand, error) {
	prevProcWrites := p.procWrites
	p.procWrites = nil
	defer func() { p.procWrites = prevProcWrites }()

	var subs []ShellCommand
	var args []string
	var assigns []string
	for _, assign := range call.Assigns {
		text, nested, err := p.assign(assign, depth)
		if err != nil {
			return nil, err
		}
		subs = append(subs, nested...)
		if text != "" {
			assigns = append(assigns, text)
		}
	}
	for _, word := range call.Args {
		text, nested, err := p.word(word, depth)
		if err != nil {
			return nil, err
		}
		subs = append(subs, nested...)
		args = append(args, text)
	}
	rd, nested, err := p.redirects(redirs, depth)
	if err != nil {
		return nil, err
	}
	subs = append(subs, nested...)
	rd = append(rd, p.procWrites...)
	cmd := ShellCommand{
		Args:         nilArgs(args),
		EnvAssigns:   nilArgs(assigns),
		Redirections: nilRedirs(rd),
		HasSubshell:  len(subs) > 0,
	}
	p.recordScope()
	return append(subs, cmd), nil
}

func (p *shConv) binary(bin *syntax.BinaryCmd, redirs []*syntax.Redirect, depth int) ([]ShellCommand, error) {
	isPipe := p.scope != nil && (bin.Op == syntax.Pipe || bin.Op == syntax.PipeAll)
	if isPipe {
		p.scope.enter()
	}
	left, err := p.stmt(bin.X, depth)
	if isPipe {
		p.scope.exit()
	}
	if err != nil {
		return nil, err
	}
	if isPipe {
		p.scope.enter()
	}
	right, err := p.stmt(bin.Y, depth)
	if isPipe {
		p.scope.exit()
	}
	if err != nil {
		return nil, err
	}
	return p.attach(append(left, right...), redirs, depth)
}

func (p *shConv) nested(list []*syntax.Stmt, redirs []*syntax.Redirect, depth int, subshell bool) ([]ShellCommand, error) {
	if depth+1 > maxShellDepth {
		return nil, depthErr()
	}
	if subshell && p.scope != nil {
		p.scope.enter()
		inner, err := p.stmtsInSameScope(list, depth+1)
		p.scope.exit()
		if err != nil {
			return nil, err
		}
		if len(inner) == 0 {
			return nil, fmt.Errorf("empty subshell")
		}
		for i := range inner {
			inner[i].HasSubshell = true
		}
		return p.attachSubshellRedirs(inner, redirs, depth)
	}
	inner, err := p.stmtsInSameScope(list, depth+1)
	if err != nil {
		return nil, err
	}
	if len(inner) == 0 {
		return nil, fmt.Errorf("empty subshell")
	}
	if subshell {
		for i := range inner {
			inner[i].HasSubshell = true
		}
	}
	return p.attach(inner, redirs, depth)
}

func (p *shConv) attachSubshellRedirs(inner []ShellCommand, redirs []*syntax.Redirect, depth int) ([]ShellCommand, error) {
	extra, subs, err := p.redirects(redirs, depth)
	if err != nil {
		return nil, err
	}
	if len(p.procWrites) > 0 {
		extra = append(extra, p.procWrites...)
		p.procWrites = nil
	}
	if len(subs) > 0 {
		p.scope.swapTail(len(inner), len(subs))
		inner[len(inner)-1].HasSubshell = true
	}
	out := append(subs, inner...)
	if hasWriteRedirection(extra) {
		p.recordScope()
		out = append(out, ShellCommand{Redirections: nilRedirs(extra)})
		return out, nil
	}
	if len(extra) > 0 {
		last := &out[len(out)-1]
		last.Redirections = append(last.Redirections, extra...)
	}
	return out, nil
}

func hasWriteRedirection(redirs []Redirection) bool {
	for _, r := range redirs {
		if r.Writes {
			return true
		}
	}
	return false
}

func (p *shConv) timeClause(clause *syntax.TimeClause, redirs []*syntax.Redirect, depth int) ([]ShellCommand, error) {
	var inner []ShellCommand
	var err error
	if clause.Stmt != nil {
		inner, err = p.stmt(clause.Stmt, depth)
		if err != nil {
			return nil, err
		}
	}
	prefix := []string{"time"}
	if clause.PosixFormat {
		prefix = append(prefix, "-p")
	}
	if len(inner) == 0 {
		inner = []ShellCommand{{Args: prefix}}
		p.recordScope()
	} else {
		inner[0].Args = append(prefix, inner[0].Args...)
	}
	return p.attach(inner, redirs, depth)
}

func (p *shConv) ifClause(clause *syntax.IfClause, redirs []*syntax.Redirect, depth int) ([]ShellCommand, error) {
	var out []ShellCommand
	for cur := clause; cur != nil; cur = cur.Else {
		cond, err := p.stmtsInSameScope(cur.Cond, depth)
		if err != nil {
			return nil, err
		}
		body, err := p.stmtsInSameScope(cur.Then, depth)
		if err != nil {
			return nil, err
		}
		out = append(out, cond...)
		out = append(out, body...)
	}
	return p.attach(out, redirs, depth)
}

func (p *shConv) whileClause(clause *syntax.WhileClause, redirs []*syntax.Redirect, depth int) ([]ShellCommand, error) {
	cond, err := p.stmtsInSameScope(clause.Cond, depth)
	if err != nil {
		return nil, err
	}
	body, err := p.stmtsInSameScope(clause.Do, depth)
	if err != nil {
		return nil, err
	}
	return p.attach(append(cond, body...), redirs, depth)
}

func (p *shConv) forClause(clause *syntax.ForClause, redirs []*syntax.Redirect, depth int) ([]ShellCommand, error) {
	prevProcWrites := p.procWrites
	p.procWrites = nil
	defer func() { p.procWrites = prevProcWrites }()

	var subs []ShellCommand
	switch loop := clause.Loop.(type) {
	case *syntax.WordIter:
		for _, word := range loop.Items {
			_, nested, err := p.word(word, depth)
			if err != nil {
				return nil, err
			}
			subs = append(subs, nested...)
		}
	case *syntax.CStyleLoop:
		for _, expr := range []syntax.ArithmExpr{loop.Init, loop.Cond, loop.Post} {
			nested, err := p.arithm(expr, depth)
			if err != nil {
				return nil, err
			}
			subs = append(subs, nested...)
		}
	}
	body, err := p.stmtsInSameScope(clause.Do, depth)
	if err != nil {
		return nil, err
	}
	return p.attach(append(subs, body...), redirs, depth)
}

func (p *shConv) caseClause(clause *syntax.CaseClause, redirs []*syntax.Redirect, depth int) ([]ShellCommand, error) {
	prevProcWrites := p.procWrites
	p.procWrites = nil
	defer func() { p.procWrites = prevProcWrites }()

	var out []ShellCommand
	if clause.Word != nil {
		_, nested, err := p.word(clause.Word, depth)
		if err != nil {
			return nil, err
		}
		out = append(out, nested...)
	}
	for _, item := range clause.Items {
		for _, pattern := range item.Patterns {
			_, nested, err := p.word(pattern, depth)
			if err != nil {
				return nil, err
			}
			out = append(out, nested...)
		}
		body, err := p.stmtsInSameScope(item.Stmts, depth)
		if err != nil {
			return nil, err
		}
		out = append(out, body...)
	}
	return p.attach(out, redirs, depth)
}

func (p *shConv) decl(clause *syntax.DeclClause, redirs []*syntax.Redirect, depth int) ([]ShellCommand, error) {
	prevProcWrites := p.procWrites
	p.procWrites = nil
	defer func() { p.procWrites = prevProcWrites }()

	args := []string{clause.Variant.Value}
	var subs []ShellCommand
	for _, assign := range clause.Args {
		text, nested, err := p.assign(assign, depth)
		if err != nil {
			return nil, err
		}
		subs = append(subs, nested...)
		if text != "" {
			args = append(args, text)
		}
	}
	cmd := ShellCommand{Args: args, HasSubshell: len(subs) > 0}
	p.recordScope()
	return p.attach(append(subs, cmd), redirs, depth)
}

func (p *shConv) testClause(clause *syntax.TestClause, redirs []*syntax.Redirect, depth int) ([]ShellCommand, error) {
	prevProcWrites := p.procWrites
	p.procWrites = nil
	defer func() { p.procWrites = prevProcWrites }()

	words := testWords(clause.X)
	args := []string{"[["}
	var subs []ShellCommand
	for _, word := range words {
		text, nested, err := p.word(word, depth)
		if err != nil {
			return nil, err
		}
		subs = append(subs, nested...)
		args = append(args, text)
	}
	args = append(args, "]]")
	cmd := ShellCommand{Args: args, HasSubshell: len(subs) > 0}
	p.recordScope()
	return p.attach(append(subs, cmd), redirs, depth)
}

func testWords(expr syntax.TestExpr) []*syntax.Word {
	switch n := expr.(type) {
	case *syntax.Word:
		return []*syntax.Word{n}
	case *syntax.BinaryTest:
		return append(testWords(n.X), testWords(n.Y)...)
	case *syntax.UnaryTest:
		return testWords(n.X)
	case *syntax.ParenTest:
		return testWords(n.X)
	default:
		return nil
	}
}

func (p *shConv) arithmCmd(cmd *syntax.ArithmCmd, redirs []*syntax.Redirect, depth int) ([]ShellCommand, error) {
	subs, err := p.arithm(cmd.X, depth)
	if err != nil {
		return nil, err
	}
	text := p.slice(cmd)
	shell := ShellCommand{Args: []string{text}, HasSubshell: len(subs) > 0}
	p.recordScope()
	return p.attach(append(subs, shell), redirs, depth)
}

func (p *shConv) letClause(clause *syntax.LetClause, redirs []*syntax.Redirect, depth int) ([]ShellCommand, error) {
	var subs []ShellCommand
	args := []string{"let"}
	for _, expr := range clause.Exprs {
		nested, err := p.arithm(expr, depth)
		if err != nil {
			return nil, err
		}
		subs = append(subs, nested...)
		if text := p.slice(expr); text != "" {
			args = append(args, text)
		}
	}
	cmd := ShellCommand{Args: args, HasSubshell: len(subs) > 0}
	p.recordScope()
	return p.attach(append(subs, cmd), redirs, depth)
}

func (p *shConv) attach(cmds []ShellCommand, redirs []*syntax.Redirect, depth int) ([]ShellCommand, error) {
	extra, subs, err := p.redirects(redirs, depth)
	if err != nil {
		return nil, err
	}
	if len(p.procWrites) > 0 {
		extra = append(extra, p.procWrites...)
		p.procWrites = nil
	}
	if len(cmds) == 0 {
		if len(extra) == 0 && len(subs) == 0 {
			return nil, nil
		}
		cmds = []ShellCommand{{Redirections: nilRedirs(extra), HasSubshell: len(subs) > 0}}
		p.recordScope()
		return append(subs, cmds...), nil
	}
	if len(extra) > 0 {
		last := &cmds[len(cmds)-1]
		last.Redirections = append(last.Redirections, extra...)
	}
	if len(subs) > 0 {
		cmds[len(cmds)-1].HasSubshell = true
		if p.scope != nil {
			p.scope.swapTail(len(cmds), len(subs))
		}
	}
	return append(subs, cmds...), nil
}

func nilArgs(args []string) []string {
	if len(args) == 0 {
		return nil
	}
	return args
}

func nilRedirs(redirs []Redirection) []Redirection {
	if len(redirs) == 0 {
		return nil
	}
	return redirs
}
