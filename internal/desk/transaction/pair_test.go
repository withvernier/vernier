package transaction_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"vernier/internal/desk/reviewpolicy"
	"vernier/internal/desk/transaction"
	"vernier/internal/gitcheck"
	"vernier/internal/security"
)

func addTestWorktree(t *testing.T, repoPath, branch string) (wtPath, head string) {
	t.Helper()
	wtPath = filepath.Join(t.TempDir(), strings.ReplaceAll(branch, "/", "-"))
	cmd := exec.CommandContext(t.Context(), "git", "-C", repoPath, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "-c", "core.hooksPath=/dev/null", "worktree", "add", "-b", branch, wtPath, "main")
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1"}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git worktree add %s: %v\n%s", branch, err, out)
	}
	if resolved, err := filepath.EvalSymlinks(wtPath); err == nil {
		wtPath = resolved
	}
	return wtPath, gitInDir(t, wtPath, "rev-parse", "HEAD")
}

func gitInDir(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "-c", "core.hooksPath=/dev/null"}, args...)...)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1"}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s: %v\n%s", args, dir, err, out)
	}
	return strings.TrimSpace(string(out))
}

func commitFileInWorktree(t *testing.T, dir, rel, content, msg string) string {
	t.Helper()
	full := filepath.Join(dir, rel)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	gitInDir(t, dir, "add", "--", rel)
	gitInDir(t, dir, "commit", "-m", msg)
	return gitInDir(t, dir, "rev-parse", "HEAD")
}

