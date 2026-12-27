package coordinator

import (
	"encoding/json"
	"testing"
)

func agyStepJSON(t *testing.T, su map[string]any) string {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"type": "step_update", "step_update": su})
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestParserAgyCommandExitedWithCodeDetection(t *testing.T) {
	t.Parallel()

	t.Run("done state with non-zero command exit code sets error and failure digest", func(t *testing.T) {
		t.Parallel()
		p := NewLineParser("agy")
		p.ParseLine(StreamStdout, agyStepJSON(t, map[string]any{
			"step_index": 1, "step_type": "tool", "state": "ACTIVE", "tool_name": "run_command",
			"tool_info": map[string]any{"parameters": map[string]any{"CommandLine": "go test ./internal/foo"}},
		}))
		ev := p.ParseLine(StreamStdout, agyStepJSON(t, map[string]any{
			"step_index": 1, "step_type": "tool", "state": "DONE", "tool_name": "run_command",
			"tool_info": map[string]any{
				"output": "Command exited with code 1.\n\nCommand output:\n--- FAIL: TestBroken (0.01s)\n    foo_test.go:10: want 1 got 2\nFAIL\tvernier/internal/foo\t0.02s",
			},
		}))
		if ev.Kind != EventToolEnd || !ev.IsError || ev.Tool == nil {
			t.Fatalf("expected error tool_end, got %+v tool=%+v", ev, ev.Tool)
		}
		if ev.Tool.ExitCode == nil || *ev.Tool.ExitCode != 1 {
			t.Fatalf("expected exit_code=1, got %v", ev.Tool.ExitCode)
		}
		if ev.Tool.Command != "go test ./internal/foo" {
			t.Fatalf("expected remembered command on DONE event, got %q", ev.Tool.Command)
		}
		d := ev.Tool.FailureDigest
		if d == nil || d.FailureKind != FailureKindAssertion || len(d.FailedTests) != 1 || d.FailedTests[0] != "TestBroken" {
			t.Fatalf("unexpected failure digest: %+v", d)
		}
	})

	t.Run("zero exit code header ignores non-zero text inside command output", func(t *testing.T) {
		t.Parallel()
		p := NewLineParser("agy")
		p.ParseLine(StreamStdout, agyStepJSON(t, map[string]any{
			"step_index": 2, "step_type": "tool", "state": "ACTIVE", "tool_name": "run_command",
			"tool_info": map[string]any{"parameters": map[string]any{"CommandLine": "go test ./internal/coordinator"}},
		}))
		ev := p.ParseLine(StreamStdout, agyStepJSON(t, map[string]any{
			"step_index": 2, "step_type": "tool", "state": "DONE", "tool_name": "run_command",
			"tool_info": map[string]any{
				"output": "Command exited with code 0.\n\nCommand output:\nPASS\nCommand exited with code 1.\n",
			},
		}))
		if ev.IsError || ev.Tool == nil || ev.Tool.ExitCode == nil || *ev.Tool.ExitCode != 0 || ev.Tool.FailureDigest != nil {
			t.Fatalf("exit code 0 must not be overridden by stdout text: ev=%+v tool=%+v", ev, ev.Tool)
		}
	})

	t.Run("truncated preview preamble before exit code header", func(t *testing.T) {
		t.Parallel()
		p := NewLineParser("agy")
		ev := p.ParseLine(StreamStdout, agyStepJSON(t, map[string]any{
			"step_index": 3, "step_type": "tool", "state": "DONE", "tool_name": "run_command",
			"tool_info": map[string]any{
				"parameters": map[string]any{"CommandLine": "go build ./..."},
				"output":     "The tool's output was truncated due to being too long.\n\nHere is a preview with the middle of the output truncated:\nCommand exited with code 2.\n\nCommand output:\nbuild failed",
			},
		}))
		if !ev.IsError || ev.Tool == nil || ev.Tool.ExitCode == nil || *ev.Tool.ExitCode != 2 {
			t.Fatalf("expected truncated preview exit code 2, got ev=%+v tool=%+v", ev, ev.Tool)
		}
	})
}

