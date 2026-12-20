package delivery_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"vernier/internal/desk/integrations"
	"vernier/internal/gitcheck"
)

type prSeedTaskSpec struct {
	UUID         string
	Title        string
	ItemBranch   string
	ProofBranch  string
	ReviewedSHA  string
	ObservedHead string
	Scenarios    []gitcheck.PRPreviewCheck
	RunChecks    []gitcheck.PRPreviewCheck
}

func seedPRBranchTask(t *testing.T, f prPublishTestFixture, spec prSeedTaskSpec) string {
	t.Helper()
	ctx := t.Context()
	pool := f.app.db
	mustExec(t, ctx, pool, "INSERT INTO ctx_next.task(id, kind, title, owner_id) VALUES ($1, 'work', $2, 'tester')", spec.UUID, spec.Title)
	var num int
	if err := pool.QueryRow(ctx, "INSERT INTO ctx_next.item(task_id, repo, branch) VALUES ($1, $2, $3) RETURNING number", spec.UUID, f.repo.Key, spec.ItemBranch).Scan(&num); err != nil {
		t.Fatalf("insert item: %v", err)
	}
	mustExec(t, ctx, pool, "INSERT INTO ctx_next.criterion(task_id, code, revision, meaning) VALUES ($1, 'R1', 1, 'branch PR task')", spec.UUID)
	mustExec(t, ctx, pool, "INSERT INTO ctx_next.plan(task_id, rev, body_ref) VALUES ($1, 1, $2)", spec.UUID, "sha256:plan-"+spec.UUID)
	mustExec(t, ctx, pool, "INSERT INTO ctx_next.plan_part(task_id, plan_rev, part, target_branches) VALUES ($1, 1, 'R1', $2::jsonb)", spec.UUID, fmt.Sprintf(`{"%s":"%s"}`, f.repo.Key, spec.ProofBranch))
	mustExec(t, ctx, pool, "INSERT INTO ctx_next.part_criterion(task_id, plan_rev, part, code, revision) VALUES ($1, 1, 'R1', 'R1', 1)", spec.UUID)

	var planReqID int64
	if err := pool.QueryRow(ctx, "INSERT INTO ctx_next.review_request(task_id, plan_rev, part, reviewer, requested_by, artifact_ref) VALUES ($1, 1, NULL, 'operator', 'agent', $2) RETURNING id", spec.UUID, "sha256:plan-"+spec.UUID).Scan(&planReqID); err != nil {
		t.Fatalf("insert plan request: %v", err)
	}
	mustExec(t, ctx, pool, "INSERT INTO ctx_next.decision(request_id, actor_id, verdict) VALUES ($1, 'operator', 'approve')", planReqID)

	var subReqID int64
	if err := pool.QueryRow(ctx, "INSERT INTO ctx_next.review_request(task_id, plan_rev, part, reviewer, requested_by, artifact_ref, commits) VALUES ($1, 1, 'R1', 'operator', 'agent', $2, $3::jsonb) RETURNING id", spec.UUID, "sha256:sub-"+spec.UUID, fmt.Sprintf(`{"%s":"%s"}`, f.repo.Key, spec.ReviewedSHA)).Scan(&subReqID); err != nil {
		t.Fatalf("insert submit request: %v", err)
	}
	mustExec(t, ctx, pool, "INSERT INTO ctx_next.decision(request_id, actor_id, verdict) VALUES ($1, 'operator', 'approve')", subReqID)

	obsHead := spec.ObservedHead
	if obsHead == "" {
		obsHead = spec.ReviewedSHA
	}
	mustExec(t, ctx, pool, "INSERT INTO ctx_next.git_proof(request_id, repo, branch, reviewed_commit, observed_head, evidence_ref) VALUES ($1, $2, $3, $4, $5, $6)", subReqID, f.repo.Key, spec.ProofBranch, spec.ReviewedSHA, obsHead, "sha256:proof-"+spec.UUID)

	for idx, sc := range spec.Scenarios {
		status := "failed"
		if sc.Passed {
			status = "passed"
		}
		mustExec(t, ctx, pool, "INSERT INTO ctx_next.review_scenario_evidence(request_id, position, scenario, required, executed_test, status, code_sha, tree_sha, run_report) VALUES ($1, $2, $3, true, 'go test', $4, $5, $5, 'ok')", subReqID, idx, sc.Name, status, spec.ReviewedSHA)
	}
	if len(spec.RunChecks) > 0 {
		var runID int64
		if err := pool.QueryRow(ctx, "INSERT INTO ctx_next.work_run(task_id, plan_rev, part, root, branch, base_sha, ended_at, outcome, request_id) VALUES ($1, 1, 'R1', $2, $3, $4, clock_timestamp(), 'submitted', $5) RETURNING id", spec.UUID, "/tmp/wt-"+spec.UUID, "work/"+spec.UUID[:8], spec.ReviewedSHA, subReqID).Scan(&runID); err != nil {
			t.Fatalf("insert work_run: %v", err)
		}
		for _, rc := range spec.RunChecks {
			mustExec(t, ctx, pool, "INSERT INTO ctx_next.run_check_outcome(run_id, task_id, plan_rev, part, check_key, code_sha, passed, evidence_ref) VALUES ($1, $2, 1, 'R1', $3, $4, $5, $6)", runID, spec.UUID, rc.Name, spec.ReviewedSHA, rc.Passed, "sha256:chk-"+spec.UUID)
		}
	}
	return fmt.Sprintf("VRN-%d", num)
}

