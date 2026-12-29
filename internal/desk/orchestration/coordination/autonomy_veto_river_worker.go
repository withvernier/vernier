package coordination

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"vernier/internal/desk/coord"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/pgops"
	"vernier/internal/desk/transaction"
	"vernier/internal/gitcheck"
)

const (
	// AutonomyVetoRiverQueue is the River queue serving deferred A4 veto deadlines.
	AutonomyVetoRiverQueue        = "autonomy_veto"
	autonomyVetoReconcileInterval = 2 * time.Second
	autonomyVetoLeaseSeconds      = 30
	autonomyVetoMinWorkTimeout    = 6 * time.Minute
	autonomyVetoBudgetPadding     = 30 * time.Second
	autonomyVetoRenewInterval     = 10 * time.Second
	autonomyVetoRenewRPCTimeout   = 5 * time.Second
	autonomyVetoReconcileBatch    = 32
	autonomyVetoSnoozeMin         = 200 * time.Millisecond
	autonomyVetoSnoozeMax         = 2 * time.Second
)

type mergeBudgetProvider interface {
	MergeOperationBudget() time.Duration
}

// A4VetoJobArgs addresses a durable A4 veto_pending audit record in Desk.
type A4VetoJobArgs struct {
	ProjectID string `json:"project_id"`
	AuditID   int64  `json:"audit_id"`
}

func (A4VetoJobArgs) Kind() string { return "autonomy_veto_execute" }

func (A4VetoJobArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{
		Queue: AutonomyVetoRiverQueue,
		UniqueOpts: river.UniqueOpts{
			ByArgs: true,
			ByState: []rivertype.JobState{
				rivertype.JobStateAvailable, rivertype.JobStatePending, rivertype.JobStateRunning,
				rivertype.JobStateRetryable, rivertype.JobStateScheduled,
			},
		},
	}
}

func a4VetoInsertOpts(args A4VetoJobArgs, vetoUntil *time.Time) *river.InsertOpts {
	opts := args.InsertOpts()
	if vetoUntil != nil && !vetoUntil.IsZero() {
		opts.ScheduledAt = vetoUntil.UTC()
	}
	return &opts
}

// EnqueueA4VetoJobTx inserts an A4 veto execution job inside the caller's
// transaction, scheduled at vetoUntil when provided.
func EnqueueA4VetoJobTx(
	ctx context.Context, tx pgx.Tx, queue *pgops.RiverQueue, args A4VetoJobArgs, vetoUntil *time.Time,
) (*rivertype.JobInsertResult, error) {
	if args.ProjectID == "" || args.AuditID <= 0 {
		return nil, errors.New("A4 veto job requires a project ID and audit ID")
	}
	if queue == nil {
		return nil, errors.New("A4 veto job requires a River queue")
	}
	result, err := queue.InsertTx(ctx, tx, args, a4VetoInsertOpts(args, vetoUntil))
	if err != nil {
		return nil, fmt.Errorf("enqueue A4 veto %d: %w", args.AuditID, err)
	}
	return result, nil
}

// A4VetoRiverWorker executes due A4 veto_pending entries under domain claim leases.
type A4VetoRiverWorker struct {
	river.WorkerDefaults[A4VetoJobArgs]
	autonomy *Autonomy
}

// NewA4VetoRiverWorker prepares a worker for registration on AutonomyVetoRiverQueue.
func NewA4VetoRiverWorker(autonomy *Autonomy) *A4VetoRiverWorker {
	return &A4VetoRiverWorker{autonomy: autonomy}
}

func (w *A4VetoRiverWorker) Timeout(*river.Job[A4VetoJobArgs]) time.Duration {
	timeout := autonomyVetoMinWorkTimeout
	if w != nil && w.autonomy != nil && w.autonomy.app != nil {
		if bp, ok := any(w.autonomy.app).(mergeBudgetProvider); ok {
			if budget := bp.MergeOperationBudget(); budget > 0 {
				if padded := budget + autonomyVetoBudgetPadding; padded > timeout {
					timeout = padded
				}
			}
		}
	}
	return timeout
}

func (*A4VetoRiverWorker) NextRetry(job *river.Job[A4VetoJobArgs]) time.Time {
	exponent := min(max(job.Attempt-1, 0), 5)
	return time.Now().Add((1 << exponent) * time.Second)
}

