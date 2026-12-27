package integration_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"vernier/internal/desk/merge"
	"vernier/internal/desk/orchestration/integration"
	"vernier/internal/desk/transaction"
	"vernier/internal/openspec"
)

type mergeFixture struct {
	*projectFixture
}

func newMergeFixture(t *testing.T) *mergeFixture {
	t.Helper()
	return &mergeFixture{newProjectFixture(t)}
}

func (f *mergeFixture) accept(t *testing.T, title string) string {
	t.Helper()
	repo := f.app.repos[f.app.project]
	id := f.post(t, Command{Action: "create", Repo: repo.Key, Title: title}, 200)
	f.post(t, Command{Action: "plan", Task: id, Rows: []Criteria{{Text: title}}}, 200)
	current := func() card { return f.Tasks[len(f.Tasks)-1] }
	f.post(t, Command{Action: "approve", ID: current().Request}, 200)
	start := Command{Rev: f.Rev, Action: "start", Task: id, Part: "R1", Root: repo.Path, Branch: "feat/one", SHA: f.git("rev-parse", "HEAD")}
	run := acceptedAction(t, postFeature(f.handler, start)).Run
	f.read(t)
	if run == 0 {
		t.Fatal("missing run")
	}
	f.git("commit", "--allow-empty", "-m", "test: "+title)
	sha := f.git("rev-parse", "HEAD")
	f.post(t, Command{Action: "submit", Task: id, Part: start.Part, Root: start.Root, Branch: start.Branch, Run: run, SHA: sha, Body: "tested"}, 200)
	f.post(t, Command{Action: "approve", ID: current().Parts[0].Request}, 200)
	if current().State != "merge_due" {
		t.Fatalf("not waiting for merge: %+v", current())
	}
	return sha
}

func (f *mergeFixture) confirmation(sha string) map[string]any {
	return map[string]any{"rev": f.Rev, "repo": f.app.project, "source": "feat/one", "target": "main",
		"sha": sha, "targetHead": f.git("rev-parse", "main"), "confirm_l4": true}
}

func mergeMailRequest(t *testing.T, input map[string]any) *http.Request {
	t.Helper()
	body, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("POST", origin+"/api/git/merge", bytes.NewReader(body))
	req.Header.Set("X-VRN-Desk", "1")
	req.Header.Set("Origin", origin)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	return req
}

func TestMergeMailGuards(t *testing.T) {
	for _, test := range []struct {
		project, omit string
		want          int
	}{
		{"", "", 405},
		{"project", "Sec-Fetch-Site", 403},
		{"project", "Origin", 403},
		{"project", "Content-Type", 403},
		{"project", "X-VRN-Desk", 403},
	} {
		h := (&App{project: test.project}).Handler(testHost)
		req := mergeMailRequest(t, nil)
		attachOperatorSession(req, h, testHost)
		if test.omit != "" {
			req.Header.Del(test.omit)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != test.want {
			t.Errorf("%+v: got HTTP %d", test, rec.Code)
		}
	}
}

func (f *mergeFixture) merge(t *testing.T, input map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	req := mergeMailRequest(t, input)
	attachOperatorSession(req, f.handler, testHost)
	f.handler.ServeHTTP(rec, req)
	f.read(t)
	return rec
}

func (f *mergeFixture) reject(t *testing.T, input map[string]any) {
	t.Helper()
	before := f.snapshot
	refs := f.git("show-ref", "--head")
	log := f.git("reflog", "main")
	rec := f.merge(t, input)
	if rec.Code != 400 && rec.Code != 409 {
		t.Fatalf("expected rejection of %v, HTTP %d: %s", input, rec.Code, rec.Body)
	}
	if refs != f.git("show-ref", "--head") || log != f.git("reflog", "main") {
		t.Fatal("rejected merge changed Git refs or reflog")
	}
	if diff := cmp.Diff(before, f.snapshot); diff != "" {
		t.Fatalf("merge state (-want +got):\n%s", diff)
	}
}

func (f *mergeFixture) applyMerge(t *testing.T, input map[string]any, verified bool) {
	t.Helper()
	rec := f.merge(t, input)
	var result struct {
		Rev      int64
		Merged   bool
		Verified *bool
	}
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &result) != nil || !result.Merged || result.Verified == nil || *result.Verified != verified {
		t.Fatalf("expected merged with verified=%v, HTTP %d: %s", verified, rec.Code, rec.Body)
	}
	if result.Rev != f.Rev {
		t.Fatalf("merge response rev = %d, want %d", result.Rev, f.Rev)
	}
	if f.git("rev-parse", "main") != input["sha"] || f.git("rev-parse", "feat/one") != input["sha"] {
		t.Fatal("wrong branch tips after merge")
	}
}

