package desk

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"vernier/internal/desk/pgops"
)

func buildMultipartBackupRequest(t *testing.T, urlPath string, archiveBytes []byte, extraFields map[string]string) (*http.Request, string) {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	part, err := mw.CreateFormFile("file", "snapshot.vrnbak")
	if err != nil {
		t.Fatalf("CreateFormFile: %v", err)
	}
	if _, err := part.Write(archiveBytes); err != nil {
		t.Fatalf("write part: %v", err)
	}
	for k, v := range extraFields {
		if err := mw.WriteField(k, v); err != nil {
			t.Fatalf("WriteField(%s): %v", k, err)
		}
	}
	if err := mw.Close(); err != nil {
		t.Fatalf("multipart close: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, origin+urlPath, &body)
	req.Host = testHost
	return req, mw.FormDataContentType()
}

func repackArchiveWithProject(t *testing.T, srcArchive []byte, project string) []byte {
	t.Helper()
	tmpPath := filepath.Join(t.TempDir(), "src.vrnbak")
	if err := os.WriteFile(tmpPath, srcArchive, 0600); err != nil {
		t.Fatal(err)
	}
	manifest, dumpSQL, err := pgops.ExtractVerifiedArchiveDump(t.Context(), tmpPath)
	if err != nil {
		t.Fatalf("ExtractVerifiedArchiveDump: %v", err)
	}
	sum := sha256.Sum256(dumpSQL)
	manifest.Project = project
	manifest.SHA256 = hex.EncodeToString(sum[:])
	manifest.SizeBytes = int64(len(dumpSQL))
	manifestRaw, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	gz := gzip.NewWriter(&out)
	tw := tar.NewWriter(gz)
	now := time.Now().UTC()
	for _, entry := range []struct {
		name string
		data []byte
	}{
		{name: BackupManifestFile, data: manifestRaw},
		{name: manifest.DumpFile, data: dumpSQL},
	} {
		if err := tw.WriteHeader(&tar.Header{
			Name:     entry.name,
			Mode:     0600,
			Size:     int64(len(entry.data)),
			ModTime:  now,
			Typeflag: tar.TypeReg,
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(entry.data); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func TestBackupAPIExportVerifyAndACL(t *testing.T) {
	dir, repo := newTempDeskDir(t, "ctx-bkapi-"), initTestGitRepo(t)
	app := identityProject(t, dir, repo)
	defer app.Close()
	handler := app.Handler(testHost)

	// Agent, connector, and unknown must receive 403 on all backup routes.
	for _, ep := range []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/backup/export"},
		{http.MethodPost, "/api/backup/verify"},
		{http.MethodPost, "/api/backup/restore"},
	} {
		agentReq := httptest.NewRequest(ep.method, origin+ep.path, nil)
		agentReq.Host = testHost
		agentReq.Header.Set("X-VRN-Desk", "1")
		agentReq.Header.Set("X-VRN-Actor", "agent")
		agentReq.Header.Set("Origin", origin)
		agentRec := httptest.NewRecorder()
		handler.ServeHTTP(agentRec, agentReq)
		if agentRec.Code != http.StatusForbidden {
			t.Fatalf("agent %s %s = %d, want 403", ep.method, ep.path, agentRec.Code)
		}

		connReq := httptest.NewRequest(ep.method, origin+ep.path, nil)
		connReq.Host = testHost
		connReq.Header.Set("Authorization", "Bearer "+app.ConnectorToken())
		connRec := httptest.NewRecorder()
		handler.ServeHTTP(connRec, connReq)
		if connRec.Code != http.StatusForbidden {
			t.Fatalf("connector %s %s = %d, want 403", ep.method, ep.path, connRec.Code)
		}
	}

	// 1. Operator GET /api/backup/export produces a valid .vrnbak archive.
	exportReq := httptest.NewRequest(http.MethodGet, origin+"/api/backup/export", nil)
	exportReq.Host = testHost
	exportReq.Header.Set("Authorization", "Bearer "+app.OperatorToken())
	exportRec := httptest.NewRecorder()
	handler.ServeHTTP(exportRec, exportReq)
	if exportRec.Code != http.StatusOK {
		t.Fatalf("GET /api/backup/export = %d: %s", exportRec.Code, exportRec.Body.String())
	}
	if ct := exportRec.Header().Get("Content-Type"); ct != "application/gzip" {
		t.Fatalf("Content-Type = %q, want application/gzip", ct)
	}
	cd := exportRec.Header().Get("Content-Disposition")
	if !strings.Contains(cd, "attachment;") || !strings.Contains(cd, ".vrnbak") {
		t.Fatalf("unexpected Content-Disposition: %q", cd)
	}
	exportSHA := exportRec.Header().Get("X-Vernier-Backup-SHA256")
	exportProject := exportRec.Header().Get("X-Vernier-Backup-Project")
	if exportSHA == "" || exportProject != app.project {
		t.Fatalf("unexpected backup headers: sha=%q project=%q wantProject=%q", exportSHA, exportProject, app.project)
	}

	archiveBytes := exportRec.Body.Bytes()
	savedPath := filepath.Join(t.TempDir(), "exported.vrnbak")
	if err := os.WriteFile(savedPath, archiveBytes, 0600); err != nil {
		t.Fatal(err)
	}
	verifiedManifest, err := BackupVerify(t.Context(), savedPath)
	if err != nil {
		t.Fatalf("BackupVerify exported archive: %v", err)
	}
	if verifiedManifest.SHA256 != exportSHA {
		t.Fatalf("header SHA %s != manifest SHA %s", exportSHA, verifiedManifest.SHA256)
	}

	// 2. POST /api/backup/verify with multipart and raw body.
	mpReq, mpCT := buildMultipartBackupRequest(t, "/api/backup/verify", archiveBytes, nil)
	mpReq.Header.Set("Authorization", "Bearer "+app.OperatorToken())
	mpReq.Header.Set("Content-Type", mpCT)
	mpRec := httptest.NewRecorder()
	handler.ServeHTTP(mpRec, mpReq)
	if mpRec.Code != http.StatusOK {
		t.Fatalf("POST /api/backup/verify (multipart) = %d: %s", mpRec.Code, mpRec.Body.String())
	}
	var verifyResp backupVerifyResponse
	if err := json.Unmarshal(mpRec.Body.Bytes(), &verifyResp); err != nil {
		t.Fatalf("unmarshal verify response: %v", err)
	}
	if !verifyResp.Valid || !verifyResp.ProjectMatches || !verifyResp.CanRestore || verifyResp.ActiveRuns != 0 ||
		verifyResp.CurrentProject != app.project || verifyResp.ArchiveSizeBytes != int64(len(archiveBytes)) ||
		verifyResp.Manifest.SHA256 != exportSHA {
		t.Fatalf("unexpected verify response: %+v", verifyResp)
	}

	rawReq := httptest.NewRequest(http.MethodPost, origin+"/api/backup/verify", bytes.NewReader(archiveBytes))
	rawReq.Host = testHost
	rawReq.Header.Set("Authorization", "Bearer "+app.OperatorToken())
	rawReq.Header.Set("Content-Type", "application/gzip")
	rawRec := httptest.NewRecorder()
	handler.ServeHTTP(rawRec, rawReq)
	if rawRec.Code != http.StatusOK {
		t.Fatalf("POST /api/backup/verify (raw) = %d: %s", rawRec.Code, rawRec.Body.String())
	}

	// Corrupt archive returns 422 JSON {"error": "..."}.
	corruptReq, corruptCT := buildMultipartBackupRequest(t, "/api/backup/verify", []byte("corrupt-archive-bytes"), nil)
	corruptReq.Header.Set("Authorization", "Bearer "+app.OperatorToken())
	corruptReq.Header.Set("Content-Type", corruptCT)
	corruptRec := httptest.NewRecorder()
	handler.ServeHTTP(corruptRec, corruptReq)
	if corruptRec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("corrupt verify = %d, want 422 body=%s", corruptRec.Code, corruptRec.Body.String())
	}
	var errPayload map[string]string
	if err := json.Unmarshal(corruptRec.Body.Bytes(), &errPayload); err != nil || strings.TrimSpace(errPayload["error"]) == "" {
		t.Fatalf("expected JSON error payload on 422, got %s", corruptRec.Body.String())
	}
}

func TestBackupAPIRestoreRoundTripAndSafetyBackup(t *testing.T) {
	dir, repo := newTempDeskDir(t, "ctx-bkrest-"), initTestGitRepo(t)
	app := identityProject(t, dir, repo)
	defer app.Close()
	handler := app.Handler(testHost)

	createTask := func(title string) {
		t.Helper()
		c := client{handler: handler}
		c.read(t)
		c.post(t, Command{Action: "create", Repo: app.project, Title: title}, http.StatusOK)
	}
	countTaskTitle := func(title string) int {
		t.Helper()
		var n int
		if err := app.db.QueryRow(t.Context(), `SELECT count(*) FROM task WHERE title = $1`, title).Scan(&n); err != nil {
			t.Fatalf("count task %q: %v", title, err)
		}
		return n
	}

	// 1. Create Task One and export .vrnbak.
	createTask("BackupRoundTripTaskOne")
	if countTaskTitle("BackupRoundTripTaskOne") != 1 {
		t.Fatal("expected BackupRoundTripTaskOne in DB")
	}

	exportReq := httptest.NewRequest(http.MethodGet, origin+"/api/backup/export", nil)
	exportReq.Host = testHost
	exportReq.Header.Set("Authorization", "Bearer "+app.OperatorToken())
	exportRec := httptest.NewRecorder()
	handler.ServeHTTP(exportRec, exportReq)
	if exportRec.Code != http.StatusOK {
		t.Fatalf("export failed: %d %s", exportRec.Code, exportRec.Body.String())
	}
	snapshotBytes, _ := io.ReadAll(exportRec.Body)

	// 2. Create Task Two after snapshot.
	createTask("BackupRoundTripTaskTwo")
	if countTaskTitle("BackupRoundTripTaskTwo") != 1 {
		t.Fatal("expected BackupRoundTripTaskTwo in DB")
	}

	// 3. Restore snapshot via POST /api/backup/restore.
	restoreReq, restoreCT := buildMultipartBackupRequest(t, "/api/backup/restore", snapshotBytes, nil)
	restoreReq.Header.Set("Authorization", "Bearer "+app.OperatorToken())
	restoreReq.Header.Set("Content-Type", restoreCT)
	restoreRec := httptest.NewRecorder()
	handler.ServeHTTP(restoreRec, restoreReq)
	if restoreRec.Code != http.StatusOK {
		t.Fatalf("POST /api/backup/restore = %d: %s", restoreRec.Code, restoreRec.Body.String())
	}
	var restoreResp backupRestoreResponse
	if err := json.Unmarshal(restoreRec.Body.Bytes(), &restoreResp); err != nil {
		t.Fatalf("unmarshal restore response: %v", err)
	}
	if !restoreResp.Restored || !restoreResp.Verified || restoreResp.SchemaVersion != SupportedSchemaVersion || restoreResp.SafetyBackupPath == "" {
		t.Fatalf("unexpected restore response: %+v", restoreResp)
	}

	// Task One is present, Task Two is gone, and safety backup exists and passes BackupVerify.
	if countTaskTitle("BackupRoundTripTaskOne") != 1 {
		t.Fatal("expected BackupRoundTripTaskOne after restore")
	}
	if countTaskTitle("BackupRoundTripTaskTwo") != 0 {
		t.Fatal("expected BackupRoundTripTaskTwo removed after restore")
	}
	safetyManifest, safetyDump, err := pgops.ExtractVerifiedArchiveDump(t.Context(), restoreResp.SafetyBackupPath)
	if err != nil {
		t.Fatalf("safety backup failed verification: %v", err)
	}
	if safetyManifest.SchemaVersion != SupportedSchemaVersion || !bytes.Contains(safetyDump, []byte("BackupRoundTripTaskTwo")) {
		t.Fatalf("safety backup missing pre-restore data")
	}

	// 4. Verify active_runs blocks restore with 409 Conflict.
	var taskID string
	if err := app.db.QueryRow(t.Context(), `SELECT id::text FROM task WHERE title = 'BackupRoundTripTaskOne' LIMIT 1`).Scan(&taskID); err != nil {
		t.Fatal(err)
	}
	if _, err := app.db.Exec(t.Context(), `INSERT INTO plan VALUES($1, 1, 'v1')`, taskID); err != nil {
		t.Fatal(err)
	}
	if _, err := app.db.Exec(t.Context(), `INSERT INTO plan_part(task_id, plan_rev, part) VALUES($1, 1, 'R1')`, taskID); err != nil {
		t.Fatal(err)
	}
	if _, err := app.db.Exec(t.Context(), `INSERT INTO work_run(task_id, plan_rev, part, root, branch, base_sha, holder) VALUES($1, 1, 'R1', '/tmp/wt', 'feat/active', '', 'worker-1')`, taskID); err != nil {
		t.Fatal(err)
	}
	blockedReq, blockedCT := buildMultipartBackupRequest(t, "/api/backup/restore", snapshotBytes, nil)
	blockedReq.Header.Set("Authorization", "Bearer "+app.OperatorToken())
	blockedReq.Header.Set("Content-Type", blockedCT)
	blockedRec := httptest.NewRecorder()
	handler.ServeHTTP(blockedRec, blockedReq)
	if blockedRec.Code != http.StatusConflict {
		t.Fatalf("restore with active run = %d, want 409 body=%s", blockedRec.Code, blockedRec.Body.String())
	}
}

func TestBackupAPIRestoreProjectMismatchPolicy(t *testing.T) {
	dir, repo := newTempDeskDir(t, "ctx-bkmis-"), initTestGitRepo(t)
	app := identityProject(t, dir, repo)
	defer app.Close()
	handler := app.Handler(testHost)

	exportReq := httptest.NewRequest(http.MethodGet, origin+"/api/backup/export", nil)
	exportReq.Host = testHost
	exportReq.Header.Set("Authorization", "Bearer "+app.OperatorToken())
	exportRec := httptest.NewRecorder()
	handler.ServeHTTP(exportRec, exportReq)
	if exportRec.Code != http.StatusOK {
		t.Fatalf("export failed: %d", exportRec.Code)
	}
	foreignArchive := repackArchiveWithProject(t, exportRec.Body.Bytes(), "foreign-other-project")

	// Verify reports project_matches=false.
	verifyReq, verifyCT := buildMultipartBackupRequest(t, "/api/backup/verify", foreignArchive, nil)
	verifyReq.Header.Set("Authorization", "Bearer "+app.OperatorToken())
	verifyReq.Header.Set("Content-Type", verifyCT)
	verifyRec := httptest.NewRecorder()
	handler.ServeHTTP(verifyRec, verifyReq)
	if verifyRec.Code != http.StatusOK {
		t.Fatalf("verify foreign archive = %d: %s", verifyRec.Code, verifyRec.Body.String())
	}
	var vr backupVerifyResponse
	if err := json.Unmarshal(verifyRec.Body.Bytes(), &vr); err != nil {
		t.Fatal(err)
	}
	if !vr.Valid || vr.ProjectMatches || vr.Manifest.Project != "foreign-other-project" {
		t.Fatalf("unexpected verify response for foreign project: %+v", vr)
	}

	// Restore without allow_project_mismatch -> 409 Conflict.
	conflictReq, conflictCT := buildMultipartBackupRequest(t, "/api/backup/restore", foreignArchive, nil)
	conflictReq.Header.Set("Authorization", "Bearer "+app.OperatorToken())
	conflictReq.Header.Set("Content-Type", conflictCT)
	conflictRec := httptest.NewRecorder()
	handler.ServeHTTP(conflictRec, conflictReq)
	if conflictRec.Code != http.StatusConflict {
		t.Fatalf("restore foreign project without flag = %d, want 409 body=%s", conflictRec.Code, conflictRec.Body.String())
	}

	// Restore with allow_project_mismatch=true (multipart field) -> 200 OK.
	okReq, okCT := buildMultipartBackupRequest(t, "/api/backup/restore", foreignArchive, map[string]string{
		"allow_project_mismatch": "true",
	})
	okReq.Header.Set("Authorization", "Bearer "+app.OperatorToken())
	okReq.Header.Set("Content-Type", okCT)
	okRec := httptest.NewRecorder()
	handler.ServeHTTP(okRec, okReq)
	if okRec.Code != http.StatusOK {
		t.Fatalf("restore foreign project with allow_project_mismatch=true = %d: %s", okRec.Code, okRec.Body.String())
	}
	var rr backupRestoreResponse
	if err := json.Unmarshal(okRec.Body.Bytes(), &rr); err != nil {
		t.Fatal(err)
	}
	if !rr.Restored || !rr.Verified || rr.SafetyBackupPath == "" {
		t.Fatalf("unexpected restore response: %+v", rr)
	}
	if _, err := BackupVerify(t.Context(), rr.SafetyBackupPath); err != nil {
		t.Fatalf("safety backup verification failed: %v", err)
	}
}
