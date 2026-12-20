package delivery_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"vernier/internal/desk/integrations"
	"vernier/internal/gitcheck"
)

type prPreviewResponse = integrations.PreviewResponse
type prPublishResponse = integrations.PublishResponse
type prSyncResponse = integrations.SyncResponse
type prPublishOps struct{ push integrations.PushFunc }

func setPROpsForTest(a *App, ops prPublishOps) func() {
	prev := a.prPush.Swap(&ops.push)
	return func() { a.prPush.Store(prev) }
}

type prPublishTestFixture struct {
	app     *App
	handler http.Handler
	host    string
	bareDir string
	repo    gitcheck.Repository
	taskKey string
}

func runPRTestGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", append([]string{
		"-C", dir,
		"-c", "core.hooksPath=/dev/null",
		"-c", "commit.gpgSign=false",
		"-c", "user.name=Test User",
		"-c", "user.email=test@example.invalid",
	}, args...)...)
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + os.Getenv("HOME"),
		"LC_ALL=C",
		"GIT_TERMINAL_PROMPT=0",
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_NOSYSTEM=1",
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s: %v\n%s", args, dir, err, string(out))
	}
	return strings.TrimSpace(string(out))
}

func writePRTestFile(t *testing.T, dir, rel, content string) {
	t.Helper()
	full := filepath.Join(dir, rel)
	if err := os.MkdirAll(filepath.Dir(full), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
}

func setupPRPublishFixture(t *testing.T, defaultBranch string) prPublishTestFixture {
	t.Helper()
	ctx := t.Context()
	pool, _ := initTempPGPool(t, "ctx-pr-pub-")

	bareDir := filepath.Join(t.TempDir(), "origin.git")
	if err := os.MkdirAll(bareDir, 0700); err != nil {
		t.Fatal(err)
	}
	runPRTestGit(t, bareDir, "init", "--bare", "--template=", "-b", defaultBranch)

	localDir := filepath.Join(t.TempDir(), "local")
	if err := os.MkdirAll(localDir, 0700); err != nil {
		t.Fatal(err)
	}
	runPRTestGit(t, localDir, "init", "--template=", "-b", defaultBranch)
	runPRTestGit(t, localDir, "remote", "add", "origin", bareDir)
	writePRTestFile(t, localDir, "README.md", "base\n")
	runPRTestGit(t, localDir, "add", "README.md")
	runPRTestGit(t, localDir, "commit", "-m", "initial")
	runPRTestGit(t, localDir, "push", "-u", "origin", defaultBranch)

	const repoKey = "repo-pr-test"
	repo := gitcheck.Repository{Key: repoKey, Path: localDir, Branch: defaultBranch}
	app := &App{
		db:       pool,
		authRoot: t.TempDir(),
		project:  repoKey,
		repos:    map[string]gitcheck.Repository{repoKey: repo},
	}
	if _, _, err := migrationsFor(app).migrateWithTrace(ctx); err != nil {
		t.Fatalf("migrateWithTrace: %v", err)
	}

	const taskID = "55555555-5555-5555-5555-555555555555"
	const shaHex = "cccccccccccccccccccccccccccccccccccccccc"
	mustExec(t, ctx, pool, "INSERT INTO ctx_next.task(id, kind, title, owner_id) VALUES ($1, 'work', 'PR Publish Test', 'tester')", taskID)
	var num int
	if err := pool.QueryRow(ctx, "INSERT INTO ctx_next.item(task_id, repo, branch) VALUES ($1, $2, $3) RETURNING number", taskID, repoKey, defaultBranch).Scan(&num); err != nil {
		t.Fatalf("insert item: %v", err)
	}
	mustExec(t, ctx, pool, "INSERT INTO ctx_next.criterion(task_id, code, revision, meaning) VALUES ($1, 'R1', 1, 'PR publish')", taskID)
	mustExec(t, ctx, pool, "INSERT INTO ctx_next.plan(task_id, rev, body_ref) VALUES ($1, 1, 'sha256:prplan1')", taskID)
	mustExec(t, ctx, pool, "INSERT INTO ctx_next.plan_part(task_id, plan_rev, part, target_branches) VALUES ($1, 1, 'R1', $2::jsonb)", taskID, fmt.Sprintf(`{"%s":"%s"}`, repoKey, defaultBranch))
	mustExec(t, ctx, pool, "INSERT INTO ctx_next.part_criterion(task_id, plan_rev, part, code, revision) VALUES ($1, 1, 'R1', 'R1', 1)", taskID)
	var planReqID int64
	if err := pool.QueryRow(ctx, "INSERT INTO ctx_next.review_request(task_id, plan_rev, part, reviewer, requested_by, artifact_ref) VALUES ($1, 1, NULL, 'operator', 'agent', 'sha256:prplan1') RETURNING id", taskID).Scan(&planReqID); err != nil {
		t.Fatalf("insert plan request: %v", err)
	}
	mustExec(t, ctx, pool, "INSERT INTO ctx_next.decision(request_id, actor_id, verdict) VALUES ($1, 'operator', 'approve')", planReqID)
	var subReqID int64
	if err := pool.QueryRow(ctx, "INSERT INTO ctx_next.review_request(task_id, plan_rev, part, reviewer, requested_by, artifact_ref, commits) VALUES ($1, 1, 'R1', 'operator', 'agent', 'sha256:prsub1', $2::jsonb) RETURNING id", taskID, fmt.Sprintf(`{"%s":"%s"}`, repoKey, shaHex)).Scan(&subReqID); err != nil {
		t.Fatalf("insert submit request: %v", err)
	}
	mustExec(t, ctx, pool, "INSERT INTO ctx_next.review_scenario_evidence(request_id, position, scenario, required, executed_test, status, code_sha, tree_sha, run_report) VALUES ($1, 0, 'go test -race ./cache', true, 'go test', 'passed', $2, $2, 'ok')", subReqID, shaHex)

	const host = "127.0.0.1:8791"
	return prPublishTestFixture{
		app:     app,
		handler: app.Handler(host),
		host:    host,
		bareDir: bareDir,
		repo:    repo,
		taskKey: fmt.Sprintf("VRN-%d", num),
	}
}

func (f prPublishTestFixture) do(t *testing.T, method, path, caller string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var rdr *bytes.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
		rdr = bytes.NewReader(raw)
	} else {
		rdr = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, "http://"+f.host+path, rdr)
	req.Host = f.host
	req.Header.Set("Origin", "http://"+f.host)
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	switch caller {
	case "operator":
		req.Header.Set("Authorization", "Bearer "+f.app.OperatorToken())
	case "agent":
		req.Header.Set("X-VRN-Desk", "1")
		req.Header.Set("X-VRN-Actor", "agent")
	case "connector":
		req.Header.Set("Authorization", "Bearer "+f.app.ConnectorToken())
	case "unknown":
		req.Header.Set("X-VRN-Desk", "1")
	default:
		t.Fatalf("unknown caller %q", caller)
	}
	rec := httptest.NewRecorder()
	f.handler.ServeHTTP(rec, req)
	return rec
}

