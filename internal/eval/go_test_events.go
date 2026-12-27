package eval

import (
	"bytes"
	"encoding/json"
	"maps"
	"slices"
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
		word := func(w *syntax.Word) string {
			return strings.Trim(command[w.Pos().Offset():w.End().Offset()], "\"'")
		}
		args := unwrapShellExecArgs(call.Args, word)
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
	return command, newGoTestEvents(len(calls))
}

const goTestBoundary = "== vernier go test =="

func unwrapShellExecArgs(args []*syntax.Word, word func(*syntax.Word) string) []*syntax.Word {
	for len(args) > 0 {
		switch word(args[0]) {
		case "env":
			args = skipEnvArgs(args[1:], word)
		case "exec":
			args = skipExecArgs(args[1:], word)
		case "command":
			args = skipCommandArgs(args[1:], word)
		default:
			return args
		}
	}
	return args
}

func skipEnvArgs(args []*syntax.Word, word func(*syntax.Word) string) []*syntax.Word {
	endOpts := false
	for len(args) > 0 {
		tok := word(args[0])
		if !endOpts && tok == "--" {
			endOpts = true
			args = args[1:]
			continue
		}
		if !endOpts && strings.HasPrefix(tok, "-") {
			args = args[1:]
			if envOptTakesArg(tok) && len(args) > 0 {
				args = args[1:]
			}
			continue
		}
		if strings.Contains(tok, "=") {
			args = args[1:]
			continue
		}
		break
	}
	return args
}

func envOptTakesArg(flag string) bool {
	if strings.HasPrefix(flag, "--") {
		switch flag {
		case "--unset", "--chdir", "--split-string", "--argv0":
			return true
		default:
			return false
		}
	}
	if len(flag) <= 1 {
		return false
	}
	for i := 1; i < len(flag); i++ {
		switch flag[i] {
		case 'u', 'C', 'S', 'P', 'a':
			return i == len(flag)-1
		}
	}
	return false
}

func skipExecArgs(args []*syntax.Word, word func(*syntax.Word) string) []*syntax.Word {
	for len(args) > 0 {
		tok := word(args[0])
		if tok == "--" {
			return args[1:]
		}
		if !strings.HasPrefix(tok, "-") || tok == "-" {
			break
		}
		args = args[1:]
		if tok == "-a" && len(args) > 0 {
			args = args[1:]
		}
	}
	return args
}

func skipCommandArgs(args []*syntax.Word, word func(*syntax.Word) string) []*syntax.Word {
	for len(args) > 0 {
		tok := word(args[0])
		if tok == "--" {
			return args[1:]
		}
		if !strings.HasPrefix(tok, "-") || tok == "-" {
			break
		}
		if strings.ContainsAny(tok[1:], "vV") {
			return nil
		}
		args = args[1:]
	}
	return args
}

// TestRunFacts records test execution counters and runner completion state for facts_v1.
type TestRunFacts struct {
	TestsRun        int      `json:"tests_run"`
	TestsPassed     int      `json:"tests_passed"`
	TestsFailed     int      `json:"tests_failed"`
	TestsSkipped    int      `json:"tests_skipped"`
	RunnerCompleted bool     `json:"runner_completed"`
	Packages        []string `json:"packages,omitempty"`
}

// Clone returns a deep copy of TestRunFacts without aliasing Packages.
func (f *TestRunFacts) Clone() *TestRunFacts {
	if f == nil {
		return nil
	}
	cp := *f
	if len(f.Packages) > 0 {
		cp.Packages = slices.Clone(f.Packages)
	}
	return &cp
}

func aggregateTestRunFacts(checks []CheckResult) *TestRunFacts {
	var total *TestRunFacts
	var pkgSet map[string]struct{}
	for _, c := range checks {
		if c.FactsV1 == nil {
			continue
		}
		if total == nil {
			total = &TestRunFacts{RunnerCompleted: true}
		}
		total.TestsRun += c.FactsV1.TestsRun
		total.TestsPassed += c.FactsV1.TestsPassed
		total.TestsFailed += c.FactsV1.TestsFailed
		total.TestsSkipped += c.FactsV1.TestsSkipped
		total.RunnerCompleted = total.RunnerCompleted && c.FactsV1.RunnerCompleted
		for _, pkg := range c.FactsV1.Packages {
			if pkg == "" {
				continue
			}
			if pkgSet == nil {
				pkgSet = make(map[string]struct{})
			}
			pkgSet[pkg] = struct{}{}
		}
	}
	if total != nil && len(pkgSet) > 0 {
		total.Packages = slices.Sorted(maps.Keys(pkgSet))
	}
	return total
}