func (w *A4VetoRiverWorker) Work(ctx context.Context, job *river.Job[A4VetoJobArgs]) error {
	if w == nil || w.autonomy == nil || w.autonomy.app == nil || w.autonomy.app.DB == nil {
		return nil
	}
	args := job.Args
	if args.ProjectID == "" || args.AuditID <= 0 {
		return river.JobCancel(errors.New("A4 veto job requires a project ID and audit ID"))
	}
	project, err := dbgen.New(w.autonomy.app.DB).GetProjectIdentity(ctx, w.autonomy.app.Project)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("resolve A4 veto project: %w", err)
	}
	if args.ProjectID != project.ProjectID {
		return nil
	}
	claimed, wait, ok, err := w.claimOrWait(ctx, args.AuditID)
	if err != nil {
		return fmt.Errorf("claim A4 veto %d: %w", args.AuditID, err)
	}
	if !ok {
		if wait > 0 {
			return river.JobSnooze(wait)
		}
		return nil
	}
	return w.autonomy.executeClaimedA4Veto(ctx, claimed)
}

func (w *A4VetoRiverWorker) claimOrWait(ctx context.Context, auditID int64) (AutonomyAuditEntry, time.Duration, bool, error) {
	q := dbgen.New(w.autonomy.app.DB)
	claimed, err := q.AutonomyClaimDueVeto(ctx, dbgen.AutonomyClaimDueVetoParams{
		LeaseSeconds: autonomyVetoLeaseSeconds,
		ID:           auditID,
	})
	if err == nil {
		return claimed, 0, true, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return AutonomyAuditEntry{}, 0, false, err
	}
	row, gErr := q.AutonomyGetAuditByID(ctx, auditID)
	if errors.Is(gErr, pgx.ErrNoRows) {
		return AutonomyAuditEntry{}, 0, false, nil
	}
	if gErr != nil {
		return AutonomyAuditEntry{}, 0, false, gErr
	}
	if row.Status != "veto_pending" {
		return AutonomyAuditEntry{}, 0, false, nil
	}
	return AutonomyAuditEntry{}, computeA4VetoSnooze(row, time.Now()), false, nil
}

func computeA4VetoSnooze(row AutonomyAuditEntry, now time.Time) time.Duration {
	var wait time.Duration
	if row.VetoUntil != nil && row.VetoUntil.After(now) {
		wait = row.VetoUntil.Sub(now)
	}
	if row.ClaimToken != nil && row.ClaimUntil != nil && row.ClaimUntil.After(now) {
		if leaseWait := row.ClaimUntil.Sub(now); leaseWait > wait {
			wait = leaseWait
		}
	}
	if wait < autonomyVetoSnoozeMin {
		return autonomyVetoSnoozeMin
	}
	if wait > autonomyVetoSnoozeMax {
		return autonomyVetoSnoozeMax
	}
	return wait
}

func (e *Autonomy) executeClaimedA4Veto(ctx context.Context, claimed AutonomyAuditEntry) error {
	if claimed.ClaimToken == nil || strings.TrimSpace(*claimed.ClaimToken) == "" {
		return errors.New("claimed A4 veto row is missing claim_token")
	}
	claimToken := strings.TrimSpace(*claimed.ClaimToken)
	q := dbgen.New(e.app.DB)
	if (claimed.Stage != "A4" && claimed.Stage != "L4") || strings.TrimSpace(claimed.CommitSha) == "" {
		_, err := e.markClaimedVetoed(ctx, q, claimed, claimToken, "Некорректная запись A4 для автослияния (fail-closed)")
		return err
	}
	cfg, _, ok := transaction.LoadAutonomySettingsWithChief(ctx, q)
	stage, _, targetMode, _, leaseExpired, axesOK := coord.EffectiveAutonomyAxes(cfg, time.Now().UTC())
	if !ok || !axesOK || stage != coord.AutoStageMerge {
		reason := "Уровень контроля снижен во время окна вето"
		if leaseExpired {
			reason = "Срок аренды автономности истёк во время окна вето"
		}
		_, err := e.markClaimedVetoed(ctx, q, claimed, claimToken, reason)
		return err
	}
	_, rev, plan, found, err := e.loadMergePlan(ctx, claimed.CommitSha)
	if err != nil {
		_, _ = q.AutonomyReleaseVetoClaim(ctx, dbgen.AutonomyReleaseVetoClaimParams{
			ID: claimed.ID, ClaimToken: claimToken,
		})
		return fmt.Errorf("load merge plan for A4 veto %d: %w", claimed.ID, err)
	}
	if !found || !plan.CanMerge || plan.Dirty || len(plan.DirtyPaths) > 0 || len(plan.Warnings) > 0 || plan.MergeBlocked != "" {
		return e.markClaimedFailed(ctx, q, claimed, claimToken, "Условия слияния изменились во время окна вето")
	}
	if blocker := coord.CheckA4MergeTarget(targetMode, plan.Target, e.resolveBaseBranch(ctx, q)); blocker != "" {
		_, err := e.markClaimedVetoed(ctx, q, claimed, claimToken, blocker)
		return err
	}
	var snap AutonomyGateSnapshot
	if len(claimed.GateSnapshot) == 0 || json.Unmarshal(claimed.GateSnapshot, &snap) != nil {
		_, err := e.markClaimedVetoed(ctx, q, claimed, claimToken, "Отсутствует подтверждённый снимок решения A4 (fail-closed)")
		return err
	}
	plannedCommits, plannedSHA, plannedTargetHead := resolvePlannedVetoScope(claimed)
	if vetoPlanDrifted(plannedCommits, plannedSHA, plannedTargetHead, collectPlanCommitSHAs(plan, plan.SHA), plan) {
		return e.handleDriftedA4Veto(ctx, q, claimed, claimToken, cfg, snap, plan)
	}
	if dec, _ := transaction.EvaluateAutonomyGateWithLiveHedwig(ctx, q, cfg, snap.AutonomyGateInput, snap.Paths); !dec.Allowed {
		_, err := e.markClaimedVetoed(ctx, q, claimed, claimToken, dec.Reason)
		return err
	}
	return e.commitClaimedA4Merge(ctx, q, claimed, claimToken, rev, cfg, snap, plan)
}