func TestPRPublishRoleACLBlocksAgentAndConnector(t *testing.T) {
	f := setupPRPublishFixture(t, "develop")
	runPRTestGit(t, f.repo.Path, "switch", "-c", "feat/acl-test")
	writePRTestFile(t, f.repo.Path, "acl.go", "package acl\n")
	runPRTestGit(t, f.repo.Path, "add", "acl.go")
	runPRTestGit(t, f.repo.Path, "commit", "-m", "add acl file")

	routes := []struct {
		method string
		path   string
		body   any
	}{
		{http.MethodGet, "/api/pr/preview?task=" + f.taskKey + "&source=feat/acl-test&target=develop", nil},
		{http.MethodPost, "/api/pr/publish", map[string]any{"task": f.taskKey, "source": "feat/acl-test", "target": "develop", "confirm_l4": true}},
		{http.MethodPost, "/api/pr/sync", map[string]any{"task": f.taskKey, "source": "feat/acl-test", "target": "develop"}},
	}

	for _, rt := range routes {
		for _, role := range []string{"agent", "connector"} {
			rec := f.do(t, rt.method, rt.path, role, rt.body)
			if rec.Code != http.StatusForbidden {
				t.Fatalf("%s %s as %s: got %d (%s), want 403", rt.method, rt.path, role, rec.Code, rec.Body.String())
			}
		}
		recUnknown := f.do(t, rt.method, rt.path, "unknown", rt.body)
		if recUnknown.Code != http.StatusUnauthorized && recUnknown.Code != http.StatusForbidden {
			t.Fatalf("%s %s as unknown: got %d (%s), want 401/403", rt.method, rt.path, recUnknown.Code, recUnknown.Body.String())
		}
	}
}

