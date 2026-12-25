package coord

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/dbgen/crashdb"
	"vernier/internal/desk/deskkit"
)

func TestSupervisorResumeIntegrityClaim(t *testing.T) {
	storageErr := errors.New("resume claim database error")
	for _, tc := range []struct {
		name        string
		claimErr    error
		taskKey     string
		wantErr     string
		wantClaims  int
		wantResumes int
	}{
		{name: "claim succeeds", taskKey: "VRN-1105", wantClaims: 1, wantResumes: 1},
		{name: "claim already taken", taskKey: "VRN-1105", claimErr: pgx.ErrNoRows, wantErr: "уже продолжен", wantClaims: 1},
		{name: "claim fails", taskKey: "VRN-1105", claimErr: storageErr, wantErr: "не удалось связать", wantClaims: 1},
		{name: "mismatched task before claim", taskKey: "VRN-1106", wantErr: "не совпадает"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := &resumeIntegrityDB{t: t, worktree: t.TempDir(), taskKey: tc.taskKey, claimErr: tc.claimErr}
			resumes := 0
			d := Dispatcher{
				Supervisor: resumeTimeoutSupervisor{resume: func(_ context.Context, row, prev coordinator.Dispatch, _ coordinator.RunnerProfile, _ string) error {
					if db.claims != 1 || row.ID != 2 || prev.ID != 1 {
						t.Fatalf("resume called with %d claims and dispatch pair %d/%d", db.claims, row.ID, prev.ID)
					}
					resumes++
					db.status = coordinator.DispatchRunning
					return nil
				}},
				OnPreLaunchFailure: func(context.Context, dbgen.CoordinatorDispatch, coordinator.RunnerProfile, string) {},
			}
			got, err := Resume(t.Context(), func() Dispatcher { return d }, dbgen.New(db), crashdb.New(db),
				1, coordinator.ResumeRequest{}, func(deskkit.StreamEvent) {})
			if db.claims != tc.wantClaims || resumes != tc.wantResumes {
				t.Fatalf("claims = %d, resumes = %d, want %d/%d", db.claims, resumes, tc.wantClaims, tc.wantResumes)
			}
			if tc.wantErr == "" {
				if err != nil || got.ID != 2 || got.Status != coordinator.DispatchRunning {
					t.Fatalf("resume = %d/%s, %v, want running dispatch 2", got.ID, got.Status, err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) || got.ID != 0 {
				t.Fatalf("resume = %d, %v, want error containing %q", got.ID, err, tc.wantErr)
			}
			if tc.claimErr != nil && !errors.Is(err, tc.claimErr) {
				t.Fatalf("resume error = %v, want cause %v", err, tc.claimErr)
			}
			if errors.Is(tc.claimErr, pgx.ErrNoRows) {
				var conflict *deskkit.Error
				if !errors.As(err, &conflict) || conflict.Kind != deskkit.KindConflict {
					t.Fatalf("resume error = %v, want conflict", err)
				}
			}
			if db.status != coordinator.DispatchFailed || db.finishMessage != err.Error() {
				t.Fatalf("dispatch state = %s/%q, want failed/%q", db.status, db.finishMessage, err)
			}
		})
	}
}

func TestSupervisorResumeIntegrityPair(t *testing.T) {
	for _, tc := range []struct {
		name string
		task string
		part string
	}{
		{name: "different task", task: "VRN-1106", part: "R2"},
		{name: "different part", task: "VRN-1105", part: "R1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			prev := dbgen.CoordinatorDispatch{ID: 1, TaskKey: "VRN-1105", PartKey: "R2"}
			row := dbgen.CoordinatorDispatch{ID: 2, TaskKey: tc.task, PartKey: tc.part, Status: coordinator.DispatchQueued}
			d := Dispatcher{OnPreLaunchFailure: func(context.Context, dbgen.CoordinatorDispatch, coordinator.RunnerProfile, string) {}}
			resumer := resumeTimeoutSupervisor{resume: func(context.Context, coordinator.Dispatch, coordinator.Dispatch, coordinator.RunnerProfile, string) error {
				t.Fatal("resumed dispatch with mismatched task or part")
				return nil
			}}
			fallback := dispatchTimeoutSupervisor{start: func(context.Context, coordinator.Dispatch) error {
				t.Fatal("started fallback dispatch with mismatched task or part")
				return nil
			}}
			for _, sup := range []Supervisor{resumer, fallback} {
				db := &dispatchTimeoutDB{t: t, statuses: map[int64]string{row.ID: row.Status}}
				if d.ResumeViaSupervisor(t.Context(), dbgen.New(db), sup, row, prev, coordinator.RunnerProfile{}, "") {
					t.Fatal("accepted mismatched dispatch pair")
				}
				if db.statuses[row.ID] != coordinator.DispatchFailed || !strings.Contains(db.finishMessage, "не совпадает") {
					t.Fatalf("dispatch state = %s/%q, want mismatch failure", db.statuses[row.ID], db.finishMessage)
				}
			}
		})
	}
}

