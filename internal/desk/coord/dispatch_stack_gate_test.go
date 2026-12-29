package coord

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
	"vernier/internal/gitcheck"
	"vernier/internal/gitcheck/gitcmd"
	"vernier/internal/schedule"
)

type stackGateTestFixture struct {
	repo                      gitcheck.Repository
	mainHead                  string
	shaIncomplete             string
	shaAllAcceptedResultsDue  string
	shaMergeDue               string
	shaSelfR1                 string
	shaTransitiveOnIncomplete string
	incompleteTask            schedule.Task
	allAcceptedResultsDueTask schedule.Task
	checksDueTask             schedule.Task
	mergeDueTask              schedule.Task
	transitiveReadyTask       schedule.Task
	selfTask                  schedule.Task
	tasks                     map[string]schedule.Task
}

func newStackGateTestFixture(t *testing.T) stackGateTestFixture {
	t.Helper()
	ctx, dir := t.Context(), t.TempDir()
	runner := gitcmd.Repo{Path: dir}
	git := func(args ...string) string {
		t.Helper()
		cmd := runner.IsolatedCommand(ctx, append([]string{"-c", "user.name=Test", "-c", "user.email=test@example.invalid"}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("root\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git("add", "README.md")
	git("commit", "-m", "root")
	mainHead := git("rev-parse", "main")
	commitOn := func(branch, base, relPath, body string) string {
		t.Helper()
		git("switch", "-c", branch, base)
		full := filepath.Join(dir, filepath.FromSlash(relPath))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		git("add", relPath)
		git("commit", "-m", branch)
		sha := git("rev-parse", "HEAD")
		git("switch", "main")
		return sha
	}

	shaIncomplete := commitOn("feat/vrn-1288-r1", mainHead, "internal/rag/extract.go", "package rag\n// incomplete r1\n")
	shaAllAcceptedResultsDue := commitOn("feat/vrn-1289-r1", mainHead, "internal/rag/rank.go", "package rag\n// results_due all accepted\n")
	shaMergeDue := commitOn("feat/vrn-1353-r1", mainHead, "pkg/pluginapi/memory.go", "package pluginapi\n// merge_due r1\n")
	shaSelfR1 := commitOn("feat/vrn-1400-r1", mainHead, "pkg/self/r1.go", "package self\n// self r1\n")
	shaTransitive := commitOn("feat/vrn-1340-r1", shaIncomplete, "plugins/github/main.go", "package main\n// stacked on incomplete\n")

	incompleteTask := schedule.Task{
		ID: "t-1288", Number: 1288, Repo: "repo", Branch: "main", State: "results_due", Verdict: "approve", Plan: 1,
		Parts: []schedule.PartSpec{
			{Key: "R1", State: "accepted", Paths: []string{"internal/rag/extract.go"}, Commits: map[string]string{"repo": shaIncomplete}, Due: []string{"repo"}},
			{Key: "R2", State: "missing", Paths: []string{"internal/rag/other.go"}},
		},
	}
	allAcceptedResultsDueTask := schedule.Task{
		ID: "t-1289", Number: 1289, Repo: "repo", Branch: "main", State: "results_due", Verdict: "approve", Plan: 1,
		Parts: []schedule.PartSpec{
			{Key: "R1", State: "accepted", Paths: []string{"internal/rag/rank.go"}, Commits: map[string]string{"repo": shaAllAcceptedResultsDue}, Due: []string{"repo"}},
		},
	}
	checksDueTask := schedule.Task{
		ID: "t-1290", Number: 1290, Repo: "repo", Branch: "main", State: "checks_due", Verdict: "approve", Plan: 1,
		Parts: []schedule.PartSpec{
			{Key: "R1", State: "accepted", Paths: []string{"internal/rag/extract.go"}, Commits: map[string]string{"repo": shaIncomplete}, Due: []string{"repo"}},
		},
	}
	mergeDueTask := schedule.Task{
		ID: "t-1353", Number: 1353, Repo: "repo", Branch: "main", State: "merge_due", Verdict: "approve", Plan: 1,
		Parts: []schedule.PartSpec{
			{Key: "R1", State: "accepted", Paths: []string{"pkg/pluginapi/memory.go"}, Commits: map[string]string{"repo": shaMergeDue}, Due: []string{"repo"}},
		},
	}
	transitiveReadyTask := schedule.Task{
		ID: "t-1340", Number: 1340, Repo: "repo", Branch: "main", State: "merge_due", Verdict: "approve", Plan: 1,
		Parts: []schedule.PartSpec{
			{Key: "R1", State: "accepted", Paths: []string{"plugins/github/main.go"}, Commits: map[string]string{"repo": shaTransitive}, Due: []string{"repo"}},
		},
	}
	selfTask := schedule.Task{
		ID: "t-1400", Number: 1400, Repo: "repo", Branch: "main", State: "results_due", Verdict: "approve", Plan: 1,
		Parts: []schedule.PartSpec{
			{Key: "R1", State: "accepted", Paths: []string{"pkg/self/r1.go"}, Commits: map[string]string{"repo": shaSelfR1}, Due: []string{"repo"}},
			{Key: "R2", State: "missing", Paths: []string{"pkg/self/r2.go"}},
		},
	}
	return stackGateTestFixture{
		repo:                      gitcheck.Repository{Key: "repo", Path: dir, Branch: "main"},
		mainHead:                  mainHead,
		shaIncomplete:             shaIncomplete,
		shaAllAcceptedResultsDue:  shaAllAcceptedResultsDue,
		shaMergeDue:               shaMergeDue,
		shaSelfR1:                 shaSelfR1,
		shaTransitiveOnIncomplete: shaTransitive,
		incompleteTask:            incompleteTask,
		allAcceptedResultsDueTask: allAcceptedResultsDueTask,
		checksDueTask:             checksDueTask,
		mergeDueTask:              mergeDueTask,
		transitiveReadyTask:       transitiveReadyTask,
		selfTask:                  selfTask,
		tasks: map[string]schedule.Task{
			"VRN-1288": incompleteTask,
			"VRN-1289": allAcceptedResultsDueTask,
			"VRN-1340": transitiveReadyTask,
			"VRN-1353": mergeDueTask,
			"VRN-1400": selfTask,
		},
	}
}

func (fx stackGateTestFixture) syncPart(t *testing.T, part schedule.Part, tasks map[string]schedule.Task) bool {
	t.Helper()
	db := &smartRoutingDB{
		dispatchReliabilityDB: dispatchReliabilityDB{dispatchTimeoutDB: dispatchTimeoutDB{t: t, statuses: map[int64]string{}}},
		idsByTask:             map[string]int64{part.Task: 1},
	}
	var launched bool
	sup := stackGateSupervisor{
		repo: fx.repo,
		reliabilitySupervisor: reliabilitySupervisor{start: func(row coordinator.Dispatch, _ coordinator.RunnerProfile) {
			db.statuses[row.ID] = coordinator.DispatchRunning
			launched = true
		}},
	}
	d := newStackGateDispatcher(db, sup)
	settings := dbgen.CoordinatorSetting{Mode: coordinator.ModeArmed, MaxParallel: 4, DefaultProfile: RouteProfileMedium}
	if _, err := d.SyncCompatible(t.Context(), dbgen.New(db), settings, []schedule.Part{part}, tasks, "refresh", 1); err != nil {
		t.Fatalf("SyncCompatible: %v", err)
	}
	return launched
}

func TestDispatchStackGateBlocksUnrelatedIncompleteForeignTask(t *testing.T) {
	fx := newStackGateTestFixture(t)
	mkPart := func(sb *schedule.StackBase, deps ...string) schedule.Part {
		return schedule.Part{
			Task: "VRN-1400", Part: "R2", Plan: 1, Repo: "repo", Branch: "main", State: "missing",
			Paths: []string{"pkg/self/r2.go"}, Depends: deps, StackBase: sb,
		}
	}

	if fx.syncPart(t, mkPart(&schedule.StackBase{Part: "VRN-1288:R1", SHA: fx.shaIncomplete}), fx.tasks) {
		t.Fatal("unrelated part stacked on results_due foreign task must be blocked")
	}
	if fx.syncPart(t, mkPart(&schedule.StackBase{Part: "VRN-1289:R1", SHA: fx.shaAllAcceptedResultsDue}), fx.tasks) {
		t.Fatal("unrelated part stacked on results_due foreign task with all accepted parts must still be blocked")
	}
	extra := []string{fx.shaIncomplete}
	if fx.syncPart(t, mkPart(&schedule.StackBase{Part: "R1", SHA: fx.shaSelfR1, ExtraParents: extra}, "R1"), fx.tasks) {
		t.Fatal("diamond stack containing results_due foreign extra parent without Depends must be blocked")
	}
	if fx.syncPart(t, mkPart(&schedule.StackBase{Part: "VRN-1340:R1", SHA: fx.shaTransitiveOnIncomplete}), fx.tasks) {
		t.Fatal("stack parent carrying transitive unmerged results_due foreign commit must be blocked")
	}
	checksTasks := map[string]schedule.Task{"VRN-1290": fx.checksDueTask, "VRN-1400": fx.selfTask}
	if fx.syncPart(t, mkPart(&schedule.StackBase{Part: "VRN-1290:R1", SHA: fx.shaIncomplete}), checksTasks) {
		t.Fatal("unrelated part stacked on checks_due foreign task must be blocked")
	}
}

func TestDispatchStackGateAllowsExplicitDependsAndMergeDueControls(t *testing.T) {
	fx := newStackGateTestFixture(t)
	mkPart := func(sb *schedule.StackBase, deps ...string) schedule.Part {
		return schedule.Part{
			Task: "VRN-1400", Part: "R2", Plan: 1, Repo: "repo", Branch: "main", State: "missing",
			Paths: []string{"pkg/self/r2.go"}, Depends: deps, StackBase: sb,
		}
	}

	if !fx.syncPart(t, mkPart(&schedule.StackBase{Part: "VRN-1288:R1", SHA: fx.shaIncomplete}, "VRN-1288:R1"), fx.tasks) {
		t.Fatal("explicit part Depends on results_due foreign part must allow dispatch")
	}
	if !fx.syncPart(t, mkPart(&schedule.StackBase{Part: "VRN-1288:R1", SHA: fx.shaIncomplete}, "VRN-1288"), fx.tasks) {
		t.Fatal("explicit task Depends on results_due foreign task must allow dispatch")
	}
	selfWithDep := fx.selfTask
	selfWithDep.Parts = slices.Clone(fx.selfTask.Parts)
	selfWithDep.Parts[0].Depends = []string{"VRN-1288:R1"}
	transitiveTasks := map[string]schedule.Task{
		"VRN-1288": fx.incompleteTask,
		"VRN-1400": selfWithDep,
	}
	if !fx.syncPart(t, mkPart(&schedule.StackBase{Part: "R1", SHA: fx.shaSelfR1, ExtraParents: []string{fx.shaIncomplete}}, "R1"), transitiveTasks) {
		t.Fatal("transitive explicit Depends through own R1 must allow dispatch")
	}
	if !fx.syncPart(t, mkPart(&schedule.StackBase{Part: "VRN-1353:R1", SHA: fx.shaMergeDue}), fx.tasks) {
		t.Fatal("accepted part of merge_due foreign task must remain allowed in stack")
	}
	if !fx.syncPart(t, mkPart(&schedule.StackBase{Part: "R1", SHA: fx.shaSelfR1}), fx.tasks) {
		t.Fatal("same-task accepted part in results_due must remain allowed in stack")
	}
}

func TestWorktreeStackExcludesUnrelatedIncompleteForeignParents(t *testing.T) {
	ctx := t.Context()
	fx := newStackGateTestFixture(t)
	extraBoth := []string{fx.shaIncomplete, fx.shaMergeDue}
	slices.Sort(extraBoth)
	rawSB := &schedule.StackBase{Part: "R1", SHA: fx.shaSelfR1, ExtraParents: extraBoth}
	unrelatedPart := schedule.Part{
		Task: "VRN-1400", Part: "R2", Plan: 1, Repo: "repo", Branch: "main", State: "missing",
		Depends: []string{"R1"},
	}

	stackSHA, err := materializeStackForPart(ctx, fx.repo, unrelatedPart, fx.selfTask, fx.tasks, rawSB)
	if err != nil {
		t.Fatalf("materializeStackForPart(unrelated): %v", err)
	}
	if fx.repo.Contains(ctx, fx.shaIncomplete, stackSHA) {
		t.Fatalf("materialized stack %s must NOT contain results_due foreign commit %s", stackSHA, fx.shaIncomplete)
	}
	if !fx.repo.Contains(ctx, fx.shaSelfR1, stackSHA) || !fx.repo.Contains(ctx, fx.shaMergeDue, stackSHA) {
		t.Fatalf("materialized stack %s must contain self R1 and merge_due parent", stackSHA)
	}

	extraTransitive := []string{fx.shaTransitiveOnIncomplete, fx.shaMergeDue}
	slices.Sort(extraTransitive)
	transitiveSB := &schedule.StackBase{Part: "R1", SHA: fx.shaSelfR1, ExtraParents: extraTransitive}
	cleanTransitiveSHA, err := materializeStackForPart(ctx, fx.repo, unrelatedPart, fx.selfTask, fx.tasks, transitiveSB)
	if err != nil {
		t.Fatalf("materializeStackForPart(transitive): %v", err)
	}
	if fx.repo.Contains(ctx, fx.shaIncomplete, cleanTransitiveSHA) || fx.repo.Contains(ctx, fx.shaTransitiveOnIncomplete, cleanTransitiveSHA) {
		t.Fatalf("materialized stack %s must exclude parent carrying unmerged results_due ancestor", cleanTransitiveSHA)
	}
	if cleanTransitiveSHA != stackSHA {
		t.Fatalf("cleanTransitiveSHA = %s, want %s", cleanTransitiveSHA, stackSHA)
	}

	unfilteredJoinSHA, err := MaterializeStack(ctx, fx.repo, rawSB)
	if err != nil {
		t.Fatalf("MaterializeStack(raw): %v", err)
	}
	pinnedBad := coordinator.Dispatch{
		TaskKey: "VRN-1400", PartKey: "R2", Repo: "repo",
		BaseRef: unfilteredJoinSHA, StackBasePart: "R1", StackBaseSHA: unfilteredJoinSHA,
	}
	if err := checkLaunchStackForPart(ctx, fx.repo, &pinnedBad, unrelatedPart, fx.selfTask, fx.tasks, rawSB); err == nil {
		t.Fatal("expected checkLaunchStackForPart to reject pinned join containing results_due foreign parent")
	}

	cleanRetry := coordinator.Dispatch{
		TaskKey: "VRN-1400", PartKey: "R2", Repo: "repo",
		StackBasePart: "R1", StackBaseSHA: fx.shaSelfR1,
	}
	if err := checkLaunchStackForPart(ctx, fx.repo, &cleanRetry, unrelatedPart, fx.selfTask, fx.tasks, rawSB); err != nil {
		t.Fatalf("checkLaunchStackForPart(clean retry): %v", err)
	}
	if cleanRetry.StackBaseSHA != stackSHA || cleanRetry.BaseRef != stackSHA {
		t.Fatalf("cleanRetry base = %+v, want %s", cleanRetry, stackSHA)
	}

	foreignPrimarySB := &schedule.StackBase{Part: "VRN-1288:R1", SHA: fx.shaIncomplete}
	if _, err := materializeStackForPart(ctx, fx.repo, unrelatedPart, fx.selfTask, fx.tasks, foreignPrimarySB); err == nil {
		t.Fatal("expected materializeStackForPart to reject unrelated results_due primary parent")
	}
}

func TestWorktreeStackIncludesExplicitDepAndMergeDueControls(t *testing.T) {
	ctx := t.Context()
	fx := newStackGateTestFixture(t)
	extraBoth := []string{fx.shaIncomplete, fx.shaMergeDue}
	slices.Sort(extraBoth)
	rawSB := &schedule.StackBase{Part: "R1", SHA: fx.shaSelfR1, ExtraParents: extraBoth}
	unfilteredJoinSHA, err := MaterializeStack(ctx, fx.repo, rawSB)
	if err != nil {
		t.Fatalf("MaterializeStack(raw): %v", err)
	}

	depPart := schedule.Part{
		Task: "VRN-1400", Part: "R2", Plan: 1, Repo: "repo", Branch: "main", State: "missing",
		Depends: []string{"R1", "VRN-1288:R1"},
	}
	depStackSHA, err := materializeStackForPart(ctx, fx.repo, depPart, fx.selfTask, fx.tasks, rawSB)
	if err != nil || depStackSHA != unfilteredJoinSHA {
		t.Fatalf("explicit-dep stack = (%s, %v), want (%s, nil)", depStackSHA, err, unfilteredJoinSHA)
	}
	if !fx.repo.Contains(ctx, fx.shaIncomplete, depStackSHA) || !fx.repo.Contains(ctx, fx.shaMergeDue, depStackSHA) {
		t.Fatalf("explicit-dep stack %s must include both %s and %s", depStackSHA, fx.shaIncomplete, fx.shaMergeDue)
	}

	readyIncomplete := fx.incompleteTask
	readyIncomplete.State = "merge_due"
	readyIncomplete.Parts = readyIncomplete.Parts[:1]
	readyTasks := map[string]schedule.Task{
		"VRN-1288": readyIncomplete,
		"VRN-1353": fx.mergeDueTask,
		"VRN-1400": fx.selfTask,
	}
	unrelatedPart := schedule.Part{
		Task: "VRN-1400", Part: "R2", Plan: 1, Repo: "repo", Branch: "main", State: "missing",
		Depends: []string{"R1"},
	}
	readyStackSHA, err := materializeStackForPart(ctx, fx.repo, unrelatedPart, fx.selfTask, readyTasks, rawSB)
	if err != nil || readyStackSHA != unfilteredJoinSHA || !fx.repo.Contains(ctx, fx.shaIncomplete, readyStackSHA) {
		t.Fatalf("merge_due stack = (%s, %v), want full join %s", readyStackSHA, err, unfilteredJoinSHA)
	}
}
