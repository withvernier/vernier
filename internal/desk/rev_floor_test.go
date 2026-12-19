package desk

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
)

func TestRevFloorUnitChecks(t *testing.T) {
	t.Run("standalone proposal receive detection", func(t *testing.T) {
		if !isStandaloneProposalReceive(Command{Action: "receive"}, nil) {
			t.Fatal("expected bare receive to be standalone proposal")
		}
		if isStandaloneProposalReceive(Command{Action: "receive", Task: "task-1"}, nil) {
			t.Fatal("receive with task must not be standalone proposal")
		}
		if isStandaloneProposalReceive(Command{Action: "receive", ID: 42}, nil) {
			t.Fatal("reply receive with ID>0 must not be standalone proposal")
		}
		if isStandaloneProposalReceive(Command{Action: "receive"}, []string{"task-1"}) {
			t.Fatal("receive with pre-locked task must not be standalone proposal")
		}
		if isStandaloneProposalReceive(Command{Action: "create"}, nil) {
			t.Fatal("non-receive action must not be standalone proposal")
		}
	})

	t.Run("global action rev floor", func(t *testing.T) {
		cases := []struct {
			name      string
			cmd       Command
			locked    []string
			globalRev int64
			wantStale bool
		}{
			{"proposal older rev allowed", Command{Action: "receive", Rev: 5}, nil, 12, false},
			{"proposal exact rev allowed", Command{Action: "receive", Rev: 12}, nil, 12, false},
			{"proposal zero rev rejected", Command{Action: "receive", Rev: 0}, nil, 12, true},
			{"proposal negative rev rejected", Command{Action: "receive", Rev: -1}, nil, 12, true},
			{"proposal future rev rejected", Command{Action: "receive", Rev: 13}, nil, 12, true},
			{"reply receive requires exact rev", Command{Action: "receive", ID: 7, Rev: 11}, []string{"t1"}, 12, true},
			{"create requires exact rev", Command{Action: "create", Rev: 11}, nil, 12, true},
			{"create exact rev allowed", Command{Action: "create", Rev: 12}, nil, 12, false},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				err := checkGlobalActionRev(tc.cmd, tc.locked, tc.globalRev)
				if tc.wantStale && !errors.Is(err, stale) {
					t.Fatalf("got %v, want stale", err)
				}
				if !tc.wantStale && err != nil {
					t.Fatalf("got %v, want nil", err)
				}
			})
		}
	})

	t.Run("per-task rev floor without DB", func(t *testing.T) {
		ctx := context.Background()
		if err := checkActionRevFloor(ctx, nil, Command{Action: "start", Rev: 0}, 5, 10); !errors.Is(err, stale) {
			t.Fatalf("zero rev = %v, want stale", err)
		}
		if err := checkActionRevFloor(ctx, nil, Command{Action: "start", Rev: 11}, 5, 10); !errors.Is(err, stale) {
			t.Fatalf("future rev = %v, want stale", err)
		}
		if err := checkActionRevFloor(ctx, nil, Command{Action: "start", Rev: 7}, 5, 10); err != nil {
			t.Fatalf("rev >= itemUpdatedRev = %v, want nil", err)
		}
		if err := checkActionRevFloor(ctx, nil, Command{Action: "ask", Rev: 4}, 5, 10); !errors.Is(err, stale) {
			t.Fatalf("non-start/submit stale task rev = %v, want stale", err)
		}
	})
}

func TestProposalRevFloorAllowsOlderGlobalRevAndRejectsInvalid(t *testing.T) {
	f := newMergeFixture(t)
	repo := f.app.repos[f.app.project]

	baseRev := f.Rev
	// Bump global rev via an unrelated task so baseRev < currentRev.
	otherTask := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Unrelated wave task"}, 200)
	f.post(t, Command{Action: "plan", Task: otherTask, Rows: []Criteria{{Text: "work", Paths: []string{"other.go"}}}}, 200)
	if f.Rev <= baseRev {
		t.Fatalf("expected global rev to advance past %d, got %d", baseRev, f.Rev)
	}

	// Standalone receive proposal with older valid rev (1 <= baseRev < globalRev) MUST succeed.
	recOK := postFeature(f.handler, Command{
		Action: "receive", Rev: baseRev, Sender: "Агент",
		Title: "Parallel wave proposal", Body: "Brand new proposal during active wave",
	})
	if recOK.Code != 200 {
		t.Fatalf("standalone proposal with rev=%d (< global %d) = HTTP %d %s, want 200", baseRev, f.Rev, recOK.Code, recOK.Body.String())
	}
	var propRes actionResult
	if err := json.Unmarshal(recOK.Body.Bytes(), &propRes); err != nil || propRes.Letter < 1 {
		t.Fatalf("expected valid letter id in proposal response, got %s", recOK.Body.String())
	}
	f.read(t)

	// Invalid revisions (0, negative, future > globalRev) MUST still reject with 409.
	for _, badRev := range []int64{0, -3, f.Rev + 1} {
		recBad := postFeature(f.handler, Command{
			Action: "receive", Rev: badRev, Sender: "Агент",
			Title: "Invalid rev proposal", Body: "Must reject",
		})
		if recBad.Code != 409 {
			t.Fatalf("proposal with rev=%d (global=%d) = HTTP %d %s, want 409", badRev, f.Rev, recBad.Code, recBad.Body.String())
		}
	}

	// Reply receive (ID > 0) with stale rev MUST still reject with 409.
	recReply := postFeature(f.handler, Command{
		Action: "receive", Rev: baseRev, ID: propRes.Letter, Sender: "Агент",
		Title: "Stale reply", Body: "Should fail 409",
	})
	if recReply.Code != 409 {
		t.Fatalf("reply receive with stale rev=%d = HTTP %d %s, want 409", baseRev, recReply.Code, recReply.Body.String())
	}
}

