package coord

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
	"vernier/internal/schedule"
)

func TestDispatchReliabilityRecommendsEligibleWorker(t *testing.T) {
	for _, mode := range []string{coordinator.ModeSuggest, coordinator.ModeArmed} {
		t.Run(mode, func(t *testing.T) {
			runtime := &dispatchReliabilityRuntime{t: t, skill: "current", history: supportedDispatchHistory}
			parts := []schedule.Part{reliabilityWorker("first"), reliabilityWorker("second")}
			parts[1].Title = "docs: explain routing"
			settings := dbgen.CoordinatorSetting{Mode: mode, MaxParallel: 2}
			if mode == coordinator.ModeSuggest {
				settings.DefaultProfile = "codex"
			}
			db, launches := syncReliabilityDispatches(t, runtime, "", settings, parts)
			if runtime.reads != 1 || !slices.Equal(db.upserts, []string{"learned", "codex"}) {
				t.Fatalf("history reads = %d, pending profiles = %v", runtime.reads, db.upserts)
			}
			if mode == coordinator.ModeSuggest {
				if len(launches) != 0 || db.approvals != 0 || db.statuses[1] != coordinator.DispatchPendingConfirm {
					t.Fatalf("suggest dispatches launched or approved: launches = %v, statuses = %v", launches, db.statuses)
				}
			} else if !slices.Equal(launches, []string{"learned:learned-cli", "codex:codex"}) {
				t.Fatalf("armed launches = %v", launches)
			}

			// A subsequent refresh must discard the previous recommendation.
			runtime.history = nil
			db, _ = syncReliabilityDispatches(t, runtime, "", settings, parts[:1])
			if runtime.reads != 2 || !slices.Equal(db.upserts, []string{"codex"}) {
				t.Fatalf("second refresh: history reads = %d, pending profiles = %v", runtime.reads, db.upserts)
			}
		})
	}
}

func TestDispatchReliabilityFallsBack(t *testing.T) {
	for _, tc := range []struct {
		name, settingsDefault, runnersDefault string
		skill                                 string
		history                               func(time.Time) []ReliabilityObservation
		loadErr                               error
		want                                  string
	}{
		{name: "settings default", settingsDefault: "explicit", runnersDefault: "codex", skill: "current", history: supportedDispatchHistory, want: "explicit:explicit-cli"},
		{name: "runners default", runnersDefault: "explicit", skill: "current", history: supportedDispatchHistory, want: "explicit:explicit-cli"},
		{name: "empty", skill: "current", want: "codex:codex"},
		{name: "sparse after decay", skill: "current", want: "codex:codex", history: func(asOf time.Time) []ReliabilityObservation {
			return dispatchHistoryRows("learned", "current", asOf.Add(-HedwigReliabilityHalfLife), 10)
		}},
		{name: "stale", skill: "current", want: "codex:codex", history: func(asOf time.Time) []ReliabilityObservation {
			return dispatchHistoryRows("learned", "current", asOf.Add(-dispatchHistoryAge-time.Hour), 80)
		}},
		{name: "wrong skill", skill: "current", want: "codex:codex", history: func(asOf time.Time) []ReliabilityObservation {
			return dispatchHistoryRows("learned", "old", asOf, 10)
		}},
		{name: "missing current skill", history: supportedDispatchHistory, want: "codex:codex"},
		{name: "failed read with partial data", skill: "current", history: supportedDispatchHistory, loadErr: errors.New("history unavailable"), want: "codex:codex"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runtime := &dispatchReliabilityRuntime{t: t, skill: tc.skill, history: tc.history, loadErr: tc.loadErr}
			settings := dbgen.CoordinatorSetting{Mode: coordinator.ModeArmed, MaxParallel: 1, DefaultProfile: tc.settingsDefault}
			_, launches := syncReliabilityDispatches(t, runtime, tc.runnersDefault, settings, []schedule.Part{reliabilityWorker("first")})
			if !slices.Equal(launches, []string{tc.want}) {
				t.Fatalf("launches = %v, want %s", launches, tc.want)
			}
			if (tc.skill == "" && runtime.reads != 0) || (tc.skill != "" && runtime.reads != 1) || !errors.Is(runtime.reported, tc.loadErr) {
				t.Fatalf("history reads = %d, reported error = %v", runtime.reads, runtime.reported)
			}
		})
	}
}

func TestDispatchReliabilityPreservesPlanningAndResume(t *testing.T) {
	runtime := &dispatchReliabilityRuntime{t: t, skill: "current", history: supportedDispatchHistory, resume: true}
	plan := reliabilityWorker("first")
	plan.Part = coordinator.PlanDispatchPartKey
	settings := dbgen.CoordinatorSetting{Mode: coordinator.ModeArmed, MaxParallel: 2}
	db, launches := syncReliabilityDispatches(t, runtime, "", settings, []schedule.Part{plan, reliabilityWorker("second")})
	if !slices.Equal(runtime.resumeParts, []string{"second"}) || !slices.Equal(db.upserts, []string{"codex"}) ||
		!slices.Equal(launches, []string{"codex:codex"}) || db.approvals != 1 {
		t.Fatalf("resume attempts = %v, pending profiles = %v, launches = %v, approvals = %d", runtime.resumeParts, db.upserts, launches, db.approvals)
	}
}

func reliabilityWorker(task string) schedule.Part {
	return schedule.Part{Task: task, Part: "R1", Repo: "repo", Title: "fix: dispatch", Paths: []string{"internal/desk/file.go"}}
}

