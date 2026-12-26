package runtime

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/desktest"
	"vernier/internal/gitcheck"
)

var snapshotPGSuite desktest.Suite

func TestMain(m *testing.M) {
	flag.Parse()
	code := m.Run()
	snapshotPGSuite.Close()
	os.Exit(code)
}

type panicSnapshotBackend struct{}

func (panicSnapshotBackend) HashFileBlob(context.Context, string, string) (string, error) {
	panic("unexpected Git HashFileBlob call during DB-only read")
}

func (panicSnapshotBackend) CaptureLiveCheckpoint(context.Context, string, int64) (gitcheck.LiveCheckpoint, error) {
	panic("unexpected Git CaptureLiveCheckpoint call during DB-only read")
}

func (panicSnapshotBackend) DiffTrees(context.Context, string, string, string, int, int) (gitcheck.DiffPatch, error) {
	panic("unexpected Git DiffTrees call during DB-only read")
}

func (panicSnapshotBackend) DiffTreeFileBlobs(context.Context, string, string, string) (map[string]string, error) {
	panic("unexpected Git DiffTreeFileBlobs call during DB-only read")
}

func (panicSnapshotBackend) CleanupLiveSnapshotRef(context.Context, string, int64) error {
	panic("unexpected Git CleanupLiveSnapshotRef call during DB-only read")
}

type snapshotAPIFixture struct {
	pool    *pgxpool.Pool
	repoDir string
	wt2Dir  string
	baseSHA string
	taskID  string
	runID   int64
	run2ID  int64
	endedID int64
	service *SnapshotService
	router  http.Handler
}