func TestRevFloorUnrelatedTaskAndPlanMutationGuard(t *testing.T) {
	f := newMergeFixture(t)
	workers, sharedRev := setupParallelWorkers(t, f, 2)

	// Task 0 starts -> bumps global rev while leaving task 1 updated_rev untouched.
	rec0 := postFeature(f.handler, Command{
		Action: "start", Rev: sharedRev, Task: workers[0].task, Part: "R1",
		Root: workers[0].root, Branch: workers[0].branch, SHA: workers[0].baseSHA, Holder: workers[0].holder,
	})
	if rec0.Code != 200 {
		t.Fatalf("start task 0 failed: HTTP %d %s", rec0.Code, rec0.Body.String())
	}
	var res0 actionResult
	_ = json.Unmarshal(rec0.Body.Bytes(), &res0)
	workers[0].runID = res0.Run

	// Task 1 starts cleanly with old sharedRev (< globalRev).
	rec1 := postFeature(f.handler, Command{
		Action: "start", Rev: sharedRev, Task: workers[1].task, Part: "R1",
		Root: workers[1].root, Branch: workers[1].branch, SHA: workers[1].baseSHA, Holder: workers[1].holder,
	})
	if rec1.Code != 200 {
		t.Fatalf("start task 1 with sharedRev=%d failed: HTTP %d %s", sharedRev, rec1.Code, rec1.Body.String())
	}
	var res1 actionResult
	_ = json.Unmarshal(rec1.Body.Bytes(), &res1)
	workers[1].runID = res1.Run

	f.read(t)
	sharedWorkRev := f.Rev
	commitWorkerFile(t, &workers[0])
	commitWorkerFile(t, &workers[1])

	// Task 0 submits -> bumps global rev; task 1 submits cleanly with old sharedWorkRev.
	sub0 := postFeature(f.handler, Command{
		Action: "submit", Rev: sharedWorkRev, Task: workers[0].task, Part: "R1",
		Run: workers[0].runID, Root: workers[0].root, Branch: workers[0].branch,
		SHA: workers[0].commitSHA, Holder: workers[0].holder, Body: "done 0",
	})
	if sub0.Code != 200 {
		t.Fatalf("submit task 0 failed: HTTP %d %s", sub0.Code, sub0.Body.String())
	}
	sub1 := postFeature(f.handler, Command{
		Action: "submit", Rev: sharedWorkRev, Task: workers[1].task, Part: "R1",
		Run: workers[1].runID, Root: workers[1].root, Branch: workers[1].branch,
		SHA: workers[1].commitSHA, Holder: workers[1].holder, Body: "done 1",
	})
	if sub1.Code != 200 {
		t.Fatalf("submit task 1 with sharedWorkRev=%d failed: HTTP %d %s", sharedWorkRev, sub1.Code, sub1.Body.String())
	}

	// Mutating the SAME task's plan MUST reject stale start with 409 (both pending and after approval).
	f.read(t)
	repo := f.app.repos[f.app.project]
	wt3, head3 := addTestWorktree(t, repo.Path, "feat/plan-mut")
	mutTask := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Plan mutation guard"}, 200)
	f.post(t, Command{Action: "plan", Task: mutTask, Rows: []Criteria{{Text: "v1", Paths: []string{"mut/a.go"}}}}, 200)
	f.post(t, Command{Action: "approve", ID: f.Tasks[len(f.Tasks)-1].Request}, 200)
	revAtPlanV1 := f.Rev

	// Replace plan to v2 (pending) -> stale start with revAtPlanV1 MUST fail 409.
	f.post(t, Command{Action: "plan", Task: mutTask, Rows: []Criteria{{Text: "v2", Paths: []string{"mut/a.go"}}}}, 200)
	pendingStart := postFeature(f.handler, Command{
		Action: "start", Rev: revAtPlanV1, Task: mutTask, Part: "R1",
		Root: wt3, Branch: "feat/plan-mut", SHA: head3, Holder: "mut-holder",
	})
	if pendingStart.Code != 409 {
		t.Fatalf("start with stale rev after pending plan v2 = HTTP %d %s, want 409", pendingStart.Code, pendingStart.Body.String())
	}

	// Approve plan v2 -> stale start with revAtPlanV1 MUST still fail 409 (even with Plan=0 and Plan=1).
	f.post(t, Command{Action: "approve", ID: f.Tasks[len(f.Tasks)-1].Request}, 200)
	for _, planPin := range []int{0, 1} {
		approvedStart := postFeature(f.handler, Command{
			Action: "start", Rev: revAtPlanV1, Task: mutTask, Plan: planPin, Part: "R1",
			Root: wt3, Branch: "feat/plan-mut", SHA: head3, Holder: "mut-holder",
		})
		if approvedStart.Code != 409 {
			t.Fatalf("start with stale rev after approved plan v2 (plan=%d) = HTTP %d %s, want 409", planPin, approvedStart.Code, approvedStart.Body.String())
		}
	}
}

