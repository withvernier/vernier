package coord

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
	"vernier/internal/gitcheck"
	"vernier/internal/schedule"
)

func TestPendingDispatchStackAndPaths(t *testing.T) {
	d := Dispatcher{}
	const validUUID = "11111111-1111-1111-1111-111111111111"
	part := schedule.Part{Task: "VRN-1", Part: "R2", Plan: 3, Paths: []string{"a.go"}, StackBase: &schedule.StackBase{Part: "R1", Branch: "stack", SHA: "base"}}
	task := schedule.Task{ID: validUUID, Branch: "main"}
	row := d.buildPendingDispatchParams(task, part, "runner", "refresh", 5)
	if row.TaskID == nil || *row.TaskID != validUUID || row.BaseRef != "stack" || row.StackBaseSha != "base" || row.PlanVersion != 3 || string(row.Paths) != "[\"a.go\"]" {
		t.Fatalf("pending row = %+v", row)
	}
	part.StackBase.Branch = ""
	if got := d.buildPendingDispatchParams(task, part, "runner", "refresh", 5); got.BaseRef != "base" {
		t.Fatalf("stack SHA fallback = %q", got.BaseRef)
	}
	if got := d.buildPendingDispatchParams(schedule.Task{ID: "not-a-uuid", Branch: "main"}, part, "runner", "refresh", 5); got.TaskID != nil {
		t.Fatalf("unexpected non-UUID task id = %q", *got.TaskID)
	}
}

func TestDispatchProjectionMalformedPaths(t *testing.T) {
	var reported bool
	got := MapDispatchRow(dbgen.CoordinatorDispatch{ID: 5, Paths: []byte("{")}, func(_ string, err error, _ ...error) { reported = err != nil })
	if !reported || got.ID != 5 || got.Paths == nil || len(got.Paths) != 0 {
		t.Fatalf("dispatch = %+v, reported = %v", got, reported)
	}
}

