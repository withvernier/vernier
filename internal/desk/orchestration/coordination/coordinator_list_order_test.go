package coordination_test

import (
	"context"
	"encoding/json"
	"slices"
	"testing"

	"vernier/internal/desk/dbgen"
)

func insertDispatchWithStatus(t *testing.T, q *dbgen.Queries, taskKey, partKey string, priority int32, status string) dbgen.CoordinatorDispatch {
	t.Helper()
	ctx := t.Context()
	d, err := q.CoordinatorUpsertPendingDispatch(ctx, dbgen.CoordinatorUpsertPendingDispatchParams{
		TaskKey:     taskKey,
		TaskTitle:   taskKey,
		PartKey:     partKey,
		PlanVersion: 1,
		Repo:        "repo",
		Priority:    priority,
		ProfileID:   "codex",
		BaseRef:     "main",
		Paths:       json.RawMessage("[]"),
	})
	if err != nil {
		t.Fatalf("upsert %s/%s: %v", taskKey, partKey, err)
	}
	return transitionDispatchStatus(t, ctx, q, d, status)
}

func transitionDispatchStatus(t *testing.T, ctx context.Context, q *dbgen.Queries, d dbgen.CoordinatorDispatch, status string) dbgen.CoordinatorDispatch {
	t.Helper()
	var err error
	switch status {
	case "pending_confirm":
		return d
	case "skipped":
		d, err = q.CoordinatorSkipDispatch(ctx, d.ID)
	case "queued", "running", "stalled":
		d, err = q.CoordinatorApproveDispatch(ctx, dbgen.CoordinatorApproveDispatchParams{
			ID: d.ID, ProfileID: "codex", Holder: "holder-" + d.TaskKey,
		})
		if err == nil && (status == "running" || status == "stalled") {
			d, err = q.CoordinatorMarkDispatchRunning(ctx, dbgen.CoordinatorMarkDispatchRunningParams{
				ID: d.ID, WorkRunID: d.ID, Branch: "feat/" + d.TaskKey, WorktreePath: "wt/" + d.TaskKey,
			})
		}
		if err == nil && status == "stalled" {
			d, err = q.CoordinatorMarkDispatchStalled(ctx, d.ID)
		}
	case "completed", "failed", "stopped":
		exitCode := int32(0)
		if status == "failed" {
			exitCode = 1
		}
		d, err = q.CoordinatorFinishDispatch(ctx, dbgen.CoordinatorFinishDispatchParams{
			ID: d.ID, Status: status, ExitCode: &exitCode,
		})
	default:
		t.Fatalf("unsupported status %q", status)
	}
	if err != nil {
		t.Fatalf("transition %s/%s to %s: %v", d.TaskKey, d.PartKey, status, err)
	}
	return d
}

