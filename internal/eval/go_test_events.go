package eval

import (
	"bytes"
	"encoding/json"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

// Instrument actual Go invocations, not quoted arguments or here-doc text.
// Keep the original command in the report. Unlike -v, -json separates test log
// output from runner events and lets us distinguish a parent from its children.
func goTestCommand(command string) (string, *goTestEvents) {
	if !strings.Contains(command, "go") || !strings.Contains(command, "test") {
		return command, nil
	}
	file, err := syntax.NewParser().Parse(strings.NewReader(command), "")
	if err != nil {
		return command, nil
	}
	type invocation struct{ start, testEnd, end int }
	var calls []invocation
	syntax.Walk(file, func(n syntax.Node) bool {
		call, ok := n.(*syntax.CallExpr)
		if !ok || len(call.Args) < 2 {
			return true
		}
		args := call.Args
		word := func(w *syntax.Word) string {
			return strings.Trim(command[w.Pos().Offset():w.End().Offset()], "\"'")
		}
		switch word(args[0]) {
		case "env", "command", "exec":
			args = args[1:]
			for len(args) > 0 && (strings.Contains(word(args[0]), "=") || strings.HasPrefix(word(args[0]), "-")) {
				args = args[1:]
			}
		}
		if len(args) < 2 || (word(args[0]) != "go" && !strings.HasSuffix(word(args[0]), "/go")) {
			return true
		}
		args = args[1:]
		if word(args[0]) == "-C" && len(args) > 2 {
			args = args[2:]
		} else if strings.HasPrefix(word(args[0]), "-C=") && len(args) > 1 {
			args = args[1:]
		}
		if word(args[0]) != "test" {
			return true
		}
		calls = append(calls, invocation{int(call.Pos().Offset()), int(args[0].End().Offset()), int(call.End().Offset())})
		return false
	})
	if len(calls) == 0 {
		return command, nil
	}
	for i := len(calls) - 1; i >= 0; i-- {
		c := calls[i]
		cmd := command[c.start:c.testEnd] + " -json" + command[c.testEnd:c.end]
		// In a chain, require independent evidence for every invocation.
		// Group the marker with its command to preserve && and redirections.
		if len(calls) > 1 {
			cmd = "{ printf '\\n" + goTestBoundary + "\\n'; " + cmd + "; }"
		}
		command = command[:c.start] + cmd + command[c.end:]
	}
	return command, &goTestEvents{running: make(map[testIdentity]bool), leaf: make(map[string]bool), remaining: len(calls)}
}

const goTestBoundary = "== vernier go test =="

type testIdentity struct{ pkg, name string }

// Observe the stream before the 8 KiB report tail discards earlier evidence.
// A package pass or a passing parent whose children all skipped is insufficient.
type goTestEvents struct {
	remaining       int
	pending         []byte
	discard         bool
	running         map[testIdentity]bool // true when the test has children
	leaf            map[string]bool       // wait for package completion before accepting a test
	passed, skipped bool
}

func (s *goTestEvents) Write(p []byte) (int, error) {
	n := len(p)
	for len(p) > 0 {
		line, rest, complete := bytes.Cut(p, []byte{'\n'})
		if len(s.pending)+len(line) > 64<<10 {
			s.discard = true
		}
		if !s.discard {
			s.pending = append(s.pending, line...)
		}
		if complete {
			if !s.discard {
				s.observe(s.pending)
			}
			s.pending = s.pending[:0]
			s.discard = false
		}
		p = rest
	}
	return n, nil
}

func (s *goTestEvents) observe(line []byte) {
	if string(line) == goTestBoundary {
		if s.passed {
			s.remaining--
		}
		s.passed = false
		clear(s.running)
		clear(s.leaf)
		return
	}
	var ev goTestEvent
	if json.Unmarshal(line, &ev) != nil || ev.Package == "" {
		return
	}
	if ev.Test == "" {
		switch ev.Action {
		case "start", "fail", "skip":
			delete(s.leaf, ev.Package)
		case "output":
			// Go can report PASS for the parent of a nonexistent -run subtest.
			if strings.Contains(ev.Output, "[no tests to run]") || strings.HasPrefix(ev.Output, "testing: warning: no tests to run") {
				delete(s.leaf, ev.Package)
			}
		case "pass":
			s.passed = s.passed || s.leaf[ev.Package]
			delete(s.leaf, ev.Package)
		}
		return
	}
	id := testIdentity{ev.Package, ev.Test}
	switch ev.Action {
	case "run":
		s.running[id] = false
		for parent := id; ; {
			i := strings.LastIndexByte(parent.name, '/')
			if i < 0 {
				break
			}
			parent.name = parent.name[:i]
			if _, ok := s.running[parent]; ok {
				s.running[parent] = true
				break
			}
		}
	case "pass", "fail", "skip":
		children, ran := s.running[id]
		delete(s.running, id)
		if ran && !children && ev.Action == "pass" {
			s.leaf[ev.Package] = true
		}
		if ev.Action == "skip" {
			s.skipped = true
		}
	}
}
