package coordination_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/orchestration/coordination"
	"vernier/internal/openspec"
	"vernier/internal/schedule"
)

func TestRecoveryAndNewDispatchShareAdmissionMatrix(t *testing.T) {
	root := initTestGitRepo(t)
	git := func(args ...string) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir = root
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "removed.go"), []byte("package sample\n"), 0600); err != nil {
		t.Fatal(err)
	}
	git("add", "removed.go")
	git("-c", "user.name=Tester", "-c", "user.email=t@example.com", "commit", "-m", "add old path")
	git("rm", "removed.go")
	git("-c", "user.name=Tester", "-c", "user.email=t@example.com", "commit", "-m", "remove old path")

	cases := []struct {
		name, wait, recovery string
		mutate               func(*schedule.Snapshot, *dbgen.CoordinatorDispatch)
	}{
		{name: "eligible"},
		{name: "dependency", wait: "dependency", recovery: "dependency", mutate: func(s *schedule.Snapshot, _ *dbgen.CoordinatorDispatch) {
			s.Tasks[0].Parts[0].Depends = []string{"R2"}
		}},
		{name: "OpenSpec", wait: "openspec_not_ready", recovery: "openspec_not_ready", mutate: func(s *schedule.Snapshot, _ *dbgen.CoordinatorDispatch) {
			task := &s.Tasks[0]
			task.Parts[1].Paths = []string{"openspec/architecture.yaml"}
			task.Request = 5
			task.History = []schedule.Review{{ID: 5, Plan: 2, OpenSpec: &openspec.Bundle{Files: []openspec.File{{Path: task.Parts[1].Paths[0]}}}}}
		}},
		{name: "drift", wait: "plan_path_drift", recovery: "plan_path_drift", mutate: func(s *schedule.Snapshot, _ *dbgen.CoordinatorDispatch) {
			s.Tasks[0].Parts[0].Paths = []string{"removed.go"}
		}},
		{name: "active path", wait: "path_conflict", recovery: "path_conflict", mutate: func(s *schedule.Snapshot, _ *dbgen.CoordinatorDispatch) {
			s.Tasks[1].Parts[0].Paths = []string{"src.go"}
			s.Tasks[1].Runs = []schedule.Run{{ID: 1, Plan: 1, Part: "R1", Holder: "busy"}}
		}},
		{name: "L3", wait: "critical_l3", recovery: "critical_l3", mutate: func(s *schedule.Snapshot, _ *dbgen.CoordinatorDispatch) {
			s.Tasks[0].Parts[0].Critical = &schedule.CriticalRef{Status: "pending", Letter: 12}
		}},
		{name: "branch mismatch", wait: "branch_mismatch", recovery: "branch_mismatch", mutate: func(s *schedule.Snapshot, _ *dbgen.CoordinatorDispatch) {
			s.ActiveBranch = "feat/checkout-flow"
		}},
		{name: "changed plan", recovery: "dispatch_outdated", mutate: func(_ *schedule.Snapshot, prev *dbgen.CoordinatorDispatch) {
			prev.PlanVersion = 1
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			snap := schedule.Snapshot{
				Repos: map[string]schedule.Repo{"repo": {Path: root, Branch: "main"}},
				Tasks: []schedule.Task{
					{ID: "target", Number: 1, Repo: "repo", Branch: "main", State: "results_due", Verdict: "approve", Plan: 2,
						Parts: []schedule.PartSpec{{Key: "R1", State: "missing", Paths: []string{"src.go"}}, {Key: "R2", State: "missing", Paths: []string{"other.go"}}}},
					{ID: "other", Number: 2, Repo: "repo", Branch: "main", State: "results_due", Verdict: "approve", Plan: 1,
						Parts: []schedule.PartSpec{{Key: "R1", State: "missing", Paths: []string{"unrelated.go"}}}},
				},
			}
			prev := dbgen.CoordinatorDispatch{TaskKey: "VRN-1", PartKey: "R1", PlanVersion: 2, Repo: "repo"}
			if tc.mutate != nil {
				tc.mutate(&snap, &prev)
			}
			report := schedule.Build(t.Context(), snap, "", schedule.Options{})
			if tc.wait == "" {
				if !slices.ContainsFunc(report.Compatible, func(p schedule.Part) bool { return p.Task == prev.TaskKey && p.Part == prev.PartKey }) {
					t.Fatalf("new dispatch was not selected: %+v", report)
				}
			} else if !slices.ContainsFunc(report.Waiting, func(w schedule.Waiting) bool {
				return w.Task == prev.TaskKey && w.Part == prev.PartKey && w.Reasons[0].Code == tc.wait
			}) {
				t.Fatalf("new dispatch has no %s blocker: %+v", tc.wait, report)
			}
			admission, err := schedule.Assess(t.Context(), snap, "", schedule.Options{})
			if err != nil {
				t.Fatal(err)
			}
			_, got := coordination.NewRecoveryEligibility(snap, admission, nil).Check(prev)
			if got != tc.recovery {
				t.Fatalf("recovery refusal = %q, want %q", got, tc.recovery)
			}
		})
	}
}

