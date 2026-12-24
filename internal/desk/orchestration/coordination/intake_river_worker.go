package coordination

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"vernier/internal/coordinator"
	"vernier/internal/desk/coord"
	"vernier/internal/desk/dbgen"
	"vernier/internal/security"
)

const (
	IntakeRiverQueue     = "coordinator_intake"
	intakeRiverInterval  = time.Second
	intakePollInterval   = 250 * time.Millisecond
	intakeLeaseSeconds   = 30
	intakeReconcileLimit = 32
)

var errIntakeClaimLost = errors.New("coordinator intake claim lost")

// RiverTxInserter inserts a River job within an active PostgreSQL transaction.
type RiverTxInserter interface {
	InsertTx(ctx context.Context, tx pgx.Tx, args river.JobArgs, opts *river.InsertOpts) (*rivertype.JobInsertResult, error)
}

// IntakeJobArgs addresses a durable coordinator_intake_job row by project, ID,
// and canonical effect key (input_digest).
type IntakeJobArgs struct {
	ProjectID   string `json:"project_id"`
	IntakeJobID int64  `json:"intake_job_id"`
	InputDigest string `json:"input_digest"`
	Header      string `json:"header,omitempty"`
	TakeoverSeq int64  `json:"takeover_seq,omitempty"`
}

func (IntakeJobArgs) Kind() string { return "coordinator_intake_process" }

func (IntakeJobArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{
		Queue: IntakeRiverQueue,
		UniqueOpts: river.UniqueOpts{
			ByArgs: true,
			// Allow re-enqueueing after completion so redelivery tests and
			// reconcilers can verify domain-level idempotency.
			ByState: []rivertype.JobState{
				rivertype.JobStateAvailable, rivertype.JobStatePending, rivertype.JobStateRunning,
				rivertype.JobStateRetryable, rivertype.JobStateScheduled,
			},
		},
	}
}

// EnqueueIntakeJobTx inserts an intake River job in the caller's transaction.
// The caller must propagate any error to roll back both the domain row and job.
func EnqueueIntakeJobTx(ctx context.Context, tx pgx.Tx, queue RiverTxInserter, args IntakeJobArgs) (*rivertype.JobInsertResult, error) {
	if queue == nil {
		return nil, errors.New("coordinator intake queue is required")
	}
	if strings.TrimSpace(args.ProjectID) == "" || args.IntakeJobID <= 0 || strings.TrimSpace(args.InputDigest) == "" {
		return nil, errors.New("coordinator intake job requires project_id, intake_job_id, and input_digest")
	}
	result, err := queue.InsertTx(ctx, tx, args, nil)
	if err != nil {
		return nil, fmt.Errorf("enqueue coordinator intake job %d: %w", args.IntakeJobID, err)
	}
	return result, nil
}

// IntakeRiverWorker executes quarantined intake jobs using domain leases.
type IntakeRiverWorker struct {
	river.WorkerDefaults[IntakeJobArgs]
	engine       *IntakeEngine
	leaseSeconds int32
}

// NewIntakeRiverWorker prepares a worker for registration on IntakeRiverQueue.
func NewIntakeRiverWorker(engine *IntakeEngine) *IntakeRiverWorker {
	return &IntakeRiverWorker{
		engine:       engine,
		leaseSeconds: intakeLeaseSeconds,
	}
}

func (w *IntakeRiverWorker) Timeout(*river.Job[IntakeJobArgs]) time.Duration {
	return coord.IntakeJobBudget(w.engine.intakeExecutionTimeout())
}

func (*IntakeRiverWorker) NextRetry(job *river.Job[IntakeJobArgs]) time.Time {
	exponent := min(max(job.Attempt-1, 0), 5)
	return time.Now().Add((1 << exponent) * time.Second)
}