func TestCoordinatorListDispatchesOrder(t *testing.T) {
	t.Run("active_by_status_priority_id_desc_and_terminal_strictly_by_id_desc", func(t *testing.T) {
		f := newCoordinatorFixture(t)
		q := dbgen.New(f.app.db)

		// Older terminal records with highest priority (P0).
		termOldP0Completed := insertDispatchWithStatus(t, q, "VRN-101", "R1", 0, "completed")
		termOldP0Failed := insertDispatchWithStatus(t, q, "VRN-102", "R1", 0, "failed")
		termOldP0Skipped := insertDispatchWithStatus(t, q, "VRN-103", "R1", 0, "skipped")

		// Active records across all 4 active statuses with varied priorities and equal-priority tie-breakers.
		pendingP2 := insertDispatchWithStatus(t, q, "VRN-201", "R1", 2, "pending_confirm")
		pendingP0 := insertDispatchWithStatus(t, q, "VRN-202", "R1", 0, "pending_confirm")

		queuedP1Older := insertDispatchWithStatus(t, q, "VRN-203", "R1", 1, "queued")
		queuedP1Newer := insertDispatchWithStatus(t, q, "VRN-204", "R1", 1, "queued")
		queuedP0 := insertDispatchWithStatus(t, q, "VRN-205", "R1", 0, "queued")

		runningP2 := insertDispatchWithStatus(t, q, "VRN-206", "R1", 2, "running")
		runningP1Older := insertDispatchWithStatus(t, q, "VRN-207", "R1", 1, "running")
		runningP1Newer := insertDispatchWithStatus(t, q, "VRN-208", "R1", 1, "running")

		stalledP1 := insertDispatchWithStatus(t, q, "VRN-209", "R1", 1, "stalled")
		stalledP0 := insertDispatchWithStatus(t, q, "VRN-210", "R1", 0, "stalled")

		// Newer terminal records with lower priority (P1/P2) must precede older P0 terminal records.
		termNewP2Stopped := insertDispatchWithStatus(t, q, "VRN-301", "R1", 2, "stopped")
		termNewP1Failed := insertDispatchWithStatus(t, q, "VRN-302", "R1", 1, "failed")
		termNewP2Failed := insertDispatchWithStatus(t, q, "VRN-303", "R1", 2, "failed")

		got, err := q.CoordinatorListDispatches(t.Context(), 50)
		if err != nil {
			t.Fatalf("CoordinatorListDispatches: %v", err)
		}

		wantIDs := []int64{
			// stalled: priority ASC, id DESC
			stalledP0.ID, stalledP1.ID,
			// running: priority ASC, id DESC
			runningP1Newer.ID, runningP1Older.ID, runningP2.ID,
			// queued: priority ASC, id DESC
			queuedP0.ID, queuedP1Newer.ID, queuedP1Older.ID,
			// pending_confirm: priority ASC, id DESC
			pendingP0.ID, pendingP2.ID,
			// terminal: strictly id DESC regardless of priority or terminal status
			termNewP2Failed.ID, termNewP1Failed.ID, termNewP2Stopped.ID,
			termOldP0Skipped.ID, termOldP0Failed.ID, termOldP0Completed.ID,
		}
		gotIDs := make([]int64, 0, len(got))
		for _, d := range got {
			gotIDs = append(gotIDs, d.ID)
		}
		if !slices.Equal(gotIDs, wantIDs) {
			t.Fatalf("unexpected dispatch order:\ngot:  %v\nwant: %v", gotIDs, wantIDs)
		}
	})

	t.Run("old_terminal_p0_does_not_evict_fresh_p1_p2_failures_under_limit", func(t *testing.T) {
		f := newCoordinatorFixture(t)
		q := dbgen.New(f.app.db)

		// Several old P0 terminal records that previously occupied the top of the limited list.
		_ = insertDispatchWithStatus(t, q, "VRN-401", "R1", 0, "completed")
		_ = insertDispatchWithStatus(t, q, "VRN-402", "R1", 0, "failed")
		_ = insertDispatchWithStatus(t, q, "VRN-403", "R1", 0, "stopped")

		// Fresh P1 and P2 failures inserted later (higher IDs).
		freshP1Fail := insertDispatchWithStatus(t, q, "VRN-404", "R1", 1, "failed")
		freshP2Fail := insertDispatchWithStatus(t, q, "VRN-405", "R1", 2, "failed")

		got, err := q.CoordinatorListDispatches(t.Context(), 2)
		if err != nil {
			t.Fatalf("CoordinatorListDispatches(limit=2): %v", err)
		}
		if len(got) != 2 {
			t.Fatalf("CoordinatorListDispatches(limit=2): got %d rows, want 2", len(got))
		}
		wantIDs := []int64{freshP2Fail.ID, freshP1Fail.ID}
		gotIDs := []int64{got[0].ID, got[1].ID}
		if !slices.Equal(gotIDs, wantIDs) {
			t.Fatalf("fresh P1/P2 failures evicted by old P0 terminal rows:\ngot:  %v\nwant: %v", gotIDs, wantIDs)
		}
	})
}
