package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"vernier/internal/desk"
)

func TestDeskBackupCLICycle(t *testing.T) {
	t.Setenv("VRN_OV_HUB_REPO", "")
	dataDir, err := os.MkdirTemp("/tmp", "ctx-bkcli-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dataDir) })
	if err := os.Chmod(dataDir, 0700); err != nil {
		t.Fatal(err)
	}
	app, err := desk.Open(t.Context(), dataDir, "", "main")
	if err != nil {
		t.Fatalf("desk.Open failed: %v", err)
	}
	t.Cleanup(app.Close)

	backupsRoot := filepath.Join(t.TempDir(), "backups")

	// 1. vrn-desk backup create
	const secret = "CliSecretPass42"
	var createOut bytes.Buffer
	err = runBackup(t.Context(), []string{
		"create",
		"-data", dataDir,
		"-out", backupsRoot,
		"-dsn", "postgres://ctx_local:" + secret + "@localhost:5432/postgres",
	}, &createOut)
	if err != nil {
		t.Fatalf("backup create failed: %v", err)
	}
	if strings.Contains(createOut.String(), secret) {
		t.Fatalf("backup create output leaked secret: %s", createOut.String())
	}
	var created desk.BackupCreateResult
	if err := json.Unmarshal(createOut.Bytes(), &created); err != nil {
		t.Fatalf("invalid create JSON: %v\n%s", err, createOut.String())
	}
	if created.Dir == "" || created.Manifest.SchemaVersion != desk.SupportedSchemaVersion {
		t.Fatalf("unexpected create result: %+v", created)
	}

	// 2. vrn-desk backup verify
	var verifyOut bytes.Buffer
	if err := runBackup(t.Context(), []string{"verify", "-backup", created.Dir}, &verifyOut); err != nil {
		t.Fatalf("backup verify failed: %v", err)
	}
	var verified struct {
		Valid    bool                `json:"valid"`
		Manifest desk.BackupManifest `json:"manifest"`
	}
	if err := json.Unmarshal(verifyOut.Bytes(), &verified); err != nil || !verified.Valid {
		t.Fatalf("unexpected verify output: err=%v raw=%s", err, verifyOut.String())
	}

	// 3. vrn-desk backup restore --dry-run
	var restoreOut bytes.Buffer
	if err := runBackup(t.Context(), []string{"restore", "-backup", created.Dir, "-data", dataDir, "--dry-run"}, &restoreOut); err != nil {
		t.Fatalf("backup restore --dry-run failed: %v", err)
	}
	var restored desk.BackupRestoreResult
	if err := json.Unmarshal(restoreOut.Bytes(), &restored); err != nil || !restored.DryRun || !restored.Verified || restored.Restored {
		t.Fatalf("unexpected restore --dry-run output: err=%v res=%+v", err, restored)
	}

	// 4. Create second backup and run vrn-desk backup prune --keep 1
	time.Sleep(10 * time.Millisecond)
	var createOut2 bytes.Buffer
	if err := runBackup(t.Context(), []string{"create", "-data", dataDir, "-out", backupsRoot}, &createOut2); err != nil {
		t.Fatalf("second backup create failed: %v", err)
	}

	var pruneOut bytes.Buffer
	if err := runBackup(t.Context(), []string{"prune", "-dir", backupsRoot, "--keep", "1"}, &pruneOut); err != nil {
		t.Fatalf("backup prune failed: %v", err)
	}
	var pruned desk.BackupPruneResult
	if err := json.Unmarshal(pruneOut.Bytes(), &pruned); err != nil {
		t.Fatalf("invalid prune JSON: %v", err)
	}
	if len(pruned.Kept) != 1 || len(pruned.Removed) != 1 {
		t.Fatalf("expected 1 kept and 1 removed, got %+v", pruned)
	}

	// 5. Corrupt remaining backup and verify CLI rejects it.
	keptDir := filepath.Join(backupsRoot, pruned.Kept[0])
	dumpFile := filepath.Join(keptDir, desk.BackupDumpFile)
	if err := os.WriteFile(dumpFile, []byte("corrupted"), 0600); err != nil {
		t.Fatal(err)
	}
	var badVerify bytes.Buffer
	if err := runBackup(t.Context(), []string{"verify", keptDir}, &badVerify); err == nil {
		t.Fatal("expected CLI verify to fail on corrupted dump")
	}
	var badRestore bytes.Buffer
	if err := runBackup(t.Context(), []string{"restore", "-backup", keptDir, "-data", dataDir, "--dry-run"}, &badRestore); err == nil {
		t.Fatal("expected CLI restore --dry-run to fail on corrupted dump")
	}
}

func postBackupTestAction(t *testing.T, handler http.Handler, host, token, title string) {
	t.Helper()
	revReq := httptest.NewRequest(http.MethodGet, "http://"+host+"/api/revision", nil)
	revReq.Host = host
	revReq.Header.Set("Authorization", "Bearer "+token)
	revRec := httptest.NewRecorder()
	handler.ServeHTTP(revRec, revReq)
	if revRec.Code != http.StatusOK {
		t.Fatalf("GET /api/revision = %d: %s", revRec.Code, revRec.Body.String())
	}
	var rev int64
	if err := json.Unmarshal(revRec.Body.Bytes(), &rev); err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(map[string]any{
		"action": "receive",
		"rev":    rev,
		"title":  title,
		"body":   "CLI archive cycle body " + title,
	})
	req := httptest.NewRequest(http.MethodPost, "http://"+host+"/api/action", bytes.NewReader(body))
	req.Host = host
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/action = %d: %s", rec.Code, rec.Body.String())
	}
}