func (e *Autonomy) handleDriftedA4Veto(
	ctx context.Context, q *dbgen.Queries, claimed AutonomyAuditEntry, claimToken string,
	cfg AutonomySettings, snap AutonomyGateSnapshot, plan gitcheck.Integration,
) error {
	marked, err := e.markClaimedVetoed(ctx, q, claimed, claimToken, "Состав коммитов изменился во время окна вето: текущее автослияние отменено")
	if err != nil {
		return err
	}
	if marked && cfg.MergeVetoSeconds > 0 && strings.TrimSpace(plan.SHA) != "" {
		nextCand := transaction.AutoCandidate{
			CardID:    claimed.CardID,
			CommitSHA: strings.TrimSpace(plan.SHA),
			ActorID:   claimed.ActorID,
			GateInput: AutonomyGateInput{CoordinatorActor: snap.CoordinatorActor},
			Settings:  cfg,
		}
		_, _ = e.queueA4AutoMerge(ctx, nextCand)
	}
	return nil
}

func (e *Autonomy) commitClaimedA4Merge(
	ctx context.Context, q *dbgen.Queries, claimed AutonomyAuditEntry, claimToken string,
	rev int64, cfg AutonomySettings, snap AutonomyGateSnapshot, plan gitcheck.Integration,
) error {
	repo, ok := e.app.RepoForBranch(e.app.Project, plan.Target)
	if !ok {
		return e.markClaimedFailed(ctx, q, claimed, claimToken, "Репозиторий не подключён")
	}
	e.mergeMu.Lock()
	defer e.mergeMu.Unlock()
	if _, err := q.AutonomyRenewVetoClaim(ctx, dbgen.AutonomyRenewVetoClaimParams{
		LeaseSeconds: autonomyVetoLeaseSeconds,
		ID:           claimed.ID,
		ClaimToken:   claimToken,
	}); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			// Operator vetoed or another worker took over this claim generation.
			return nil
		}
		return fmt.Errorf("renew A4 veto claim %d: %w", claimed.ID, err)
	}
	preMergeSHA, _ := repo.Head(ctx, repo.Branch)
	mergeCtx, claimLost, stopRenew := startA4VetoLeaseRenewer(ctx, q, claimed.ID, claimToken, autonomyVetoRenewInterval)
	mergeRes, mErr := e.app.MergeFromMail(mergeCtx, MergeRequest{
		Rev: rev, Repo: e.app.Project, Source: plan.Source, Target: plan.Target,
		SHA: plan.SHA, TargetHead: plan.TargetHead, SyncHead: plan.SyncHead,
		UpdateCheckout: plan.UpdateCheckout, Confirm: true, CleanupWorktree: true,
	})
	stopRenew()
	if mErr != nil {
		if claimLost.Load() {
			// Operator vetoed or another worker took over this claim during merge verification.
			return nil
		}
		if _, _, latestPlan, latestFound, lErr := e.loadMergePlan(ctx, claimed.CommitSha); lErr == nil && latestFound {
			plannedCommits, plannedSHA, plannedTargetHead := resolvePlannedVetoScope(claimed)
			if vetoPlanDrifted(plannedCommits, plannedSHA, plannedTargetHead, collectPlanCommitSHAs(latestPlan, latestPlan.SHA), latestPlan) {
				return e.handleDriftedA4Veto(ctx, q, claimed, claimToken, cfg, snap, latestPlan)
			}
		}
		slog.Warn(fmt.Sprintf("autonomy A4 river auto-merge %d failed: %v", claimed.ID, mErr))
		return e.markClaimedFailed(ctx, q, claimed, claimToken, mErr.Error())
	}
	mergedSHA := strings.TrimSpace(mergeRes.MergedSHA)
	if mergedSHA == "" {
		mergedSHA, _ = repo.Head(ctx, repo.Branch)
	}
	actor := strings.TrimSpace(claimed.ActorID)
	if actor == "" {
		actor = AutonomyActorSystem
	}
	updated, err := q.AutonomyMarkMergedClaimed(ctx, dbgen.AutonomyMarkMergedClaimedParams{
		ID:           claimed.ID,
		ClaimToken:   claimToken,
		PreMergeSha:  preMergeSHA,
		MergedSha:    mergedSHA,
		Reason:       "Автослияние (" + actor + ")",
		GateSnapshot: claimed.GateSnapshot,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("mark A4 veto %d merged: %w", claimed.ID, err)
	}
	e.publishEvent(ctx, q, auditTaskRef(updated), updated.ID)
	return nil
}