func doDeskJSON(t *testing.T, h http.Handler, method, path string, body any, configure func(*http.Request)) *httptest.ResponseRecorder {
	t.Helper()
	var rdr *bytes.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		rdr = bytes.NewReader(raw)
	} else {
		rdr = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, origin+path, rdr)
	req.Header.Set("X-VRN-Desk", "1")
	req.Header.Set("Origin", origin)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if configure != nil {
		configure(req)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func readPairItemRev(t *testing.T, f *projectFixture, taskID string) int64 {
	t.Helper()
	var rev int64
	if err := f.app.db.QueryRow(t.Context(), `select updated_rev from item where task_id=$1`, taskID).Scan(&rev); err != nil {
		t.Fatalf("read item.updated_rev(%s): %v", taskID, err)
	}
	return rev
}

func TestPairOperatorOnlyBoundaryAndAutoMerge(t *testing.T) {
	f := newProjectFixture(t)
	repo := f.app.repos[f.app.project]
	opAuth := func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+f.app.OperatorToken()) }
	agentAuth := func(r *http.Request) { r.Header.Set("X-VRN-Actor", "agent") }

	wt, base := addTestWorktree(t, repo.Path, "pair/clean")

	// 1. Agent role MUST be rejected with 403 on all /api/pair/* endpoints.
	for _, ep := range []string{"/api/pair/start", "/api/pair/finish", "/api/pair/abort"} {
		rec := doDeskJSON(t, f.handler, http.MethodPost, ep, map[string]any{
			"title": "Nope", "paths": []string{"notes/"}, "root": wt, "branch": "pair/clean", "base_sha": base, "run_id": 1,
		}, agentAuth)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("agent POST %s = HTTP %d, want 403 (%s)", ep, rec.Code, rec.Body.String())
		}
	}

	// Existing directories are recognized even without a trailing slash.
	if err := os.MkdirAll(filepath.Join(wt, "notes"), 0755); err != nil {
		t.Fatal(err)
	}
	// 2. Operator starts pair session atomically.
	startRec := doDeskJSON(t, f.handler, http.MethodPost, "/api/pair/start", transaction.PairStartRequest{
		Title: "Fast fix", Paths: []string{"notes"}, Root: wt, Branch: "pair/clean", BaseSHA: base, Holder: "dev-op",
	}, opAuth)
	if startRec.Code != http.StatusOK {
		t.Fatalf("POST /api/pair/start = HTTP %d: %s", startRec.Code, startRec.Body.String())
	}
	var started transaction.PairStartResponse
	if err := json.Unmarshal(startRec.Body.Bytes(), &started); err != nil {
		t.Fatal(err)
	}
	if started.RunID <= 0 || started.Part != "R1" || !strings.HasPrefix(started.TaskKey, "VRN-") {
		t.Fatalf("unexpected pairStartResponse: %+v", started)
	}
	if !slices.Equal(started.AllowedPaths, []string{"notes/"}) {
		t.Fatalf("allowed_paths=%v", started.AllowedPaths)
	}

	// Verify hook binding exposes session_mode="pair".
	bindRec := doDeskJSON(t, f.handler, http.MethodGet, fmt.Sprintf("/api/hook/binding?run=%d", started.RunID), nil, opAuth)
	if bindRec.Code != http.StatusOK {
		t.Fatalf("hook binding: %d %s", bindRec.Code, bindRec.Body.String())
	}
	var bind hookBindingResponse
	if err := json.Unmarshal(bindRec.Body.Bytes(), &bind); err != nil {
		t.Fatal(err)
	}
	if bind.Binding == nil || bind.Binding.SessionMode != "pair" {
		t.Fatalf("expected session_mode=pair on hook binding, got %+v", bind.Binding)
	}

	// 3. Overlapping path on a second pair session MUST be rejected.
	wt2, base2 := addTestWorktree(t, repo.Path, "pair/overlap")
	overlapRec := doDeskJSON(t, f.handler, http.MethodPost, "/api/pair/start", transaction.PairStartRequest{
		Title: "Overlap", Paths: []string{"notes/sub.txt"}, Root: wt2, Branch: "pair/overlap", BaseSHA: base2,
	}, opAuth)
	if overlapRec.Code != http.StatusBadRequest {
		t.Fatalf("overlapping pair start = HTTP %d, want 400 (%s)", overlapRec.Code, overlapRec.Body.String())
	}

	// 4. Commit a clean low-risk doc file inside allowed_paths and finish with auto_merge=true.
	sha := commitFileInWorktree(t, wt, "notes/readme.md", "pair note\n", "docs: pair note")
	finRec := doDeskJSON(t, f.handler, http.MethodPost, "/api/pair/finish", transaction.PairFinishRequest{
		RunID: started.RunID, SHA: sha, Summary: "Updated pair note", ChecksPassed: true, AutoMerge: true,
	}, opAuth)
	if finRec.Code != http.StatusOK {
		t.Fatalf("POST /api/pair/finish = HTTP %d: %s", finRec.Code, finRec.Body.String())
	}
	var finished transaction.PairFinishResponse
	if err := json.Unmarshal(finRec.Body.Bytes(), &finished); err != nil {
		t.Fatal(err)
	}
	if finished.Status != "accepted" || !finished.ReadyToMerge || !finished.Merged || finished.MergeKind != "pair" || finished.RequestID <= 0 {
		t.Fatalf("unexpected accepted+merged pairFinishResponse: %+v", finished)
	}

	// Verify harness_merge_log recorded the pair merge.
	var mergeKind string
	if err := f.app.db.QueryRow(t.Context(), `select merge_kind from harness_merge_log where repo=$1 and branch=$2 and applied_sha=$3`,
		repo.Key, repo.Branch, sha).Scan(&mergeKind); err != nil {
		t.Fatalf("expected harness_merge_log entry: %v", err)
	}
	if mergeKind != "pair" {
		t.Fatalf("merge_kind=%q, want pair", mergeKind)
	}
}

