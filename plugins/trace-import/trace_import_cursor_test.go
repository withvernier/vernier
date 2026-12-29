package traceimport

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ncruces/go-sqlite3"

	"vernier/plugins/trace-import/internal/coordinator"
)

func TestCursorTraceImportQualifiesWorkspaceAndGlobalIndexBeforeReadingTools(t *testing.T) {
	scope, checkout, base := traceImportFixtureScope(t)
	foreign := filepath.Join(checkout, "nested")
	traceImportGit(t, checkout, "init", "--template=", foreign)
	traceImportGit(t, checkout, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid",
		"commit", "--allow-empty", "-m", "fixture")
	linked := filepath.Join(base, "linked checkout")
	traceImportGit(t, checkout, "worktree", "add", "--detach", linked)

	user := filepath.Join(base, "Cursor", "User")
	localMeta := map[string]string{"folder": cursorTraceFixtureURI(checkout)}
	writeCursorTraceWorkspace(t, user, "local", localMeta,
		[]string{"workspace-session", "duplicate-foreign", "global-conflict", "distinct-root"})
	writeCursorTraceWorkspace(t, user, "linked", map[string]string{"folder": cursorTraceFixtureURI(linked)},
		[]string{"distinct-root", "linked-session"})
	writeCursorTraceWorkspace(t, user, "foreign", map[string]string{"folder": cursorTraceFixtureURI(foreign)},
		[]string{"foreign-workspace", "duplicate-foreign"})
	writeCursorTraceWorkspace(t, user, "remote", map[string]string{"folder": "vscode-remote://ssh-remote+host/repo"},
		[]string{"remote-workspace"})
	writeCursorTraceWorkspace(t, user, "ambiguous", map[string]string{
		"folder": cursorTraceFixtureURI(checkout), "workspace": cursorTraceFixtureURI(filepath.Join(checkout, "a.code-workspace")),
	}, []string{"ambiguous-workspace"})
	writeCursorTraceWorkspace(t, user, "global-only", localMeta, nil)

	global := filepath.Join(user, "globalStorage")
	db := openCursorTraceFixture(t, global, true)
	writeCursorTraceIndex(t, db, cursorTraceGlobalIndex, []map[string]any{
		cursorTraceHeader(t, "global-session", "global-only", checkout),
		cursorTraceHeader(t, "linked-session", "linked", linked),
		cursorTraceHeader(t, "foreign-global", "foreign", foreign),
		cursorTraceHeader(t, "remote-global", "remote", ""),
		cursorTraceHeader(t, "orphan-global", "missing", checkout),
		cursorTraceHeader(t, "missing-membership", "", ""),
		cursorTraceHeader(t, "global-conflict", "foreign", foreign),
		cursorTraceHeader(t, "uri-conflict", "local", foreign),
		{
			"composerId": "remote-header", "createdAt": cursorTraceFixtureTime(t).UnixMilli(),
			"workspaceIdentifier": map[string]any{
				"id": "local", "uri": map[string]string{"scheme": "file", "external": "file://ssh-host" + checkout},
			},
		},
	})
	execTraceSQLiteFixture(t, db, "INSERT INTO ItemTable VALUES ('unrelated', 'synthetic-token')")
	insertCursorTraceFixtureTools(t, db)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	before := traceSQLiteFixtureFiles(t, global)
	local := filepath.Join(user, "workspaceStorage", "local")
	localBefore := traceSQLiteFixtureFiles(t, local)
	assertCursorTracePayloadQueries(t, scope, user, global)

	batch, err := importCursorTraceSessions(t.Context(), scope, user)
	if err != nil {
		t.Fatal(err)
	}
	wantSkipped := map[traceImportSkip]int{
		traceImportOwnershipMissing: 2, traceImportRepositoryMismatch: 2,
		traceImportOwnershipMalformed: 2, traceImportOwnershipConflict: 6,
	}
	if !reflect.DeepEqual(batch.Skipped, wantSkipped) {
		t.Fatalf("skip counts = %v, want %v", batch.Skipped, wantSkipped)
	}
	if len(batch.Episodes) != 3 {
		t.Fatalf("episodes = %d, want 3", len(batch.Episodes))
	}
	assertCursorTraceEpisode(t, batch.Episodes[0], "global-session", coordinator.TPTestPass)
	assertCursorTraceEpisode(t, batch.Episodes[1], "linked-session", coordinator.TPTestPass)
	assertCursorTraceEpisode(t, batch.Episodes[2], "workspace-session",
		coordinator.TPTestFail, coordinator.TPTestPass, coordinator.TPExplicitRevert)
	assertTraceSQLiteFixtureFiles(t, global, before)
	assertTraceSQLiteFixtureFiles(t, local, localBefore)
}