func TestPRPublishConfirmL4AndProtectedBranchGuards(t *testing.T) {
	f := setupPRPublishFixture(t, "develop")
	runPRTestGit(t, f.repo.Path, "switch", "-c", "feat/guard-check")
	writePRTestFile(t, f.repo.Path, "guard.go", "package guard\n")
	runPRTestGit(t, f.repo.Path, "add", "guard.go")
	runPRTestGit(t, f.repo.Path, "commit", "-m", "guard check")

	pushCalled := false
	t.Cleanup(setPROpsForTest(f.app, prPublishOps{
		push: func(ctx context.Context, repo gitcheck.Repository, remote, source string, opts gitcheck.PushBranchOptions) (string, error) {
			pushCalled = true
			return repo.Head(ctx, source)
		},
	}))

	// Missing confirm_l4: true must fail with 400 and never push.
	rec := f.do(t, http.MethodPost, "/api/pr/publish", "operator", map[string]any{
		"task":       f.taskKey,
		"source":     "feat/guard-check",
		"target":     "develop",
		"confirm_l4": false,
	})
	if rec.Code != http.StatusBadRequest || pushCalled {
		t.Fatalf("confirm_l4=false: code=%d pushCalled=%v body=%s", rec.Code, pushCalled, rec.Body.String())
	}

	// Protected branches must fail with 400 even when confirm_l4=true and mode=branch.
	for _, protected := range []string{"main", "master", "develop"} {
		recProt := f.do(t, http.MethodPost, "/api/pr/publish", "operator", map[string]any{
			"task":       f.taskKey,
			"source":     protected,
			"target":     "release/next",
			"confirm_l4": true,
			"mode":       "branch",
		})
		if recProt.Code != http.StatusBadRequest || pushCalled {
			t.Fatalf("protected %s: code=%d pushCalled=%v body=%s", protected, recProt.Code, pushCalled, recProt.Body.String())
		}
	}
}