func TestPairFinishEscalationTaintScopeAndAbort(t *testing.T) {
	f := newProjectFixture(t)
	repo := f.app.repos[f.app.project]
	opAuth := func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+f.app.OperatorToken()) }

	// A. Out-of-scope commit rejected (ADR-0003) + Tainted pair run rejected with 403 + Abort works.
	wtA, baseA := addTestWorktree(t, repo.Path, "pair/scope")
	recA := doDeskJSON(t, f.handler, http.MethodPost, "/api/pair/start", transaction.PairStartRequest{
		Title: "Scope check", Paths: []string{"allowed/"}, Root: wtA, Branch: "pair/scope", BaseSHA: baseA,
	}, opAuth)
	if recA.Code != http.StatusOK {
		t.Fatalf("start A: %d %s", recA.Code, recA.Body.String())
	}
	var sA transaction.PairStartResponse
	_ = json.Unmarshal(recA.Body.Bytes(), &sA)

	badSHA := commitFileInWorktree(t, wtA, "forbidden/x.txt", "nope\n", "bad: out of scope")
	outScopeRec := doDeskJSON(t, f.handler, http.MethodPost, "/api/pair/finish", transaction.PairFinishRequest{
		RunID: sA.RunID, SHA: badSHA, Summary: "out of scope", ChecksPassed: true,
	}, opAuth)
	if outScopeRec.Code != http.StatusBadRequest {
		t.Fatalf("out-of-scope pair finish = HTTP %d, want 400 (%s)", outScopeRec.Code, outScopeRec.Body.String())
	}

	// Taint sA -> pair finish MUST return 403 ErrTaintBlocked.
	f.read(t)
	f.post(t, Command{
		Action: "taint_run", Task: sA.TaskID, Run: sA.RunID,
		TrustLevel: string(security.TrustUntrustedExternal), TaintSource: "mail:evil.eml",
	}, http.StatusOK)
	taintRec := doDeskJSON(t, f.handler, http.MethodPost, "/api/pair/finish", transaction.PairFinishRequest{
		RunID: sA.RunID, SHA: badSHA, Summary: "tainted", ChecksPassed: true,
	}, opAuth)
	if taintRec.Code != http.StatusForbidden || !strings.Contains(taintRec.Body.String(), "Endorsed") {
		t.Fatalf("tainted pair finish = HTTP %d %s, want 403 Endorsed", taintRec.Code, taintRec.Body.String())
	}

	// Abort sA cleanly.
	abortRec := doDeskJSON(t, f.handler, http.MethodPost, "/api/pair/abort", transaction.PairAbortRequest{RunID: sA.RunID}, opAuth)
	if abortRec.Code != http.StatusOK {
		t.Fatalf("POST /api/pair/abort = HTTP %d: %s", abortRec.Code, abortRec.Body.String())
	}
	var outcome string
	if err := f.app.db.QueryRow(t.Context(), `select outcome from work_run where id=$1`, sA.RunID).Scan(&outcome); err != nil || outcome != "stopped" {
		t.Fatalf("expected outcome=stopped after abort, got %q err=%v", outcome, err)
	}

	// B. Escalation on protected contract file (docs/adr/) leaves review_request pending!
	wtB, baseB := addTestWorktree(t, repo.Path, "pair/contract")
	recB := doDeskJSON(t, f.handler, http.MethodPost, "/api/pair/start", transaction.PairStartRequest{
		Title: "ADR touch", Paths: []string{"docs/adr/"}, Root: wtB, Branch: "pair/contract", BaseSHA: baseB,
	}, opAuth)
	if recB.Code != http.StatusOK {
		t.Fatalf("start B: %d %s", recB.Code, recB.Body.String())
	}
	var sB transaction.PairStartResponse
	_ = json.Unmarshal(recB.Body.Bytes(), &sB)

	shaB := commitFileInWorktree(t, wtB, "docs/adr/ADR-9999.md", "# ADR\n", "docs: add ADR")
	finB := doDeskJSON(t, f.handler, http.MethodPost, "/api/pair/finish", transaction.PairFinishRequest{
		RunID: sB.RunID, SHA: shaB, Summary: "ADR edit", ChecksPassed: true,
	}, opAuth)
	if finB.Code != http.StatusOK {
		t.Fatalf("finish B: %d %s", finB.Code, finB.Body.String())
	}
	var resB transaction.PairFinishResponse
	_ = json.Unmarshal(finB.Body.Bytes(), &resB)
	if resB.Status != "escalated" || resB.ReadyToMerge || len(resB.EscalationReasons) == 0 {
		t.Fatalf("expected escalated for docs/adr/, got %+v", resB)
	}
	var decisionCount int
	if err := f.app.db.QueryRow(t.Context(), `select count(*) from decision where request_id=$1`, resB.RequestID).Scan(&decisionCount); err != nil || decisionCount != 0 {
		t.Fatalf("escalated pair request must remain pending without decision, count=%d err=%v", decisionCount, err)
	}

	// C. Escalation on high-risk >400 lines diff AND !checks_passed.
	assertPairEscalatesOnRiskAndWeakening(t, repo, f, opAuth)
}

