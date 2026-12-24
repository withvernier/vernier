package desk

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"vernier/internal/desk/pgops"
)

func TestSanitizeDSN(t *testing.T) {
	cases := []struct {
		name      string
		input     string
		forbidden []string
		wantSub   []string
	}{
		{
			name:      "postgres URI with password and secret query params",
			input:     "postgres://alice:SuperSecret123@db.local:5432/ctx?sslmode=disable&token=tok999&password=qp",
			forbidden: []string{"SuperSecret123", "tok999", "qp"},
			wantSub:   []string{"postgres://alice:***@db.local:5432/ctx", "sslmode=disable", "token=***", "password=***"},
		},
		{
			name:      "postgresql URI with encoded password",
			input:     "postgresql://ctx_local:p%40ssw0rd@127.0.0.1:5432/postgres",
			forbidden: []string{"p%40ssw0rd", "ssw0rd"},
			wantSub:   []string{"postgresql://ctx_local:***@127.0.0.1:5432/postgres"},
		},
		{
			name:      "URI without password unchanged",
			input:     "postgres://ctx_local@127.0.0.1:5432/postgres?sslmode=disable",
			forbidden: nil,
			wantSub:   []string{"postgres://ctx_local@127.0.0.1:5432/postgres?sslmode=disable"},
		},
		{
			name:      "libpq key value unquoted password",
			input:     "host=127.0.0.1 port=5432 user=ctx_local password=mysecret dbname=postgres",
			forbidden: []string{"mysecret"},
			wantSub:   []string{"host=127.0.0.1", "password=***", "dbname=postgres"},
		},
		{
			name:      "libpq key value quoted password and token",
			input:     "host=/tmp/pg user=ctx_local password='my secret pass' token=\"tok-abc-123\"",
			forbidden: []string{"my secret pass", "tok-abc-123"},
			wantSub:   []string{"password=***", "token=***"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := SanitizeDSN(tc.input)
			for _, bad := range tc.forbidden {
				if strings.Contains(got, bad) {
					t.Errorf("SanitizeDSN(%q) leaked %q in %q", tc.input, bad, got)
				}
			}
			for _, want := range tc.wantSub {
				if !strings.Contains(got, want) {
					t.Errorf("SanitizeDSN(%q) = %q, missing %q", tc.input, got, want)
				}
			}
		})
	}
}

