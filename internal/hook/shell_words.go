package hook

import (
	"errors"
	"strconv"
	"strings"
	"unicode/utf8"

	"mvdan.cc/sh/v3/syntax"
)

var errRedirect = errors.New("missing redirect target")

func (p *shConv) assign(assign *syntax.Assign, depth int) (string, []ShellCommand, error) {
	var subs []ShellCommand
	var valText string
	if assign.Value != nil {
		text, nested, err := p.word(assign.Value, depth)
		if err != nil {
			return "", nil, err
		}
		valText = text
		subs = append(subs, nested...)
	}
	if assign.Index != nil {
		nested, err := p.arithm(assign.Index, depth)
		if err != nil {
			return "", nil, err
		}
		subs = append(subs, nested...)
	}
	if assign.Array != nil {
		for _, elem := range assign.Array.Elems {
			if elem.Index != nil {
				nested, err := p.arithm(elem.Index, depth)
				if err != nil {
					return "", nil, err
				}
				subs = append(subs, nested...)
			}
			if elem.Value == nil {
				continue
			}
			_, nested, err := p.word(elem.Value, depth)
			if err != nil {
				return "", nil, err
			}
			subs = append(subs, nested...)
		}
	}
	if assign.Naked && assign.Name == nil && assign.Value != nil {
		return valText, subs, nil
	}
	if !assign.Naked && assign.Name != nil && assign.Index == nil && assign.Array == nil {
		if assign.Append {
			return assign.Name.Value + "+=" + valText, subs, nil
		}
		return assign.Name.Value + "=" + valText, subs, nil
	}
	return p.slice(assign), subs, nil
}

func (p *shConv) redirects(list []*syntax.Redirect, depth int) ([]Redirection, []ShellCommand, error) {
	var redirs []Redirection
	var subs []ShellCommand
	for _, redir := range list {
		if redir == nil || redir.Word == nil {
			return nil, nil, errMissingRedirect()
		}
		target, nested, err := p.word(redir.Word, depth)
		if err != nil {
			return nil, nil, err
		}
		subs = append(subs, nested...)
		if redir.Hdoc != nil {
			_, nested, err = p.word(redir.Hdoc, depth)
			if err != nil {
				return nil, nil, err
			}
			subs = append(subs, nested...)
		}
		op := redir.Op.String()
		stored := op
		if redir.N != nil {
			stored = redir.N.Value + op
		}
		redirs = append(redirs, Redirection{
			Op:     stored,
			Raw:    p.slice(redir.Word),
			Target: target,
			Writes: isWriteRedirection(op, target),
		})
	}
	return redirs, subs, nil
}

func errMissingRedirect() error {
	return errRedirect
}

func (p *shConv) word(word *syntax.Word, depth int) (string, []ShellCommand, error) {
	if word == nil {
		return "", nil, nil
	}
	var b []byte
	var subs []ShellCommand
	nested, err := p.writeParts(&b, word.Parts, depth, false)
	if err != nil {
		return "", nil, err
	}
	subs = append(subs, nested...)
	return string(b), subs, nil
}

func (p *shConv) writeParts(buf *[]byte, parts []syntax.WordPart, depth int, inDouble bool) ([]ShellCommand, error) {
	var subs []ShellCommand
	for _, part := range parts {
		nested, err := p.writePart(buf, part, depth, inDouble)
		if err != nil {
			return nil, err
		}
		subs = append(subs, nested...)
	}
	return subs, nil
}

func (p *shConv) writePart(buf *[]byte, part syntax.WordPart, depth int, inDouble bool) ([]ShellCommand, error) {
	switch n := part.(type) {
	case *syntax.Lit:
		*buf = append(*buf, unescapeLiteral(n.Value, inDouble)...)
		return nil, nil
	case *syntax.SglQuoted:
		if n.Dollar {
			*buf = append(*buf, decodeANSIQuoted(n.Value)...)
		} else {
			*buf = append(*buf, n.Value...)
		}
		return nil, nil
	case *syntax.DblQuoted:
		return p.writeParts(buf, n.Parts, depth, true)
	case *syntax.ParamExp:
		*buf = append(*buf, p.slice(n)...)
		return p.param(n, depth+1)
	case *syntax.CmdSubst:
		return p.cmdSubst(buf, n, depth)
	case *syntax.ProcSubst:
		return p.procSubst(buf, n, depth)
	case *syntax.ArithmExp:
		*buf = append(*buf, p.slice(n)...)
		return p.arithm(n.X, depth+1)
	case *syntax.BraceExp:
		if len(n.Elems) == 0 {
			*buf = append(*buf, '{', '}')
			return nil, nil
		}
		*buf = append(*buf, p.slice(n)...)
		var subs []ShellCommand
		for _, elem := range n.Elems {
			_, nested, err := p.word(elem, depth)
			if err != nil {
				return nil, err
			}
			subs = append(subs, nested...)
		}
		return subs, nil
	default:
		*buf = append(*buf, p.slice(part)...)
		return nil, nil
	}
}

func (p *shConv) cmdSubst(buf *[]byte, subst *syntax.CmdSubst, depth int) ([]ShellCommand, error) {
	if depth+1 > maxShellDepth {
		return nil, depthErr()
	}
	*buf = append(*buf, p.slice(subst)...)
	inner, err := p.stmts(subst.Stmts, depth+1)
	if err != nil {
		return nil, err
	}
	for i := range inner {
		inner[i].HasSubshell = true
	}
	return inner, nil
}

