package integration_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/merge"
	"vernier/internal/desk/orchestration/integration"
	"vernier/internal/gitcheck"
)

func mergeBatchHTTPRequest(t *testing.T, input map[string]any) *http.Request {
	t.Helper()
	body, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, origin+"/api/git/merge-batch", bytes.NewReader(body))
	req.Host = testHost
	req.Header.Set("X-VRN-Desk", "1")
	req.Header.Set("Origin", origin)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	return req
}

func postMergeBatch(t *testing.T, f *mergeFixture, payload map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	req := mergeBatchHTTPRequest(t, payload)
	if req == nil {
		t.Fatal("nil merge-batch request")
	}
	attachOperatorSession(req, f.handler, testHost)
	rec := httptest.NewRecorder()
	f.handler.ServeHTTP(rec, req)
	return rec
}

func batchPayload(rev int64, repo, targetHead string, items []map[string]any) map[string]any {
	return map[string]any{
		"rev": rev, "repo": repo, "target": "main", "targetHead": targetHead, "confirm_l4": true, "items": items,
	}
}

func runGitAt(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir, "-c", "user.name=test", "-c", "user.email=test@example.invalid", "-c", "core.hooksPath=/dev/null"}, args...)...)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1"}
	raw, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git -C %s %v: %v: %s", dir, args, err, raw)
	}
	return strings.TrimSpace(string(raw))
}

func writeWorktreeCommit(t *testing.T, wtPath, file, content, msg string) string {
	t.Helper()
	full := filepath.Join(wtPath, file)
	if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	runGitAt(t, wtPath, "add", file)
	runGitAt(t, wtPath, "commit", "-m", msg)
	return runGitAt(t, wtPath, "rev-parse", "HEAD")
}

func (f *mergeFixture) acceptOnWorktree(t *testing.T, title, branch, file, content, baseRef string) (string, string, string) {
	t.Helper()
	repo := f.app.repos[f.app.project]
	wtPath := filepath.Join(filepath.Dir(repo.Path), "wt-"+strings.ReplaceAll(branch, "/", "-"))
	f.git("worktree", "add", "-b", branch, wtPath, baseRef)
	if resolved, err := filepath.EvalSymlinks(wtPath); err == nil {
		wtPath = resolved
	}
	baseSHA := runGitAt(t, wtPath, "rev-parse", "HEAD")

	id := f.post(t, Command{Action: "create", Repo: repo.Key, Title: title}, 200)
	f.post(t, Command{Action: "plan", Task: id, Rows: []Criteria{{Text: title, Paths: []string{file}}}}, 200)
	current := func() card { return f.Tasks[len(f.Tasks)-1] }
	f.post(t, Command{Action: "approve", ID: current().Request}, 200)

	start := Command{Rev: f.Rev, Action: "start", Task: id, Part: "R1", Root: wtPath, Branch: branch, SHA: baseSHA}
	run := acceptedAction(t, postFeature(f.handler, start)).Run
	f.read(t)

	sha := writeWorktreeCommit(t, wtPath, file, content, "feat: "+title)
	f.post(t, Command{Action: "submit", Task: id, Part: "R1", Root: wtPath, Branch: branch, Run: run, SHA: sha, Body: "verified " + title}, 200)
	f.post(t, Command{Action: "approve", ID: current().Parts[0].Request}, 200)
	if current().State != "merge_due" {
		t.Fatalf("expected %s to be merge_due, got %s", title, current().State)
	}
	return id, sha, wtPath
}

