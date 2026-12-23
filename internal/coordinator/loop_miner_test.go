package coordinator

import (
	"bytes"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
)

func TestMineLoopPatternsProviderReplay(t *testing.T) {
	runs := bytes.Split(bytes.TrimSpace(readLoopFixture(t, "provider_replay.jsonl")), []byte("\n\n"))
	report := checkLoopMiningOrder(t, LoopMiningProvider, runs)
	wantCoverage := LoopMiningCoverage{ProviderLogs: 2, PartialProviderLogs: 2}
	wantEvidence := LoopMiningEvidence{ToolCalls: 16, MalformedLines: 1, IgnoredLines: 2}
	if report.Runs != 4 || report.Coverage != wantCoverage || report.Evidence != wantEvidence {
		t.Fatalf("unexpected corpus evidence: %+v", report)
	}
	write := LoopMiningStep{Kind: "tool", Action: "write", Outcome: "success"}
	failure := LoopMiningStep{Kind: "tool", Action: "test", Outcome: "failed", Code: FailureKindAssertion}
	deny := LoopMiningStep{Kind: "tool", Action: "write", Outcome: "denied", Code: "path_outside_scope"}
	read := LoopMiningStep{Kind: "tool", Action: "read", Outcome: "success"}
	readSame := read
	readSame.SameTarget = true
	checkLoopCandidate(t, report, 4, 5, wantCoverage, write, failure)
	checkLoopCandidate(t, report, 4, 5, wantCoverage, failure)
	checkLoopCandidate(t, report, 2, 2, LoopMiningCoverage{ProviderLogs: 1, PartialProviderLogs: 1}, failure, deny)
	checkLoopCandidate(t, report, 2, 2, LoopMiningCoverage{ProviderLogs: 2}, read, readSame, write, failure)
}

func TestMineLoopPatternsEpisodeEvidence(t *testing.T) {
	var traces [][]byte
	var raw []json.RawMessage
	if err := json.Unmarshal(readLoopFixture(t, "episode_evidence.json"), &raw); err != nil {
		t.Fatal(err)
	}
	for _, trace := range raw {
		traces = append(traces, trace)
	}
	report := checkLoopMiningOrder(t, LoopMiningEpisode, traces)
	wantCoverage := LoopMiningCoverage{PartialEpisodes: 2, TruncatedEpisodes: 1}
	wantEvidence := LoopMiningEvidence{TurningPoints: 4, TestArcs: 2}
	if report.Runs != 3 || report.Coverage != wantCoverage || report.Evidence != wantEvidence || len(report.Candidates) != 3 {
		t.Fatalf("unexpected corpus evidence: %+v", report)
	}
	support := LoopMiningCoverage{PartialEpisodes: 1, TruncatedEpisodes: 1}
	checkLoopCandidate(t, report, 2, 5, support, LoopMiningStep{Kind: TPHookDeny, Code: "path_outside_scope"})
	checkLoopCandidate(t, report, 2, 2, support, LoopMiningStep{Kind: TPTestFail, Code: FailureKindAssertion})
	checkLoopCandidate(t, report, 2, 2, support, LoopMiningStep{
		Kind: "test_arc", Outcome: ArcStatusResolved, Code: FailureKindAssertion, Subtype: PivotFocusShift,
	})
}

func TestMineLoopPatternsRunAndGapBoundaries(t *testing.T) {
	start := `{"type":"assistant","message":{"content":[{"type":"tool_use","id":"shared","name":"Bash","input":{"command":"go test ./private-command"}}]}}`
	end := `{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"shared","is_error":true,"content":"--- FAIL: TestPrivateCase (0.01s)"}]}}`
	report := checkLoopMiningOrder(t, LoopMiningProvider, [][]byte{[]byte(start), []byte(end), []byte(start), []byte(end)})
	// A result with no corresponding start has no known action or test command.
	orphan := LoopMiningStep{Kind: "tool", Action: "other", Outcome: "failed"}
	checkLoopCandidate(t, report, 2, 2, LoopMiningCoverage{ProviderLogs: 2}, orphan)
	if len(report.Candidates) != 1 || report.Evidence.ToolCalls != 4 {
		t.Fatalf("evidence crossed a run boundary: %+v", report)
	}
	gap := start + "\n" + strings.Repeat("x", maxLoopMineLineBytes+1) + "\n[err] {bad\n" + end
	report = checkLoopMiningOrder(t, LoopMiningProvider, [][]byte{[]byte(gap), []byte(gap)})
	checkLoopCandidate(t, report, 2, 2, LoopMiningCoverage{PartialProviderLogs: 2}, orphan)
	if len(report.Candidates) != 1 || report.Evidence.MalformedLines != 4 || report.Evidence.ToolCalls != 4 {
		t.Fatalf("unexpected evidence across malformed or oversized lines: %+v", report)
	}
}

