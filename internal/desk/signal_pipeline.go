package desk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/integrations"
	"vernier/internal/desk/knowledge"
	"vernier/internal/desk/orchestration/coordination"
	"vernier/internal/desk/pgops"
)

const signalPublicationKind = "published_result_revision"

// SignalPipeline connects the Signal v1 ledger, local shared context, and MCP
// publication history. Ingress through SignalV1Store (including its HTTP
// handler) enqueues propagation in the ledger's transaction. The River
// dispatcher and worker own background outbox processing.
type SignalPipeline struct {
	db     *pgxpool.Pool
	memory *knowledge.LocalPG17Provider
}

func NewSignalPipeline(db *pgxpool.Pool) *SignalPipeline {
	return &SignalPipeline{db: db, memory: knowledge.NewLocalPG17Provider(db)}
}

// SignalSourceURI is the stable SharedContext source URI for an authorized
// signal item. Use the ledger's opaque revision and content digest as the
// other fields of the SharedContext anchor.
func SignalSourceURI(key knowledge.SignalV1ItemKey) string {
	return "urn:vernier:signal-v1:" + url.PathEscape(key.Project) + "/" +
		url.PathEscape(key.Connection) + "/" + url.PathEscape(key.Item)
}

// Publish binds an approved, server-projected result to the observation used
// by its task. Scope and publication input are resolved by the server.
// The decision supplies the acceptance origin; the signal is only a dependency.
func (p *SignalPipeline) Publish(ctx context.Context, key knowledge.SignalV1ItemKey, revision, channel string,
	requestID int64, input integrations.PublishedResultInput) (integrations.PublishedResult, error) {
	var result integrations.PublishedResult
	err := pgx.BeginTxFunc(ctx, p.db, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		if err := lockSignalConnection(ctx, tx, key); err != nil {
			return err
		}
		q := dbgen.New(tx)
		approved, err := q.GetApprovedSignalDecision(ctx, requestID)
		if err != nil {
			return fmt.Errorf("resolve approved part result: %w", err)
		}
		input.AcceptanceOrigin = integrations.AcceptanceOrigin(approved.Origin)
		input.Acceptance = integrations.AcceptanceAccepted
		result, err = integrations.ProjectPublishedResult(input)
		if err != nil {
			return err
		}
		audience, err := q.GetSignalPublicationChannelAudience(ctx, dbgen.GetSignalPublicationChannelAudienceParams{
			ID:           channel,
			ProjectID:    key.Project,
			ConnectionID: key.Connection,
		})
		if err != nil {
			return fmt.Errorf("resolve signal publication channel: %w", err)
		}
		if err := lockSignalAudience(ctx, tx, key.Project, audience); err != nil {
			return err
		}
		return publishSignalResult(ctx, tx, key, revision, channel, audience, approved.TaskID, result)
	})
	if err != nil {
		return integrations.PublishedResult{}, fmt.Errorf("publish signal result: %w", err)
	}
	return result, nil
}

func publishSignalResult(ctx context.Context, tx pgx.Tx, key knowledge.SignalV1ItemKey, revision,
	channel, audience, taskID string, result integrations.PublishedResult) error {
	q := dbgen.New(tx)
	taskBasisStatus, err := q.GetTaskSignalBasisStatus(ctx, dbgen.GetTaskSignalBasisStatusParams{
		ProjectID:   key.Project,
		ProjectID_2: key.Connection,
		ProjectID_3: key.Item,
		ProjectID_4: revision,
		DependentID: taskID,
	})
	if err != nil {
		return fmt.Errorf("resolve reviewed task's signal basis link: %w", err)
	}

	projectionJSON, err := json.Marshal(result)
	if err != nil {
		return err
	}
	identical, err := q.IsSignalPublicationIdentical(ctx, dbgen.IsSignalPublicationIdenticalParams{
		ChannelID:      channel,
		Projection:     projectionJSON,
		ProjectID:      key.Project,
		ConnectionID:   key.Connection,
		Item:           key.Item,
		SignalRevision: revision,
		DependentKind:  signalPublicationKind,
		AudienceID:     audience,
		ResultRef:      result.ResultRef,
		ResultRevision: result.Revision,
	})
	switch {
	case err == nil && identical:
		return nil
	case err == nil:
		return integrations.ErrPublishedRevisionConflict
	case !errors.Is(err, pgx.ErrNoRows):
		return err
	}

	if taskBasisStatus != "active" {
		return errors.New("reviewed task requires an active signal basis link")
	}

	conflict, err := q.HasSignalPublicationConflict(ctx, dbgen.HasSignalPublicationConflictParams{
		ProjectID:  key.Project,
		AudienceID: audience,
		ResultRef:  result.ResultRef,
		ChannelID:  channel,
		Revision:   result.Revision,
	})
	if err != nil {
		return err
	}
	if conflict {
		return integrations.ErrPublishedRevisionConflict
	}
	return appendSignalPublication(ctx, tx, key, revision, channel, result)
}

