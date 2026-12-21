package transaction_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/transaction"
	"vernier/internal/gitcheck"
	"vernier/internal/security"
)

func TestWaveSpawnMonotonicNarrowingAndStatus(t *testing.T) {
	f := newProjectFixture(t)
	repo := f.app.repos[f.app.project]
	agentAuth := func(r *http.Request) { r.Header.Set("X-VRN-Actor", "agent") }
	opAuth := func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+f.app.OperatorToken()) }

	task := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Multi-agent wave"}, 200)
	f.post(t, Command{
		Action: "plan",
		Task:   task,
		Rows:   []Criteria{{Text: "Parent scope", Paths: []string{"internal/a/", "internal/b/"}}},
	}, 200)
	f.post(t, Command{Action: "approve", ID: f.Tasks[0].Request}, 200)

	parentHead := f.git("rev-parse", "HEAD")
	parentRun := criticalAccept(t, &f.client, Command{
		Action: "start", Task: task, Part: "R1",
		Root: repo.Path, Branch: "feat/one", SHA: parentHead, Holder: "coordinator",
	}).Run

	wt1, h1 := addTestWorktree(t, repo.Path, "wave/w1")
	wt2, h2 := addTestWorktree(t, repo.Path, "wave/w2")
	wtSpoke, hSpoke := addTestWorktree(t, repo.Path, "wave/spoke")

	// 1. Unknown/connector principals are rejected with 403.
	if rec := doDeskJSON(t, f.handler, http.MethodPost, "/api/waves/spawn", transaction.WaveSpawnRequest{ParentRunID: parentRun}, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("unknown principal wave spawn = HTTP %d, want 403", rec.Code)
	}

	// 2. Reject widening beyond parent allowed_paths (ADR-0011).
	widenRec := doDeskJSON(t, f.handler, http.MethodPost, "/api/waves/spawn", transaction.WaveSpawnRequest{
		ParentRunID: parentRun,
		Workers: []transaction.WaveWorkerSpec{
			{Holder: "w-bad", Root: wt1, Branch: "wave/w1", BaseSHA: h1, AllowedPaths: []string{"internal/"}},
		},
	}, agentAuth)
	if widenRec.Code != http.StatusBadRequest {
		t.Fatalf("widening wave spawn = HTTP %d, want 400 (%s)", widenRec.Code, widenRec.Body.String())
	}

	// 3. Reject quarantine_spoke with non-empty allowed_paths.
	badSpokeRec := doDeskJSON(t, f.handler, http.MethodPost, "/api/waves/spawn", transaction.WaveSpawnRequest{
		ParentRunID: parentRun,
		Workers: []transaction.WaveWorkerSpec{
			{Holder: "spoke-bad", Root: wtSpoke, Branch: "wave/spoke", BaseSHA: hSpoke, Role: "quarantine_spoke", AllowedPaths: []string{"internal/a/x.go"}},
		},
	}, agentAuth)
	if badSpokeRec.Code != http.StatusBadRequest {
		t.Fatalf("quarantine_spoke with paths = HTTP %d, want 400 (%s)", badSpokeRec.Code, badSpokeRec.Body.String())
	}

	// 4. Reject overlapping sibling write workers.
	overlapRec := doDeskJSON(t, f.handler, http.MethodPost, "/api/waves/spawn", transaction.WaveSpawnRequest{
		ParentRunID: parentRun,
		Workers: []transaction.WaveWorkerSpec{
			{Holder: "w1", Root: wt1, Branch: "wave/w1", BaseSHA: h1, AllowedPaths: []string{"internal/a/"}},
			{Holder: "w2", Root: wt2, Branch: "wave/w2", BaseSHA: h2, AllowedPaths: []string{"internal/a/sub.go"}},
		},
	}, agentAuth)
	if overlapRec.Code != http.StatusBadRequest {
		t.Fatalf("overlapping sibling workers = HTTP %d, want 400 (%s)", overlapRec.Code, overlapRec.Body.String())
	}

	// 5. Valid monotonic disjoint spawn (2 write workers + 1 read-only quarantine_spoke) as RoleAgent.
	spawnRec := doDeskJSON(t, f.handler, http.MethodPost, "/api/waves/spawn", transaction.WaveSpawnRequest{
		ParentRunID: parentRun,
		Workers: []transaction.WaveWorkerSpec{
			{Holder: "w1", Root: wt1, Branch: "wave/w1", BaseSHA: h1, AllowedPaths: []string{"internal/a/foo.go"}},
			{Holder: "w2", Root: wt2, Branch: "wave/w2", BaseSHA: h2, AllowedPaths: []string{"internal/b/"}},
			{Holder: "spoke1", Root: wtSpoke, Branch: "wave/spoke", BaseSHA: hSpoke, Role: "quarantine_spoke", AllowedPaths: []string{}},
		},
	}, agentAuth)
	if spawnRec.Code != http.StatusOK {
		t.Fatalf("valid wave spawn = HTTP %d: %s", spawnRec.Code, spawnRec.Body.String())
	}
	var spawned transaction.WaveSpawnResponse
	if err := json.Unmarshal(spawnRec.Body.Bytes(), &spawned); err != nil {
		t.Fatal(err)
	}
	if spawned.WaveID == "" || len(spawned.Workers) != 3 {
		t.Fatalf("unexpected waveSpawnResponse: %+v", spawned)
	}
	w1 := spawned.Workers[0]
	spoke := spawned.Workers[2]

	// 6. Verify hook binding exposes session_mode, wave_id, parent_run_id, and narrowed allowed_paths.
	bindRec := doDeskJSON(t, f.handler, http.MethodGet, fmt.Sprintf("/api/hook/binding?run=%d", w1.RunID), nil, agentAuth)
	if bindRec.Code != http.StatusOK {
		t.Fatalf("hook binding w1: %d %s", bindRec.Code, bindRec.Body.String())
	}
	var bind hookBindingResponse
	_ = json.Unmarshal(bindRec.Body.Bytes(), &bind)
	if bind.Binding == nil || bind.Binding.SessionMode != "wave_worker" || bind.Binding.WaveID != spawned.WaveID ||
		bind.Binding.ParentRunID == nil || *bind.Binding.ParentRunID != parentRun ||
		!slices.Equal(bind.Binding.AllowedPaths, []string{"internal/a/foo.go"}) {
		t.Fatalf("unexpected w1 hook binding: %+v", bind.Binding)
	}

	// 7. check-write enforces narrowed scope on w1 and blocks ALL writes on quarantine_spoke!
	assertWaveScopeAndTaintStatus(t, f, w1, task, repo, wt1, h1, spoke, wtSpoke, hSpoke, spawned, opAuth, parentRun, agentAuth)
}

