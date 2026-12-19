package desk

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/orchestration/integration"
	"vernier/internal/desk/project"
	"vernier/internal/gitcheck"
)

func runBranchTestGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=Tester",
		"GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=Tester",
		"GIT_COMMITTER_EMAIL=test@example.com",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func doBranchHTTP(t *testing.T, app *App, method, path, role string, body []byte) *httptest.ResponseRecorder {
	t.Helper()
	var rdr *bytes.Reader
	if body != nil {
		rdr = bytes.NewReader(body)
	} else {
		rdr = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, origin+path, rdr)
	req.Header.Set("X-VRN-Desk", "1")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	switch role {
	case "operator":
		req.Header.Set("Authorization", "Bearer "+app.OperatorToken())
	case "agent":
		req.Header.Set("X-VRN-Actor", "agent")
	}
	rec := httptest.NewRecorder()
	app.Handler(testHost).ServeHTTP(rec, req)
	return rec
}

func TestProjectBranchMigration032AndSearchChunksColumn(t *testing.T) {
	ctx := t.Context()
	pool, _ := initTempPGPool(t, "ctx-mig-032-")
	app := &App{db: pool}

	_, trace, err := migrationsFor(app).migrateWithTrace(ctx)
	if err != nil {
		t.Fatalf("migrateWithTrace: %v", err)
	}
	if !slices.Contains(trace, "032_project_branches.sql") {
		t.Fatalf("expected 032_project_branches.sql in migration trace, got %v", trace)
	}
	var hasBranchCol bool
	if err := pool.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM information_schema.columns
			WHERE table_schema = 'ctx_next'
			  AND table_name = 'search_chunks'
			  AND column_name = 'branch'
		)`).Scan(&hasBranchCol); err != nil || !hasBranchCol {
		t.Fatalf("expected search_chunks.branch column: has=%v err=%v", hasBranchCol, err)
	}
	var hasIdx bool
	if err := pool.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM pg_indexes
			WHERE schemaname = 'ctx_next'
			  AND tablename = 'search_chunks'
			  AND indexname = 'idx_search_chunks_repo_branch_sha'
		)`).Scan(&hasIdx); err != nil || !hasIdx {
		t.Fatalf("expected idx_search_chunks_repo_branch_sha index: has=%v err=%v", hasIdx, err)
	}
	assertRepeatMigrateNoop(t, ctx, app)
}

func TestProjectBranchGetAndValidation(t *testing.T) {
	dir, repo := newTempDeskDir(t, "ctx-branch-val-"), initTestGitRepo(t)
	runBranchTestGit(t, repo, "branch", "release/v1", "main")

	app := identityProject(t, dir, repo)
	defer app.Close()

	// Both operator and agent can read GET /api/project/branch.
	for _, role := range []string{"operator", "agent"} {
		rec := doBranchHTTP(t, app, http.MethodGet, "/api/project/branch", role, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /api/project/branch as %s: HTTP %d: %s", role, rec.Code, rec.Body.String())
		}
		var got ProjectBranchGetResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatalf("decode GET response: %v", err)
		}
		if got.BaseBranch != "main" || got.ActiveBranch != "main" || got.CheckoutBranch != "main" || got.CheckoutDirty {
			t.Fatalf("unexpected initial branch state: %+v", got)
		}
		if len(got.Branches) != 2 {
			t.Fatalf("expected 2 local branches, got %+v", got.Branches)
		}
	}

	// Agent role is forbidden from switching branches.
	rec := doBranchHTTP(t, app, http.MethodPost, "/api/project/branch", "agent", []byte(`{"branch":"release/v1"}`))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for agent POST /api/project/branch, got %d: %s", rec.Code, rec.Body.String())
	}

	// Reject unknown JSON fields and invalid branch names.
	for _, badBody := range []string{
		`{"branch":"release/v1","extra":true}`,
		`{"branch":""}`,
		`{"branch":"-bad"}`,
		`{"branch":"HEAD"}`,
		`{"branch":"refs/heads/main"}`,
		`{"branch":"bad..name"}`,
		`{"branch":"bad\nname"}`,
	} {
		badRec := doBranchHTTP(t, app, http.MethodPost, "/api/project/branch", "operator", []byte(badBody))
		if badRec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for body %s, got %d: %s", badBody, badRec.Code, badRec.Body.String())
		}
	}

	// Missing branch with create_from_base=false returns 404.
	missRec := doBranchHTTP(t, app, http.MethodPost, "/api/project/branch", "operator", []byte(`{"branch":"does-not-exist"}`))
	if missRec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for nonexistent branch, got %d: %s", missRec.Code, missRec.Body.String())
	}
}

