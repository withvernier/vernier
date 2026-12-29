package coord

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"syscall"
	"testing"

	"github.com/jackc/pgx/v5"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/schedule"
)

func TestPreLaunchStatus(t *testing.T) {
	tests := []struct {
		name  string
		cause error
		want  string
	}{
		{
			name:  "deskkit stale",
			cause: deskkit.Stale,
			want:  coordinator.DispatchStopped,
		},
		{
			name:  "wrapped deskkit stale",
			cause: fmt.Errorf("start work run: %w", deskkit.Stale),
			want:  coordinator.DispatchStopped,
		},
		{
			name:  "path occupied conflict",
			cause: errors.New("путь internal/desk/coord/dispatch.go занят активным запуском #12"),
			want:  coordinator.DispatchStopped,
		},
		{
			name:  "part occupied conflict",
			cause: errors.New("часть R2 занята активным запуском #42"),
			want:  coordinator.DispatchStopped,
		},
		{
			name:  "paths already occupied",
			cause: errors.New("запрошенные файлы уже заняты"),
			want:  coordinator.DispatchStopped,
		},
		{
			name:  "overlap conflict",
			cause: errors.New("пересечение с активным запуском VRN-1404/R1"),
			want:  coordinator.DispatchStopped,
		},
		{
			name:  "enospc errno",
			cause: syscall.ENOSPC,
			want:  coordinator.DispatchStopped,
		},
		{
			name:  "wrapped enospc",
			cause: fmt.Errorf("create worktree: %w", syscall.ENOSPC),
			want:  coordinator.DispatchStopped,
		},
		{
			name:  "no space left text",
			cause: errors.New("write /tmp/worktree: No Space Left On Device"),
			want:  coordinator.DispatchStopped,
		},
		{
			name:  "launch deadline exceeded stays failed",
			cause: context.DeadlineExceeded,
			want:  coordinator.DispatchFailed,
		},
		{
			name:  "wrapped deadline exceeded stays failed",
			cause: fmt.Errorf("start dispatch timed out: %w", context.DeadlineExceeded),
			want:  coordinator.DispatchFailed,
		},
		{
			name:  "launch canceled stays failed",
			cause: context.Canceled,
			want:  coordinator.DispatchFailed,
		},
		{
			name:  "wrapped canceled stays failed",
			cause: fmt.Errorf("start dispatch canceled: %w", context.Canceled),
			want:  coordinator.DispatchFailed,
		},
		{
			name:  "missing binary stays failed",
			cause: fmt.Errorf("lookpath agy: %w", exec.ErrNotFound),
			want:  coordinator.DispatchFailed,
		},
		{
			name:  "cli startup crash stays failed",
			cause: errors.New("cli process exited immediately with code 1"),
			want:  coordinator.DispatchFailed,
		},
		{
			name:  "nil error defaults to failed",
			cause: nil,
			want:  coordinator.DispatchFailed,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := preLaunchStatus(tc.cause); got != tc.want {
				t.Fatalf("preLaunchStatus(%v) = %q, want %q", tc.cause, got, tc.want)
			}
		})
	}
}