func newSnapshotAPIFixture(t *testing.T) *snapshotAPIFixture {
	t.Helper()
	ctx := t.Context()
	_, pool := snapshotPGSuite.Database(t, desktest.Project)

	repoDir := t.TempDir()
	wt2Dir := filepath.Join(t.TempDir(), "wt-r2")
	runGit := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(ctx, "git", args...)
		cmd.Dir = repoDir
		cmd.Env = []string{
			"PATH=" + os.Getenv("PATH"),
			"HOME=" + repoDir,
			"GIT_CONFIG_GLOBAL=/dev/null",
			"GIT_CONFIG_NOSYSTEM=1",
			"GIT_AUTHOR_NAME=Tester",
			"GIT_AUTHOR_EMAIL=tester@example.org",
			"GIT_COMMITTER_NAME=Tester",
			"GIT_COMMITTER_EMAIL=tester@example.org",
		}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	runGit("init", "-b", "main")
	if err := os.WriteFile(filepath.Join(repoDir, "app.go"), []byte("package main\n\nfunc version() int { return 1 }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", "app.go")
	runGit("commit", "-m", "initial")
	baseSHA := runGit("rev-parse", "HEAD")
	runGit("worktree", "add", "-b", "feat/r2", wt2Dir)

	taskID := "70707070-7070-7070-7070-707070707070"
	const repo = "vernier"
	desktest.MustExec(t, ctx, pool, "INSERT INTO ctx_next.task(id, kind, title, owner_id) VALUES ($1, 'work', 'Snapshots API test', 'local')", taskID)
	desktest.MustExec(t, ctx, pool, "INSERT INTO ctx_next.item(task_id, repo, branch) VALUES ($1, $2, 'main')", taskID, repo)
	desktest.MustExec(t, ctx, pool, "INSERT INTO ctx_next.plan(task_id, rev, body_ref) VALUES ($1, 1, 'plan-v1')", taskID)
	for _, part := range []string{"R1", "R2", "R3"} {
		desktest.MustExec(t, ctx, pool, "INSERT INTO ctx_next.plan_part(task_id, plan_rev, part, target_branches) VALUES ($1, 1, $2, $3::jsonb)", taskID, part, `{"vernier":"main"}`)
	}

	insertRun := func(part, root, branch, holder string, ended bool) int64 {
		t.Helper()
		var id int64
		if ended {
			if err := pool.QueryRow(ctx, `
				INSERT INTO ctx_next.work_run(task_id, plan_rev, part, root, branch, base_sha, holder, ended_at, outcome)
				VALUES ($1, 1, $2, $3, $4, $5, $6, clock_timestamp(), 'stopped')
				RETURNING id`, taskID, part, root, branch, baseSHA, holder).Scan(&id); err != nil {
				t.Fatalf("insert ended run: %v", err)
			}
			return id
		}
		if err := pool.QueryRow(ctx, `
			INSERT INTO ctx_next.work_run(task_id, plan_rev, part, root, branch, base_sha, holder)
			VALUES ($1, 1, $2, $3, $4, $5, $6)
			RETURNING id`, taskID, part, root, branch, baseSHA, holder).Scan(&id); err != nil {
			t.Fatalf("insert active run: %v", err)
		}
		return id
	}
	runID := insertRun("R1", repoDir, "feat/r1", "worker-1", false)
	run2ID := insertRun("R2", wt2Dir, "feat/r2", "worker-2", false)
	endedID := insertRun("R3", repoDir, "feat/r3", "worker-3", true)

	svc := &SnapshotService{
		DB: pool,
		RepoLookup: func(repoKey, _ string) (gitcheck.Repository, bool) {
			if repoKey == repo {
				return gitcheck.Repository{Path: repoDir, Branch: "main"}, true
			}
			return gitcheck.Repository{}, false
		},
	}
	router := chi.NewRouter()
	api := humachi.New(router, huma.DefaultConfig("test", "1.0.0"))
	RegisterSnapshotsAPI(api, svc)
	return &snapshotAPIFixture{
		pool: pool, repoDir: repoDir, wt2Dir: wt2Dir, baseSHA: baseSHA, taskID: taskID,
		runID: runID, run2ID: run2ID, endedID: endedID, service: svc, router: router,
	}
}

func (f *snapshotAPIFixture) doJSON(t *testing.T, method, target string, body any, p deskkit.Principal) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatalf("encode body: %v", err)
		}
	}
	req := httptest.NewRequest(method, target, &buf)
	req = req.WithContext(deskkit.WithPrincipal(req.Context(), p))
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	f.router.ServeHTTP(rec, req)
	return rec
}