func (w *IntakeRiverWorker) Work(ctx context.Context, job *river.Job[IntakeJobArgs]) error {
	if w.engine == nil || w.engine.app == nil || w.engine.app.DB == nil {
		return errors.New("coordinator intake worker requires an initialized database")
	}
	args := job.Args
	if strings.TrimSpace(args.ProjectID) == "" || args.IntakeJobID <= 0 || strings.TrimSpace(args.InputDigest) == "" {
		return river.JobCancel(errors.New("coordinator intake job requires project_id, intake_job_id, and input_digest"))
	}
	project, err := dbgen.New(w.engine.app.DB).GetProjectIdentity(ctx, w.engine.app.Project)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("resolve coordinator intake project: %w", err)
	}
	if args.ProjectID != project.ProjectID {
		return nil
	}

	leaseSeconds := w.leaseSeconds
	if leaseSeconds <= 0 {
		leaseSeconds = intakeLeaseSeconds
	}
	q := dbgen.New(w.engine.app.DB)
	claimed, err := q.CoordinatorIntakeClaimJob(ctx, dbgen.CoordinatorIntakeClaimJobParams{
		ID:           args.IntakeJobID,
		InputDigest:  args.InputDigest,
		LeaseSeconds: leaseSeconds,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return w.handleUnclaimedJob(ctx, q, args)
	}
	if err != nil {
		return fmt.Errorf("claim coordinator intake job %d: %w", args.IntakeJobID, err)
	}

	timeout := w.engine.intakeExecutionTimeout()
	allowRetry := job.Attempt < job.MaxAttempts
	if err := w.engine.processClaimedJob(ctx, claimed, args.Header, timeout, leaseSeconds, allowRetry); err != nil {
		if errors.Is(err, errIntakeClaimLost) {
			return river.JobSnooze(intakePollInterval)
		}
		return err
	}
	return nil
}

func (w *IntakeRiverWorker) handleUnclaimedJob(ctx context.Context, q *dbgen.Queries, args IntakeJobArgs) error {
	cur, err := q.CoordinatorIntakeGetJobByID(ctx, args.IntakeJobID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("inspect coordinator intake job %d: %w", args.IntakeJobID, err)
	}
	if cur.InputDigest != args.InputDigest {
		return nil
	}
	switch cur.Status {
	case coordinator.IntakeStatusCompleted, coordinator.IntakeStatusFailed, coordinator.IntakeStatusFailedValidation:
		return nil
	default:
		wait := intakePollInterval
		if cur.ClaimUntil != nil {
			if rem := time.Until(*cur.ClaimUntil); rem > wait {
				wait = min(rem, 2*time.Second)
			}
		}
		return river.JobSnooze(wait)
	}
}

func (e *IntakeEngine) intakeExecutionTimeout() time.Duration {
	if e == nil || e.app == nil {
		return coordinator.DefaultIntakeTimeout
	}
	return e.app.CoordinatorEngine().ExecutionConfig().IntakeExecutionTimeout()
}

func (e *IntakeEngine) processClaimedJob(ctx context.Context, row dbgen.CoordinatorIntakeJob, header string, timeout time.Duration, leaseSeconds int32, allowRetry bool) error {
	if row.ClaimToken == nil || strings.TrimSpace(*row.ClaimToken) == "" {
		return errIntakeClaimLost
	}
	claimToken := *row.ClaimToken
	stopRenew := e.startIntakeLeaseRenewer(ctx, row.ID, claimToken, leaseSeconds)
	defer stopRenew()

	q := dbgen.New(e.app.DB)
	blob, err := q.ZoneGetBlob(ctx, row.SourceBlobSha256)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return e.failClaimedJob(ctx, q, row.ID, claimToken, coordinator.IntakeStatusFailed, "исходный desk_blob не найден")
		}
		e.releaseIntakeClaim(ctx, q, row.ID, claimToken)
		return fmt.Errorf("load intake blob %s: %w", row.SourceBlobSha256, err)
	}
	cleaned, _ := security.StripIngressUnicode(string(blob.Data))
	sanitized, _, err := security.Redact(ctx, cleaned)
	if err != nil {
		return e.failClaimedJob(ctx, q, row.ID, claimToken, coordinator.IntakeStatusFailedValidation, "ошибка редактирования секретов входного текста")
	}

	profileID, baseProf := e.resolveIntakeProfile(ctx, q)
	e.mu.RLock()
	exec := e.executor
	e.mu.RUnlock()
	if exec == nil {
		exec = coordinator.ZeroToolCLIExecutor{Timeout: timeout}
	}
	spoke := &coordinator.IntakeSpoke{
		ProfileID: profileID, BaseProfile: baseProf, Executor: exec, Auditor: coord.DeskIntakeAuditText, Timeout: timeout,
		OnProgress: func(pCtx context.Context, status string, chunkCount int) {
			_, _ = q.CoordinatorIntakeUpdateProgressClaimed(pCtx, dbgen.CoordinatorIntakeUpdateProgressClaimedParams{
				ID: row.ID, Status: status, ChunkCount: int32(chunkCount), ClaimToken: claimToken,
			})
		},
	}
	res, runErr := spoke.Process(ctx, coordinator.IntakeInput{
		SourceKind: row.SourceKind, SourceRef: row.SourceRef, SourceBlobSHA256: row.SourceBlobSha256,
		Header: header, Body: sanitized, Confidentiality: row.Confidentiality,
	})
	if runErr != nil {
		return e.handleClaimedIntakeError(ctx, q, row.ID, claimToken, runErr, allowRetry)
	}

	completed, err := q.CoordinatorIntakeCompleteJobClaimed(ctx, dbgen.CoordinatorIntakeCompleteJobClaimedParams{
		ID: row.ID, ChunkCount: int32(res.ChunkCount), IntakeBrief: res.BriefJSON, ClaimToken: claimToken,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return errIntakeClaimLost
	}
	if err != nil {
		return fmt.Errorf("complete coordinator intake job %d: %w", row.ID, err)
	}
	e.publishIntakeCompleted(ctx, q, completed)
	return nil
}