func assertCursorTracePayloadQueries(t *testing.T, scope traceImportScope, user, global string) {
	t.Helper()
	var queried []string
	err := withTraceSQLite(t.Context(), global, cursorTraceDB, func(ctx context.Context, query traceSQLiteQuery) error {
		_, err := readCursorTraceSessions(ctx, scope, user, func(sql string, args []any, scan func(*sqlite3.Stmt) error) error {
			if strings.Contains(sql, "FROM main.cursorDiskKV") {
				// Record attempted queries, even those returning no tool rows.
				start, end := args[0].(string), args[1].(string)
				if end != strings.TrimSuffix(start, ":")+";" {
					t.Fatalf("payload range = [%s, %s)", start, end)
				}
				queried = append(queried, start)
				return query(sql, args, func(row *sqlite3.Stmt) error {
					if !strings.HasPrefix(row.ColumnText(0), start) || strings.Contains(row.ColumnText(1), "non-tool-chat") {
						t.Fatal("payload query returned an unrelated row")
					}
					return scan(row)
				})
			}
			return query(sql, args, scan)
		})
		return err
	})
	want := []string{"bubbleId:global-session:", "bubbleId:linked-session:", "bubbleId:workspace-session:"}
	if err != nil || !reflect.DeepEqual(queried, want) {
		t.Fatalf("payload queries = %v, want %v, error = %v", queried, want, err)
	}
}

func insertCursorTraceFixtureTools(t *testing.T, db *sqlite3.Conn) {
	t.Helper()
	for _, session := range []string{
		"global-session", "linked-session", "foreign-workspace", "foreign-global", "orphan-global", "remote-workspace",
		"remote-global", "ambiguous-workspace", "global-conflict", "uri-conflict", "remote-header", "duplicate-foreign",
		"missing-membership", "unindexed", "distinct-root", "workspace-session-other",
	} {
		insertCursorTraceTool(t, db, session, "pass", "call-pass", "go test ./internal/private",
			"completed", `{"exitCode":0,"output":"secret@example.invalid"}`, 0)
	}
	for i, tool := range []struct{ bubble, id, command, status, result string }{
		{"z-fail", "call-fail", "pytest private_case.py", "completed", `{"exitCode":1,"output":"secret@example.invalid"}`},
		{"a-pass", "call-pass", "go test ./internal/private", "completed", `{"exitCode":0}`},
		{"restore", "call-restore", "git restore -- private_case.py", "completed", `{"exitCode":0}`},
		{"unfinished", "call-unfinished", "pytest", "started", `{"exitCode":0}`},
		{"text-result", "call-text", "pytest", "completed", `text says exitCode is 0`},
		{"ambiguous-result", "call-ambiguous", "pytest", "completed", `{"exitCode":1,"exitCode":0}`},
		{"duplicate-a", "call-duplicate", "pytest", "completed", `{"exitCode":1}`},
		{"duplicate-b", "call-duplicate", "pytest", "completed", `{"exitCode":0}`},
		{"compound", "call-compound", "pytest && true", "completed", `{"exitCode":0}`},
	} {
		insertCursorTraceTool(t, db, "workspace-session", tool.bubble, tool.id, tool.command, tool.status, tool.result, i)
	}
	// The key prefix matches but the suffix is outside the supported bubble ID shape.
	insertCursorTraceTool(t, db, "workspace-session", "bad:extra", "nested-key", "pytest", "completed", `{"exitCode":0}`, 10)
	execTraceSQLiteFixture(t, db, "INSERT INTO cursorDiskKV VALUES (?, ?)", "bubbleId:workspace-session:non-tool",
		`{"bubbleId":"non-tool","type":2,"text":"non-tool-chat"}`)
	execTraceSQLiteFixture(t, db, "INSERT INTO cursorDiskKV VALUES (?, ?)", "composerData:workspace-session",
		`{"type":2,"toolFormerData":{},"text":"non-tool-chat"}`)
}

func TestCursorTraceImportRejectsAmbiguousIndexWithoutToolReads(t *testing.T) {
	scope, checkout, user := traceImportFixtureScope(t)
	writeCursorTraceWorkspace(t, user, "local", map[string]string{"folder": cursorTraceFixtureURI(checkout)}, []string{"local-session"})
	global := filepath.Join(user, "globalStorage")
	db := openCursorTraceFixture(t, global, true)
	execTraceSQLiteFixture(t, db, "DROP TABLE ItemTable; CREATE TABLE ItemTable (key TEXT, value BLOB)")
	header := cursorTraceHeader(t, "local-session", "local", checkout)
	writeCursorTraceIndex(t, db, cursorTraceGlobalIndex, []map[string]any{header})
	writeCursorTraceIndex(t, db, cursorTraceGlobalIndex, []map[string]any{header})
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	err := withTraceSQLite(t.Context(), global, cursorTraceDB, func(ctx context.Context, query traceSQLiteQuery) error {
		_, err := readCursorTraceSessions(ctx, scope, user, func(sql string, args []any, scan func(*sqlite3.Stmt) error) error {
			if strings.Contains(sql, "FROM main.cursorDiskKV") {
				t.Fatal("queried tools with an ambiguous global index")
			}
			return query(sql, args, scan)
		})
		return err
	})
	if err != traceImportOwnershipConflict {
		t.Fatalf("error = %v, want %v", err, traceImportOwnershipConflict)
	}
}

