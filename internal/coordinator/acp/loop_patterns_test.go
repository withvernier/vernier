package acp

import (
	"context"
	"fmt"
	"sync"
	"testing"
)

func assertLoopPattern(t *testing.T, status LoopStatus, pattern LoopPattern, code LoopRemediationCode) {
	t.Helper()
	if !status.LoopDetected || status.Pattern != pattern || status.Signature != string(pattern) ||
		status.RemediationCode != code || status.Count != 2 || status.Reason == "" {
		t.Fatalf("got %+v, want the second occurrence of %s with remediation %s", status, pattern, code)
	}
}

func TestLoopPatternReplay(t *testing.T) {
	t.Parallel()

	readA := LoopCall{"read", "a.go", "ok"}
	readB := LoopCall{"read", "b.go", "completed"}
	test := LoopCall{"execute", "go test ./acp", "error: --- FAIL: TestPrompt"}
	env := LoopCall{"shell", "go test ./acp", "error: sh: go: command not found"}
	scope := LoopCall{"write", "outside.go", "rejected:" + ReasonPathOutsideScope}
	for _, replay := range []struct {
		pattern LoopPattern
		code    LoopRemediationCode
		calls   []LoopCall
	}{
		{LoopPatternRead, LoopRemediationChangeReadStrategy, []LoopCall{readA, readB, readA, readB}},
		{LoopPatternTestFlake, LoopRemediationDiagnoseTest, []LoopCall{test, readA, test}},
		{LoopPatternEnvBlocked, LoopRemediationRepairEnvironment, []LoopCall{env, readA, env}},
		{LoopPatternScopeBounce, LoopRemediationStayInScope, []LoopCall{scope, readA, scope}},
	} {
		t.Run(string(replay.pattern), func(t *testing.T) {
			detector := NewLoopDetector(0, 0)
			for i, call := range replay.calls {
				status := detector.Record(call.ToolKind, call.Target, call.Outcome)
				if i == len(replay.calls)-1 {
					assertLoopPattern(t, status, replay.pattern, replay.code)
				} else if status.LoopDetected {
					t.Fatalf("unexpected finding after call %d: %+v", i+1, status)
				}
			}
		})
	}
}

func TestLoopPatternEvidenceBoundaries(t *testing.T) {
	t.Parallel()

	readA := LoopCall{"read", "a.go", "ok"}
	readB := LoopCall{"read", "b.go", "ok"}
	readC := LoopCall{"read", "c.go", "ok"}
	edit := LoopCall{"edit", "a.go", "success"}
	test := LoopCall{"execute", "go test ./acp", "test_failed: TestPrompt"}
	env := LoopCall{"execute", "go test ./acp", "env_blocked: missing compiler"}
	scope := LoopCall{"write", "outside.go", "rejected:" + ReasonPathOutsideScope}
	cases := []struct {
		name   string
		window int
		calls  []LoopCall
	}{
		{"new read", 0, []LoopCall{readA, readB, readA, readC}},
		{"repaired between read cycles", 0, []LoopCall{readA, readB, edit, readA, readB}},
		{"failed read", 0, []LoopCall{readA, readB, readA, {"read", "b.go", "failed"}}},
		{"test repair", 0, []LoopCall{test, edit, test}},
		{"successful retest", 0, []LoopCall{test, {"execute", test.Target, "success"}, test}},
		{"different test command", 0, []LoopCall{test, {"execute", "go test ./server", test.Outcome}}},
		{"different test error", 0, []LoopCall{test, {"execute", test.Target, "test_failed: TestCancel"}, test}},
		{"generic exit status", 0, []LoopCall{{"execute", test.Target, "error:exit_1"}, {"execute", test.Target, "error:exit_1"}}},
		{"environment repair", 0, []LoopCall{env, {"execute", "install compiler", "success"}, env}},
		{"different environment blocker", 0, []LoopCall{env, {"execute", env.Target, "env_blocked: disk full"}, env}},
		{"different blocked command", 0, []LoopCall{env, {"execute", "go vet ./acp", env.Outcome}}},
		{"different denied path", 0, []LoopCall{scope, {"write", "another.go", scope.Outcome}, scope}},
		{"different denial reason", 0, []LoopCall{scope, {"write", scope.Target, "rejected:unknown_tool_blocked"}}},
		{"allowed repair after denial", 0, []LoopCall{scope, edit, scope}},
		{"cycle exceeds window", 3, []LoopCall{readA, readB, readA, readB}},
		{"failure expired", 2, []LoopCall{test, readA, readB, test}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			detector := NewLoopDetector(0, tc.window)
			for _, call := range tc.calls {
				if status := detector.Record(call.ToolKind, call.Target, call.Outcome); status.Pattern != "" || status.RemediationCode != "" {
					t.Fatalf("unexpected finding for %+v: %+v", call, status)
				}
			}
		})
	}
}