func TestProjectBranchSwitchCreatePersistAndState(t *testing.T) {
	dir, repo := newTempDeskDir(t, "ctx-branch-"), initTestGitRepo(t)
	mainHead := runBranchTestGit(t, repo, "rev-parse", "refs/heads/main")
	runBranchTestGit(t, repo, "branch", "release/v1", "main")

	func() {
		app := identityProject(t, dir, repo)
		defer app.Close()

		// Switch to existing branch without touching checkout.
		swRec := doBranchHTTP(t, app, http.MethodPost, "/api/project/branch", "operator", []byte(`{"branch":"release/v1"}`))
		if swRec.Code != http.StatusOK {
			t.Fatalf("switch to release/v1 failed: HTTP %d: %s", swRec.Code, swRec.Body.String())
		}
		var swResp ProjectBranchSwitchResponse
		if err := json.Unmarshal(swRec.Body.Bytes(), &swResp); err != nil {
			t.Fatalf("decode switch response: %v", err)
		}
		if swResp.BaseBranch != "main" || swResp.ActiveBranch != "release/v1" || swResp.Created || swResp.CheckoutSynced || swResp.CheckoutBranch != "main" {
			t.Fatalf("unexpected switch response: %+v", swResp)
		}
		if activeRepo, ok := branchesFor(app).ActiveRepo(); !ok || activeRepo.Branch != "release/v1" {
			t.Fatalf("expected activeRepo().Branch == release/v1, got ok=%v repo=%+v", ok, activeRepo)
		}
		if gotHead := runBranchTestGit(t, repo, "symbolic-ref", "--short", "HEAD"); gotHead != "main" {
			t.Fatalf("checkout must stay on main, got %q", gotHead)
		}

		// Create new branch from base_branch without changing checkout.
		crRec := doBranchHTTP(t, app, http.MethodPost, "/api/project/branch", "operator", []byte(`{"branch":"feat/from-base","create_from_base":true}`))
		if crRec.Code != http.StatusOK {
			t.Fatalf("create_from_base failed: HTTP %d: %s", crRec.Code, crRec.Body.String())
		}
		var crResp ProjectBranchSwitchResponse
		if err := json.Unmarshal(crRec.Body.Bytes(), &crResp); err != nil {
			t.Fatalf("decode create response: %v", err)
		}
		if crResp.BaseBranch != "main" || crResp.ActiveBranch != "feat/from-base" || !crResp.Created || crResp.CheckoutSynced {
			t.Fatalf("unexpected create response: %+v", crResp)
		}
		if gotSHA := runBranchTestGit(t, repo, "rev-parse", "refs/heads/feat/from-base"); gotSHA != mainHead {
			t.Fatalf("new branch head=%s, want main head=%s", gotSHA, mainHead)
		}
		if gotHead := runBranchTestGit(t, repo, "symbolic-ref", "--short", "HEAD"); gotHead != "main" {
			t.Fatalf("create_from_base must not touch checkout, got %q", gotHead)
		}

		// Creating an already existing branch fails with 409.
		dupRec := doBranchHTTP(t, app, http.MethodPost, "/api/project/branch", "operator", []byte(`{"branch":"feat/from-base","create_from_base":true}`))
		if dupRec.Code != http.StatusConflict {
			t.Fatalf("expected 409 for duplicate create_from_base, got %d: %s", dupRec.Code, dupRec.Body.String())
		}

		// Reflected in GET /api/state.
		snap := identitySnapshot(t, app)
		if snap.BaseBranch != "main" || snap.ActiveBranch != "feat/from-base" || snap.CheckoutBranch != "main" || snap.CheckoutDirty {
			t.Fatalf("unexpected /api/state branch fields: base=%q active=%q checkout=%q dirty=%v",
				snap.BaseBranch, snap.ActiveBranch, snap.CheckoutBranch, snap.CheckoutDirty)
		}
	}()

	// Verify active_branch persists across restart.
	restarted := identityProject(t, dir, repo)
	defer restarted.Close()
	if branchesFor(restarted).BaseBranch() != "main" || branchesFor(restarted).ActiveBranch() != "feat/from-base" {
		t.Fatalf("expected persisted branches after restart, got base=%q active=%q",
			branchesFor(restarted).BaseBranch(), branchesFor(restarted).ActiveBranch())
	}
	snap := identitySnapshot(t, restarted)
	if snap.BaseBranch != "main" || snap.ActiveBranch != "feat/from-base" {
		t.Fatalf("expected persisted branches in /api/state after restart, got base=%q active=%q",
			snap.BaseBranch, snap.ActiveBranch)
	}
}

