package coordinator

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestReplayStructuredToolBlockers(t *testing.T) {
	tests := []struct {
		name, parser, line string
		want               ToolFailureKind
	}{
		{"Codex sandbox status", "codex", `{"type":"item.completed","item":{"type":"mcp_tool_call","status":"failed","error":{"code":"sandbox_denied","message":"write rejected"}}}`, FailureKindSandboxBlocked},
		{"Codex shell sandbox", "codex", `{"type":"item.completed","item":{"type":"command_execution","exit_code":1,"aggregated_output":"sandbox-exec: sandbox_apply: Operation not permitted"}}`, FailureKindSandboxBlocked},
		{"Claude missing tool", "claude", `{"type":"user","message":{"content":[{"type":"tool_result","is_error":true,"content":[{"type":"text","text":"zsh:1: command not found: npm"}]}]}}`, FailureKindEnvironmentBlocked},
		{"agy Docker socket", "agy", `{"step_update":{"step_type":"tool","state":"ERROR","tool_info":{"result":{"exit_code":1,"output":"permission denied while trying to connect to the Docker daemon socket at unix:///var/run/docker.sock"}}}}`, FailureKindDockerBlocked},
		{"agy Docker error field", "agy", `{"step_update":{"step_type":"tool","state":"FAILED","error":{"message":"Cannot connect to the Docker daemon at unix:///var/run/docker.sock."},"tool_info":{"output":"starting services"}}}`, FailureKindDockerBlocked},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ev := NewLineParser(tt.parser).ParseLine(StreamStdout, tt.line)
			if ev.Kind != EventToolEnd || !ev.IsError || ev.Tool == nil || ev.Tool.Failure == nil || ev.Tool.Failure.Kind != tt.want {
				t.Fatalf("want failed tool with blocker %q, got event %+v tool %+v", tt.want, ev, ev.Tool)
			}
			if ev.Tool.Loop != nil {
				t.Fatalf("blocker set unrelated loop metadata: %+v", ev.Tool.Loop)
			}
		})
	}
}

func TestStructuredToolFailurePreservesExistingClassifications(t *testing.T) {
	tests := []struct {
		name, output, digest string
		exitCode             int
	}{
		{"success with diagnostic words", "sandbox_denied: refused\ncommand not found: go\nCannot connect to the Docker daemon\nloop_detected: repeated", "", 0},
		{"assertion with blocker words", "--- FAIL: TestDiagnostics\n    main_test.go:12: got Docker daemon is not running", FailureKindAssertion, 1},
		{"build", "main.go:7:2: undefined: missing\nFAIL\tpkg [build failed]", FailureKindBuildError, 1},
		{"panic", "panic: Docker daemon is not running", FailureKindPanic, 2},
		{"timeout", "panic: test timed out after 30s", FailureKindTimeout, 2},
		{"generic", "service: not found\nsome failure", FailureKindExitNonZero, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for _, provider := range []string{"codex", "claude", "agy"} {
				t.Run(provider, func(t *testing.T) {
					ev := replayCommandResult(t, provider, tt.output, tt.exitCode)
					if ev.Kind != EventToolEnd || ev.IsError != (tt.exitCode != 0) || ev.Tool == nil {
						t.Fatalf("unexpected tool result: %+v", ev)
					}
					if ev.Tool.Failure != nil || ev.Tool.Loop != nil {
						t.Fatalf("unexpected optional metadata: %+v", ev.Tool)
					}
					got := ev.Tool.FailureDigest
					if tt.digest == "" && got != nil || tt.digest != "" && (got == nil || got.FailureKind != tt.digest) {
						t.Fatalf("want digest %q, got %+v", tt.digest, got)
					}
				})
			}
		})
	}
}

func TestFailureSignatureBoundsAndOptionalJSON(t *testing.T) {
	padding := strings.Repeat("x", maxFailureTailBytes)
	for _, tt := range []struct {
		name, output string
		wantFailure  bool
	}{
		{"diagnostic in tail", padding + "\nCannot connect to the Docker daemon", true},
		{"diagnostic before tail", "Cannot connect to the Docker daemon\n" + padding, false},
		{"diagnostic at clipped line start", padding + "Cannot connect to the Docker daemon" + strings.Repeat(" ", maxFailureTailBytes-len("Cannot connect to the Docker daemon")), false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ev := replayCommandResult(t, "codex", tt.output, 1)
			data, err := json.Marshal(ev.Tool)
			if err != nil {
				t.Fatal(err)
			}
			hasFailure := strings.Contains(string(data), `"failure":{"kind":"docker_blocked"}`)
			if hasFailure != tt.wantFailure || strings.Contains(string(data), `"loop":`) {
				t.Fatalf("unexpected optional fields: %s", data)
			}
		})
	}
}

func TestLoopMetadataRequiresExplicitFailedToolResult(t *testing.T) {
	ev := replayCommandResult(t, "claude", "loop_detected: repeated call", 1)
	if ev.Tool.Loop == nil || !ev.Tool.Loop.Detected || ev.Tool.Loop.Reason != "loop_detected" || !ev.Tool.Denied {
		t.Fatalf("expected loop metadata and existing denial: %+v", ev.Tool)
	}
	for _, output := range []string{"we saw loop_detected in documentation", "ordinary permission denied"} {
		ev := replayCommandResult(t, "claude", output, 1)
		if ev.Tool.Loop != nil || ev.Tool.Failure != nil {
			t.Fatalf("unexpected metadata for %q: %+v", output, ev.Tool)
		}
	}
}

func replayCommandResult(t *testing.T, provider, output string, exitCode int) ParsedEvent {
	t.Helper()
	p := NewLineParser(provider)
	payload, err := json.Marshal(output)
	if err != nil {
		t.Fatal(err)
	}
	var result string
	switch provider {
	case "codex":
		result = fmt.Sprintf(`{"type":"item.completed","item":{"type":"command_execution","command":"go test","exit_code":%d,"aggregated_output":%s}}`, exitCode, payload)
	case "claude":
		p.ParseLine(StreamStdout, `{"type":"assistant","message":{"content":[{"type":"tool_use","id":"test","name":"Bash","input":{"command":"go test"}}]}}`)
		result = fmt.Sprintf(`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"test","is_error":%t,"content":%s}]}}`, exitCode != 0, payload)
	case "agy":
		p.ParseLine(StreamStdout, `{"step_update":{"step_index":1,"step_type":"tool","state":"ACTIVE","tool_name":"run_command","tool_info":{"parameters":{"CommandLine":"go test"}}}}`)
		result = fmt.Sprintf(`{"step_update":{"step_index":1,"step_type":"tool","state":"DONE","tool_name":"run_command","tool_info":{"exit_code":%d,"output":%s}}}`, exitCode, payload)
	default:
		t.Fatalf("unknown provider %q", provider)
	}
	return p.ParseLine(StreamStdout, result)
}