func (p *shConv) procSubst(buf *[]byte, subst *syntax.ProcSubst, depth int) ([]ShellCommand, error) {
	if depth+1 > maxShellDepth {
		return nil, depthErr()
	}
	raw := p.slice(subst)
	*buf = append(*buf, raw...)
	inner, err := p.stmts(subst.Stmts, depth+1)
	if err != nil {
		return nil, err
	}
	for i := range inner {
		inner[i].HasSubshell = true
	}
	if subst.Op == syntax.CmdOut {
		p.procWrites = append(p.procWrites, Redirection{
			Op:     ">(",
			Raw:    raw,
			Target: raw,
			Writes: true,
		})
	}
	return inner, nil
}

func (p *shConv) param(exp *syntax.ParamExp, depth int) ([]ShellCommand, error) {
	if depth > maxShellDepth {
		return nil, depthErr()
	}
	var subs []ShellCommand
	if exp.Index != nil {
		nested, err := p.arithm(exp.Index, depth)
		if err != nil {
			return nil, err
		}
		subs = append(subs, nested...)
	}
	if exp.Slice != nil {
		for _, expr := range []syntax.ArithmExpr{exp.Slice.Offset, exp.Slice.Length} {
			if expr == nil {
				continue
			}
			nested, err := p.arithm(expr, depth)
			if err != nil {
				return nil, err
			}
			subs = append(subs, nested...)
		}
	}
	if exp.Repl != nil {
		for _, word := range []*syntax.Word{exp.Repl.Orig, exp.Repl.With} {
			if word == nil {
				continue
			}
			_, nested, err := p.word(word, depth)
			if err != nil {
				return nil, err
			}
			subs = append(subs, nested...)
		}
	}
	if exp.Exp != nil && exp.Exp.Word != nil {
		_, nested, err := p.word(exp.Exp.Word, depth)
		if err != nil {
			return nil, err
		}
		subs = append(subs, nested...)
	}
	return subs, nil
}

func (p *shConv) arithm(expr syntax.ArithmExpr, depth int) ([]ShellCommand, error) {
	if depth > maxShellDepth {
		return nil, depthErr()
	}
	switch n := expr.(type) {
	case nil:
		return nil, nil
	case *syntax.Word:
		_, subs, err := p.word(n, depth)
		return subs, err
	case *syntax.BinaryArithm:
		left, err := p.arithm(n.X, depth)
		if err != nil {
			return nil, err
		}
		right, err := p.arithm(n.Y, depth)
		if err != nil {
			return nil, err
		}
		return append(left, right...), nil
	case *syntax.UnaryArithm:
		return p.arithm(n.X, depth)
	case *syntax.ParenArithm:
		return p.arithm(n.X, depth)
	default:
		return nil, nil
	}
}

func unescapeLiteral(s string, inDouble bool) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' || i+1 >= len(s) {
			b.WriteByte(s[i])
			continue
		}
		next := s[i+1]
		if inDouble && next != '$' && next != '`' && next != '"' && next != '\\' && next != '\n' {
			b.WriteByte('\\')
			continue
		}
		if next != '\n' {
			b.WriteByte(next)
		}
		i++
	}
	return b.String()
}

func decodeANSIQuoted(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' || i+1 >= len(s) {
			b.WriteByte(s[i])
			continue
		}
		next := s[i+1]
		switch next {
		case 'a':
			b.WriteByte('\a')
		case 'b':
			b.WriteByte('\b')
		case 'e', 'E':
			b.WriteByte('\033')
		case 'f':
			b.WriteByte('\f')
		case 'n':
			b.WriteByte('\n')
		case 'r':
			b.WriteByte('\r')
		case 't':
			b.WriteByte('\t')
		case 'v':
			b.WriteByte('\v')
		case '\\', '\'', '"', '?':
			b.WriteByte(next)
		case 'c':
			if i+2 >= len(s) {
				b.WriteByte('\\')
				continue
			}
			b.WriteByte(s[i+2] & 0x1f)
			i++
		case 'x':
			v, used := decodeHexByte(s[i+2:])
			if used == 0 {
				b.WriteByte('\\')
				continue
			}
			b.WriteByte(v)
			i += used
		case 'u':
			r, used := decodeHexRune(s[i+2:], 4)
			if used == 0 {
				b.WriteByte('\\')
				continue
			}
			b.WriteRune(r)
			i += used
		case 'U':
			r, used := decodeHexRune(s[i+2:], 8)
			if used == 0 {
				b.WriteByte('\\')
				continue
			}
			b.WriteRune(r)
			i += used
		default:
			if next >= '0' && next <= '7' {
				v, used := decodeOctalByte(s[i+1:])
				b.WriteByte(v)
				i += used - 1
			} else {
				b.WriteByte('\\')
				continue
			}
		}
		i++
	}
	return b.String()
}

func decodeHexByte(s string) (byte, int) {
	n := 0
	for n < len(s) && n < 2 && isHex(s[n]) {
		n++
	}
	if n == 0 {
		return 0, 0
	}
	v, _ := strconv.ParseUint(s[:n], 16, 8)
	return byte(v), n
}

func decodeHexRune(s string, max int) (rune, int) {
	n := 0
	for n < len(s) && n < max && isHex(s[n]) {
		n++
	}
	if n == 0 {
		return 0, 0
	}
	v, err := strconv.ParseUint(s[:n], 16, 32)
	if err != nil || !utf8.ValidRune(rune(v)) {
		return utf8.RuneError, n
	}
	return rune(v), n
}

func decodeOctalByte(s string) (byte, int) {
	n := 0
	for n < len(s) && n < 3 && s[n] >= '0' && s[n] <= '7' {
		n++
	}
	v, _ := strconv.ParseUint(s[:n], 8, 8)
	return byte(v), n
}

func isHex(c byte) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
}