func TestPRBranchMigration033AndIdempotency(t *testing.T) {
	ctx := t.Context()
	pool, _ := initTempPGPool(t, "ctx-pr-mig033-")
	app := &App{db: pool}
	_, trace, err := migrationsFor(app).migrateWithTrace(ctx)
	if err != nil {
		t.Fatalf("migrateWithTrace: %v", err)
	}
	if !slices.Contains(trace, "033_pr_delivery_tasks.sql") {
		t.Fatalf("expected 033_pr_delivery_tasks.sql in trace, got %v", trace)
	}
	assertTablesExist(t, ctx, pool, "ctx_next.pr_deliveries", "ctx_next.pr_delivery_tasks")
	assertRepeatMigrateNoop(t, ctx, app)
}

func TestPRBranchMultiTaskPreviewAndPublish(t *testing.T) {
	f := setupPRPublishFixture(t, "dev")
	runPRTestGit(t, f.repo.Path, "remote", "set-url", "origin", f.bareDir)
	devInitialSHA := runPRTestGit(t, f.repo.Path, "rev-parse", "refs/heads/dev")

	// Seed an unrelated task already on dev (must not leak into feat branch preview).
	taskOnDev := seedPRBranchTask(t, f, prSeedTaskSpec{
		UUID: "10000000-0000-0000-0000-000000000001", Title: "Base dev baseline",
		ItemBranch: "dev", ProofBranch: "dev", ReviewedSHA: devInitialSHA,
		Scenarios: []gitcheck.PRPreviewCheck{{Name: "go test ./base", Passed: true}},
	})

	// Create active working branch feat/ord-168-payments over base branch dev.
	const branch = "feat/ord-168-payments"
	runPRTestGit(t, f.repo.Path, "switch", "-c", branch)
	branchesFor(f.app).SetBranchMirror("dev", branch)

	writePRTestFile(t, f.repo.Path, "payments.go", "package payments\n")
	runPRTestGit(t, f.repo.Path, "add", "payments.go")
	runPRTestGit(t, f.repo.Path, "commit", "-m", "feat(payments): add payment router")
	sha1 := runPRTestGit(t, f.repo.Path, "rev-parse", "HEAD")

	writePRTestFile(t, f.repo.Path, "ledger.go", "package payments\n")
	runPRTestGit(t, f.repo.Path, "add", "ledger.go")
	runPRTestGit(t, f.repo.Path, "commit", "-m", "feat(ledger): add settlement ledger")
	sha2 := runPRTestGit(t, f.repo.Path, "rev-parse", "HEAD")

	task1 := seedPRBranchTask(t, f, prSeedTaskSpec{
		UUID: "10000000-0000-0000-0000-000000000002", Title: "Add payment router",
		ItemBranch: branch, ProofBranch: branch, ReviewedSHA: sha1, ObservedHead: sha1,
		Scenarios: []gitcheck.PRPreviewCheck{{Name: "go test -race ./payments", Passed: true}},
	})
	task2 := seedPRBranchTask(t, f, prSeedTaskSpec{
		UUID: "10000000-0000-0000-0000-000000000003", Title: "Add settlement ledger",
		ItemBranch: branch, ProofBranch: branch, ReviewedSHA: sha2, ObservedHead: sha2,
		Scenarios: []gitcheck.PRPreviewCheck{{Name: "go test -race ./ledger", Passed: true}},
		RunChecks: []gitcheck.PRPreviewCheck{{Name: "golangci-lint", Passed: true}},
	})

	// Preview omitting source/target/task defaults to active_branch -> base_branch in branch mode.
	recPrev := f.do(t, http.MethodGet, "/api/pr/preview", "operator", nil)
	if recPrev.Code != http.StatusOK {
		t.Fatalf("GET /api/pr/preview: HTTP %d: %s", recPrev.Code, recPrev.Body.String())
	}
	var prev prPreviewResponse
	if err := json.Unmarshal(recPrev.Body.Bytes(), &prev); err != nil {
		t.Fatalf("decode preview: %v", err)
	}
	if prev.Source != branch || prev.Target != "dev" || prev.Ahead != 2 || prev.Behind != 0 {
		t.Fatalf("unexpected preview branch stats: %+v", prev)
	}
	gotTaskKeys := integrations.TaskKeys(prev.Tasks)
	if !slices.Equal(gotTaskKeys, []string{task1, task2}) {
		t.Fatalf("preview tasks=%v, want [%s %s] (must exclude %s)", gotTaskKeys, task1, task2, taskOnDev)
	}
	if len(prev.Checks) != 3 {
		t.Fatalf("expected 3 aggregated checks, got %+v", prev.Checks)
	}
	if !strings.HasPrefix(prev.Title, "ORD-168:") || !strings.Contains(prev.Title, "2 tasks") {
		t.Fatalf("unexpected multi-task title: %q", prev.Title)
	}
	for _, want := range []string{task1, task2, "Add payment router", "Add settlement ledger", "go test -race ./payments", "go test -race ./ledger", "golangci-lint"} {
		if !strings.Contains(prev.Description, want) {
			t.Fatalf("description missing %q:\n%s", want, prev.Description)
		}
	}
	if prev.Delivery != nil {
		t.Fatalf("expected nil delivery before publish, got %+v", prev.Delivery)
	}

	// Publish in branch mode without explicit source/target pushes active_branch without touching dev.
	recPub := f.do(t, http.MethodPost, "/api/pr/publish", "operator", map[string]any{
		"mode":       "branch",
		"confirm_l4": true,
	})
	if recPub.Code != http.StatusOK {
		t.Fatalf("POST /api/pr/publish: HTTP %d: %s", recPub.Code, recPub.Body.String())
	}
	var pub prPublishResponse
	if err := json.Unmarshal(recPub.Body.Bytes(), &pub); err != nil {
		t.Fatalf("decode publish: %v", err)
	}
	if !pub.Published || pub.HeadSHA != sha2 || pub.Delivery == nil || pub.Delivery.Status != "published" {
		t.Fatalf("unexpected publish response: %+v", pub)
	}
	if !slices.Equal(integrations.TaskKeys(pub.Delivery.Tasks), []string{task1, task2}) {
		t.Fatalf("delivery.tasks=%+v, want [%s %s]", pub.Delivery.Tasks, task1, task2)
	}
	if remoteSHA := runPRTestGit(t, f.bareDir, "rev-parse", "refs/heads/"+branch); remoteSHA != sha2 {
		t.Fatalf("remote %s SHA=%s, want %s", branch, remoteSHA, sha2)
	}
	if devAfter := runPRTestGit(t, f.repo.Path, "rev-parse", "refs/heads/dev"); devAfter != devInitialSHA {
		t.Fatalf("local dev mutated: got %s, want %s", devAfter, devInitialSHA)
	}
	assertRowInt(t, t.Context(), f.app.db, "SELECT count(*) FROM ctx_next.pr_deliveries", 1)
	assertRowInt(t, t.Context(), f.app.db, "SELECT count(*) FROM ctx_next.pr_delivery_tasks", 2)
}