func TestBackupLifecycleOnLocalPG17(t *testing.T) {
	requireDeskPostgres(t)
	t.Setenv("VRN_OV_HUB_REPO", "")
	dataDir, err := os.MkdirTemp("/tmp", "ctx-bk-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dataDir) })
	if err := os.Chmod(dataDir, 0700); err != nil {
		t.Fatal(err)
	}
	app, err := Open(t.Context(), dataDir, "", "main")
	if err != nil {
		t.Fatalf("Open local PG17 failed: %v", err)
	}
	t.Cleanup(app.Close)

	backupsRoot := filepath.Join(t.TempDir(), "backups")

	// 1. Create backup with a DSN containing secrets; verify secret sanitization.
	const secretPass = "TopSecretPass99"
	const secretTok = "SecretTok88"
	b1, err := BackupCreate(t.Context(), BackupCreateOptions{
		DataDir: dataDir,
		OutDir:  backupsRoot,
		DSN:     "postgres://ctx_local:" + secretPass + "@127.0.0.1:5432/postgres?token=" + secretTok,
	})
	if err != nil {
		t.Fatalf("BackupCreate 1 failed: %v", err)
	}
	if b1.Manifest.SchemaVersion != SupportedSchemaVersion || b1.Manifest.SizeBytes <= 0 {
		t.Fatalf("unexpected manifest: %+v", b1.Manifest)
	}
	manifestRaw, err := os.ReadFile(filepath.Join(b1.Dir, BackupManifestFile))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(manifestRaw), secretPass) || strings.Contains(string(manifestRaw), secretTok) {
		t.Fatalf("manifest leaked secret DSN credentials: %s", manifestRaw)
	}

	// 2. Verify succeeds.
	verified, err := BackupVerify(t.Context(), b1.Dir)
	if err != nil {
		t.Fatalf("BackupVerify failed: %v", err)
	}
	if verified.SHA256 != b1.Manifest.SHA256 {
		t.Fatalf("SHA mismatch: %s != %s", verified.SHA256, b1.Manifest.SHA256)
	}

	// 3. Dry-run restore succeeds without changing DB.
	var taskCountBefore int
	if err := app.db.QueryRow(t.Context(), "select count(*) from task").Scan(&taskCountBefore); err != nil {
		t.Fatal(err)
	}
	dryRes, err := BackupRestore(t.Context(), BackupRestoreOptions{
		BackupDir: b1.Dir,
		DataDir:   dataDir,
		DryRun:    true,
	})
	if err != nil {
		t.Fatalf("BackupRestore --dry-run failed: %v", err)
	}
	if !dryRes.DryRun || !dryRes.Verified || dryRes.Restored {
		t.Fatalf("unexpected dry-run result: %+v", dryRes)
	}

	// 4. Mutate DB, then run real restore and verify original task count is restored.
	if _, err := app.db.Exec(t.Context(), `insert into task(id,kind,title,owner_id) values(gen_random_uuid(),'work','Temporary task','local')`); err != nil {
		t.Fatal(err)
	}
	var taskCountMutated int
	if err := app.db.QueryRow(t.Context(), "select count(*) from task").Scan(&taskCountMutated); err != nil {
		t.Fatal(err)
	}
	if taskCountMutated != taskCountBefore+1 {
		t.Fatalf("expected mutated task count %d, got %d", taskCountBefore+1, taskCountMutated)
	}
	restoreRes, err := BackupRestore(t.Context(), BackupRestoreOptions{
		BackupDir: b1.Dir,
		DataDir:   dataDir,
		DryRun:    false,
	})
	if err != nil {
		t.Fatalf("BackupRestore real failed: %v", err)
	}
	if !restoreRes.Restored || !restoreRes.Verified || restoreRes.SchemaVersion != SupportedSchemaVersion {
		t.Fatalf("unexpected real restore result: %+v", restoreRes)
	}
	if app.hasTrgm {
		var valid bool
		if err := app.db.QueryRow(t.Context(), "select indisvalid from pg_index where indexrelid='ctx_next.idx_search_chunks_trgm'::regclass").Scan(&valid); err != nil || !valid {
			t.Fatalf("trigram index missing: %v", err)
		}
	}
	var taskCountAfter int
	if err := app.db.QueryRow(t.Context(), "select count(*) from task").Scan(&taskCountAfter); err != nil {
		t.Fatal(err)
	}
	if taskCountAfter != taskCountBefore {
		t.Fatalf("expected task count restored to %d, got %d", taskCountBefore, taskCountAfter)
	}

	// 5. Corrupt a byte in a copied backup -> verify and restore must fail.
	assertBackupIntegrityAndPruning(t, b1, dataDir, backupsRoot)
}