func TestMergeAcceptedChain(t *testing.T) {
	f := newMergeFixture(t)
	git := f.git
	first := f.accept(t, "first")
	tip := f.accept(t, "second")
	input := f.confirmation(tip)
	git("branch", "alias", tip)
	git("branch", "other", "main")
	for field, value := range map[string]any{
		"rev": f.Rev - 1, "repo": "wrong", "source": "alias", "target": "other",
		"sha": first, "targetHead": first, "confirm_l4": false,
	} {
		bad := maps.Clone(input)
		bad[field] = value
		f.reject(t, bad)
	}
	missing := maps.Clone(input)
	delete(missing, "confirm_l4")
	f.reject(t, missing)

	git("switch", "main")
	f.reject(t, input)
	git("switch", "other")
	git("branch", "-f", "main", first)
	f.reject(t, input)
	git("branch", "-f", "main", "other")
	git("commit", "--allow-empty", "-m", "test: local work")
	root := f.app.repos[f.app.project].Path
	for _, name := range []string{"staged", "untracked"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
	}
	git("add", "staged")
	work := func() []string {
		return []string{git("branch", "--show-current"), git("rev-parse", "HEAD"), git("status", "--porcelain"),
			git("ls-files", "--stage"), git("hash-object", "staged", "untracked")}
	}
	before := work()
	f.applyMerge(t, input, true)
	if f.Rev != input["rev"].(int64)+1 {
		t.Fatalf("expected one revision for both proofs, got %d after %v", f.Rev, input["rev"])
	}
	if git("ls-tree", "--name-only", "main") != "" {
		t.Fatal("merge included local edits")
	}
	if diff := cmp.Diff(before, work()); diff != "" {
		t.Fatalf("checkout (-want +got):\n%s", diff)
	}
	if len(f.Tasks) != 2 {
		t.Fatal(f.Tasks)
	}
	for i, sha := range []string{first, tip} {
		row := f.Tasks[i]
		var reviewed, head string
		err := f.app.db.QueryRow(t.Context(), "select reviewed_commit,observed_head from git_proof where request_id=$1 and repo=$2 and branch='main'", row.Parts[0].Request, f.app.project).Scan(&reviewed, &head)
		if err != nil || row.State != "evidence_complete" || reviewed != sha || head != tip {
			t.Fatalf("proof for %s: %s %s, state %s: %v", sha, reviewed, head, row.State, err)
		}
	}
	f.reject(t, input)
	f.reject(t, f.confirmation(tip))
}

func TestMergeRejectsUnreviewedChanges(t *testing.T) {
	f := newMergeFixture(t)
	input := f.confirmation(f.accept(t, "first"))
	f.git("commit", "--allow-empty", "-m", "test: unreviewed")
	f.reject(t, input)
	// Simulate a target rollback after review to exercise the final L4 guard.
	original := f.git("rev-parse", "main")
	f.git("branch", "-f", "main", "HEAD")
	tip := f.accept(t, "second")
	f.git("branch", "-f", "main", original)
	f.reject(t, f.confirmation(tip))
}