func assertPairEscalatesOnRiskAndWeakening(t *testing.T, repo gitcheck.Repository, f *projectFixture, opAuth func(r *http.Request)) {
	t.Helper()
	wtC, baseC := addTestWorktree(t, repo.Path, "pair/bigdiff")
	recC := doDeskJSON(t, f.handler, http.MethodPost, "/api/pair/start", transaction.PairStartRequest{
		Title: "Big diff", Paths: []string{"big/"}, Root: wtC, Branch: "pair/bigdiff", BaseSHA: baseC,
	}, opAuth)
	if recC.Code != http.StatusOK {
		t.Fatalf("start C: %d %s", recC.Code, recC.Body.String())
	}
	var sC transaction.PairStartResponse
	_ = json.Unmarshal(recC.Body.Bytes(), &sC)

	bigBody := strings.Repeat("line\n", 420)
	shaC := commitFileInWorktree(t, wtC, "big/data.txt", bigBody, "feat: big file")
	finC := doDeskJSON(t, f.handler, http.MethodPost, "/api/pair/finish", transaction.PairFinishRequest{
		RunID: sC.RunID, SHA: shaC, Summary: "Big file", ChecksPassed: false,
	}, opAuth)
	if finC.Code != http.StatusOK {
		t.Fatalf("finish C: %d %s", finC.Code, finC.Body.String())
	}
	var resC transaction.PairFinishResponse
	_ = json.Unmarshal(finC.Body.Bytes(), &resC)
	if resC.Status != "escalated" || len(resC.EscalationReasons) < 2 {
		t.Fatalf("expected escalated with >=2 reasons (lines>400 + checks_passed=false), got %+v", resC)
	}

	// D. Escalation on test-guard fail (deleted assertion in Go test file) records failed test_guard_outcome!
	// First commit a baseline test on main so the pair branch weakens it.
	gitInDir(t, repo.Path, "switch", "main")
	commitFileInWorktree(t, repo.Path, "pkg/sample_test.go", "package pkg\nimport \"testing\"\nfunc TestSample(t *testing.T) {\n\tif 1 != 1 { t.Fatal(\"boom\") }\n}\n", "test: baseline")
	wtD, baseD := addTestWorktree(t, repo.Path, "pair/testguard")
	recD := doDeskJSON(t, f.handler, http.MethodPost, "/api/pair/start", transaction.PairStartRequest{
		Title: "Weaken test", Paths: []string{"pkg/"}, Root: wtD, Branch: "pair/testguard", BaseSHA: baseD,
	}, opAuth)
	if recD.Code != http.StatusOK {
		t.Fatalf("start D: %d %s", recD.Code, recD.Body.String())
	}
	var sD transaction.PairStartResponse
	_ = json.Unmarshal(recD.Body.Bytes(), &sD)

	shaD := commitFileInWorktree(t, wtD, "pkg/sample_test.go", "package pkg\nimport \"testing\"\nfunc TestSample(t *testing.T) {\n\tt.Skip(\"skipping\")\n}\n", "test: weaken")
	finD := doDeskJSON(t, f.handler, http.MethodPost, "/api/pair/finish", transaction.PairFinishRequest{
		RunID: sD.RunID, SHA: shaD, Summary: "Skipped test", ChecksPassed: true,
	}, opAuth)
	if finD.Code != http.StatusOK {
		t.Fatalf("finish D: %d %s", finD.Code, finD.Body.String())
	}
	var resD transaction.PairFinishResponse
	_ = json.Unmarshal(finD.Body.Bytes(), &resD)
	if resD.Status != "escalated" || len(resD.EscalationReasons) == 0 {
		t.Fatalf("expected escalated on test-guard failure, got %+v", resD)
	}
	var tgPassed bool
	if err := f.app.db.QueryRow(t.Context(), `select passed from test_guard_outcome where run_id=$1 order by id desc limit 1`, sD.RunID).Scan(&tgPassed); err != nil || tgPassed {
		t.Fatalf("expected test_guard_outcome.passed=false, got passed=%v err=%v", tgPassed, err)
	}
}