func assertBackupIntegrityAndPruning(t *testing.T, b1 BackupCreateResult, dataDir string, backupsRoot string) {
	t.Helper()
	corruptDir := filepath.Join(t.TempDir(), "corrupt-sha")
	copyDirFiles(t, b1.Dir, corruptDir)
	dumpPath := filepath.Join(corruptDir, b1.Manifest.DumpFile)
	dumpBytes, err := os.ReadFile(dumpPath)
	if err != nil {
		t.Fatal(err)
	}
	dumpBytes[0] ^= 0xff
	if err := os.WriteFile(dumpPath, dumpBytes, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := BackupVerify(t.Context(), corruptDir); err == nil || !strings.Contains(err.Error(), "SHA-256") {
		t.Fatalf("expected SHA-256 mismatch error, got %v", err)
	}
	if _, err := BackupRestore(t.Context(), BackupRestoreOptions{BackupDir: corruptDir, DataDir: dataDir, DryRun: true}); err == nil {
		t.Fatal("expected restore --dry-run to reject corrupted dump")
	}

	// 6. Incompatible schema_version in manifest -> verify and restore must fail.
	badSchemaDir := filepath.Join(t.TempDir(), "bad-schema")
	copyDirFiles(t, b1.Dir, badSchemaDir)
	badManifest := b1.Manifest
	badManifest.SchemaVersion = 99
	badRaw, _ := json.MarshalIndent(badManifest, "", "  ")
	if err := os.WriteFile(filepath.Join(badSchemaDir, BackupManifestFile), badRaw, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := BackupVerify(t.Context(), badSchemaDir); err == nil || !strings.Contains(err.Error(), "schema_version") {
		t.Fatalf("expected schema_version error, got %v", err)
	}
	if _, err := BackupRestore(t.Context(), BackupRestoreOptions{BackupDir: badSchemaDir, DataDir: dataDir, DryRun: true}); err == nil {
		t.Fatal("expected restore to reject incompatible schema_version")
	}

	// 7. Create a second backup + unrelated files, then prune --keep 1.
	time.Sleep(10 * time.Millisecond)
	b2, err := BackupCreate(t.Context(), BackupCreateOptions{
		DataDir: dataDir,
		OutDir:  backupsRoot,
	})
	if err != nil {
		t.Fatalf("BackupCreate 2 failed: %v", err)
	}
	unrelatedFile := filepath.Join(backupsRoot, "notes.txt")
	unrelatedDir := filepath.Join(backupsRoot, "keep-me")
	if err := os.WriteFile(unrelatedFile, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(unrelatedDir, 0700); err != nil {
		t.Fatal(err)
	}

	if _, err := BackupPrune(t.Context(), backupsRoot, 0); err == nil {
		t.Fatal("expected BackupPrune with keep=0 to fail")
	}
	pruneRes, err := BackupPrune(t.Context(), backupsRoot, 1)
	if err != nil {
		t.Fatalf("BackupPrune failed: %v", err)
	}
	if len(pruneRes.Kept) != 1 || pruneRes.Kept[0] != filepath.Base(b2.Dir) {
		t.Fatalf("expected newest backup %s kept, got %+v", filepath.Base(b2.Dir), pruneRes.Kept)
	}
	if len(pruneRes.Removed) != 1 || pruneRes.Removed[0] != filepath.Base(b1.Dir) {
		t.Fatalf("expected older backup %s removed, got %+v", filepath.Base(b1.Dir), pruneRes.Removed)
	}
	if _, err := os.Stat(b1.Dir); !os.IsNotExist(err) {
		t.Fatalf("expected old backup dir removed: %v", err)
	}
	if _, err := os.Stat(b2.Dir); err != nil {
		t.Fatalf("expected newest backup dir retained: %v", err)
	}
	if _, err := os.Stat(unrelatedFile); err != nil {
		t.Fatalf("prune deleted unrelated file: %v", err)
	}
	if _, err := os.Stat(unrelatedDir); err != nil {
		t.Fatalf("prune deleted unrelated directory: %v", err)
	}
}

func copyDirFiles(t *testing.T, src, dst string) {
	t.Helper()
	if err := os.MkdirAll(dst, 0700); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(src)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		data, err := os.ReadFile(filepath.Join(src, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dst, e.Name()), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestRestoreWithoutTrigrams(t *testing.T) {
	dump := "\nCREATE SCHEMA ctx_next;\nCOPY ctx_next.task FROM stdin;\nctx_next.gin_trgm_ops\n\\.\n"
	var script bytes.Buffer
	pgops.WriteSchemaDump(&script, []byte(dump), createTrgmExtensionSQL)
	if script.String() != dump {
		t.Fatal("unexpected dependency in plain dump")
	}
}

func TestRestoreRollback(t *testing.T) {
	requireDeskPostgres(t)
	t.Setenv("VRN_OV_HUB_REPO", "")
	dir, err := os.MkdirTemp("/tmp", "ctx-bk-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	app, err := Open(t.Context(), dir, "", "main")
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	if _, err = app.db.Exec(t.Context(), "drop extension if exists pg_trgm cascade"); err != nil {
		t.Fatal(err)
	}
	backup, err := BackupCreate(t.Context(), BackupCreateOptions{DataDir: dir, OutDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = BackupRestore(t.Context(), BackupRestoreOptions{BackupDir: backup.Dir, DataDir: dir}); err != nil {
		t.Fatal(err)
	}
	if _, err = app.db.Exec(t.Context(), "create table ctx_next.after_backup(id int)"); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(backup.Dir, backup.Manifest.DumpFile)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	data = append(data, []byte("\nSELECT 1/0;\n")...)
	if err = os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	m := backup.Manifest
	data, err = os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	m.SHA256, m.SizeBytes = fmt.Sprintf("%x", sha256.Sum256(data)), int64(len(data))
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(backup.Dir, BackupManifestFile), raw, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = BackupRestore(t.Context(), BackupRestoreOptions{BackupDir: backup.Dir, DataDir: dir}); err == nil || !strings.Contains(err.Error(), "division by zero") {
		t.Fatalf("expected SQL failure, got %v", err)
	}
	if _, err = app.db.Exec(t.Context(), "select * from ctx_next.after_backup"); err != nil {
		t.Fatal(err)
	}
}

func TestBackupRestoreAnalyzePopulatesStats(t *testing.T) {
	requireDeskPostgres(t)
	t.Setenv("VRN_OV_HUB_REPO", "")
	dataDir, err := os.MkdirTemp("/tmp", "ctx-bk-an-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dataDir) })
	if err := os.Chmod(dataDir, 0700); err != nil {
		t.Fatal(err)
	}
	app, err := Open(t.Context(), dataDir, "", "main")
	if err != nil {
		t.Fatalf("Open local PG17 failed: %v", err)
	}
	t.Cleanup(app.Close)

	var maxLocks string
	if err := app.db.QueryRow(t.Context(), "SHOW max_locks_per_transaction").Scan(&maxLocks); err != nil {
		t.Fatalf("SHOW max_locks_per_transaction failed: %v", err)
	}
	if maxLocks != "256" {
		t.Fatalf("expected max_locks_per_transaction=256, got %q", maxLocks)
	}

	if _, err := app.db.Exec(t.Context(), `insert into task(id,kind,title,owner_id) values(gen_random_uuid(),'work','Analyze seed','local')`); err != nil {
		t.Fatal(err)
	}
	backup, err := BackupCreate(t.Context(), BackupCreateOptions{
		DataDir: dataDir,
		OutDir:  t.TempDir(),
	})
	if err != nil {
		t.Fatalf("BackupCreate failed: %v", err)
	}

	// Reset table analyze timestamps and verify dry-run does not execute ANALYZE.
	if _, err := app.db.Exec(t.Context(), "SELECT pg_stat_reset()"); err != nil {
		t.Fatalf("pg_stat_reset failed: %v", err)
	}
	if _, err := BackupRestore(t.Context(), BackupRestoreOptions{
		BackupDir: backup.Dir,
		DataDir:   dataDir,
		DryRun:    true,
	}); err != nil {
		t.Fatalf("BackupRestore dry-run failed: %v", err)
	}
	if _, err := app.db.Exec(t.Context(), "SELECT pg_stat_clear_snapshot()"); err != nil {
		t.Fatalf("pg_stat_clear_snapshot failed: %v", err)
	}
	var dryAnalyzed int
	if err := app.db.QueryRow(t.Context(), "SELECT count(*) FROM pg_stat_user_tables WHERE schemaname = 'ctx_next' AND last_analyze IS NOT NULL").Scan(&dryAnalyzed); err != nil {
		t.Fatalf("check dry-run analyze stats failed: %v", err)
	}
	if dryAnalyzed != 0 {
		t.Fatalf("expected dry-run not to run ANALYZE, got %d analyzed tables", dryAnalyzed)
	}

	// Real restore must automatically run ANALYZE and populate pg_stats for ctx_next.
	if _, err := BackupRestore(t.Context(), BackupRestoreOptions{
		BackupDir: backup.Dir,
		DataDir:   dataDir,
		DryRun:    false,
	}); err != nil {
		t.Fatalf("BackupRestore real failed: %v", err)
	}
	var statsCount int
	if err := app.db.QueryRow(t.Context(), "SELECT count(*) FROM pg_stats WHERE schemaname = 'ctx_next' AND tablename = 'task'").Scan(&statsCount); err != nil {
		t.Fatalf("query pg_stats failed: %v", err)
	}
	if statsCount == 0 {
		t.Fatal("expected pg_stats for ctx_next.task to be populated after restore ANALYZE")
	}
	if _, err := app.db.Exec(t.Context(), "SELECT pg_stat_clear_snapshot()"); err != nil {
		t.Fatalf("pg_stat_clear_snapshot failed: %v", err)
	}
	var analyzedTables int
	if err := app.db.QueryRow(t.Context(), "SELECT count(*) FROM pg_stat_user_tables WHERE schemaname = 'ctx_next' AND last_analyze IS NOT NULL").Scan(&analyzedTables); err != nil {
		t.Fatalf("query pg_stat_user_tables failed: %v", err)
	}
	if analyzedTables == 0 {
		t.Fatal("expected last_analyze to be populated in pg_stat_user_tables for ctx_next after restore")
	}
}