func TestMineLoopPatternsRestrictsReportLabels(t *testing.T) {
	trace := []byte(`{"schema_version":1,"coverage":"private-coverage","turning_points":[
		{"kind":"hook_deny","code":"private-denial"},
		{"kind":"rot_trigger","code":"private-code","subtype":"private-subtype"},
		{"kind":"private-kind"},
		{"kind":"test_fail","failure":{"failure_kind":"private-class"}}
	],"test_arcs":[
		{"status":"resolved","pivot_kind":"private-pivot","failure":{"failure_kind":"private-class"}},
		{"status":"private-status"}
	]}`)
	provider := []byte(`[err] [acp:gatekeeper] decision=reject_once reason=private-denial tool=private-tool call=private-id cmd="private-command"
{"type":"error","message":"private-output"}
`)
	inputs := []LoopMiningInput{
		{Format: LoopMiningEpisode, Reader: bytes.NewReader(trace)},
		{Format: LoopMiningEpisode, Reader: bytes.NewReader(trace)},
		{Format: LoopMiningProvider, Reader: bytes.NewReader(provider)},
		{Format: LoopMiningProvider, Reader: bytes.NewReader(provider)},
	}
	report, err := MineLoopPatterns(inputs)
	if err != nil {
		t.Fatal(err)
	}
	assertSafeLoopReport(t, report)
	if report.Coverage.UncoveredEpisodes != 2 || report.Evidence.ProviderErrors != 2 ||
		report.Evidence.TurningPoints != 6 || report.Evidence.TestArcs != 2 {
		t.Fatalf("unexpected evidence for unknown labels: %+v", report)
	}
	_, err = MineLoopPatterns([]LoopMiningInput{{Format: LoopMiningEpisode, Reader: strings.NewReader(`{"schema_version":2}`)}})
	if err == nil {
		t.Fatal("accepted unsupported episode schema version")
	}
}

func TestMineLoopPatternsFullEpisodeWindows(t *testing.T) {
	trace := []byte(`{"schema_version":1,"coverage":"full","turning_points":[
		{"step":18,"kind":"test_pass"},
		{"step":3,"kind":"hook_deny","code":"path_outside_scope"},
		{"step":4,"kind":"test_fail","failure":{"failure_kind":"assertion"}}
	]}`)
	report := checkLoopMiningOrder(t, LoopMiningEpisode, [][]byte{trace, trace})
	checkLoopCandidate(t, report, 2, 2, LoopMiningCoverage{FullEpisodes: 2},
		LoopMiningStep{Kind: TPHookDeny, Code: "path_outside_scope"},
		LoopMiningStep{Kind: TPTestFail, Code: FailureKindAssertion})
	if len(report.Candidates) != 3 {
		t.Fatalf("unexpected windows across omitted steps: %+v", report.Candidates)
	}
}

func readLoopFixture(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile("testdata/loop_mining/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func checkLoopMiningOrder(t *testing.T, format LoopMiningFormat, runs [][]byte) LoopMiningReport {
	t.Helper()
	replay := func(ordered [][]byte) LoopMiningReport {
		t.Helper()
		var inputs []LoopMiningInput
		for _, data := range ordered {
			inputs = append(inputs, LoopMiningInput{Format: format, Reader: bytes.NewReader(data)})
		}
		report, err := MineLoopPatterns(inputs)
		if err != nil {
			t.Fatal(err)
		}
		return report
	}
	report := replay(runs)
	want := assertSafeLoopReport(t, report)
	reversed := slices.Clone(runs)
	slices.Reverse(reversed)
	for _, order := range [][][]byte{runs, reversed} {
		if got := assertSafeLoopReport(t, replay(order)); !bytes.Equal(got, want) {
			t.Fatalf("report differs after replay or run reorder:\n%s\n%s", want, got)
		}
	}
	return report
}

func assertSafeLoopReport(t *testing.T, report LoopMiningReport) []byte {
	t.Helper()
	raw, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"private", "TestPrivateCase", "/anon/", "go test", "CommandLine"} {
		if bytes.Contains(raw, []byte(secret)) {
			t.Fatalf("report exposed sensitive fixture data: %s", secret)
		}
	}
	return raw
}

func checkLoopCandidate(t *testing.T, report LoopMiningReport, support, occurrences int, coverage LoopMiningCoverage, steps ...LoopMiningStep) {
	t.Helper()
	for _, candidate := range report.Candidates {
		if slices.Equal(candidate.Signature, steps) {
			if candidate.Support != support || candidate.Occurrences != occurrences || candidate.Coverage != coverage {
				t.Fatalf("candidate %v has unexpected counts or coverage: %+v", steps, candidate)
			}
			return
		}
	}
	t.Fatalf("missing candidate %v in %+v", steps, report.Candidates)
}