type signalPropagation struct {
	id                 int64
	key                knowledge.SignalV1ItemKey
	revision, replaces string
	op                 knowledge.SignalV1Op
	recordedAt         time.Time
}

func signalPropagationFromRow(row dbgen.GetPendingSignalPropagationEventRow) signalPropagation {
	return signalPropagation{
		id: row.ID,
		key: knowledge.SignalV1ItemKey{
			Project:    row.ProjectID,
			Connection: row.ConnectionID,
			Item:       row.ExternalObjectID,
		},
		revision:   row.Revision,
		replaces:   row.Replaces,
		op:         knowledge.SignalV1Op(row.EventKind),
		recordedAt: row.RecordedAt,
	}
}

func (p *SignalPipeline) processSignalPropagation(ctx context.Context, event signalPropagation) (bool, error) {
	changed, err := p.propagateSignal(ctx, event)
	if err == nil {
		return changed, nil
	}
	recordErr := dbgen.New(p.db).RecordSignalPropagationError(ctx, dbgen.RecordSignalPropagationErrorParams{
		LastError: err.Error(),
		ID:        event.id,
	})
	return false, errors.Join(fmt.Errorf("propagate signal event %d: %w", event.id, err), recordErr)
}

func (p *SignalPipeline) propagateSignal(ctx context.Context, event signalPropagation) (bool, error) {
	// SharedContext commits in its own transaction. Its source tombstone makes
	// replay safe if the worker exits before the publication transaction.
	if event.replaces != "" {
		err := p.memory.Invalidate(ctx, knowledge.SharedContextInvalidation{
			ProjectID: event.key.Project, SourceURI: SignalSourceURI(event.key),
			Revision: event.replaces, Reason: string(event.op),
		})
		if err != nil {
			return false, err
		}
	}

	var changed bool
	err := pgx.BeginTxFunc(ctx, p.db, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		q := dbgen.New(tx)
		status, err := q.LockSignalPropagationOutbox(ctx, event.id)
		if err != nil || status == "processed" {
			return err
		}
		if event.replaces != "" {
			if err := propagateSignalPublications(ctx, tx, event); err != nil {
				return err
			}
		}
		err = q.MarkSignalPropagationProcessed(ctx, event.id)
		changed = err == nil
		return err
	})
	return changed && err == nil, err
}

type signalPublication struct {
	Sequence int64
	Channel  string
	Audience string
	Result   integrations.PublishedResult
}

func propagateSignalPublications(ctx context.Context, tx pgx.Tx, event signalPropagation) error {
	key := event.key
	// The ledger closes basis links in the ingress transaction. Use its
	// connection lock when inheriting links, including for a replacement
	// already closed by a queued withdrawal.
	if err := lockSignalConnection(ctx, tx, key); err != nil {
		return err
	}
	rows, err := dbgen.New(tx).ListStaleSignalPublications(ctx, dbgen.ListStaleSignalPublicationsParams{
		DependentKind: signalPublicationKind,
		ProjectID:     key.Project,
		ConnectionID:  key.Connection,
		Item:          key.Item,
		Revision:      event.replaces,
	})
	if err != nil {
		return err
	}
	linked := make([]signalPublication, 0, len(rows))
	for _, row := range rows {
		var result integrations.PublishedResult
		if err := json.Unmarshal(row.Projection, &result); err != nil {
			return err
		}
		linked = append(linked, signalPublication{
			Sequence: row.Sequence,
			Channel:  row.ChannelID,
			Audience: row.AudienceID,
			Result:   result,
		})
	}
	var lockedAudience string
	for _, publication := range linked {
		if publication.Audience != lockedAudience {
			if err := lockSignalAudience(ctx, tx, key.Project, publication.Audience); err != nil {
				return err
			}
			lockedAudience = publication.Audience
		}
		if err := publication.propagate(ctx, tx, event); err != nil {
			return err
		}
	}
	return nil
}