func TestRoutingPolicyConfigLoading(t *testing.T) {
	for raw, want := range map[string]string{
		"":       coordinator.RoutingPolicyAuto,
		"auto":   coordinator.RoutingPolicyAuto,
		" AUTO ": coordinator.RoutingPolicyAuto,
		"fixed":  coordinator.RoutingPolicyFixed,
		"FIXED":  coordinator.RoutingPolicyFixed,
	} {
		got, ok := coordinator.NormalizeRoutingPolicy(raw)
		if !ok || got != want {
			t.Fatalf("NormalizeRoutingPolicy(%q) = (%q, %v), want (%q, true)", raw, got, ok, want)
		}
	}
	if _, ok := coordinator.NormalizeRoutingPolicy("dynamic"); ok {
		t.Fatal("expected invalid routing_policy to be rejected")
	}

	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	writeCfg := func(path, body string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	coordPath := filepath.Join(dir, coordinator.CoordinatorConfigFilename)
	writeCfg(coordPath, "mode: armed\nrouting_policy: fixed\nprojects:\n  proj-a:\n    routing_policy: auto\n")
	projPath := filepath.Join(dir, "project.yaml")
	writeCfg(projPath, "routing_policy: fixed\n")

	if _, err := coordinator.LoadCoordinatorConfig(coordinator.LoadOptions{
		ConfigDir:         dir,
		ProjectKey:        "proj-a",
		ProjectConfigPath: projPath,
		Environ:           func() []string { return []string{"VRN_COORDINATOR_ROUTING_POLICY=auto"} },
	}); err != nil {
		t.Fatalf("LoadCoordinatorConfig with routing_policy failed: %v", err)
	}

	if got, err := coordinator.LoadRoutingPolicy(coordinator.LoadOptions{ConfigDir: dir}); err != nil || got != coordinator.RoutingPolicyFixed {
		t.Fatalf("global LoadRoutingPolicy = (%q, %v), want fixed", got, err)
	}
	if got, err := coordinator.LoadRoutingPolicy(coordinator.LoadOptions{ConfigDir: dir, ProjectKey: "proj-a"}); err != nil || got != coordinator.RoutingPolicyAuto {
		t.Fatalf("project-map LoadRoutingPolicy = (%q, %v), want auto", got, err)
	}
	if got, err := coordinator.LoadRoutingPolicy(coordinator.LoadOptions{ConfigDir: dir, ProjectKey: "proj-a", ProjectConfigPath: projPath}); err != nil || got != coordinator.RoutingPolicyFixed {
		t.Fatalf("project-file LoadRoutingPolicy = (%q, %v), want fixed", got, err)
	}
	if got, err := coordinator.LoadRoutingPolicy(coordinator.LoadOptions{
		ConfigDir:         dir,
		ProjectKey:        "proj-a",
		ProjectConfigPath: projPath,
		Environ:           func() []string { return []string{"VRN_COORDINATOR_ROUTING_POLICY=auto"} },
	}); err != nil || got != coordinator.RoutingPolicyAuto {
		t.Fatalf("env LoadRoutingPolicy = (%q, %v), want auto", got, err)
	}

	writeCfg(coordPath, "mode: armed\nrouting_policy: invalid\n")
	if _, err := coordinator.LoadCoordinatorConfig(coordinator.LoadOptions{ConfigDir: dir}); err == nil {
		t.Fatal("expected LoadCoordinatorConfig to reject invalid routing_policy")
	}
	if _, err := coordinator.LoadRoutingPolicy(coordinator.LoadOptions{ConfigDir: dir}); err == nil {
		t.Fatal("expected LoadRoutingPolicy to reject invalid routing_policy")
	}
}

func TestDispatchRoutingTiers(t *testing.T) {
	cases := []struct {
		name        string
		part        schedule.Part
		task        schedule.Task
		failedCount int64
		want        string
	}{
		{
			name: "docs path",
			part: schedule.Part{Title: "update guide", Paths: []string{"docs/guide.md"}},
			want: RouteProfileFast,
		},
		{
			name: "docs title",
			part: schedule.Part{Title: "docs: explain routing", Paths: []string{"internal/desk/coord/dispatch.go"}},
			want: RouteProfileFast,
		},
		{
			name: "small test only",
			part: schedule.Part{Title: "test: add unit test", Paths: []string{"internal/desk/coord/dispatch_test.go"}},
			want: RouteProfileFast,
		},
		{
			name: "small single code file",
			part: schedule.Part{Title: "fix: button label", Paths: []string{"web/src/Button.tsx"}},
			want: RouteProfileFast,
		},
		{
			name: "default multi-file code change",
			part: schedule.Part{
				Title: "feat: add handler",
				Paths: []string{
					"internal/desk/coord/dispatch.go",
					"internal/desk/coord/dispatch_reliability.go",
					"internal/desk/coord/approve.go",
					"internal/desk/coord/state.go",
				},
			},
			want: RouteProfileMedium,
		},
		{
			name: "a3 sql migration",
			part: schedule.Part{Title: "feat: schema", Paths: []string{"internal/desk/sql/migrations/001.sql"}},
			want: RouteProfileHigh,
		},
		{
			name: "a3 security path",
			part: schedule.Part{Title: "fix: acl", Paths: []string{"internal/security/acl.go"}},
			want: RouteProfileHigh,
		},
		{
			name: "a2 adr beats docs",
			part: schedule.Part{Title: "docs: record decision", Paths: []string{"docs/adr/001-routing.md"}},
			want: RouteProfileHigh,
		},
		{
			name: "a2 openspec contract",
			part: schedule.Part{Title: "docs: update spec", Paths: []string{"openspec/specs/coord.md"}},
			want: RouteProfileHigh,
		},
		{
			name:        "retry escalates docs to high",
			part:        schedule.Part{Title: "docs: update guide", Paths: []string{"docs/guide.md"}},
			failedCount: 1,
			want:        RouteProfileHigh,
		},
		{
			name: "returned state escalates to high",
			part: schedule.Part{Title: "feat: handler", State: "returned", Paths: []string{"internal/desk/coord/dispatch.go"}},
			want: RouteProfileHigh,
		},
		{
			name: "critical task kind escalates to high",
			part: schedule.Part{Title: "fix: hotfix", Paths: []string{"internal/desk/coord/dispatch.go"}},
			task: schedule.Task{Kind: "critical"},
			want: RouteProfileHigh,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			workload := ClassifyReliabilityWorkload(tc.part.Paths, tc.part.Title, nil)
			if got := selectSmartRouteTier(tc.part, tc.task, workload, tc.failedCount); got != tc.want {
				t.Fatalf("selectSmartRouteTier = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestDispatchRoutingPolicyAutoAndFixed(t *testing.T) {
	parts := []schedule.Part{
		{Task: "T-DOCS", Part: "R1", Repo: "repo", Title: "docs: update guide", Paths: []string{"docs/guide.md"}},
		{Task: "T-NORM", Part: "R1", Repo: "repo", Title: "feat: add logic", Paths: []string{
			"internal/desk/coord/dispatch.go",
			"internal/desk/coord/dispatch_reliability.go",
			"internal/desk/coord/approve.go",
			"internal/desk/coord/state.go",
		}},
		{Task: "T-A3", Part: "R1", Repo: "repo", Title: "fix: migration", Paths: []string{"internal/desk/sql/migrations/010.sql"}},
		{Task: "T-RETRY", Part: "R1", Repo: "repo", Title: "feat: retry me", Paths: []string{"internal/desk/coord/dispatch.go"}},
	}

	run := func(policy string, runners coordinator.RunnersConfig) []string {
		t.Helper()
		db := &smartRoutingDB{
			dispatchReliabilityDB: dispatchReliabilityDB{
				dispatchTimeoutDB: dispatchTimeoutDB{t: t, statuses: make(map[int64]string)},
			},
			failedByTask: map[string]int64{"T-RETRY": 1},
			idsByTask:    map[string]int64{"T-DOCS": 1, "T-NORM": 2, "T-A3": 3, "T-RETRY": 4},
		}
		var launched []string
		d := Dispatcher{
			RoutingPolicy: policy,
			Runtime:       &smartRoutingRuntime{},
			Runners:       runners,
			Supervisor: reliabilitySupervisor{start: func(row coordinator.Dispatch, _ coordinator.RunnerProfile) {
				db.statuses[row.ID] = coordinator.DispatchRunning
				launched = append(launched, row.TaskKey+":"+row.ProfileID)
			}},
		}
		settings := dbgen.CoordinatorSetting{Mode: coordinator.ModeArmed, MaxParallel: 10, DefaultProfile: RouteProfileMedium}
		changed, err := d.SyncCompatible(t.Context(), dbgen.New(db), settings, parts, nil, "refresh", 1)
		if !changed || err != nil {
			t.Fatalf("SyncCompatible(%s) changed=%v err=%v", policy, changed, err)
		}
		return launched
	}

	agyRunners := coordinator.RunnersConfig{
		DefaultProfile: RouteProfileMedium,
		Profiles: map[string]coordinator.RunnerProfile{
			RouteProfileFast:   {Binary: "agy"},
			RouteProfileMedium: {Binary: "agy"},
			RouteProfileHigh:   {Binary: "agy"},
		},
	}
	gotAuto := run(coordinator.RoutingPolicyAuto, agyRunners)
	wantAuto := []string{"T-DOCS:agy-fast", "T-NORM:agy-medium", "T-A3:agy-high", "T-RETRY:agy-high"}
	if !slices.Equal(gotAuto, wantAuto) {
		t.Fatalf("auto routing = %v, want %v", gotAuto, wantAuto)
	}

	gotFixed := run(coordinator.RoutingPolicyFixed, agyRunners)
	wantFixed := []string{"T-DOCS:agy-medium", "T-NORM:agy-medium", "T-A3:agy-medium", "T-RETRY:agy-medium"}
	if !slices.Equal(gotFixed, wantFixed) {
		t.Fatalf("fixed routing = %v, want %v", gotFixed, wantFixed)
	}

	// Fallback to default when tier profiles are missing.
	onlyMedium := coordinator.RunnersConfig{
		DefaultProfile: RouteProfileMedium,
		Profiles:       map[string]coordinator.RunnerProfile{RouteProfileMedium: {Binary: "agy"}},
	}
	gotFallback := run(coordinator.RoutingPolicyAuto, onlyMedium)
	if !slices.Equal(gotFallback, wantFixed) {
		t.Fatalf("fallback routing = %v, want %v", gotFallback, wantFixed)
	}
}

func TestDispatchReliabilitySkillSHASoftDecay(t *testing.T) {
	t.Run("old skill qualifies with soft decay when enough samples exist", func(t *testing.T) {
		runtime := &dispatchReliabilityRuntime{
			t:     t,
			skill: "current",
			history: func(asOf time.Time) []ReliabilityObservation {
				// 16 recent observations from old SkillSHA * 0.5 decay = 8.0 >= HedwigMinRecentDecidedParts.
				return dispatchHistoryRows("learned", "old", asOf, 16)
			},
		}
		settings := dbgen.CoordinatorSetting{Mode: coordinator.ModeArmed, MaxParallel: 1}
		_, launches := syncReliabilityDispatches(t, runtime, "", settings, []schedule.Part{reliabilityWorker("first")})
		if !slices.Equal(launches, []string{"learned:learned-cli"}) {
			t.Fatalf("launches = %v, want [learned:learned-cli]", launches)
		}
	})

	t.Run("mixed current and old skill combine smoothly", func(t *testing.T) {
		runtime := &dispatchReliabilityRuntime{
			t:     t,
			skill: "current",
			history: func(asOf time.Time) []ReliabilityObservation {
				// 5 current (weight 5.0) + 6 old (weight 3.0) = 8.0 >= HedwigMinRecentDecidedParts.
				cur := dispatchHistoryRows("learned", "current", asOf, 5)
				old := dispatchHistoryRows("learned", "old", asOf, 6)
				for i := range old {
					old[i].ID = "old-" + old[i].ID
				}
				return append(cur, old...)
			},
		}
		settings := dbgen.CoordinatorSetting{Mode: coordinator.ModeArmed, MaxParallel: 1}
		_, launches := syncReliabilityDispatches(t, runtime, "", settings, []schedule.Part{reliabilityWorker("first")})
		if !slices.Equal(launches, []string{"learned:learned-cli"}) {
			t.Fatalf("launches = %v, want [learned:learned-cli]", launches)
		}
	})

	t.Run("auto routing policy enables recommendations in armed mode even with default_profile", func(t *testing.T) {
		runtime := &dispatchReliabilityRuntime{t: t, skill: "current", history: supportedDispatchHistory}
		db := &dispatchReliabilityDB{dispatchTimeoutDB: dispatchTimeoutDB{t: t, statuses: make(map[int64]string)}}
		var launches []string
		d := Dispatcher{
			RoutingPolicy: coordinator.RoutingPolicyAuto,
			Runtime:       runtime,
			Runners: coordinator.RunnersConfig{
				DefaultProfile: "explicit",
				Profiles: map[string]coordinator.RunnerProfile{
					"learned":  {Binary: "learned-cli"},
					"explicit": {Binary: "explicit-cli"},
				},
			},
			Supervisor: reliabilitySupervisor{start: func(row coordinator.Dispatch, prof coordinator.RunnerProfile) {
				db.statuses[row.ID] = coordinator.DispatchRunning
				launches = append(launches, row.ProfileID+":"+prof.Binary)
			}},
		}
		settings := dbgen.CoordinatorSetting{Mode: coordinator.ModeArmed, MaxParallel: 1, DefaultProfile: "explicit"}
		if _, err := d.SyncCompatible(t.Context(), dbgen.New(db), settings, []schedule.Part{reliabilityWorker("first")}, nil, "refresh", 1); err != nil {
			t.Fatalf("SyncCompatible: %v", err)
		}
		if !slices.Equal(launches, []string{"learned:learned-cli"}) {
			t.Fatalf("launches = %v, want [learned:learned-cli]", launches)
		}
	})
}

type smartRoutingRuntime struct {
	dispatchTimeoutRuntime
}

func (*smartRoutingRuntime) ProjectKey() string { return "repo" }
func (*smartRoutingRuntime) RetryCap() int      { return 2 }
func (*smartRoutingRuntime) LookPath(binary string) (string, error) {
	if binary == "agy" {
		return "/bin/agy", nil
	}
	return "", exec.ErrNotFound
}

type smartRoutingDB struct {
	dispatchReliabilityDB
	failedByTask map[string]int64
	idsByTask    map[string]int64
}

func (db *smartRoutingDB) Query(ctx context.Context, sql string, _ ...any) (pgx.Rows, error) {
	if !strings.HasPrefix(sql, "-- name: CoordinatorListActiveDispatches ") {
		db.t.Fatalf("unexpected query %q", sql)
	}
	return &planSupersedeRows{}, ctx.Err()
}

func (db *smartRoutingDB) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	if strings.HasPrefix(sql, "-- name: CoordinatorCountFailedForPlan ") {
		taskKey := args[0].(string)
		return dispatchTimeoutRow(func(dest ...any) error {
			*dest[0].(*int64) = db.failedByTask[taskKey]
			return nil
		})
	}
	if strings.HasPrefix(sql, "-- name: CoordinatorUpsertPendingDispatch ") {
		taskKey := args[1].(string)
		profile := args[7].(string)
		id := db.idsByTask[taskKey]
		return dispatchTimeoutRow(func(dest ...any) error {
			if db.statuses[id] == "" {
				db.statuses[id] = coordinator.DispatchPendingConfirm
			}
			db.upserts = append(db.upserts, profile)
			*dest[0].(*int64) = id
			*dest[2].(*string) = taskKey
			*dest[8].(*string) = profile
			*dest[10].(*string) = db.statuses[id]
			return nil
		})
	}
	if strings.HasPrefix(sql, "-- name: CoordinatorApproveDispatch ") {
		id := args[0].(int64)
		profile := args[1].(string)
		var taskKey string
		for k, v := range db.idsByTask {
			if v == id {
				taskKey = k
				break
			}
		}
		return dispatchTimeoutRow(func(dest ...any) error {
			db.approvals++
			db.statuses[id] = coordinator.DispatchQueued
			*dest[0].(*int64) = id
			*dest[2].(*string) = taskKey
			*dest[8].(*string) = profile
			*dest[10].(*string) = db.statuses[id]
			return nil
		})
	}
	return db.dispatchReliabilityDB.QueryRow(ctx, sql, args...)
}

type stackGateSupervisor struct {
	reliabilitySupervisor
	repo gitcheck.Repository
}

func (s stackGateSupervisor) ResolveDispatchRepo(string) (gitcheck.Repository, error) {
	return s.repo, nil
}

func newStackGateDispatcher(db *smartRoutingDB, sup Supervisor) Dispatcher {
	return Dispatcher{
		RoutingPolicy: coordinator.RoutingPolicyFixed,
		Runtime:       &smartRoutingRuntime{},
		Runners: coordinator.RunnersConfig{
			DefaultProfile: RouteProfileMedium,
			Profiles:       map[string]coordinator.RunnerProfile{RouteProfileMedium: {Binary: "agy"}},
		},
		Supervisor: sup,
	}
}

func TestSyncCompatibleBlocksReturnedCrossTaskIncompleteStackVRN1306R1(t *testing.T) {
	shaR5 := strings.Repeat("a", 40)
	run := func(depTask schedule.Task, part schedule.Part) []string {
		t.Helper()
		db := &smartRoutingDB{
			dispatchReliabilityDB: dispatchReliabilityDB{dispatchTimeoutDB: dispatchTimeoutDB{t: t, statuses: map[int64]string{}}},
			idsByTask:             map[string]int64{"VRN-1306": 1, "VRN-1400": 2},
		}
		var launched []string
		d := newStackGateDispatcher(db, reliabilitySupervisor{start: func(row coordinator.Dispatch, _ coordinator.RunnerProfile) {
			db.statuses[row.ID] = coordinator.DispatchRunning
			launched = append(launched, row.TaskKey)
		}})
		taskByKey := map[string]schedule.Task{
			"VRN-1302": depTask,
			"VRN-1306": {
				ID: "t-1306", Number: 1306, Repo: "repo", Branch: "main", State: "results_due", Verdict: "approve", Plan: 1,
				Parts:   []schedule.PartSpec{{Key: "R1", State: part.State, Paths: part.Paths}},
				History: []schedule.Review{{ID: 3629, Plan: 1, Key: "R1", Decision: "return", Checkout: &schedule.Checkout{Branch: "coord/vrn-1306-r1", Base: shaR5}}},
			},
			"VRN-1400": {ID: "t-1400", Number: 1400, Repo: "repo", Branch: "main", State: "results_due", Verdict: "approve", Plan: 1},
		}
		parts := []schedule.Part{
			part,
			{Task: "VRN-1400", Part: "R1", Plan: 1, Repo: "repo", Branch: "main", State: "missing", Paths: []string{"pkg/control.go"}},
		}
		settings := dbgen.CoordinatorSetting{Mode: coordinator.ModeArmed, MaxParallel: 4, DefaultProfile: RouteProfileMedium}
		if _, err := d.SyncCompatible(t.Context(), dbgen.New(db), settings, parts, taskByKey, "refresh", 1); err != nil {
			t.Fatalf("SyncCompatible: %v", err)
		}
		return launched
	}

	incompleteDep := schedule.Task{
		ID: "t-1302", Number: 1302, Repo: "repo", Branch: "main", State: "results_due", Verdict: "approve", Plan: 1,
		Parts: []schedule.PartSpec{{Key: "R3", State: "missing"}, {Key: "R5", State: "accepted", Commits: map[string]string{"repo": shaR5}}, {Key: "R6", State: "missing"}},
	}
	returnedStacked := schedule.Part{
		Task: "VRN-1306", Part: "R1", Plan: 1, Repo: "repo", Branch: "main", State: "returned",
		Paths:     []string{"internal/coordinator/runner_process.go"},
		StackBase: &schedule.StackBase{Part: "VRN-1302:R5", SHA: shaR5},
	}
	if got := run(incompleteDep, returnedStacked); !slices.Equal(got, []string{"VRN-1400"}) {
		t.Fatalf("incomplete dep launches = %v, want only control [VRN-1400]", got)
	}
	readyDep := incompleteDep
	readyDep.State = "merge_due"
	readyDep.Parts = []schedule.PartSpec{{Key: "R3", State: "accepted"}, {Key: "R5", State: "accepted", Commits: map[string]string{"repo": shaR5}}, {Key: "R6", State: "accepted"}}
	if got := run(readyDep, returnedStacked); !slices.Equal(got, []string{"VRN-1306", "VRN-1400"}) {
		t.Fatalf("merge_due dep launches = %v, want [VRN-1306 VRN-1400]", got)
	}
	mergedPart := returnedStacked
	mergedPart.StackBase = nil
	if got := run(incompleteDep, mergedPart); !slices.Equal(got, []string{"VRN-1306", "VRN-1400"}) {
		t.Fatalf("merged dep (nil StackBase) launches = %v, want [VRN-1306 VRN-1400]", got)
	}
}

func initStackGateTestRepo(t *testing.T) (gitcheck.Repository, string, string, string) {
	t.Helper()
	ctx, repoDir := t.Context(), t.TempDir()
	runGit := func(args ...string) string {
		t.Helper()
		out, err := exec.CommandContext(ctx, "git", append([]string{"-C", repoDir}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	commit := func(rel, body string) string {
		t.Helper()
		full := filepath.Join(repoDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		runGit("add", rel)
		runGit("commit", "-m", "edit "+rel)
		return runGit("rev-parse", "HEAD")
	}
	runGit("init", "-b", "main")
	runGit("config", "user.name", "Test")
	runGit("config", "user.email", "test@example.com")
	commit("go.mod", "module vernier\n")
	commit("retry.go", "package client\nfunc Retry() int { return 1 }\n")
	m0 := runGit("rev-parse", "main")
	runGit("checkout", "-b", "feat/r2", m0)
	shaR2 := commit("go.mod", "module vernier\n// r2\n")
	runGit("checkout", "-b", "feat/other", m0)
	shaOther := commit("other.go", "package client\n")
	runGit("checkout", "main")
	m1 := commit("retry.go", "package client\nfunc Retry() int { return 2 }\n")
	return gitcheck.Repository{Key: "repo", Path: repoDir, Branch: "main"}, shaR2, shaOther, m1
}

func TestSyncCompatibleBlocksStaleStackBaseAgainstMainVRN1288R3(t *testing.T) {
	ctx := t.Context()
	repo, shaR2, shaOther, m1 := initStackGateTestRepo(t)
	task := schedule.Task{
		ID: "t-1288", Number: 1288, Repo: "repo", Branch: "main", State: "results_due", Verdict: "approve", Plan: 1,
		Parts: []schedule.PartSpec{
			{Key: "R2", State: "accepted", Paths: []string{"go.mod"}, Commits: map[string]string{"repo": shaR2}},
			{Key: "R3", State: "returned", Paths: []string{"go.mod", "retry.go"}, Depends: []string{"R2"}},
		},
	}
	syncOne := func(part schedule.Part) (launched bool, baseRef string) {
		t.Helper()
		db := &smartRoutingDB{
			dispatchReliabilityDB: dispatchReliabilityDB{dispatchTimeoutDB: dispatchTimeoutDB{t: t, statuses: map[int64]string{}}},
			idsByTask:             map[string]int64{part.Task: 1},
		}
		sup := stackGateSupervisor{
			repo: repo,
			reliabilitySupervisor: reliabilitySupervisor{start: func(row coordinator.Dispatch, _ coordinator.RunnerProfile) {
				db.statuses[row.ID] = coordinator.DispatchRunning
				launched = true
			}},
		}
		d := newStackGateDispatcher(db, sup)
		settings := dbgen.CoordinatorSetting{Mode: coordinator.ModeArmed, MaxParallel: 2, DefaultProfile: RouteProfileMedium}
		if _, err := d.SyncCompatible(ctx, dbgen.New(db), settings, []schedule.Part{part}, map[string]schedule.Task{"VRN-1288": task}, "refresh", 1); err != nil {
			t.Fatalf("SyncCompatible: %v", err)
		}
		if part.StackBase != nil && len(part.StackBase.ExtraParents) > 0 {
			baseRef, _ = MaterializeStack(ctx, repo, part.StackBase)
		}
		return launched, baseRef
	}

	stalePart := schedule.Part{
		Task: "VRN-1288", Part: "R3", Plan: 1, Repo: "repo", Branch: "main", State: "returned",
		Paths: []string{"go.mod", "retry.go"}, Depends: []string{"R2"},
		StackBase: &schedule.StackBase{Part: "R2", SHA: shaR2},
	}
	if launched, _ := syncOne(stalePart); launched {
		t.Fatal("stale stack base without main update must block auto-dispatch")
	}
	missingDepPart := stalePart
	missingDepPart.Paths = []string{"pkg/fresh.go"}
	missingDepPart.StackBase = &schedule.StackBase{Part: "VRN-99:R1", SHA: shaOther}
	if launched, _ := syncOne(missingDepPart); launched {
		t.Fatal("stack base missing unmerged required dependency R2 must block auto-dispatch")
	}
	freshJoinPart := stalePart
	freshJoinPart.StackBase = &schedule.StackBase{Part: "R2", SHA: shaR2, ExtraParents: []string{m1}}
	if launched, matSHA := syncOne(freshJoinPart); !launched || !isCommitSHA(matSHA) {
		t.Fatalf("refreshed stack join launched=%v matSHA=%q, want true + valid SHA", launched, matSHA)
	}
	controlPart := schedule.Part{
		Task: "VRN-1288", Part: "R4", Plan: 1, Repo: "repo", Branch: "main", State: "missing",
		Paths: []string{"go.mod", "pkg/new.go"}, Depends: []string{"R2"},
		StackBase: &schedule.StackBase{Part: "R2", SHA: shaR2},
	}
	if launched, _ := syncOne(controlPart); !launched {
		t.Fatal("control stacked part with fresh base relative to its paths must dispatch")
	}
}
