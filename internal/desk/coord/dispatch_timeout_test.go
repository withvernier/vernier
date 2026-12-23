package coord

import (
	"context"
	"errors"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jackc/pgx/v5"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
	"vernier/internal/schedule"
)

func TestSyncCompatibleStopsApprovingAfterRefreshExpires(t *testing.T) {
	for _, expireDuring := range []string{"first launch", "second upsert"} {
		t.Run(expireDuring, func(t *testing.T) {
			db := &dispatchTimeoutDB{statuses: make(map[int64]string)}
			var nextChanged bool
			var nextErr error
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
				defer cancel()
				db.t = t
				if expireDuring == "second upsert" {
					db.afterUpsert = func(id int64) {
						if id == 2 {
							<-ctx.Done()
						}
					}
				}
				d := Dispatcher{
					Runtime: dispatchTimeoutRuntime{},
					Supervisor: dispatchTimeoutSupervisor{start: func(_ context.Context, row coordinator.Dispatch) error {
						if row.ID == 1 && expireDuring == "first launch" {
							<-ctx.Done()
						}
						db.statuses[row.ID] = coordinator.DispatchRunning
						return nil
					}},
				}
				q := dbgen.New(db)
				settings := dbgen.CoordinatorSetting{Mode: coordinator.ModeArmed, MaxParallel: 2, DefaultProfile: "codex"}
				parts := []schedule.Part{{Task: "first", Part: "R1", Repo: "repo"}, {Task: "second", Part: "R1", Repo: "repo"}}
				changed, err := d.SyncCompatible(ctx, q, settings, parts, nil, "refresh", 1)
				if !changed || err != nil {
					t.Fatalf("first refresh changed = %v, error = %v", changed, err)
				}
				wantSecondStatus := ""
				if expireDuring == "second upsert" {
					wantSecondStatus = coordinator.DispatchPendingConfirm
				}
				if db.approvals != 1 || db.statuses[1] != coordinator.DispatchRunning || db.statuses[2] != wantSecondStatus {
					t.Fatalf("first refresh approvals = %d, statuses = %v", db.approvals, db.statuses)
				}

				db.afterUpsert = nil
				nextChanged, nextErr = d.SyncCompatible(t.Context(), q, settings, parts, nil, "refresh", 2)
			})
			if !nextChanged || nextErr != nil || db.approvals != 2 || db.statuses[2] != coordinator.DispatchRunning {
				t.Fatalf("next refresh changed = %v, error = %v, approvals = %d, statuses = %v", nextChanged, nextErr, db.approvals, db.statuses)
			}
		})
	}
}

func TestStartViaSupervisorOutlivesRefresh(t *testing.T) {
	var launched bool
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		sup := dispatchTimeoutSupervisor{start: func(launchCtx context.Context, _ coordinator.Dispatch) error {
			checkDispatchTimeout(t, launchCtx, 45*time.Second)
			<-ctx.Done()
			return launchCtx.Err()
		}}
		db := &dispatchTimeoutDB{t: t, statuses: map[int64]string{1: coordinator.DispatchQueued}}
		launched = (Dispatcher{}).StartViaSupervisor(ctx, dbgen.New(db), sup, dbgen.CoordinatorDispatch{ID: 1}, coordinator.RunnerProfile{}, true)
	})
	if !launched {
		t.Fatal("launch failed after Refresh expired")
	}
}

func TestStartViaSupervisorFinalizesFailureAfterRefreshExpires(t *testing.T) {
	for _, failure := range []struct {
		name       string
		errMessage string
	}{
		{"launch timeout", context.DeadlineExceeded.Error()},
		{"missing supervisor", "супервизор координатора не подключён"},
		{"missing profile", "не найден доступный профиль CLI-агента"},
	} {
		t.Run(failure.name, func(t *testing.T) {
			db := &dispatchTimeoutDB{statuses: map[int64]string{1: coordinator.DispatchQueued}}
			var launched, telemetryRecorded bool
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
				defer cancel()
				var sup Supervisor
				if failure.name != "missing supervisor" {
					sup = dispatchTimeoutSupervisor{start: func(launchCtx context.Context, _ coordinator.Dispatch) error {
						if failure.name != "launch timeout" {
							t.Fatal("supervisor called without a profile")
						}
						<-launchCtx.Done()
						return launchCtx.Err()
					}}
				}
				if failure.name != "launch timeout" {
					<-ctx.Done()
				}
				db.t = t
				db.beforeFinish = func(finishCtx context.Context) {
					if !errors.Is(ctx.Err(), context.DeadlineExceeded) {
						t.Fatalf("Refresh error = %v, want deadline exceeded", ctx.Err())
					}
					checkDispatchTimeout(t, finishCtx, 5*time.Second)
				}
				d := Dispatcher{OnPreLaunchFailure: func(finishCtx context.Context, row dbgen.CoordinatorDispatch, _ coordinator.RunnerProfile, msg string) {
					checkDispatchTimeout(t, finishCtx, 5*time.Second)
					if row.ID != 1 || msg != failure.errMessage || db.statuses[row.ID] != coordinator.DispatchFailed {
						t.Fatalf("failure telemetry row = %d, message = %q, statuses = %v", row.ID, msg, db.statuses)
					}
					telemetryRecorded = true
				}}
				row := dbgen.CoordinatorDispatch{ID: 1, Status: coordinator.DispatchQueued}
				launched = d.StartViaSupervisor(ctx, dbgen.New(db), sup, row, coordinator.RunnerProfile{}, failure.name != "missing profile")
			})
			if launched || db.statuses[1] != coordinator.DispatchFailed || db.finishMessage != failure.errMessage || !telemetryRecorded {
				t.Fatalf("launched = %v, statuses = %v, finish message = %q, telemetry recorded = %v", launched, db.statuses, db.finishMessage, telemetryRecorded)
			}
		})
	}
}

