package desk

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/knowledge"
	"vernier/internal/desk/merge"
	"vernier/internal/desk/orchestration/delivery"
	"vernier/internal/desk/orchestration/integration"
	"vernier/internal/desk/reviewpolicy"
	"vernier/internal/desk/transaction"
	"vernier/internal/rag"
)

func switchProjectBranchForTest(t *testing.T, app *App, branch string, createFromBase bool) ProjectBranchSwitchResponse {
	t.Helper()
	payload, err := json.Marshal(ProjectBranchSwitchRequest{
		Branch:         branch,
		CreateFromBase: createFromBase,
	})
	if err != nil {
		t.Fatal(err)
	}
	rec := doBranchHTTP(t, app, http.MethodPost, "/api/project/branch", "operator", payload)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/project/branch (%s) HTTP %d: %s", branch, rec.Code, rec.Body.String())
	}
	var resp ProjectBranchSwitchResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode branch switch response: %v", err)
	}
	return resp
}

func (f *mergeFixture) submitAcceptedWorktreeTask(t *testing.T, title, workBranch, file, content, baseRef string) (string, string, string) {
	t.Helper()
	repo := f.app.repos[f.app.project]
	wtPath := filepath.Join(filepath.Dir(repo.Path), "wt-"+strings.ReplaceAll(workBranch, "/", "-"))
	f.git("worktree", "add", "-b", workBranch, wtPath, baseRef)
	if resolved, err := filepath.EvalSymlinks(wtPath); err == nil {
		wtPath = resolved
	}
	t.Cleanup(func() {
		_, _ = merge.RunCleanupGit(t.Context(), repo.Path, "worktree", "remove", "--force", wtPath)
	})
	baseSHA := runGitAt(t, wtPath, "rev-parse", "HEAD")

	letterID := acceptedAction(t, postFeature(f.handler, Command{
		Rev: f.Rev, Action: "receive", Sender: "tester", Title: title, Body: "proposal " + title,
	})).Letter
	f.read(t)
	taskID := f.post(t, Command{Action: "take", ID: letterID, Repo: repo.Key}, 200)
	f.post(t, Command{Action: "plan", Task: taskID, Rows: []Criteria{{Text: title, Paths: []string{file}}}}, 200)
	cur := func() card {
		for _, c := range f.Tasks {
			if c.ID == taskID {
				return c
			}
		}
		t.Fatalf("task %s not found in state", taskID)
		return card{}
	}
	f.post(t, Command{Action: "approve", ID: cur().Request}, 200)

	start := Command{Rev: f.Rev, Action: "start", Task: taskID, Part: "R1", Root: wtPath, Branch: workBranch, SHA: baseSHA}
	run := acceptedAction(t, postFeature(f.handler, start)).Run
	f.read(t)

	full := filepath.Join(wtPath, file)
	if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	runGitAt(t, wtPath, "add", file)
	runGitAt(t, wtPath, "commit", "-m", "feat: "+title)
	sha := runGitAt(t, wtPath, "rev-parse", "HEAD")

	f.post(t, Command{
		Action: "submit", Task: taskID, Part: "R1",
		Root: wtPath, Branch: workBranch, Run: run, SHA: sha, Body: "verified " + title,
	}, 200)
	f.post(t, Command{Action: "approve", ID: cur().Parts[0].Request}, 200)
	if cur().State != "merge_due" {
		t.Fatalf("expected task %s in merge_due, got %s", taskID, cur().State)
	}
	return taskID, sha, wtPath
}