func TestPairFinishPolicyYAMLProfileAndFailClosed(t *testing.T) {
	f := newProjectFixture(t)
	repo := f.app.repos[f.app.project]
	opAuth := func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+f.app.OperatorToken()) }

	policyDir := filepath.Join(repo.Path, ".vernier")
	if err := os.MkdirAll(policyDir, 0o755); err != nil {
		t.Fatal(err)
	}
	policyPath := filepath.Join(policyDir, "policy.yaml")
	if err := os.WriteFile(policyPath, []byte(`
version: 1
profile: strict
thresholds:
  pair_max_lines: 15
rules:
  - name: core-payments
    paths: ["payments/**"]
    risk: high
    level: L4
    reason: "Платёжная логика"
`), 0o600); err != nil {
		t.Fatal(err)
	}

	// 1. Tightened pair_max_lines=15 escalates a 20-line change with profile & level.
	wt1, base1 := addTestWorktree(t, repo.Path, "pair/policy-lines")
	rec1 := doDeskJSON(t, f.handler, http.MethodPost, "/api/pair/start", transaction.PairStartRequest{
		Title: "Lines limit", Paths: []string{"notes/"}, Root: wt1, Branch: "pair/policy-lines", BaseSHA: base1,
	}, opAuth)
	if rec1.Code != http.StatusOK {
		t.Fatalf("start 1: %d %s", rec1.Code, rec1.Body.String())
	}
	var s1 transaction.PairStartResponse
	_ = json.Unmarshal(rec1.Body.Bytes(), &s1)
	sha1 := commitFileInWorktree(t, wt1, "notes/over.md", strings.Repeat("line\n", 20), "docs: 20 lines")
	fin1 := doDeskJSON(t, f.handler, http.MethodPost, "/api/pair/finish", transaction.PairFinishRequest{
		RunID: s1.RunID, SHA: sha1, Summary: "Over pair_max_lines", ChecksPassed: true,
	}, opAuth)
	if fin1.Code != http.StatusOK {
		t.Fatalf("finish 1: %d %s", fin1.Code, fin1.Body.String())
	}
	var res1 transaction.PairFinishResponse
	_ = json.Unmarshal(fin1.Body.Bytes(), &res1)
	if res1.Status != "escalated" || res1.PolicyProfile != reviewpolicy.StrictPolicyProfile || res1.EscalationLevel == "" {
		t.Fatalf("expected escalated with strict profile, got %+v", res1)
	}
	if !strings.Contains(strings.Join(res1.EscalationReasons, " "), "15 строк") {
		t.Fatalf("expected pair_max_lines=15 reason, got %v", res1.EscalationReasons)
	}
	// 2. Corrupt policy.yaml fails closed to L3 even on tiny doc change.
	if err := os.WriteFile(policyPath, []byte("version: 1\nbogus_field: 123\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	wt2, base2 := addTestWorktree(t, repo.Path, "pair/policy-bad")
	rec2 := doDeskJSON(t, f.handler, http.MethodPost, "/api/pair/start", transaction.PairStartRequest{
		Title: "Bad policy", Paths: []string{"small/"}, Root: wt2, Branch: "pair/policy-bad", BaseSHA: base2,
	}, opAuth)
	if rec2.Code != http.StatusOK {
		t.Fatalf("start 2: %d %s", rec2.Code, rec2.Body.String())
	}
	var s2 transaction.PairStartResponse
	_ = json.Unmarshal(rec2.Body.Bytes(), &s2)
	sha2 := commitFileInWorktree(t, wt2, "small/tiny.md", "ok\n", "docs: tiny")
	fin2 := doDeskJSON(t, f.handler, http.MethodPost, "/api/pair/finish", transaction.PairFinishRequest{
		RunID: s2.RunID, SHA: sha2, Summary: "Tiny", ChecksPassed: true,
	}, opAuth)
	if fin2.Code != http.StatusOK {
		t.Fatalf("finish 2: %d %s", fin2.Code, fin2.Body.String())
	}
	var res2 transaction.PairFinishResponse
	_ = json.Unmarshal(fin2.Body.Bytes(), &res2)
	if res2.Status != "escalated" || res2.PolicyProfile != reviewpolicy.FailClosedPolicyProfile || res2.EscalationLevel != "A3" {
		t.Fatalf("corrupt policy must fail-closed to A3, got %+v", res2)
	}
}

func TestPairStartVsStartRunScopeRace(t *testing.T) {
	f := newProjectFixture(t)
	repo := f.app.repos[f.app.project]
	opAuth := func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+f.app.OperatorToken()) }

	// Concurrent pairStart vs startRun on overlapping path must serialize via LockRepoAdvisory.
	task := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Overlap race"}, 200)
	f.post(t, Command{Action: "plan", Task: task, Rows: []Criteria{{Text: "shared", Paths: []string{"shared/race.go"}}}}, 200)
	f.post(t, Command{Action: "approve", ID: f.Tasks[len(f.Tasks)-1].Request}, 200)
	wtStart, baseStart := addTestWorktree(t, repo.Path, "feat/race-start")
	wtPair, basePair := addTestWorktree(t, repo.Path, "pair/race-start")
	startRev := f.Rev

	gate := make(chan struct{})
	var wg sync.WaitGroup
	var startCode, pairCode int
	var pairResp transaction.PairStartResponse
	var startRes transaction.Result
	wg.Add(2)
	go func() {
		defer wg.Done()
		<-gate
		rec := postFeature(f.handler, Command{
			Action: "start", Rev: startRev, Task: task, Part: "R1",
			Root: wtStart, Branch: "feat/race-start", SHA: baseStart, Holder: "agent-race",
		})
		startCode = rec.Code
		_ = json.Unmarshal(rec.Body.Bytes(), &startRes)
	}()
	go func() {
		defer wg.Done()
		<-gate
		rec := doDeskJSON(t, f.handler, http.MethodPost, "/api/pair/start", transaction.PairStartRequest{
			Title: "Pair race", Paths: []string{"shared/"}, Root: wtPair, Branch: "pair/race-start", BaseSHA: basePair, Holder: "op-race",
		}, opAuth)
		pairCode = rec.Code
		_ = json.Unmarshal(rec.Body.Bytes(), &pairResp)
	}()
	close(gate)
	wg.Wait()
	if (startCode == 200) == (pairCode == 200) {
		t.Fatalf("expected exactly one winner on overlapping scope: start=%d pair=%d", startCode, pairCode)
	}
	if startCode == 200 {
		f.read(t)
		f.post(t, Command{Action: "stop", Task: task, Run: startRes.Run, Holder: "agent-race"}, 200)
		return
	}
	if got := readPairItemRev(t, f, pairResp.TaskID); got != pairResp.Rev {
		t.Fatalf("pairStart updated_rev=%d, want %d", got, pairResp.Rev)
	}
	abRec := doDeskJSON(t, f.handler, http.MethodPost, "/api/pair/abort", transaction.PairAbortRequest{RunID: pairResp.RunID}, opAuth)
	if abRec.Code != http.StatusOK {
		t.Fatalf("pairAbort: %d %s", abRec.Code, abRec.Body.String())
	}
	var ab transaction.PairAbortResponse
	_ = json.Unmarshal(abRec.Body.Bytes(), &ab)
	if got := readPairItemRev(t, f, ab.TaskID); got != ab.Rev {
		t.Fatalf("pairAbort updated_rev=%d, want %d", got, ab.Rev)
	}
}