func TestProjectBranchSyncCheckoutCleanDirtyAndWorktree(t *testing.T) {
	dir, repo := newTempDeskDir(t, "ctx-sync-"), initTestGitRepo(t)
	runBranchTestGit(t, repo, "branch", "feat/clean", "main")
	runBranchTestGit(t, repo, "branch", "feat/dirty", "main")
	runBranchTestGit(t, repo, "branch", "feat/wt", "main")

	app := identityProject(t, dir, repo)
	defer app.Close()

	// 1. Clean checkout: sync_checkout=true switches repo.Path to feat/clean.
	rec := doBranchHTTP(t, app, http.MethodPost, "/api/project/branch", "operator", []byte(`{"branch":"feat/clean","sync_checkout":true}`))
	if rec.Code != http.StatusOK {
		t.Fatalf("clean sync_checkout failed: HTTP %d: %s", rec.Code, rec.Body.String())
	}
	var cleanResp ProjectBranchSwitchResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &cleanResp); err != nil {
		t.Fatalf("decode clean sync response: %v", err)
	}
	if !cleanResp.CheckoutSynced || cleanResp.CheckoutSkipReason != "" || cleanResp.CheckoutBranch != "feat/clean" || cleanResp.ActiveBranch != "feat/clean" {
		t.Fatalf("unexpected clean sync response: %+v", cleanResp)
	}
	if gotHead := runBranchTestGit(t, repo, "symbolic-ref", "--short", "HEAD"); gotHead != "feat/clean" {
		t.Fatalf("expected main checkout switched to feat/clean, got %q", gotHead)
	}

	// 2. Dirty checkout: active_branch updates in PG17, dirty file stays untouched, skip_reason=dirty_checkout.
	readmePath := filepath.Join(repo, "README.md")
	dirtyContent := "dirty local edit\n"
	if err := os.WriteFile(readmePath, []byte(dirtyContent), 0644); err != nil {
		t.Fatal(err)
	}
	snapDirty := identitySnapshot(t, app)
	if !snapDirty.CheckoutDirty || snapDirty.CheckoutBranch != "feat/clean" {
		t.Fatalf("expected checkout_dirty=true on feat/clean in /api/state, got branch=%q dirty=%v",
			snapDirty.CheckoutBranch, snapDirty.CheckoutDirty)
	}

	recDirty := doBranchHTTP(t, app, http.MethodPost, "/api/project/branch", "operator", []byte(`{"branch":"feat/dirty","sync_checkout":true}`))
	if recDirty.Code != http.StatusOK {
		t.Fatalf("dirty sync_checkout must still succeed for active_branch: HTTP %d: %s", recDirty.Code, recDirty.Body.String())
	}
	var dirtyResp ProjectBranchSwitchResponse
	if err := json.Unmarshal(recDirty.Body.Bytes(), &dirtyResp); err != nil {
		t.Fatalf("decode dirty sync response: %v", err)
	}
	if dirtyResp.ActiveBranch != "feat/dirty" || dirtyResp.CheckoutSynced || dirtyResp.CheckoutSkipReason != "dirty_checkout" || dirtyResp.CheckoutBranch != "feat/clean" {
		t.Fatalf("unexpected dirty sync response: %+v", dirtyResp)
	}
	rawReadme, err := os.ReadFile(readmePath)
	if err != nil || string(rawReadme) != dirtyContent {
		t.Fatalf("dirty file must remain untouched: content=%q err=%v", string(rawReadme), err)
	}
	if gotHead := runBranchTestGit(t, repo, "symbolic-ref", "--short", "HEAD"); gotHead != "feat/clean" {
		t.Fatalf("dirty checkout must stay on feat/clean, got %q", gotHead)
	}

	// Clean up dirty modification before worktree test.
	runBranchTestGit(t, repo, "checkout", "--", "README.md")

	// 3. Target branch checked out in a linked worktree: active_branch updates, skip_reason=branch_in_worktree.
	wtDir := filepath.Join(t.TempDir(), "wt-feat")
	runBranchTestGit(t, repo, "worktree", "add", wtDir, "feat/wt")
	t.Cleanup(func() {
		_ = exec.Command("git", "-C", repo, "worktree", "remove", "--force", wtDir).Run()
	})

	recWT := doBranchHTTP(t, app, http.MethodPost, "/api/project/branch", "operator", []byte(`{"branch":"feat/wt","sync_checkout":true}`))
	if recWT.Code != http.StatusOK {
		t.Fatalf("worktree sync_checkout must still succeed for active_branch: HTTP %d: %s", recWT.Code, recWT.Body.String())
	}
	var wtResp ProjectBranchSwitchResponse
	if err := json.Unmarshal(recWT.Body.Bytes(), &wtResp); err != nil {
		t.Fatalf("decode worktree sync response: %v", err)
	}
	if wtResp.ActiveBranch != "feat/wt" || wtResp.CheckoutSynced || wtResp.CheckoutSkipReason != "branch_in_worktree" || wtResp.CheckoutBranch != "feat/clean" {
		t.Fatalf("unexpected worktree sync response: %+v", wtResp)
	}
	if gotHead := runBranchTestGit(t, repo, "symbolic-ref", "--short", "HEAD"); gotHead != "feat/clean" {
		t.Fatalf("checkout must stay on feat/clean when target is in linked worktree, got %q", gotHead)
	}
}

