package coordination

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/riskpath"
)

const (
	attentionMaxDeliveryAttempts = 5
	attentionRetryBaseSeconds    = 5
	attentionRetryCardKind       = "task_attention_retry"
)

type AttentionDeliveryFailure string

const (
	AttentionDeliveryFailed   AttentionDeliveryFailure = "delivery_failed"
	AttentionWorkerStopped    AttentionDeliveryFailure = "worker_stopped"
	AttentionDeliveryRefused  AttentionDeliveryFailure = "delivery_refused"
	attentionRecoveryDeclined AttentionDeliveryFailure = "recovery_declined"
	attentionRecoveryExpired  AttentionDeliveryFailure = "recovery_expired"
)

// AttentionRetryScope identifies the exact run a scheduler can recover.
type AttentionRetryScope struct {
	ProjectID     string `json:"project_id"`
	TaskID        string `json:"task_id"`
	PartKey       string `json:"part_key"`
	PlanRev       int32  `json:"plan_rev"`
	TaskRev       int64  `json:"task_rev"`
	OriginalRunID int64  `json:"original_run_id"`
}

type attentionRecoveryAction struct {
	AttentionRetryScope
	Kind        string                   `json:"kind"`
	AttentionID int64                    `json:"attention_id"`
	Attempt     int32                    `json:"attempt"`
	Reason      AttentionDeliveryFailure `json:"reason"`
}

// RecordAttentionDeliveryFailure handles one worker assignment. The assigned
// run and attempt number fence duplicate callbacks and late worker results.
// The caller obtains both from the delivery it handled.
func (c *Engine) RecordAttentionDeliveryFailure(ctx context.Context, taskID string, attentionID, runID int64, attempt int32, reason AttentionDeliveryFailure) error {
	switch reason {
	case AttentionDeliveryFailed, AttentionWorkerStopped, AttentionDeliveryRefused:
	default:
		return fmt.Errorf("unknown Task Attention delivery failure %q", reason)
	}
	return c.attentionRetryTransaction(ctx, taskID, func(tx pgx.Tx, projectID, taskKey string, taskRev int64) (StreamEvent, error) {
		var planRev int32
		var part string
		err := tx.QueryRow(ctx, `
SELECT r.plan_rev, r.part
FROM task_attention a JOIN work_run r ON (r.id, r.task_id) = (a.assigned_run_id, a.task_id)
WHERE a.project_id = $1 AND a.task_id = $2 AND a.id = $3 AND a.status = 'waiting_worker'
    AND a.assigned_run_id = $4 AND a.attempt_count = $5 AND a.attempt_count > 0
    AND ($6 <> 'worker_stopped' OR r.ended_at IS NOT NULL)
FOR UPDATE OF a FOR SHARE OF r`, projectID, taskID, attentionID, runID, attempt, reason).Scan(&planRev, &part)
		if errors.Is(err, pgx.ErrNoRows) {
			return StreamEvent{}, nil
		}
		if err != nil {
			return StreamEvent{}, err
		}
		if reason != AttentionDeliveryRefused && attempt < attentionMaxDeliveryAttempts {
			delay := int64(attentionRetryBaseSeconds) << (attempt - 1)
			_, err := tx.Exec(ctx, `
UPDATE task_attention SET status = 'deferred', outcome_kind = $2,
    available_at = statement_timestamp() + $3::bigint * interval '1 second', assigned_run_id = NULL
WHERE id = $1`, attentionID, reason, delay)
			return StreamEvent{}, err
		}

		action := attentionRecoveryAction{
			AttentionRetryScope: AttentionRetryScope{
				ProjectID: projectID, TaskID: taskID, PartKey: part, PlanRev: planRev, TaskRev: taskRev, OriginalRunID: runID,
			},
			Kind: attentionRetryCardKind, AttentionID: attentionID, Attempt: attempt, Reason: reason,
		}
		if reason != AttentionDeliveryRefused {
			if err := checkAttentionRetryRun(ctx, tx, action.AttentionRetryScope); err == nil {
				return retryAttentionCard(ctx, tx, c.app.Project, taskKey, action, true)
			} else if !errors.Is(err, pgx.ErrNoRows) {
				return StreamEvent{}, err
			}
		}
		return retryAttentionCard(ctx, tx, c.app.Project, taskKey, action, false)
	})
}