func supportedDispatchHistory(asOf time.Time) []ReliabilityObservation {
	rows := dispatchHistoryRows("learned", "current", asOf, 8)
	for _, id := range []string{"a-disabled", "a-uninstalled", "a-removed", "codex"} {
		other := dispatchHistoryRows(id, "current", asOf, 10)
		if id == "codex" {
			other[0].FirstDecision.Approved = false
		}
		rows = append(rows, other...)
	}
	otherSubsystem := dispatchHistoryRows("explicit", "current", asOf, 10)
	for i := range otherSubsystem {
		otherSubsystem[i].Workload.Subsystem = "internal/coordinator"
	}
	return append(rows, otherSubsystem...)
}

func dispatchHistoryRows(profile, skill string, at time.Time, count int) []ReliabilityObservation {
	part := reliabilityWorker("first")
	rows := make([]ReliabilityObservation, 0, count)
	for i := range count {
		lines := 12
		if i%2 == 0 {
			lines = 250
		}
		rows = append(rows, ReliabilityObservation{
			ID: fmt.Sprintf("%s-%d", profile, i), RecordedAt: at, RunnerProfile: profile, SkillSHA: skill,
			Workload:      ClassifyReliabilityWorkload(part.Paths, part.Title, &lines),
			FirstDecision: &ReliabilityDecision{At: at, Approved: true},
		})
	}
	return rows
}

func syncReliabilityDispatches(t *testing.T, runtime *dispatchReliabilityRuntime, runnersDefault string, settings dbgen.CoordinatorSetting, parts []schedule.Part) (*dispatchReliabilityDB, []string) {
	t.Helper()
	db := &dispatchReliabilityDB{dispatchTimeoutDB: dispatchTimeoutDB{t: t, statuses: make(map[int64]string)}}
	var launches []string
	d := Dispatcher{
		Runtime: runtime,
		Runners: coordinator.RunnersConfig{DefaultProfile: runnersDefault, Profiles: map[string]coordinator.RunnerProfile{
			"learned":       {Binary: "learned-cli"},
			"explicit":      {Binary: "explicit-cli"},
			"a-disabled":    {Binary: "learned-cli", Enabled: new(false)},
			"a-uninstalled": {Binary: "absent"},
		}},
		Supervisor: reliabilitySupervisor{start: func(row coordinator.Dispatch, profile coordinator.RunnerProfile) {
			db.statuses[row.ID] = coordinator.DispatchRunning
			launches = append(launches, row.ProfileID+":"+profile.Binary)
		}},
	}
	changed, err := d.SyncCompatible(t.Context(), dbgen.New(db), settings, parts, nil, "refresh", 1)
	if !changed || err != nil {
		t.Fatalf("SyncCompatible changed = %v, error = %v", changed, err)
	}
	return db, launches
}

type dispatchReliabilityRuntime struct {
	dispatchTimeoutRuntime
	t           *testing.T
	skill       string
	history     func(time.Time) []ReliabilityObservation
	loadErr     error
	reported    error
	reads       int
	resume      bool
	resumeParts []string
}

func (*dispatchReliabilityRuntime) ProjectKey() string { return "repo" }

func (r *dispatchReliabilityRuntime) CurrentSkillSHA() string { return r.skill }

func (r *dispatchReliabilityRuntime) ReportErr(_ string, err error, _ ...error) {
	if err != nil {
		r.reported = err
	}
}

func (r *dispatchReliabilityRuntime) LoadRunnerHistory(ctx context.Context, project string, since, asOf time.Time, limit int) ([]ReliabilityObservation, error) {
	r.reads++
	deadline, bounded := ctx.Deadline()
	if project != "repo" || asOf.Sub(since) != dispatchHistoryAge || limit != dispatchHistoryMaxRows ||
		!bounded || deadline.After(asOf.Add(dispatchHistoryTimeout+time.Second)) {
		r.t.Fatalf("unexpected history bounds: %q, %v, %v, %d, deadline %v", project, since, asOf, limit, deadline)
	}
	if r.history == nil {
		return nil, r.loadErr
	}
	return r.history(asOf), r.loadErr
}

func (*dispatchReliabilityRuntime) LookPath(binary string) (string, error) {
	switch binary {
	case "codex", "learned-cli", "explicit-cli":
		return "/bin/" + binary, nil
	default:
		return "", exec.ErrNotFound
	}
}

func (r *dispatchReliabilityRuntime) TryResume(_ context.Context, _ *dbgen.Queries, part schedule.Part, settings dbgen.CoordinatorSetting, runners coordinator.RunnersConfig, _ func(string) (string, error), _ Supervisor, _ int64, _ *int32) (bool, int32, error) {
	r.resumeParts = append(r.resumeParts, part.Task)
	if r.resume && (settings.DefaultProfile != "" || runners.DefaultProfile != "") {
		r.t.Fatal("profile recommendation leaked into resume inputs")
	}
	return r.resume, settings.WaveUsed, nil
}

type dispatchReliabilityDB struct {
	dispatchTimeoutDB
	upserts []string
}

func (db *dispatchReliabilityDB) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	row := db.dispatchTimeoutDB.QueryRow(ctx, sql, args...)
	return dispatchTimeoutRow(func(dest ...any) error {
		if err := row.Scan(dest...); err != nil {
			return err
		}
		switch {
		case strings.HasPrefix(sql, "-- name: CoordinatorUpsertPendingDispatch "):
			profile := args[7].(string)
			db.upserts = append(db.upserts, profile)
			*dest[8].(*string) = profile
		case strings.HasPrefix(sql, "-- name: CoordinatorApproveDispatch "):
			*dest[8].(*string) = args[1].(string)
		}
		return nil
	})
}

type reliabilitySupervisor struct {
	Supervisor
	start func(coordinator.Dispatch, coordinator.RunnerProfile)
}

func (s reliabilitySupervisor) StartDispatch(_ context.Context, row coordinator.Dispatch, profile coordinator.RunnerProfile) error {
	s.start(row, profile)
	return nil
}