func TestMergeRecoversProof(t *testing.T) {
	f := newMergeFixture(t)
	tip := f.accept(t, "reviewed")
	input := f.confirmation(tip)
	ctx := t.Context()
	if _, err := f.app.db.Exec(ctx, "alter table git_proof add constraint fail_proof check (false)"); err != nil {
		t.Fatal(err)
	}
	f.applyMerge(t, input, false)
	if row := f.Tasks[0]; row.State != "merge_due" || row.History[0].Proof != "" {
		t.Fatalf("task closed without proof: %+v", row)
	}
	log := f.git("reflog", "main")
	if _, err := f.app.db.Exec(ctx, "alter table git_proof drop constraint fail_proof"); err != nil {
		t.Fatal(err)
	}
	if err := f.app.mergeService().ObserveGit(ctx); err != nil {
		t.Fatal(err)
	}
	f.read(t)
	if row := f.Tasks[0]; row.State != "evidence_complete" || row.History[0].Proof != tip || log != f.git("reflog", "main") {
		t.Fatalf("failed to recover proof without another Git write: %+v", row)
	}
}

func TestMergeThreeWayDivergedAndL0Proof(t *testing.T) {
	f := newMergeFixture(t)
	git, root := f.git, f.app.repos[f.app.project].Path
	writeCommit := func(file, body, msg string) string {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, file), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		git("add", file)
		git("commit", "-m", msg)
		return git("rev-parse", "HEAD")
	}
	// Accept a real file change on feat/one.
	repo := f.app.repos[f.app.project]
	id := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "feat three-way"}, 200)
	f.post(t, Command{Action: "plan", Task: id, Rows: []Criteria{{Text: "feat three-way", Paths: []string{"feature.txt"}}}}, 200)
	current := func() card { return f.Tasks[len(f.Tasks)-1] }
	f.post(t, Command{Action: "approve", ID: current().Request}, 200)
	start := Command{Rev: f.Rev, Action: "start", Task: id, Part: "R1", Root: repo.Path, Branch: "feat/one", SHA: git("rev-parse", "HEAD")}
	run := acceptedAction(t, postFeature(f.handler, start)).Run
	f.read(t)
	sha := writeCommit("feature.txt", "feature content\n", "feat: add feature.txt")
	f.post(t, Command{Action: "submit", Task: id, Part: "R1", Root: start.Root, Branch: start.Branch, Run: run, SHA: sha, Body: "tested"}, 200)
	f.post(t, Command{Action: "approve", ID: current().Parts[0].Request}, 200)
	// Advance main on a disjoint file, then switch back to feat/one.
	git("switch", "main")
	mainAhead := writeCommit("main_only.txt", "main content\n", "main: disjoint commit")
	git("switch", "feat/one")
	// Refresh state and verify snapshot reports mergeMode="three_way" and canMerge=true.
	f.read(t)
	var snap struct {
		Merges []struct {
			SHA       string   `json:"sha"`
			MergeMode string   `json:"mergeMode"`
			CanMerge  bool     `json:"canMerge"`
			Conflicts []string `json:"conflicts"`
			Warnings  []string `json:"warnings"`
		} `json:"merges"`
	}
	req := httptest.NewRequest("GET", origin+"/api/state", nil)
	req.Header.Set("X-VRN-Desk", "1")
	attachOperatorSession(req, f.handler, testHost)
	rec := httptest.NewRecorder()
	f.handler.ServeHTTP(rec, req)
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &snap) != nil {
		t.Fatalf("GET /api/state failed: %d %s", rec.Code, rec.Body)
	}
	if len(snap.Merges) != 1 || snap.Merges[0].MergeMode != "three_way" || !snap.Merges[0].CanMerge || len(snap.Merges[0].Warnings) != 0 {
		t.Fatalf("expected clean three_way integration, got %+v", snap.Merges)
	}
	// Execute contactless 3-way merge through Mail endpoint.
	input := f.confirmation(sha)
	input["targetHead"] = mainAhead
	mergeRec := f.merge(t, input)
	var mergeResp struct {
		Rev      int64  `json:"rev"`
		Merged   bool   `json:"merged"`
		Verified bool   `json:"verified"`
		Mode     string `json:"mode"`
	}
	if mergeRec.Code != 200 || json.Unmarshal(mergeRec.Body.Bytes(), &mergeResp) != nil || !mergeResp.Merged || !mergeResp.Verified || mergeResp.Mode != "three_way" || mergeResp.Rev != f.Rev {
		t.Fatalf("expected verified three_way merge with rev=%d, got HTTP %d %s", f.Rev, mergeRec.Code, mergeRec.Body)
	}
	newMain := git("rev-parse", "main")
	parents := strings.Fields(git("rev-list", "--parents", "-n", "1", newMain))
	if len(parents) != 3 || parents[1] != mainAhead || parents[2] != sha {
		t.Fatalf("expected 2-parent merge commit (%s, %s), got %v", mainAhead, sha, parents)
	}
	// Verify L0 git_proof and evidence_complete state.
	var reviewed, observed string
	if err := f.app.db.QueryRow(t.Context(), "select reviewed_commit,observed_head from git_proof where request_id=$1 and repo=$2 and branch='main'", current().Parts[0].Request, f.app.project).Scan(&reviewed, &observed); err != nil {
		t.Fatalf("missing git_proof after 3-way merge: %v", err)
	}
	if reviewed != sha || observed != newMain || current().State != "evidence_complete" {
		t.Fatalf("unexpected proof/state: reviewed=%s observed=%s state=%s", reviewed, observed, current().State)
	}
}

