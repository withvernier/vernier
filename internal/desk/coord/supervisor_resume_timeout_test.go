package coord

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
)

func TestResumeViaSupervisorOutlivesRefresh(t *testing.T) {
	row := dbgen.CoordinatorDispatch{ID: 2, Status: coordinator.DispatchQueued, TriggerEvent: "auto_resume"}
	db := &dispatchTimeoutDB{statuses: map[int64]string{row.ID: row.Status}}
	var resumed bool
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		prev := dbgen.CoordinatorDispatch{ID: 1, ProviderSessionID: "saved-session"}
		profile := coordinator.RunnerProfile{Binary: "codex"}
		db.t = t
		sup := resumeTimeoutSupervisor{resume: func(launchCtx context.Context, d, previous coordinator.Dispatch, p coordinator.RunnerProfile, note string) error {
			checkDispatchTimeout(t, launchCtx, 45*time.Second)
			if d.ID != row.ID || d.TriggerEvent != "auto_resume" || previous.ProviderSessionID != prev.ProviderSessionID || p.Binary != profile.Binary || note != "" {
				t.Fatalf("unexpected resume arguments: dispatch = %d, trigger = %q, session = %q, binary = %q, note = %q", d.ID, d.TriggerEvent, previous.ProviderSessionID, p.Binary, note)
			}
			<-ctx.Done()
			checkDispatchTimeout(t, launchCtx, 35*time.Second)
			db.statuses[d.ID] = coordinator.DispatchRunning
			return nil
		}}
		resumed = (Dispatcher{}).ResumeViaSupervisor(ctx, dbgen.New(db), sup, row, prev, profile, "")
	})
	if !resumed || db.statuses[row.ID] != coordinator.DispatchRunning {
		t.Fatalf("resumed = %v, status = %q", resumed, db.statuses[row.ID])
	}
}

func TestResumeViaSupervisorFinalizesFailureAfterRefreshExpires(t *testing.T) {
	resumeErr := errors.New("saved session rejected")
	for _, tc := range []struct {
		name     string
		fallback bool
		wantErr  error
	}{
		{name: "resume error", wantErr: resumeErr},
		{name: "resume timeout", wantErr: context.DeadlineExceeded},
		{name: "fallback start timeout", fallback: true, wantErr: context.DeadlineExceeded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			row := dbgen.CoordinatorDispatch{ID: 2, Status: coordinator.DispatchQueued, TriggerEvent: "auto_resume"}
			db := &dispatchTimeoutDB{statuses: map[int64]string{row.ID: row.Status}}
			var resumed bool
			telemetryCalls := 0
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
				defer cancel()
				db.t = t
				db.beforeFinish = func(finishCtx context.Context) {
					if !errors.Is(ctx.Err(), context.DeadlineExceeded) {
						t.Fatalf("Refresh error = %v, want deadline exceeded", ctx.Err())
					}
					checkDispatchTimeout(t, finishCtx, 5*time.Second)
				}
				launch := func(launchCtx context.Context, d coordinator.Dispatch) error {
					if d.ID != row.ID {
						t.Fatalf("launched dispatch = %d, want %d", d.ID, row.ID)
					}
					checkDispatchTimeout(t, launchCtx, 45*time.Second)
					if tc.wantErr == resumeErr {
						<-ctx.Done()
						return resumeErr
					}
					<-launchCtx.Done()
					return launchCtx.Err()
				}
				var sup Supervisor = dispatchTimeoutSupervisor{start: launch}
				if !tc.fallback {
					sup = resumeTimeoutSupervisor{resume: func(launchCtx context.Context, d, _ coordinator.Dispatch, _ coordinator.RunnerProfile, _ string) error {
						return launch(launchCtx, d)
					}}
				}
				d := Dispatcher{OnPreLaunchFailure: func(finishCtx context.Context, r dbgen.CoordinatorDispatch, _ coordinator.RunnerProfile, msg string) {
					checkDispatchTimeout(t, finishCtx, 5*time.Second)
					if r.ID != row.ID || msg != tc.wantErr.Error() || db.statuses[r.ID] != coordinator.DispatchFailed {
						t.Fatalf("failure telemetry dispatch = %d, message = %q, status = %q", r.ID, msg, db.statuses[r.ID])
					}
					telemetryCalls++
				}}
				resumed = d.ResumeViaSupervisor(ctx, dbgen.New(db), sup, row, dbgen.CoordinatorDispatch{ID: 1}, coordinator.RunnerProfile{}, "")
			})
			if resumed || db.statuses[row.ID] != coordinator.DispatchFailed || db.finishMessage != tc.wantErr.Error() || telemetryCalls != 1 {
				t.Fatalf("resumed = %v, status = %q, finish message = %q, telemetry calls = %d", resumed, db.statuses[row.ID], db.finishMessage, telemetryCalls)
			}
		})
	}
}

type resumeTimeoutSupervisor struct {
	Supervisor
	resume func(context.Context, coordinator.Dispatch, coordinator.Dispatch, coordinator.RunnerProfile, string) error
}

func (s resumeTimeoutSupervisor) ResumeDispatch(ctx context.Context, d, prev coordinator.Dispatch, profile coordinator.RunnerProfile, note string) error {
	return s.resume(ctx, d, prev, profile, note)
}
