package coordinator

import (
	"bufio"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"

	"vernier/internal/coordinator/acp"
)

type acpReplayStep struct {
	Case        string
	Update      json.RawMessage
	Permission  *acp.PermissionToolCall
	Option      string
	Event       EventKind
	Command     string
	Path        string
	Denial      string
	Failure     string
	Exit        *int
	Pattern     acp.LoopPattern
	Remediation acp.LoopRemediationCode
}

func TestACPCallEvidenceReplay(t *testing.T) {
	f, err := os.Open("testdata/loop_mining/acp_regressions.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	cases := make(map[string][]acpReplayStep)
	var names []string
	scan := bufio.NewScanner(f)
	for scan.Scan() {
		var step acpReplayStep
		if err := json.Unmarshal(scan.Bytes(), &step); err != nil {
			t.Fatal(err)
		}
		if _, ok := cases[step.Case]; !ok {
			names = append(names, step.Case)
		}
		cases[step.Case] = append(cases[step.Case], step)
	}
	if err := scan.Err(); err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		t.Run(name, func(t *testing.T) { replayACPCalls(t, cases[name]) })
	}
}

func replayACPCalls(t *testing.T, steps []acpReplayStep) {
	t.Helper()
	var events []ParsedEvent
	opts := StartProcessOptions{
		WorkDir: t.TempDir(), AllowedPaths: []string{"pkg/task.go"},
		OnEvent: func(ev ParsedEvent) { events = append(events, ev) },
	}
	evidence := newACPCallEvidence(opts)
	policy := acp.DefaultGatekeeperPolicy(opts.WorkDir, opts.AllowedPaths...)
	policy.OnDecision = evidence.onDecision
	gk := acp.NewGatekeeper(policy)
	permission := evidence.permissionHandler(gk)
	options := []acp.PermissionOption{
		{OptionID: "allow", Kind: acp.PermissionKindAllowOnce},
		{OptionID: "reject", Kind: acp.PermissionKindRejectOnce},
	}
	var wantDecisions int
	for i, step := range steps {
		events = nil
		if step.Permission != nil {
			res, err := permission(t.Context(), acp.PermissionRequest{
				SessionID: "replay-session", ToolCall: step.Permission, Options: options,
			})
			if err != nil || res.Outcome.OptionID != step.Option {
				t.Fatalf("step %d: permission = %+v, %v, want %s", i+1, res, err, step.Option)
			}
			if step.Event != "" {
				wantDecisions++
			}
		} else {
			evidence.onUpdate(acp.SessionUpdate{SessionID: "replay-session", Update: step.Update})
		}
		checkACPReplayEvent(t, i+1, step, events)
	}
	if got := len(gk.AuditLog()); got != wantDecisions {
		t.Fatalf("Gatekeeper evaluated %d permissions, want %d", got, wantDecisions)
	}
}

func checkACPReplayEvent(t *testing.T, i int, want acpReplayStep, events []ParsedEvent) {
	t.Helper()
	if want.Event == "" {
		if len(events) != 0 {
			t.Fatalf("step %d: duplicate emitted %+v", i, events)
		}
		return
	}
	if len(events) != 1 || events[0].Kind != want.Event || events[0].Tool == nil {
		t.Fatalf("step %d: events = %+v, want one %s", i, events, want.Event)
	}
	ev := events[0]
	tool := ev.Tool
	if tool.DenyCode != want.Denial || tool.Denied != (want.Denial != "") {
		t.Fatalf("step %d: denial = %v/%s, want %q", i, tool.Denied, tool.DenyCode, want.Denial)
	}
	if want.Command != "" && tool.Command != want.Command || want.Path != "" && !slices.Contains(tool.Paths, want.Path) {
		t.Fatalf("step %d: missing command or paths in %+v", i, tool)
	}
	if want.Exit != nil && (tool.ExitCode == nil || *tool.ExitCode != *want.Exit || ev.IsError != (*want.Exit != 0)) {
		t.Fatalf("step %d: expected exit %d and matching error status in %+v", i, *want.Exit, tool)
	}
	if want.Failure == "" && tool.FailureDigest != nil ||
		want.Failure != "" && (tool.FailureDigest == nil || !slices.Contains(tool.FailureDigest.FailedTests, want.Failure)) {
		t.Fatalf("step %d: failure digest = %+v, want %q", i, tool.FailureDigest, want.Failure)
	}
	if want.Pattern == "" {
		if tool.Loop != nil {
			t.Fatalf("step %d: unexpected loop = %+v", i, tool.Loop)
		}
		return
	}
	if tool.Loop == nil || !tool.Loop.Detected || tool.Loop.Pattern() != want.Pattern || tool.Loop.RemediationCode() != want.Remediation {
		t.Fatalf("step %d: loop = %+v, want %s/%s", i, tool.Loop, want.Pattern, want.Remediation)
	}
	wire, err := json.Marshal(ev)
	if err != nil || !strings.Contains(string(wire), `"pattern":"`+string(want.Pattern)+`"`) ||
		!strings.Contains(string(wire), `"remediation_code":"`+string(want.Remediation)+`"`) {
		t.Fatalf("step %d: event JSON = %s (%v)", i, wire, err)
	}
}