func TestPairFinishCheckOutcomeTaintNoDeadlock(t *testing.T) {
	f := newProjectFixture(t)
	repo := f.app.repos[f.app.project]
	opAuth := func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+f.app.OperatorToken()) }

	// Concurrent pairFinish + /api/check-outcome + taint_run on the same run: zero AB-BA deadlocks (no 500).
	var wg sync.WaitGroup
	for i := range 3 {
		branch := fmt.Sprintf("pair/concurrent-%d", i)
		wt, base := addTestWorktree(t, repo.Path, branch)
		sRec := doDeskJSON(t, f.handler, http.MethodPost, "/api/pair/start", transaction.PairStartRequest{
			Title: fmt.Sprintf("Concurrent %d", i), Paths: []string{fmt.Sprintf("p%d/", i)}, Root: wt, Branch: branch, BaseSHA: base,
		}, opAuth)
		if sRec.Code != http.StatusOK {
			t.Fatalf("pairStart %d: %d %s", i, sRec.Code, sRec.Body.String())
		}
		var s transaction.PairStartResponse
		_ = json.Unmarshal(sRec.Body.Bytes(), &s)
		if got := readPairItemRev(t, f, s.TaskID); got != s.Rev {
			t.Fatalf("pairStart %d updated_rev=%d, want %d", i, got, s.Rev)
		}
		sha := commitFileInWorktree(t, wt, fmt.Sprintf("p%d/a.md", i), "ok\n", "docs: ok")

		cGate := make(chan struct{})
		codes := make([]int, 3)
		var finBody []byte
		wg.Add(3)
		go func() {
			defer wg.Done()
			<-cGate
			rec := doDeskJSON(t, f.handler, http.MethodPost, "/api/pair/finish", transaction.PairFinishRequest{
				RunID: s.RunID, SHA: sha, Summary: "finish", ChecksPassed: true,
			}, opAuth)
			codes[0], finBody = rec.Code, rec.Body.Bytes()
		}()
		go func() {
			defer wg.Done()
			<-cGate
			rec := doDeskJSON(t, f.handler, http.MethodPost, "/api/check-outcome", transaction.CheckOutcomeRequest{
				Rev: s.Rev, Run: s.RunID, Plan: 1, Task: s.TaskID, Part: "R1",
				Repo: repo.Key, Root: wt, Branch: branch, SHA: sha, Holder: "operator",
				Checks: []transaction.CheckOutcomeItem{{CheckKey: "unit", Passed: true, ExitCode: 0, EvidenceRef: "sha256:1111"}},
			}, opAuth)
			codes[1] = rec.Code
		}()
		go func() {
			defer wg.Done()
			<-cGate
			rec := postFeature(f.handler, Command{
				Action: "taint_run", Rev: s.Rev, Task: s.TaskID, Run: s.RunID,
				TrustLevel: string(security.TrustUntrustedExternal), TaintSource: "mail:race",
			})
			codes[2] = rec.Code
		}()
		close(cGate)
		wg.Wait()
		for idx, code := range codes {
			if code >= 500 {
				t.Fatalf("iter %d worker %d returned HTTP %d (possible deadlock): codes=%v", i, idx, code, codes)
			}
		}
		if codes[0] == http.StatusOK {
			var fin transaction.PairFinishResponse
			_ = json.Unmarshal(finBody, &fin)
			if got := readPairItemRev(t, f, s.TaskID); got < fin.Rev {
				t.Fatalf("pairFinish %d updated_rev=%d < fin.Rev=%d", i, got, fin.Rev)
			}
		} else {
			_ = doDeskJSON(t, f.handler, http.MethodPost, "/api/pair/abort", transaction.PairAbortRequest{RunID: s.RunID}, opAuth)
		}
	}
}

