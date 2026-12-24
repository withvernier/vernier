package coordination

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/pgops"
)

const (
	attentionPollInterval  = 250 * time.Millisecond
	attentionRiverInterval = time.Second
	attentionLeaseSeconds  = 30
)

// ready groups are recalculated from commit-visible rows. A gap of at least two
// seconds starts a new group, even when Desk was offline when the gap began.
const attentionReadyGroups = `
WITH pending AS (
	SELECT id, task_id, created_at,
		min(created_at) OVER w AS first_at,
		lag(created_at) OVER w AS prev_at
	FROM task_attention
	WHERE project_id = $1 AND ($2::uuid IS NULL OR task_id = $2)
		AND status = 'pending' AND available_at <= statement_timestamp()
	WINDOW w AS (PARTITION BY task_id ORDER BY created_at, id)
), windows AS (
	SELECT *, min(created_at) FILTER (WHERE created_at >= prev_at + interval '2 seconds')
		OVER (PARTITION BY task_id) AS next_window_at
	FROM pending
), groups AS (
	SELECT task_id, array_agg(id ORDER BY created_at, id) AS ids,
		least(max(created_at) + interval '2 seconds', min(first_at) + interval '10 seconds') AS due_at
	FROM windows
	WHERE created_at < first_at + interval '10 seconds'
		AND (next_window_at IS NULL OR created_at < next_window_at)
	GROUP BY task_id
	UNION ALL
	SELECT task_id, ARRAY[id], available_at
	FROM task_attention
	WHERE project_id = $1 AND ($2::uuid IS NULL OR task_id = $2) AND status = 'deferred'
	UNION ALL
	SELECT task_id, array_agg(id ORDER BY created_at, id), max(claim_until)
	FROM task_attention
	WHERE project_id = $1 AND ($2::uuid IS NULL OR task_id = $2) AND status IN ('claimed', 'routing')
	GROUP BY task_id, claim_token
), ready AS (
	SELECT g.*
	FROM groups g
	WHERE g.due_at <= statement_timestamp()
		AND NOT EXISTS (
			SELECT FROM task_attention a
			WHERE a.project_id = $1 AND a.task_id = g.task_id
				AND a.status IN ('claimed', 'routing') AND a.claim_until > statement_timestamp()
		)
)
`

const attentionLockTask = attentionReadyGroups + `
SELECT t.id
FROM ready r JOIN task t ON t.id = r.task_id
ORDER BY r.due_at, r.ids[1]
LIMIT 1 FOR NO KEY UPDATE OF t SKIP LOCKED
`

// A fresh statement checks eligibility again under the task lock. Every row of
// the group receives the same lease generation, or the whole group stays queued.
const attentionClaimGroup = attentionReadyGroups + `
, chosen AS (
	SELECT ids FROM ready ORDER BY due_at, ids[1] LIMIT 1
), locked AS (
	SELECT a.id
	FROM task_attention a JOIN chosen c ON a.id = ANY(c.ids)
	FOR UPDATE OF a SKIP LOCKED
), lease AS (
	SELECT gen_random_uuid() AS token, clock_timestamp() + make_interval(secs => $3::integer) AS deadline
)
UPDATE task_attention a
SET status = 'claimed', claim_token = lease.token, claim_until = lease.deadline,
	attempt_count = a.attempt_count + 1
FROM chosen, lease
WHERE a.id = ANY(chosen.ids)
	AND cardinality(chosen.ids) = (SELECT count(*) FROM locked)
RETURNING a.id, a.claim_token::text
`

type attentionClaim struct {
	taskID string
	token  string
	ids    []int64
}

type attentionReconcileArgs struct{}

func (attentionReconcileArgs) Kind() string { return "task_attention_reconcile" }

type attentionReconcileWorker struct {
	river.WorkerDefaults[attentionReconcileArgs]
	engine *Engine
}

func (w *attentionReconcileWorker) Work(ctx context.Context, _ *river.Job[attentionReconcileArgs]) error {
	return w.engine.ReconcileOnce(ctx)
}

// RegisterAttentionReconciler registers the worker and returns its schedule.
// Each pass picks up durable obligations from before startup and new commits.
func (c *Engine) RegisterAttentionReconciler(workers *river.Workers) *river.PeriodicJob {
	river.AddWorker(workers, &attentionReconcileWorker{engine: c})
	return river.NewPeriodicJob(river.PeriodicInterval(attentionRiverInterval), func() (river.JobArgs, *river.InsertOpts) {
		return attentionReconcileArgs{}, &river.InsertOpts{
			Queue:       AttentionRiverQueue,
			MaxAttempts: 1, // The next pass retries any outstanding work.
			UniqueOpts: river.UniqueOpts{ByState: []rivertype.JobState{
				rivertype.JobStateAvailable, rivertype.JobStatePending, rivertype.JobStateRunning,
				rivertype.JobStateRetryable, rivertype.JobStateScheduled,
			}},
		}
	}, &river.PeriodicJobOpts{RunOnStart: true})
}