func TestPRPublishPreviewAndInjectedPushLifecycle(t *testing.T) {
	f := setupPRPublishFixture(t, "develop")
	runPRTestGit(t, f.repo.Path, "remote", "set-url", "origin", "git@gitlab.example.invalid:platform/orders-adapter.git")
	runPRTestGit(t, f.repo.Path, "switch", "-c", "feat/ord-168-cache")
	writePRTestFile(t, f.repo.Path, "cache.go", "package cache\n")
	runPRTestGit(t, f.repo.Path, "add", "cache.go")
	runPRTestGit(t, f.repo.Path, "commit", "-m", "CTX: VRN-441: add cache key")
	expectedSHA := runPRTestGit(t, f.repo.Path, "rev-parse", "HEAD")

	// 1. Preview returns full JSON contract with checks and delivery=null.
	recPrev := f.do(t, http.MethodGet, "/api/pr/preview?task="+f.taskKey+"&source=feat/ord-168-cache&target=develop", "operator", nil)
	if recPrev.Code != http.StatusOK {
		t.Fatalf("GET /api/pr/preview: got %d (%s)", recPrev.Code, recPrev.Body.String())
	}
	var prev prPreviewResponse
	if err := json.Unmarshal(recPrev.Body.Bytes(), &prev); err != nil {
		t.Fatalf("decode preview: %v", err)
	}
	if prev.Provider != "gitlab" || prev.Source != "feat/ord-168-cache" || prev.Target != "develop" || prev.Ahead != 1 || prev.Behind != 0 {
		t.Fatalf("unexpected preview metadata: %+v", prev)
	}
	if !strings.HasPrefix(prev.Title, "ORD-168:") || strings.Contains(strings.ToLower(prev.Title+prev.Description), "ctx:") {
		t.Fatalf("dirty preview title/description: title=%q desc=%q", prev.Title, prev.Description)
	}
	if !strings.HasPrefix(prev.CreatePRURL, "https://gitlab.example.invalid/platform/orders-adapter/-/merge_requests/new?") {
		t.Fatalf("unexpected create_pr_url: %q", prev.CreatePRURL)
	}
	if len(prev.Commits) != 1 || len(prev.Files) != 1 || prev.Files[0] != "cache.go" {
		t.Fatalf("unexpected commits/files: commits=%+v files=%+v", prev.Commits, prev.Files)
	}
	if len(prev.Checks) != 1 || prev.Checks[0].Name != "go test -race ./cache" || !prev.Checks[0].Passed {
		t.Fatalf("unexpected checks: %+v", prev.Checks)
	}
	if prev.Delivery != nil {
		t.Fatalf("expected delivery=null before publish, got %+v", prev.Delivery)
	}

	// 2. Publish using injectable pusher hook persists pr_deliveries row.
	var pushedSource string
	t.Cleanup(setPROpsForTest(f.app, prPublishOps{
		push: func(ctx context.Context, repo gitcheck.Repository, remote, source string, opts gitcheck.PushBranchOptions) (string, error) {
			pushedSource = source
			return repo.Head(ctx, source)
		},
	}))

	recPub := f.do(t, http.MethodPost, "/api/pr/publish", "operator", map[string]any{
		"rev":         1,
		"task":        f.taskKey,
		"source":      "feat/ord-168-cache",
		"target":      "develop",
		"title":       prev.Title,
		"description": prev.Description,
		"confirm_l4":  true,
	})
	if recPub.Code != http.StatusOK {
		t.Fatalf("POST /api/pr/publish: got %d (%s)", recPub.Code, recPub.Body.String())
	}
	var pub prPublishResponse
	if err := json.Unmarshal(recPub.Body.Bytes(), &pub); err != nil {
		t.Fatalf("decode publish: %v", err)
	}
	if !pub.Published || pushedSource != "feat/ord-168-cache" || pub.Provider != "gitlab" || pub.HeadSHA != expectedSHA {
		t.Fatalf("unexpected publish response: %+v pushedSource=%q", pub, pushedSource)
	}
	if pub.Delivery == nil || pub.Delivery.ID <= 0 || pub.Delivery.Status != "published" || pub.Delivery.PublishedAt == "" {
		t.Fatalf("unexpected publish delivery: %+v", pub.Delivery)
	}

	// 3. Subsequent preview reflects the persisted published delivery.
	recPrev2 := f.do(t, http.MethodGet, "/api/pr/preview?task="+f.taskKey+"&source=feat/ord-168-cache&target=develop", "operator", nil)
	if recPrev2.Code != http.StatusOK {
		t.Fatalf("GET /api/pr/preview after publish: got %d", recPrev2.Code)
	}
	var prev2 prPreviewResponse
	if err := json.Unmarshal(recPrev2.Body.Bytes(), &prev2); err != nil {
		t.Fatalf("decode preview2: %v", err)
	}
	if prev2.Delivery == nil || prev2.Delivery.Status != "published" || prev2.Delivery.HeadSHA != expectedSHA {
		t.Fatalf("expected published delivery in preview2, got %+v", prev2.Delivery)
	}
}

