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
	"strconv"
	"strings"
	"sync"
	"testing"
	"vernier/internal/desk/transaction"
)

func TestRunLifecycle(t *testing.T) {
	a := featureProject(t, "")
	c := client{handler: a.Handler(testHost)}
	c.read(t)
	r := a.repos[a.project]
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", r.Path, "-c", "user.name=test", "-c", "user.email=test@example.invalid", "-c", "core.hooksPath=/dev/null"}, args...)...)
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1"}
		raw, e := cmd.CombinedOutput()
		if e != nil {
			t.Fatalf("git %v: %s", args, raw)
		}
		return strings.TrimSpace(string(raw))
	}
	git("commit", "--allow-empty", "-m", "test: baseline")
	base := git("rev-parse", "HEAD")
	git("switch", "-c", "feat/one")
	task := c.post(t, Command{Action: "create", Repo: a.project, Title: "code"}, 200)
	plan := Command{Action: "plan", Task: task, Rows: []Criteria{{Text: "first"}, {Text: "second"}}}
	c.post(t, plan, 200)
	start := Command{Action: "start", Task: task, Part: "R1", SHA: base, Root: r.Path, Branch: "feat/one"}
	begin := func() int64 {
		start.Rev = c.Rev
		x := acceptedAction(t, postFeature(c.handler, start))
		start.Rev = 0
		c.read(t)
		if x.Run == 0 {
			t.Fatal("missing run number")
		}
		return x.Run
	}
	c.post(t, start, 409)
	c.post(t, Command{Action: "approve", ID: c.Tasks[0].Request}, 200)
	wrong := start
	wrong.Root = t.TempDir()
	c.post(t, wrong, 400)
	first := begin()
	c.post(t, start, 400)
	other := start
	other.Part = "R2"
	c.post(t, other, 400)
	c.post(t, Command{Action: "stop", Task: task, Run: first}, 200)
	submit := Command{Action: "submit", Task: task, Part: start.Part, Body: "tested", SHA: base, Branch: start.Branch, Root: r.Path}
	c.post(t, submit, 400)
	second := begin()
	submit.Run = first
	c.post(t, submit, 409)
	plan.Rows[0].Text = "new first"
	c.post(t, plan, 200)
	c.post(t, Command{Action: "approve", ID: c.Tasks[0].Request}, 200)
	submit.Run = second
	c.post(t, submit, 409)
	submit.Run = begin()
	git("switch", "main")
	c.post(t, submit, 400)
	git("switch", "feat/one")
	git("commit", "--allow-empty", "-m", "test: result")
	c.post(t, submit, 400)
	submit.SHA = git("rev-parse", "HEAD")
	bad := submit
	bad.Part = "R2"
	c.post(t, bad, 409)
	bad = submit
	bad.Issue = "DEMO-1"
	c.post(t, bad, 400)
	c.post(t, submit, 200)
	c.post(t, submit, 409)
	c.post(t, Command{Action: "stop", Task: task, Run: submit.Run}, 409)
	var snapshot struct {
		Tasks []struct {
			Runs    []any
			History []struct {
				Checkout *struct {
					Run          int64
					Branch, Base string
				}
			}
		}
	}
	var raw json.RawMessage
	if e := a.db.QueryRow(t.Context(), stateQuery).Scan(&raw); e != nil {
		t.Fatal(e)
	}
	if e := json.Unmarshal(raw, &snapshot); e != nil {
		t.Fatal(e)
	}
	row := snapshot.Tasks[0]
	binding := row.History[0].Checkout
	if len(row.Runs) != 0 || binding == nil || binding.Base != base || binding.Run != submit.Run || binding.Branch != start.Branch {
		t.Fatalf("unexpected binding %+v", binding)
	}
	if git("rev-parse", "main") != base {
		t.Fatal("target changed")
	}
}