// ResolveAttentionRetry applies an existing operator card decision. Repeated
// reads of an accepted decision return the originally issued grant ID.
func (c *Engine) ResolveAttentionRetry(ctx context.Context, taskID string, attentionID int64) (int64, error) {
	var grantID int64
	err := c.attentionRetryTransaction(ctx, taskID, func(tx pgx.Tx, projectID, taskKey string, taskRev int64) (StreamEvent, error) {
		var status string
		var cardID, runID int64
		var attempt, planRev int32
		var part string
		err := tx.QueryRow(ctx, `
SELECT a.status, a.action_card_id, r.id, a.attempt_count, r.plan_rev, r.part
FROM task_attention a JOIN work_run r ON (r.id, r.task_id) = (a.assigned_run_id, a.task_id)
WHERE a.project_id = $1 AND a.task_id = $2 AND a.id = $3 AND a.outcome_kind IN ('retry_approval', 'retry_grant')
FOR UPDATE OF a`, projectID, taskID, attentionID).Scan(&status, &cardID, &runID, &attempt, &planRev, &part)
		if err != nil {
			return StreamEvent{}, err
		}
		if status == "completed" {
			err := tx.QueryRow(ctx, `SELECT id FROM attention_retry_grant WHERE action_card_id = $1`, cardID).Scan(&grantID)
			return StreamEvent{}, err
		}
		if status != "waiting_approval" {
			return StreamEvent{}, pgx.ErrNoRows
		}
		var proposed json.RawMessage
		var decision, actor string
		var cardLive bool
		err = tx.QueryRow(ctx, `
SELECT proposed_action, status, decided_by, expires_at > clock_timestamp()
FROM coordinator_action_card WHERE id = $1 AND kind = $2 AND confidentiality = 'private'
FOR UPDATE`, cardID, coordinator.CardKindEscalationA3).Scan(&proposed, &decision, &actor, &cardLive)
		if err != nil {
			return StreamEvent{}, err
		}
		if decision == coordinator.CardStatusPending && cardLive {
			return StreamEvent{}, nil
		}
		scope := AttentionRetryScope{ProjectID: projectID, TaskID: taskID, PartKey: part, PlanRev: planRev, TaskRev: taskRev, OriginalRunID: runID}
		var action attentionRecoveryAction
		if decision == coordinator.CardStatusAccepted && cardLive && json.Unmarshal(proposed, &action) == nil &&
			action.Kind == attentionRetryCardKind && action.AttentionID == attentionID && action.AttentionRetryScope == scope &&
			action.Attempt == attempt && attempt >= attentionMaxDeliveryAttempts &&
			(action.Reason == AttentionWorkerStopped || action.Reason == AttentionDeliveryFailed) {
			grantID, err = issueAttentionRetryGrant(ctx, tx, action, cardID, actor)
			if !errors.Is(err, pgx.ErrNoRows) {
				return StreamEvent{}, err
			}
		}
		if decision == coordinator.CardStatusPending {
			if _, err := dbgen.New(tx).CoordinatorCardMarkExpired(ctx, cardID); err != nil {
				return StreamEvent{}, err
			}
		}
		fallback := attentionRecoveryAction{AttentionRetryScope: scope, AttentionID: attentionID, Attempt: attempt}
		switch {
		case decision == coordinator.CardStatusRejected:
			fallback.Reason = attentionRecoveryDeclined
		case !cardLive || decision == coordinator.CardStatusExpired:
			fallback.Reason = attentionRecoveryExpired
		}
		return retryAttentionCard(ctx, tx, c.app.Project, taskKey, fallback, false)
	})
	if err != nil {
		return 0, err
	}
	return grantID, nil
}

func (c *Engine) attentionRetryTransaction(ctx context.Context, taskID string, fn func(pgx.Tx, string, string, int64) (StreamEvent, error)) error {
	var event StreamEvent
	err := pgx.BeginFunc(ctx, c.app.DB, func(tx pgx.Tx) error {
		project, err := dbgen.New(tx).GetProjectIdentity(ctx, c.app.Project)
		if err != nil {
			return err
		}
		number, taskRev, err := lockAttentionRetryTask(ctx, tx, taskID)
		if err != nil {
			return err
		}
		taskKey := riskpath.FormatTaskKey(effectiveTaskPrefix(c.app), number)
		event, err = fn(tx, project.ProjectID, taskKey, taskRev)
		return err
	})
	if err == nil && event.Kind != "" {
		c.app.PublishEvent(event)
	}
	return err
}

