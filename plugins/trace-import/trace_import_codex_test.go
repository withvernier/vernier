package traceimport

import (
	"bytes"
	"context"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ncruces/go-sqlite3"

	"vernier/plugins/trace-import/internal/coordinator"
)

const codexTraceFixtureTime = "2026-04-02T03:04:05Z"

func TestCodexTraceRolloutAndSQLiteShareSession(t *testing.T) {
	scope, checkout, base := traceImportFixtureScope(t)
	home := filepath.Join(base, "codex")
	if err := os.Mkdir(home, 0700); err != nil {
		t.Fatal(err)
	}
	foreign := filepath.Join(base, "unrelated")
	traceImportGit(t, base, "init", "--template=", foreign)
	writeCodexTraceSQLite(t, home, map[string]string{"shared": checkout, "sqlite-only": checkout, "foreign": foreign},
		"shared", "sqlite-only", "unmapped", "foreign")
	before := traceSQLiteFixtureFiles(t, home)

	day := filepath.Join(home, "sessions", "2026", "04", "02")
	if err := os.MkdirAll(day, 0700); err != nil {
		t.Fatal(err)
	}
	writeTraceJSONLFixture(t, day, "rollout-fixture.jsonl",
		codexTraceFixtureHeader(t, "shared", checkout, "paginated")+
			codexTraceFixtureCompleted(t, "shared", "native-call", checkout, 0)+
			codexTraceFixtureCall(t, "legacy-duplicate", "go test ./...")+
			codexTraceFixtureOutput(t, "legacy-duplicate", codexTraceFixtureExit(0)))

	got, err := importCodexTraceSessions(t.Context(), scope, home)
	if err != nil {
		t.Fatal(err)
	}
	shared, only := codexTraceFixtureDigests(t)
	assertCodexTraceBatch(t, got, map[string]int{shared: 1, only: 0})
	if want := map[traceImportSkip]int{traceImportOwnershipMissing: 1, traceImportRepositoryMismatch: 1}; !reflect.DeepEqual(got.Skipped, want) {
		t.Fatalf("skipped = %v, want %v", got.Skipped, want)
	}
	// A header-only rollout leaves the independently verified projection
	// available under the same session identity.
	writeTraceJSONLFixture(t, day, "rollout-fixture.jsonl", codexTraceFixtureHeader(t, "shared", checkout, "paginated"))
	fallback, err := importCodexTraceSessions(t.Context(), scope, home)
	if err != nil {
		t.Fatal(err)
	}
	assertCodexTraceBatch(t, fallback, map[string]int{shared: 0, only: 0})
	for i, episode := range got.Episodes {
		if episode.SessionDigest != fallback.Episodes[i].SessionDigest ||
			!episode.ObservedAt.Equal(fallback.Episodes[i].ObservedAt) {
			t.Fatalf("fallback episode identity or observation time changed")
		}
	}
	for _, path := range []string{"rollout-fixture.jsonl", ".", "..", "../..", "../../.."} {
		if err := os.Remove(filepath.Join(day, path)); err != nil {
			t.Fatal(err)
		}
	}
	assertTraceSQLiteFixtureFiles(t, home, before)
}

