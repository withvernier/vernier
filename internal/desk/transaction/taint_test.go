package transaction_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/transaction"
	"vernier/internal/gitcheck"
	"vernier/internal/security"
)

func TestIFCTaintLifecycleAndFailClosed(t *testing.T) {
	f := newProjectFixture(t)
	repo := f.app.repos[f.app.project]

	task := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "IFC taint guard"}, 200)
	f.post(t, Command{Action: "plan", Task: task, Rows: []Criteria{{Text: "Guard writes", Paths: []string{"reports/"}}}}, 200)
	f.post(t, Command{Action: "approve", ID: f.Tasks[0].Request}, 200)

	head := f.git("rev-parse", "HEAD")
	runID := criticalAccept(t, &f.client, Command{
		Action: "start",
		Task:   task,
		Part:   "R1",
		Root:   repo.Path,
		Branch: "feat/one",
		SHA:    head,
	}).Run
	if runID <= 0 {
		t.Fatal("expected active run ID")
	}

	writeReq := func(sha string) transaction.WriteRequest {
		return transaction.WriteRequest{
			Rev:    f.Rev,
			Run:    runID,
			Plan:   1,
			Task:   task,
			Part:   "R1",
			Repo:   repo.Key,
			Root:   repo.Path,
			Branch: "feat/one",
			SHA:    sha,
			Paths:  []string{"reports/out.txt"},
		}
	}

	// 1. Clean run allows both read-only and side-effect check-write.
	f.preflight(t, writeReq(head), http.StatusOK)

	// Trusted local source does not taint the run.
	f.post(t, Command{
		Action:      "taint_run",
		Task:        task,
		Run:         runID,
		TrustLevel:  string(security.TrustTrustedLocal),
		TaintSource: "docs/local.md",
	}, http.StatusOK)
	f.preflight(t, writeReq(head), http.StatusOK)

	// 2. Reading untrusted_external marks the run tainted in PostgreSQL.
	f.post(t, Command{
		Action:      "taint_run",
		Task:        task,
		Run:         runID,
		TrustLevel:  string(security.TrustUntrustedExternal),
		TaintSource: "mail:external-42.eml",
	}, http.StatusOK)

	// Read-only operations continue to work while tainted.
	f.read(t)
	for _, action := range []string{security.ActionNext, security.ActionShow, security.ActionContext, security.ActionSearch, security.ActionSpec} {
		dec, err := f.app.CheckRunAction(t.Context(), runID, task, action)
		if err != nil || !dec.Allowed || dec.Class != security.ToolClassReadOnly {
			t.Fatalf("read-only %q blocked while tainted: dec=%+v err=%v", action, dec, err)
		}
	}

	// Unknown action fails closed.
	if dec, err := f.app.CheckRunAction(t.Context(), runID, task, "custom_unknown_mutation"); err != nil || dec.Allowed || !dec.RequiresEndorse {
		t.Fatalf("unknown action must fail-closed: dec=%+v err=%v", dec, err)
	}

	// check-write is blocked with 403 and explicit Endorsed requirement.
	raw, err := json.Marshal(writeReq(head))
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("POST", origin+"/api/check-write", bytes.NewReader(raw))
	req.Header.Set("X-VRN-Desk", "1")
	req.Header.Set("Origin", origin)
	req.Header.Set("Content-Type", "application/json")
	attachOperatorSession(req, f.handler, testHost)
	rec := httptest.NewRecorder()
	f.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "Endorsed") {
		t.Fatalf("tainted check-write = HTTP %d %q, want 403 mentioning Endorsed", rec.Code, rec.Body.String())
	}

	// Prepare a commit and verify submit is also blocked while tainted.
	assertTaintedSubmitAndEndorsementLifecycle(t, repo, f, task, runID, writeReq)
}