func TestSupervisorResumeRespectsMaxParallel(t *testing.T) {
	for _, tc := range []struct {
		name        string
		prevStatus  string
		maxParallel int32
		running     int32
		wantErr     string
		wantResumes int
	}{
		{name: "at limit rejects stopped", prevStatus: coordinator.DispatchStopped, maxParallel: 2, running: 2, wantErr: "max_parallel=2"},
		{name: "over limit rejects failed", prevStatus: coordinator.DispatchFailed, maxParallel: 1, running: 2, wantErr: "max_parallel=1"},
		{name: "stalled frees own slot", prevStatus: coordinator.DispatchStalled, maxParallel: 1, running: 1, wantResumes: 1},
		{name: "stalled still blocked by other running", prevStatus: coordinator.DispatchStalled, maxParallel: 1, running: 2, wantErr: "max_parallel=1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := &resumeIntegrityDB{
				t: t, worktree: t.TempDir(), taskKey: "VRN-1105",
				prevStatus: tc.prevStatus, maxParallel: tc.maxParallel, running: tc.running,
			}
			resumes := 0
			d := Dispatcher{
				Supervisor: resumeCapacitySupervisor{
					resume: func(_ context.Context, row, prev coordinator.Dispatch, _ coordinator.RunnerProfile, _ string) error {
						resumes++
						db.status = coordinator.DispatchRunning
						return nil
					},
				},
				OnPreLaunchFailure: func(context.Context, dbgen.CoordinatorDispatch, coordinator.RunnerProfile, string) {},
			}
			got, err := Resume(t.Context(), func() Dispatcher { return d }, dbgen.New(db), crashdb.New(db),
				1, coordinator.ResumeRequest{}, func(deskkit.StreamEvent) {})
			if resumes != tc.wantResumes {
				t.Fatalf("resumes = %d, want %d (err=%v)", resumes, tc.wantResumes, err)
			}
			if tc.wantErr == "" {
				if err != nil || got.ID != 2 || got.Status != coordinator.DispatchRunning {
					t.Fatalf("resume = %d/%s, %v, want running dispatch 2", got.ID, got.Status, err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) || got.ID != 0 {
				t.Fatalf("resume = %d, %v, want error containing %q", got.ID, err, tc.wantErr)
			}
			var problem deskkit.Problem
			if !errors.As(err, &problem) {
				t.Fatalf("resume error = %v, want deskkit.Problem", err)
			}
			if db.deletes != 0 || db.inserts != 0 || db.claims != 0 {
				t.Fatalf("rejected resume mutated state: deletes=%d inserts=%d claims=%d", db.deletes, db.inserts, db.claims)
			}
		})
	}
}

type resumeCapacitySupervisor struct {
	resume func(context.Context, coordinator.Dispatch, coordinator.Dispatch, coordinator.RunnerProfile, string) error
}

func (resumeCapacitySupervisor) StartDispatch(context.Context, coordinator.Dispatch, coordinator.RunnerProfile) error {
	return nil
}