func setupDivergedFeatureBranch(t *testing.T, repo, branch string) string {
	t.Helper()
	runBranchTestGit(t, repo, "switch", "-c", branch)
	if err := os.WriteFile(filepath.Join(repo, "base_work.txt"), []byte("work base\n"), 0644); err != nil {
		t.Fatal(err)
	}
	runBranchTestGit(t, repo, "add", "base_work.txt")
	runBranchTestGit(t, repo, "commit", "-m", "feat: branch base commit")
	branchHead := runBranchTestGit(t, repo, "rev-parse", "HEAD")

	runBranchTestGit(t, repo, "switch", "main")
	if err := os.WriteFile(filepath.Join(repo, "main_only.txt"), []byte("main advance\n"), 0644); err != nil {
		t.Fatal(err)
	}
	runBranchTestGit(t, repo, "add", "main_only.txt")
	runBranchTestGit(t, repo, "commit", "-m", "chore: advance main")
	return branchHead
}

func TestProjectBranchRunStartSubmitOnActiveBranch(t *testing.T) {
	dir, repo := newTempDeskDir(t, "ctx-branch-run-"), initTestGitRepo(t)
	featHead := setupDivergedFeatureBranch(t, repo, "feat/work")

	app := identityProject(t, dir, repo)
	defer app.Close()

	swRec := doBranchHTTP(t, app, http.MethodPost, "/api/project/branch", "operator", []byte(`{"branch":"feat/work"}`))
	if swRec.Code != http.StatusOK {
		t.Fatalf("switch to feat/work failed: HTTP %d: %s", swRec.Code, swRec.Body.String())
	}

	c := &client{handler: app.Handler(testHost)}
	c.read(t)
	taskID := c.post(t, Command{Action: "create", Repo: app.project, Title: "Работа в активной ветке"}, 200)
	c.post(t, Command{Action: "plan", Task: taskID, Rows: []Criteria{{Text: "Изменить work.txt", Paths: []string{"work.txt"}}}}, 200)
	c.post(t, Command{Action: "approve", ID: c.Tasks[len(c.Tasks)-1].Request}, 200)

	// (a) Attempting start directly on the task's target branch (feat/work) must be rejected by WorktreeHead.
	wtTarget := filepath.Join(t.TempDir(), "wt-target")
	runBranchTestGit(t, repo, "worktree", "add", wtTarget, "feat/work")
	t.Cleanup(func() {
		_ = exec.Command("git", "-C", repo, "worktree", "remove", "--force", wtTarget).Run()
	})
	badStart := Command{
		Rev: c.Rev, Action: "start", Task: taskID, Part: "R1",
		Root: project.CanonicalPath(wtTarget), Branch: "feat/work", SHA: featHead,
	}
	badRec := postFeature(c.handler, badStart)
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 when starting directly on task target branch feat/work, got %d: %s", badRec.Code, badRec.Body.String())
	}

	// (b) Start and submit from a separate worktree branched from feat/work must succeed (200 OK).
	wtWork := filepath.Join(t.TempDir(), "wt-work-r1")
	runBranchTestGit(t, repo, "worktree", "add", "-b", "feat/work-r1", wtWork, "feat/work")
	t.Cleanup(func() {
		_ = exec.Command("git", "-C", repo, "worktree", "remove", "--force", wtWork).Run()
	})
	wtWorkCanonical := project.CanonicalPath(wtWork)
	startCmd := Command{
		Rev: c.Rev, Action: "start", Task: taskID, Part: "R1",
		Root: wtWorkCanonical, Branch: "feat/work-r1", SHA: featHead,
	}
	startRec := postFeature(c.handler, startCmd)
	runID := acceptedAction(t, startRec).Run
	if runID == 0 {
		t.Fatal("expected non-zero run id on active branch start")
	}
	c.read(t)

	if err := os.WriteFile(filepath.Join(wtWork, "work.txt"), []byte("done on feat/work\n"), 0644); err != nil {
		t.Fatal(err)
	}
	runBranchTestGit(t, wtWork, "add", "work.txt")
	runBranchTestGit(t, wtWork, "commit", "-m", "feat: implement work")
	tipSHA := runBranchTestGit(t, wtWork, "rev-parse", "HEAD")

	c.post(t, Command{
		Action: "submit", Task: taskID, Part: "R1", Run: runID,
		Root: wtWorkCanonical, Branch: "feat/work-r1", SHA: tipSHA, Body: "выполнено в feat/work",
	}, 200)
}