func TestMergeBatchEndToEndSingleEvalAndIdempotent(t *testing.T) {
	f := newMergeFixture(t)
	git := f.git
	baseMain := git("rev-parse", "main")

	_, sha1, wt1 := f.acceptOnWorktree(t, "batch one", "feat/b1", "b1.go", "package p\nconst B1 = 1\n", baseMain)
	_, sha2, wt2 := f.acceptOnWorktree(t, "batch two", "feat/b2", "b2.go", "package p\nconst B2 = 2\n", baseMain)
	_, sha3, wt3 := f.acceptOnWorktree(t, "batch three", "feat/b3", "b3.go", "package p\nconst B3 = 3\n", baseMain)

	// Advance main so all 3 branches are diverged from main.
	git("switch", "main")
	if err := os.WriteFile(filepath.Join(f.app.repos[f.app.project].Path, "main_base.txt"), []byte("main\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git("add", "main_base.txt")
	git("commit", "-m", "main advance")
	targetHead := git("rev-parse", "main")
	git("switch", "feat/one")
	f.read(t)

	evalLog := filepath.Join(t.TempDir(), "eval-runs.log")
	t.Setenv("VRN_TEST_BATCH_EVAL_LOG", evalLog)
	t.Setenv("VRN_MERGE_CHECKS", `{"*":"test -f b1.go && test -f b2.go && test -f b3.go && test -f main_base.txt && echo eval >> \"$VRN_TEST_BATCH_EVAL_LOG\""}`)

	payload := batchPayload(f.Rev, f.app.project, targetHead, []map[string]any{
		{"source": "feat/b1", "sha": sha1}, {"source": "feat/b2", "sha": sha2}, {"source": "feat/b3", "sha": sha3},
	})
	payload["command_id"] = "batch-e2e-1"
	payload["cleanup_worktree"] = true

	rec := postMergeBatch(t, f, payload)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/git/merge-batch HTTP %d: %s", rec.Code, rec.Body.String())
	}
	var resp integration.MergeBatchResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode mergeBatchResponse: %v", err)
	}
	if !resp.Merged || !resp.Verified || resp.Mode != "batch" || resp.MergedCount != 3 || resp.RequestCount != 3 {
		t.Fatalf("unexpected mergeBatchResponse: %+v", resp)
	}

	// Verify eval ran EXACTLY ONCE for all 3 compatible branches.
	rawLog, err := os.ReadFile(evalLog)
	if err != nil {
		t.Fatalf("read eval log: %v", err)
	}
	if got := strings.TrimSpace(string(rawLog)); got != "eval" {
		t.Fatalf("expected exactly 1 eval run for entire batch, got %q", got)
	}

	// Verify main contains all 3 branches and all 3 tasks are evidence_complete.
	newMain := git("rev-parse", "main")
	if newMain == targetHead {
		t.Fatal("main did not advance after batch merge")
	}
	repo := f.app.repos[f.app.project]
	for _, sha := range []string{sha1, sha2, sha3} {
		if !repo.Contains(t.Context(), sha, newMain) {
			t.Fatalf("main %s missing merged commit %s", newMain, sha)
		}
	}
	f.read(t)
	if len(f.Tasks) != 3 {
		t.Fatalf("expected 3 tasks, got %d", len(f.Tasks))
	}
	for _, task := range f.Tasks {
		if task.State != "evidence_complete" {
			t.Fatalf("task %s state = %q, want evidence_complete", task.ID, task.State)
		}
	}
	// Worktrees must have been cleaned up.
	for _, wt := range []string{wt1, wt2, wt3} {
		if _, err := os.Stat(wt); !os.IsNotExist(err) {
			t.Fatalf("expected worktree %s to be cleaned up, stat err=%v", wt, err)
		}
	}
	assertMergeBatchIdempotency(t, f, payload, targetHead, newMain, evalLog)
}

func assertMergeBatchIdempotency(t *testing.T, f *mergeFixture, payload map[string]any, targetHead, newMain, evalLog string) {
	t.Helper()
	replayRec := postMergeBatch(t, f, payload)
	if replayRec.Code != http.StatusOK {
		t.Fatalf("idempotent replay HTTP %d: %s", replayRec.Code, replayRec.Body.String())
	}
	if f.git("rev-parse", "main") != newMain {
		t.Fatal("idempotent replay moved main")
	}
	if rawAfter, _ := os.ReadFile(evalLog); strings.TrimSpace(string(rawAfter)) != "eval" {
		t.Fatalf("idempotent replay re-ran eval: %q", string(rawAfter))
	}

	conflictPayload := map[string]any{
		"command_id": "batch-e2e-1", "rev": f.Rev, "repo": f.app.project,
		"target": "main", "targetHead": targetHead, "confirm_l4": true, "sources": []string{"feat/b1"},
	}
	confRec := postMergeBatch(t, f, conflictPayload)
	if confRec.Code != http.StatusConflict {
		t.Fatalf("reused command_id with changed payload = HTTP %d, want 409", confRec.Code)
	}
}