func lockAttentionRetryTask(ctx context.Context, tx pgx.Tx, taskID string) (number, taskRev int64, err error) {
	err = tx.QueryRow(ctx, `
SELECT i.number, i.task_rev FROM item i JOIN task t ON t.id = i.task_id
WHERE t.id = $1 FOR NO KEY UPDATE OF t, i`, taskID).Scan(&number, &taskRev)
	return
}

func checkAttentionRetryRun(ctx context.Context, tx pgx.Tx, s AttentionRetryScope) error {
	var id int64
	return tx.QueryRow(ctx, `
SELECT r.id FROM work_run r
JOIN task t ON t.id = r.task_id
JOIN current_plan p ON (p.task_id, p.plan_rev) = (r.task_id, r.plan_rev)
JOIN current_part cp ON (cp.task_id, cp.plan_rev, cp.part) = (r.task_id, r.plan_rev, r.part)
WHERE r.id = $1 AND (r.task_id, r.plan_rev, r.part) = ($2, $3, $4)
    AND r.ended_at IS NOT NULL AND r.outcome = 'stopped' AND NOT r.tainted
    AND r.parent_run_id IS NULL AND r.session_mode IN ('standard', 'wave_worker')
    AND t.closed_status IS NULL AND p.verdict = 'approve'
    AND cp.state IN ('missing', 'stale', 'resubmit', 'returned')
    AND NOT EXISTS (SELECT FROM work_run newer WHERE newer.task_id = r.task_id AND newer.part = r.part
                    AND newer.parent_run_id IS NULL AND (newer.id > r.id OR newer.ended_at IS NULL))
FOR SHARE OF r`, s.OriginalRunID, s.TaskID, s.PlanRev, s.PartKey).Scan(&id)
}

func retryAttentionCard(ctx context.Context, tx pgx.Tx, projectKey, taskKey string, action attentionRecoveryAction, recovery bool) (StreamEvent, error) {
	q := dbgen.New(tx)
	claim := attentionClaim{taskID: action.TaskID, ids: []int64{action.AttentionID}}
	sources, err := loadAttentionSources(ctx, tx, action.ProjectID, claim, false)
	if err != nil {
		return StreamEvent{}, err
	}
	refs := make([]string, 0, len(sources))
	for _, source := range sources {
		refs = append(refs, source.URI)
	}
	rationale, err := json.Marshal(refs)
	if err != nil {
		return StreamEvent{}, err
	}
	status, kind := "escalated", "operator_escalation"
	title := "Task Attention delivery needs a decision"
	summary := "Review the task thread and decide how to follow up."
	switch action.Reason {
	case AttentionDeliveryRefused:
		summary = "The worker declined delivery. Review the task thread and decide how to follow up."
	case attentionRecoveryDeclined:
		summary = "The operator declined a recovery attempt. Review the task thread and decide how to follow up."
	case attentionRecoveryExpired:
		summary = "The recovery approval window expired. Review the task thread and decide how to follow up."
	}
	payload := json.RawMessage(`{}`)
	var deadline *time.Time
	if recovery && len(sources) > 0 {
		status, kind = "waiting_approval", "retry_approval"
		title = "Approve one Task Attention recovery attempt"
		summary = "Automatic delivery attempts are exhausted. Approve one attempt on the existing part or decline recovery."
		payload, err = json.Marshal(action)
		if err != nil {
			return StreamEvent{}, err
		}
		if err := tx.QueryRow(ctx, `SELECT clock_timestamp() + interval '30 minutes'`).Scan(&deadline); err != nil {
			return StreamEvent{}, err
		}
	}
	rev, err := q.BumpDeskRev(ctx)
	if err != nil {
		return StreamEvent{}, err
	}
	key := fmt.Sprintf("task_attention_retry:%s:%d:%s", action.ProjectID, action.AttentionID, kind)
	digest := fmt.Sprintf("%s:%d:%d:%d", key, action.TaskRev, action.OriginalRunID, action.Attempt)
	turnID, err := insertAttentionServiceTurn(ctx, tx, projectKey, key, digest, rev)
	if err != nil {
		return StreamEvent{}, err
	}
	card, err := q.CoordinatorCardInsert(ctx, dbgen.CoordinatorCardInsertParams{
		TurnID: turnID, Kind: coordinator.CardKindEscalationA3, Priority: 2, RiskLevel: coordinator.RiskLow,
		Confidentiality: coordinator.IntakeConfidentialityPrivate, DedupeKey: key, StateDigest: digest,
		TaskKey: taskKey, PartKey: action.PartKey, Title: title, Summary: summary, Rationale: rationale,
		ProposedAction: payload, ExpiresAt: deadline,
	})
	if err != nil {
		return StreamEvent{}, err
	}
	_, err = tx.Exec(ctx, `
UPDATE task_attention SET status = $2, outcome_kind = $3, outcome_ref = $4, action_card_id = $5,
    completed_at = CASE WHEN $2 = 'escalated' THEN clock_timestamp() END
WHERE id = $1`, action.AttentionID, status, kind, fmt.Sprintf("card:%d", card.ID), card.ID)
	return StreamEvent{Rev: rev, Kind: "coordinator_card", Task: taskKey, Request: card.ID, Private: true}, err
}