func TestProjectBranchPlanCheckOnActiveBranch(t *testing.T) {
	dir, repo := newTempDeskDir(t, "ctx-branch-pc-"), initTestGitRepo(t)
	featHead := setupDivergedFeatureBranch(t, repo, "feat/work")

	app := identityProject(t, dir, repo)
	defer app.Close()

	swRec := doBranchHTTP(t, app, http.MethodPost, "/api/project/branch", "operator", []byte(`{"branch":"feat/work"}`))
	if swRec.Code != http.StatusOK {
		t.Fatalf("switch to feat/work failed: HTTP %d: %s", swRec.Code, swRec.Body.String())
	}

	wtCheck := filepath.Join(t.TempDir(), "wt-plan-check")
	runBranchTestGit(t, repo, "worktree", "add", "-b", "feat/work-check", wtCheck, "feat/work")
	t.Cleanup(func() {
		_ = exec.Command("git", "-C", repo, "worktree", "remove", "--force", wtCheck).Run()
	})
	if err := os.WriteFile(filepath.Join(wtCheck, "work.txt"), []byte("plan check content\n"), 0644); err != nil {
		t.Fatal(err)
	}
	runBranchTestGit(t, wtCheck, "add", "work.txt")
	runBranchTestGit(t, wtCheck, "commit", "-m", "feat: plan check commit")
	tipSHA := runBranchTestGit(t, wtCheck, "rev-parse", "HEAD")

	c := &client{handler: app.Handler(testHost)}
	c.read(t)
	taskID := c.post(t, Command{Action: "create", Repo: app.project, Title: "Сверка на ветке"}, 200)
	c.post(t, Command{Action: "plan", Task: taskID, Rows: []Criteria{{Text: "Проверить work.txt", Paths: []string{"work.txt"}}}}, 200)
	reqID := c.Tasks[len(c.Tasks)-1].Request

	var ref string
	if err := app.db.QueryRow(t.Context(), "select artifact_ref from review_request where id=$1", reqID).Scan(&ref); err != nil {
		t.Fatal(err)
	}

	path := fmt.Sprintf("/api/plan-check/%d?plan=1&part=1&base=%s&sha=%s&ref=%s", reqID, featHead, tipSHA, url.QueryEscape(ref))
	rec := doBranchHTTP(t, app, http.MethodGet, path, "operator", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s: expected 200 OK, got %d: %s", path, rec.Code, rec.Body.String())
	}
	var report gitcheck.PlanCheck
	if err := json.Unmarshal(rec.Body.Bytes(), &report); err != nil {
		t.Fatalf("decode plan-check report: %v", err)
	}
	if report.Changed != 1 || len(report.Outside) != 0 || report.SHA != tipSHA {
		t.Fatalf("unexpected plan-check report: %+v", report)
	}
}