func TestBranchIsolationTaskAndMergeTarget(t *testing.T) {
	f := newMergeFixture(t)
	repo := f.app.repos[f.app.project]
	mainBefore := f.git("rev-parse", "refs/heads/main")

	// Switch active_branch to feat/x created from main.
	sw := switchProjectBranchForTest(t, f.app, "feat/x", true)
	if sw.ActiveBranch != "feat/x" || !sw.Created {
		t.Fatalf("unexpected branch switch: %+v", sw)
	}
	f.read(t)

	// Taking a proposal while active_branch == feat/x sets item.branch == feat/x.
	taskID, sha, _ := f.submitAcceptedWorktreeTask(t, "feat-x task", "feat/x-r1", "feat_x.txt", "hello feat/x\n", "refs/heads/feat/x")
	var storedBranch string
	if err := f.app.db.QueryRow(t.Context(), `SELECT branch FROM item WHERE task_id = $1::uuid`, taskID).Scan(&storedBranch); err != nil {
		t.Fatalf("query item.branch: %v", err)
	}
	if storedBranch != "feat/x" {
		t.Fatalf("expected item.branch == feat/x, got %q", storedBranch)
	}

	// Attempt to merge feat/x task into main while active_branch == feat/x MUST fail.
	featHead := f.git("rev-parse", "refs/heads/feat/x")
	badTargetRec := f.merge(t, map[string]any{
		"rev": f.Rev, "repo": repo.Key, "source": "feat/x-r1",
		"target": "main", "sha": sha, "targetHead": mainBefore, "confirm_l4": true,
	})
	if badTargetRec.Code == http.StatusOK {
		t.Fatalf("expected merging feat/x task into main to be rejected, got 200: %s", badTargetRec.Body.String())
	}

	// Switch active_branch back to main; merging the feat/x task into main MUST STILL be rejected.
	switchProjectBranchForTest(t, f.app, "main", false)
	f.read(t)
	badAfterSwitchRec := f.merge(t, map[string]any{
		"rev": f.Rev, "repo": repo.Key, "source": "feat/x-r1",
		"target": "main", "sha": sha, "targetHead": mainBefore, "confirm_l4": true,
	})
	if badAfterSwitchRec.Code == http.StatusOK {
		t.Fatalf("expected merging feat/x task into main after switching back to main to be rejected, got 200: %s", badAfterSwitchRec.Body.String())
	}
	if mainAfterBad := f.git("rev-parse", "refs/heads/main"); mainAfterBad != mainBefore {
		t.Fatalf("main ref mutated after rejected merge: got %s want %s", mainAfterBad, mainBefore)
	}

	// Merging the feat/x task with target == feat/x MUST succeed and leave main untouched.
	okRec := f.merge(t, map[string]any{
		"rev": f.Rev, "repo": repo.Key, "source": "feat/x-r1",
		"target": "feat/x", "sha": sha, "targetHead": featHead, "confirm_l4": true,
	})
	if okRec.Code != http.StatusOK {
		t.Fatalf("expected merge into feat/x to succeed, got HTTP %d: %s", okRec.Code, okRec.Body.String())
	}
	var resp integration.MergeResponse
	if err := json.Unmarshal(okRec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode mergeResponse: %v", err)
	}
	if !resp.Merged || !resp.Verified {
		t.Fatalf("expected merged=true verified=true for feat/x merge, got %+v", resp)
	}
	if featAfter := f.git("rev-parse", "refs/heads/feat/x"); featAfter != sha {
		t.Fatalf("expected refs/heads/feat/x == %s, got %s", sha, featAfter)
	}
	if mainAfter := f.git("rev-parse", "refs/heads/main"); mainAfter != mainBefore {
		t.Fatalf("expected refs/heads/main untouched (%s), got %s", mainBefore, mainAfter)
	}
}