func TestPRPublishRealBareRemotePushAndRemoteMergeSync(t *testing.T) {
	f := setupPRPublishFixture(t, "develop")
	runPRTestGit(t, f.repo.Path, "switch", "-c", "feat/ord-200-sync")
	writePRTestFile(t, f.repo.Path, "sync.go", "package syncer\n")
	runPRTestGit(t, f.repo.Path, "add", "sync.go")
	runPRTestGit(t, f.repo.Path, "commit", "-m", "ORD-200: add syncer")
	expectedSHA := runPRTestGit(t, f.repo.Path, "rev-parse", "HEAD")

	// 1. Sync before publish returns not_found.
	recNotFound := f.do(t, http.MethodPost, "/api/pr/sync", "operator", map[string]any{
		"task":   f.taskKey,
		"source": "feat/ord-200-sync",
		"target": "develop",
	})
	if recNotFound.Code != http.StatusOK {
		t.Fatalf("sync before publish: got %d (%s)", recNotFound.Code, recNotFound.Body.String())
	}
	var nf prSyncResponse
	if err := json.Unmarshal(recNotFound.Body.Bytes(), &nf); err != nil || nf.Status != "not_found" || nf.Merged || nf.Delivery != nil {
		t.Fatalf("expected not_found sync response, got %+v err=%v", nf, err)
	}

	// 2. Real git push to local bare origin via POST /api/pr/publish.
	recPub := f.do(t, http.MethodPost, "/api/pr/publish", "operator", map[string]any{
		"task":       f.taskKey,
		"source":     "feat/ord-200-sync",
		"target":     "develop",
		"confirm_l4": true,
	})
	if recPub.Code != http.StatusOK {
		t.Fatalf("real publish: got %d (%s)", recPub.Code, recPub.Body.String())
	}
	remoteBranchSHA := runPRTestGit(t, f.bareDir, "rev-parse", "refs/heads/feat/ord-200-sync")
	if remoteBranchSHA != expectedSHA {
		t.Fatalf("bare origin branch SHA=%s, want %s", remoteBranchSHA, expectedSHA)
	}

	// 3. Sync before remote merge remains published.
	recPubSync := f.do(t, http.MethodPost, "/api/pr/sync", "operator", map[string]any{
		"task":   f.taskKey,
		"source": "feat/ord-200-sync",
		"target": "develop",
	})
	if recPubSync.Code != http.StatusOK {
		t.Fatalf("sync before merge: got %d (%s)", recPubSync.Code, recPubSync.Body.String())
	}
	var pubSync prSyncResponse
	if err := json.Unmarshal(recPubSync.Body.Bytes(), &pubSync); err != nil || pubSync.Status != "published" || pubSync.Merged || pubSync.Delivery == nil || pubSync.Delivery.Status != "published" {
		t.Fatalf("expected published sync response, got %+v err=%v", pubSync, err)
	}

	// 4. Simulate remote PR merge into develop on the bare origin via a second clone.
	serverDir := filepath.Join(t.TempDir(), "server")
	runPRTestGit(t, filepath.Dir(serverDir), "clone", f.bareDir, serverDir)
	runPRTestGit(t, serverDir, "checkout", "develop")
	runPRTestGit(t, serverDir, "merge", "--no-ff", "origin/feat/ord-200-sync", "-m", "Merge PR ORD-200")
	runPRTestGit(t, serverDir, "push", "origin", "develop")

	// 5. Sync after remote merge transitions delivery from published -> merged.
	recMerged := f.do(t, http.MethodPost, "/api/pr/sync", "operator", map[string]any{
		"task":   f.taskKey,
		"source": "feat/ord-200-sync",
		"target": "develop",
	})
	if recMerged.Code != http.StatusOK {
		t.Fatalf("sync after merge: got %d (%s)", recMerged.Code, recMerged.Body.String())
	}
	var mergedSync prSyncResponse
	if err := json.Unmarshal(recMerged.Body.Bytes(), &mergedSync); err != nil {
		t.Fatalf("decode merged sync: %v", err)
	}
	if mergedSync.Status != "merged" || !mergedSync.Merged || mergedSync.Delivery == nil || mergedSync.Delivery.Status != "merged" || mergedSync.Delivery.MergedAt == "" {
		t.Fatalf("expected merged sync response, got %+v", mergedSync)
	}

	// 6. Repeat sync is idempotent and stays merged.
	recAgain := f.do(t, http.MethodPost, "/api/pr/sync", "operator", map[string]any{
		"task":   f.taskKey,
		"source": "feat/ord-200-sync",
		"target": "develop",
	})
	if recAgain.Code != http.StatusOK {
		t.Fatalf("repeat sync: got %d (%s)", recAgain.Code, recAgain.Body.String())
	}
	var again prSyncResponse
	if err := json.Unmarshal(recAgain.Body.Bytes(), &again); err != nil || again.Status != "merged" || !again.Merged {
		t.Fatalf("expected idempotent merged sync, got %+v err=%v", again, err)
	}
}