func assertWaveScopeAndTaintStatus(t *testing.T, f *projectFixture, w1 transaction.WaveWorkerInfo, task string, repo gitcheck.Repository, wt1 string, h1 string, spoke transaction.WaveWorkerInfo, wtSpoke string, hSpoke string, spawned transaction.WaveSpawnResponse, opAuth func(r *http.Request), parentRun int64, agentAuth func(r *http.Request)) {
	t.Helper()
	f.read(t)
	f.preflight(t, transaction.WriteRequest{
		Rev: f.Rev, Run: w1.RunID, Plan: 1, Task: task, Part: "R1",
		Repo: repo.Key, Root: wt1, Branch: "wave/w1", SHA: h1, Holder: "w1",
		Paths: []string{"internal/a/foo.go"},
	}, http.StatusOK)
	f.preflight(t, transaction.WriteRequest{
		Rev: f.Rev, Run: w1.RunID, Plan: 1, Task: task, Part: "R1",
		Repo: repo.Key, Root: wt1, Branch: "wave/w1", SHA: h1, Holder: "w1",
		Paths: []string{"internal/b/other.go"},
	}, http.StatusBadRequest)
	f.preflight(t, transaction.WriteRequest{
		Rev: f.Rev, Run: spoke.RunID, Plan: 1, Task: task, Part: "R1",
		Repo: repo.Key, Root: wtSpoke, Branch: "wave/spoke", SHA: hSpoke, Holder: "spoke1",
		Paths: []string{"internal/a/foo.go"},
	}, http.StatusBadRequest)

	// 8. GET /api/waves/{wave_id} returns active status and worker metadata.
	statusRec := doDeskJSON(t, f.handler, http.MethodGet, "/api/waves/"+spawned.WaveID, nil, opAuth)
	if statusRec.Code != http.StatusOK {
		t.Fatalf("GET /api/waves/%s = HTTP %d: %s", spawned.WaveID, statusRec.Code, statusRec.Body.String())
	}
	var st transaction.WaveStatusResponse
	_ = json.Unmarshal(statusRec.Body.Bytes(), &st)
	if st.Status != "active" || st.ParentTainted || st.LineageTainted || len(st.Workers) != 3 {
		t.Fatalf("unexpected wave status: %+v", st)
	}

	// 9. Tainted parent CANNOT spawn a new wave (403 ErrTaintBlocked).
	f.post(t, Command{
		Action: "taint_run", Task: task, Run: parentRun,
		TrustLevel: string(security.TrustUntrustedExternal), TaintSource: "mail:untrusted.eml",
	}, http.StatusOK)
	wt3, h3 := addTestWorktree(t, repo.Path, "wave/w3")
	taintedSpawn := doDeskJSON(t, f.handler, http.MethodPost, "/api/waves/spawn", transaction.WaveSpawnRequest{
		ParentRunID: parentRun,
		Workers: []transaction.WaveWorkerSpec{
			{Holder: "spoke2", Root: wt3, Branch: "wave/w3", BaseSHA: h3, Role: "quarantine_spoke"},
		},
	}, agentAuth)
	if taintedSpawn.Code != http.StatusForbidden || !strings.Contains(taintedSpawn.Body.String(), "Endorsed") {
		t.Fatalf("tainted parent wave spawn = HTTP %d %s, want 403 Endorsed", taintedSpawn.Code, taintedSpawn.Body.String())
	}

	// GET /api/waves/{wave_id} now reflects parent taint in lineage!
	statusRec2 := doDeskJSON(t, f.handler, http.MethodGet, "/api/waves/"+spawned.WaveID, nil, agentAuth)
	var st2 transaction.WaveStatusResponse
	_ = json.Unmarshal(statusRec2.Body.Bytes(), &st2)
	if !st2.ParentTainted || !st2.LineageTainted || len(st2.TaintedRuns) == 0 {
		t.Fatalf("expected lineage_tainted=true after parent taint: %+v", st2)
	}
}