func TestPRBranchRepublishAddsNewTaskWithoutDuplicates(t *testing.T) {
	f := setupPRPublishFixture(t, "dev")
	const branch = "feat/multi-repub"
	runPRTestGit(t, f.repo.Path, "switch", "-c", branch)
	branchesFor(f.app).SetBranchMirror("dev", branch)

	writePRTestFile(t, f.repo.Path, "t1.go", "package t1\n")
	runPRTestGit(t, f.repo.Path, "add", "t1.go")
	runPRTestGit(t, f.repo.Path, "commit", "-m", "feat: task 1")
	sha1 := runPRTestGit(t, f.repo.Path, "rev-parse", "HEAD")

	writePRTestFile(t, f.repo.Path, "t2.go", "package t2\n")
	runPRTestGit(t, f.repo.Path, "add", "t2.go")
	runPRTestGit(t, f.repo.Path, "commit", "-m", "feat: task 2")
	sha2 := runPRTestGit(t, f.repo.Path, "rev-parse", "HEAD")

	task1 := seedPRBranchTask(t, f, prSeedTaskSpec{
		UUID: "20000000-0000-0000-0000-000000000001", Title: "First task",
		ItemBranch: branch, ProofBranch: branch, ReviewedSHA: sha1,
		Scenarios: []gitcheck.PRPreviewCheck{{Name: "go test ./t1", Passed: true}},
	})
	task2 := seedPRBranchTask(t, f, prSeedTaskSpec{
		UUID: "20000000-0000-0000-0000-000000000002", Title: "Second task",
		ItemBranch: branch, ProofBranch: branch, ReviewedSHA: sha2,
		Scenarios: []gitcheck.PRPreviewCheck{{Name: "go test ./t2", Passed: true}},
	})

	rec1 := f.do(t, http.MethodPost, "/api/pr/publish", "operator", map[string]any{
		"source": branch, "target": "dev", "mode": "branch", "confirm_l4": true,
	})
	if rec1.Code != http.StatusOK {
		t.Fatalf("first publish: HTTP %d: %s", rec1.Code, rec1.Body.String())
	}
	var pub1 prPublishResponse
	if err := json.Unmarshal(rec1.Body.Bytes(), &pub1); err != nil || pub1.Delivery == nil {
		t.Fatalf("decode first publish: %+v err=%v", pub1, err)
	}

	// Merge a 3rd task onto the same branch and republish.
	writePRTestFile(t, f.repo.Path, "t3.go", "package t3\n")
	runPRTestGit(t, f.repo.Path, "add", "t3.go")
	runPRTestGit(t, f.repo.Path, "commit", "-m", "feat: task 3")
	sha3 := runPRTestGit(t, f.repo.Path, "rev-parse", "HEAD")

	task3 := seedPRBranchTask(t, f, prSeedTaskSpec{
		UUID: "20000000-0000-0000-0000-000000000003", Title: "Third task",
		ItemBranch: branch, ProofBranch: branch, ReviewedSHA: sha3,
		Scenarios: []gitcheck.PRPreviewCheck{{Name: "go test ./t3", Passed: true}},
	})

	rec2 := f.do(t, http.MethodPost, "/api/pr/publish", "operator", map[string]any{
		"source": branch, "target": "dev", "mode": "branch", "confirm_l4": true,
	})
	if rec2.Code != http.StatusOK {
		t.Fatalf("republish: HTTP %d: %s", rec2.Code, rec2.Body.String())
	}
	var pub2 prPublishResponse
	if err := json.Unmarshal(rec2.Body.Bytes(), &pub2); err != nil || pub2.Delivery == nil {
		t.Fatalf("decode republish: %+v err=%v", pub2, err)
	}
	if pub2.Delivery.ID != pub1.Delivery.ID {
		t.Fatalf("expected same delivery ID %d on republish, got %d", pub1.Delivery.ID, pub2.Delivery.ID)
	}
	if pub2.HeadSHA != sha3 {
		t.Fatalf("republish head_sha=%s, want %s", pub2.HeadSHA, sha3)
	}
	if !slices.Equal(integrations.TaskKeys(pub2.Delivery.Tasks), []string{task1, task2, task3}) {
		t.Fatalf("republish tasks=%v, want [%s %s %s]", integrations.TaskKeys(pub2.Delivery.Tasks), task1, task2, task3)
	}
	assertRowInt(t, t.Context(), f.app.db, "SELECT count(*) FROM ctx_next.pr_deliveries", 1)
	assertRowInt(t, t.Context(), f.app.db, "SELECT count(*) FROM ctx_next.pr_delivery_tasks", 3)
}