func TestCodexTraceSQLiteQueriesOnlyVerifiedThreads(t *testing.T) {
	scope, checkout, base := traceImportFixtureScope(t)
	home := filepath.Join(base, "codex")
	if err := os.Mkdir(home, 0700); err != nil {
		t.Fatal(err)
	}
	writeCodexTraceSQLite(t, home, map[string]string{"local": checkout}, "local", "orphan", "rollout")
	err := withTraceSQLite(t.Context(), home, codexTraceStateDB, func(ctx context.Context, state traceSQLiteQuery) error {
		return withTraceSQLite(ctx, home, codexTraceHistoryDB, func(ctx context.Context, history traceSQLiteQuery) error {
			var queried []any
			observe := func(sql string, args []any, visit func(*sqlite3.Stmt) error) error {
				if sql == codexTraceItems {
					queried = append(queried, args[0])
				}
				return history(sql, args, visit)
			}
			admitted := map[string]bool{"rollout": true}
			got, err := readCodexTraceHistory(ctx, scope, state, observe, admitted, maxTraceJSONLSessions)
			if err != nil {
				return err
			}
			if !reflect.DeepEqual(queried, []any{"local"}) || len(got.Episodes) != 1 || got.Skipped[traceImportOwnershipMissing] != 1 {
				t.Fatalf("unexpected verified sessions or SQL bindings: %v, %v", got.Skipped, queried)
			}
			queried = nil
			got, err = readCodexTraceHistory(ctx, scope, nil, observe, admitted, maxTraceJSONLSessions)
			if err == nil && (len(queried) != 0 || len(got.Episodes) != 0 || got.Skipped[traceImportOwnershipMissing] != 2) {
				t.Fatalf("history access without a state snapshot: %v, %v", got.Skipped, queried)
			}
			return err
		})
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestCodexTraceForeignHeaderStopsBeforeEvents(t *testing.T) {
	scope, checkout, base := traceImportFixtureScope(t)
	foreign := filepath.Join(base, "other")
	traceImportGit(t, base, "init", "--template=", foreign)
	header := codexTraceFixtureHeader(t, "foreign", foreign, "")
	reader := &codexTraceHeaderOnlyReader{t: t, header: strings.NewReader(header)}
	id, episode, err := readCodexTraceRollout(t.Context(), scope, reader)
	if err != traceImportRepositoryMismatch || id != "" || episode.Trace.TotalSteps != 0 || reader.header.Len() != 0 {
		t.Fatalf("unexpected foreign rollout result: %v", err)
	}

	for _, test := range []struct {
		name, header string
		want         traceImportSkip
	}{
		{"missing ownership", `{"type":"session_meta","payload":{"id":"fixture"}}`, traceImportOwnershipMissing},
		{"non-header first line", `{"type":"response_item","payload":{"type":"message"}}`, traceImportOwnershipMissing},
		{"malformed ownership", `{"type":"session_meta","payload":null}`, traceImportOwnershipMalformed},
		{"duplicate cwd", fmt.Sprintf(`{"type":"session_meta","payload":{"id":"x","cwd":%q,"cwd":%q}}`, checkout, foreign), traceImportOwnershipMalformed},
		{"oversized ownership", strings.Repeat("x", maxTraceImportMetadataBytes), traceImportOwnershipOversized},
	} {
		t.Run(test.name, func(t *testing.T) {
			reader := &codexTraceHeaderOnlyReader{t: t, header: strings.NewReader(test.header + "\n")}
			_, episode, err := readCodexTraceRollout(t.Context(), scope, reader)
			if err != test.want || episode.Trace.TotalSteps != 0 {
				t.Fatalf("got %v, want %v", err, test.want)
			}
		})
	}

	localHeader := codexTraceFixtureHeader(t, "local", checkout, "")
	turn := marshalTraceFixture(t, map[string]any{"type": "turn_context", "payload": map[string]string{"cwd": foreign}})
	for _, conflict := range []string{turn + "\n", header} {
		_, episode, err := readCodexTraceRollout(t.Context(), scope, strings.NewReader(localHeader+conflict))
		if err != traceImportOwnershipConflict || episode.Trace.TotalSteps != 0 {
			t.Fatalf("conflicting ownership returned %v", err)
		}
	}
}

type codexTraceHeaderOnlyReader struct {
	t      *testing.T
	header *strings.Reader
}

func (r *codexTraceHeaderOnlyReader) Read(p []byte) (int, error) {
	r.t.Helper()
	if len(p) > r.header.Len() {
		r.t.Fatal("read crossed the ownership boundary")
	}
	return r.header.Read(p)
}

func TestCodexTraceMalformedPartialAndDuplicateEvents(t *testing.T) {
	scope, checkout, base := traceImportFixtureScope(t)
	foreign := filepath.Join(base, "other")
	traceImportGit(t, base, "init", "--template=", foreign)
	valid := codexTraceFixtureCall(t, "secret-call-id", "go test ./private-path") +
		codexTraceFixtureOutput(t, "secret-call-id", codexTraceFixtureExit(0))
	rollback := codexTraceFixtureCall(t, "restore", "git restore -- private-path") +
		codexTraceFixtureOutput(t, "restore", codexTraceFixtureExit(0))
	failed := codexTraceFixtureCall(t, "failed", "pytest") +
		codexTraceFixtureOutput(t, "failed", codexTraceFixtureExit(1))

	dirty := valid + valid +
		"{truncated record\n" +
		codexTraceFixtureCall(t, "missing-result", "go test ./...") +
		codexTraceFixtureOutput(t, "missing-call", codexTraceFixtureExit(0)) +
		codexTraceFixtureCall(t, "contradictory", "pytest") +
		codexTraceFixtureOutput(t, "contradictory", codexTraceFixtureExit(1)) +
		codexTraceFixtureOutput(t, "contradictory", codexTraceFixtureExit(0)) +
		codexTraceFixtureCall(t, "workdir", "go test ./...", foreign) +
		codexTraceFixtureOutput(t, "workdir", codexTraceFixtureExit(0)) +
		codexTraceFixtureCall(t, "in-progress", "go test ./...") +
		codexTraceFixtureOutput(t, "in-progress", "Chunk ID: abc123\nWall time: 0.1 seconds\nProcess running with session ID 12\n"+codexTraceFixtureExit(0)) +
		codexTraceFixtureCall(t, "tool-name", "go test ./...") +
		strings.Replace(codexTraceFixtureCall(t, "tool-name", "go test ./..."), "exec_command", "write_stdin", 1) +
		codexTraceFixtureOutput(t, "tool-name", codexTraceFixtureExit(0)) +
		rollback + failed +
		codexTraceFixtureCall(t, "partial", "go test ./...") +
		strings.TrimSuffix(codexTraceFixtureOutput(t, "partial", codexTraceFixtureExit(0)), "\n")

	header := codexTraceFixtureHeader(t, "secret-session-id", checkout, "")
	want := readCodexTraceFixture(t, scope, header+valid+rollback+failed)
	got := readCodexTraceFixture(t, scope, header+dirty)
	if !bytes.Equal(got, want) {
		t.Fatalf("canonical projections differ: got %s, want %s", got, want)
	}
	if trace, err := coordinator.ValidateImportedEpisodeJSON(got); err != nil ||
		trace.TotalSteps != 3 || trace.TestRunsPassed != 1 || trace.TestRunsFailed != 1 {
		t.Fatalf("unexpected scrubbed evidence: %s (%v)", got, err)
	}
}

func TestCodexTraceDuplicateRolloutsSuppressAmbiguousSession(t *testing.T) {
	scope, checkout, home := traceImportFixtureScope(t)
	root := filepath.Join(home, "sessions")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"rollout-z.jsonl", "rollout-a.jsonl"} {
		writeTraceJSONLFixture(t, root, name, codexTraceFixtureHeader(t, "duplicate", checkout, "paginated")+
			codexTraceFixtureCompleted(t, "duplicate", name[:9], checkout, 0))
	}
	batch, err := importCodexTraceSessions(t.Context(), scope, home)
	if err != nil || len(batch.Episodes) != 0 || batch.Skipped[traceImportOwnershipConflict] != 1 {
		t.Fatalf("duplicate rollout result: %+v, %v", batch, err)
	}
}

func readCodexTraceFixture(t *testing.T, scope traceImportScope, raw string) []byte {
	t.Helper()
	_, episode, err := readCodexTraceRollout(t.Context(), scope, strings.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	out, err := episode.Trace.MarshalCompactJSON()
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"private-path", "secret-output", "secret-session-id", "secret-call-id"} {
		if bytes.Contains(out, []byte(secret)) {
			t.Fatal("source content leaked into the trace")
		}
	}
	return out
}

func codexTraceFixtureHeader(t *testing.T, id, cwd, mode string) string {
	t.Helper()
	meta := map[string]string{"id": id, "cwd": cwd, "timestamp": codexTraceFixtureTime}
	if mode != "" {
		meta["history_mode"] = mode
	}
	return marshalTraceFixture(t, map[string]any{"type": "session_meta", "payload": meta}) + "\n"
}

func codexTraceFixtureCall(t *testing.T, id, command string, workdir ...string) string {
	t.Helper()
	args := map[string]string{"cmd": command}
	if len(workdir) != 0 {
		args["workdir"] = workdir[0]
	}
	item := map[string]string{"type": "function_call", "name": "exec_command", "call_id": id, "arguments": marshalTraceFixture(t, args)}
	return marshalTraceFixture(t, map[string]any{"type": "response_item", "payload": item}) + "\n"
}

func codexTraceFixtureOutput(t *testing.T, id, output string) string {
	t.Helper()
	item := map[string]string{"type": "function_call_output", "call_id": id, "output": output}
	return marshalTraceFixture(t, map[string]any{"type": "response_item", "payload": item}) + "\n"
}

func codexTraceFixtureExit(code int) string {
	return fmt.Sprintf("Chunk ID: abc123\nWall time: 0.1 seconds\nProcess exited with code %d\nFinal output:\nsecret-output", code)
}

func codexTraceFixtureCompleted(t *testing.T, thread, id, path string, exit int) string {
	t.Helper()
	cwd := url.URL{Scheme: "file", Path: path}
	item := map[string]any{
		"type": "CommandExecution", "id": id, "command": []string{"/bin/zsh", "-lc", "go test ./..."},
		"cwd": cwd.String(), "source": "unified_exec_startup", "status": "completed", "exit_code": exit,
	}
	event := map[string]any{"type": "item_completed", "thread_id": thread, "turn_id": "turn", "item": item}
	return marshalTraceFixture(t, map[string]any{"type": "event_msg", "payload": event}) + "\n"
}

func writeCodexTraceSQLite(t *testing.T, home string, owners map[string]string, ids ...string) {
	t.Helper()
	when, err := time.Parse(time.RFC3339, codexTraceFixtureTime)
	if err != nil {
		t.Fatal(err)
	}
	state := openTraceSQLiteFixture(t, home, codexTraceStateDB)
	execTraceSQLiteFixture(t, state, "CREATE TABLE threads (id TEXT PRIMARY KEY, cwd TEXT NOT NULL, created_at INTEGER NOT NULL)")
	for id, cwd := range owners {
		execTraceSQLiteFixture(t, state, "INSERT INTO threads VALUES (?, ?, ?)", id, cwd, when.Unix())
	}
	if err := state.Close(); err != nil {
		t.Fatal(err)
	}
	history := openTraceSQLiteFixture(t, home, codexTraceHistoryDB)
	execTraceSQLiteFixture(t, history, `
		CREATE TABLE thread_history_projection_state (
			thread_id TEXT PRIMARY KEY, next_rollout_byte_offset INTEGER NOT NULL, next_rollout_ordinal INTEGER NOT NULL
		);
		CREATE TABLE thread_items (
			thread_id TEXT NOT NULL, turn_id TEXT NOT NULL, item_id TEXT NOT NULL, rollout_ordinal INTEGER NOT NULL,
			created_at_ms INTEGER NOT NULL, item_json TEXT NOT NULL, PRIMARY KEY (thread_id, turn_id, item_id)
		);
		CREATE UNIQUE INDEX idx_thread_items_page ON thread_items(thread_id, rollout_ordinal)`)
	for _, id := range ids {
		execTraceSQLiteFixture(t, history, "INSERT INTO thread_history_projection_state VALUES (?, 500, 4)", id)
		item := map[string]any{
			"type": "commandExecution", "id": "test-item", "command": "/bin/zsh -lc 'pytest tests/'",
			"source": "unifiedExecStartup", "status": "completed", "exitCode": 1, "aggregatedOutput": "secret-output",
		}
		execTraceSQLiteFixture(t, history, "INSERT INTO thread_items VALUES (?, 'turn', 'test-item', 2, ?, ?)",
			id, when.UnixMilli(), marshalTraceFixture(t, item))
		execTraceSQLiteFixture(t, history, "INSERT INTO thread_items VALUES (?, 'turn', 'prompt', 1, ?, ?)",
			id, when.UnixMilli(), `{"type":"userMessage","content":"secret-output"}`)
	}
	if err := history.Close(); err != nil {
		t.Fatal(err)
	}
}

func codexTraceFixtureDigests(t *testing.T) (string, string) {
	t.Helper()
	digests := make([]string, 0, 2)
	for _, id := range []string{"shared", "sqlite-only"} {
		episode, err := projectTraceJSONLEpisode(id, time.Unix(1, 0), []coordinator.EpisodeImportEvent{
			{CallID: "test", Kind: coordinator.EpisodeImportTestCall},
			{CallID: "test", Kind: coordinator.EpisodeImportSucceeded},
		})
		if err != nil {
			t.Fatal(err)
		}
		digests = append(digests, episode.SessionDigest)
	}
	return digests[0], digests[1]
}

func assertCodexTraceBatch(t *testing.T, batch traceJSONLBatch, want map[string]int) {
	t.Helper()
	got := make(map[string]int)
	if len(batch.Episodes) != len(want) || !slices.IsSortedFunc(batch.Episodes, func(a, b traceJSONLEpisode) int {
		return strings.Compare(a.SessionDigest, b.SessionDigest)
	}) {
		t.Fatalf("unexpected episode count or order: %d", len(batch.Episodes))
	}
	for _, episode := range batch.Episodes {
		if episode.Trace.TestRuns != 1 {
			t.Fatalf("got %d test runs, want one", episode.Trace.TestRuns)
		}
		got[episode.SessionDigest] = episode.Trace.TestRunsPassed
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("unexpected episode results: %v", got)
	}
}
