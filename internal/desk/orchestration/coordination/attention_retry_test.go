package coordination_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/orchestration/coordination"
)

type attentionRetryFixture struct {
	*coordTestFixture
	engine *coordination.Engine
	scope  coordination.AttentionRetryScope
	id     int64
	letter int64
}

func newAttentionRetryFixture(t *testing.T, attempt int32) attentionRetryFixture {
	t.Helper()
	f := newCoordinatorFixture(t)
	svc := f.app.coordination()
	svc.StopCoordinator()
	task := f.createApprovedTask(t, "Attention delivery retry", []string{"pkg/a.go"})
	run := insertAttentionRun(t, f, task, "R1")
	letter := sendRoutableAttention(t, f, task)
	rows := readAttentionRows(t, f, task)
	if len(rows) != 1 || rows[0].SourceLetterID != letter {
		t.Fatalf("expected one attention entry, got %+v", rows)
	}
	row := rows[0]
	execAttentionSQL(t, f, `UPDATE task_attention SET status = 'waiting_worker', assigned_run_id = $2, attempt_count = $3 WHERE id = $1`, row.ID, run, attempt)
	var taskRev int64
	var planRev int32
	err := f.app.db.QueryRow(t.Context(), `SELECT i.task_rev, r.plan_rev FROM item i JOIN work_run r ON i.task_id = r.task_id WHERE r.id = $1`, run).Scan(&taskRev, &planRev)
	if err != nil {
		t.Fatal(err)
	}
	return attentionRetryFixture{
		coordTestFixture: f, engine: svc.CoordinatorEngine(), id: row.ID, letter: letter,
		scope: coordination.AttentionRetryScope{
			ProjectID: row.ProjectID, TaskID: task, PartKey: "R1", PlanRev: planRev, TaskRev: taskRev, OriginalRunID: run,
		},
	}
}

func (f attentionRetryFixture) stopRun(t *testing.T) {
	t.Helper()
	execAttentionSQL(t, f.coordTestFixture, `UPDATE work_run SET ended_at = clock_timestamp(), outcome = 'stopped' WHERE id = $1`, f.scope.OriginalRunID)
}

func (f attentionRetryFixture) fail(t *testing.T, attempt int32, reason coordination.AttentionDeliveryFailure) {
	t.Helper()
	if err := f.engine.RecordAttentionDeliveryFailure(t.Context(), f.scope.TaskID, f.id, f.scope.OriginalRunID, attempt, reason); err != nil {
		t.Fatal(err)
	}
}

func (f attentionRetryFixture) attention(t *testing.T) dbgen.TaskAttention {
	t.Helper()
	rows := readAttentionRows(t, f.coordTestFixture, f.scope.TaskID)
	if len(rows) != 1 {
		t.Fatalf("expected one attention entry, got %+v", rows)
	}
	return rows[0]
}

func (f attentionRetryFixture) card(t *testing.T, status string) dbgen.CoordinatorActionCard {
	t.Helper()
	row := f.attention(t)
	if row.Status != status || row.ActionCardID == nil || row.OutcomeRef == nil || *row.OutcomeRef != fmt.Sprintf("card:%d", *row.ActionCardID) {
		t.Fatalf("expected %s with a card reference, got %+v", status, row)
	}
	card, err := dbgen.New(f.app.db).CoordinatorCardGetByID(t.Context(), *row.ActionCardID)
	if err != nil || card.Confidentiality != "private" || card.PartKey != "R1" || string(card.Rationale) != fmt.Sprintf(`["%s"]`, attentionURIForTest(f.letter)) {
		t.Fatalf("unexpected card %+v, %v", card, err)
	}
	return card
}

