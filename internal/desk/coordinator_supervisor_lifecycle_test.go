package desk

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"vernier/internal/coordinator"
)

func TestCoordinatorSupervisorLaunchRollbackAndRetry(t *testing.T) {
	for _, resume := range []bool{false, true} {
		t.Run(fmt.Sprintf("resume=%t", resume), func(t *testing.T) {
			testCoordinatorSupervisorLaunchRollback(t, resume)
		})
	}
}

func testCoordinatorSupervisorLaunchRollback(t *testing.T, resume bool) {
	t.Helper()
	ctx := t.Context()
	f, sup, _ := newSupervisorFixture(t)
	allowTestBinaries(f, "sh")
	taskID := f.createApprovedTask(t, "Coordinator launch rollback", []string{"pkg/a.go"})
	taskKey := lookupRecoveryTaskKey(t, ctx, f.app, taskID)
	d, _ := prepareDispatchPlanBinding(t, f, sup, taskID, taskKey, 1, resume)
	wt, branch, head := d.WorktreePath, d.Branch, ""
	if resume {
		var err error
		head, err = f.app.repos[f.app.project].WorktreeHead(ctx, wt, branch)
		if err != nil {
			t.Fatal(err)
		}
	} else {
		wt, branch, head = mustCreateTestWorktree(t, f.app, taskKey)
	}
	dirtyFile := filepath.Join(wt, "pkg", "a.go")
	content := "package pkg\n// uncommitted resume work\n"
	if resume {
		if err := os.MkdirAll(filepath.Dir(dirtyFile), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dirtyFile, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	profile := coordinator.RunnerProfile{
		Binary: "sh", Args: []string{"-c", "exec sleep 30"}, PromptMode: coordinator.PromptModeStdin, Parser: coordinator.ParserText,
	}
	launch, err := sup.prepareDispatchLaunch(ctx, d, profile)
	if err != nil {
		t.Fatal(err)
	}
	launch.spec.wtPath, launch.spec.branch, launch.spec.baseSHA, launch.spec.resumed = wt, branch, head, resume
	attempt, cancel := context.WithCancel(ctx)
	defer cancel()
	var canceledRun int64
	err = sup.registerAndLaunchDispatch(attempt, launch, nil, func(workRunID int64, _ string) (string, error) {
		canceledRun = workRunID
		cancel()
		return "", attempt.Err()
	})
	if !errors.Is(err, context.Canceled) || canceledRun == 0 || sup.HasActiveDispatch(d.ID) {
		t.Fatalf("cancelled launch returned %v, run=%d, process active=%t", err, canceledRun, sup.HasActiveDispatch(d.ID))
	}
	var ended bool
	if err := f.app.db.QueryRow(ctx, "SELECT ended_at IS NOT NULL FROM work_run WHERE id = $1", canceledRun).Scan(&ended); err != nil || !ended {
		t.Fatalf("aborted work run must end, ended=%t, err=%v", ended, err)
	}

	if resume {
		got, err := os.ReadFile(dirtyFile)
		if err != nil || string(got) != content {
			t.Fatalf("saved worktree changed during rollback: %q, err=%v", got, err)
		}
	} else {
		if _, err := os.Stat(wt); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("fresh worktree survived rollback: %v", err)
		}
		launch.spec.wtPath, launch.spec.branch, launch.spec.baseSHA = mustCreateTestWorktree(t, f.app, taskKey)
	}
	if err := sup.registerAndLaunchDispatch(ctx, launch, nil, func(id int64, _ string) (string, error) {
		if id == canceledRun {
			t.Fatal("retry reused the abandoned work run")
		}
		return "continue", nil
	}); err != nil {
		t.Fatalf("same dispatch could not be launched after rollback: %v", err)
	}
	if !sup.HasActiveDispatch(d.ID) {
		t.Fatal("retry did not publish an active process")
	}
	if err := sup.StopDispatch(ctx, d.ID); err != nil {
		t.Fatal(err)
	}
}