func TestPRBranchSyncHandlesMergeAndSquashMerge(t *testing.T) {
	// 1. Standard merge commit into base branch dev.
	f := setupPRPublishFixture(t, "dev")
	const branch = "feat/sync-merge"
	runPRTestGit(t, f.repo.Path, "switch", "-c", branch)
	branchesFor(f.app).SetBranchMirror("dev", branch)

	writePRTestFile(t, f.repo.Path, "m1.go", "package m\n")
	runPRTestGit(t, f.repo.Path, "add", "m1.go")
	runPRTestGit(t, f.repo.Path, "commit", "-m", "feat: m1")
	sha1 := runPRTestGit(t, f.repo.Path, "rev-parse", "HEAD")

	writePRTestFile(t, f.repo.Path, "m2.go", "package m\n")
	runPRTestGit(t, f.repo.Path, "add", "m2.go")
	runPRTestGit(t, f.repo.Path, "commit", "-m", "feat: m2")
	sha2 := runPRTestGit(t, f.repo.Path, "rev-parse", "HEAD")

	t1 := seedPRBranchTask(t, f, prSeedTaskSpec{
		UUID: "30000000-0000-0000-0000-000000000001", Title: "Merge task 1",
		ItemBranch: branch, ProofBranch: branch, ReviewedSHA: sha1,
	})
	t2 := seedPRBranchTask(t, f, prSeedTaskSpec{
		UUID: "30000000-0000-0000-0000-000000000002", Title: "Merge task 2",
		ItemBranch: branch, ProofBranch: branch, ReviewedSHA: sha2,
	})

	recPub := f.do(t, http.MethodPost, "/api/pr/publish", "operator", map[string]any{"mode": "branch", "confirm_l4": true})
	if recPub.Code != http.StatusOK {
		t.Fatalf("publish: HTTP %d: %s", recPub.Code, recPub.Body.String())
	}

	serverDir := filepath.Join(t.TempDir(), "server")
	runPRTestGit(t, filepath.Dir(serverDir), "clone", f.bareDir, serverDir)
	runPRTestGit(t, serverDir, "checkout", "dev")
	runPRTestGit(t, serverDir, "merge", "--no-ff", "origin/"+branch, "-m", "Merge branch PR")
	runPRTestGit(t, serverDir, "push", "origin", "dev")

	recSync := f.do(t, http.MethodPost, "/api/pr/sync", "operator", map[string]any{})
	if recSync.Code != http.StatusOK {
		t.Fatalf("sync: HTTP %d: %s", recSync.Code, recSync.Body.String())
	}
	var syncResp prSyncResponse
	if err := json.Unmarshal(recSync.Body.Bytes(), &syncResp); err != nil {
		t.Fatalf("decode sync: %v", err)
	}
	if syncResp.Status != "merged" || !syncResp.Merged || syncResp.Method != "ancestor" || syncResp.Delivery == nil || syncResp.Delivery.Status != "merged" {
		t.Fatalf("unexpected merge sync response: %+v", syncResp)
	}
	if !slices.Equal(syncResp.TaskKeys, []string{t1, t2}) || !slices.Equal(integrations.TaskKeys(syncResp.Delivery.Tasks), []string{t1, t2}) {
		t.Fatalf("expected tasks [%s %s], got task_keys=%v delivery.tasks=%+v", t1, t2, syncResp.TaskKeys, syncResp.Delivery.Tasks)
	}

	// 2. Squash & Merge of multi-task branch and manual squash confirmation.
	t.Run("squash_merge_multi_task", runPRSyncSquashMergeCase)
	t.Run("manual_squash_confirmation", runPRSyncManualSquashCase)
}