func TestGatekeeperReadCycleAndCancellation(t *testing.T) {
	t.Parallel()
	g := NewGatekeeper(DefaultGatekeeperPolicy(t.TempDir(), "a.go"))
	read := func(path string, line int) PermissionRequest {
		return makePermReq(path, "read", "Read", "", ToolCallLocation{Path: path, Line: line})
	}
	for _, req := range []PermissionRequest{read("a.go", 1), read("b.go", 1), read("a.go", 1), read("b.go", 10)} {
		if dec := g.EvaluatePermission(req); !dec.Allowed || dec.LoopDetected {
			t.Fatalf("expected a permitted read, got %+v", dec)
		}
	}
	g.LoopDetector().Reset()
	for _, req := range []PermissionRequest{read("a.go", 1), read("b.go", 1), read("a.go", 1)} {
		if dec := g.EvaluatePermission(req); !dec.Allowed || dec.LoopDetected {
			t.Fatalf("expected a permitted read, got %+v", dec)
		}
	}
	req := read("b.go", 1)
	req.Options = stdPermOptions()[:1]
	res, err := g.PermissionHandler()(context.Background(), req)
	if err != nil || res.Outcome.Outcome != PermissionOutcomeCancelled {
		t.Fatalf("got %+v, %v, want cancellation", res, err)
	}
	audit := g.AuditLog()
	last := audit[len(audit)-1]
	if last.Allowed || last.Reason != ReasonLoopDetected || !last.LoopDetected ||
		last.LoopPattern != LoopPatternRead || last.RemediationCode != LoopRemediationChangeReadStrategy {
		t.Fatalf("unexpected read audit entry: %+v", last)
	}
}

func TestGatekeeperScopeBouncePreservesDenial(t *testing.T) {
	t.Parallel()
	g := NewGatekeeper(DefaultGatekeeperPolicy(t.TempDir(), "a.go"))
	req := makePermReq("denied", "write", "Write", `{"path":"b.go"}`)
	for attempt := 1; attempt <= 3; attempt++ {
		dec := g.EvaluatePermission(req)
		if dec.Allowed || dec.Kind != PermissionKindRejectOnce || dec.OptionID != "opt-reject" || dec.Reason != ReasonPathOutsideScope {
			t.Fatalf("attempt %d changed the scope denial: %+v", attempt, dec)
		}
		if attempt == 1 {
			if dec.LoopDetected || dec.LoopPattern != "" || dec.RemediationCode != "" {
				t.Fatalf("a single denial produced a pattern: %+v", dec)
			}
		} else if !dec.LoopDetected || dec.LoopPattern != LoopPatternScopeBounce || dec.RemediationCode != LoopRemediationStayInScope {
			t.Fatalf("expected scope_bounce on attempt %d, got %+v", attempt, dec)
		}
	}
	audit := g.AuditLog()[2]
	if audit.Allowed || audit.Reason != ReasonPathOutsideScope || !audit.LoopDetected ||
		audit.LoopPattern != LoopPatternScopeBounce || audit.RemediationCode != LoopRemediationStayInScope {
		t.Fatalf("unexpected scope audit entry: %+v", audit)
	}
	allowed := makePermReq("allowed", "write", "Write", `{"path":"a.go"}`)
	if dec := g.EvaluatePermission(allowed); !dec.Allowed || dec.Reason != ReasonPathInScope || dec.LoopDetected {
		t.Fatalf("expected allowed path, got %+v", dec)
	}
	if dec := g.EvaluatePermission(req); dec.Allowed || dec.Reason != ReasonPathOutsideScope || dec.LoopPattern != "" {
		t.Fatalf("expected fresh scope denial after the in-scope write, got %+v", dec)
	}
}