func TestParserAgyCommandExitCodeEdgeCases(t *testing.T) {
	t.Parallel()

	t.Run("missing header before command output does not spoof exit code", func(t *testing.T) {
		t.Parallel()
		p := NewLineParser("agy")
		ev := p.ParseLine(StreamStdout, agyStepJSON(t, map[string]any{
			"step_index": 4, "step_type": "tool", "state": "DONE", "tool_name": "run_command",
			"tool_info": map[string]any{
				"parameters": map[string]any{"CommandLine": "cat log.txt"},
				"output":     "Command output:\nCommand exited with code 1.\n",
			},
		}))
		if ev.IsError || ev.Tool == nil || ev.Tool.ExitCode != nil {
			t.Fatalf("command output body must not spoof exit code: ev=%+v tool=%+v", ev, ev.Tool)
		}
	})

	t.Run("non-exec tool output is never parsed as command exit code", func(t *testing.T) {
		t.Parallel()
		p := NewLineParser("agy")
		ev := p.ParseLine(StreamStdout, agyStepJSON(t, map[string]any{
			"step_index": 5, "step_type": "tool", "state": "DONE", "tool_name": "read_file",
			"tool_info": map[string]any{
				"parameters": map[string]any{"Path": "notes.txt"},
				"output":     "Command exited with code 1.\n",
			},
		}))
		if ev.IsError || ev.Tool == nil || ev.Tool.ExitCode != nil {
			t.Fatalf("read_file output must not trigger exit code error: ev=%+v tool=%+v", ev, ev.Tool)
		}
	})

	t.Run("result.output non-zero exit triggers env blocker classification", func(t *testing.T) {
		t.Parallel()
		p := NewLineParser("agy")
		ev := p.ParseLine(StreamStdout, agyStepJSON(t, map[string]any{
			"step_index": 6, "step_type": "tool", "state": "DONE", "tool_name": "run_command",
			"tool_info": map[string]any{
				"parameters": map[string]any{"CommandLine": "missing-tool --check"},
				"result": map[string]any{
					"output": "Command exited with code 127.\n\nCommand output:\nzsh: command not found: missing-tool",
				},
			},
		}))
		if !ev.IsError || ev.Tool == nil || ev.Tool.ExitCode == nil || *ev.Tool.ExitCode != 127 {
			t.Fatalf("expected exit code 127 error, got ev=%+v tool=%+v", ev, ev.Tool)
		}
		if ev.Tool.Failure == nil || ev.Tool.Failure.Kind != FailureKindEnvironmentBlocked {
			t.Fatalf("expected environment_blocked failure classification, got %+v", ev.Tool.Failure)
		}
	})

	t.Run("negative signal exit code and numeric precedence", func(t *testing.T) {
		t.Parallel()
		p := NewLineParser("agy")
		evNeg := p.ParseLine(StreamStdout, agyStepJSON(t, map[string]any{
			"step_index": 7, "step_type": "tool", "state": "DONE", "tool_name": "run_command",
			"tool_info": map[string]any{
				"parameters": map[string]any{"CommandLine": "sleep 999"},
				"output":     "Command exited with code -1",
			},
		}))
		if !evNeg.IsError || evNeg.Tool == nil || evNeg.Tool.ExitCode == nil || *evNeg.Tool.ExitCode != -1 {
			t.Fatalf("expected exit code -1 error, got ev=%+v tool=%+v", evNeg, evNeg.Tool)
		}
		evNum := p.ParseLine(StreamStdout, agyStepJSON(t, map[string]any{
			"step_index": 8, "step_type": "tool", "state": "DONE", "tool_name": "run_command",
			"tool_info": map[string]any{
				"parameters": map[string]any{"CommandLine": "echo ok"},
				"exit_code":  0,
				"output":     "Command exited with code 1.",
			},
		}))
		if evNum.IsError || evNum.Tool == nil || evNum.Tool.ExitCode == nil || *evNum.Tool.ExitCode != 0 {
			t.Fatalf("structured numeric exit_code must take precedence: ev=%+v tool=%+v", evNum, evNum.Tool)
		}
	})
}