func (e *IntakeEngine) handleClaimedIntakeError(ctx context.Context, q *dbgen.Queries, jobID int64, claimToken string, runErr error, allowRetry bool) error {
	var valErr *coordinator.IntakeValidationError
	if errors.As(runErr, &valErr) {
		return e.failClaimedJob(ctx, q, jobID, claimToken, coordinator.IntakeStatusFailedValidation, runErr.Error())
	}
	if errors.Is(ctx.Err(), context.Canceled) {
		e.releaseIntakeClaim(ctx, q, jobID, claimToken)
		return ctx.Err()
	}
	if allowRetry {
		e.releaseIntakeClaim(ctx, q, jobID, claimToken)
		return runErr
	}
	persistCtx := ctx
	var cancel context.CancelFunc
	if persistCtx.Err() != nil {
		persistCtx, cancel = context.WithTimeout(context.WithoutCancel(ctx), coordinatorRefreshWindow)
		defer cancel()
	}
	if err := e.failClaimedJob(persistCtx, q, jobID, claimToken, coordinator.IntakeStatusFailed, runErr.Error()); err != nil {
		return err
	}
	return runErr
}

func (e *IntakeEngine) failClaimedJob(ctx context.Context, q *dbgen.Queries, id int64, claimToken, status, reason string) error {
	failed, err := q.CoordinatorIntakeFailJobClaimed(ctx, dbgen.CoordinatorIntakeFailJobClaimedParams{
		ID: id, Status: status, ValidationError: strings.TrimSpace(reason), ClaimToken: claimToken,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return errIntakeClaimLost
	}
	if err != nil {
		return fmt.Errorf("fail coordinator intake job %d: %w", id, err)
	}
	rev, _ := q.GetDeskRev(ctx)
	e.app.PublishEvent(StreamEvent{Rev: rev, Kind: "coordinator_intake", Private: failed.Confidentiality == coordinator.IntakeConfidentialityPrivate})
	return nil
}

func (e *IntakeEngine) publishIntakeCompleted(ctx context.Context, q *dbgen.Queries, completed dbgen.CoordinatorIntakeJob) {
	isPriv := completed.Confidentiality == coordinator.IntakeConfidentialityPrivate
	rev, _ := q.GetDeskRev(ctx)
	e.app.PublishEvent(StreamEvent{Rev: rev, Kind: "coordinator_intake", Private: isPriv})
	if !isPriv {
		e.app.PublishEvent(StreamEvent{Rev: rev, Kind: "intake_ready", Private: false})
	}
}

func (e *IntakeEngine) releaseIntakeClaim(ctx context.Context, q *dbgen.Queries, id int64, claimToken string) {
	releaseCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), coordinatorRefreshWindow)
	defer cancel()
	_, _ = q.CoordinatorIntakeReleaseClaim(releaseCtx, dbgen.CoordinatorIntakeReleaseClaimParams{
		ID: id, ClaimToken: claimToken,
	})
}