func TestMergeBatchFailClosedOnConflictAndDiffCheck(t *testing.T) {
	f := newMergeFixture(t)
	git := f.git
	baseMain := git("rev-parse", "main")

	// Seed shared.txt on main so two branches can conflict on it.
	git("switch", "main")
	if err := os.WriteFile(filepath.Join(f.app.repos[f.app.project].Path, "shared.txt"), []byte("base\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git("add", "shared.txt")
	git("commit", "-m", "add shared.txt")
	targetHead := git("rev-parse", "main")
	git("switch", "feat/one")
	f.read(t)

	// Two disjoint planned paths ("collision" file vs "collision/child.txt") that collide in Git merge-tree.
	_, shaC1, _ := f.acceptOnWorktree(t, "conflict file", "feat/c1", "collision", "file-version\n", targetHead)
	_, shaC2, _ := f.acceptOnWorktree(t, "conflict dir", "feat/c2", "collision/child.txt", "dir-version\n", targetHead)
	_, shaDirty, _ := f.acceptOnWorktree(t, "dirty ws", "feat/ws", "dirty.txt", "trailing whitespace   \n", targetHead)
	_, shaClean, _ := f.acceptOnWorktree(t, "clean ok", "feat/ok", "clean.txt", "clean\n", targetHead)
	_ = baseMain

	t.Setenv("VRN_MERGE_CHECKS", `{"*":"true"}`)

	// 1. Conflicting branches must fail closed and leave main untouched.
	conflictRec := postMergeBatch(t, f, batchPayload(f.Rev, f.app.project, targetHead, []map[string]any{
		{"source": "feat/c1", "sha": shaC1}, {"source": "feat/c2", "sha": shaC2},
	}))
	if conflictRec.Code != http.StatusBadRequest || !strings.Contains(conflictRec.Body.String(), "collision") {
		t.Fatalf("expected 400 conflict on collision, got HTTP %d: %s", conflictRec.Code, conflictRec.Body.String())
	}
	if !strings.Contains(conflictRec.Body.String(), "конфликт взаимодействия") || !strings.Contains(conflictRec.Body.String(), "Целевая ветка не изменена") {
		t.Fatalf("expected bisect interaction conflict diagnostic on collision, got: %s", conflictRec.Body.String())
	}
	if git("rev-parse", "main") != targetHead {
		t.Fatal("main moved after conflicting batch merge")
	}

	// 2. Batch with trailing whitespace on one branch must fail `git diff --check <targetHead> HEAD --` and leave main untouched.
	wsRec := postMergeBatch(t, f, batchPayload(f.Rev, f.app.project, targetHead, []map[string]any{
		{"source": "feat/ws", "sha": shaDirty}, {"source": "feat/ok", "sha": shaClean},
	}))
	if wsRec.Code != http.StatusBadRequest || !strings.Contains(wsRec.Body.String(), "не прошла") {
		t.Fatalf("expected 400 diff --check failure, got HTTP %d: %s", wsRec.Code, wsRec.Body.String())
	}
	if git("rev-parse", "main") != targetHead {
		t.Fatal("main moved after diff --check failure")
	}
}

func TestMergeBatchDerivedArtifactsMaterializeAndFailClosedOnMalformedPolicy(t *testing.T) {
	f, policyDir := newIsolatedMergeFixture(t)
	repo := f.app.repos[f.app.project]
	git := f.git
	baseMain := git("rev-parse", "main")

	_, sha1, _ := f.acceptOnWorktree(t, "derived b1", "feat/db1", "src/a.txt", "from-a\n", baseMain)
	_, sha2, _ := f.acceptOnWorktree(t, "derived b2", "feat/db2", "src/b.txt", "from-b\n", baseMain)

	git("switch", "main")
	if err := os.WriteFile(filepath.Join(repo.Path, "main.txt"), []byte("main\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git("add", "main.txt")
	git("commit", "-m", "main diverge")
	targetHead := git("rev-parse", "main")
	git("switch", "feat/one")
	if err := f.app.mergeService().ObserveOutOfBandCommits(t.Context()); err != nil {
		t.Fatalf("init OOB cursor: %v", err)
	}
	f.read(t)

	// 1. Malformed derived_artifacts policy must fail closed before moving main.
	t.Setenv("VRN_MERGE_CHECKS", `{"*":"true","derived_artifacts":[{"triggers":[],"outputs":["dist/"],"command":"true"}]}`)
	derivedItems := []map[string]any{{"source": "feat/db1", "sha": sha1}, {"source": "feat/db2", "sha": sha2}}
	badRec := postMergeBatch(t, f, batchPayload(f.Rev, f.app.project, targetHead, derivedItems))
	if badRec.Code == http.StatusOK || !strings.Contains(badRec.Body.String(), "VRN_MERGE_CHECKS") {
		t.Fatalf("expected fail-closed 400 on malformed derived_artifacts, got HTTP %d: %s", badRec.Code, badRec.Body.String())
	}
	if git("rev-parse", "main") != targetHead {
		t.Fatal("main moved on malformed derived_artifacts policy")
	}

	// 2. Valid derived_artifacts policy materializes combined dist/bundle.txt ONCE and verifies it in eval.
	t.Setenv("VRN_MERGE_CHECKS", "")
	os.Unsetenv("VRN_MERGE_CHECKS")
	buildCmd := `mkdir -p dist && cat src/a.txt src/b.txt main.txt > dist/bundle.txt`
	verifyCmd := `test -f dist/bundle.txt && grep -q "from-a" dist/bundle.txt && grep -q "from-b" dist/bundle.txt && grep -q "main" dist/bundle.txt`
	writeDerivedPolicy(t, policyDir, repo.Key, verifyCmd, []merge.DerivedArtifactRule{
		{Triggers: []string{"src/"}, Outputs: []string{"dist/"}, Command: buildCmd},
	})

	okRec := postMergeBatch(t, f, batchPayload(f.Rev, f.app.project, targetHead, derivedItems))
	if okRec.Code != http.StatusOK {
		t.Fatalf("expected 200 batch merge with derived_artifacts, got HTTP %d: %s", okRec.Code, okRec.Body.String())
	}
	if got := git("show", "main:dist/bundle.txt"); got != "from-a\nfrom-b\nmain" {
		t.Fatalf("unexpected main:dist/bundle.txt = %q", got)
	}
	assertBatchMergeZeroOOBAlerts(t, f, targetHead, git("rev-parse", "main"), 2)
}

func TestMergeBatchZeroOOBFalsePositives(t *testing.T) {
	f := newMergeFixture(t)
	git := f.git
	baseMain := git("rev-parse", "main")

	_, sha1, _ := f.acceptOnWorktree(t, "oob batch one", "feat/oob1", "oob1.txt", "one\n", baseMain)
	_, sha2, _ := f.acceptOnWorktree(t, "oob batch two", "feat/oob2", "oob2.txt", "two\n", baseMain)
	_, sha3, _ := f.acceptOnWorktree(t, "oob batch three", "feat/oob3", "oob3.txt", "three\n", baseMain)

	git("switch", "main")
	if err := os.WriteFile(filepath.Join(f.app.repos[f.app.project].Path, "main_oob.txt"), []byte("main\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git("add", "main_oob.txt")
	git("commit", "-m", "main diverge for oob batch")
	targetHead := git("rev-parse", "main")
	git("switch", "feat/one")

	if err := f.app.mergeService().ObserveOutOfBandCommits(t.Context()); err != nil {
		t.Fatalf("init OOB cursor: %v", err)
	}
	f.read(t)

	t.Setenv("VRN_MERGE_CHECKS", `{"*":"true"}`)
	rec := postMergeBatch(t, f, batchPayload(f.Rev, f.app.project, targetHead, []map[string]any{
		{"source": "feat/oob1", "sha": sha1}, {"source": "feat/oob2", "sha": sha2}, {"source": "feat/oob3", "sha": sha3},
	}))
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/git/merge-batch HTTP %d: %s", rec.Code, rec.Body.String())
	}
	var resp integration.MergeBatchResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode mergeBatchResponse: %v", err)
	}
	if !resp.Merged || !resp.Verified || resp.MergedCount != 3 {
		t.Fatalf("unexpected mergeBatchResponse: %+v", resp)
	}

	newMain := git("rev-parse", "main")
	assertBatchMergeZeroOOBAlerts(t, f, targetHead, newMain, 3)
}

func assertBatchMergeZeroOOBAlerts(t *testing.T, f *mergeFixture, oldMain, newMain string, wantCommits int) {
	t.Helper()
	repo := f.app.repos[f.app.project]
	chain := strings.Fields(f.git("rev-list", "--first-parent", "--reverse", oldMain+".."+newMain))
	if len(chain) != wantCommits {
		t.Fatalf("expected %d first-parent batch commits on %s..%s, got %d (%v)", wantCommits, oldMain, newMain, len(chain), chain)
	}
	q := dbgen.New(f.app.db)
	for _, sha := range chain {
		subj := f.git("show", "-s", "--format=%s", sha)
		if strings.Contains(subj, "CTX:") || strings.Contains(subj, "dry-run") {
			t.Fatalf("batch commit %s has forbidden dry-run/CTX subject: %q", sha, subj)
		}
		if !strings.HasPrefix(subj, "merge ") || !strings.HasSuffix(subj, fmt.Sprintf(" into %s", repo.Branch)) {
			t.Fatalf("batch commit %s subject = %q, want 'merge <source> into %s'", sha, subj, repo.Branch)
		}
		tracked, err := q.OOBCommitAlreadyTracked(t.Context(), dbgen.OOBCommitAlreadyTrackedParams{
			Repo:      repo.Key,
			Branch:    repo.Branch,
			CommitSha: sha,
		})
		if err != nil {
			t.Fatalf("OOBCommitAlreadyTracked(%s): %v", sha, err)
		}
		if !tracked {
			t.Fatalf("batch commit %s is missing from harness_merge_log (OOBCommitAlreadyTracked=false)", sha)
		}
	}
	if err := f.app.mergeService().ObserveGit(t.Context()); err != nil {
		t.Fatalf("observeGit: %v", err)
	}
	if err := f.app.mergeService().ObserveOutOfBandCommits(t.Context()); err != nil {
		t.Fatalf("observeOutOfBandCommits: %v", err)
	}
	var oobCount int
	if err := f.app.db.QueryRow(t.Context(), `select count(*) from git_oob_commit`).Scan(&oobCount); err != nil {
		t.Fatalf("count git_oob_commit: %v", err)
	}
	if oobCount != 0 {
		t.Fatalf("batch merge created %d false-positive git_oob_commit rows", oobCount)
	}
	var letterCount int
	if err := f.app.db.QueryRow(t.Context(), `select count(*) from message where account = $1`, oobMailAccount).Scan(&letterCount); err != nil {
		t.Fatalf("count git-oob letters: %v", err)
	}
	if letterCount != 0 {
		t.Fatalf("batch merge created %d false-positive git-oob alerts", letterCount)
	}
	cursor, err := q.GitWatchGetMainCursor(t.Context(), dbgen.GitWatchGetMainCursorParams{
		Repo:   repo.Key,
		Branch: repo.Branch,
	})
	if err != nil || cursor != newMain {
		t.Fatalf("git_main_cursor = %q (err=%v), want %s", cursor, err, newMain)
	}
}

func TestMergeBatchAllowsUnrelatedGlobalRevBumpAndRejectsTargetMutations(t *testing.T) {
	f := newMergeFixture(t)
	git := f.git
	repo := f.app.repos[f.app.project]
	baseMain := git("rev-parse", "main")

	_, sha1, _ := f.acceptOnWorktree(t, "rev batch one", "feat/rb1", "rb1.txt", "one\n", baseMain)
	_, sha2, _ := f.acceptOnWorktree(t, "rev batch two", "feat/rb2", "rb2.txt", "two\n", baseMain)
	approvedRev := f.Rev

	git("switch", "main")
	git("commit", "--allow-empty", "-m", "main diverge batch rev")
	targetHead := git("rev-parse", "main")
	git("switch", "feat/one")
	f.read(t)

	postBatch := func(payload map[string]any) *httptest.ResponseRecorder { return postMergeBatch(t, f, payload) }
	makePayload := func(rev int64, head string, items []map[string]any) map[string]any {
		return batchPayload(rev, f.app.project, head, items)
	}
	items1 := []map[string]any{{"source": "feat/rb1", "sha": sha1}, {"source": "feat/rb2", "sha": sha2}}

	// Reject rev predating batch task updated_rev or exceeding current global rev.
	t.Setenv("VRN_MERGE_CHECKS", `{"*":"true"}`)
	for _, badRev := range []int64{approvedRev - 1, approvedRev + 99} {
		rec := postBatch(makePayload(badRev, targetHead, items1))
		if rec.Code != http.StatusConflict || git("rev-parse", "main") != targetHead {
			t.Fatalf("batch rev=%d: got HTTP %d (%s), want 409 and unchanged main", badRev, rec.Code, rec.Body.String())
		}
	}

	// Advance global rev via an unrelated task BEFORE and DURING prepareBatchMerge.
	f.post(t, Command{Action: "create", Repo: repo.Key, Title: "unrelated batch pre"}, 200)
	started := filepath.Join(t.TempDir(), "batch-started")
	release := filepath.Join(t.TempDir(), "batch-release")
	t.Setenv("VRN_MERGE_CHECKS", `{"*":"touch '`+started+`' && while [ ! -f '`+release+`' ]; do sleep 0.02; done"}`)

	batchDone := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		batchDone <- postBatch(makePayload(approvedRev, targetHead, items1))
	}()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, err := os.Stat(started); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for batch merge eval to start")
		}
		time.Sleep(15 * time.Millisecond)
	}
	f.post(t, Command{Action: "create", Repo: repo.Key, Title: "unrelated batch during prepare"}, 200)
	if err := os.WriteFile(release, []byte("go\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	rec := <-batchDone
	f.read(t)
	var resp integration.MergeBatchResponse
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &resp) != nil || !resp.Merged || !resp.Verified || resp.MergedCount != 2 {
		t.Fatalf("expected batch merge to succeed across unrelated rev bumps, got HTTP %d: %s", rec.Code, rec.Body.String())
	}

	// Reject batch when any task in the batch itself changes (updated_rev > input.Rev) or TargetHead moves.
	t.Setenv("VRN_MERGE_CHECKS", `{"*":"true"}`)
	headBefore2 := git("rev-parse", "main")
	task3ID, sha3, _ := f.acceptOnWorktree(t, "rev batch three", "feat/rb3", "rb3.txt", "three\n", headBefore2)
	_, sha4, _ := f.acceptOnWorktree(t, "rev batch four", "feat/rb4", "rb4.txt", "four\n", headBefore2)
	batch2Rev := f.Rev
	items2 := []map[string]any{{"source": "feat/rb3", "sha": sha3}, {"source": "feat/rb4", "sha": sha4}}

	f.post(t, Command{Action: "ask", Task: task3ID, Title: "Batch member mutated", Body: "Must fail 409", Options: []string{"A", "B"}}, 200)
	if staleRec := postBatch(makePayload(batch2Rev, headBefore2, items2)); staleRec.Code != http.StatusConflict || git("rev-parse", "main") != headBefore2 {
		t.Fatalf("expected 409 after mutating batch task, got HTTP %d: %s", staleRec.Code, staleRec.Body.String())
	}

	git("switch", "main")
	git("commit", "--allow-empty", "-m", "main moved before batch 2")
	movedMain := git("rev-parse", "main")
	git("switch", "feat/one")
	if movedRec := postBatch(makePayload(f.Rev, headBefore2, items2)); movedRec.Code == http.StatusOK || git("rev-parse", "main") != movedMain {
		t.Fatalf("expected rejection when targetHead moved before batch 2, got HTTP %d: %s", movedRec.Code, movedRec.Body.String())
	}
}

func TestPlanSafeBatchesBLRD(t *testing.T) {
	f := newMergeFixture(t)
	git := f.git
	repo := f.app.repos[f.app.project]
	baseMain := git("rev-parse", "main")

	_, _, _ = f.acceptOnWorktree(t, "plan alpha", "feat/p1", "pkg/alpha/a.go", "package alpha\n", baseMain)
	_, sha2, _ := f.acceptOnWorktree(t, "plan beta", "feat/p2", "pkg/beta/b.go", "package beta\n", baseMain)
	_, _, _ = f.acceptOnWorktree(t, "plan sec", "feat/p3", "internal/security/rule.go", "package security\n", baseMain)

	git("switch", "main")
	git("commit", "--allow-empty", "-m", "main diverge for blrd plan")
	targetHead := git("rev-parse", "main")
	git("switch", "feat/one")
	f.read(t)
	t.Setenv("VRN_MERGE_CHECKS", `{"*":"true"}`)

	svc := f.app.mergeService()
	disjointPlan, err := svc.PlanSafeBatches(t.Context(), integration.MergeBatchRequest{
		Rev: f.Rev, Repo: f.app.project, Target: "main", TargetHead: targetHead,
		Sources: []string{"feat/p1", "feat/p2", "feat/p3"},
	})
	if err != nil {
		t.Fatalf("PlanSafeBatches disjoint failed: %v", err)
	}
	if disjointPlan.Assessment.BatchSize != 3 || disjointPlan.Assessment.OverlapFiles != 0 || disjointPlan.Assessment.HighRiskFiles != 1 || disjointPlan.Assessment.DistinctPackages != 3 {
		t.Fatalf("unexpected disjoint assessment: %+v", disjointPlan.Assessment)
	}
	if len(disjointPlan.SafeBatches) != 1 || len(disjointPlan.SafeBatches[0].Plans) != 3 {
		t.Fatalf("expected non-overlapping branches combined into 1 safe sub-batch, got %+v", disjointPlan.SafeBatches)
	}

	commitOverlap := func(branch, body string) string {
		wt := filepath.Join(filepath.Dir(repo.Path), "wt-"+strings.ReplaceAll(branch, "/", "-"))
		git("worktree", "add", "-b", branch, wt, baseMain)
		return writeWorktreeCommit(t, wt, "shared/core.txt", body, "feat: "+branch)
	}
	shaOv1, shaOv2 := commitOverlap("feat/ov1", "v1\n"), commitOverlap("feat/ov2", "v2\n")
	ovPlan, err := integration.AssessBatchCandidates(t.Context(), repo, targetHead, []gitcheck.Integration{
		{Source: "feat/ov1", SHA: shaOv1}, {Source: "feat/ov2", SHA: shaOv2}, {Source: "feat/p2", SHA: sha2},
	}, merge.DefaultBatchRiskConfig())
	if err != nil {
		t.Fatalf("AssessBatchCandidates overlapping failed: %v", err)
	}
	if ovPlan.Assessment.OverlapFiles != 1 || ovPlan.Assessment.RiskScore <= 0 || len(ovPlan.SafeBatches) != 2 {
		t.Fatalf("expected overlapping candidates split into 2 safe sub-batches with overlap risk, got %+v", ovPlan)
	}
	if len(ovPlan.SafeBatches[0].Plans) != 1 || ovPlan.SafeBatches[0].Plans[0].Plan.Source != "feat/ov1" ||
		len(ovPlan.SafeBatches[1].Plans) != 2 || ovPlan.SafeBatches[1].Risk.OverlapFiles != 0 {
		t.Fatalf("expected feat/ov1 isolated and feat/ov2+feat/p2 combined without overlap, got %+v", ovPlan.SafeBatches)
	}
	if git("rev-parse", "main") != targetHead {
		t.Fatal("PlanSafeBatches/AssessBatchCandidates mutated main HEAD")
	}
}

func TestMergeBatchBisectDiagnosticsFailClosed(t *testing.T) {
	f := newMergeFixture(t)
	git := f.git
	baseMain := git("rev-parse", "main")

	_, _, _ = f.acceptOnWorktree(t, "bisect clean A", "feat/ba", "ba.txt", "ok a\n", baseMain)
	_, _, _ = f.acceptOnWorktree(t, "bisect clean B", "feat/bb", "bb.txt", "ok b\n", baseMain)
	_, _, _ = f.acceptOnWorktree(t, "bisect culprit C", "feat/bc", "bc_bad.txt", "bad c\n", baseMain)
	git("switch", "main")
	git("commit", "--allow-empty", "-m", "main diverge for bisect")
	targetHead := git("rev-parse", "main")
	git("switch", "feat/one")
	f.read(t)
	codeA, codeB, codeC := fmt.Sprintf("VRN-%d", f.Tasks[0].Number), fmt.Sprintf("VRN-%d", f.Tasks[1].Number), fmt.Sprintf("VRN-%d", f.Tasks[2].Number)
	svc := f.app.mergeService()

	// 1. 3-branch batch [A, B, C] where C breaks integration check while A and B pass.
	t.Setenv("VRN_MERGE_CHECKS", `{"*":"test ! -f bc_bad.txt"}`)
	_, err := svc.MergeBatchFromMail(t.Context(), integration.MergeBatchRequest{
		Rev: f.Rev, Repo: f.app.project, Target: "main", TargetHead: targetHead,
		Sources: []string{"feat/ba", "feat/bb", "feat/bc"}, Confirm: true,
	})
	if err == nil || git("rev-parse", "main") != targetHead {
		t.Fatalf("expected fail-closed error with unchanged main, err=%v head=%s", err, git("rev-parse", "main"))
	}
	for _, want := range []string{"Диагностика бисекции", "вероятная причина", codeC, "feat/bc", "совместимые отдельно", codeA, codeB, "Целевая ветка не изменена"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("culprit diagnostic missing %q in error: %s", want, err.Error())
		}
	}

	// 2. Interaction conflict: A passes alone, B passes alone, A+B fails together.
	t.Setenv("VRN_MERGE_CHECKS", `{"*":"sh -c 'if [ -f ba.txt ] && [ -f bb.txt ]; then exit 1; fi'"}`)
	_, err = svc.MergeBatchFromMail(t.Context(), integration.MergeBatchRequest{
		Rev: f.Rev, Repo: f.app.project, Target: "main", TargetHead: targetHead,
		Sources: []string{"feat/ba", "feat/bb"}, Confirm: true,
	})
	if err == nil || git("rev-parse", "main") != targetHead {
		t.Fatalf("expected fail-closed interaction conflict with unchanged main, err=%v head=%s", err, git("rev-parse", "main"))
	}
	for _, want := range []string{"Диагностика бисекции", "конфликт взаимодействия", codeA, "feat/ba", codeB, "feat/bb", "Целевая ветка не изменена"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("interaction conflict diagnostic missing %q in error: %s", want, err.Error())
		}
	}
}