func TestIndexFailureKeepsPinnedSources(t *testing.T) {
	a := featureProject(t, "")
	c := client{handler: a.Handler(testHost)}
	c.read(t)
	c.post(t, Command{Action: "note", Title: "Contract", Body: "Pinned text"}, 200)
	id := c.post(t, Command{Action: "create", Title: "Report"}, 200)
	c.post(t, Command{Action: "plan", Task: id, Rows: []Criteria{{Text: "test", Source: c.Sources[0].ID}}}, 200)
	c.post(t, Command{Action: "approve", ID: c.Tasks[0].Request}, 200)
	c.post(t, Command{Action: "receive", Title: "Project", Body: "Local mail", Private: true}, 200)
	get := func(path, body string, want int) string {
		t.Helper()
		method := "GET"
		if body != "" {
			method = "POST"
		}
		req := httptest.NewRequest(method, origin+path, strings.NewReader(body))
		req.Header.Set("X-VRN-Desk", "1")
		req.Header.Set("Origin", origin)
		attachOperatorSession(req, c.handler, testHost)
		rec := httptest.NewRecorder()
		c.handler.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Fatalf("unexpected %d", rec.Code)
		}
		return rec.Body.String()
	}
	before := get("/api/state", "", 200)
	get("/api/find", `{"query":"contract"}`, 501)
	searchRaw := get("/api/search", `{"query":"contract"}`, 501)
	if !strings.Contains(searchRaw, `"status":"unconfigured"`) {
		t.Fatalf("unexpected /api/search failure payload: %s", searchRaw)
	}
	after := get("/api/state", "", 200)
	if before != after || !strings.Contains(after, "Pinned text") || !strings.Contains(after, "Local mail") || !strings.Contains(after, "approve") {
		t.Fatal("search failure changed the snapshot")
	}
}