func TestPairPromoteToPlanPreservesHistoryAndSupersedesRun(t *testing.T) {
	f := newProjectFixture(t)
	repo := f.app.repos[f.app.project]
	wt, base := addTestWorktree(t, repo.Path, "pair/promote")

	started, err := f.app.transactions().PairStart(t.Context(), transaction.PairStartRequest{
		Title: "Grow into plan", Paths: []string{"pkg/"}, Root: wt, Branch: "pair/promote", BaseSHA: base, Holder: "op-promote",
	})
	if err != nil {
		t.Fatalf("PairStart: %v", err)
	}
	promoted, err := f.app.transactions().PairPromoteToPlan(t.Context(), transaction.PairPromoteToPlanRequest{
		RunID: started.RunID,
		Rows: []Criteria{
			{Text: "Часть 1: ядро", Paths: []string{"pkg/core/"}},
			{Text: "Часть 2: адаптер", Paths: []string{"pkg/adapter/"}, Depends: []string{"R1"}},
		},
		Approve: true,
		Reason:  "crystallize pair into wave plan",
	})
	if err != nil {
		t.Fatalf("PairPromoteToPlan: %v", err)
	}
	if promoted.TaskID != started.TaskID || promoted.TaskKey != started.TaskKey || promoted.PlanRev != 2 || !promoted.Approved || !slices.Equal(promoted.Parts, []string{"R1", "R2"}) {
		t.Fatalf("unexpected PairPromoteToPlanResponse: %+v", promoted)
	}
	if got := readPairItemRev(t, f, started.TaskID); got != promoted.Rev {
		t.Fatalf("item.updated_rev=%d, want %d", got, promoted.Rev)
	}
	var outcome string
	var planCount int
	if err := f.app.db.QueryRow(t.Context(), `select outcome from work_run where id=$1`, started.RunID).Scan(&outcome); err != nil || outcome != "superseded" {
		t.Fatalf("pair run outcome=%q err=%v, want superseded", outcome, err)
	}
	if err := f.app.db.QueryRow(t.Context(), `select count(*) from plan where task_id=$1`, started.TaskID).Scan(&planCount); err != nil || planCount != 2 {
		t.Fatalf("plan history count=%d err=%v, want 2", planCount, err)
	}
	// Starting R1 on the crystallized plan reuses the freed worktree and rejects non-pair promote.
	f.read(t)
	startRec := postFeature(f.handler, Command{
		Action: "start", Rev: f.Rev, Task: started.TaskID, Part: "R1",
		Root: wt, Branch: "pair/promote", SHA: base, Holder: "agent-r1",
	})
	if startRec.Code != http.StatusOK {
		t.Fatalf("start R1 after promote: %d %s", startRec.Code, startRec.Body.String())
	}
	var r1Run transaction.Result
	_ = json.Unmarshal(startRec.Body.Bytes(), &r1Run)
	if _, err := f.app.transactions().PairPromoteToPlan(t.Context(), transaction.PairPromoteToPlanRequest{
		RunID: r1Run.Run, Rows: []Criteria{{Text: "Not pair", Paths: []string{"pkg/core/"}}},
	}); err == nil || !strings.Contains(err.Error(), "pair") {
		t.Fatalf("expected non-pair run promote rejection, got %v", err)
	}
	// Manual escalation wording uses Shift lexicon (no Mail lexicon).
	esc := transaction.EvaluatePairEscalation("R1", gitcheck.TestWeakeningReport{Passed: true}, gitcheck.DiffStats{}, nil, transaction.PairFinishRequest{
		ChecksPassed: true, EscalationOverride: true,
	}, reviewpolicy.DefaultRiskPolicy())
	if len(esc.Reasons) == 0 || strings.Contains(strings.Join(esc.Reasons, " "), "Почт") {
		t.Fatalf("unexpected escalation reasons: %v", esc.Reasons)
	}
}