func TestBranchIsolationCompletionFactsByBranchSHA(t *testing.T) {
	app := &App{}
	branchesFor(app).SetBranchMirror("main", "feat/x")
	store := deliveryFor(app).CompletionStore()
	now := time.Now().UTC()
	const sharedSHA = "1111111111111111111111111111111111111111"
	const featHead = "2222222222222222222222222222222222222222"

	// Record code completion fact ONLY for branch feat/x.
	store.RecordCodeFact("", BuildCodeCompletionFact(sharedSHA, "feat/x", featHead, true, &now))

	// A task targeting main with the SAME reviewed SHA must NOT get a false positive.
	mainTask := delivery.CompletionFactsTaskRow{
		ID: "task-main", Number: 101, Repo: "proj", Branch: "main", State: "merge_due",
		Parts: []delivery.CompletionFactsPartRow{{
			Key: "R1", State: "accepted", Request: 10,
			Commits: map[string]string{"proj": sharedSHA},
		}},
	}
	mainFacts := deliveryFor(app).DeriveTaskCompletionFacts(mainTask, ComputeSearchIndexFact("proj", "main", "", "", nil, nil))
	if mainFacts.Code.AncestorOfTarget || mainFacts.Code.Status != CodeFactPending {
		t.Fatalf("commit merged into feat/x leaked into main code fact: %+v", mainFacts.Code)
	}

	// A legacy task with empty Branch falls back to baseBranch ("main") and also must NOT get a false positive.
	legacyTask := delivery.CompletionFactsTaskRow{
		ID: "task-legacy", Number: 102, Repo: "proj", Branch: "", State: "merge_due",
		Parts: []delivery.CompletionFactsPartRow{{
			Key: "R1", State: "accepted", Request: 11,
			Commits: map[string]string{"proj": sharedSHA},
		}},
	}
	legacyFacts := deliveryFor(app).DeriveTaskCompletionFacts(legacyTask, ComputeSearchIndexFact("proj", "main", "", "", nil, nil))
	if legacyFacts.Code.AncestorOfTarget || legacyFacts.Code.Status != CodeFactPending {
		t.Fatalf("commit merged into feat/x leaked into legacy main code fact: %+v", legacyFacts.Code)
	}

	// A task targeting feat/x with the SAME reviewed SHA IS verified.
	featTask := delivery.CompletionFactsTaskRow{
		ID: "task-feat", Number: 103, Repo: "proj", Branch: "feat/x", State: "merge_due",
		Parts: []delivery.CompletionFactsPartRow{{
			Key: "R1", State: "accepted", Request: 12,
			Commits: map[string]string{"proj": sharedSHA},
		}},
	}
	featFacts := deliveryFor(app).DeriveTaskCompletionFacts(featTask, ComputeSearchIndexFact("proj", "feat/x", "", "", nil, nil))
	if !featFacts.Code.AncestorOfTarget || featFacts.Code.Status != CodeFactIncluded || featFacts.Code.TargetBranch != "feat/x" {
		t.Fatalf("expected feat/x task code fact included, got %+v", featFacts.Code)
	}
}