func TestSyncCompatibleFinalizesDispatchWhenWaveUpdateIsCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	db := &dispatchTimeoutDB{t: t, statuses: make(map[int64]string), afterApprove: cancel}
	d := Dispatcher{
		Runtime: dispatchTimeoutRuntime{},
		Supervisor: dispatchTimeoutSupervisor{start: func(context.Context, coordinator.Dispatch) error {
			t.Fatal("supervisor called after wave update failed")
			return nil
		}},
		OnPreLaunchFailure: func(context.Context, dbgen.CoordinatorDispatch, coordinator.RunnerProfile, string) {},
	}
	settings := dbgen.CoordinatorSetting{Mode: coordinator.ModeArmed, MaxParallel: 1, DefaultProfile: "codex"}
	parts := []schedule.Part{{Task: "first", Part: "R1", Repo: "repo"}}
	changed, err := d.SyncCompatible(ctx, dbgen.New(db), settings, parts, nil, "refresh", 1)
	if !changed || !errors.Is(err, context.Canceled) || db.statuses[1] != coordinator.DispatchFailed {
		t.Fatalf("changed = %v, error = %v, statuses = %v", changed, err, db.statuses)
	}
}

func checkDispatchTimeout(t *testing.T, ctx context.Context, want time.Duration) {
	t.Helper()
	deadline, ok := ctx.Deadline()
	if remaining := time.Until(deadline); !ok || remaining != want || ctx.Err() != nil {
		t.Fatalf("context has deadline = %v, time remaining = %v, error = %v, want a live %v timeout", ok, remaining, ctx.Err(), want)
	}
}

type dispatchTimeoutRuntime struct {
	DispatchRuntime
}

func (dispatchTimeoutRuntime) RetryCap() int                     { return 1 }
func (dispatchTimeoutRuntime) ReportErr(string, error, ...error) {}

func (dispatchTimeoutRuntime) TryResume(context.Context, *dbgen.Queries, schedule.Part, dbgen.CoordinatorSetting, coordinator.RunnersConfig, func(string) (string, error), Supervisor, int64, *int32) (bool, int32, error) {
	return false, 0, nil
}

type dispatchTimeoutSupervisor struct {
	Supervisor
	start func(context.Context, coordinator.Dispatch) error
}

func (s dispatchTimeoutSupervisor) StartDispatch(ctx context.Context, d coordinator.Dispatch, _ coordinator.RunnerProfile) error {
	return s.start(ctx, d)
}

type dispatchTimeoutDB struct {
	dbgen.DBTX
	t             *testing.T
	statuses      map[int64]string
	approvals     int
	finishMessage string
	afterUpsert   func(int64)
	afterApprove  func()
	beforeFinish  func(context.Context)
}

func (db *dispatchTimeoutDB) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	return dispatchTimeoutRow(func(dest ...any) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		name, _, _ := strings.Cut(strings.TrimPrefix(sql, "-- name: "), " :")
		switch name {
		case "CoordinatorCountRunningDispatches":
			var running int32
			for _, status := range db.statuses {
				if status == coordinator.DispatchRunning || status == coordinator.DispatchQueued {
					running++
				}
			}
			*dest[0].(*int32) = running
		case "CoordinatorHasSkippedForPlan", "CoordinatorCountFailedForPlan", "CoordinatorIncrementWaveUsed":
			// The generated scan targets already contain the defaults used by these tests.
		case "CoordinatorUpsertPendingDispatch":
			id := int64(1)
			if args[1] == "second" {
				id = 2
			}
			if db.statuses[id] == "" {
				db.statuses[id] = coordinator.DispatchPendingConfirm
			}
			*dest[0].(*int64), *dest[10].(*string) = id, db.statuses[id]
			if db.afterUpsert != nil {
				db.afterUpsert(id)
			}
		case "CoordinatorApproveDispatch":
			id := args[0].(int64)
			if db.statuses[id] != coordinator.DispatchPendingConfirm {
				db.t.Fatalf("approval for dispatch %d in status %q", id, db.statuses[id])
			}
			db.approvals++
			db.statuses[id] = coordinator.DispatchQueued
			*dest[0].(*int64), *dest[10].(*string) = id, db.statuses[id]
			if db.afterApprove != nil {
				db.afterApprove()
			}
		case "CoordinatorFinishDispatch":
			if db.beforeFinish != nil {
				db.beforeFinish(ctx)
			}
			id := args[0].(int64)
			if db.statuses[id] != coordinator.DispatchQueued {
				db.t.Fatalf("finish for dispatch %d in status %q", id, db.statuses[id])
			}
			db.statuses[id], db.finishMessage = args[1].(string), args[3].(string)
		default:
			db.t.Fatalf("unexpected query %q", name)
		}
		return nil
	})
}

type dispatchTimeoutRow func(...any) error

func (r dispatchTimeoutRow) Scan(dest ...any) error { return r(dest...) }