func TestProjectBranchResolveDispatchRepo(t *testing.T) {
	dir, repo := newTempDeskDir(t, "ctx-branch-disp-"), initTestGitRepo(t)
	runBranchTestGit(t, repo, "branch", "feat/work", "main")

	app := identityProject(t, dir, repo)
	defer app.Close()

	swRec := doBranchHTTP(t, app, http.MethodPost, "/api/project/branch", "operator", []byte(`{"branch":"feat/work"}`))
	if swRec.Code != http.StatusOK {
		t.Fatalf("switch to feat/work failed: HTTP %d: %s", swRec.Code, swRec.Body.String())
	}

	sup := NewDeskCoordinatorSupervisor(app)
	for _, repoKey := range []string{app.project, ""} {
		got, err := sup.ResolveDispatchRepo(repoKey)
		if err != nil {
			t.Fatalf("resolveDispatchRepo(%q) error: %v", repoKey, err)
		}
		if got.Branch != "feat/work" {
			t.Fatalf("resolveDispatchRepo(%q).Branch = %q, want feat/work", repoKey, got.Branch)
		}
	}
}

func TestProjectBranchChiefScheduleExcludesOtherBranch(t *testing.T) {
	dir, repo := newTempDeskDir(t, "ctx-branch-chief-"), initTestGitRepo(t)
	runBranchTestGit(t, repo, "branch", "feat/work", "main")

	app := identityProject(t, dir, repo)
	defer app.Close()

	c := &client{handler: app.Handler(testHost)}
	c.read(t)
	mainTask := c.post(t, Command{Action: "create", Repo: app.project, Title: "Задача main"}, 200)
	mainKey := fmt.Sprintf("VRN-%d", c.Tasks[len(c.Tasks)-1].Number)
	c.post(t, Command{Action: "plan", Task: mainTask, Rows: []Criteria{{Text: "main", Paths: []string{"main.txt"}}}}, 200)
	c.post(t, Command{Action: "approve", ID: c.Tasks[len(c.Tasks)-1].Request}, 200)

	if rec := doBranchHTTP(t, app, http.MethodPost, "/api/project/branch", "operator", []byte(`{"branch":"feat/work"}`)); rec.Code != http.StatusOK {
		t.Fatalf("switch to feat/work failed: HTTP %d: %s", rec.Code, rec.Body.String())
	}
	c.read(t)
	featTask := c.post(t, Command{Action: "create", Repo: app.project, Title: "Задача feat"}, 200)
	featKey := fmt.Sprintf("VRN-%d", c.Tasks[len(c.Tasks)-1].Number)
	c.post(t, Command{Action: "plan", Task: featTask, Rows: []Criteria{{Text: "feat", Paths: []string{"feat.txt"}}}}, 200)
	c.post(t, Command{Action: "approve", ID: c.Tasks[len(c.Tasks)-1].Request}, 200)

	report, err := (app.coordination().ChiefEngine()).ComputeScheduleReport(t.Context())
	if err != nil {
		t.Fatalf("computeScheduleReport error: %v", err)
	}
	var featCompat, mainMismatch bool
	for _, p := range report.Compatible {
		if p.Task == mainKey {
			t.Fatalf("main-branch task %s must not be in Chief schedule.compatible when active_branch=feat/work", mainKey)
		}
		if p.Task == featKey {
			featCompat = true
		}
	}
	for _, w := range report.Waiting {
		if w.Task == mainKey {
			for _, r := range w.Reasons {
				if r.Code == "branch_mismatch" {
					mainMismatch = true
				}
			}
		}
	}
	if !featCompat || !mainMismatch {
		t.Fatalf("unexpected Chief schedule report: featCompat=%v mainMismatch=%v compat=%+v waiting=%+v", featCompat, mainMismatch, report.Compatible, report.Waiting)
	}
}