func TestBranchIsolationHybridSearchPreservesBaseBranch(t *testing.T) {
	requireDeskPostgres(t)
	t.Setenv("VRN_OV_URL", "")
	t.Setenv("VRN_OV_HUB_REPO", "")
	t.Setenv("VRN_EMBED_URL", "")

	repoDir := initTestGitRepo(t)
	writeAndCommit(t, repoDir, map[string]string{
		"docs/base.md": "# Base Branch Spec\n\nUnique token baseonlymarker771 on main.\n",
	}, "add base doc")
	mainSHA := runBranchTestGit(t, repoDir, "rev-parse", "refs/heads/main")

	// Create feat/x with a distinct document and switch working checkout back to main.
	runBranchTestGit(t, repoDir, "switch", "-c", "feat/x")
	writeAndCommit(t, repoDir, map[string]string{
		"docs/feat.md": "# Feature Branch Spec\n\nUnique token featonlymarker882 on feat/x.\n",
	}, "add feat/x doc")
	featSHA := runBranchTestGit(t, repoDir, "rev-parse", "refs/heads/feat/x")
	runBranchTestGit(t, repoDir, "switch", "main")

	dataDir := newTempDeskDir(t, "ctx-branch-search-")
	app, err := OpenProject(t.Context(), dataDir, repoDir, "main")
	if err != nil {
		t.Fatalf("OpenProject failed: %v", err)
	}
	defer app.Close()

	// 1. Index main while active_branch == main.
	baseFact, err := app.mergeService().ReindexSearch(t.Context())
	if err != nil || baseFact.Status != SearchFactFresh || baseFact.IndexedSHA != mainSHA {
		t.Fatalf("expected fresh main search index at %s, got fact=%+v err=%v", mainSHA, baseFact, err)
	}
	var mainCountBefore int
	if err := app.db.QueryRow(t.Context(), `
		SELECT count(*)::int FROM search_chunks WHERE repo_key = $1 AND branch = 'main' AND commit_sha = $2`,
		app.project, mainSHA).Scan(&mainCountBefore); err != nil || mainCountBefore == 0 {
		t.Fatalf("expected main search_chunks persisted, count=%d err=%v", mainCountBefore, err)
	}

	// 2. Switch active_branch to feat/x (without switching checkout) and search/index feat/x.
	switchProjectBranchForTest(t, app, "feat/x", false)
	featResp, code := searchFor(app).Search(t.Context(), "featonlymarker882")
	if code != http.StatusOK || featResp.Status != rag.StatusOK || len(featResp.Hits) == 0 {
		t.Fatalf("expected feat/x search hit, code=%d resp=%+v", code, featResp)
	}
	var featCount int
	if err := app.db.QueryRow(t.Context(), `
		SELECT count(*)::int FROM search_chunks WHERE repo_key = $1 AND branch = 'feat/x' AND commit_sha = $2`,
		app.project, featSHA).Scan(&featCount); err != nil || featCount == 0 {
		t.Fatalf("expected feat/x search_chunks persisted, count=%d err=%v", featCount, err)
	}

	// 3. Base branch (main) cached chunks MUST NOT be deleted when feat/x is indexed!
	var mainCountAfter int
	if err := app.db.QueryRow(t.Context(), `
		SELECT count(*)::int FROM search_chunks WHERE repo_key = $1 AND branch = 'main' AND commit_sha = $2`,
		app.project, mainSHA).Scan(&mainCountAfter); err != nil {
		t.Fatalf("count main chunks after feat/x index: %v", err)
	}
	if mainCountAfter != mainCountBefore {
		t.Fatalf("indexing feat/x altered main chunks: before=%d after=%d", mainCountBefore, mainCountAfter)
	}

	// 4. Switching active_branch back to main serves main's documents cleanly.
	switchProjectBranchForTest(t, app, "main", false)
	mainResp, mainCode := searchFor(app).Search(t.Context(), "baseonlymarker771")
	if mainCode != http.StatusOK || mainResp.Status != rag.StatusOK || len(mainResp.Hits) == 0 {
		t.Fatalf("expected main search hit after switching back, code=%d resp=%+v", mainCode, mainResp)
	}
}