func TestMergeDoesNotBlockCheckWrite(t *testing.T) {
	f := newMergeFixture(t)
	repo, git := f.app.repos[f.app.project], f.git
	// Create task 1 (ready to merge on feat/one).
	sha := f.accept(t, "merge-target")
	// Create task 2 with an active work_run on a second worktree so we can invoke checkWrite
	// concurrently while task 1's three-way merge runs a slow Git check.
	other := filepath.Join(filepath.Dir(repo.Path), "wt-concurrent")
	git("worktree", "add", "-b", "feat/two", other, "main")
	task2 := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Concurrent check-write"}, 200)
	f.post(t, Command{Action: "plan", Task: task2, Rows: []Criteria{{Text: "Edit docs", Paths: []string{"docs/"}}}}, 200)
	f.post(t, Command{Action: "approve", ID: f.Tasks[len(f.Tasks)-1].Request}, 200)
	otherHead := git("rev-parse", "main")
	run2 := acceptedAction(t, postFeature(f.handler, Command{Rev: f.Rev, Action: "start", Task: task2, Part: "R1", Root: other, Branch: "feat/two", SHA: otherHead})).Run
	f.read(t)
	// Advance main so task 1 requires a three-way merge with a marker-signaled merge check.
	git("switch", "main")
	git("commit", "--allow-empty", "-m", "main: diverge")
	git("switch", "feat/one")
	f.read(t)

	startedMarker := filepath.Join(t.TempDir(), "merge-started")
	releaseMarker := filepath.Join(t.TempDir(), "merge-release")
	t.Setenv("VRN_MERGE_CHECKS", `{"*":"touch '`+startedMarker+`' && while [ ! -f '`+releaseMarker+`' ]; do sleep 0.02; done"}`)

	mergeRev := f.Rev
	input := f.confirmation(sha)
	mergeDone := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		rec := httptest.NewRecorder()
		req := mergeMailRequest(t, input)
		attachOperatorSession(req, f.handler, testHost)
		f.handler.ServeHTTP(rec, req)
		mergeDone <- rec
	}()

	// Wait until the merge check subprocess is actively running.
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, err := os.Stat(startedMarker); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for merge check subprocess to start")
		}
		time.Sleep(15 * time.Millisecond)
	}

	// While merge is actively executing Git I/O, checkWrite must complete immediately without stalling.
	start := time.Now()
	resp, err := f.app.transactions().CheckWrite(t.Context(), transaction.WriteRequest{
		Rev: mergeRev, Run: run2, Plan: 1, Task: task2, Part: "R1",
		Repo: repo.Key, Root: other, Branch: "feat/two", SHA: otherHead,
		Paths: []string{"docs/guide.md"},
	})
	elapsed := time.Since(start)
	if err != nil || !resp.Allowed {
		_ = os.WriteFile(releaseMarker, []byte("go"), 0o600)
		<-mergeDone
		t.Fatalf("concurrent checkWrite failed during merge: resp=%+v err=%v", resp, err)
	}
	if elapsed > 2*time.Second {
		_ = os.WriteFile(releaseMarker, []byte("go"), 0o600)
		<-mergeDone
		t.Fatalf("concurrent checkWrite stalled during merge: elapsed=%v", elapsed)
	}

	// Release the merge check and verify the merge completes cleanly.
	if err := os.WriteFile(releaseMarker, []byte("go"), 0o600); err != nil {
		t.Fatal(err)
	}
	rec := <-mergeDone
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"merged":true`) {
		t.Fatalf("merge failed after release: HTTP %d %s", rec.Code, rec.Body)
	}
}

func TestMergeFastForwardRunsL4MergeChecksAndVerifiesTreeSHA(t *testing.T) {
	f, _ := newIsolatedMergeFixture(t)
	repo, git := f.app.repos[f.app.project], f.git
	id := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "ff l4 check"}, 200)
	f.post(t, Command{Action: "plan", Task: id, Rows: []Criteria{{Text: "add code", Paths: []string{"go.mod", "app.go"}}}}, 200)
	f.post(t, Command{Action: "approve", ID: f.Tasks[0].Request}, 200)
	start := Command{Rev: f.Rev, Action: "start", Task: id, Part: "R1", Root: repo.Path, Branch: "feat/one", SHA: git("rev-parse", "HEAD")}
	run := acceptedAction(t, postFeature(f.handler, start)).Run
	f.read(t)
	if err := os.WriteFile(filepath.Join(repo.Path, "go.mod"), []byte("module example.com/ffcheck\n\ngo 1.22\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo.Path, "app.go"), []byte("package ffcheck\n\nfunc Value() int { return 42 }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git("add", "go.mod", "app.go")
	git("commit", "-m", "feat: add app.go")
	sha := git("rev-parse", "HEAD")
	f.post(t, Command{Action: "submit", Task: id, Part: "R1", Root: repo.Path, Branch: "feat/one", Run: run, SHA: sha, Body: "added app.go"}, 200)
	f.post(t, Command{Action: "approve", ID: f.Tasks[0].Parts[0].Request}, 200)
	mainBefore := git("rev-parse", "main")
	// 1. Without VRN_MERGE_CHECKS, Fast-Forward code merge must be rejected.
	t.Setenv("VRN_MERGE_CHECKS", "{}")
	rec := f.merge(t, f.confirmation(sha))
	if rec.Code == 200 || git("rev-parse", "main") != mainBefore {
		t.Fatalf("expected FF merge rejection without checks, got HTTP %d: %s", rec.Code, rec.Body)
	}
	// 2. Failing L4 check blocks Fast-Forward merge.
	t.Setenv("VRN_MERGE_CHECKS", `{"*":"exit 1"}`)
	rec = f.merge(t, f.confirmation(sha))
	if rec.Code == 200 || !strings.Contains(rec.Body.String(), "не прошла") || git("rev-parse", "main") != mainBefore {
		t.Fatalf("expected FF merge rejection on failing check, got HTTP %d: %s", rec.Code, rec.Body)
	}
	// 3. Zero-test go test command (exit 0 with [no test files]) blocks Fast-Forward merge.
	t.Setenv("VRN_MERGE_CHECKS", `{"*":"go test ./..."}`)
	rec = f.merge(t, f.confirmation(sha))
	if rec.Code == 200 || git("rev-parse", "main") != mainBefore {
		t.Fatalf("expected FF merge rejection on 0-test go test, got HTTP %d: %s", rec.Code, rec.Body)
	}
	// 4. Passing L4 check executes inside eval and allows Fast-Forward merge.
	marker := filepath.Join(t.TempDir(), "ff-ran")
	t.Setenv("VRN_MERGE_CHECKS", `{"*":"test -f app.go && touch '`+marker+`'"}`)
	rec = f.merge(t, f.confirmation(sha))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"merged":true`) || git("rev-parse", "main") != sha {
		t.Fatalf("expected FF merge success with passing L4 check, got HTTP %d: %s", rec.Code, rec.Body)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("expected L4 check command to execute on Fast-Forward merge: %v", err)
	}

	// 5. verificationKey requires matching TreeSHA and incorporates it into the key.
	sha40, treeA, treeB := strings.Repeat("a", 40), strings.Repeat("b", 40), strings.Repeat("c", 40)
	part := merge.Part{Key: "R1", State: "accepted", Request: 7, Commits: map[string]string{"repo": sha40}}
	makeHist := func(tree string) []merge.Review {
		return []merge.Review{{ID: 7, Key: "R1", Decision: "approve", Commits: map[string]string{"repo": sha40}, Evidence: []openspec.ScenarioEvidence{{
			Scenario: "S", Required: true, Status: openspec.EvidencePassed, Test: "pkg_test.go#TestS", SHA: sha40, TreeSHA: tree,
		}}}}
	}
	if _, ok := part.VerificationKey(makeHist(""), "repo", "S", treeA); ok {
		t.Fatal("expected empty TreeSHA to be rejected by verificationKey")
	}
	if _, ok := part.VerificationKey(makeHist(treeB), "repo", "S", treeA); ok {
		t.Fatal("expected mismatched TreeSHA to be rejected by verificationKey")
	}
	kA, okA := part.VerificationKey(makeHist(treeA), "repo", "S", treeA)
	kB, okB := part.VerificationKey(makeHist(treeB), "repo", "S", treeB)
	if !okA || !okB || kA == kB || !strings.Contains(kA, treeA) {
		t.Fatalf("verificationKey did not bind TreeSHA: kA=%q (%v) kB=%q (%v)", kA, okA, kB, okB)
	}
}