func TestStartReverifiesOverlapDependenciesAndIdleCheckout(t *testing.T) {
	f := newProjectFixture(t)
	repo := f.app.repos[f.app.project]
	wt2 := filepath.Join(filepath.Dir(repo.Path), "wt-two")
	wtIdle := filepath.Join(filepath.Dir(repo.Path), "wt-idle")
	f.git("worktree", "add", "-b", "feat/two", wt2, "main")
	f.git("worktree", "add", "-b", "feat/idle", wtIdle, "main")
	head := f.git("rev-parse", "HEAD")

	// Task A: R1 holds shared/common.go; R2 depends on R1.
	taskA := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Task A"}, 200)
	// Reject invalid dependencies (self, cycle, unknown part).
	f.post(t, Command{Action: "plan", Task: taskA, Rows: []Criteria{
		{Text: "self", Paths: []string{"a.go"}, Depends: []string{"R1"}},
	}}, 400)
	f.post(t, Command{Action: "plan", Task: taskA, Rows: []Criteria{
		{Text: "one", Paths: []string{"a.go"}, Depends: []string{"R2"}},
		{Text: "two", Paths: []string{"b.go"}, Depends: []string{"R1"}},
	}}, 400)
	f.post(t, Command{Action: "plan", Task: taskA, Rows: []Criteria{
		{Text: "missing", Paths: []string{"a.go"}, Depends: []string{"R3"}},
	}}, 400)

	f.post(t, Command{Action: "plan", Task: taskA, Rows: []Criteria{
		{Text: "Part A1", Paths: []string{"shared/common.go", "a.go"}},
		{Text: "Part A2", Paths: []string{"a2.go"}, Depends: []string{"R1"}},
	}}, 200)
	f.post(t, Command{Action: "approve", ID: f.Tasks[0].Request}, 200)
	numA := f.Tasks[0].Number

	// Verify state.sql exposes declared depends on parts.
	var rawState json.RawMessage
	if err := f.app.db.QueryRow(t.Context(), stateQuery).Scan(&rawState); err != nil {
		t.Fatal(err)
	}
	var parsedState struct {
		Tasks []struct {
			Number int
			Parts  []struct {
				Key     string
				Depends []string
			}
		}
	}
	if err := json.Unmarshal(rawState, &parsedState); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(parsedState.Tasks[0].Parts[1].Depends, []string{"R1"}) {
		t.Fatalf("expected state.sql to expose R2 depends=[R1], got %+v", parsedState.Tasks[0].Parts)
	}

	// Task B shares shared/common.go with Task A R1.
	taskB := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Task B"}, 200)
	f.post(t, Command{Action: "plan", Task: taskB, Rows: []Criteria{
		{Text: "Part B1", Paths: []string{"shared/", "b.go"}},
	}}, 200)
	f.post(t, Command{Action: "approve", ID: f.Tasks[1].Request}, 200)

	// Task C has a cross-task part dependency on VRN-<numA>:R1 and disjoint paths.
	taskC := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Task C"}, 200)
	f.post(t, Command{Action: "plan", Task: taskC, Rows: []Criteria{
		{Text: "Part C1", Paths: []string{"c.go"}, Depends: []string{"bad-ref"}},
	}}, 400)
	taskKeyA := "VRN-" + strconv.FormatInt(numA, 10)
	f.post(t, Command{Action: "plan", Task: taskC, Rows: []Criteria{
		{Text: "Part C1", Paths: []string{"c.go"}, Depends: []string{taskKeyA + ":R1"}},
	}}, 200)
	f.post(t, Command{Action: "approve", ID: f.Tasks[2].Request}, 200)

	// 1) Starting A2 before R1 is accepted must be rejected.
	rec := postFeature(f.handler, Command{Action: "start", Rev: f.Rev, Task: taskA, Part: "R2", Root: wt2, Branch: "feat/two", SHA: head, Holder: "bob"})
	if rec.Code != 400 || !strings.Contains(rec.Body.String(), "R1") {
		t.Fatalf("expected dependency rejection for A2, got %d %s", rec.Code, rec.Body)
	}

	// 2) Starting C1 before VRN-<numA>:R1 is accepted must be rejected.
	rec = postFeature(f.handler, Command{Action: "start", Rev: f.Rev, Task: taskC, Part: "R1", Root: wt2, Branch: "feat/two", SHA: head, Holder: "bob"})
	if rec.Code != 400 || !strings.Contains(rec.Body.String(), taskKeyA+":R1") {
		t.Fatalf("expected cross-task dependency rejection for C1, got %d %s", rec.Code, rec.Body)
	}

	// 3) Start A1 as alice in repo.Path (wtIdle exists on disk without an active work_run).
	runA1 := criticalAccept(t, &f.client, Command{Action: "start", Task: taskA, Part: "R1", Root: repo.Path, Branch: "feat/one", SHA: head, Holder: "alice"}).Run

	// 4) Overlap rejection on start for B1 must report exact path, VRN-<numA>, R1, and holder alice, and create no work_run.
	rec = postFeature(f.handler, Command{Action: "start", Rev: f.Rev, Task: taskB, Part: "R1", Root: wt2, Branch: "feat/two", SHA: head, Holder: "bob"})
	if rec.Code != 400 || !strings.Contains(rec.Body.String(), "shared/common.go") ||
		!strings.Contains(rec.Body.String(), taskKeyA) ||
		!strings.Contains(rec.Body.String(), "R1") ||
		!strings.Contains(rec.Body.String(), "alice") {
		t.Fatalf("expected exact path + holder overlap rejection, got %d %s", rec.Code, rec.Body)
	}
	var activeCount int
	if err := f.app.db.QueryRow(t.Context(), "select count(*) from work_run where ended_at is null").Scan(&activeCount); err != nil || activeCount != 1 {
		t.Fatalf("expected 1 active run, got %d (err=%v)", activeCount, err)
	}

	// 5) Stop A1 -> path and executor alice are released; idle directory wtIdle and stopped repo.Path do NOT block alice or B1.
	f.post(t, Command{Action: "stop", Task: taskA, Run: runA1, Holder: "alice"}, 200)
	runB1 := criticalAccept(t, &f.client, Command{Action: "start", Task: taskB, Part: "R1", Root: wtIdle, Branch: "feat/idle", SHA: head, Holder: "alice"}).Run

	// While alice has an active run on wtIdle, alice cannot start another run on wt2.
	rec = postFeature(f.handler, Command{Action: "start", Rev: f.Rev, Task: taskA, Part: "R1", Root: wt2, Branch: "feat/two", SHA: head, Holder: "alice"})
	if rec.Code != 400 || !strings.Contains(rec.Body.String(), "alice") {
		t.Fatalf("expected busy holder rejection for alice, got %d %s", rec.Code, rec.Body)
	}

	// Stop B1 -> release shared/common.go so A1 can start, submit, and get accepted.
	f.post(t, Command{Action: "stop", Task: taskB, Run: runB1, Holder: "alice"}, 200)
	runA1 = criticalAccept(t, &f.client, Command{Action: "start", Task: taskA, Part: "R1", Root: repo.Path, Branch: "feat/one", SHA: head, Holder: "alice"}).Run
	f.post(t, Command{Action: "submit", Task: taskA, Part: "R1", Run: runA1, Root: repo.Path, Branch: "feat/one", SHA: head, Holder: "alice", Body: "done A1"}, 200)
	f.post(t, Command{Action: "approve", ID: f.Tasks[0].Parts[0].Request}, 200)

	// 6) Now that A1 is accepted, both A2 (same-task dep) and C1 (cross-task dep) can start!
	runA2 := criticalAccept(t, &f.client, Command{Action: "start", Task: taskA, Part: "R2", Root: repo.Path, Branch: "feat/one", SHA: head, Holder: "alice"}).Run
	runC1 := criticalAccept(t, &f.client, Command{Action: "start", Task: taskC, Part: "R1", Root: wt2, Branch: "feat/two", SHA: head, Holder: "bob"}).Run
	if runA2 <= 0 || runC1 <= 0 {
		t.Fatalf("expected A2 and C1 runs to start, got %d %d", runA2, runC1)
	}
}