func TestPreLaunchStatusRetryCapAccounting(t *testing.T) {
	t.Run("transient pre-launch conflicts do not burn part_retry_cap", func(t *testing.T) {
		db := newPreLaunchRetryDB(t)
		q := dbgen.New(db)
		part := schedule.Part{Task: "VRN-1404", Part: "R2", Plan: 2, Repo: "vernier"}

		transientErrors := []error{
			deskkit.Stale,
			errors.New("путь internal/desk/coord/dispatch.go занят активным запуском #99"),
			fmt.Errorf("worktree mkdir: %w", syscall.ENOSPC),
		}

		for idx, cause := range transientErrors {
			id := int64(idx + 1)
			db.insertQueued(id, part)
			d := Dispatcher{
				Runtime: preLaunchRetryRuntime{retryCap: 1},
				Supervisor: dispatchTimeoutSupervisor{start: func(context.Context, coordinator.Dispatch) error {
					return cause
				}},
				OnPreLaunchFailure: func(context.Context, dbgen.CoordinatorDispatch, coordinator.RunnerProfile, string) {},
			}
			row := dbgen.CoordinatorDispatch{
				ID: id, TaskKey: part.Task, PartKey: part.Part, PlanVersion: part.Plan, Status: coordinator.DispatchQueued,
			}
			if ok := d.StartViaSupervisor(t.Context(), q, d.Supervisor, row, coordinator.RunnerProfile{Binary: "agy"}, true); ok {
				t.Fatalf("attempt %d unexpectedly succeeded", idx)
			}
			if got := db.rows[id].Status; got != coordinator.DispatchStopped {
				t.Fatalf("attempt %d status = %q, want %q", idx, got, coordinator.DispatchStopped)
			}
			blocked, err := d.PartBlockedForPlan(t.Context(), q, part)
			if err != nil {
				t.Fatalf("PartBlockedForPlan: %v", err)
			}
			if blocked {
				t.Fatalf("attempt %d (%v) unexpectedly blocked part via part_retry_cap", idx, cause)
			}
			capReached, err := d.PartRetryCapReached(t.Context(), q, part.Task, part.Part, part.Plan)
			if err != nil {
				t.Fatalf("PartRetryCapReached: %v", err)
			}
			if capReached {
				t.Fatalf("attempt %d (%v) unexpectedly reached part_retry_cap", idx, cause)
			}
		}
	})

	t.Run("launch timeouts and real CLI errors remain failed and count toward part_retry_cap", func(t *testing.T) {
		cases := []struct {
			name  string
			cause error
		}{
			{name: "deadline exceeded", cause: context.DeadlineExceeded},
			{name: "canceled", cause: context.Canceled},
			{name: "missing binary", cause: fmt.Errorf("runner binary not found: %w", exec.ErrNotFound)},
			{name: "cli failure", cause: errors.New("cli crashed during bootstrap: exit status 2")},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				db := newPreLaunchRetryDB(t)
				q := dbgen.New(db)
				part := schedule.Part{Task: "VRN-1404", Part: "R2", Plan: 2, Repo: "vernier"}
				db.insertQueued(1, part)
				d := Dispatcher{
					Runtime: preLaunchRetryRuntime{retryCap: 1},
					Supervisor: dispatchTimeoutSupervisor{start: func(context.Context, coordinator.Dispatch) error {
						return tc.cause
					}},
					OnPreLaunchFailure: func(context.Context, dbgen.CoordinatorDispatch, coordinator.RunnerProfile, string) {},
				}
				row := dbgen.CoordinatorDispatch{
					ID: 1, TaskKey: part.Task, PartKey: part.Part, PlanVersion: part.Plan, Status: coordinator.DispatchQueued,
				}
				if ok := d.StartViaSupervisor(t.Context(), q, d.Supervisor, row, coordinator.RunnerProfile{Binary: "agy"}, true); ok {
					t.Fatal("StartViaSupervisor unexpectedly succeeded")
				}
				if got := db.rows[1].Status; got != coordinator.DispatchFailed {
					t.Fatalf("status = %q, want %q", got, coordinator.DispatchFailed)
				}
				blocked, err := d.PartBlockedForPlan(t.Context(), q, part)
				if err != nil {
					t.Fatalf("PartBlockedForPlan: %v", err)
				}
				if !blocked {
					t.Fatalf("expected part to be blocked by part_retry_cap after %s", tc.name)
				}
				capReached, err := d.PartRetryCapReached(t.Context(), q, part.Task, part.Part, part.Plan)
				if err != nil {
					t.Fatalf("PartRetryCapReached: %v", err)
				}
				if !capReached {
					t.Fatalf("expected PartRetryCapReached=true after %s", tc.name)
				}
			})
		}
	})
}

type preLaunchRetryRuntime struct {
	DispatchRuntime
	retryCap int
}

func (r preLaunchRetryRuntime) RetryCap() int                     { return r.retryCap }
func (preLaunchRetryRuntime) ReportErr(string, error, ...error)   {}

type preLaunchRetryDB struct {
	dbgen.DBTX
	t    *testing.T
	rows map[int64]dbgen.CoordinatorDispatch
}

func newPreLaunchRetryDB(t *testing.T) *preLaunchRetryDB {
	t.Helper()
	return &preLaunchRetryDB{t: t, rows: make(map[int64]dbgen.CoordinatorDispatch)}
}

func (db *preLaunchRetryDB) insertQueued(id int64, part schedule.Part) {
	db.rows[id] = dbgen.CoordinatorDispatch{
		ID:          id,
		TaskKey:     part.Task,
		PartKey:     part.Part,
		PlanVersion: part.Plan,
		Status:      coordinator.DispatchQueued,
	}
}

func (db *preLaunchRetryDB) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	return dispatchTimeoutRow(func(dest ...any) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		name, _, _ := strings.Cut(strings.TrimPrefix(sql, "-- name: "), " :")
		switch name {
		case "CoordinatorFinishDispatch":
			id := args[0].(int64)
			row, ok := db.rows[id]
			if !ok {
				db.t.Fatalf("unknown dispatch id %d", id)
			}
			row.Status = args[1].(string)
			row.ErrorMessage = args[3].(string)
			db.rows[id] = row
			*dest[0].(*int64) = row.ID
			*dest[10].(*string) = row.Status
		case "CoordinatorHasSkippedForPlan":
			*dest[0].(*bool) = false
		case "CoordinatorCountFailedForPlan":
			taskKey, partKey, planVer := args[0].(string), args[1].(string), args[2].(int64)
			var count int64
			for _, row := range db.rows {
				if row.TaskKey == taskKey && row.PartKey == partKey && row.PlanVersion == planVer && row.Status == coordinator.DispatchFailed {
					count++
				}
			}
			*dest[0].(*int64) = count
		default:
			db.t.Fatalf("unexpected query %q", name)
		}
		return nil
	})
}