func TestGatekeeperExecutionOutcomeReplay(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		outcome string
		pattern LoopPattern
		code    LoopRemediationCode
	}{
		{"test_failed: TestPrompt", LoopPatternTestFlake, LoopRemediationDiagnoseTest},
		{"env_blocked: disk full", LoopPatternEnvBlocked, LoopRemediationRepairEnvironment},
	} {
		t.Run(string(tc.pattern), func(t *testing.T) {
			g := NewGatekeeper(DefaultGatekeeperPolicy(t.TempDir(), "a.go"))
			req := makePermReq("test", "execute", "Test", `{"command":"go test ./acp","cwd":"test-dir"}`)
			for attempt := 1; attempt <= 2; attempt++ {
				if dec := g.EvaluatePermission(req); !dec.Allowed || dec.LoopDetected {
					t.Fatalf("expected permission for attempt %d, got %+v", attempt, dec)
				}
				st := g.RecordExecutionOutcome(*req.ToolCall, tc.outcome)
				if attempt == 2 {
					assertLoopPattern(t, st, tc.pattern, tc.code)
				} else if st.LoopDetected {
					t.Fatalf("a single failure produced a pattern: %+v", st)
				}
			}
			g.RecordExecutionOutcome(*req.ToolCall, "success")
			if st := g.RecordExecutionOutcome(*req.ToolCall, tc.outcome); st.LoopDetected {
				t.Fatalf("success should break the failure sequence: %+v", st)
			}
			otherDir := makePermReq("other", "execute", "Test", `{"command":"go test ./acp","cwd":"other-dir"}`)
			if st := g.RecordExecutionOutcome(*otherDir.ToolCall, tc.outcome); st.LoopDetected {
				t.Fatalf("a different working directory produced a pattern: %+v", st)
			}
			// Result observations must not change permission repeat counting.
			if dec := g.EvaluatePermission(req); dec.Allowed || !dec.LoopDetected || dec.Reason != ReasonLoopDetected {
				t.Fatalf("expected third identical permission check to be denied, got %+v", dec)
			}
		})
	}
}

func TestLoopPatternResetAndConcurrentAccess(t *testing.T) {
	t.Parallel()
	g := NewGatekeeper(DefaultGatekeeperPolicy(t.TempDir(), "a.go"))
	d := g.LoopDetector()
	const command = "go test ./acp"
	const outcome = "test_failed: TestPrompt"
	d.Record("execute", command, outcome)
	d.Reset()
	if st := d.Record("execute", command, outcome); st.LoopDetected {
		t.Fatalf("a pre-reset failure produced a pattern: %+v", st)
	}

	var wg sync.WaitGroup
	for worker := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			req := makePermReq("test", "execute", "Test", fmt.Sprintf(`{"command":"go test ./pkg%d"}`, worker))
			for range 24 {
				g.EvaluatePermission(req)
				g.RecordExecutionOutcome(*req.ToolCall, outcome)
				g.AuditLog()
				d.Record("execute", command, outcome)
				d.Reset()
			}
		}()
	}
	wg.Wait()
	d.Reset()
	d.Record("execute", command, outcome)
	assertLoopPattern(t, d.Record("execute", command, outcome), LoopPatternTestFlake, LoopRemediationDiagnoseTest)
}
