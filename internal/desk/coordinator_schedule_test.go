package desk

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
	"vernier/internal/schedule"
)

func TestCoordinatorScheduleTimeoutKeepsPendingAndRejectsCardSnapshot(t *testing.T) {
	f := newCoordinatorFixture(t)
	f.createApprovedTask(t, "Ready task", []string{"pkg/a.go"})
	c := f.app.coordinatorEngine()
	ctx := t.Context()
	before, err := c.Refresh(ctx, "test_baseline", 0)
	if err != nil || before.ReadyCount != 1 || len(before.Dispatches) != 1 {
		t.Fatalf("expected one pending dispatch, got %+v: %v", before, err)
	}
	id := before.Dispatches[0].ID
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	shim := fmt.Sprintf(`#!/bin/sh
case "$*" in
  *"rev-parse --verify refs/heads/main^{commit}"*) exec /bin/sleep 30 ;;
esac
exec "%s" "$@"
`, git)
	if err := os.WriteFile(filepath.Join(dir, "git"), []byte(shim), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))

	_, err = c.Refresh(ctx, "test_timeout", 0)
	assertScheduleTimeout(t, err)
	q := dbgen.New(f.app.db)
	row, err := q.CoordinatorGetDispatchByID(ctx, id)
	if err != nil || row.Status != coordinator.DispatchPendingConfirm || f.sup.startedCount() != 0 {
		t.Fatalf("refresh altered the pending dispatch: %+v, err=%v, starts=%d", row, err, f.sup.startedCount())
	}
	chief := &deskChiefEngine{app: f.app}
	_, err = chief.listCards(ctx, "", "", "", 10)
	assertScheduleTimeout(t, err)
}

func assertScheduleTimeout(t *testing.T, err error) {
	t.Helper()
	var failure *schedule.AssessmentFailure
	if !errors.As(err, &failure) || !errors.Is(err, context.DeadlineExceeded) || failure.Code != "assessment_timeout" {
		t.Fatalf("expected scheduling timeout, got %v", err)
	}
}