func TestWaveSpawnConcurrentOverlapRejected(t *testing.T) {
	f := newProjectFixture(t)
	repo := f.app.repos[f.app.project]
	agentAuth := func(r *http.Request) { r.Header.Set("X-VRN-Actor", "agent") }

	task := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Concurrent wave race"}, 200)
	f.post(t, Command{
		Action: "plan",
		Task:   task,
		Rows:   []Criteria{{Text: "Parent scope", Paths: []string{"internal/a/"}}},
	}, 200)
	f.post(t, Command{Action: "approve", ID: f.Tasks[0].Request}, 200)

	parentHead := f.git("rev-parse", "HEAD")
	parentRun := criticalAccept(t, &f.client, Command{
		Action: "start", Task: task, Part: "R1",
		Root: repo.Path, Branch: "feat/one", SHA: parentHead, Holder: "coordinator",
	}).Run

	wt1, h1 := addTestWorktree(t, repo.Path, "wave/race1")
	wt2, h2 := addTestWorktree(t, repo.Path, "wave/race2")

	reqs := []transaction.WaveSpawnRequest{
		{
			ParentRunID: parentRun,
			Workers:     []transaction.WaveWorkerSpec{{Holder: "w1", Root: wt1, Branch: "wave/race1", BaseSHA: h1, AllowedPaths: []string{"internal/a/shared.go"}}},
		},
		{
			ParentRunID: parentRun,
			Workers:     []transaction.WaveWorkerSpec{{Holder: "w2", Root: wt2, Branch: "wave/race2", BaseSHA: h2, AllowedPaths: []string{"internal/a/shared.go"}}},
		},
	}

	gate := make(chan struct{})
	codes := make([]int, 2)
	var wg sync.WaitGroup
	for i := range reqs {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-gate
			rec := doDeskJSON(t, f.handler, http.MethodPost, "/api/waves/spawn", reqs[idx], agentAuth)
			codes[idx] = rec.Code
		}(i)
	}
	close(gate)
	wg.Wait()
	slices.Sort(codes)
	if !slices.Equal(codes, []int{http.StatusOK, http.StatusBadRequest}) {
		t.Fatalf("concurrent overlapping wave spawns = %v, want [200 400]", codes)
	}
}