func readBackupTestState(t *testing.T, handler http.Handler, host, token string) string {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "http://"+host+"/api/state", nil)
	req.Host = host
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/state = %d: %s", rec.Code, rec.Body.String())
	}
	return rec.Body.String()
}

func TestDeskBackupCLIArchiveCycle(t *testing.T) {
	t.Setenv("VRN_OV_HUB_REPO", "")
	dataDir, err := os.MkdirTemp("/tmp", "ctx-bkar-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dataDir) })
	if err := os.Chmod(dataDir, 0700); err != nil {
		t.Fatal(err)
	}
	app, err := desk.Open(t.Context(), dataDir, "", "main")
	if err != nil {
		t.Fatalf("desk.Open failed: %v", err)
	}
	t.Cleanup(app.Close)

	const host = "127.0.0.1:8791"
	handler := app.Handler(host)
	token := app.OperatorToken()
	postBackupTestAction(t, handler, host, token, "ArchiveBaselineTask")

	archivePath := filepath.Join(t.TempDir(), "snapshot.vrnbak")
	const secret = "ArchiveCliSecret99"
	var createOut bytes.Buffer
	if err := runBackup(t.Context(), []string{
		"create", "-data", dataDir, "-file", archivePath,
		"-dsn", "postgres://ctx_local:" + secret + "@localhost:5432/postgres",
	}, &createOut); err != nil {
		t.Fatalf("backup create -file failed: %v", err)
	}
	if strings.Contains(createOut.String(), secret) {
		t.Fatalf("backup create -file leaked secret: %s", createOut.String())
	}
	var created desk.BackupCreateResult
	if err := json.Unmarshal(createOut.Bytes(), &created); err != nil {
		t.Fatalf("invalid create JSON: %v", err)
	}
	if created.File != archivePath || created.Manifest.SchemaVersion != desk.SupportedSchemaVersion {
		t.Fatalf("unexpected archive create result: %+v", created)
	}

	var verifyOut bytes.Buffer
	if err := runBackup(t.Context(), []string{"verify", "-file", archivePath}, &verifyOut); err != nil {
		t.Fatalf("backup verify -file failed: %v", err)
	}
	var verified struct {
		Valid    bool                `json:"valid"`
		Manifest desk.BackupManifest `json:"manifest"`
	}
	if err := json.Unmarshal(verifyOut.Bytes(), &verified); err != nil || !verified.Valid || verified.Manifest.SHA256 != created.Manifest.SHA256 {
		t.Fatalf("unexpected verify output: err=%v raw=%s", err, verifyOut.String())
	}
	verifyOut.Reset()
	if err := runBackup(t.Context(), []string{"verify", archivePath}, &verifyOut); err != nil {
		t.Fatalf("backup verify positional failed: %v", err)
	}

	var dryOut bytes.Buffer
	if err := runBackup(t.Context(), []string{"restore", "-file", archivePath, "-data", dataDir, "--dry-run"}, &dryOut); err != nil {
		t.Fatalf("backup restore -file --dry-run failed: %v", err)
	}
	var dryRes desk.BackupRestoreResult
	if err := json.Unmarshal(dryOut.Bytes(), &dryRes); err != nil || !dryRes.DryRun || !dryRes.Verified || dryRes.Restored {
		t.Fatalf("unexpected dry-run result: err=%v res=%+v", err, dryRes)
	}

	postBackupTestAction(t, handler, host, token, "AfterArchiveTask")
	if !strings.Contains(readBackupTestState(t, handler, host, token), "AfterArchiveTask") {
		t.Fatal("expected AfterArchiveTask before restore")
	}

	var restoreOut bytes.Buffer
	if err := runBackup(t.Context(), []string{"restore", "-file", archivePath, "-data", dataDir}, &restoreOut); err != nil {
		t.Fatalf("backup restore -file failed: %v", err)
	}
	var restored desk.BackupRestoreResult
	if err := json.Unmarshal(restoreOut.Bytes(), &restored); err != nil || !restored.Restored || !restored.Verified {
		t.Fatalf("unexpected restore result: err=%v res=%+v", err, restored)
	}
	afterState := readBackupTestState(t, handler, host, token)
	if !strings.Contains(afterState, "ArchiveBaselineTask") || strings.Contains(afterState, "AfterArchiveTask") {
		t.Fatalf("unexpected state after archive restore")
	}

	assertCLIRejectsCorruptArchive(t, archivePath, dataDir)
}

func assertCLIRejectsCorruptArchive(t *testing.T, archivePath, dataDir string) {
	t.Helper()
	corruptPath := filepath.Join(t.TempDir(), "corrupt.vrnbak")
	raw, err := os.ReadFile(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	raw[len(raw)-1] ^= 0xff
	if err := os.WriteFile(corruptPath, raw, 0600); err != nil {
		t.Fatal(err)
	}
	var badOut bytes.Buffer
	if err := runBackup(t.Context(), []string{"verify", "-file", corruptPath}, &badOut); err == nil {
		t.Fatal("expected verify -file to reject corrupted archive")
	}
	if err := runBackup(t.Context(), []string{"restore", "-file", corruptPath, "-data", dataDir, "--dry-run"}, &badOut); err == nil {
		t.Fatal("expected restore -file --dry-run to reject corrupted archive")
	}
}