func TestAttentionRetryGrant(t *testing.T) {
	t.Run("delivery backoff fences late failures", func(t *testing.T) {
		f := newAttentionRetryFixture(t, 1)
		f.fail(t, 1, coordination.AttentionWorkerStopped)
		if row := f.attention(t); row.Status != "waiting_worker" {
			t.Fatalf("live assignment changed on an invalid stop: %+v", row)
		}
		f.stopRun(t)
		for i, seconds := range []int{5, 10, 20, 40} {
			attempt := int32(i + 1)
			execAttentionSQL(t, f.coordTestFixture, `UPDATE task_attention SET status = 'waiting_worker',
assigned_run_id = $2, attempt_count = $3 WHERE id = $1`, f.id, f.scope.OriginalRunID, attempt)
			var before, after time.Time
			if err := f.app.db.QueryRow(t.Context(), `SELECT clock_timestamp()`).Scan(&before); err != nil {
				t.Fatal(err)
			}
			f.fail(t, attempt-1, coordination.AttentionWorkerStopped)
			if row := f.attention(t); row.Status != "waiting_worker" {
				t.Fatalf("late failure changed attempt %d: %+v", attempt, row)
			}
			f.fail(t, attempt, coordination.AttentionWorkerStopped)
			row := f.attention(t)
			if err := f.app.db.QueryRow(t.Context(), `SELECT clock_timestamp()`).Scan(&after); err != nil {
				t.Fatal(err)
			}
			delay := time.Duration(seconds) * time.Second
			if row.Status != "deferred" || row.AttemptCount != attempt || row.AssignedRunID != nil ||
				row.OutcomeKind == nil || *row.OutcomeKind != "worker_stopped" ||
				row.AvailableAt.Before(before.Add(delay)) || row.AvailableAt.After(after.Add(delay)) {
				t.Fatalf("attempt %d: expected %s delay in deferred state, got %+v", attempt, delay, row)
			}
			f.fail(t, attempt, coordination.AttentionWorkerStopped)
			if replay := f.attention(t); !replay.AvailableAt.Equal(row.AvailableAt) {
				t.Fatalf("duplicate failure moved the deadline: %s to %s", row.AvailableAt, replay.AvailableAt)
			}
		}
	})

	t.Run("operator refusal creates a visible escalation", func(t *testing.T) {
		f := newAttentionRetryFixture(t, 5)
		f.stopRun(t)
		f.fail(t, 5, coordination.AttentionWorkerStopped)
		card := f.card(t, "waiting_approval")
		if grant, err := f.engine.ResolveAttentionRetry(t.Context(), f.scope.TaskID, f.id); err != nil || grant != 0 {
			t.Fatalf("pending card issued grant %d: %v", grant, err)
		}
		res := f.doOperator(t, http.MethodPost, fmt.Sprintf("/api/coordinator/cards/%d/decide", card.ID), coordination.CoordinatorCardDecideRequest{Decision: "reject"})
		if res.Code != http.StatusOK {
			t.Fatalf("reject: %d %s", res.Code, res.Body)
		}
		if grant, err := f.engine.ResolveAttentionRetry(t.Context(), f.scope.TaskID, f.id); err != nil || grant != 0 {
			t.Fatalf("rejected card issued grant %d: %v", grant, err)
		}
		escalation := f.card(t, "escalated")
		f.fail(t, 5, coordination.AttentionWorkerStopped)
		if escalation.ID == card.ID || f.card(t, "escalated").ID != escalation.ID || f.attention(t).CompletedAt == nil {
			t.Fatal("expected one terminal escalation with its own card")
		}
	})

	t.Run("worker refusal escalates without a recovery card", func(t *testing.T) {
		f := newAttentionRetryFixture(t, 1)
		f.fail(t, 1, coordination.AttentionDeliveryRefused)
		card := f.card(t, "escalated")
		f.fail(t, 1, coordination.AttentionDeliveryRefused)
		if card.ID != f.card(t, "escalated").ID || card.ExpiresAt != nil {
			t.Fatal("expected one durable escalation")
		}
	})

	t.Run("approved grant is scoped and one-shot", testAttentionRetryAdmission)
}