func TestParserVrnAgentEvaluateCommandAndOutcomes(t *testing.T) {
	t.Parallel()

	for _, cmd := range []string{
		"vrn agent evaluate -ref HEAD -cmd 'go test ./...'",
		"./bin/vrn agent evaluate -ref HEAD -scenario 'p1' -cmd 'go test ./internal/coordinator/...'",
		`EV=$(./bin/vrn agent evaluate -ref HEAD -scenario 's1' -cmd 'go test ./...' | jq -c '[.scenario_evidence]')`,
		"GOMAXPROCS=2 /usr/local/bin/vrn agent evaluate -ref HEAD -cmd 'go test ./...'",
		"cd /tmp/wt && ./bin/vrn agent eval VRN-1309",
	} {
		if !IsTestCommand(cmd) {
			t.Errorf("IsTestCommand(%q) = false, want true", cmd)
		}
	}
	for _, cmd := range []string{
		"./bin/vrn agent show VRN-1309",
		"./bin/vrn agent submit VRN-1309 -part R2",
		`echo "vrn agent evaluate -ref HEAD"`,
	} {
		if IsTestCommand(cmd) {
			t.Errorf("IsTestCommand(%q) = true, want false", cmd)
		}
	}

	p := NewLineParser("agy")
	evalCmd := "./bin/vrn agent evaluate -ref HEAD -scenario 'p1' -cmd 'go test ./internal/coordinator/...'"

	// Passing evaluate report.
	evPass := p.ParseLine(StreamStdout, agyStepJSON(t, map[string]any{
		"step_index": 20, "step_type": "tool", "state": "DONE", "tool_name": "run_command",
		"tool_info": map[string]any{
			"parameters": map[string]any{"CommandLine": evalCmd},
			"output":     "Command exited with code 0.\n\nCommand output:\n{\"passed\":true,\"dirty_after_eval\":false,\"tree_sha\":\"abc123\",\"checks\":[{\"exit_code\":0}]}",
		},
	}))
	if evPass.IsError || evPass.Tool == nil || evPass.Tool.ExitCode == nil || *evPass.Tool.ExitCode != 0 || evPass.Tool.FailureDigest != nil {
		t.Fatalf("passing vrn agent evaluate must not be error: ev=%+v tool=%+v", evPass, evPass.Tool)
	}

	// Failing evaluate report with non-zero exit code.
	evFail := p.ParseLine(StreamStdout, agyStepJSON(t, map[string]any{
		"step_index": 21, "step_type": "tool", "state": "DONE", "tool_name": "run_command",
		"tool_info": map[string]any{
			"parameters": map[string]any{"CommandLine": evalCmd},
			"output":     "Command exited with code 1.\n\nCommand output:\n{\"passed\":false,\"dirty_after_eval\":false,\"tree_sha\":\"abc123\",\"checks\":[{\"exit_code\":1}]}",
		},
	}))
	if !evFail.IsError || evFail.Tool == nil || evFail.Tool.ExitCode == nil || *evFail.Tool.ExitCode != 1 || evFail.Tool.FailureDigest == nil {
		t.Fatalf("failing vrn agent evaluate must set error and digest: ev=%+v tool=%+v", evFail, evFail.Tool)
	}

	// Failing evaluate report masked by pipe (exit code 0, JSON passed=false).
	evPipeFail := p.ParseLine(StreamStdout, agyStepJSON(t, map[string]any{
		"step_index": 22, "step_type": "tool", "state": "DONE", "tool_name": "run_command",
		"tool_info": map[string]any{
			"parameters": map[string]any{"CommandLine": evalCmd + " | tee /tmp/out.json"},
			"output":     "Command exited with code 0.\n\nCommand output:\n{\"passed\":false,\"dirty_after_eval\":false,\"tree_sha\":\"abc123\",\"checks\":[{\"exit_code\":1}]}",
		},
	}))
	if !evPipeFail.IsError || evPipeFail.Tool == nil || evPipeFail.Tool.FailureDigest == nil {
		t.Fatalf("piped vrn agent evaluate with passed=false must set error: ev=%+v tool=%+v", evPipeFail, evPipeFail.Tool)
	}

	// Dirty tree after eval (passed=true, dirty_after_eval=true) must also be treated as failure.
	evDirty := p.ParseLine(StreamStdout, agyStepJSON(t, map[string]any{
		"step_index": 23, "step_type": "tool", "state": "DONE", "tool_name": "run_command",
		"tool_info": map[string]any{
			"parameters": map[string]any{"CommandLine": evalCmd},
			"output":     "Command exited with code 0.\n\nCommand output:\n{\"passed\":true,\"dirty_after_eval\":true,\"tree_sha\":\"abc123\",\"checks\":[{\"exit_code\":0}]}",
		},
	}))
	if !evDirty.IsError || evDirty.Tool == nil || evDirty.Tool.FailureDigest == nil {
		t.Fatalf("dirty_after_eval=true must mark evaluate as error: ev=%+v tool=%+v", evDirty, evDirty.Tool)
	}

	// Codex command_execution running piped vrn agent evaluate with passed=false.
	xp := NewLineParser(ParserCodexJSONL)
	evCodexFail := xp.ParseLine(StreamStdout, `{"type":"item.completed","item":{"id":"cmd_ev","type":"command_execution","command":"./bin/vrn agent evaluate -ref HEAD -cmd 'go test ./...' | cat","exit_code":0,"aggregated_output":"{\"passed\":false,\"dirty_after_eval\":false,\"tree_sha\":\"abc\",\"checks\":[{\"exit_code\":1}]}"}}`)
	if !evCodexFail.IsError || evCodexFail.Tool == nil || evCodexFail.Tool.FailureDigest == nil {
		t.Fatalf("codex piped failing evaluate must set error and digest: ev=%+v tool=%+v", evCodexFail, evCodexFail.Tool)
	}
}