func (publication signalPublication) propagate(ctx context.Context, tx pgx.Tx, event signalPropagation) error {
	latest, err := dbgen.New(tx).GetLatestPublishedResultSequence(ctx, dbgen.GetLatestPublishedResultSequenceParams{
		ChannelID: publication.Channel,
		ResultRef: publication.Result.ResultRef,
	})
	if err != nil {
		return err
	}
	if latest != publication.Sequence || publication.Result.Acceptance == integrations.AcceptanceWithdrawn {
		return nil
	}

	result := publication.Result
	if event.op == knowledge.SignalV1Withdraw {
		result = result.WithdrawnCopy(result.Revision+1, event.recordedAt)
		_, err := insertSignalPublication(ctx, tx, publication.Channel, result)
		return err
	}
	result = result.ApplyStaleInput(event.recordedAt)
	result.Revision++
	return appendSignalPublication(ctx, tx, event.key, event.revision, publication.Channel, result)
}

func lockSignalConnection(ctx context.Context, tx pgx.Tx, key knowledge.SignalV1ItemKey) error {
	_, err := dbgen.New(tx).LockSignalConnectionID(ctx, dbgen.LockSignalConnectionIDParams{
		ProjectID:    key.Project,
		ConnectionID: key.Connection,
	})
	return err
}

func lockSignalAudience(ctx context.Context, tx pgx.Tx, project, audience string) error {
	// Match MCPExternalStore's writer lock so cursors see committed revisions in order.
	return dbgen.New(tx).LockMCPPublicationAudience(ctx, dbgen.LockMCPPublicationAudienceParams{
		ProjectID:  project,
		AudienceID: audience,
	})
}

func appendSignalPublication(ctx context.Context, tx pgx.Tx, key knowledge.SignalV1ItemKey,
	revision, channel string, result integrations.PublishedResult) error {
	sequence, err := insertSignalPublication(ctx, tx, channel, result)
	if err != nil {
		return err
	}
	rowsAffected, err := dbgen.New(tx).InsertSignalBasisLinkFromObserved(ctx, dbgen.InsertSignalBasisLinkFromObservedParams{
		DependentKind: signalPublicationKind,
		DependentID:   strconv.FormatInt(sequence, 10),
		ProjectID:     key.Project,
		ConnectionID:  key.Connection,
		Item:          key.Item,
		Revision:      revision,
	})
	if err == nil && rowsAffected != 1 {
		return errors.New("missing signal observation for publication")
	}
	return err
}

func insertSignalPublication(ctx context.Context, tx pgx.Tx, channel string, result integrations.PublishedResult) (int64, error) {
	// The store's projected row, basis link, and outbox checkpoint must share a
	// transaction. Consumers read these rows through MCPExternalStore.
	projectionJSON, err := json.Marshal(result)
	if err != nil {
		return 0, err
	}
	return dbgen.New(tx).InsertPublishedResultRevisionReturningSeq(ctx, dbgen.InsertPublishedResultRevisionReturningSeqParams{
		ChannelID:  channel,
		Projection: projectionJSON,
	})
}

const (
	signalRiverQueueName = "signal_propagation"
	signalRiverInterval  = 2 * time.Second
	signalRiverBatchSize = 100
)

// SignalPropagationArgs identifies a committed Signal v1 outbox event.
type SignalPropagationArgs struct {
	ProjectID string `json:"project_id"`
	OutboxID  int64  `json:"outbox_id"`
}

func (SignalPropagationArgs) Kind() string { return "signal_propagation_v1" }

func (SignalPropagationArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{
		Queue:      signalRiverQueueName,
		UniqueOpts: river.UniqueOpts{ByArgs: true},
	}
}