func TestCursorTraceLocalFileRejectsRemoteAndAmbiguousURIs(t *testing.T) {
	local := filepath.Join(t.TempDir(), "with space")
	if got := cursorTraceLocalFile(cursorTraceFixtureURI(local)); got != local {
		t.Fatalf("local URI decoded as %q, want %q", got, local)
	}
	for _, raw := range []string{
		"vscode-remote://ssh-remote+host/repo", "file://host/repo", "file:////host/repo",
		"file:///%2fhost/repo", "file:///repo/../other", "file:///repo%00", "file:///repo?",
		"file:///repo#tag", "file:///repo%2", "file:/repo",
	} {
		if got := cursorTraceLocalFile(raw); got != "" {
			t.Errorf("URI %q admitted as %q", raw, got)
		}
	}
}

func assertCursorTraceEpisode(t *testing.T, episode traceJSONLEpisode, id string, kinds ...string) {
	t.Helper()
	assertTraceJSONLFixtureEpisode(t, traceJSONLBatch{Episodes: []traceJSONLEpisode{episode}}, id, kinds...)
	expected, err := projectTraceJSONLEpisode(id, cursorTraceFixtureTime(t),
		[]coordinator.EpisodeImportEvent{
			{CallID: "test", Kind: coordinator.EpisodeImportTestCall},
			{CallID: "test", Kind: coordinator.EpisodeImportSucceeded},
		})
	if err != nil || expected.SessionDigest != episode.SessionDigest {
		t.Fatal("episode does not use the digest of the admitted session ID")
	}
}

func openCursorTraceFixture(t *testing.T, dir string, global bool) *sqlite3.Conn {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	db := openTraceSQLiteFixture(t, dir, cursorTraceDB)
	execTraceSQLiteFixture(t, db, "CREATE TABLE ItemTable (key TEXT UNIQUE ON CONFLICT REPLACE, value BLOB)")
	if global {
		execTraceSQLiteFixture(t, db, "CREATE TABLE cursorDiskKV (key TEXT PRIMARY KEY, value BLOB)")
	}
	return db
}

func writeCursorTraceWorkspace(t *testing.T, user, id string, meta map[string]string, sessions []string) {
	t.Helper()
	path := filepath.Join(user, "workspaceStorage", id)
	writeTraceJSONLFixture(t, path, "workspace.json", marshalTraceFixture(t, meta))
	if sessions == nil {
		return
	}
	db := openCursorTraceFixture(t, path, false)
	headers := make([]map[string]any, 0, len(sessions))
	for _, session := range sessions {
		headers = append(headers, cursorTraceHeader(t, session, "", ""))
	}
	writeCursorTraceIndex(t, db, cursorTraceWorkspaceIndex, headers)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
}

func writeCursorTraceIndex(t *testing.T, db *sqlite3.Conn, key string, headers []map[string]any) {
	t.Helper()
	data := marshalTraceFixture(t, map[string]any{
		"allComposers": headers, "selectedComposerIds": []string{"unindexed"},
	})
	execTraceSQLiteFixture(t, db, "INSERT INTO ItemTable VALUES (?, CAST(? AS BLOB))", key, data)
}

func cursorTraceHeader(t *testing.T, id, workspace, folder string) map[string]any {
	t.Helper()
	header := map[string]any{
		"composerId": id, "createdAt": cursorTraceFixtureTime(t).UnixMilli(), "name": "synthetic-token",
	}
	if workspace != "" {
		identifier := map[string]any{"id": workspace}
		if folder != "" {
			identifier["uri"] = map[string]string{"external": cursorTraceFixtureURI(folder), "scheme": "file", "fsPath": folder}
		}
		header["workspaceIdentifier"] = identifier
	}
	return header
}

func cursorTraceFixtureURI(path string) string {
	path = filepath.ToSlash(path)
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	return (&url.URL{Scheme: "file", Path: path}).String()
}

func cursorTraceFixtureTime(t *testing.T) time.Time {
	t.Helper()
	when, err := time.Parse(time.RFC3339, traceJSONLFixtureTime)
	if err != nil {
		t.Fatal(err)
	}
	return when
}

func insertCursorTraceTool(t *testing.T, db *sqlite3.Conn, session, bubble, call, command, status, result string, index int) {
	t.Helper()
	row := marshalTraceFixture(t, map[string]any{
		"type": 2, "bubbleId": bubble, "createdAt": cursorTraceFixtureTime(t).Add(time.Duration(index) * time.Second),
		"text": "synthetic-token",
		"toolFormerData": map[string]any{
			"tool": 15, "name": "run_terminal_command_v2", "toolCallId": call, "status": status, "result": result,
			"params": marshalTraceFixture(t, map[string]string{"command": command, "cwd": "private_case.py"}),
		},
	})
	execTraceSQLiteFixture(t, db, "INSERT INTO cursorDiskKV VALUES (?, CAST(? AS BLOB))",
		fmt.Sprintf("bubbleId:%s:%s", session, bubble), row)
}
