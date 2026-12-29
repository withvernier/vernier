package traceimport

import (
	"context"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ncruces/go-sqlite3"

	"vernier/plugins/trace-import/internal/coordinator"
)

func TestOpenCodeTraceImportQueriesOnlyAdmittedSession(t *testing.T) {
	scope, checkout, workspace := traceImportFixtureScope(t)
	foreign := filepath.Join(workspace, "foreign")
	traceImportGit(t, workspace, "init", "--template=", foreign)
	root := t.TempDir()
	db := openOpenCodeTraceFixture(t, root)
	for id, path := range map[string]string{"local": checkout, "foreign": foreign, "global": checkout} {
		execTraceSQLiteFixture(t, db, "INSERT INTO project VALUES (?, ?)", id, path)
	}
	for _, row := range []struct{ id, project, directory string }{
		{"matched-session", "local", checkout},
		{"outside", "foreign", foreign},
		{"conflicting-project", "foreign", checkout},
		{"conflicting-session", "local", foreign},
		{"missing-project", "unmapped", checkout},
		{"reserved-global", "global", checkout},
		{"invalid-session-path", "local", "relative/path"},
		{"too-long-session-path", "local", "/" + strings.Repeat("x", maxTraceImportOwnerPath)},
	} {
		insertOpenCodeTraceSession(t, db, row.id, row.project, row.directory)
	}
	const bashTool = `{"type":"tool","tool":"bash","callID":"%s","state":{"status":"%s","input":{"command":"%s"},"metadata":{"exit":%s,"output":"secret@example.invalid"},"output":"synthetic-token"}}`
	for i, tool := range []struct{ id, status, command, exit string }{
		{"call-failed", "completed", "pytest private_case.py", "1"},
		{"call-passed", "completed", "go test ./internal/private", "0"},
		{"call-restore", "completed", "git restore -- private_case.py", "0"},
		{"call-timeout", "completed", "pytest", "null"},
		{"call-denied", "error", "pytest", "1"},
		{"call-ambiguous", "completed", "go test ./...", "1"},
		{"call-compound", "completed", "go test ./... && git status", "0"},
		{"call-duplicate", "completed", "pytest", "0"},
		{"call-duplicate", "completed", "pytest", "1"},
	} {
		insertOpenCodeTracePart(t, db, "matched-session", "matched-session", i, bashTool,
			tool.id, tool.status, tool.command, tool.exit)
	}
	insertOpenCodeTracePart(t, db, "matched-session", "matched-session", 10, `{"type":"text","text":"synthetic-token"}`)
	insertOpenCodeTracePart(t, db, "matched-session", "matched-session", 11, `{"type":"tool","type":"tool"}`)
	insertOpenCodeTracePart(t, db, "matched-session", "outside", 12, bashTool, "foreign-message", "completed", "pytest", "0")
	for i, id := range []string{"outside", "conflicting-project", "conflicting-session", "missing-project",
		"reserved-global", "invalid-session-path", "too-long-session-path"} {
		insertOpenCodeTracePart(t, db, id, id, i+13, bashTool, "unadmitted", "completed", "pytest", "0")
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	before := traceSQLiteFixtureFiles(t, root)
	assertOpenCodeTraceAdmission(t, scope, root)
	batch, err := importOpenCodeTraceSessions(t.Context(), scope, root)
	if err != nil {
		t.Fatal(err)
	}
	assertTraceJSONLFixtureEpisode(t, batch, "matched-session", coordinator.TPTestFail, coordinator.TPTestPass, coordinator.TPExplicitRevert)
	wantSkipped := map[traceImportSkip]int{
		traceImportRepositoryMismatch: 1, traceImportOwnershipConflict: 2, traceImportOwnershipMissing: 2,
		traceImportOwnershipMalformed: 1, traceImportOwnershipOversized: 1,
	}
	if !reflect.DeepEqual(batch.Skipped, wantSkipped) {
		t.Fatalf("skip counts = %v, want %v", batch.Skipped, wantSkipped)
	}
	assertTraceSQLiteFixtureFiles(t, root, before)
}

func assertOpenCodeTraceAdmission(t *testing.T, scope traceImportScope, root string) {
	t.Helper()
	var queried []string
	err := withTraceSQLite(t.Context(), root, "opencode.db", func(ctx context.Context, query traceSQLiteQuery) error {
		_, err := readOpenCodeTraceSessions(ctx, scope, func(sql string, args []any, scan func(*sqlite3.Stmt) error) error {
			// Count attempted payload reads, even if they return zero rows.
			if strings.Contains(sql, "main.part") {
				queried = append(queried, args[0].(string))
			}
			return query(sql, args, scan)
		})
		return err
	})
	if err != nil || !reflect.DeepEqual(queried, []string{"matched-session"}) {
		t.Fatalf("payload query sessions = %v, error = %v", queried, err)
	}
}

func openOpenCodeTraceFixture(t *testing.T, root string) *sqlite3.Conn {
	t.Helper()
	db := openTraceSQLiteFixture(t, root, "opencode.db")
	execTraceSQLiteFixture(t, db, `
		PRAGMA journal_mode=WAL;
		CREATE TABLE project (id TEXT PRIMARY KEY, worktree TEXT NOT NULL);
		CREATE TABLE session (id TEXT PRIMARY KEY, project_id TEXT NOT NULL, directory TEXT NOT NULL, time_created INTEGER NOT NULL);
		CREATE TABLE message (id TEXT PRIMARY KEY, session_id TEXT NOT NULL);
		CREATE TABLE part (id TEXT PRIMARY KEY, message_id TEXT NOT NULL, session_id TEXT NOT NULL, time_created INTEGER NOT NULL, data TEXT NOT NULL);
		CREATE INDEX part_session_idx ON part (session_id);
	`)
	return db
}

func insertOpenCodeTraceSession(t *testing.T, db *sqlite3.Conn, id, project, directory string) {
	t.Helper()
	when, err := time.Parse(time.RFC3339, traceJSONLFixtureTime)
	if err != nil {
		t.Fatal(err)
	}
	execTraceSQLiteFixture(t, db, "INSERT INTO session VALUES (?, ?, ?, ?)", id, project, directory, when.UnixMilli())
	execTraceSQLiteFixture(t, db, "INSERT INTO message VALUES (?, ?)", "msg-"+id, id)
}

func insertOpenCodeTracePart(t *testing.T, db *sqlite3.Conn, session, messageSession string, ordinal int, data string, fields ...any) {
	t.Helper()
	execTraceSQLiteFixture(t, db, "INSERT INTO part VALUES (printf('part-%d', ?), ?, ?, ?, ?)",
		ordinal, "msg-"+messageSession, session, ordinal, fmt.Sprintf(data, fields...))
}
