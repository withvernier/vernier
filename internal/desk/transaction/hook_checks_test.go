package transaction_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"vernier/internal/desk/transaction"
	"vernier/internal/gitcheck"
)

func (f *projectFixture) postCheckOutcome(t *testing.T, in transaction.CheckOutcomeRequest, want int) map[string]any {
	t.Helper()
	raw, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("POST", origin+"/api/check-outcome", bytes.NewReader(raw))
	req.Header.Set("X-VRN-Desk", "1")
	req.Header.Set("Origin", origin)
	req.Header.Set("Content-Type", "application/json")
	attachOperatorSession(req, f.handler, testHost)
	rec := httptest.NewRecorder()
	f.handler.ServeHTTP(rec, req)
	if rec.Code != want {
		t.Fatalf("POST /api/check-outcome HTTP %d want %d: %s", rec.Code, want, rec.Body)
	}
	if want != 200 {
		return nil
	}
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode reply: %v (%s)", err, rec.Body)
	}
	f.read(t)
	return out
}

type rawStateSnapshot struct {
	Data struct {
		Rev   int64 `json:"rev"`
		Tasks []struct {
			ID   string `json:"id"`
			Runs []struct {
				ID            int64  `json:"id"`
				Part          string `json:"part"`
				CheckOutcomes []struct {
					ID            int64  `json:"id"`
					CheckKey      string `json:"check_key"`
					Source        string `json:"source"`
					CodeSHA       string `json:"code_sha"`
					Passed        bool   `json:"passed"`
					ExitCode      int    `json:"exit_code"`
					DurationMS    int64  `json:"duration_ms"`
					EvidenceRef   string `json:"evidence_ref"`
					OutputExcerpt string `json:"output_excerpt"`
				} `json:"check_outcomes"`
			} `json:"runs"`
			Parts []struct {
				Key           string `json:"key"`
				CheckOutcomes []struct {
					ID            int64  `json:"id"`
					Run           int64  `json:"run"`
					CheckKey      string `json:"check_key"`
					Source        string `json:"source"`
					CodeSHA       string `json:"code_sha"`
					Passed        bool   `json:"passed"`
					ExitCode      int    `json:"exit_code"`
					EvidenceRef   string `json:"evidence_ref"`
					OutputExcerpt string `json:"output_excerpt"`
				} `json:"check_outcomes"`
			} `json:"parts"`
		} `json:"tasks"`
	} `json:"data"`
}

func (f *projectFixture) readRawState(t *testing.T) rawStateSnapshot {
	t.Helper()
	req := httptest.NewRequest("GET", origin+"/api/state", nil)
	req.Header.Set("X-VRN-Desk", "1")
	attachOperatorSession(req, f.handler, testHost)
	rec := httptest.NewRecorder()
	f.handler.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("GET /api/state HTTP %d: %s", rec.Code, rec.Body)
	}
	var snap rawStateSnapshot
	if err := json.Unmarshal(rec.Body.Bytes(), &snap); err != nil {
		t.Fatalf("decode raw state: %v", err)
	}
	return snap
}

func TestCheckOutcomeLocalGuards(t *testing.T) {
	h := (&App{project: "demo"}).Handler(testHost)
	for _, tc := range []struct {
		host, header, src string
	}{
		{"example.invalid", "1", origin},
		{testHost, "", origin},
		{testHost, "1", ""},
		{testHost, "1", "https://example.invalid"},
	} {
		req := httptest.NewRequest("POST", origin+"/api/check-outcome", strings.NewReader(`{}`))
		req.Host = tc.host
		req.Header.Set("X-VRN-Desk", tc.header)
		req.Header.Set("Origin", tc.src)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("%+v: got %d want 403", tc, rec.Code)
		}
	}
}