func TestWaveConventionBlockIntegration(t *testing.T) {
	f := newProjectFixture(t)
	repo := f.app.repos[f.app.project]

	task := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Wave convention block"}, 200)
	f.post(t, Command{
		Action: "plan",
		Task:   task,
		Rows:   []Criteria{{Text: "Parent scope", Paths: []string{"internal/a/", "internal/b/"}}},
	}, 200)
	f.post(t, Command{Action: "approve", ID: f.Tasks[0].Request}, 200)

	parentHead := f.git("rev-parse", "HEAD")
	parentRun := criticalAccept(t, &f.client, Command{
		Action: "start", Task: task, Part: "R1",
		Root: repo.Path, Branch: "feat/one", SHA: parentHead, Holder: "coordinator",
	}).Run

	wt1, h1 := addTestWorktree(t, repo.Path, "wave/conv1")
	wt2, h2 := addTestWorktree(t, repo.Path, "wave/conv2")
	svc := f.app.transactions()

	reqA := transaction.WaveSpawnRequest{
		ParentRunID: parentRun,
		Workers: []transaction.WaveWorkerSpec{
			{Holder: "w2", Root: wt2, Branch: "wave/conv2", BaseSHA: h2, AllowedPaths: []string{"internal/b/two.go"}},
			{Holder: "w1", Root: wt1, Branch: "wave/conv1", BaseSHA: h1, AllowedPaths: []string{"internal/a/one.go"}},
		},
	}
	reqB := transaction.WaveSpawnRequest{
		ParentRunID: parentRun,
		Workers:     []transaction.WaveWorkerSpec{reqA.Workers[1], reqA.Workers[0]},
	}
	convA, err := svc.WaveConventionBlock(t.Context(), reqA, "web/openapi.json (read-only)")
	if err != nil {
		t.Fatalf("WaveConventionBlock: %v", err)
	}
	convB, err := svc.WaveConventionBlock(t.Context(), reqB, "web/openapi.json (read-only)")
	if err != nil {
		t.Fatalf("WaveConventionBlock reordered: %v", err)
	}
	if convA != convB {
		t.Fatalf("WaveConventionBlock not order-independent:\n%s\n---\n%s", convA, convB)
	}
	for _, want := range []string{
		"## Wave Shared Convention Block",
		"- Part: R1",
		"| w1 | wave_worker | wave/conv1 |",
		"| w2 | wave_worker | wave/conv2 |",
		"web/openapi.json (read-only)",
		"No cross-worker path intrusion",
	} {
		if !strings.Contains(convA, want) {
			t.Errorf("convention block missing %q:\n%s", want, convA)
		}
	}
}