type parallelWorkerFixture struct {
	task, holder, root, branch, file, baseSHA, commitSHA string
	runID                                                int64
}

func postJSONWithOperator(handler http.Handler, path string, body any) *httptest.ResponseRecorder {
	raw, err := json.Marshal(body)
	if err != nil {
		panic(err)
	}
	req := httptest.NewRequest(http.MethodPost, origin+path, bytes.NewReader(raw))
	req.Header.Set("X-VRN-Desk", "1")
	req.Header.Set("Origin", origin)
	req.Header.Set("Content-Type", "application/json")
	attachOperatorSession(req, handler, testHost)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func setupParallelWorkers(t *testing.T, f *projectFixture, count int) ([]parallelWorkerFixture, int64) {
	t.Helper()
	repo := f.app.repos[f.app.project]
	workers := make([]parallelWorkerFixture, 0, count)
	for i := range count {
		branch := fmt.Sprintf("feat/par-%d", i+1)
		wt, head := addTestWorktree(t, repo.Path, branch)
		file := fmt.Sprintf("pkg%d/mod.go", i+1)
		task := f.post(t, Command{Action: "create", Repo: repo.Key, Title: fmt.Sprintf("Parallel %d", i+1)}, 200)
		f.post(t, Command{Action: "plan", Task: task, Rows: []Criteria{{Text: "work", Paths: []string{file}}}}, 200)
		f.post(t, Command{Action: "approve", ID: f.Tasks[len(f.Tasks)-1].Request}, 200)
		workers = append(workers, parallelWorkerFixture{
			task: task, holder: fmt.Sprintf("agent-%d", i+1),
			root: wt, branch: branch, file: file, baseSHA: head,
		})
	}
	return workers, f.Rev
}

func commitWorkerFile(t *testing.T, w *parallelWorkerFixture) {
	t.Helper()
	full := filepath.Join(w.root, w.file)
	if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte("package pkg\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gitIn := func(args ...string) string {
		cmd := exec.CommandContext(t.Context(), "git", append([]string{
			"-C", w.root, "-c", "user.name=test", "-c", "user.email=test@example.invalid", "-c", "core.hooksPath=/dev/null",
		}, args...)...)
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1"}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %s", args, out)
		}
		return strings.TrimSpace(string(out))
	}
	gitIn("add", "--", w.file)
	gitIn("commit", "-m", "work "+w.holder)
	w.commitSHA = gitIn("rev-parse", "HEAD")
}

