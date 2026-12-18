package hook

import (
	"errors"
	"fmt"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

const (
	maxShellDepth  = 16
	maxUnwrapSteps = 16
)

// Redirection represents an input or output redirection attached to a shell command.
type Redirection struct {
	Op     string
	Raw    string
	Target string
	Writes bool
}

// ShellCommand represents a single parsed simple command with its assignments,
// arguments, redirections, and wrapper lineage.
type ShellCommand struct {
	Raw           string
	EnvAssigns    []string
	Args          []string
	Redirections  []Redirection
	HasSubshell   bool
	UnwrappedFrom []string
}

// TokenizeShell parses a shell command with mvdan.cc/sh and returns the same
// flat command list the policy layer already consumes. Syntax errors, a NUL
// byte, and recursion past maxShellDepth fail closed. Nothing is executed.
func TokenizeShell(raw string) ([]ShellCommand, error) {
	return tokenizeShell(raw, 0)
}

func tokenizeShell(raw string, depth int) ([]ShellCommand, error) {
	if depth > maxShellDepth {
		return nil, depthErr()
	}
	if strings.ContainsRune(raw, 0) {
		return nil, errors.New("shell command contains NUL byte")
	}
	if strings.TrimSpace(raw) == "" {
		return nil, errors.New("empty shell command")
	}
	if danglingLineContinuation(raw) {
		return nil, errors.New("trailing backslash")
	}
	parser := syntax.NewParser()
	file, err := parser.Parse(strings.NewReader(raw), "")
	if err != nil {
		return nil, err
	}
	if file == nil || len(file.Stmts) == 0 {
		return nil, errors.New("empty shell command")
	}
	cmds, err := (&shConv{src: raw}).stmts(file.Stmts, depth)
	if err != nil {
		return nil, err
	}
	if len(cmds) == 0 {
		return nil, errors.New("empty shell command")
	}
	return cmds, nil
}

func isPOSIXIdent(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		isLetter := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_'
		isDigit := c >= '0' && c <= '9'
		if i == 0 && !isLetter {
			return false
		}
		if !isLetter && !isDigit {
			return false
		}
	}
	return true
}

func danglingLineContinuation(raw string) bool {
	lines := strings.Split(raw, "\n")
	if len(lines) > 1 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	if len(lines) == 0 {
		return false
	}
	last := strings.TrimRight(lines[len(lines)-1], " \t\r")
	n := 0
	for len(last) > 0 && last[len(last)-1] == '\\' {
		n++
		last = last[:len(last)-1]
	}
	return n%2 == 1
}

func isEnvAssignmentArg(s string) bool {
	eq := strings.IndexByte(s, '=')
	if eq <= 0 {
		return false
	}
	return isPOSIXIdent(s[:eq])
}

// decodeShellToken removes quotes and ANSI-C escapes from one shell word.
// A token that is not a valid word is returned unchanged.
func decodeShellToken(raw string) string {
	if raw == "" || strings.ContainsRune(raw, 0) || !strings.ContainsAny(raw, `'"\`) {
		return raw
	}
	src := "vernier_token " + raw + "\n"
	parser := syntax.NewParser()
	file, err := parser.Parse(strings.NewReader(src), "")
	if err != nil || file == nil || len(file.Stmts) != 1 {
		return raw
	}
	call, ok := file.Stmts[0].Cmd.(*syntax.CallExpr)
	if !ok || len(call.Args) < 2 {
		return raw
	}
	conv := &shConv{src: src}
	parts := make([]string, 0, len(call.Args)-1)
	for _, word := range call.Args[1:] {
		text, _, err := conv.word(word, 0)
		if err != nil {
			return raw
		}
		parts = append(parts, text)
	}
	return strings.Join(parts, " ")
}

func (p *shConv) slice(n syntax.Node) string {
	if n == nil || !n.Pos().IsValid() || !n.End().IsValid() {
		return ""
	}
	start, end := n.Pos().Offset(), n.End().Offset()
	if start > end || int(end) > len(p.src) {
		return ""
	}
	return p.src[start:end]
}

func depthErr() error {
	return fmt.Errorf("shell recursion depth exceeded (%d)", maxShellDepth)
}