func TestWaveDiagnoseAndActiveConflictLayers(t *testing.T) {
	f := newProjectFixture(t)
	repo := f.app.repos[f.app.project]
	agentAuth := func(r *http.Request) { r.Header.Set("X-VRN-Actor", "agent") }

	task := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Wave diagnostics"}, 200)
	f.post(t, Command{
		Action: "plan",
		Task:   task,
		Rows:   []Criteria{{Text: "Parent scope", Paths: []string{"internal/a/", "internal/b/"}}},
	}, 200)
	f.post(t, Command{Action: "approve", ID: f.Tasks[0].Request}, 200)

	parentHead := f.git("rev-parse", "HEAD")
	parentRun := criticalAccept(t, &f.client, Command{
		Action: "start", Task: task, Part: "R1",
		Root: repo.Path, Branch: "feat/one", SHA: parentHead, Holder: "coordinator",
	}).Run

	wt1, h1 := addTestWorktree(t, repo.Path, "wave/diag1")
	wt2, h2 := addTestWorktree(t, repo.Path, "wave/diag2")
	wt3, h3 := addTestWorktree(t, repo.Path, "wave/diag3")
	svc := f.app.transactions()

	// 1. Disjoint packages -> parallel ready.
	diagDisjoint, err := svc.DiagnoseWave(t.Context(), transaction.WaveSpawnRequest{
		ParentRunID: parentRun,
		Workers: []transaction.WaveWorkerSpec{
			{Holder: "w1", Root: wt1, Branch: "wave/diag1", BaseSHA: h1, AllowedPaths: []string{"internal/a/one.go"}},
			{Holder: "w2", Root: wt2, Branch: "wave/diag2", BaseSHA: h2, AllowedPaths: []string{"internal/b/two.go"}},
		},
	})
	if err != nil {
		t.Fatalf("DiagnoseWave disjoint: %v", err)
	}
	if len(diagDisjoint.Overlaps) != 0 || diagDisjoint.RecommendSequential || len(diagDisjoint.SuggestedLayers) != 1 {
		t.Fatalf("unexpected disjoint diagnostic: %+v", diagDisjoint)
	}

	// 2. Tightly coupled small tasks in the same package -> RecommendSequential=true.
	diagCoupled, err := svc.DiagnoseWave(t.Context(), transaction.WaveSpawnRequest{
		ParentRunID: parentRun,
		Workers: []transaction.WaveWorkerSpec{
			{Holder: "w1", Root: wt1, Branch: "wave/diag1", BaseSHA: h1, AllowedPaths: []string{"internal/a/one.go"}},
			{Holder: "w2", Root: wt2, Branch: "wave/diag2", BaseSHA: h2, AllowedPaths: []string{"internal/a/two.go"}},
		},
	})
	if err != nil {
		t.Fatalf("DiagnoseWave coupled: %v", err)
	}
	if len(diagCoupled.Overlaps) != 0 || !diagCoupled.RecommendSequential || diagCoupled.Reason == "" || len(diagCoupled.SuggestedLayers) != 2 {
		t.Fatalf("expected sequential recommendation for small same-package tasks: %+v", diagCoupled)
	}

	// 3. Active worker overlap detected by both DiagnoseWave and WaveSpawn with DAG layers.
	spawnRec := doDeskJSON(t, f.handler, http.MethodPost, "/api/waves/spawn", transaction.WaveSpawnRequest{
		ParentRunID: parentRun,
		Workers: []transaction.WaveWorkerSpec{
			{Holder: "w1", Root: wt1, Branch: "wave/diag1", BaseSHA: h1, AllowedPaths: []string{"internal/a/one.go"}},
		},
	}, agentAuth)
	if spawnRec.Code != http.StatusOK {
		t.Fatalf("first wave spawn = HTTP %d: %s", spawnRec.Code, spawnRec.Body.String())
	}

	secondReq := transaction.WaveSpawnRequest{
		ParentRunID: parentRun,
		Workers: []transaction.WaveWorkerSpec{
			{Holder: "w2", Root: wt2, Branch: "wave/diag2", BaseSHA: h2, AllowedPaths: []string{"internal/a/"}},
			{Holder: "w3", Root: wt3, Branch: "wave/diag3", BaseSHA: h3, AllowedPaths: []string{"internal/b/three.go"}},
		},
	}
	diagActive, err := svc.DiagnoseWave(t.Context(), secondReq)
	if err != nil {
		t.Fatalf("DiagnoseWave against active worker: %v", err)
	}
	if len(diagActive.Overlaps) != 1 || !diagActive.RecommendSequential || len(diagActive.SuggestedLayers) != 2 {
		t.Fatalf("expected active-worker overlap and 2 DAG layers, got %+v", diagActive)
	}

	conflictRec := doDeskJSON(t, f.handler, http.MethodPost, "/api/waves/spawn", secondReq, agentAuth)
	if conflictRec.Code != http.StatusBadRequest {
		t.Fatalf("active overlap wave spawn = HTTP %d, want 400 (%s)", conflictRec.Code, conflictRec.Body.String())
	}
	if body := conflictRec.Body.String(); !strings.Contains(body, "L1:") || !strings.Contains(body, "L2:") {
		t.Fatalf("expected DAG layer suggestion in 400 overlap response, got: %s", body)
	}
}