type testIdentity struct{ pkg, name string }

// Observe the stream before the 8 KiB report tail discards earlier evidence.
// A package pass or a passing parent whose children all skipped is insufficient.
type goTestEvents struct {
	remaining       int
	pending         []byte
	discard         bool
	running         map[testIdentity]bool // true when the test has children
	benchDone       map[testIdentity]bool
	pkgBenchDone    map[string]int
	leaf            map[string]bool       // wait for package completion before accepting a test
	activePkgs      map[string]bool
	noTestsPkg      map[string]bool
	pkgPassed       map[string]int
	pkgFailed       map[string]int
	pkgSkipped      map[string]int
	passedPkgs      map[string]bool
	testsPassed     int
	testsFailed     int
	testsSkipped    int
	completedPkgs   int
	curCompleted    bool
	truncated       bool
	sawAnyEvent     bool
	failedPkg       bool
	passed, skipped bool
}

func newGoTestEvents(remaining int) *goTestEvents {
	return &goTestEvents{
		remaining:    remaining,
		running:      make(map[testIdentity]bool),
		benchDone:    make(map[testIdentity]bool),
		pkgBenchDone: make(map[string]int),
		leaf:         make(map[string]bool),
		activePkgs: make(map[string]bool),
		noTestsPkg: make(map[string]bool),
		pkgPassed:  make(map[string]int),
		pkgFailed:  make(map[string]int),
		pkgSkipped: make(map[string]int),
		passedPkgs: make(map[string]bool),
	}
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

// Finish flushes any trailing partial line and marks truncated JSON output.
func (s *goTestEvents) Finish() {
	if s.discard {
		s.truncated = true
		s.pending = s.pending[:0]
		s.discard = false
		return
	}
	trimmed := bytes.TrimSpace(s.pending)
	s.pending = s.pending[:0]
	if len(trimmed) == 0 {
		return
	}
	if trimmed[0] == '{' {
		var ev goTestEvent
		if json.Unmarshal(trimmed, &ev) != nil || ev.Package == "" {
			s.truncated = true
			return
		}
		s.observe(trimmed)
	}
}

// Facts returns observed test counters and whether every started package finished cleanly.
func (s *goTestEvents) Facts() TestRunFacts {
	completed := s.completedPkgs > 0 && s.curCompleted && !s.truncated && len(s.activePkgs) == 0 && len(s.running) == 0
	var pkgs []string
	if len(s.passedPkgs) > 0 {
		pkgs = slices.Sorted(maps.Keys(s.passedPkgs))
	}
	return TestRunFacts{
		TestsRun:        s.testsPassed + s.testsFailed,
		TestsPassed:     s.testsPassed,
		TestsFailed:     s.testsFailed,
		TestsSkipped:    s.testsSkipped,
		RunnerCompleted: completed,
		Packages:        pkgs,
	}
}

func validateGoTestEvents(events *goTestEvents) string {
	facts := events.Facts()
	if !facts.RunnerCompleted {
		if events.remaining > 1 && events.passed {
			return "eval: не каждый вызов go test подтвердил выполнение тестов. Передайте независимые проверки отдельными командами."
		}
		return "eval: поток событий go test завершился некорректно или был оборван (runner_completed=false)"
	}
	if events.remaining != 1 {
		return "eval: не каждый вызов go test подтвердил выполнение тестов. Передайте независимые проверки отдельными командами."
	}
	if facts.TestsFailed > 0 || events.failedPkg {
		return "eval: go test завершился с кодом 0, но зафиксированы проваленные тесты или пакеты"
	}
	if facts.TestsRun == 0 || !events.passed {
		if facts.TestsSkipped > 0 || events.skipped {
			return "eval: go test завершился с кодом 0, но все тесты были пропущены (0 пройденных)"
		}
		return "eval: go test завершился с кодом 0, но не выполнил ни одного теста (0 тестов)"
	}
	return ""
}

func (s *goTestEvents) observe(line []byte) {
	if string(line) == goTestBoundary {
		s.handleBoundary()
		return
	}
	var ev goTestEvent
	if json.Unmarshal(line, &ev) != nil {
		return
	}
	if ev.Action == "build-fail" {
		s.sawAnyEvent = true
		s.failedPkg = true
		return
	}
	if ev.Package == "" {
		return
	}
	s.sawAnyEvent = true
	if ev.Test == "" {
		s.observePackageEvent(ev)
		return
	}
	s.observeTestEvent(ev)
}

func (s *goTestEvents) handleBoundary() {
	if s.sawAnyEvent {
		if len(s.activePkgs) > 0 || len(s.running) > 0 || !s.curCompleted {
			s.truncated = true
		} else if s.passed {
			s.remaining--
		}
	}
	s.passed = false
	s.curCompleted = false
	s.sawAnyEvent = false
	clear(s.running)
	clear(s.benchDone)
	clear(s.pkgBenchDone)
	clear(s.leaf)
	clear(s.activePkgs)
	clear(s.noTestsPkg)
	clear(s.pkgPassed)
	clear(s.pkgFailed)
	clear(s.pkgSkipped)
}

func (s *goTestEvents) observePackageEvent(ev goTestEvent) {
	switch ev.Action {
	case "start":
		s.activePkgs[ev.Package] = true
		delete(s.leaf, ev.Package)
		delete(s.noTestsPkg, ev.Package)
		delete(s.pkgPassed, ev.Package)
		delete(s.pkgFailed, ev.Package)
		delete(s.pkgSkipped, ev.Package)
	case "output":
		if isBenchmarkResultLine(ev.Output) {
			s.pkgBenchDone[ev.Package]++
			return
		}
		// Go can report PASS for the parent of a nonexistent -run subtest.
		if strings.Contains(ev.Output, "[no tests to run]") ||
			strings.Contains(ev.Output, "[no test files]") ||
			strings.HasPrefix(ev.Output, "testing: warning: no tests to run") {
			s.noTestsPkg[ev.Package] = true
			delete(s.leaf, ev.Package)
			delete(s.pkgPassed, ev.Package)
		}
	case "pass":
		s.finishPackage(ev.Package, true)
	case "fail":
		s.failedPkg = true
		s.finishPackage(ev.Package, false)
	case "skip":
		s.finishPackage(ev.Package, false)
	}
}

func (s *goTestEvents) finishPackage(pkg string, pkgPassed bool) {
	delete(s.activePkgs, pkg)
	s.completedPkgs++
	s.curCompleted = true
	if benchPassed := s.finalizePackageBenchmarks(pkg, pkgPassed); benchPassed > 0 {
		delete(s.noTestsPkg, pkg)
		s.leaf[pkg] = true
		s.pkgPassed[pkg] += benchPassed
	}
	if !s.noTestsPkg[pkg] {
		if pkgPassed {
			s.passed = s.passed || s.leaf[pkg]
		}
		if s.pkgPassed[pkg] > 0 {
			s.passedPkgs[pkg] = true
		}
		s.testsPassed += s.pkgPassed[pkg]
	}
	s.testsFailed += s.pkgFailed[pkg]
	s.testsSkipped += s.pkgSkipped[pkg]
	delete(s.leaf, pkg)
	delete(s.noTestsPkg, pkg)
	delete(s.pkgPassed, pkg)
	delete(s.pkgFailed, pkg)
	delete(s.pkgSkipped, pkg)
}

func (s *goTestEvents) finalizePackageBenchmarks(pkg string, pkgPassed bool) int {
	var passed int
	for id, children := range s.running {
		if id.pkg != pkg || !strings.HasPrefix(id.name, "Benchmark") {
			continue
		}
		delete(s.running, id)
		if pkgPassed && !children && s.benchDone[id] {
			passed++
		}
	}
	for id := range s.benchDone {
		if id.pkg == pkg {
			delete(s.benchDone, id)
		}
	}
	if passed == 0 && pkgPassed && s.pkgBenchDone[pkg] > 0 {
		passed = s.pkgBenchDone[pkg]
	}
	delete(s.pkgBenchDone, pkg)
	return passed
}

func isBenchmarkResultLine(output string) bool {
	fields := strings.Fields(output)
	if len(fields) < 4 || !strings.HasPrefix(fields[0], "Benchmark") || len(fields[1]) == 0 {
		return false
	}
	for i := 0; i < len(fields[1]); i++ {
		if fields[1][i] < '0' || fields[1][i] > '9' {
			return false
		}
	}
	return true
}

func (s *goTestEvents) observeTestEvent(ev goTestEvent) {
	s.activePkgs[ev.Package] = true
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
	case "output":
		if strings.HasPrefix(ev.Test, "Benchmark") && isBenchmarkResultLine(ev.Output) {
			s.benchDone[id] = true
		}
	case "pass", "fail", "skip":
		children, ran := s.running[id]
		delete(s.running, id)
		switch ev.Action {
		case "pass":
			if ran && !children {
				s.leaf[ev.Package] = true
				s.pkgPassed[ev.Package]++
			}
		case "fail":
			if !children {
				s.pkgFailed[ev.Package]++
			}
		case "skip":
			s.skipped = true
			if !children {
				s.pkgSkipped[ev.Package]++
			}
		}
	}
}