func TestCheckOutcomeRecordsImmutableAndMirrorsOpenReview(t *testing.T) {
	f := newProjectFixture(t)
	repo := f.app.repos[f.app.project]
	task := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Stop-gate check outcomes"}, 200)
	f.post(t, Command{Action: "plan", Task: task, Rows: []Criteria{
		{Text: "Implement hook", Paths: []string{"internal/hook/"}, RequiredChecks: []string{"unit"}},
	}}, 200)
	f.post(t, Command{Action: "approve", ID: f.Tasks[0].Request}, 200)

	head := f.git("rev-parse", "HEAD")
	runID := criticalAccept(t, &f.client, Command{
		Action: "start", Task: task, Part: "R1", Root: repo.Path, Branch: "feat/one", SHA: head, Holder: "agent",
	}).Run

	// 1. Record a failed Stop-gate check outcome with tree_sha.
	headTree := f.git("rev-parse", "--verify", head+"^{tree}")
	baseReq := transaction.CheckOutcomeRequest{
		Rev:     f.Rev,
		Run:     runID,
		Plan:    1,
		Task:    task,
		Part:    "R1",
		Repo:    repo.Key,
		Root:    repo.Path,
		Branch:  "feat/one",
		SHA:     head,
		TreeSHA: headTree,
		Holder:  "agent",
		Checks: []transaction.CheckOutcomeItem{
			{
				CheckKey:      "unit",
				Passed:        false,
				ExitCode:      1,
				DurationMS:    420,
				EvidenceRef:   "sha256:1111111111111111111111111111111111111111111111111111111111111111",
				OutputExcerpt: "FAIL TestBroken",
			},
			{
				CheckKey:      "arch_check",
				Passed:        true,
				ExitCode:      0,
				DurationMS:    35,
				EvidenceRef:   "sha256:2222222222222222222222222222222222222222222222222222222222222222",
				OutputExcerpt: "openspec C4 valid",
			},
		},
	}
	reply := f.postCheckOutcome(t, baseReq, 200)
	if reply["passed"] != false || reply["recorded"] != float64(2) {
		t.Fatalf("unexpected failed reply: %+v", reply)
	}
	var savedTree string
	if err := f.app.db.QueryRow(t.Context(), "select tree_sha from run_check_outcome where run_id=$1 order by id desc limit 1", runID).Scan(&savedTree); err != nil {
		t.Fatalf("query saved tree_sha: %v", err)
	}
	if savedTree != headTree {
		t.Fatalf("saved tree_sha=%q want %q", savedTree, headTree)
	}

	// Verify /api/state reflects failed unit and passed arch_check on both run and part.
	snap := f.readRawState(t)
	if len(snap.Data.Tasks) != 1 || len(snap.Data.Tasks[0].Runs) != 1 || len(snap.Data.Tasks[0].Runs[0].CheckOutcomes) != 2 {
		t.Fatalf("missing run check_outcomes in state: %+v", snap.Data.Tasks)
	}
	runOutcomes := snap.Data.Tasks[0].Runs[0].CheckOutcomes
	if runOutcomes[0].CheckKey != "arch_check" || !runOutcomes[0].Passed || runOutcomes[1].CheckKey != "unit" || runOutcomes[1].Passed || runOutcomes[1].ExitCode != 1 {
		t.Fatalf("unexpected run check_outcomes: %+v", runOutcomes)
	}
	partOutcomes := snap.Data.Tasks[0].Parts[0].CheckOutcomes
	if len(partOutcomes) != 2 || partOutcomes[1].CheckKey != "unit" || partOutcomes[1].Passed {
		t.Fatalf("unexpected part check_outcomes: %+v", partOutcomes)
	}

	// Verify run_check_outcome is append-only (UPDATE and DELETE must fail).
	assertCheckOutcomesAreAppendOnly(t, f, runID)

	// 2. Reject invalid mutations (mismatched SHA, invalid tree_sha, wrong root/branch/repo/holder, invalid check fields, stale rev/plan).
	invalid400 := []func(*transaction.CheckOutcomeRequest){
		func(q *transaction.CheckOutcomeRequest) { q.SHA = "0000000000000000000000000000000000000000" },
		func(q *transaction.CheckOutcomeRequest) { q.TreeSHA = "not-a-valid-tree-sha" },
		func(q *transaction.CheckOutcomeRequest) { q.Branch = "other-branch" },
		func(q *transaction.CheckOutcomeRequest) { q.Root = "/tmp/other" },
		func(q *transaction.CheckOutcomeRequest) { q.Repo = "foreign" },
		func(q *transaction.CheckOutcomeRequest) { q.Holder = "intruder" },
		func(q *transaction.CheckOutcomeRequest) { q.Checks[0].Passed = true; q.Checks[0].ExitCode = 2 },
		func(q *transaction.CheckOutcomeRequest) {
			q.Checks = []transaction.CheckOutcomeItem{{CheckKey: "dup", Passed: true, EvidenceRef: "sha256:a"}, {CheckKey: "dup", Passed: true, EvidenceRef: "sha256:b"}}
		},
	}
	for i, mutate := range invalid400 {
		bad := baseReq
		bad.Rev = f.Rev
		bad.Checks = append([]transaction.CheckOutcomeItem(nil), baseReq.Checks...)
		mutate(&bad)
		f.postCheckOutcome(t, bad, 400)
		_ = i
	}

	staleRev := baseReq
	staleRev.Rev = f.Rev - 1
	f.postCheckOutcome(t, staleRev, 409)

	wrongPlan := baseReq
	wrongPlan.Rev = f.Rev
	wrongPlan.Plan = 2
	f.postCheckOutcome(t, wrongPlan, 409)

	wrongRun := baseReq
	wrongRun.Rev = f.Rev
	wrongRun.Run = runID + 999
	f.postCheckOutcome(t, wrongRun, 409)

	// 3. When an open review_request exists for (task_id, plan_rev, part), check_attempt and check_outcome are also recorded.
	var openReqID int64
	assertCheckOutcomeMirrorsOpenReviewAndStopsAtRunEnd(t, f, task, repo, head, openReqID, baseReq, runID)
}

