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
	attentionSnoozeInterval = 250 * time.Millisecond
	attentionRiverInterval  = time.Second
	attentionLeaseSeconds   = 30
)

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

func (c *Engine) signalAttentionRiver() {
	if c == nil || c.attentionWake == nil {
		return
	}
	select {
	case c.attentionWake <- struct{}{}:
	default:
	}
}

func (c *Engine) hasOpenAttention(ctx context.Context) bool {
	rows, err := dbgen.New(c.app.DB).ListAttentionMetrics(ctx, dbgen.ListAttentionMetricsParams{
		Until: time.Now().Add(time.Hour),
	})
	if err != nil {
		return false
	}
	for _, row := range rows {
		switch row.Status {
		case "pending", "deferred", "claimed", "routing":
			return true
		}
	}
	return false
}

func (c *Engine) runAttentionRiver(ctx context.Context) {
	if c.app == nil || c.app.DB == nil || c.app.Project == "" {
		return
	}
	if host, ok := c.app.RuntimeHost.(interface{ AttentionRiverManaged() bool }); ok && host.AttentionRiverManaged() {
		return
	}
	for !c.hasOpenAttention(ctx) {
		select {
		case <-ctx.Done():
			return
		case <-c.attentionWake:
		}
	}
	workers := river.NewWorkers()
	river.AddWorker(workers, NewAttentionRiverWorker(c))
	bootCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	runtime, err := pgops.BootstrapRiver(bootCtx, c.app.DB, river.Config{
		Workers:         workers,
		Queues:          map[string]river.QueueConfig{AttentionRiverQueue: {MaxWorkers: 2}},
		PeriodicJobs:    []*river.PeriodicJob{c.RegisterAttentionReconciler(workers)},
		SoftStopTimeout: 5 * time.Second,
	})
	cancel()
	if err != nil {
		pgops.LogNonFatalErr("attention.river.bootstrap", err, context.Canceled)
		return
	}
	if err := runtime.Start(ctx); err != nil {
		pgops.LogNonFatalErr("attention.river.start", err, context.Canceled)
		return
	}
	<-ctx.Done()
	stopCtx, stopCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer stopCancel()
	pgops.LogNonFatalErr("attention.river.stop", runtime.Stop(stopCtx))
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
		q := dbgen.New(tx)
		taskID, err := q.LockReadyAttentionTask(ctx, dbgen.LockReadyAttentionTaskParams{
			ProjectID: projectID,
		})
		if err != nil {
			return err
		}
		claim.taskID = taskID
		claimed, err := q.ClaimReadyAttentionGroup(ctx, dbgen.ClaimReadyAttentionGroupParams{
			ProjectID:    projectID,
			TaskID:       &claim.taskID,
			LeaseSeconds: attentionLeaseSeconds,
		})
		if err != nil {
			return err
		}
		for _, row := range claimed {
			claim.ids = append(claim.ids, row.ID)
			claim.token = row.ClaimToken
		}
		return nil
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return attentionClaim{}, nil
	}
	return claim, err
}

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
	q := dbgen.New(tx)
	letters, err := q.ListAttentionEscalationLetters(ctx, dbgen.ListAttentionEscalationLettersParams{
		ProjectID: projectID,
		Ids:       claim.ids,
	})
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
	return q.CoordinatorCardInsert(ctx, dbgen.CoordinatorCardInsertParams{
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
	return dbgen.New(tx).InsertAttentionServiceTurn(ctx, dbgen.InsertAttentionServiceTurnParams{
		ProjectKey:     projectKey,
		TriggerBatchID: effectKey,
		TriggerRev:     rev,
		InputDigest:    digest,
	})
}

func minAttentionID(ids []int64) int64 {
	id := ids[0]
	for _, next := range ids[1:] {
		id = min(id, next)
	}
	return id
}