func issueAttentionRetryGrant(ctx context.Context, tx pgx.Tx, a attentionRecoveryAction, cardID int64, actor string) (int64, error) {
	if err := checkAttentionRetryRun(ctx, tx, a.AttentionRetryScope); err != nil {
		return 0, err
	}
	sources, err := loadAttentionSources(ctx, tx, a.ProjectID, attentionClaim{taskID: a.TaskID, ids: []int64{a.AttentionID}}, false)
	if err != nil {
		return 0, err
	}
	if len(sources) == 0 {
		return 0, pgx.ErrNoRows
	}
	var id int64
	err = tx.QueryRow(ctx, `
WITH grant_row AS (
    INSERT INTO attention_retry_grant (attention_id, project_id, task_id, part_key, plan_rev, task_rev,
        original_run_id, action_card_id, attempt_no, max_attempts, next_retry_at, expires_at, granted_by_actor, reason)
    SELECT $1, $2, $3, $4, $5, $6, $7, c.id, $9::integer + 1, $10,
        statement_timestamp(), c.expires_at, $11, $12
    FROM coordinator_action_card c WHERE c.id = $8 AND c.expires_at > statement_timestamp() AND btrim($11) <> ''
    ON CONFLICT DO NOTHING RETURNING id
)
UPDATE task_attention a SET status = 'completed', outcome_kind = 'retry_grant', completed_at = clock_timestamp()
FROM grant_row WHERE a.id = $1 RETURNING grant_row.id`, a.AttentionID, a.ProjectID, a.TaskID, a.PartKey, a.PlanRev,
		a.TaskRev, a.OriginalRunID, cardID, a.Attempt, attentionMaxDeliveryAttempts, actor, a.Reason).Scan(&id)
	return id, err
}

// ConsumeAttentionRetryGrant is called after the scheduler's admission gates
// and before inserting the new run. Both writes belong to the same transaction.
// ErrNoRows means the grant cannot be used for this admission, including replay.
func ConsumeAttentionRetryGrant(ctx context.Context, tx pgx.Tx, grantID int64, scope AttentionRetryScope) error {
	_, taskRev, err := lockAttentionRetryTask(ctx, tx, scope.TaskID)
	if err != nil {
		return err
	}
	if taskRev != scope.TaskRev {
		return pgx.ErrNoRows
	}
	if err := checkAttentionRetryRun(ctx, tx, scope); err != nil {
		return err
	}
	return tx.QueryRow(ctx, `
WITH instant AS (SELECT clock_timestamp() AS ts)
UPDATE attention_retry_grant g SET status = 'consumed', consumed_at = instant.ts FROM instant
WHERE g.id = $1 AND (g.project_id, g.task_id, g.part_key, g.plan_rev, g.task_rev, g.original_run_id) = ($2, $3, $4, $5, $6, $7)
    AND g.status = 'granted' AND g.next_retry_at <= instant.ts AND instant.ts < g.expires_at
RETURNING g.id`, grantID, scope.ProjectID, scope.TaskID, scope.PartKey, scope.PlanRev, scope.TaskRev, scope.OriginalRunID).Scan(&grantID)
}