func TestProjectBranchMergePrewarmPrepareAndReturn(t *testing.T) {
	dir, repo := newTempDeskDir(t, "ctx-branch-mpr-"), initTestGitRepo(t)
	featHead := setupDivergedFeatureBranch(t, repo, "feat/work")

	app := identityProject(t, dir, repo)
	defer app.Close()

	if rec := doBranchHTTP(t, app, http.MethodPost, "/api/project/branch", "operator", []byte(`{"branch":"feat/work"}`)); rec.Code != http.StatusOK {
		t.Fatalf("switch to feat/work failed: HTTP %d: %s", rec.Code, rec.Body.String())
	}
	c := &client{handler: app.Handler(testHost)}
	c.read(t)
	taskID := c.post(t, Command{Action: "create", Repo: app.project, Title: "Prewarm и return_merge на ветке"}, 200)
	c.post(t, Command{Action: "plan", Task: taskID, Rows: []Criteria{{Text: "work.txt", Paths: []string{"work.txt"}}}}, 200)
	c.post(t, Command{Action: "approve", ID: c.Tasks[len(c.Tasks)-1].Request}, 200)

	wtWork := filepath.Join(t.TempDir(), "wt-mpr-r1")
	runBranchTestGit(t, repo, "worktree", "add", "-b", "feat/mpr-r1", wtWork, "feat/work")
	t.Cleanup(func() { _ = exec.Command("git", "-C", repo, "worktree", "remove", "--force", wtWork).Run() })
	wtCanonical := project.CanonicalPath(wtWork)
	runID := acceptedAction(t, postFeature(c.handler, Command{
		Rev: c.Rev, Action: "start", Task: taskID, Part: "R1", Root: wtCanonical, Branch: "feat/mpr-r1", SHA: featHead,
	})).Run
	c.read(t)
	if err := os.WriteFile(filepath.Join(wtWork, "work.txt"), []byte("done\n"), 0644); err != nil {
		t.Fatal(err)
	}
	runBranchTestGit(t, wtWork, "add", "work.txt")
	runBranchTestGit(t, wtWork, "commit", "-m", "feat: work")
	tipSHA := runBranchTestGit(t, wtWork, "rev-parse", "HEAD")
	c.post(t, Command{Action: "submit", Task: taskID, Part: "R1", Run: runID, Root: wtCanonical, Branch: "feat/mpr-r1", SHA: tipSHA, Body: "готово"}, 200)

	// Advance feat/work so integration requires a 3-way merge check against feat/work.
	runBranchTestGit(t, repo, "switch", "feat/work")
	if err := os.WriteFile(filepath.Join(repo, "feat_adv.txt"), []byte("adv\n"), 0644); err != nil {
		t.Fatal(err)
	}
	runBranchTestGit(t, repo, "add", "feat_adv.txt")
	runBranchTestGit(t, repo, "commit", "-m", "feat: advance feat/work")
	featTargetHead := runBranchTestGit(t, repo, "rev-parse", "HEAD")
	runBranchTestGit(t, repo, "switch", "main")

	evalLog := filepath.Join(t.TempDir(), "prewarm.log")
	t.Setenv("VRN_TEST_PREWARM_LOG", evalLog)
	t.Setenv("VRN_MERGE_CHECKS", `{"*":"test -f work.txt && test -f feat_adv.txt && echo warm >> \"$VRN_TEST_PREWARM_LOG\""}`)
	c.post(t, Command{Action: "approve", ID: c.Tasks[len(c.Tasks)-1].Parts[0].Request}, 200)

	app.mergeService().RunMergePrewarmPass(t.Context(), integration.Trigger{Reason: "test", TaskID: taskID})
	rawLog, err := os.ReadFile(evalLog)
	if err != nil || !strings.Contains(string(rawLog), "warm") {
		t.Fatalf("expected merge prewarm on feat/work to evaluate 3-way merge: err=%v log=%q", err, string(rawLog))
	}

	baseRepo := app.repos[app.project]
	badPrep, err := app.mergeService().PrepareMerge(t.Context(), integration.MergeRequest{
		Rev: c.Rev, Repo: app.project, Source: "feat/mpr-r1", Target: "main", SHA: tipSHA, TargetHead: featTargetHead,
	}, baseRepo)
	if err != nil || badPrep.HasPlan {
		t.Fatalf("prepareMerge with wrong target must not match plan: hasPlan=%v err=%v", badPrep.HasPlan, err)
	}
	okPrep, err := app.mergeService().PrepareMerge(t.Context(), integration.MergeRequest{
		Rev: c.Rev, Repo: app.project, Source: "feat/mpr-r1", Target: "feat/work", SHA: tipSHA, TargetHead: featTargetHead,
	}, baseRepo)
	if err != nil || !okPrep.HasPlan || okPrep.Plan.Target != "feat/work" || okPrep.Suite.ID == "" {
		t.Fatalf("prepareMerge on feat/work failed: prep=%+v err=%v", okPrep, err)
	}

	// Resolve pending merge_due task solely by SHA on active_branch=feat/work.
	var resolvedTask string
	if err := pgx.BeginFunc(t.Context(), app.db, func(tx pgx.Tx) error {
		var rErr error
		resolvedTask, _, rErr = (app.transactions().NewWork(t.Context(), tx)).ResolveReturnMergeTask(Command{Action: "return_merge", SHA: tipSHA}, "", "", tipSHA)
		return rErr
	}); err != nil || resolvedTask != taskID {
		t.Fatalf("resolveReturnMergeTask on feat/work: task=%q err=%v, want %q", resolvedTask, err, taskID)
	}
	if got := c.post(t, Command{Action: "return_merge", Task: taskID, SHA: tipSHA, Body: "Доработать на feat/work"}, 200); got != taskID {
		t.Fatalf("return_merge on feat/work task=%q, want %q", got, taskID)
	}
}