func TestParallelIndependentTasksNoFalse409Storm(t *testing.T) {
	f := newProjectFixture(t)
	repo := f.app.repos[f.app.project]
	workers, sharedStartRev := setupParallelWorkers(t, f, 4)

	// 1. All 4 independent tasks start in parallel using the SAME snapshot rev -> zero 409!
	startErrs := make([]string, len(workers))
	startGate := make(chan struct{})
	var wg sync.WaitGroup
	for i := range workers {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-startGate
			w := &workers[idx]
			rec := postFeature(f.handler, Command{
				Action: "start", Rev: sharedStartRev, Task: w.task, Part: "R1",
				Root: w.root, Branch: w.branch, SHA: w.baseSHA, Holder: w.holder,
			})
			if rec.Code != 200 {
				startErrs[idx] = fmt.Sprintf("start worker %d: HTTP %d %s", idx, rec.Code, rec.Body.String())
				return
			}
			var res transaction.Result
			_ = json.Unmarshal(rec.Body.Bytes(), &res)
			w.runID = res.Run
		}(i)
	}
	close(startGate)
	wg.Wait()
	for _, msg := range startErrs {
		if msg != "" {
			t.Fatal(msg)
		}
	}

	// Each worker commits inside its own worktree; snapshot global rev once for all 4 workers.
	for i := range workers {
		commitWorkerFile(t, &workers[i])
	}
	f.read(t)
	sharedWorkRev := f.Rev

	// 2. Parallel check-write + check-outcome + submit across all 4 tasks with sharedWorkRev -> zero 409!
	phaseErrs := make([]string, len(workers))
	workGate := make(chan struct{})
	for i := range workers {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-workGate
			w := workers[idx]
			cwRec := postJSONWithOperator(f.handler, "/api/check-write", transaction.WriteRequest{
				Rev: sharedWorkRev, Run: w.runID, Plan: 1, Task: w.task, Part: "R1",
				Repo: repo.Key, Root: w.root, Branch: w.branch, SHA: w.commitSHA, Holder: w.holder,
				Paths: []string{w.file},
			})
			if cwRec.Code != 200 {
				phaseErrs[idx] = fmt.Sprintf("check-write %d: HTTP %d %s", idx, cwRec.Code, cwRec.Body.String())
				return
			}
			coRec := postJSONWithOperator(f.handler, "/api/check-outcome", transaction.CheckOutcomeRequest{
				Rev: sharedWorkRev, Run: w.runID, Plan: 1, Task: w.task, Part: "R1",
				Repo: repo.Key, Root: w.root, Branch: w.branch, SHA: w.commitSHA, Holder: w.holder,
				Checks: []transaction.CheckOutcomeItem{{
					CheckKey: "unit", Passed: true, ExitCode: 0, DurationMS: 10,
					EvidenceRef: "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
				}},
			})
			if coRec.Code != 200 {
				phaseErrs[idx] = fmt.Sprintf("check-outcome %d: HTTP %d %s", idx, coRec.Code, coRec.Body.String())
				return
			}
			var coResp transaction.CheckOutcomeResponse
			_ = json.Unmarshal(coRec.Body.Bytes(), &coResp)
			// Submit using THIS task's rev (coResp.Rev), even while other tasks concurrently bump desk_meta.rev!
			subRec := postFeature(f.handler, Command{
				Action: "submit", Rev: coResp.Rev, Task: w.task, Part: "R1", Run: w.runID,
				Root: w.root, Branch: w.branch, SHA: w.commitSHA, Holder: w.holder, Body: "done",
			})
			if subRec.Code != 200 {
				phaseErrs[idx] = fmt.Sprintf("submit %d: HTTP %d %s", idx, subRec.Code, subRec.Body.String())
				return
			}
		}(i)
	}
	close(workGate)
	wg.Wait()
	for _, msg := range phaseErrs {
		if msg != "" {
			t.Fatal(msg)
		}
	}

	// 3. Stale rev on the SAME task MUST still be rejected with 409.
	staleSame := postFeature(f.handler, Command{
		Action: "receive", Rev: sharedStartRev, Task: workers[0].task,
		Sender: "Агент", Title: "stale", Body: "should fail 409",
	})
	if staleSame.Code != 409 {
		t.Fatalf("expected 409 for stale rev on same task, got %d %s", staleSame.Code, staleSame.Body.String())
	}
}