func TestMergePostFinalizeWithoutCancelAndBatchRev(t *testing.T) {
	f := newMergeFixture(t)
	sha := f.accept(t, "detached post-merge")
	targetHead := f.git("rev-parse", "main")
	beforeRev := f.Rev
	t.Setenv("VRN_GIT_AUTO_FETCH", "1")
	t.Setenv("VRN_GIT_REMOTE", "missing-remote")

	// Hold an exclusive lock on harness_merge_log so recordReviewedMerge pauses right after Git updates main.
	tx, err := f.app.db.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(t.Context()) }()
	if _, err := tx.Exec(t.Context(), `LOCK TABLE harness_merge_log IN EXCLUSIVE MODE`); err != nil {
		t.Fatal(err)
	}

	reqCtx, cancelReq := context.WithCancel(t.Context())
	defer cancelReq()
	type mergeOut struct {
		resp integration.MergeResponse
		err  error
	}
	done := make(chan mergeOut, 1)
	go func() {
		resp, mErr := f.app.mergeService().MergeFromMail(reqCtx, integration.MergeRequest{
			Rev: beforeRev, Repo: f.app.project, Source: "feat/one", Target: "main", SHA: sha, TargetHead: targetHead, Confirm: true,
		})
		done <- mergeOut{resp: resp, err: mErr}
	}()
	deadline := time.Now().Add(10 * time.Second)
	for f.git("rev-parse", "main") != sha {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for main ref update")
		}
		time.Sleep(15 * time.Millisecond)
	}
	// Cancel caller context AFTER ref update and BEFORE harness_merge_log + observeGitRepo finish.
	cancelReq()
	if err := tx.Rollback(t.Context()); err != nil {
		t.Fatal(err)
	}
	out := <-done
	f.read(t)
	if out.err != nil || !out.resp.Merged || !out.resp.Verified || out.resp.Rev != f.Rev || out.resp.Rev <= beforeRev {
		t.Fatalf("detached post-merge failed: resp=%+v err=%v f.Rev=%d", out.resp, out.err, f.Rev)
	}
	if f.Tasks[0].State != "evidence_complete" || f.Tasks[0].History[0].Proof != sha {
		t.Fatalf("expected git_proof recorded under WithoutCancel: %+v", f.Tasks[0])
	}
	var logCount int
	if err := f.app.db.QueryRow(t.Context(), `SELECT count(*) FROM harness_merge_log WHERE applied_sha = $1`, sha).Scan(&logCount); err != nil || logCount != 1 {
		t.Fatalf("expected harness_merge_log row under WithoutCancel, count=%d err=%v", logCount, err)
	}
	// Verify MergeBatchResponse also returns the updated rev.
	baseMain := f.git("rev-parse", "main")
	_, _, _ = f.acceptOnWorktree(t, "batch rev", "feat/brev", "brev.txt", "ok\n", baseMain)
	f.git("switch", "main")
	f.git("commit", "--allow-empty", "-m", "main diverge batch rev")
	batchHead := f.git("rev-parse", "main")
	f.git("switch", "feat/one")
	f.read(t)
	batchBefore := f.Rev
	t.Setenv("VRN_MERGE_CHECKS", `{"*":"true"}`)
	bResp, bErr := f.app.mergeService().MergeBatchFromMail(t.Context(), integration.MergeBatchRequest{
		Rev: batchBefore, Repo: f.app.project, Target: "main", TargetHead: batchHead, Sources: []string{"feat/brev"}, Confirm: true,
	})
	f.read(t)
	if bErr != nil || !bResp.Merged || !bResp.Verified || bResp.Rev != f.Rev || bResp.Rev <= batchBefore {
		t.Fatalf("batch merge rev mismatch: resp=%+v err=%v f.Rev=%d", bResp, bErr, f.Rev)
	}
}