func TestWaveSpawnPersistsAndReturnsConventionBlock(t *testing.T) {
	f := newProjectFixture(t)
	repo := f.app.repos[f.app.project]
	agentAuth := func(r *http.Request) { r.Header.Set("X-VRN-Actor", "agent") }

	task := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Persist wave convention block"}, 200)
	f.post(t, Command{
		Action: "plan",
		Task:   task,
		Rows:   []Criteria{{Text: "Parent scope", Paths: []string{"internal/a/", "internal/b/"}}},
	}, 200)
	f.post(t, Command{Action: "approve", ID: f.Tasks[0].Request}, 200)

	parentHead := f.git("rev-parse", "HEAD")
	parentRun := criticalAccept(t, &f.client, Command{
		Action: "start", Task: task, Part: "R1",
		Root: repo.Path, Branch: "feat/one", SHA: parentHead, Holder: "coordinator",
	}).Run

	wt1, h1 := addTestWorktree(t, repo.Path, "wave/cb1")
	wt2, h2 := addTestWorktree(t, repo.Path, "wave/cb2")

	spawnRec := doDeskJSON(t, f.handler, http.MethodPost, "/api/waves/spawn", transaction.WaveSpawnRequest{
		ParentRunID: parentRun,
		Workers: []transaction.WaveWorkerSpec{
			{Holder: "w1", Root: wt1, Branch: "wave/cb1", BaseSHA: h1, AllowedPaths: []string{"internal/a/one.go"}},
			{Holder: "w2", Root: wt2, Branch: "wave/cb2", BaseSHA: h2, AllowedPaths: []string{"internal/b/two.go"}},
		},
	}, agentAuth)
	if spawnRec.Code != http.StatusOK {
		t.Fatalf("wave spawn = HTTP %d: %s", spawnRec.Code, spawnRec.Body.String())
	}
	var spawned transaction.WaveSpawnResponse
	if err := json.Unmarshal(spawnRec.Body.Bytes(), &spawned); err != nil {
		t.Fatal(err)
	}
	if spawned.ConventionBlock == "" || !strings.Contains(spawned.ConventionBlock, "## Wave Shared Convention Block") ||
		!strings.Contains(spawned.ConventionBlock, "| w1 | wave_worker | wave/cb1 |") ||
		!strings.Contains(spawned.ConventionBlock, "| w2 | wave_worker | wave/cb2 |") {
		t.Fatalf("unexpected spawned ConventionBlock: %q", spawned.ConventionBlock)
	}

	q := dbgen.New(f.app.db)
	for _, w := range spawned.Workers {
		gotCB, err := q.WorkRunGetConventionBlock(t.Context(), w.RunID)
		if err != nil {
			t.Fatalf("WorkRunGetConventionBlock(%d): %v", w.RunID, err)
		}
		if gotCB != spawned.ConventionBlock {
			t.Fatalf("worker %d convention_block mismatch:\ngot:  %q\nwant: %q", w.RunID, gotCB, spawned.ConventionBlock)
		}
	}

	statusRec := doDeskJSON(t, f.handler, http.MethodGet, "/api/waves/"+spawned.WaveID, nil, agentAuth)
	if statusRec.Code != http.StatusOK {
		t.Fatalf("GET /api/waves/%s = HTTP %d: %s", spawned.WaveID, statusRec.Code, statusRec.Body.String())
	}
	var st transaction.WaveStatusResponse
	if err := json.Unmarshal(statusRec.Body.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	if st.ConventionBlock != spawned.ConventionBlock {
		t.Fatalf("WaveStatus ConventionBlock mismatch:\ngot:  %q\nwant: %q", st.ConventionBlock, spawned.ConventionBlock)
	}
}