func (e *Autonomy) markClaimedVetoed(
	ctx context.Context, q *dbgen.Queries, claimed AutonomyAuditEntry, claimToken, reason string,
) (bool, error) {
	updated, err := q.AutonomyMarkVetoedClaimed(ctx, dbgen.AutonomyMarkVetoedClaimedParams{
		ID:         claimed.ID,
		ClaimToken: claimToken,
		Reason:     reason,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("mark A4 veto %d vetoed: %w", claimed.ID, err)
	}
	e.publishEvent(ctx, q, auditTaskRef(updated), updated.ID)
	return true, nil
}

func (e *Autonomy) markClaimedFailed(
	ctx context.Context, q *dbgen.Queries, claimed AutonomyAuditEntry, claimToken, reason string,
) error {
	updated, err := q.AutonomyMarkFailedClaimed(ctx, dbgen.AutonomyMarkFailedClaimedParams{
		ID:         claimed.ID,
		ClaimToken: claimToken,
		Reason:     reason,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("mark A4 veto %d failed: %w", claimed.ID, err)
	}
	e.publishEvent(ctx, q, auditTaskRef(updated), updated.ID)
	return nil
}

func ensureInsertOnlyRiverQueue(
	ctx context.Context, db *pgxpool.Pool, mu *sync.Mutex, cached **pgops.RiverQueue,
) (*pgops.RiverQueue, error) {
	mu.Lock()
	defer mu.Unlock()
	if *cached != nil {
		return *cached, nil
	}
	if _, err := pgops.BootstrapRiver(ctx, db, river.Config{}); err != nil {
		return nil, err
	}
	q, err := pgops.NewRiverQueue(db, river.Config{})
	if err != nil {
		return nil, err
	}
	*cached = q
	return q, nil
}

func auditTaskRef(row AutonomyAuditEntry) string {
	if row.TaskID != nil {
		return *row.TaskID
	}
	return ""
}

type a4VetoReconcileArgs struct{}

func (a4VetoReconcileArgs) Kind() string { return "autonomy_veto_reconcile" }

type a4VetoReconcileWorker struct {
	river.WorkerDefaults[a4VetoReconcileArgs]
	autonomy *Autonomy
}

func (w *a4VetoReconcileWorker) Work(ctx context.Context, _ *river.Job[a4VetoReconcileArgs]) error {
	client := river.ClientFromContext[pgx.Tx](ctx)
	_, err := w.autonomy.ReconcileA4VetoesOnce(ctx, client)
	return err
}

// RegisterA4VetoReconciler registers the periodic reconciler worker and returns its
// schedule. Each sweep releases expired claim leases and enqueues any due or pending
// veto_pending records missing an active River job.
func (e *Autonomy) RegisterA4VetoReconciler(workers *river.Workers) *river.PeriodicJob {
	river.AddWorker(workers, &a4VetoReconcileWorker{autonomy: e})
	return river.NewPeriodicJob(river.PeriodicInterval(autonomyVetoReconcileInterval), func() (river.JobArgs, *river.InsertOpts) {
		return a4VetoReconcileArgs{}, &river.InsertOpts{
			Queue:       AutonomyVetoRiverQueue,
			MaxAttempts: 1, // The next sweep retries any remaining work.
			UniqueOpts: river.UniqueOpts{ByState: []rivertype.JobState{
				rivertype.JobStateAvailable, rivertype.JobStatePending, rivertype.JobStateRunning,
				rivertype.JobStateRetryable, rivertype.JobStateScheduled,
			}},
		}
	}, &river.PeriodicJobOpts{RunOnStart: true})
}

// ReconcileA4VetoesOnce releases expired claim leases and enqueues reconcilable
// veto_pending records into AutonomyVetoRiverQueue.
func (e *Autonomy) ReconcileA4VetoesOnce(ctx context.Context, client *river.Client[pgx.Tx]) (int, error) {
	if e == nil || e.app == nil || e.app.DB == nil || client == nil {
		return 0, nil
	}
	ctx, cancel := context.WithTimeout(ctx, coordinatorRefreshWindow)
	defer cancel()
	q := dbgen.New(e.app.DB)
	project, err := q.GetProjectIdentity(ctx, e.app.Project)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("resolve project for A4 veto reconcile: %w", err)
	}
	if _, err := q.AutonomyReleaseExpiredVetoClaims(ctx, autonomyVetoReconcileBatch); err != nil {
		return 0, fmt.Errorf("release expired A4 veto claims: %w", err)
	}
	rows, err := q.AutonomyListReconcilableVetoes(ctx, autonomyVetoReconcileBatch)
	if err != nil {
		return 0, fmt.Errorf("list reconcilable A4 vetoes: %w", err)
	}
	enqueued := 0
	for _, row := range rows {
		args := A4VetoJobArgs{ProjectID: project.ProjectID, AuditID: row.ID}
		opts := a4VetoInsertOpts(args, row.VetoUntil)
		err := pgx.BeginFunc(ctx, e.app.DB, func(tx pgx.Tx) error {
			res, iErr := client.InsertTx(ctx, tx, args, opts)
			if iErr != nil {
				return iErr
			}
			if !res.UniqueSkippedAsDuplicate {
				enqueued++
			}
			return nil
		})
		if err != nil {
			return enqueued, fmt.Errorf("reconcile enqueue A4 veto %d: %w", row.ID, err)
		}
	}
	return enqueued, nil
}

// RollbackA4VetoRiver performs a fail-closed rollback after stopping River A4 veto
// workers: it releases expired leases and transitions remaining veto_pending rows
// to operator review so no orphaned auto-merges execute unexpectedly.
func (e *Autonomy) RollbackA4VetoRiver(ctx context.Context) (int, error) {
	if e == nil || e.app == nil || e.app.DB == nil {
		return 0, nil
	}
	if _, err := dbgen.New(e.app.DB).AutonomyReleaseExpiredVetoClaims(ctx, autonomyVetoReconcileBatch); err != nil {
		return 0, fmt.Errorf("release expired A4 veto claims during rollback: %w", err)
	}
	return e.ReconcilePendingAutoMergeVetoes(ctx)
}

func startA4VetoLeaseRenewer(
	parent context.Context, q *dbgen.Queries, auditID int64, claimToken string, interval time.Duration,
) (context.Context, *atomic.Bool, func()) {
	mergeCtx, cancel := context.WithCancel(parent)
	claimLost := &atomic.Bool{}
	if q == nil || auditID <= 0 || claimToken == "" || interval <= 0 {
		return mergeCtx, claimLost, cancel
	}
	done := make(chan struct{})
	stopCh := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-stopCh:
				return
			case <-mergeCtx.Done():
				return
			case <-ticker.C:
				renewCtx, renewCancel := context.WithTimeout(mergeCtx, autonomyVetoRenewRPCTimeout)
				_, err := q.AutonomyRenewVetoClaim(renewCtx, dbgen.AutonomyRenewVetoClaimParams{
					LeaseSeconds: autonomyVetoLeaseSeconds,
					ID:           auditID,
					ClaimToken:   claimToken,
				})
				renewCancel()
				if errors.Is(err, pgx.ErrNoRows) {
					claimLost.Store(true)
					cancel()
					return
				}
				if err != nil && mergeCtx.Err() == nil {
					slog.Warn(fmt.Sprintf("autonomy A4 river lease renew %d failed: %v", auditID, err))
				}
			}
		}
	}()
	var stopOnce sync.Once
	stop := func() {
		stopOnce.Do(func() {
			close(stopCh)
			<-done
			cancel()
		})
	}
	return mergeCtx, claimLost, stop
}