func writeFileAt(t *testing.T, base, rel, content string) {
	t.Helper()
	full := filepath.Join(base, rel)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestSnapshotAPIWriteBlobFlowPG(t *testing.T) {
	f := newSnapshotAPIFixture(t)
	agent := deskkit.Principal{Role: deskkit.RoleAgent, ID: "agent:test"}

	writeFileAt(t, f.repoDir, "app.go", "package main\n\nfunc version() int { return 2 }\n")
	rec := f.doJSON(t, http.MethodPost, fmt.Sprintf("/api/runs/%d/snapshots/blobs", f.runID), RecordWriteBlobSnapshotRequest{
		ToolCallID: "call-1", FilePath: "./app.go",
	}, agent)
	if rec.Code != http.StatusOK {
		t.Fatalf("blob #1 status=%d body=%s", rec.Code, rec.Body.String())
	}
	var b1 WriteBlobSnapshotRecord
	if err := json.Unmarshal(rec.Body.Bytes(), &b1); err != nil {
		t.Fatal(err)
	}
	if b1.Seq != 1 || b1.FilePath != "app.go" || len(b1.NewBlobOid) != 40 || b1.PrevBlobOid != "" || b1.OriginKind != "agent_observed" {
		t.Fatalf("unexpected b1: %+v", b1)
	}

	writeFileAt(t, f.repoDir, "app.go", "package main\n\nfunc version() int { return 3 }\n")
	rec = f.doJSON(t, http.MethodPost, fmt.Sprintf("/api/runs/%d/snapshots/blobs", f.runID), RecordWriteBlobSnapshotRequest{
		ToolCallID: "call-2", FilePath: "app.go", OriginKind: "blind_edit",
	}, agent)
	if rec.Code != http.StatusOK {
		t.Fatalf("blob #2 status=%d body=%s", rec.Code, rec.Body.String())
	}
	var b2 WriteBlobSnapshotRecord
	if err := json.Unmarshal(rec.Body.Bytes(), &b2); err != nil {
		t.Fatal(err)
	}
	if b2.Seq != 2 || b2.PrevBlobOid != b1.NewBlobOid || b2.NewBlobOid == b1.NewBlobOid || b2.OriginKind != "blind_edit" {
		t.Fatalf("unexpected b2: %+v", b2)
	}

	rec = f.doJSON(t, http.MethodPost, fmt.Sprintf("/api/runs/%d/snapshots/blobs", f.runID), RecordWriteBlobSnapshotRequest{
		ToolCallID: "call-3", FilePath: "app.go", Deleted: true,
	}, agent)
	if rec.Code != http.StatusOK {
		t.Fatalf("delete blob status=%d body=%s", rec.Code, rec.Body.String())
	}
	var b3 WriteBlobSnapshotRecord
	if err := json.Unmarshal(rec.Body.Bytes(), &b3); err != nil {
		t.Fatal(err)
	}
	if b3.Seq != 3 || b3.PrevBlobOid != b2.NewBlobOid || b3.NewBlobOid != "" {
		t.Fatalf("unexpected delete b3: %+v", b3)
	}

	badBlobCases := []struct {
		name string
		run  int64
		req  RecordWriteBlobSnapshotRequest
		code int
	}{
		{"duplicate_seq", f.runID, RecordWriteBlobSnapshotRequest{Seq: 1, FilePath: "app.go", NewBlobOID: b1.NewBlobOid}, http.StatusConflict},
		{"ended_run", f.endedID, RecordWriteBlobSnapshotRequest{FilePath: "app.go", NewBlobOID: b1.NewBlobOid}, http.StatusConflict},
		{"missing_run", 999999, RecordWriteBlobSnapshotRequest{FilePath: "app.go", NewBlobOID: b1.NewBlobOid}, http.StatusNotFound},
		{"deleted_with_new_oid", f.runID, RecordWriteBlobSnapshotRequest{FilePath: "app.go", Deleted: true, NewBlobOID: b1.NewBlobOid}, http.StatusBadRequest},
		{"path_traversal", f.runID, RecordWriteBlobSnapshotRequest{FilePath: "../etc/passwd", NewBlobOID: b1.NewBlobOid}, http.StatusBadRequest},
		{"dotgit_path", f.runID, RecordWriteBlobSnapshotRequest{FilePath: ".git/config", NewBlobOID: b1.NewBlobOid}, http.StatusBadRequest},
		{"invalid_oid", f.runID, RecordWriteBlobSnapshotRequest{FilePath: "app.go", NewBlobOID: "not-hex"}, http.StatusBadRequest},
		{"secret_in_tool_call_id", f.runID, RecordWriteBlobSnapshotRequest{FilePath: "app.go", ToolCallID: "ghp_" + "9xK2mPqR7vN4wL8sT3bF6hJ1cD5zA0yE2uW4", NewBlobOID: b1.NewBlobOid}, http.StatusBadRequest},
		{"agent_human_direct_forbidden", f.runID, RecordWriteBlobSnapshotRequest{FilePath: "app.go", NewBlobOID: b1.NewBlobOid, OriginKind: "human_direct"}, http.StatusForbidden},
	}
	for _, tc := range badBlobCases {
		r := f.doJSON(t, http.MethodPost, fmt.Sprintf("/api/runs/%d/snapshots/blobs", tc.run), tc.req, agent)
		if r.Code != tc.code {
			t.Fatalf("blob case %s: status=%d want=%d body=%s", tc.name, r.Code, tc.code, r.Body.String())
		}
	}
}

func TestSnapshotAPILiveCheckpointFlowPG(t *testing.T) {
	f := newSnapshotAPIFixture(t)
	agent := deskkit.Principal{Role: deskkit.RoleAgent, ID: "agent:test"}
	op := deskkit.Principal{Role: deskkit.RoleOperator, ActorID: "usr:op", ProjectRole: deskkit.ProjectRoleMaintainer}

	writeFileAt(t, f.repoDir, "app.go", "package main\n\nfunc version() int { return 10 }\n")
	rec := f.doJSON(t, http.MethodPost, fmt.Sprintf("/api/runs/%d/snapshots", f.runID), CaptureLiveSnapshotRequest{
		TriggerKind: "test_run",
	}, agent)
	if rec.Code != http.StatusOK {
		t.Fatalf("live #1 status=%d body=%s", rec.Code, rec.Body.String())
	}
	var cp1 LiveSnapshotRecord
	if err := json.Unmarshal(rec.Body.Bytes(), &cp1); err != nil {
		t.Fatal(err)
	}
	wantRef, _ := gitcheck.LiveSnapshotRef(f.runID)
	if cp1.Seq != 1 || cp1.Ref != wantRef || cp1.RefOID == "" || len(cp1.TreeSHA) != 40 || cp1.FileBlobs["app.go"] == "" || cp1.ActorKind != "agent" {
		t.Fatalf("unexpected cp1: %+v", cp1)
	}

	// Operator capture defaults trigger_kind=operator_request and actor_kind=operator.
	writeFileAt(t, f.repoDir, "app.go", "package main\n\nfunc version() int { return 20 }\n")
	rec = f.doJSON(t, http.MethodPost, fmt.Sprintf("/api/runs/%d/snapshots", f.runID), CaptureLiveSnapshotRequest{
		OriginKind: "human_direct",
	}, op)
	if rec.Code != http.StatusOK {
		t.Fatalf("live #2 status=%d body=%s", rec.Code, rec.Body.String())
	}
	var cp2 LiveSnapshotRecord
	if err := json.Unmarshal(rec.Body.Bytes(), &cp2); err != nil {
		t.Fatal(err)
	}
	if cp2.Seq != 2 || cp2.ParentTreeSHA != cp1.TreeSHA || cp2.TriggerKind != "operator_request" || cp2.ActorKind != "operator" || cp2.OriginKind != "human_direct" {
		t.Fatalf("unexpected cp2: %+v", cp2)
	}

	for _, tc := range []struct {
		name string
		req  CaptureLiveSnapshotRequest
		code int
	}{
		{"agent_missing_trigger", CaptureLiveSnapshotRequest{}, http.StatusBadRequest},
		{"agent_operator_trigger", CaptureLiveSnapshotRequest{TriggerKind: "operator_request"}, http.StatusForbidden},
		{"agent_hold_enter", CaptureLiveSnapshotRequest{TriggerKind: "hold_enter"}, http.StatusForbidden},
		{"agent_actor_operator", CaptureLiveSnapshotRequest{TriggerKind: "eval_check", ActorKind: "operator"}, http.StatusForbidden},
		{"agent_actor_system", CaptureLiveSnapshotRequest{TriggerKind: "eval_check", ActorKind: "system"}, http.StatusForbidden},
		{"agent_origin_human", CaptureLiveSnapshotRequest{TriggerKind: "eval_check", OriginKind: "human_direct"}, http.StatusForbidden},
	} {
		r := f.doJSON(t, http.MethodPost, fmt.Sprintf("/api/runs/%d/snapshots", f.runID), tc.req, agent)
		if r.Code != tc.code {
			t.Fatalf("live guard %s: status=%d want=%d body=%s", tc.name, r.Code, tc.code, r.Body.String())
		}
	}

	// Pre-captured C1 remote checkpoint (explicit tree_sha) works without touching Git.
	c1Tree := strings.Repeat("e", 40)
	c1Blob := strings.Repeat("f", 40)
	f.service.Backend = panicSnapshotBackend{}
	rec = f.doJSON(t, http.MethodPost, fmt.Sprintf("/api/runs/%d/snapshots", f.run2ID), CaptureLiveSnapshotRequest{
		TreeSHA: c1Tree, FileBlobs: map[string]string{"remote.go": c1Blob}, TriggerKind: "eval_check",
	}, agent)
	if rec.Code != http.StatusOK {
		t.Fatalf("pre-captured C1 status=%d body=%s", rec.Code, rec.Body.String())
	}
	var c1 LiveSnapshotRecord
	if err := json.Unmarshal(rec.Body.Bytes(), &c1); err != nil || c1.TreeSHA != c1Tree || c1.FileBlobs["remote.go"] != c1Blob {
		t.Fatalf("unexpected pre-captured C1: %+v err=%v", c1, err)
	}
}

func TestSnapshotAPIListDBOnlyAndDiffIsolationPG(t *testing.T) {
	f := newSnapshotAPIFixture(t)
	agent := deskkit.Principal{Role: deskkit.RoleAgent, ID: "agent:test"}

	writeFileAt(t, f.repoDir, "app.go", "package main\n\nfunc version() int { return 100 }\n")
	r1 := f.doJSON(t, http.MethodPost, fmt.Sprintf("/api/runs/%d/snapshots", f.runID), CaptureLiveSnapshotRequest{TriggerKind: "eval_check"}, agent)
	if r1.Code != http.StatusOK {
		t.Fatalf("cp1 status=%d body=%s", r1.Code, r1.Body.String())
	}
	var cp1 LiveSnapshotRecord
	_ = json.Unmarshal(r1.Body.Bytes(), &cp1)

	fakeSecret := "ghp_" + "9xK2mPqR7vN4wL8sT3bF6hJ1cD5zA0yE2uW4"
	writeFileAt(t, f.repoDir, "app.go", fmt.Sprintf("package main\n\nconst tok = %q\nfunc version() int { return 200 }\n", fakeSecret))
	r2 := f.doJSON(t, http.MethodPost, fmt.Sprintf("/api/runs/%d/snapshots", f.runID), CaptureLiveSnapshotRequest{TriggerKind: "pre_submit"}, agent)
	if r2.Code != http.StatusOK {
		t.Fatalf("cp2 status=%d body=%s", r2.Code, r2.Body.String())
	}
	var cp2 LiveSnapshotRecord
	_ = json.Unmarshal(r2.Body.Bytes(), &cp2)

	writeFileAt(t, f.wt2Dir, "other.go", "package main\n")
	rOther := f.doJSON(t, http.MethodPost, fmt.Sprintf("/api/runs/%d/snapshots", f.run2ID), CaptureLiveSnapshotRequest{TriggerKind: "test_run"}, agent)
	if rOther.Code != http.StatusOK {
		t.Fatalf("other cp status=%d body=%s", rOther.Code, rOther.Body.String())
	}
	var cpOther LiveSnapshotRecord
	_ = json.Unmarshal(rOther.Body.Bytes(), &cpOther)

	// DB-only read: swap backend to panicking stub to prove zero Git subprocesses on GET /snapshots.
	f.service.Backend = panicSnapshotBackend{}
	listRec := f.doJSON(t, http.MethodGet, fmt.Sprintf("/api/runs/%d/snapshots?after_seq=1&trigger_kind=pre_submit", f.runID), nil, agent)
	if listRec.Code != http.StatusOK {
		t.Fatalf("GET snapshots status=%d body=%s", listRec.Code, listRec.Body.String())
	}
	var listResp RunSnapshotsResponse
	if err := json.Unmarshal(listRec.Body.Bytes(), &listResp); err != nil {
		t.Fatal(err)
	}
	if !listResp.Active || listResp.LiveCount != 2 || len(listResp.LiveSnapshots) != 1 || listResp.LiveSnapshots[0].ID != cp2.ID || listResp.WriteBlobSnapshots == nil {
		t.Fatalf("unexpected listResp: %+v", listResp)
	}
	if bad := f.doJSON(t, http.MethodGet, fmt.Sprintf("/api/runs/%d/snapshots?trigger_kind=bogus", f.runID), nil, agent); bad.Code != http.StatusBadRequest {
		t.Fatalf("invalid trigger_kind filter status=%d want=400", bad.Code)
	}

	// Restore real Git backend for tree..tree diff tests.
	f.service.Backend = gitcheck.DefaultSnapshotBackend

	for _, u := range []string{
		fmt.Sprintf("/api/runs/%d/snapshots/diff?from_seq=1&to_seq=2", f.runID),
		fmt.Sprintf("/api/runs/%d/snapshots/diff?from_id=%d&to_id=%d", f.runID, cp1.ID, cp2.ID),
		fmt.Sprintf("/api/runs/%d/snapshots/diff?from_tree=%s&to_tree=%s", f.runID, cp1.TreeSHA, cp2.TreeSHA),
		fmt.Sprintf("/api/runs/%d/snapshots/diff", f.runID),
	} {
		rec := f.doJSON(t, http.MethodGet, u, nil, agent)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s status=%d body=%s", u, rec.Code, rec.Body.String())
		}
		var d RunSnapshotDiffResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &d); err != nil {
			t.Fatal(err)
		}
		if d.BaseTree != cp1.TreeSHA || d.HeadTree != cp2.TreeSHA || len(d.Files) != 1 || d.Files[0].Path != "app.go" {
			t.Fatalf("GET %s unexpected diff: %+v", u, d)
		}
		if strings.Contains(d.Files[0].Patch, fakeSecret) {
			t.Fatalf("GET %s leaked unredacted secret in patch:\n%s", u, d.Files[0].Patch)
		}
		if !strings.Contains(d.Files[0].Patch, "return 200") {
			t.Fatalf("GET %s missing expected change in patch:\n%s", u, d.Files[0].Patch)
		}
	}

	for _, tc := range []struct {
		name string
		url  string
		code int
	}{
		{"cross_run_to_id", fmt.Sprintf("/api/runs/%d/snapshots/diff?to_id=%d", f.runID, cpOther.ID), http.StatusNotFound},
		{"cross_run_from_tree", fmt.Sprintf("/api/runs/%d/snapshots/diff?from_tree=%s&to_seq=2", f.runID, cpOther.TreeSHA), http.StatusNotFound},
		{"conflicting_selectors", fmt.Sprintf("/api/runs/%d/snapshots/diff?from_seq=1&from_id=%d&to_seq=2", f.runID, cp1.ID), http.StatusBadRequest},
		{"no_checkpoints_yet", fmt.Sprintf("/api/runs/%d/snapshots/diff", f.endedID), http.StatusNotFound},
	} {
		rec := f.doJSON(t, http.MethodGet, tc.url, nil, agent)
		if rec.Code != tc.code {
			t.Fatalf("diff guard %s: status=%d want=%d body=%s", tc.name, rec.Code, tc.code, rec.Body.String())
		}
	}
}

func TestSnapshotAPIUnavailableDB(t *testing.T) {
	svc := &SnapshotService{}
	if _, err := svc.ListRunSnapshots(t.Context(), 1, ListRunSnapshotsFilter{}); err == nil {
		t.Fatal("expected error when DB is nil")
	}
	if _, err := svc.RecordWriteBlob(t.Context(), 1, RecordWriteBlobSnapshotRequest{FilePath: "a.go"}, deskkit.Principal{}); err == nil {
		t.Fatal("expected error when DB is nil")
	}
}