type signalRiverWorker struct {
	river.WorkerDefaults[SignalPropagationArgs]
	pipeline *SignalPipeline
}

func (w *signalRiverWorker) Work(ctx context.Context, job *river.Job[SignalPropagationArgs]) error {
	args := job.Args
	if args.ProjectID == "" || args.OutboxID <= 0 {
		return river.JobCancel(errors.New("signal propagation requires a project and outbox ID"))
	}
	row, err := dbgen.New(w.pipeline.db).GetPendingSignalPropagationEvent(ctx, dbgen.GetPendingSignalPropagationEventParams{
		ProjectID: args.ProjectID,
		ID:        args.OutboxID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("load signal event %d: %w", args.OutboxID, err)
	}
	if !row.Ready {
		return river.JobSnooze(signalRiverInterval)
	}
	_, err = w.pipeline.processSignalPropagation(ctx, signalPropagationFromRow(row))
	return err
}

type signalRiverDispatchArgs struct{}

func (signalRiverDispatchArgs) Kind() string { return "signal_propagation_dispatch_v1" }

// The dispatcher picks up both new deliveries and pending rows from before
// River was enabled. The ledger trigger commits the outbox row with the signal.
type signalRiverDispatcher struct {
	river.WorkerDefaults[signalRiverDispatchArgs]
	db *pgxpool.Pool
}

func (w *signalRiverDispatcher) Work(ctx context.Context, _ *river.Job[signalRiverDispatchArgs]) error {
	client := river.ClientFromContext[pgx.Tx](ctx)
	var after int64
	for {
		var count int
		err := pgx.BeginFunc(ctx, w.db, func(tx pgx.Tx) error {
			rows, err := dbgen.New(tx).ListReadySignalPropagationOutbox(ctx, dbgen.ListReadySignalPropagationOutboxParams{
				RevisionNum: after,
				Limit:       signalRiverBatchSize,
			})
			if err != nil || len(rows) == 0 {
				return err
			}
			params := make([]river.InsertManyParams, 0, len(rows))
			for _, row := range rows {
				after = row.RevisionNum
				params = append(params, river.InsertManyParams{
					Args: SignalPropagationArgs{
						ProjectID: row.ProjectID,
						OutboxID:  row.ID,
					},
				})
			}
			count = len(params)
			_, err = client.InsertManyTx(ctx, tx, params)
			return err
		})
		if err != nil {
			return fmt.Errorf("dispatch signal propagation jobs: %w", err)
		}
		if count < signalRiverBatchSize {
			return nil
		}
	}
}

// NewSignalRiverQueue configures the consumer and the periodic outbox dispatch.
// The caller applies pgops.MigrateRiverQueue and owns the queue's Start and Stop.
func NewSignalRiverQueue(db *pgxpool.Pool) (*pgops.RiverQueue, error) {
	workers := river.NewWorkers()
	river.AddWorker(workers, &signalRiverWorker{pipeline: NewSignalPipeline(db)})
	river.AddWorker(workers, &signalRiverDispatcher{db: db})
	dispatch := river.NewPeriodicJob(river.PeriodicInterval(signalRiverInterval), func() (river.JobArgs, *river.InsertOpts) {
		return signalRiverDispatchArgs{}, &river.InsertOpts{
			Queue:       signalRiverQueueName,
			MaxAttempts: 1, // The next sweep can retry dispatch from the durable outbox.
			UniqueOpts:  river.UniqueOpts{ByPeriod: signalRiverInterval},
		}
	}, &river.PeriodicJobOpts{RunOnStart: true})
	return pgops.NewRiverQueue(db, river.Config{
		Workers:      workers,
		Queues:       map[string]river.QueueConfig{signalRiverQueueName: {MaxWorkers: 4}},
		PeriodicJobs: []*river.PeriodicJob{dispatch},
	})
}

// riverRuntimeState holds per-Desk River wake and readiness state on App.riverState.
type riverRuntimeState struct {
	wake   chan struct{}
	active atomic.Bool
}

func runRiverRuntime(ctx context.Context, a *App, engine *coordination.Engine) {
	state := &riverRuntimeState{wake: make(chan struct{}, 1)}
	if !a.riverState.CompareAndSwap(nil, state) {
		return
	}
	defer a.riverState.CompareAndSwap(state, nil)

	bootstrapCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	runtime, err := pgops.BootstrapRiver(bootstrapCtx, a.db, riverConfig(a, engine))
	cancel()
	if err != nil {
		pgops.LogNonFatalErr("river.bootstrap", err, context.Canceled)
		return
	}
	if err := runtime.Start(ctx); err != nil {
		pgops.LogNonFatalErr("river.start", err, context.Canceled)
		return
	}
	state.active.Store(true)
	// River stops fetching when Desk cancels ctx. Stop joins its workers while
	// SoftStopTimeout gives in-flight jobs time to finish on the live pool.
	defer func() {
		pgops.LogNonFatalErr("river.stop", runtime.Stop(context.WithoutCancel(ctx)))
	}()
	for ctx.Err() == nil {
		select {
		case <-ctx.Done():
			return
		case <-state.wake:
			err := enqueueSignalDispatch(ctx, a, runtime)
			pgops.LogNonFatalErr("river.signal_dispatch", err, context.Canceled)
		}
	}
}

func riverConfig(a *App, engine *coordination.Engine) river.Config {
	services := a.coordination()
	intake := services.IntakeEngine()
	autonomy := services.AutonomyEngine()

	workers := river.NewWorkers()
	river.AddWorker(workers, &signalRiverWorker{pipeline: NewSignalPipeline(a.db)})
	river.AddWorker(workers, &signalRiverDispatcher{db: a.db})
	river.AddWorker(workers, coordination.NewAttentionRiverWorker(engine))
	river.AddWorker(workers, coordination.NewIntakeRiverWorker(intake))
	river.AddWorker(workers, coordination.NewA4VetoRiverWorker(autonomy))

	config := river.Config{
		Workers: workers,
		Queues: map[string]river.QueueConfig{
			signalRiverQueueName:                {MaxWorkers: 4},
			coordination.AttentionRiverQueue:    {MaxWorkers: 2},
			coordination.IntakeRiverQueue:       {MaxWorkers: 2},
			coordination.AutonomyVetoRiverQueue: {MaxWorkers: 2},
		},
		PeriodicJobs: []*river.PeriodicJob{
			river.NewPeriodicJob(river.PeriodicInterval(signalRiverInterval), signalDispatchJob,
				&river.PeriodicJobOpts{RunOnStart: true}),
		},
		SoftStopTimeout: 10 * time.Second,
	}
	if a.project != "" {
		config.PeriodicJobs = append(config.PeriodicJobs,
			engine.RegisterAttentionReconciler(workers),
			intake.RegisterIntakeReconciler(workers),
			autonomy.RegisterA4VetoReconciler(workers),
		)
	}
	return config
}

// AttentionRiverManaged reports that Desk owns the shared River runtime.
func (a *App) AttentionRiverManaged() bool { return a != nil }

// AttentionRiverActive reports whether River has started on this Desk.
func (a *App) AttentionRiverActive() bool {
	if a == nil {
		return false
	}
	state := a.riverState.Load()
	return state != nil && state.active.Load()
}

func wakeSignalRiver(a *App) {
	if a == nil {
		return
	}
	if state := a.riverState.Load(); state != nil {
		select {
		case state.wake <- struct{}{}:
		default: // A dispatch wake is already pending.
		}
	}
}

func signalDispatchJob() (river.JobArgs, *river.InsertOpts) {
	return signalRiverDispatchArgs{}, &river.InsertOpts{
		Queue:       signalRiverQueueName,
		MaxAttempts: 1, // The next sweep can retry the durable outbox.
		UniqueOpts:  river.UniqueOpts{ByPeriod: signalRiverInterval},
	}
}

func enqueueSignalDispatch(ctx context.Context, a *App, runtime *pgops.RiverRuntime) error {
	args, opts := signalDispatchJob()
	return pgx.BeginFunc(ctx, a.db, func(tx pgx.Tx) error {
		_, err := runtime.InsertTx(ctx, tx, args, opts)
		return err
	})
}
