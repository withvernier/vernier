package traceimport

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"vernier/plugins/trace-import/internal/coordinator"
)

const traceJSONLFixtureTime = "2026-12-24T00:00:00Z"

func TestAgyTraceImportRequiresIndependentWorkspaceMapping(t *testing.T) {
	scope, checkout, root := traceImportFixtureScope(t)
	foreign := filepath.Join(root, "other")
	traceImportGit(t, root, "init", "--template=", foreign)
	writeTraceJSONLFixture(t, root, "workspaces.json", marshalTraceFixture(t, []map[string]string{
		{"conversationId": "mapped", "workspacePath": checkout},
		{"conversationId": "ambiguous", "workspacePath": checkout},
		{"conversationId": "ambiguous", "workspacePath": foreign},
		{"conversationId": "foreign", "workspacePath": foreign},
		{"conversationId": "history", "workspacePath": checkout},
		{"conversationId": "redirected", "workspacePath": checkout},
		{"conversationId": "no-transcript-identity", "workspacePath": checkout},
		{"conversationId": "missing-transcript", "workspacePath": checkout},
		{"conversationId": "empty-workspace", "workspacePath": ""},
	}))
	events := strings.Join([]string{
		agyTraceFixtureRecord("mapped", `"step_index":1,"step_type":"tool","state":"ACTIVE","tool_name":"run_command","tool_info":{"parameters":{"CommandLine":"pytest private_case.py"}}`),
		agyTraceFixtureRecord("mapped", `"step_index":1,"step_type":"tool","state":"ERROR","tool_info":{"exit_code":1,"output":"secret@example.invalid"}`),
		agyTraceFixtureRecord("mapped", `"step_index":2,"step_type":"tool","state":"ACTIVE","tool_name":"run_command","tool_info":{"parameters":{"CommandLine":"go test ./internal/private"}}`),
		agyTraceFixtureRecord("mapped", `"step_index":2,"step_type":"tool","state":"DONE","tool_info":{"exit_code":0}`),
		agyTraceFixtureRecord("mapped", `"step_index":3,"step_type":"tool","state":"DONE","tool_info":{"exit_code":0}`),
	}, "\n")
	writeTraceJSONLFixture(t, root, "conversations/mapped.jsonl", events)
	writeTraceJSONLFixture(t, root, "conversations/ambiguous.jsonl", "invalid payload")
	writeTraceJSONLFixture(t, root, "conversations/foreign.jsonl", "invalid payload")
	writeTraceJSONLFixture(t, root, "conversations/unmapped.jsonl", strings.ReplaceAll(events, "mapped", "unmapped"))
	writeTraceJSONLFixture(t, root, "conversations/no-transcript-identity.jsonl", strings.ReplaceAll(events, `"conversation_id":"mapped",`, ""))
	writeTraceJSONLFixture(t, root, "conversations/history.jsonl", `{"type":"user","conversation_id":"history","content":`+
		marshalTraceFixture(t, strings.ReplaceAll(events, "mapped", "history"))+"}")
	writeTraceJSONLFixture(t, root, "user_history.jsonl", strings.ReplaceAll(events, "mapped", "unmapped"))
	if err := os.Symlink("mapped.jsonl", filepath.Join(root, "conversations", "redirected.jsonl")); err != nil {
		t.Fatal(err)
	}

	got, err := importAgyTraceSessions(t.Context(), scope, root)
	if err != nil {
		t.Fatal(err)
	}
	assertTraceJSONLFixtureEpisode(t, got, "mapped", coordinator.TPTestFail, coordinator.TPTestPass)
	wantSkipped := map[traceImportSkip]int{
		traceImportOwnershipConflict:  2,
		traceImportRepositoryMismatch: 1,
		traceImportOwnershipMalformed: 1,
		traceImportNoEvidence:         1,
		traceImportOwnershipMissing:   1,
		traceImportSourceUnavailable:  1,
	}
	if !reflect.DeepEqual(got.Skipped, wantSkipped) {
		t.Fatalf("skip counts = %v, want %v", got.Skipped, wantSkipped)
	}
}

func TestAgyTraceImportRejectsMissingOrAmbiguousIndex(t *testing.T) {
	scope, checkout, root := traceImportFixtureScope(t)
	writeTraceJSONLFixture(t, root, "conversations/mapped.jsonl", "invalid payload")
	for _, tc := range []struct {
		name, index string
		want        traceImportSkip
	}{
		{name: "missing", want: traceImportOwnershipMissing},
		{name: "duplicate key", index: `[{"conversationId":"other","conversationId":"mapped","workspacePath":` + marshalTraceFixture(t, checkout) + ` }]`, want: traceImportOwnershipMalformed},
		{name: "oversized", index: strings.Repeat(" ", maxTraceImportMetadataBytes+1), want: traceImportOwnershipOversized},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.index != "" {
				writeTraceJSONLFixture(t, root, "workspaces.json", tc.index)
			}
			batch, err := importAgyTraceSessions(t.Context(), scope, root)
			if !errors.Is(err, tc.want) || len(batch.Episodes) != 0 {
				t.Fatalf("episodes = %d, error = %v, want %v", len(batch.Episodes), err, tc.want)
			}
		})
	}
}

func agyTraceFixtureRecord(id, body string) string {
	return `{"type":"step_update","conversation_id":"` + id + `","timestamp":"` + traceJSONLFixtureTime +
		`","step_update":{` + body + "}}"
}

func writeTraceJSONLFixture(t *testing.T, root, name, content string) {
	t.Helper()
	path := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
}

func marshalTraceFixture(t *testing.T, value any) string {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func assertTraceJSONLFixtureEpisode(t *testing.T, batch traceJSONLBatch, id string, kinds ...string) {
	t.Helper()
	if len(batch.Episodes) != 1 {
		t.Fatalf("episodes = %d, skip counts = %v", len(batch.Episodes), batch.Skipped)
	}
	episode := batch.Episodes[0]
	wantTime, err := time.Parse(time.RFC3339, traceJSONLFixtureTime)
	if err != nil {
		t.Fatal(err)
	}
	if len(episode.SessionDigest) != 64 || strings.Contains(episode.SessionDigest, id) || !episode.ObservedAt.Equal(wantTime) {
		t.Fatal("episode identity or observation time is invalid")
	}
	canonical, err := episode.Trace.MarshalCompactJSON()
	if err != nil {
		t.Fatal(err)
	}
	trace, err := coordinator.ValidateImportedEpisodeJSON(canonical)
	if err != nil {
		t.Fatal(err)
	}
	var gotKinds []string
	for _, point := range trace.TurningPoints {
		gotKinds = append(gotKinds, point.Kind)
	}
	if !reflect.DeepEqual(gotKinds, kinds) {
		t.Fatalf("turning points = %v, want %v", gotKinds, kinds)
	}
	for _, seed := range []string{"secret@example.invalid", "synthetic-token", "private_case.py", "./internal/private", id} {
		if strings.Contains(string(canonical), seed) {
			t.Fatal("raw source data escaped the projection")
		}
	}
}