func TestMergeOnMergeCompletedCallback(t *testing.T) {
	f := newMergeFixture(t)
	sha := f.accept(t, "telegram merge notify")
	wantTaskKey := fmt.Sprintf("VRN-%d", f.Tasks[0].Number)
	mainHead := f.git("rev-parse", "main")
	events := make(chan integration.MergeCompletedEvent, 2)
	release := make(chan struct{})
	svc := f.app.mergeService()
	svc.OnMergeCompleted = func(_ context.Context, ev integration.MergeCompletedEvent) {
		<-release
		events <- ev
	}
	// Rejected / aborted merges must NOT fire OnMergeCompleted.
	if _, err := svc.MergeFromMail(t.Context(), integration.MergeRequest{
		Rev: f.Rev, Repo: f.app.project, Source: "feat/one", Target: "main", SHA: sha, TargetHead: mainHead, Confirm: false,
	}); err == nil {
		t.Fatal("expected unconfirmed merge to fail")
	}
	if _, err := svc.MergeFromMail(t.Context(), integration.MergeRequest{
		Rev: f.Rev, Repo: f.app.project, Source: "feat/one", Target: "main", SHA: sha, TargetHead: strings.Repeat("0", 40), Confirm: true,
	}); err == nil {
		t.Fatal("expected mismatched targetHead merge to fail")
	}
	// Successful merge returns immediately (non-blocking) even while callback is blocked on release.
	resp, err := svc.MergeFromMail(t.Context(), integration.MergeRequest{
		Rev: f.Rev, Repo: f.app.project, Source: "feat/one", Target: "main", SHA: sha, TargetHead: mainHead, Confirm: true,
	})
	if err != nil || !resp.Merged || !resp.Verified {
		close(release)
		t.Fatalf("expected verified merge success: resp=%+v err=%v", resp, err)
	}
	close(release)
	select {
	case ev := <-events:
		if !slices.Equal(ev.TaskKeys, []string{wantTaskKey}) || ev.TargetBranch != "main" ||
			ev.SourceBranch != "feat/one" || ev.MergeSHA != sha || ev.Rev != resp.Rev || !ev.Verified || ev.Private {
			t.Fatalf("unexpected MergeCompletedEvent: %+v (want task=%s sha=%s rev=%d)", ev, wantTaskKey, sha, resp.Rev)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for OnMergeCompleted callback")
	}
	select {
	case extra := <-events:
		t.Fatalf("unexpected duplicate/spurious OnMergeCompleted event: %+v", extra)
	case <-time.After(50 * time.Millisecond):
	}
}