func (e *IntakeEngine) startIntakeLeaseRenewer(ctx context.Context, jobID int64, claimToken string, leaseSeconds int32) func() {
	if leaseSeconds < 6 || e.app == nil || e.app.DB == nil {
		return func() {}
	}
	renewCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	interval := time.Duration(leaseSeconds/3) * time.Second
	go func() {
		defer close(done)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		q := dbgen.New(e.app.DB)
		for {
			select {
			case <-renewCtx.Done():
				return
			case <-ticker.C:
				rCtx, rCancel := context.WithTimeout(renewCtx, min(interval, coordinatorRefreshWindow))
				_, err := q.CoordinatorIntakeRenewClaim(rCtx, dbgen.CoordinatorIntakeRenewClaimParams{
					ID: jobID, ClaimToken: claimToken, LeaseSeconds: leaseSeconds,
				})
				rCancel()
				if errors.Is(err, pgx.ErrNoRows) {
					return
				}
			}
		}
	}()
	return func() {
		cancel()
		<-done
	}
}

type intakeReconcileArgs struct{}

func (intakeReconcileArgs) Kind() string { return "coordinator_intake_reconcile" }

type intakeReconcileWorker struct {
	river.WorkerDefaults[intakeReconcileArgs]
	engine *IntakeEngine
}

func (w *intakeReconcileWorker) Work(ctx context.Context, _ *river.Job[intakeReconcileArgs]) error {
	client := river.ClientFromContext[pgx.Tx](ctx)
	return w.engine.reconcileIntakeToRiver(ctx, client)
}

// RegisterIntakeReconciler registers the periodic reconciler worker and returns
// its schedule. Each pass releases expired leases and enqueues pending intake
// jobs idempotently into IntakeRiverQueue.
func (e *IntakeEngine) RegisterIntakeReconciler(workers *river.Workers) *river.PeriodicJob {
	river.AddWorker(workers, &intakeReconcileWorker{engine: e})
	return river.NewPeriodicJob(river.PeriodicInterval(intakeRiverInterval), func() (river.JobArgs, *river.InsertOpts) {
		return intakeReconcileArgs{}, &river.InsertOpts{
			Queue:       IntakeRiverQueue,
			MaxAttempts: 1, // The next pass retries any outstanding work.
			UniqueOpts: river.UniqueOpts{ByState: []rivertype.JobState{
				rivertype.JobStateAvailable, rivertype.JobStatePending, rivertype.JobStateRunning,
				rivertype.JobStateRetryable, rivertype.JobStateScheduled,
			}},
		}
	}, &river.PeriodicJobOpts{RunOnStart: true})
}

// ReleaseExpiredIntakeClaims resets expired intake leases back to queued so
// either River or the legacy drain loop can safely resume after a crash or rollback.
func (e *IntakeEngine) ReleaseExpiredIntakeClaims(ctx context.Context) (int, error) {
	if e == nil || e.app == nil || e.app.DB == nil {
		return 0, nil
	}
	released, err := dbgen.New(e.app.DB).CoordinatorIntakeReleaseExpiredClaims(ctx, intakeReconcileLimit)
	if err != nil {
		return 0, fmt.Errorf("release expired intake claims: %w", err)
	}
	return len(released), nil
}

func (e *IntakeEngine) reconcileIntakeToRiver(ctx context.Context, inserter RiverTxInserter) error {
	if e == nil || e.app == nil || e.app.DB == nil || inserter == nil {
		return nil
	}
	project, err := dbgen.New(e.app.DB).GetProjectIdentity(ctx, e.app.Project)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("resolve coordinator intake project for reconcile: %w", err)
	}
	return pgx.BeginFunc(ctx, e.app.DB, func(tx pgx.Tx) error {
		q := dbgen.New(tx)
		released, err := q.CoordinatorIntakeReleaseExpiredClaims(ctx, intakeReconcileLimit)
		if err != nil {
			return fmt.Errorf("release expired intake claims: %w", err)
		}
		expiredIDs := make(map[int64]bool, len(released))
		for _, r := range released {
			expiredIDs[r.ID] = true
		}
		jobs, err := q.CoordinatorIntakeListReconcilableJobs(ctx, intakeReconcileLimit)
		if err != nil {
			return fmt.Errorf("list reconcilable intake jobs: %w", err)
		}
		for _, job := range jobs {
			args := IntakeJobArgs{
				ProjectID:   project.ProjectID,
				IntakeJobID: job.ID,
				InputDigest: job.InputDigest,
			}
			if expiredIDs[job.ID] {
				// Distinct TakeoverSeq creates a fresh River unique key when a
				// domain lease just expired while the previous River job is still running.
				args.TakeoverSeq = time.Now().UnixNano()
			}
			if _, err := EnqueueIntakeJobTx(ctx, tx, inserter, args); err != nil {
				return err
			}
		}
		return nil
	})
}