func testAttentionRetryAdmission(t *testing.T) {
	f := newAttentionRetryFixture(t, 5)
	f.stopRun(t)
	f.fail(t, 5, coordination.AttentionWorkerStopped)
	card := f.card(t, "waiting_approval")
	mustAcceptCard(t, f.coordTestFixture, card.ID, card.StateDigest)
	var grant int64
	for i := 0; i < 2; i++ {
		id, err := f.engine.ResolveAttentionRetry(t.Context(), f.scope.TaskID, f.id)
		if err != nil || id == 0 || (grant != 0 && id != grant) {
			t.Fatalf("resolution %d: id=%d, err=%v", i, id, err)
		}
		grant = id
	}
	var actor, reason, status string
	var attempt, limit int
	err := f.app.db.QueryRow(t.Context(), `SELECT granted_by_actor, reason, status, attempt_no, max_attempts FROM attention_retry_grant WHERE id = $1`, grant).
		Scan(&actor, &reason, &status, &attempt, &limit)
	if err != nil || actor == "" || reason != "worker_stopped" || status != "granted" || attempt != 6 || limit != 5 {
		t.Fatalf("invalid grant metadata: %s %s %s %d %d, %v", actor, reason, status, attempt, limit, err)
	}
	if row := f.attention(t); row.Status != "completed" || row.AttemptCount != 5 || row.OutcomeKind == nil || *row.OutcomeKind != "retry_grant" {
		t.Fatalf("invalid completion: %+v", row)
	}

	assertAttentionRetryGrantUnavailable(t, f, grant)
	rollback := errors.New("scheduler admission rolled back")
	consume := func(ctx context.Context, tx pgx.Tx) error {
		return coordination.ConsumeAttentionRetryGrant(ctx, tx, grant, f.scope)
	}
	if err := pgx.BeginFunc(t.Context(), f.app.db, func(tx pgx.Tx) error {
		if err := consume(t.Context(), tx); err != nil {
			return err
		}
		return rollback
	}); !errors.Is(err, rollback) {
		t.Fatalf("expected successful consumption before rollback: %v", err)
	}

	results := make(chan error, 2)
	start := make(chan struct{})
	for i := 0; i < cap(results); i++ {
		go func() {
			<-start
			ctx := t.Context()
			results <- pgx.BeginFunc(ctx, f.app.db, func(tx pgx.Tx) error { return consume(ctx, tx) })
		}()
	}
	close(start)
	var admitted int
	for i := 0; i < cap(results); i++ {
		if err := <-results; err == nil {
			admitted++
		} else if !errors.Is(err, pgx.ErrNoRows) {
			t.Error(err)
		}
	}
	var runCount int
	err = f.app.db.QueryRow(t.Context(), `SELECT count(*) FROM work_run WHERE task_id = $1`, f.scope.TaskID).Scan(&runCount)
	if admitted != 1 || runCount != 1 || err != nil {
		t.Fatalf("expected one grant consumption and preserved run history, got %d admissions, %d runs: %v", admitted, runCount, err)
	}
}

func assertAttentionRetryGrantUnavailable(t *testing.T, f attentionRetryFixture, grant int64) {
	t.Helper()
	wrongProject := f.scope
	wrongProject.ProjectID = "00000000-0000-0000-0000-000000000001"
	wrongRun := f.scope
	wrongRun.OriginalRunID++
	wrongPart := f.scope
	wrongPart.PartKey = "R2"
	stalePlan := f.scope
	stalePlan.PlanRev++
	for _, s := range []coordination.AttentionRetryScope{wrongProject, wrongRun, wrongPart, stalePlan} {
		err := pgx.BeginFunc(t.Context(), f.app.db, func(tx pgx.Tx) error {
			return coordination.ConsumeAttentionRetryGrant(t.Context(), tx, grant, s)
		})
		if !errors.Is(err, pgx.ErrNoRows) {
			t.Fatalf("grant accepted mismatched scope %+v: %v", s, err)
		}
	}
	for _, change := range []string{
		`UPDATE item SET task_rev = task_rev + 1 WHERE task_id = (SELECT task_id FROM attention_retry_grant WHERE id = $1)`,
		`UPDATE attention_retry_grant SET status = 'revoked' WHERE id = $1`,
		`UPDATE attention_retry_grant SET created_at = now() - interval '3 seconds',
            next_retry_at = now() - interval '2 seconds', expires_at = now() - interval '1 second' WHERE id = $1`,
		`UPDATE attention_retry_grant SET next_retry_at = expires_at - interval '1 second' WHERE id = $1`,
		`UPDATE work_run SET tainted = true WHERE id = (SELECT original_run_id FROM attention_retry_grant WHERE id = $1)`,
		`INSERT INTO work_run (task_id, plan_rev, part, root, branch, base_sha)
            SELECT task_id, plan_rev, part_key, 'new-root', 'new-branch', 'new-base' FROM attention_retry_grant WHERE id = $1`,
	} {
		err := pgx.BeginFunc(t.Context(), f.app.db, func(tx pgx.Tx) error {
			if _, err := tx.Exec(t.Context(), change, grant); err != nil {
				return err
			}
			return coordination.ConsumeAttentionRetryGrant(t.Context(), tx, grant, f.scope)
		})
		if !errors.Is(err, pgx.ErrNoRows) {
			t.Fatalf("grant accepted after %s: %v", change, err)
		}
	}
}