func assertTaintedSubmitAndEndorsementLifecycle(t *testing.T, repo gitcheck.Repository, f *projectFixture, task string, runID int64, writeReq func(sha string) transaction.WriteRequest) {
	t.Helper()
	reportPath := filepath.Join(repo.Path, "reports", "out.txt")
	if err := os.MkdirAll(filepath.Dir(reportPath), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(reportPath, []byte("ok\n"), 0600); err != nil {
		t.Fatal(err)
	}
	f.git("add", "--", "reports/out.txt")
	f.git("commit", "-m", "test: report")
	commitSHA := f.git("rev-parse", "HEAD")

	submitCmd := Command{
		Rev:    f.Rev,
		Action: "submit",
		Task:   task,
		Part:   "R1",
		Run:    runID,
		Root:   repo.Path,
		Branch: "feat/one",
		SHA:    commitSHA,
		Body:   "Tested",
	}
	subRec := postFeature(f.handler, submitCmd)
	if subRec.Code != http.StatusForbidden || !strings.Contains(subRec.Body.String(), "Endorsed") {
		t.Fatalf("tainted submit = HTTP %d %q, want 403 mentioning Endorsed", subRec.Code, subRec.Body.String())
	}

	// Endorse without explicit Endorsed=true or as "agent" is rejected with 403.
	f.post(t, Command{Action: "endorse_run", Task: task, Run: runID, Endorsed: false, EndorsedBy: "reviewer"}, http.StatusForbidden)
	f.post(t, Command{Action: "endorse_run", Task: task, Run: runID, Endorsed: true, EndorsedBy: "agent"}, http.StatusForbidden)

	// 3. Explicit human Endorsed lifts the block.
	f.post(t, Command{Action: "endorse_run", Task: task, Run: runID, Endorsed: true, EndorsedBy: "reviewer"}, http.StatusOK)

	var endorsedBy string
	var hasEndorsedAt bool
	if err := f.app.db.QueryRow(t.Context(), `select taint_endorsed_by, taint_endorsed_at is not null from work_run where id=$1`, runID).Scan(&endorsedBy, &hasEndorsedAt); err != nil {
		t.Fatal(err)
	}
	if endorsedBy != "reviewer" || !hasEndorsedAt {
		t.Fatalf("unexpected endorsement columns: by=%q hasAt=%v", endorsedBy, hasEndorsedAt)
	}

	f.preflight(t, writeReq(commitSHA), http.StatusOK)

	// 4. Re-tainting resets previous Endorsed and blocks side-effects again.
	f.post(t, Command{
		Action:      "taint_run",
		Task:        task,
		Run:         runID,
		TrustLevel:  string(security.TrustUntrustedExternal),
		TaintSource: "search:external-web",
	}, http.StatusOK)

	if err := f.app.db.QueryRow(t.Context(), `select taint_endorsed_by, taint_endorsed_at is not null from work_run where id=$1`, runID).Scan(&endorsedBy, &hasEndorsedAt); err != nil {
		t.Fatal(err)
	}
	if endorsedBy != "" || hasEndorsedAt {
		t.Fatalf("re-taint must clear endorsement: by=%q hasAt=%v", endorsedBy, hasEndorsedAt)
	}

	f.preflight(t, writeReq(commitSHA), http.StatusForbidden)
	submitCmd.Rev = f.Rev
	subRec = postFeature(f.handler, submitCmd)
	if subRec.Code != http.StatusForbidden || !strings.Contains(subRec.Body.String(), "Endorsed") {
		t.Fatalf("re-tainted submit = HTTP %d %q, want 403 mentioning Endorsed", subRec.Code, subRec.Body.String())
	}

	// 5. After re-endorsing, submit succeeds cleanly.
	f.post(t, Command{Action: "endorse_run", Task: task, Run: runID, Endorsed: true, EndorsedBy: "local"}, http.StatusOK)
	f.preflight(t, writeReq(commitSHA), http.StatusOK)
	submitCmd.Rev = f.Rev
	f.post(t, submitCmd, http.StatusOK)
}

func TestTaintBlockedMapsTo403AndNotProblem(t *testing.T) {
	err := transaction.TaintBlockedError{Message: "IFC taint: blocked"}
	if !errors.Is(err, ErrTaintBlocked) {
		t.Fatalf("expected taintBlockedError to match ErrTaintBlocked")
	}
	var p problem
	if errors.As(err, &p) {
		t.Fatalf("taintBlockedError must NOT unwrap into problem (400), got %q", p)
	}
	mapped := mapAPIError(err)
	var statusErr huma.StatusError
	if !errors.As(mapped, &statusErr) || statusErr.GetStatus() != http.StatusForbidden {
		t.Fatalf("mapAPIError(taintBlockedError) = %v, want HTTP 403", mapped)
	}
}

func TestTaintPropagationStopStartHandoffAndSideEffects(t *testing.T) {
	f := newProjectFixture(t)
	repo := f.app.repos[f.app.project]

	task := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Taint propagation"}, 200)
	f.post(t, Command{Action: "plan", Task: task, Rows: []Criteria{{Text: "Work", Paths: []string{"reports/"}}}}, 200)
	f.post(t, Command{Action: "approve", ID: f.Tasks[0].Request}, 200)

	head := f.git("rev-parse", "HEAD")
	run1 := criticalAccept(t, &f.client, Command{
		Action: "start",
		Task:   task,
		Part:   "R1",
		Root:   repo.Path,
		Branch: "feat/one",
		SHA:    head,
		Holder: "agent-a",
	}).Run

	// Taint run1.
	f.post(t, Command{
		Action:      "taint_run",
		Task:        task,
		Run:         run1,
		TrustLevel:  string(security.TrustUntrustedExternal),
		TaintSource: "mail:external-77.eml",
	}, http.StatusOK)

	// 1. State projection exposes taint fields on active runs.
	stateReq := httptest.NewRequest(http.MethodGet, origin+"/api/state", nil)
	stateReq.Header.Set("X-VRN-Desk", "1")
	stateReq.Header.Set("X-VRN-Actor", "agent")
	stateRec := httptest.NewRecorder()
	f.handler.ServeHTTP(stateRec, stateReq)
	if stateRec.Code != http.StatusOK {
		t.Fatalf("GET /api/state: %d %s", stateRec.Code, stateRec.Body.String())
	}
	var snap struct {
		Data struct {
			Tasks []struct {
				ID   string `json:"id"`
				Runs []struct {
					ID              int64   `json:"id"`
					Tainted         bool    `json:"tainted"`
					TaintSource     string  `json:"taint_source"`
					TaintedAt       *string `json:"tainted_at"`
					TaintEndorsedAt *string `json:"taint_endorsed_at"`
					TaintEndorsedBy string  `json:"taint_endorsed_by"`
				} `json:"runs"`
			} `json:"tasks"`
		} `json:"data"`
	}
	if err := json.Unmarshal(stateRec.Body.Bytes(), &snap); err != nil {
		t.Fatal(err)
	}
	if len(snap.Data.Tasks) == 0 || len(snap.Data.Tasks[0].Runs) == 0 {
		t.Fatalf("expected active run in state projection")
	}
	gotRun := snap.Data.Tasks[0].Runs[0]
	if !gotRun.Tainted || gotRun.TaintSource != "mail:external-77.eml" || gotRun.TaintedAt == nil || gotRun.TaintEndorsedAt != nil || gotRun.TaintEndorsedBy != "" {
		t.Fatalf("unexpected taint projection on run: %+v", gotRun)
	}

	// Helper to send agent HTTP requests.
	agentPost := func(path string, body any) *httptest.ResponseRecorder {
		t.Helper()
		raw, _ := json.Marshal(body)
		req := httptest.NewRequest(http.MethodPost, origin+path, bytes.NewReader(raw))
		req.Header.Set("X-VRN-Desk", "1")
		req.Header.Set("Origin", origin)
		req.Header.Set("X-VRN-Actor", "agent")
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		f.handler.ServeHTTP(rec, req)
		return rec
	}

	// 2. Side-effecting agent endpoints return 403 while tainted.
	if rec := agentPost("/api/action", Command{Rev: f.Rev, Action: "receive", Task: task, Sender: "Агент", Title: "Update", Body: "Blocked while tainted"}); rec.Code != http.StatusForbidden {
		t.Fatalf("tainted agent receive = HTTP %d %s, want 403", rec.Code, rec.Body.String())
	}
	if rec := agentPost("/api/action", Command{Rev: f.Rev, Action: "plan", Task: task, Rows: []Criteria{{Text: "New plan", Paths: []string{"reports/"}}}}); rec.Code != http.StatusForbidden {
		t.Fatalf("tainted agent plan = HTTP %d %s, want 403", rec.Code, rec.Body.String())
	}
	if rec := agentPost("/api/zones", map[string]any{"zone": "derived", "entity_type": "note", "entity_key": "t1", "title": "x", "body": "y"}); rec.Code != http.StatusForbidden {
		t.Fatalf("tainted agent POST /api/zones = HTTP %d %s, want 403", rec.Code, rec.Body.String())
	}
	if rec := agentPost("/api/blobs", map[string]any{"data": "hello"}); rec.Code != http.StatusForbidden {
		t.Fatalf("tainted agent POST /api/blobs = HTTP %d %s, want 403", rec.Code, rec.Body.String())
	}
	if rec := agentPost("/api/check-outcome", map[string]any{
		"rev": f.Rev, "run": run1, "plan": 1, "task": task, "part": "R1",
		"repo": repo.Key, "root": repo.Path, "branch": "feat/one", "sha": head, "holder": "agent-a",
		"checks": []map[string]any{{"check_key": "unit", "passed": true, "exit_code": 0, "evidence_ref": "log:1"}},
	}); rec.Code != http.StatusForbidden {
		t.Fatalf("tainted agent POST /api/check-outcome = HTTP %d %s, want 403", rec.Code, rec.Body.String())
	}

	// 3. Taint survives stop + start (cannot launder taint by restarting run).
	assertTaintSurvivesRestartAndHandoff(t, f, task, run1, repo, head)
}

func assertTaintSurvivesRestartAndHandoff(t *testing.T, f *projectFixture, task string, run1 int64, repo gitcheck.Repository, head string) {
	t.Helper()
	f.post(t, Command{Action: "stop", Task: task, Run: run1, Holder: "agent-a"}, http.StatusOK)
	run2 := criticalAccept(t, &f.client, Command{
		Action: "start",
		Task:   task,
		Part:   "R1",
		Root:   repo.Path,
		Branch: "feat/one",
		SHA:    head,
		Holder: "agent-a",
	}).Run
	if run2 <= run1 {
		t.Fatalf("expected new run id > %d, got %d", run1, run2)
	}
	var r2Tainted bool
	var r2Source string
	if err := f.app.db.QueryRow(t.Context(), `select tainted, taint_source from work_run where id=$1`, run2).Scan(&r2Tainted, &r2Source); err != nil {
		t.Fatal(err)
	}
	if !r2Tainted || r2Source != "mail:external-77.eml" {
		t.Fatalf("taint did not propagate across stop+start: tainted=%v source=%q", r2Tainted, r2Source)
	}
	f.preflight(t, transaction.WriteRequest{
		Rev: f.Rev, Run: run2, Plan: 1, Task: task, Part: "R1",
		Repo: repo.Key, Root: repo.Path, Branch: "feat/one", SHA: head, Holder: "agent-a",
		Paths: []string{"reports/out.txt"},
	}, http.StatusForbidden)

	// 4. Taint survives handoff_offer + handoff_accept (cannot launder taint by handing off).
	offer := criticalAccept(t, &f.client, Command{
		Action: "handoff_offer", Task: task, Run: run2, Part: "R1",
		Holder: "agent-a", Recipient: "agent-b", Root: repo.Path, Branch: "feat/one", SHA: head,
	})
	run3 := criticalAccept(t, &f.client, Command{
		Action: "handoff_accept", Task: task, Handoff: offer.Handoff, Run: run2, Part: "R1",
		Holder: "agent-b", Accept: true, Root: repo.Path, Branch: "feat/one", SHA: head,
	}).Run
	var r3Tainted bool
	var r3Source string
	if err := f.app.db.QueryRow(t.Context(), `select tainted, taint_source from work_run where id=$1`, run3).Scan(&r3Tainted, &r3Source); err != nil {
		t.Fatal(err)
	}
	if !r3Tainted || r3Source != "mail:external-77.eml" {
		t.Fatalf("taint did not propagate across handoff_accept: tainted=%v source=%q", r3Tainted, r3Source)
	}
	f.preflight(t, transaction.WriteRequest{
		Rev: f.Rev, Run: run3, Plan: 1, Task: task, Part: "R1",
		Repo: repo.Key, Root: repo.Path, Branch: "feat/one", SHA: head, Holder: "agent-b",
		Paths: []string{"reports/out.txt"},
	}, http.StatusForbidden)

	// 5. After human Endorsed, stop + start produces a clean run.
	f.post(t, Command{Action: "endorse_run", Task: task, Run: run3, Endorsed: true, EndorsedBy: "reviewer"}, http.StatusOK)
	f.post(t, Command{Action: "stop", Task: task, Run: run3, Holder: "agent-b"}, http.StatusOK)
	run4 := criticalAccept(t, &f.client, Command{
		Action: "start", Task: task, Part: "R1", Root: repo.Path, Branch: "feat/one", SHA: head, Holder: "agent-b",
	}).Run
	var r4Tainted bool
	if err := f.app.db.QueryRow(t.Context(), `select tainted from work_run where id=$1`, run4).Scan(&r4Tainted); err != nil {
		t.Fatal(err)
	}
	if r4Tainted {
		t.Fatalf("endorsed run should not taint subsequent start run %d", run4)
	}
}

func TestLineageScopedIFCTaintDoesNotFreezeUnrelatedTasks(t *testing.T) {
	f := newProjectFixture(t)
	repo := f.app.repos[f.app.project]
	agentAuth := func(r *http.Request) { r.Header.Set("X-VRN-Actor", "agent") }

	// Task 1: parent run + wave with 2 workers.
	task1 := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Wave lineage task"}, 200)
	f.post(t, Command{Action: "plan", Task: task1, Rows: []Criteria{{Text: "Wave work", Paths: []string{"wave/a/", "wave/b/"}}}}, 200)
	f.post(t, Command{Action: "approve", ID: f.Tasks[0].Request}, 200)

	head := f.git("rev-parse", "HEAD")
	parentRun := criticalAccept(t, &f.client, Command{
		Action: "start", Task: task1, Part: "R1", Root: repo.Path, Branch: "feat/one", SHA: head, Holder: "coord",
	}).Run

	wtA, hA := addTestWorktree(t, repo.Path, "lineage/a")
	wtB, hB := addTestWorktree(t, repo.Path, "lineage/b")
	spawnRec := doDeskJSON(t, f.handler, http.MethodPost, "/api/waves/spawn", transaction.WaveSpawnRequest{
		ParentRunID: parentRun,
		Workers: []transaction.WaveWorkerSpec{
			{Holder: "wa", Root: wtA, Branch: "lineage/a", BaseSHA: hA, AllowedPaths: []string{"wave/a/"}},
			{Holder: "wb", Root: wtB, Branch: "lineage/b", BaseSHA: hB, AllowedPaths: []string{"wave/b/"}},
		},
	}, agentAuth)
	if spawnRec.Code != http.StatusOK {
		t.Fatalf("spawn wave: %d %s", spawnRec.Code, spawnRec.Body.String())
	}
	var spawned transaction.WaveSpawnResponse
	_ = json.Unmarshal(spawnRec.Body.Bytes(), &spawned)
	childA := spawned.Workers[0].RunID
	childB := spawned.Workers[1].RunID
	f.read(t)

	// Task 2: completely unrelated task with its own active run in a disjoint path.
	task2 := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Unrelated task"}, 200)
	f.post(t, Command{Action: "plan", Task: task2, Rows: []Criteria{{Text: "Other work", Paths: []string{"other/"}}}}, 200)
	var task2Req int64
	for _, tk := range f.Tasks {
		if tk.ID == task2 {
			task2Req = tk.Request
		}
	}
	f.post(t, Command{Action: "approve", ID: task2Req}, 200)
	wtOther, hOther := addTestWorktree(t, repo.Path, "unrelated/work")
	otherRun := criticalAccept(t, &f.client, Command{
		Action: "start", Task: task2, Part: "R1", Root: wtOther, Branch: "unrelated/work", SHA: hOther, Holder: "other-agent",
	}).Run

	// Taint childA -> propagates upward to parentRun and blocks sibling childB,
	// while NOT falsely freezing unrelated task2 (otherRun)!
	f.post(t, Command{
		Action: "taint_run", Task: task1, Run: childA,
		TrustLevel: string(security.TrustUntrustedExternal), TaintSource: "web:untrusted",
	}, http.StatusOK)

	f.preflight(t, transaction.WriteRequest{
		Rev: f.Rev, Run: childA, Plan: 1, Task: task1, Part: "R1",
		Repo: repo.Key, Root: wtA, Branch: "lineage/a", SHA: hA, Holder: "wa", Paths: []string{"wave/a/x.go"},
	}, http.StatusForbidden)
	f.preflight(t, transaction.WriteRequest{
		Rev: f.Rev, Run: parentRun, Plan: 1, Task: task1, Part: "R1",
		Repo: repo.Key, Root: repo.Path, Branch: "feat/one", SHA: head, Holder: "coord", Paths: []string{"wave/a/x.go"},
	}, http.StatusForbidden)
	f.preflight(t, transaction.WriteRequest{
		Rev: f.Rev, Run: childB, Plan: 1, Task: task1, Part: "R1",
		Repo: repo.Key, Root: wtB, Branch: "lineage/b", SHA: hB, Holder: "wb", Paths: []string{"wave/b/y.go"},
	}, http.StatusForbidden)

	// Unrelated task2 MUST still succeed!
	f.preflight(t, transaction.WriteRequest{
		Rev: f.Rev, Run: otherRun, Plan: 1, Task: task2, Part: "R1",
		Repo: repo.Key, Root: wtOther, Branch: "unrelated/work", SHA: hOther, Holder: "other-agent", Paths: []string{"other/ok.go"},
	}, http.StatusOK)

	// Stopping tainted childA cannot launder parentRun's block.
	f.post(t, Command{Action: "stop", Task: task1, Run: childA, Holder: "wa"}, http.StatusOK)
	f.preflight(t, transaction.WriteRequest{
		Rev: f.Rev, Run: parentRun, Plan: 1, Task: task1, Part: "R1",
		Repo: repo.Key, Root: repo.Path, Branch: "feat/one", SHA: head, Holder: "coord", Paths: []string{"wave/a/x.go"},
	}, http.StatusForbidden)

	// Explicit operator endorsement on parentRun lifts parentRun's block.
	f.post(t, Command{Action: "endorse_run", Task: task1, Run: parentRun, Endorsed: true, EndorsedBy: "reviewer"}, http.StatusOK)
	f.preflight(t, transaction.WriteRequest{
		Rev: f.Rev, Run: parentRun, Plan: 1, Task: task1, Part: "R1",
		Repo: repo.Key, Root: repo.Path, Branch: "feat/one", SHA: head, Holder: "coord", Paths: []string{"wave/a/x.go"},
	}, http.StatusOK)
}

type taintReadErrorTx struct {
	pgx.Tx
	err  error
	args []any
}

func (tx *taintReadErrorTx) QueryRow(_ context.Context, _ string, args ...any) pgx.Row {
	tx.args = args
	return tx
}

func (tx *taintReadErrorTx) Scan(...any) error { return tx.err }

func TestTaintScopeReadErrors(t *testing.T) {
	failure := errors.New("database unavailable")
	for _, tc := range []struct {
		name          string
		run           int64
		task          string
		args          []any
		readErr, want error
	}{
		{"missing run", 7, "", []any{int64(7)}, pgx.ErrNoRows, pgx.ErrNoRows},
		{"wrong task", 7, "task", []any{int64(7), "task"}, pgx.ErrNoRows, pgx.ErrNoRows},
		{"clean task", 0, "task", []any{"task"}, pgx.ErrNoRows, nil},
		{"clean global", 0, "", nil, pgx.ErrNoRows, nil},
		{"unreadable run", 7, "", []any{int64(7)}, failure, ErrTaintBlocked},
		{"unreadable task", 0, "task", []any{"task"}, failure, ErrTaintBlocked},
		{"unreadable global", 0, "", nil, failure, ErrTaintBlocked},
	} {
		tx := &taintReadErrorTx{err: tc.readErr}
		w := transaction.Work{Context: t.Context(), Tx: tx}
		got := w.CheckRunTaintOrAnyActive(tc.run, tc.task, security.ActionSubmit)
		if !errors.Is(got, tc.want) || !slices.Equal(tx.args, tc.args) {
			t.Errorf("%s: got %v, args %v, want %v, args %v", tc.name, got, tx.args, tc.want, tc.args)
		}
	}

	// Neither a local check without a scope nor a read-only action may consult the database.
	w := transaction.Work{Context: t.Context()}
	if err := w.CheckRunTaint(0, " ", security.ActionSubmit); err != nil {
		t.Fatal(err)
	}
	if err := w.CheckRunTaintOrAnyActive(7, "task", security.ActionShow); err != nil {
		t.Fatal(err)
	}
}