func TestSiblingPartStartAndSubmitCAS(t *testing.T) {
	f := newMergeFixture(t)
	repo := f.app.repos[f.app.project]
	wt1, head1 := addTestWorktree(t, repo.Path, "feat/sib-r1")
	wt2, head2 := addTestWorktree(t, repo.Path, "feat/sib-r2")

	task := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Sibling parts task"}, 200)
	f.post(t, Command{
		Action: "plan", Task: task,
		Rows: []Criteria{
			{Text: "Part R1", Paths: []string{"sib/r1.go"}},
			{Text: "Part R2", Paths: []string{"sib/r2.go"}},
		},
	}, 200)
	f.post(t, Command{Action: "approve", ID: f.Tasks[len(f.Tasks)-1].Request}, 200)
	sharedStartRev := f.Rev

	// 1. Start R1 with sharedStartRev -> advances item.updated_rev on task.
	startR1 := postFeature(f.handler, Command{
		Action: "start", Rev: sharedStartRev, Task: task, Part: "R1",
		Root: wt1, Branch: "feat/sib-r1", SHA: head1, Holder: "sib-1",
	})
	if startR1.Code != 200 {
		t.Fatalf("start R1 failed: HTTP %d %s", startR1.Code, startR1.Body.String())
	}
	var r1Res actionResult
	_ = json.Unmarshal(startR1.Body.Bytes(), &r1Res)

	// 2. Start sibling R2 with the SAME sharedStartRev (< task updated_rev) -> MUST succeed!
	startR2 := postFeature(f.handler, Command{
		Action: "start", Rev: sharedStartRev, Task: task, Part: "R2",
		Root: wt2, Branch: "feat/sib-r2", SHA: head2, Holder: "sib-2",
	})
	if startR2.Code != 200 {
		t.Fatalf("sibling start R2 with sharedStartRev=%d failed: HTTP %d %s", sharedStartRev, startR2.Code, startR2.Body.String())
	}
	var r2Res actionResult
	_ = json.Unmarshal(startR2.Body.Bytes(), &r2Res)

	// 3. Commit in both worktrees and submit R1, then submit sibling R2 with sharedWorkRev (< task updated_rev).
	f.read(t)
	sharedWorkRev := f.Rev
	if r1Res.Rev != sharedStartRev+1 || r2Res.Rev != sharedWorkRev {
		t.Fatalf("committed revisions: got %d and %d, want %d and %d", r1Res.Rev, r2Res.Rev, sharedStartRev+1, sharedWorkRev)
	}
	w1 := parallelWorkerFixture{task: task, holder: "sib-1", root: wt1, branch: "feat/sib-r1", file: "sib/r1.go", runID: r1Res.Run}
	w2 := parallelWorkerFixture{task: task, holder: "sib-2", root: wt2, branch: "feat/sib-r2", file: "sib/r2.go", runID: r2Res.Run}
	commitWorkerFile(t, &w1)
	commitWorkerFile(t, &w2)

	// R1 itself has advanced since sharedStartRev. R2's activity cannot
	// make a revision preceding the target run valid for submission.
	early := postFeature(f.handler, Command{
		Action: "submit", Rev: sharedStartRev, Task: task, Part: "R1",
		Run: w1.runID, Root: w1.root, Branch: w1.branch, SHA: w1.commitSHA, Holder: w1.holder, Body: "premature",
	})
	if early.Code != 409 {
		t.Fatalf("submit based on a snapshot before its own start: HTTP %d, want 409", early.Code)
	}

	subR1 := postFeature(f.handler, Command{
		Action: "submit", Rev: sharedWorkRev, Task: task, Part: "R1",
		Run: w1.runID, Root: w1.root, Branch: w1.branch, SHA: w1.commitSHA, Holder: w1.holder, Body: "R1 done",
	})
	if subR1.Code != 200 {
		t.Fatalf("submit R1 failed: HTTP %d %s", subR1.Code, subR1.Body.String())
	}

	subR2 := postFeature(f.handler, Command{
		Action: "submit", Rev: sharedWorkRev, Task: task, Part: "R2",
		Run: w2.runID, Root: w2.root, Branch: w2.branch, SHA: w2.commitSHA, Holder: w2.holder, Body: "R2 done",
	})
	if subR2.Code != 200 {
		t.Fatalf("sibling submit R2 with sharedWorkRev=%d failed: HTTP %d %s", sharedWorkRev, subR2.Code, subR2.Body.String())
	}
}
