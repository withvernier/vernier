package traceimport

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/ncruces/go-sqlite3"
)

func TestTraceSQLitePreservesSource(t *testing.T) {
	for _, mode := range []string{"delete", "wal"} {
		t.Run(mode, func(t *testing.T) {
			root := t.TempDir()
			writer := openTraceSQLiteFixture(t, root, "fixture.db")
			execTraceSQLiteFixture(t, writer, "PRAGMA journal_mode="+mode+
				"; CREATE TABLE fixture (id TEXT PRIMARY KEY, value TEXT); INSERT INTO fixture VALUES ('a', 'expected')")
			if err := writer.Close(); err != nil {
				t.Fatal(err)
			}
			before := traceSQLiteFixtureFiles(t, root)
			err := withTraceSQLite(t.Context(), root, "fixture.db", func(_ context.Context, query traceSQLiteQuery) error {
				if err := requireTraceSQLiteSchema(query, []traceSQLiteTable{
					{name: "fixture", primaryKey: "id", columns: map[string]string{"value": "TEXT"}},
				}); err != nil {
					return err
				}
				var values []string
				if err := query("SELECT value FROM fixture WHERE id=?", []any{"a"}, func(row *sqlite3.Stmt) error {
					values = append(values, row.ColumnText(0))
					return nil
				}); err != nil {
					return err
				}
				if !reflect.DeepEqual(values, []string{"expected"}) {
					t.Fatalf("values = %v", values)
				}
				err := query("DELETE FROM fixture", nil, func(*sqlite3.Stmt) error { return nil })
				if !errors.Is(err, traceImportSQLiteUnsupported) {
					t.Fatalf("write query returned %v", err)
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			assertTraceSQLiteFixtureFiles(t, root, before)
		})
	}
}

func TestTraceSQLiteRejectsSidecars(t *testing.T) {
	for _, mode := range []string{"delete", "wal", "orphan-wal", "orphan-shm", "symlink"} {
		t.Run(mode, func(t *testing.T) {
			root := t.TempDir()
			writer := openTraceSQLiteFixture(t, root, "fixture.db")
			execTraceSQLiteFixture(t, writer, "CREATE TABLE fixture (value TEXT)")
			switch mode {
			case "delete":
				execTraceSQLiteFixture(t, writer, "BEGIN IMMEDIATE; INSERT INTO fixture VALUES ('uncommitted')")
			case "wal":
				execTraceSQLiteFixture(t, writer, "PRAGMA journal_mode=WAL; INSERT INTO fixture VALUES ('active')")
			case "orphan-wal":
				writeTraceJSONLFixture(t, root, "fixture.db-wal", "unpaired WAL")
			case "orphan-shm":
				writeTraceJSONLFixture(t, root, "fixture.db-shm", "unpaired SHM")
			case "symlink":
				if err := os.Symlink("missing", filepath.Join(root, "fixture.db-wal")); err != nil {
					t.Fatal(err)
				}
			}
			before := traceSQLiteFixtureFiles(t, root)
			err := withTraceSQLite(t.Context(), root, "fixture.db", func(context.Context, traceSQLiteQuery) error {
				t.Fatal("snapshot opened with a sidecar")
				return nil
			})
			if !errors.Is(err, traceImportSQLiteSnapshot) {
				t.Fatalf("error = %v", err)
			}
			assertTraceSQLiteFixtureFiles(t, root, before)
		})
	}
}

func TestTraceSQLiteRejectsExclusiveWriter(t *testing.T) {
	root := t.TempDir()
	writer := openTraceSQLiteFixture(t, root, "fixture.db")
	execTraceSQLiteFixture(t, writer, "CREATE TABLE fixture (value TEXT); BEGIN EXCLUSIVE")
	before := traceSQLiteFixtureFiles(t, root)
	err := withTraceSQLite(t.Context(), root, "fixture.db", func(context.Context, traceSQLiteQuery) error {
		t.Fatal("snapshot opened during an exclusive transaction")
		return nil
	})
	if !errors.Is(err, traceImportSQLiteSnapshot) {
		t.Fatalf("error = %v", err)
	}
	assertTraceSQLiteFixtureFiles(t, root, before)
}

func TestTraceSQLiteInvalidatesSnapshotWhenWALAppears(t *testing.T) {
	root := t.TempDir()
	initial := openTraceSQLiteFixture(t, root, "fixture.db")
	execTraceSQLiteFixture(t, initial, "PRAGMA journal_mode=WAL; CREATE TABLE fixture (value TEXT)")
	if err := initial.Close(); err != nil {
		t.Fatal(err)
	}
	var before map[string]string
	err := withTraceSQLite(t.Context(), root, "fixture.db", func(_ context.Context, query traceSQLiteQuery) error {
		writer := openTraceSQLiteFixture(t, root, "fixture.db")
		execTraceSQLiteFixture(t, writer, "INSERT INTO fixture VALUES ('new')")
		before = traceSQLiteFixtureFiles(t, root)
		// Once the writer has opened a WAL, a successful metadata pass
		// cannot authorize any data from a later read of this snapshot.
		return query("SELECT value FROM fixture", nil, func(*sqlite3.Stmt) error {
			t.Fatal("saw data from a snapshot with a new WAL")
			return nil
		})
	})
	if !errors.Is(err, traceImportSQLiteSnapshot) || before == nil {
		t.Fatalf("error = %v, writer ran = %t", err, before != nil)
	}
	assertTraceSQLiteFixtureFiles(t, root, before)
}

func TestTraceSQLiteRejectsUnsupportedSchema(t *testing.T) {
	schema := []traceSQLiteTable{{name: "fixture", primaryKey: "id", columns: map[string]string{"value": "TEXT"}}}
	for _, ddl := range []string{
		"CREATE TABLE other (id TEXT, value TEXT)",
		"CREATE TABLE fixture (id TEXT PRIMARY KEY)",
		"CREATE TABLE fixture (id TEXT PRIMARY KEY, value BLOB)",
		"CREATE TABLE fixture (id TEXT, key TEXT, value TEXT, PRIMARY KEY (id, key))",
		"CREATE VIEW fixture AS SELECT 'a' AS id, 'b' AS value",
		"CREATE TABLE fixture (id TEXT PRIMARY KEY, value TEXT GENERATED ALWAYS AS (id))",
	} {
		t.Run(ddl, func(t *testing.T) {
			root := t.TempDir()
			writer := openTraceSQLiteFixture(t, root, "fixture.db")
			execTraceSQLiteFixture(t, writer, ddl)
			if err := writer.Close(); err != nil {
				t.Fatal(err)
			}
			before := traceSQLiteFixtureFiles(t, root)
			err := withTraceSQLite(t.Context(), root, "fixture.db", func(_ context.Context, query traceSQLiteQuery) error {
				return requireTraceSQLiteSchema(query, schema)
			})
			if !errors.Is(err, traceImportSQLiteUnsupported) {
				t.Fatalf("error = %v", err)
			}
			assertTraceSQLiteFixtureFiles(t, root, before)
		})
	}
}

func TestTraceSQLiteRejectsUnusableSourcesWithoutCreatingFiles(t *testing.T) {
	root := t.TempDir()
	writeTraceJSONLFixture(t, root, "not-a-db", "invalid"+string(make([]byte, 128)))
	file, err := os.Create(filepath.Join(root, "oversized.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := file.Truncate(maxTraceSQLiteFileBytes + 1); err != nil {
		file.Close()
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]traceImportSkip{
		"not-a-db": traceImportSQLiteUnsupported, "oversized.db": traceImportSQLiteSnapshot,
		"missing.db": traceImportSourceUnavailable,
	} {
		err := withTraceSQLite(t.Context(), root, name, func(_ context.Context, query traceSQLiteQuery) error {
			return query("SELECT name FROM main.sqlite_schema", nil, func(*sqlite3.Stmt) error {
				t.Fatal("read from an unusable source")
				return nil
			})
		})
		if !errors.Is(err, want) {
			t.Fatalf("%s error = %v, want %v", name, err, want)
		}
	}
	after, err := os.ReadDir(root)
	if err != nil || len(before) != len(after) {
		t.Fatalf("source files changed: %v", err)
	}
	for i, entry := range after {
		if entry.Name() != before[i].Name() {
			t.Fatalf("created %s", entry.Name())
		}
	}
}

func openTraceSQLiteFixture(t *testing.T, root, name string) *sqlite3.Conn {
	t.Helper()
	conn, err := sqlite3.OpenFlags(filepath.Join(root, name), sqlite3.OPEN_READWRITE|sqlite3.OPEN_CREATE)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return conn
}

func execTraceSQLiteFixture(t *testing.T, conn *sqlite3.Conn, sql string, args ...any) {
	t.Helper()
	if len(args) == 0 {
		if err := conn.Exec(sql); err != nil {
			t.Fatal(err)
		}
		return
	}
	stmt, _, err := conn.Prepare(sql)
	if err != nil {
		t.Fatal(err)
	}
	defer stmt.Close()
	if err := bindTraceSQLiteArgs(stmt, args); err != nil {
		t.Fatal(err)
	}
	if err := stmt.Exec(); err != nil {
		t.Fatal(err)
	}
}

func traceSQLiteFixtureFiles(t *testing.T, root string) map[string]string {
	t.Helper()
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	files := make(map[string]string, len(entries))
	for _, entry := range entries {
		path := filepath.Join(root, entry.Name())
		if entry.Type()&os.ModeSymlink != 0 {
			target, err := os.Readlink(path)
			if err != nil {
				t.Fatal(err)
			}
			files[entry.Name()] = "symlink:" + target
			continue
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		files[entry.Name()] = "file:" + string(raw)
	}
	return files
}

func assertTraceSQLiteFixtureFiles(t *testing.T, root string, before map[string]string) {
	t.Helper()
	if !reflect.DeepEqual(traceSQLiteFixtureFiles(t, root), before) {
		t.Fatal("source files or their bytes changed")
	}
}