func TestRecoveryResumesInterruptedP2BeforeNewP0WithExhaustedWave(t *testing.T) {
	f, _, _ := newSupervisorFixture(t)
	ctx := t.Context()
	// Keep background coordinator refreshes from racing with task and dispatch seeding.
	f.app.coordination().StopCoordinator()
	q := dbgen.New(f.app.db)
	interrupted := f.createApprovedTask(t, "P2 · interrupted", []string{"pkg/a.go"})
	interruptedKey := lookupRecoveryTaskKey(t, ctx, f.app, interrupted)
	newTask := f.createApprovedTask(t, "P0 · new", []string{"pkg/a.go"})
	newKey := lookupRecoveryTaskKey(t, ctx, f.app, newTask)
	worktree, branch, _ := mustCreateTestWorktree(t, f.app, interruptedKey)
	prior := seedInterruptedDispatch(t, ctx, q, interrupted, interruptedKey, "P2 · interrupted", 2, worktree, branch, "existing-session", false, 0)
	if err := q.CoordinatorEnsureSettings(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := q.CoordinatorUpdateSettings(ctx, dbgen.CoordinatorUpdateSettingsParams{
		Mode: coordinator.ModeArmed, MaxParallel: 1, WaveBudget: 1, DefaultProfile: "agy",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := q.CoordinatorIncrementWaveUsed(ctx); err != nil {
		t.Fatal(err)
	}
	sup := &recordingResumeSupervisor{}
	f.app.coordination().SetCoordinatorConfigDir(f.cfgDir)
	f.app.coordination().SetCoordinatorSupervisor(sup)
	allowRecoveryProfiles(f.app, "agy")
	engine := f.app.coordination().CoordinatorEngine()
	_, report, err := engine.BuildScheduleSnapshot(ctx)
	if err != nil || len(report.Compatible) != 1 || report.Compatible[0].Task != newKey {
		t.Fatalf("ordinary MWIS should select P0: %+v, %v", report, err)
	}
	engine.AutoResumeInterruptedDispatches(ctx)
	list := sup.resumedList()
	started, _ := sup.counts()
	if len(list) != 1 || list[0].TaskKey != interruptedKey || list[0].ProviderSessionID != prior.ProviderSessionID || started != 0 {
		t.Fatalf("expected P2 to resume ahead of P0: started=%d resumed=%+v", started, list)
	}
	settings, err := q.CoordinatorGetSettings(ctx)
	if err != nil || settings.WaveUsed != 1 {
		t.Fatalf("recovery changed wave accounting: %+v, %v", settings, err)
	}
}

func TestRecoveryEligibilityLoadScheduleSnapshotPropagatesActiveBranch(t *testing.T) {
	f, _, _ := newSupervisorFixture(t)
	ctx := t.Context()

	devTaskID := f.createApprovedTask(t, "Task on base branch", []string{"pkg/dev.go"})
	devTaskKey := lookupRecoveryTaskKey(t, ctx, f.app, devTaskID)

	branchesFor(f.app).SetBranchMirror(branchesFor(f.app).BaseBranch(), "feat/checkout-flow")
	snap, report, err := f.app.coordination().CoordinatorEngine().BuildScheduleSnapshot(ctx)
	if err != nil {
		t.Fatalf("buildScheduleSnapshot: %v", err)
	}
	if snap.ActiveBranch != "feat/checkout-flow" {
		t.Fatalf("snap.ActiveBranch = %q, want feat/checkout-flow", snap.ActiveBranch)
	}
	if slices.ContainsFunc(report.Compatible, func(p schedule.Part) bool { return p.Task == devTaskKey }) {
		t.Fatalf("task %s from base branch must not be compatible when active branch is feat/checkout-flow: %+v", devTaskKey, report.Compatible)
	}
	if !slices.ContainsFunc(report.Waiting, func(w schedule.Waiting) bool {
		return w.Task == devTaskKey && len(w.Reasons) > 0 && w.Reasons[0].Code == "branch_mismatch"
	}) {
		t.Fatalf("expected %s in waiting with branch_mismatch, got %+v", devTaskKey, report.Waiting)
	}
}

const generatedDBPath = "internal/desk/dbgen/query.sql.go"