func TestBranchIsolationPolicyReadsFromActiveBranch(t *testing.T) {
	requireDeskPostgres(t)
	t.Setenv("VRN_OV_URL", "")
	t.Setenv("VRN_OV_HUB_REPO", "")

	archYAML := "system: {id: sample, name: Sample}\npeople: [{id: dev, name: Dev}]\nexternal: [{id: db, name: DB}]\ncontainers: [{id: app, name: App}]\ncomponents:\n  - {id: api, name: API, container: app, code: [internal/api], capabilities: [sample]}\n  - {id: core, name: Core, container: app, code: [internal/core], capabilities: [sample]}\nrelations:\n  - {from: api, to: core, label: calls}\ntraces:\n  - {component: core, file: internal/core/core.go, symbol: Ready, test: internal/core/core_test.go#TestSample}\n"
	baseSpec := "# sample Specification\n\n## Purpose\n\nBase spec on main.\n\n## Requirements\n\n### Requirement: Sample ready\n\nSample SHALL report base.\n\n#### Scenario: Base\n\n- **WHEN** called\n- **THEN** base\n- Test: `internal/core/core_test.go#TestSample`\n"
	featSpec := "# sample Specification\n\n## Purpose\n\nFeature spec on feat/policy-branch.\n\n## Requirements\n\n### Requirement: Sample ready\n\nSample SHALL report feature.\n\n#### Scenario: Feature\n\n- **WHEN** called\n- **THEN** feature\n- Test: `internal/core/core_test.go#TestSample`\n"
	adrBody := "---\nstatus: accepted\naffects_c4: [api, core]\ncapabilities: [sample]\n---\n# ADR-0001: Sample\n\n## Context\n\nSample ADR.\n"

	repoDir := initTestGitRepo(t)
	writeAndCommit(t, repoDir, map[string]string{
		".vernier/policy.yaml":          "version: 1\nprofile: standard\n",
		"openspec/architecture.yaml":    archYAML,
		"openspec/specs/sample/spec.md": baseSpec,
		"docs/adr/ADR-0001-sample.md":   adrBody,
	}, "base policy and spec on main")

	runBranchTestGit(t, repoDir, "switch", "-c", "feat/policy-branch")
	writeAndCommit(t, repoDir, map[string]string{
		".vernier/policy.yaml": strings.Join([]string{
			"version: 1",
			"profile: strict",
			"rules:",
			"  - name: feat-strict-rule",
			"    paths: ['internal/secret/**']",
			"    risk: high",
			"    level: L3",
		}, "\n") + "\n",
		"openspec/specs/sample/spec.md": featSpec,
	}, "strict policy and feature spec on feat/policy-branch")
	// Switch main working checkout BACK to main (standard profile) and even edit checkout policy.
	runBranchTestGit(t, repoDir, "switch", "main")
	if err := os.WriteFile(filepath.Join(repoDir, ".vernier", "policy.yaml"), []byte("version: 1\nprofile: standard\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	dataDir := newTempDeskDir(t, "ctx-branch-policy-")
	app, err := OpenProject(t.Context(), dataDir, repoDir, "main")
	if err != nil {
		t.Fatalf("OpenProject failed: %v", err)
	}
	defer app.Close()

	// On main, policy is standard.
	if pol := branchesFor(app).LoadActivePolicy(); pol.Profile != reviewpolicy.DefaultPolicyProfile {
		t.Fatalf("expected standard policy on main, got %+v", pol)
	}

	// Switch active_branch to feat/policy-branch without touching working checkout (still on main!).
	switchProjectBranchForTest(t, app, "feat/policy-branch", false)

	// loadActivePolicy MUST read strict policy from feat/policy-branch commit tree, NOT main checkout!
	pol := branchesFor(app).LoadActivePolicy()
	if pol.Invalid || pol.Profile != reviewpolicy.StrictPolicyProfile {
		t.Fatalf("expected strict policy from active_branch commit, got %+v", pol)
	}
	foundCustom := false
	for _, r := range pol.Rules {
		if r.Name == "feat-strict-rule" {
			foundCustom = true
			break
		}
	}
	if !foundCustom {
		t.Fatalf("expected feat-strict-rule from active_branch policy, got rules=%+v", pol.Rules)
	}

	// readKnowledge and readKnowledgeDoc MUST also read from active_branch!
	kn, err := searchFor(app).ReadKnowledge(t.Context())
	if err != nil {
		t.Fatalf("readKnowledge failed: %v", err)
	}
	if kn.Branch != "feat/policy-branch" {
		t.Fatalf("expected knowledge branch feat/policy-branch, got %q", kn.Branch)
	}
	doc, err := searchFor(app).ReadKnowledgeDoc(t.Context(), "openspec/specs/sample/spec.md", "")
	if err != nil {
		t.Fatalf("readKnowledgeDoc failed: %v", err)
	}
	if doc.Branch != "feat/policy-branch" || !strings.Contains(doc.Body, "Feature spec on feat/policy-branch") {
		t.Fatalf("expected active_branch spec body, got branch=%q body=%q", doc.Branch, doc.Body)
	}

	// A drift check may pin an older commit while a different branch is active.
	repo, ok := searchFor(app).KnowledgeRepo()
	if !ok || repo.Branch != kn.Branch {
		t.Fatalf("unexpected active knowledge repository: %+v", repo)
	}
	baseSHA := runBranchTestGit(t, repoDir, "rev-parse", "main")
	pinned, err := knowledge.BuildSnapshot(t.Context(), repo, baseSHA, transaction.CheckNoSecrets)
	if err != nil || pinned.SHA != baseSHA || len(pinned.Specs) != 1 || pinned.Specs[0].Body != baseSpec {
		t.Fatalf("snapshot did not honor pinned commit %s: sha=%s err=%v", baseSHA, pinned.SHA, err)
	}
}

func TestMergeCleanupProtectsActiveWorkRunViaProductionPaths(t *testing.T) {
	f := newMergeFixture(t)
	repo := f.app.repos[f.app.project]
	baseMain := f.git("rev-parse", "refs/heads/main")

	// Prepare a task on feat/prod-single ready to merge via POST /api/git/merge.
	_, singleSHA, wtSingle := f.acceptOnWorktree(t, "prod single merge", "feat/prod-single", "prod_single.txt", "one\n", baseMain)
	// Start an active work_run on another task bound to the SAME branch/worktree so a.cleanupMergedWorktree MUST protect it!
	guardTaskID := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "active guard single"}, 200)
	f.post(t, Command{Action: "plan", Task: guardTaskID, Rows: []Criteria{{Text: "guard single", Paths: []string{"guard_single.txt"}}}}, 200)
	var guardCard card
	for _, c := range f.Tasks {
		if c.ID == guardTaskID {
			guardCard = c
		}
	}
	f.post(t, Command{Action: "approve", ID: guardCard.Request}, 200)
	_ = acceptedAction(t, postFeature(f.handler, Command{
		Rev: f.Rev, Action: "start", Task: guardTaskID, Part: "R1",
		Root: wtSingle, Branch: "feat/prod-single", SHA: singleSHA,
	}))
	f.read(t)

	// 1. Production single merge path with cleanup_worktree: true MUST protect wtSingle via a.cleanupMergedWorktree.
	rec := f.merge(t, map[string]any{
		"rev": f.Rev, "repo": repo.Key, "source": "feat/prod-single",
		"target": "main", "sha": singleSHA, "targetHead": baseMain,
		"confirm_l4": true, "cleanup_worktree": true,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/git/merge HTTP %d: %s", rec.Code, rec.Body.String())
	}
	var mResp integration.MergeResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &mResp); err != nil {
		t.Fatalf("decode mergeResponse: %v", err)
	}
	if !mResp.Merged || mResp.CleanedWorktree != "" || mResp.CleanedBranch != "" || mResp.CleanupWarning == "" {
		t.Fatalf("expected production merge cleanup blocked by active work_run, got %+v", mResp)
	}
	if _, err := os.Stat(wtSingle); err != nil {
		t.Fatalf("active work_run worktree was removed by production merge: %v", err)
	}

	// 2. Production merge-batch path with cleanup_worktree: true MUST ALSO protect active work_run via a.cleanupMergedWorktree.
	f.read(t)
	newMain := f.git("rev-parse", "refs/heads/main")
	_, batchSHA, wtBatch := f.acceptOnWorktree(t, "prod batch merge", "feat/prod-batch", "prod_batch.txt", "two\n", newMain)
	guardBatchID := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "active guard batch"}, 200)
	f.post(t, Command{Action: "plan", Task: guardBatchID, Rows: []Criteria{{Text: "guard batch", Paths: []string{"guard_batch.txt"}}}}, 200)
	var guardBatchCard card
	for _, c := range f.Tasks {
		if c.ID == guardBatchID {
			guardBatchCard = c
		}
	}
	f.post(t, Command{Action: "approve", ID: guardBatchCard.Request}, 200)
	_ = acceptedAction(t, postFeature(f.handler, Command{
		Rev: f.Rev, Action: "start", Task: guardBatchID, Part: "R1",
		Root: wtBatch, Branch: "feat/prod-batch", SHA: batchSHA,
	}))
	f.read(t)

	batchReq := mergeBatchHTTPRequest(t, map[string]any{
		"rev": f.Rev, "repo": repo.Key, "target": "main", "targetHead": newMain,
		"sources": []string{"feat/prod-batch"}, "confirm_l4": true, "cleanup_worktree": true,
	})
	attachOperatorSession(batchReq, f.handler, testHost)
	batchRec := httptest.NewRecorder()
	f.handler.ServeHTTP(batchRec, batchReq)
	if batchRec.Code != http.StatusOK {
		t.Fatalf("POST /api/git/merge-batch HTTP %d: %s", batchRec.Code, batchRec.Body.String())
	}
	var bResp integration.MergeBatchResponse
	if err := json.Unmarshal(batchRec.Body.Bytes(), &bResp); err != nil {
		t.Fatalf("decode mergeBatchResponse: %v", err)
	}
	if !bResp.Merged || len(bResp.MergedItems) != 1 {
		t.Fatalf("unexpected batch merge response: %+v", bResp)
	}
	it := bResp.MergedItems[0]
	if it.CleanedWorktree != "" || it.CleanedBranch != "" || it.CleanupWarning == "" {
		t.Fatalf("expected production merge-batch cleanup blocked by active work_run, got %+v", it)
	}
	if _, err := os.Stat(wtBatch); err != nil {
		t.Fatalf("active work_run worktree was removed by production merge-batch: %v", err)
	}
}