func assertCheckOutcomeMirrorsOpenReviewAndStopsAtRunEnd(t *testing.T, f *projectFixture, task string, repo gitcheck.Repository, head string, openReqID int64, baseReq transaction.CheckOutcomeRequest, runID int64) {
	t.Helper()
	if err := f.app.db.QueryRow(t.Context(), `insert into review_request(task_id,plan_rev,part,reviewer,requested_by,artifact_ref,commits)
		values($1,1,'R1','local','agent','draft-ref',jsonb_build_object($2::text,$3::text)) returning id`,
		task, repo.Key, head).Scan(&openReqID); err != nil {
		t.Fatalf("insert open review_request: %v", err)
	}

	passReq := baseReq
	passReq.Rev = f.Rev
	passReq.Checks = []transaction.CheckOutcomeItem{
		{
			CheckKey:      "unit",
			Passed:        true,
			ExitCode:      0,
			DurationMS:    310,
			EvidenceRef:   "sha256:3333333333333333333333333333333333333333333333333333333333333333",
			OutputExcerpt: "ok",
		},
	}
	passReply := f.postCheckOutcome(t, passReq, 200)
	if passReply["passed"] != true || passReply["review_request"] != float64(openReqID) {
		t.Fatalf("unexpected pass reply with open review_request: %+v", passReply)
	}

	var mirroredPassed bool
	var mirroredRef string
	if err := f.app.db.QueryRow(t.Context(), `select o.passed, o.evidence_ref
		from check_attempt a join check_outcome o on o.attempt_id=a.id
		where a.request_id=$1 and a.check_key='unit'
		order by a.id desc limit 1`, openReqID).Scan(&mirroredPassed, &mirroredRef); err != nil {
		t.Fatalf("query mirrored check_outcome: %v", err)
	}
	if !mirroredPassed || mirroredRef != passReq.Checks[0].EvidenceRef {
		t.Fatalf("unexpected mirrored check_outcome: passed=%v ref=%q", mirroredPassed, mirroredRef)
	}

	// Verify latest outcome in /api/state updated to passed=true for unit while preserving history in run_check_outcome.
	snapAfter := f.readRawState(t)
	if len(snapAfter.Data.Tasks[0].Runs[0].CheckOutcomes) != 2 || !snapAfter.Data.Tasks[0].Runs[0].CheckOutcomes[1].Passed {
		t.Fatalf("expected latest unit outcome passed=true in state: %+v", snapAfter.Data.Tasks[0].Runs[0].CheckOutcomes)
	}
	var totalRows int
	if err := f.app.db.QueryRow(t.Context(), "select count(*) from run_check_outcome where run_id=$1", runID).Scan(&totalRows); err != nil {
		t.Fatal(err)
	}
	if totalRows != 3 {
		t.Fatalf("expected 3 append-only rows in run_check_outcome, got %d", totalRows)
	}

	// 4. After stopping the run, recording check_outcome for it is rejected with 409.
	f.post(t, Command{Action: "stop", Task: task, Run: runID, Holder: "agent"}, 200)
	afterStop := passReq
	afterStop.Rev = f.Rev
	f.postCheckOutcome(t, afterStop, 409)
}

func assertCheckOutcomesAreAppendOnly(t *testing.T, f *projectFixture, runID int64) {
	t.Helper()
	for _, stmt := range []string{
		"update run_check_outcome set passed=true",
		"delete from run_check_outcome",
	} {
		if _, err := f.app.db.Exec(t.Context(), stmt); err == nil || !strings.Contains(err.Error(), "append only") {
			t.Fatalf("%s: expected append-only rejection, got %v", stmt, err)
		}
	}
}