func TestStateSQLExposesTaskUpdatedRevAndPerTaskCAS(t *testing.T) {
	f := newProjectFixture(t)
	workers, sharedRev := setupParallelWorkers(t, f, 2)

	readTaskRevs := func() (int64, map[string]int64) {
		t.Helper()
		var raw json.RawMessage
		if err := f.app.db.QueryRow(t.Context(), stateQuery).Scan(&raw); err != nil {
			t.Fatal(err)
		}
		var snap struct {
			Rev   int64 `json:"rev"`
			Tasks []struct {
				ID         string `json:"id"`
				UpdatedRev int64  `json:"updated_rev"`
			} `json:"tasks"`
		}
		if err := json.Unmarshal(raw, &snap); err != nil {
			t.Fatal(err)
		}
		out := make(map[string]int64, len(snap.Tasks))
		for _, tk := range snap.Tasks {
			out[tk.ID] = tk.UpdatedRev
		}
		return snap.Rev, out
	}

	globalBefore, revsBefore := readTaskRevs()
	if globalBefore != sharedRev {
		t.Fatalf("state.sql global rev = %d, want %d", globalBefore, sharedRev)
	}
	if revsBefore[workers[0].task] <= 0 || revsBefore[workers[1].task] <= 0 {
		t.Fatalf("state.sql must expose positive updated_rev for each task, got %+v", revsBefore)
	}

	// Start task 0 -> bumps global rev and task 0 updated_rev, leaving task 1 updated_rev untouched.
	rec0 := postFeature(f.handler, Command{
		Action: "start", Rev: sharedRev, Task: workers[0].task, Part: "R1",
		Root: workers[0].root, Branch: workers[0].branch, SHA: workers[0].baseSHA, Holder: workers[0].holder,
	})
	if rec0.Code != 200 {
		t.Fatalf("start task 0 failed: HTTP %d %s", rec0.Code, rec0.Body.String())
	}

	globalAfter0, revsAfter0 := readTaskRevs()
	if globalAfter0 <= sharedRev || revsAfter0[workers[0].task] != globalAfter0 {
		t.Fatalf("task 0 start should advance global & task 0 updated_rev: global=%d revs=%+v", globalAfter0, revsAfter0)
	}
	if revsAfter0[workers[1].task] != revsBefore[workers[1].task] || revsAfter0[workers[1].task] > sharedRev {
		t.Fatalf("task 1 updated_rev must stay <= sharedRev (%d), got before=%d after=%d", sharedRev, revsBefore[workers[1].task], revsAfter0[workers[1].task])
	}

	// Task 1 starts cleanly with the old sharedRev (< globalAfter0, >= task1.updated_rev).
	rec1 := postFeature(f.handler, Command{
		Action: "start", Rev: sharedRev, Task: workers[1].task, Part: "R1",
		Root: workers[1].root, Branch: workers[1].branch, SHA: workers[1].baseSHA, Holder: workers[1].holder,
	})
	if rec1.Code != 200 {
		t.Fatalf("start task 1 with sharedRev=%d failed: HTTP %d %s", sharedRev, rec1.Code, rec1.Body.String())
	}

	// Task 0 with outdated sharedRev (< task0.updated_rev) is rejected with 409.
	staleRec := postFeature(f.handler, Command{
		Action: "ask", Rev: sharedRev, Task: workers[0].task,
		Title: "Stale question", Body: "Must fail", Options: []string{"A", "B"},
	})
	if staleRec.Code != 409 {
		t.Fatalf("expected 409 for task 0 with outdated rev=%d (< updated_rev=%d), got %d %s", sharedRev, revsAfter0[workers[0].task], staleRec.Code, staleRec.Body.String())
	}
}