func TestBranchIsolationCoordinatorStalePendingPreservesOtherBranch(t *testing.T) {
	f := newMergeFixture(t)
	repo := f.app.repos[f.app.project]
	q := dbgen.New(f.app.db)

	// Create task on main (base branch).
	mainTaskID := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Main branch task"}, 200)
	var mainTaskKey string
	for _, c := range f.Tasks {
		if c.ID == mainTaskID {
			mainTaskKey = fmt.Sprintf("VRN-%d", c.Number)
		}
	}

	// Switch active_branch to feat/coord and create task on feat/coord.
	switchProjectBranchForTest(t, f.app, "feat/coord", true)
	f.read(t)
	featTaskID := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Feat branch task"}, 200)
	var featTaskKey string
	for _, c := range f.Tasks {
		if c.ID == featTaskID {
			featTaskKey = fmt.Sprintf("VRN-%d", c.Number)
		}
	}

	// Insert pending_confirm dispatches for both tasks.
	for _, tc := range []struct{ id, key, title string }{
		{mainTaskID, mainTaskKey, "Main branch task"},
		{featTaskID, featTaskKey, "Feat branch task"},
	} {
		tid := tc.id
		if _, err := q.CoordinatorUpsertPendingDispatch(t.Context(), dbgen.CoordinatorUpsertPendingDispatchParams{
			TaskID:       &tid,
			TaskKey:      tc.key,
			TaskTitle:    tc.title,
			PartKey:      "R1",
			PlanVersion:  1,
			Repo:         repo.Key,
			Priority:     1,
			ProfileID:    "default",
			BaseRef:      "main",
			TriggerEvent: "test",
			TriggerRev:   1,
			Paths:        json.RawMessage(`[]`),
		}); err != nil {
			t.Fatalf("insert pending dispatch %s: %v", tc.key, err)
		}
	}

	// Refreshing active_branch (feat/coord) with empty keepKeys must delete feat/coord's stale pending
	// while preserving main's pending_confirm dispatch.
	if err := q.CoordinatorDeleteStalePending(t.Context(), []string{}); err != nil {
		t.Fatalf("CoordinatorDeleteStalePending: %v", err)
	}
	active, err := q.CoordinatorListActiveDispatches(t.Context())
	if err != nil {
		t.Fatalf("CoordinatorListActiveDispatches: %v", err)
	}
	var keptMain, keptFeat bool
	for _, d := range active {
		if d.TaskKey == mainTaskKey {
			keptMain = true
		}
		if d.TaskKey == featTaskKey {
			keptFeat = true
		}
	}
	if !keptMain || keptFeat {
		t.Fatalf("expected main pending preserved and feat/coord stale pending deleted, keptMain=%v keptFeat=%v", keptMain, keptFeat)
	}
}