func runPRSyncSquashMergeCase(t *testing.T) {
	f := setupPRPublishFixture(t, "dev")
	const branch = "feat/sync-squash"
	runPRTestGit(t, f.repo.Path, "switch", "-c", branch)
	branchesFor(f.app).SetBranchMirror("dev", branch)

	// Simulate two task branches merged into active_branch with --no-ff before Squash & Merge on remote.
	runPRTestGit(t, f.repo.Path, "switch", "-c", "work/task-a")
	writePRTestFile(t, f.repo.Path, "sq1.go", "package sq\nfunc A() int { return 1 }\n")
	runPRTestGit(t, f.repo.Path, "add", "sq1.go")
	runPRTestGit(t, f.repo.Path, "commit", "-m", "feat: squash task A")
	shaA := runPRTestGit(t, f.repo.Path, "rev-parse", "HEAD")
	runPRTestGit(t, f.repo.Path, "switch", branch)
	runPRTestGit(t, f.repo.Path, "merge", "--no-ff", "work/task-a", "-m", "Merge task A")

	runPRTestGit(t, f.repo.Path, "switch", "-c", "work/task-b")
	writePRTestFile(t, f.repo.Path, "sq2.go", "package sq\nfunc B() int { return 2 }\n")
	runPRTestGit(t, f.repo.Path, "add", "sq2.go")
	runPRTestGit(t, f.repo.Path, "commit", "-m", "feat: squash task B")
	shaB := runPRTestGit(t, f.repo.Path, "rev-parse", "HEAD")
	runPRTestGit(t, f.repo.Path, "switch", branch)
	runPRTestGit(t, f.repo.Path, "merge", "--no-ff", "work/task-b", "-m", "Merge task B")

	t1 := seedPRBranchTask(t, f, prSeedTaskSpec{
		UUID: "40000000-0000-0000-0000-000000000001", Title: "Squash task A",
		ItemBranch: branch, ProofBranch: branch, ReviewedSHA: shaA,
	})
	t2 := seedPRBranchTask(t, f, prSeedTaskSpec{
		UUID: "40000000-0000-0000-0000-000000000002", Title: "Squash task B",
		ItemBranch: branch, ProofBranch: branch, ReviewedSHA: shaB,
	})

	recPub := f.do(t, http.MethodPost, "/api/pr/publish", "operator", map[string]any{"mode": "branch", "confirm_l4": true})
	if recPub.Code != http.StatusOK {
		t.Fatalf("publish squash branch: HTTP %d: %s", recPub.Code, recPub.Body.String())
	}

	// On remote, advance dev with an unrelated commit, then Squash & Merge feat/sync-squash.
	serverDir := filepath.Join(t.TempDir(), "server")
	runPRTestGit(t, filepath.Dir(serverDir), "clone", f.bareDir, serverDir)
	runPRTestGit(t, serverDir, "checkout", "dev")
	writePRTestFile(t, serverDir, "unrelated.txt", "remote change\n")
	runPRTestGit(t, serverDir, "add", "unrelated.txt")
	runPRTestGit(t, serverDir, "commit", "-m", "chore: unrelated dev commit")
	runPRTestGit(t, serverDir, "merge", "--squash", "origin/"+branch)
	runPRTestGit(t, serverDir, "commit", "-m", "Squash PR for feat/sync-squash")
	runPRTestGit(t, serverDir, "push", "origin", "dev")

	recSync := f.do(t, http.MethodPost, "/api/pr/sync", "operator", map[string]any{})
	if recSync.Code != http.StatusOK {
		t.Fatalf("sync squash: HTTP %d: %s", recSync.Code, recSync.Body.String())
	}
	var syncResp prSyncResponse
	if err := json.Unmarshal(recSync.Body.Bytes(), &syncResp); err != nil {
		t.Fatalf("decode sync squash: %v", err)
	}
	if syncResp.Status != "merged" || !syncResp.Merged || syncResp.Method != "patch_id" || syncResp.Delivery == nil || syncResp.Delivery.Status != "merged" {
		t.Fatalf("expected squash merge detection via patch_id, got %+v", syncResp)
	}
	if !slices.Equal(syncResp.TaskKeys, []string{t1, t2}) {
		t.Fatalf("squash sync task_keys=%v, want [%s %s]", syncResp.TaskKeys, t1, t2)
	}
}