func (resumeCapacitySupervisor) StopDispatch(context.Context, int64) error { return nil }

func (resumeCapacitySupervisor) ReadLogTail(int64, int) (string, error) { return "", nil }

func (s resumeCapacitySupervisor) ResumeDispatch(ctx context.Context, d, prev coordinator.Dispatch, profile coordinator.RunnerProfile, note string) error {
	return s.resume(ctx, d, prev, profile, note)
}

type resumeIntegrityDB struct {
	dbgen.DBTX
	t             *testing.T
	worktree      string
	taskKey       string
	prevStatus    string
	maxParallel   int32
	running       int32
	claimErr      error
	claims        int
	deletes       int
	inserts       int
	status        string
	finishMessage string
}

func (db *resumeIntegrityDB) Exec(_ context.Context, sql string, _ ...any) (pgconn.CommandTag, error) {
	if !strings.HasPrefix(sql, "-- name: CoordinatorDeletePendingForTaskPart ") {
		db.t.Fatalf("unexpected exec: %s", sql)
	}
	db.deletes++
	return pgconn.CommandTag{}, nil
}

func (db *resumeIntegrityDB) QueryRow(_ context.Context, sql string, args ...any) pgx.Row {
	name, _, _ := strings.Cut(strings.TrimPrefix(sql, "-- name: "), " :")
	return dispatchTimeoutRow(func(dest ...any) error {
		switch name {
		case "CoordinatorGetDispatchByID":
			id := args[0].(int64)
			if id == 1 {
				prevStatus := db.prevStatus
				if prevStatus == "" {
					prevStatus = coordinator.DispatchStopped
				}
				*dest[0].(*int64) = id
				*dest[2].(*string), *dest[4].(*string) = "VRN-1105", "R2"
				*dest[8].(*string), *dest[10].(*string) = "codex", prevStatus
				*dest[16].(*string), *dest[17].(*string) = "resume-branch", db.worktree
				*dest[32].(*bool) = true
				return nil
			}
			*dest[0].(*int64), *dest[10].(*string) = id, db.status
		case "CoordinatorGetSettings":
			maxParallel := db.maxParallel
			if maxParallel == 0 {
				maxParallel = 2
			}
			*dest[2].(*int32) = maxParallel
		case "CoordinatorCountRunningDispatches":
			*dest[0].(*int32) = db.running
		case "CoordinatorInsertQueuedResume":
			db.inserts++
			db.status = coordinator.DispatchQueued
			*dest[0].(*int64) = 2
			*dest[2].(*string), *dest[4].(*string) = db.taskKey, "R2"
			*dest[10].(*string) = db.status
		case "CrashClaimDispatchResume":
			if args[0].(int64) != 1 || *args[1].(*int64) != 2 || db.status != coordinator.DispatchQueued {
				db.t.Fatalf("unexpected claim arguments: %v, status %q", args, db.status)
			}
			db.claims++
			return db.claimErr
		case "CoordinatorFinishDispatch":
			id := args[0].(int64)
			if id == 1 && db.prevStatus == coordinator.DispatchStalled {
				if db.running > 0 {
					db.running--
				}
				db.prevStatus = args[1].(string)
				*dest[0].(*int64) = id
				*dest[2].(*string), *dest[4].(*string) = "VRN-1105", "R2"
				*dest[8].(*string), *dest[10].(*string) = "codex", db.prevStatus
				*dest[16].(*string), *dest[17].(*string) = "resume-branch", db.worktree
				*dest[32].(*bool) = true
				return nil
			}
			if id != 2 || db.status != coordinator.DispatchQueued {
				db.t.Fatalf("unexpected finish arguments: %v, status %q", args, db.status)
			}
			db.status, db.finishMessage = args[1].(string), args[3].(string)
		case "GetDeskRev":
			*dest[0].(*int64) = 1
		default:
			db.t.Fatalf("unexpected query %q", name)
		}
		return nil
	})
}
