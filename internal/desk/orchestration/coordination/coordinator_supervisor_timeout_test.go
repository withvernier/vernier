package coordination_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/orchestration/coordination"
)

func TestCoordinatorSupervisorLaunchContextDoesNotTripBreaker(t *testing.T) {
	f, sup, _ := newSupervisorFixture(t, coordination.WithSupervisorBreaker(1, 0))
	allowTestBinaries(f, "sh")
	d := coordination.CoordinatorDispatch{
		TaskID: "12345678-1234-1234-1234-123456789abc", TaskKey: "VRN-1",
		PartKey: "R1", PlanVersion: 1, Repo: f.app.project, ProfileID: "test-sh",
	}
	profile := coordinator.RunnerProfile{Binary: "sh"}
	launch, err := sup.PrepareDispatchLaunch(t.Context(), d, profile)
	if err != nil {
		t.Fatal(err)
	}
	launch.SetWorktree("", "", "", true)

	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	expired, cancelExpired := context.WithTimeout(t.Context(), 0)
	defer cancelExpired()
	for _, ctx := range []context.Context{canceled, expired} {
		t.Run(ctx.Err().Error(), func(t *testing.T) {
			if err := sup.StartDispatch(ctx, d, profile); err == nil || !strings.Contains(err.Error(), "worktree") {
				t.Fatalf("expected worktree creation to fail, got %v", err)
			}
			assertSupervisorBreakerPause(t, f, sup, false)

			err := sup.RegisterAndLaunchDispatch(ctx, launch, nil, func(int64, string) (string, error) {
				t.Fatal("prompt building began after work run registration should have failed")
				return "", nil
			})
			if !errors.Is(err, ctx.Err()) {
				t.Fatalf("work run registration returned %v, want %v", err, ctx.Err())
			}
			assertSupervisorBreakerPause(t, f, sup, false)
		})
	}
}

func TestCoordinatorSupervisorLaunchFailuresTripBreaker(t *testing.T) {
	for _, stage := range []string{"worktree", "binary lookup", "process start"} {
		t.Run(stage, func(t *testing.T) {
			f, sup, _ := newSupervisorFixture(t, coordination.WithSupervisorBreaker(1, 0))
			allowTestBinaries(f, "sh")
			taskID := f.createApprovedTask(t, "Coordinator launch failure", []string{"pkg/a.go"})
			taskKey := lookupRecoveryTaskKey(t, t.Context(), f.app, taskID)
			d, _ := prepareDispatchPlanBinding(t, f, sup, taskID, taskKey, 1, false)
			profile := coordinator.RunnerProfile{Binary: "sh", PromptMode: coordinator.PromptModeStdin}
			switch stage {
			case "worktree":
				d.BaseRef = "refs/heads/vrn-test-missing-base"
			case "binary lookup":
				profile.Binary = "vrn-test-missing-runner"
			case "process start":
				profile.Binary = filepath.Join(t.TempDir(), "missing-runner")
				allowTestBinaries(f, profile.Binary)
			}
			err := sup.StartDispatch(t.Context(), d, profile)
			switch stage {
			case "worktree":
				if err == nil || !strings.Contains(err.Error(), d.BaseRef) {
					t.Fatalf("expected Git to reject the missing base ref, got %v", err)
				}
			case "binary lookup":
				if err == nil || !strings.Contains(err.Error(), profile.Binary) {
					t.Fatalf("expected lookup to fail for the missing binary, got %v", err)
				}
			case "process start":
				if !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("expected process start to fail for the missing executable, got %v", err)
				}
			}
			assertSupervisorBreakerPause(t, f, sup, true)
		})
	}
}

func assertSupervisorBreakerPause(t *testing.T, f *coordTestFixture, sup *DeskCoordinatorSupervisor, want bool) {
	t.Helper()
	if got := sup.IsBreakerOpen(); got != want {
		t.Fatalf("breaker open = %t, want %t", got, want)
	}
	settings, err := dbgen.New(f.app.db).CoordinatorGetSettings(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if settings.PausedByBreaker != want {
		t.Fatalf("persisted breaker pause = %t, want %t", settings.PausedByBreaker, want)
	}
}