func runPRSyncManualSquashCase(t *testing.T) {
	f := setupPRPublishFixture(t, "dev")
	const branch = "feat/sync-manual"
	runPRTestGit(t, f.repo.Path, "switch", "-c", branch)
	branchesFor(f.app).SetBranchMirror("dev", branch)

	writePRTestFile(t, f.repo.Path, "conflict.go", "package conflict\nconst V = 1\n")
	runPRTestGit(t, f.repo.Path, "add", "conflict.go")
	runPRTestGit(t, f.repo.Path, "commit", "-m", "feat: conflict branch")
	sha := runPRTestGit(t, f.repo.Path, "rev-parse", "HEAD")

	t1 := seedPRBranchTask(t, f, prSeedTaskSpec{
		UUID: "50000000-0000-0000-0000-000000000001", Title: "Manual squash task",
		ItemBranch: branch, ProofBranch: branch, ReviewedSHA: sha,
	})
	recPub := f.do(t, http.MethodPost, "/api/pr/publish", "operator", map[string]any{"mode": "branch", "confirm_l4": true})
	if recPub.Code != http.StatusOK {
		t.Fatalf("publish manual branch: HTTP %d: %s", recPub.Code, recPub.Body.String())
	}

	// Remote commit has modified conflict resolution so patch-id differs.
	serverDir := filepath.Join(t.TempDir(), "server")
	runPRTestGit(t, filepath.Dir(serverDir), "clone", f.bareDir, serverDir)
	runPRTestGit(t, serverDir, "checkout", "dev")
	writePRTestFile(t, serverDir, "conflict.go", "package conflict\nconst V = 2\n")
	runPRTestGit(t, serverDir, "add", "conflict.go")
	runPRTestGit(t, serverDir, "commit", "-m", "Squash with manual conflict resolution")
	runPRTestGit(t, serverDir, "push", "origin", "dev")

	recBefore := f.do(t, http.MethodPost, "/api/pr/sync", "operator", map[string]any{})
	var before prSyncResponse
	if err := json.Unmarshal(recBefore.Body.Bytes(), &before); err != nil || before.Merged || before.Status != "published" {
		t.Fatalf("expected published before manual confirmation, got %+v err=%v", before, err)
	}

	recConfirm := f.do(t, http.MethodPost, "/api/pr/sync", "operator", map[string]any{"confirm_squash_merged": true})
	if recConfirm.Code != http.StatusOK {
		t.Fatalf("manual confirm sync: HTTP %d: %s", recConfirm.Code, recConfirm.Body.String())
	}
	var confirmed prSyncResponse
	if err := json.Unmarshal(recConfirm.Body.Bytes(), &confirmed); err != nil {
		t.Fatalf("decode manual confirm: %v", err)
	}
	if confirmed.Status != "merged" || !confirmed.Merged || confirmed.Method != "manual_squash" || !slices.Equal(confirmed.TaskKeys, []string{t1}) {
		t.Fatalf("unexpected manual confirm sync response: %+v", confirmed)
	}
}