func (c *Engine) runAttentionReconciler(ctx context.Context) {
	if c.app.DB == nil || c.app.Project == "" {
		return
	}
	host, _ := c.app.RuntimeHost.(interface{ AttentionRiverActive() bool })
	ticker := time.NewTicker(attentionPollInterval)
	defer ticker.Stop()
	for ctx.Err() == nil {
		if host != nil && host.AttentionRiverActive() {
			return
		}
		pgops.LogNonFatalErr("attention.reconcile", c.ReconcileOnce(ctx), context.Canceled)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// ReconcileOnce claims and routes a bounded batch of due attention obligations.
func (c *Engine) ReconcileOnce(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, coordinatorRefreshWindow)
	defer cancel()
	project, err := dbgen.New(c.app.DB).GetProjectIdentity(ctx, c.app.Project)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	for i := 0; i < 32; i++ {
		claim, err := c.claimAttention(ctx, project.ProjectID)
		if err != nil || len(claim.ids) == 0 {
			return err
		}
		// If routing fails, its transaction rolls back and the group becomes
		// eligible again when the lease expires. Other tasks can still progress.
		err = c.routeAttention(ctx, project.ProjectID, claim)
		pgops.LogNonFatalErr("attention.route", err, pgx.ErrNoRows, context.Canceled)
	}
	return nil
}

func (c *Engine) claimAttention(ctx context.Context, projectID string) (claim attentionClaim, err error) {
	err = pgx.BeginFunc(ctx, c.app.DB, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, attentionLockTask, projectID, nil).Scan(&claim.taskID); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, attentionClaimGroup, projectID, claim.taskID, attentionLeaseSeconds)
		if err != nil {
			return err
		}
		type claimedRow struct {
			ID    int64
			Token string
		}
		claimed, err := pgx.CollectRows(rows, pgx.RowToStructByPos[claimedRow])
		if err != nil {
			return err
		}
		for _, row := range claimed {
			claim.ids = append(claim.ids, row.ID)
			claim.token = row.Token
		}
		return nil
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return attentionClaim{}, nil
	}
	return claim, err
}

const attentionPublicSource = `
	NOT l.private AND mp.confidentiality = 'public'
	AND mp.integrity = 'trusted' AND mp.authorship = 'human_direct'`

func advanceAttentionClaim(ctx context.Context, tx pgx.Tx, projectID string, claim attentionClaim, from, to string, cardID *int64) error {
	q := dbgen.New(tx)
	for _, id := range claim.ids {
		state := dbgen.UpdateTaskAttentionStatusParams{
			ProjectID: projectID, ID: id, ClaimToken: claim.token, ExpectedStatus: from, NextStatus: to,
			ActionCardID: cardID,
		}
		if cardID != nil {
			kind, ref := "operator_escalation", fmt.Sprintf("card:%d", *cardID)
			state.OutcomeKind, state.OutcomeRef = &kind, &ref
		}
		if _, err := q.UpdateTaskAttentionStatus(ctx, state); err != nil {
			return err
		}
	}
	return nil
}

func attentionLetterURI(id int64) string {
	return fmt.Sprintf("vernier://self/this/-/letters/%d", id)
}

func createAttentionEscalation(ctx context.Context, tx pgx.Tx, projectKey, projectID string, claim attentionClaim, taskKey string, taskRev, rev int64) (dbgen.CoordinatorActionCard, error) {
	rows, err := tx.Query(ctx, `
SELECT a.source_letter_id
FROM task_attention a
JOIN letter l ON l.id = a.source_letter_id
JOIN message_provenance mp ON mp.message_id = l.id
WHERE a.project_id = $1 AND a.id = ANY($2) AND `+attentionPublicSource+`
ORDER BY a.created_at, a.id FOR SHARE OF l, mp`, projectID, claim.ids)
	if err != nil {
		return dbgen.CoordinatorActionCard{}, err
	}
	letters, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return dbgen.CoordinatorActionCard{}, err
	}
	references := make([]string, 0, len(letters))
	for _, letter := range letters {
		references = append(references, attentionLetterURI(letter))
	}
	rationale, err := json.Marshal(references)
	if err != nil {
		return dbgen.CoordinatorActionCard{}, err
	}

	effectKey := fmt.Sprintf("task_attention:%s:%d", projectID, minAttentionID(claim.ids))
	digest := fmt.Sprintf("%s:%d", effectKey, taskRev)
	turnID, err := insertAttentionServiceTurn(ctx, tx, projectKey, effectKey, digest, rev)
	if err != nil {
		return dbgen.CoordinatorActionCard{}, err
	}
	return dbgen.New(tx).CoordinatorCardInsert(ctx, dbgen.CoordinatorCardInsertParams{
		TurnID: turnID, Kind: coordinator.CardKindEscalationA3, Priority: 2, RiskLevel: coordinator.RiskLow,
		Confidentiality: coordinator.IntakeConfidentialityPrivate,
		DedupeKey:       effectKey, StateDigest: digest, TaskKey: taskKey,
		Title:     "Task thread needs attention",
		Summary:   "Automatic thread routing is unavailable. Review the thread and decide how to respond or follow up.",
		Rationale: rationale, ProposedAction: json.RawMessage("{}"),
	})
}

// Coordinator cards require a turn. A closed service session and a
// cancelled turn keep this fallback out of Chief resume and quiet guard.
func insertAttentionServiceTurn(ctx context.Context, tx pgx.Tx, projectKey, effectKey, digest string, rev int64) (int64, error) {
	var turnID int64
	err := tx.QueryRow(ctx, `
WITH session AS (
	INSERT INTO coordinator_session (project_key, profile_id, status)
	VALUES ($1, 'task_attention', 'closed')
	RETURNING id
)
INSERT INTO coordinator_turn (session_id, trigger_batch_id, trigger_kinds, trigger_rev, input_digest, status, ended_at)
SELECT id, $2, '["task_attention"]', $3, $4, 'cancelled', clock_timestamp() FROM session
RETURNING id`, projectKey, effectKey, rev, digest).Scan(&turnID)
	return turnID, err
}

func minAttentionID(ids []int64) int64 {
	id := ids[0]
	for _, next := range ids[1:] {
		id = min(id, next)
	}
	return id
}