func TestPRGitCheckRemoteOnlyTargetAndMultiTaskMetadata(t *testing.T) {
	ctx := t.Context()
	f := setupPRPublishFixture(t, "dev")
	runPRTestGit(t, f.repo.Path, "switch", "-c", "feat/remote-only")
	writePRTestFile(t, f.repo.Path, "ro1.go", "package ro\nfunc One() int { return 1 }\n")
	runPRTestGit(t, f.repo.Path, "add", "ro1.go")
	runPRTestGit(t, f.repo.Path, "commit", "-m", "feat: remote-only step 1")
	writePRTestFile(t, f.repo.Path, "ro2.go", "package ro\nfunc Two() int { return 2 }\n")
	runPRTestGit(t, f.repo.Path, "add", "ro2.go")
	runPRTestGit(t, f.repo.Path, "commit", "-m", "feat: remote-only step 2")
	sha, err := gitcheck.PushBranch(ctx, f.repo, "origin", "feat/remote-only", gitcheck.PushBranchOptions{
		Mode: "branch", TargetBranch: "dev",
	})
	if err != nil {
		t.Fatalf("PushBranch: %v", err)
	}

	serverDir := filepath.Join(t.TempDir(), "server")
	runPRTestGit(t, filepath.Dir(serverDir), "clone", f.bareDir, serverDir)
	runPRTestGit(t, serverDir, "checkout", "dev")
	runPRTestGit(t, serverDir, "merge", "--squash", "origin/feat/remote-only")
	runPRTestGit(t, serverDir, "commit", "-m", "Squash remote-only")
	runPRTestGit(t, serverDir, "push", "origin", "dev")

	// Delete local dev branch so only refs/remotes/origin/dev exists.
	runPRTestGit(t, f.repo.Path, "branch", "-D", "dev")
	if err := gitcheck.FetchOrigin(ctx, f.repo, "origin"); err != nil {
		t.Fatalf("FetchOrigin: %v", err)
	}
	for _, target := range []string{"dev", "origin/dev"} {
		st, err := gitcheck.CheckRemoteMerged(ctx, f.repo, "origin", target, sha)
		if err != nil || !st.Merged || st.Method != "patch_id" {
			t.Fatalf("CheckRemoteMerged(target=%q) with remote-only ref: st=%+v err=%v", target, st, err)
		}
	}

	title, desc := gitcheck.BuildMultiTaskPRMetadata(
		"feat/ord-169-branch-pr",
		"dev",
		[]gitcheck.PRPreviewTask{
			{TaskKey: "VRN-515", Title: "CTX: Branch-level PR backend", ReviewedSHA: "1234567890abcdef1234567890abcdef12345678"},
			{TaskKey: "VRN-516", Title: "Branch-level PR UI", ReviewedSHA: "abcdef1234567890abcdef1234567890abcdef12"},
		},
		[]gitcheck.PRPreviewCommit{{SHA: "1234567890abcdef", Subject: "feat(pr): add branch publish"}},
		[]gitcheck.PRPreviewCheck{
			{Name: "go test -race ./internal/desk", Passed: true},
			{Name: "Vernier internal noise", Passed: true},
		},
	)
	if title != "ORD-169: branch pr (2 tasks)" {
		t.Fatalf("unexpected multi-task title: %q", title)
	}
	for _, want := range []string{"`VRN-515`", "`VRN-516`", "Branch-level PR backend", "Branch-level PR UI", "- [x] go test -race ./internal/desk"} {
		if !strings.Contains(desc, want) {
			t.Fatalf("description missing %q:\n%s", want, desc)
		}
	}
	for _, forbidden := range []string{"CTX:", "Vernier internal noise"} {
		if strings.Contains(desc, forbidden) {
			t.Fatalf("description leaked %q:\n%s", forbidden, desc)
		}
	}
}
