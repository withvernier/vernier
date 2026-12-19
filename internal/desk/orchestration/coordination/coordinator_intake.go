package coordination

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/jackc/pgx/v5"
	"github.com/tmaxmax/go-sse"

	"vernier/internal/coordinator"
	"vernier/internal/desk/coord"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/dbgen/crashdb"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/knowledge"
	"vernier/internal/security"
)

const (
	maxIntakeListLimit = coord.MaxIntakeListLimit

	agentReadOnlyDenyMsg = "Доступ к read-only проекциям координатора разрешён только агенту или оператору."
)

var errIntakeJobNotFound = coord.ErrIntakeJobNotFound

type CoordinatorIntakeJobView = coord.CoordinatorIntakeJobView
type CoordinatorIntakeListResponse = coord.CoordinatorIntakeListResponse
type CoordinatorIntakeEnqueueRequest = coord.CoordinatorIntakeEnqueueRequest
type AgentFleetDispatchView = coord.AgentFleetDispatchView
type AgentFleetRunnerView = coord.AgentFleetRunnerView
type AgentFleetStatusResponse = coord.AgentFleetStatusResponse
type AgentFleetLogsResponse = coord.AgentFleetLogsResponse

type intakeListInput struct {
	Status string `query:"status" required:"false"`
	Limit  int    `query:"limit" required:"false"`
}
type intakeIDInput struct {
	ID int64 `path:"id"`
}
type intakeEnqueueInput struct {
	Body CoordinatorIntakeEnqueueRequest
}
type intakeListOutput struct{ Body CoordinatorIntakeListResponse }
type intakeJobOutput struct{ Body CoordinatorIntakeJobView }
type agentFleetStatusOutput struct{ Body AgentFleetStatusResponse }
type agentFleetLogsInput struct {
	ID   int64 `path:"id"`
	Tail int   `query:"tail" required:"false"`
}
type agentFleetLogsOutput struct{ Body AgentFleetLogsResponse }

type IntakeEngine struct {
	app      *Services
	mu       sync.RWMutex
	drainMu  sync.Mutex
	drainCh  chan struct{}
	executor coordinator.IntakeExecutor
	started  bool
	stopped  bool
	cancel   context.CancelFunc
	wg       sync.WaitGroup
}

func (a *Services) IntakeEngine() *IntakeEngine {
	services := &a.coordinatorServices
	services.mu.Lock()
	defer services.mu.Unlock()
	if services.intake == nil {
		services.intake = &IntakeEngine{app: a, stopped: services.closing, drainCh: make(chan struct{}, 1)}
	}
	return services.intake
}

func (a *Services) SetCoordinatorIntakeExecutor(exec coordinator.IntakeExecutor) {
	eng := a.IntakeEngine()
	eng.mu.Lock()
	eng.executor = exec
	eng.mu.Unlock()
}

func (a *Services) StopCoordinatorIntake() {
	services := &a.coordinatorServices
	services.mu.Lock()
	eng := services.intake
	services.intake = nil
	services.mu.Unlock()
	if eng == nil {
		return
	}
	eng.mu.Lock()
	eng.stopped = true
	cancel := eng.cancel
	eng.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	eng.wg.Wait()
}

func (e *IntakeEngine) Start() {
	if e.app.DB == nil || e.app.WarmupCtx == nil {
		return
	}
	e.mu.Lock()
	if e.started || e.stopped {
		e.mu.Unlock()
		return
	}
	e.started = true
	ctx, cancel := context.WithCancel(e.app.WarmupCtx)
	e.cancel = cancel
	// Register workers before Stop can observe a started engine and wait.
	e.wg.Add(3)
	e.mu.Unlock()
	evCh, broker := make(chan StreamEvent, 32), e.app.Subscribe
	go func() {
		defer e.wg.Done()
		defer close(evCh)
		_ = broker(ctx, sse.Subscription{Client: &CoordinatorSSEAdapter{Events: evCh}, Topics: []string{e.app.OperatorTopic}})
	}()
	go func() {
		defer e.wg.Done()
		for {
			select {
			case <-ctx.Done():
				return
			case ev, ok := <-evCh:
				if !ok {
					return
				}
				if ev.Kind == "mail" && ev.Letter > 0 {
					e.handleExternalMailSignal(ctx, ev.Letter)
				}
			}
		}
	}()
	go func() {
		defer e.wg.Done()
		e.runDrainLoop(ctx)
	}()
}

func (e *IntakeEngine) notifyDrain() {
	if e == nil || e.drainCh == nil {
		return
	}
	select {
	case e.drainCh <- struct{}{}:
	default:
	}
}

func (e *IntakeEngine) runDrainLoop(ctx context.Context) {
	e.drainQueuedJobs(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-e.drainCh:
			e.drainQueuedJobs(ctx)
		}
	}
}

func (e *IntakeEngine) drainQueuedJobs(ctx context.Context) {
	if e == nil || e.app == nil || e.app.DB == nil {
		return
	}
	e.drainMu.Lock()
	defer e.drainMu.Unlock()
	attempted := make(map[int64]bool)
	q := dbgen.New(e.app.DB)
	for {
		if ctx.Err() != nil {
			return
		}
		listCtx, listCancel := context.WithTimeout(ctx, coordinatorRefreshWindow)
		jobs, err := q.CoordinatorIntakeListQueuedJobs(listCtx, coordinatorIntakeRecoveryLimit)
		listCancel()
		if err != nil || len(jobs) == 0 {
			return
		}
		processedAny := false
		for _, job := range jobs {
			if ctx.Err() != nil {
				return
			}
			if attempted[job.ID] {
				continue
			}
			attempted[job.ID] = true
			checkCtx, checkCancel := context.WithTimeout(ctx, coordinatorRefreshWindow)
			cur, getErr := q.CoordinatorIntakeGetJobByID(checkCtx, job.ID)
			checkCancel()
			if getErr != nil || cur.Status != coordinator.IntakeStatusQueued {
				continue
			}
			processedAny = true
			intakeTimeout := e.app.CoordinatorEngine().ExecutionConfig().IntakeExecutionTimeout()
			jobCtx, jobCancel := context.WithTimeout(ctx, coord.IntakeJobBudget(intakeTimeout))
			if _, pErr := e.processJob(jobCtx, job.ID, "", intakeTimeout); pErr != nil && !errors.Is(pErr, context.Canceled) {
				log.Printf("coordinator intake drain error (job=%d): %v", job.ID, pErr)
			}
			jobCancel()
		}
		if !processedAny {
			return
		}
	}
}

func (e *IntakeEngine) lastSynthesizedIntakeID(ctx context.Context) int64 {
	if e == nil || e.app == nil || e.app.DB == nil {
		return 0
	}
	if err := dbgen.New(e.app.DB).CoordinatorEnsureSettings(ctx); err != nil {
		return 0
	}
	id, err := crashdb.New(e.app.DB).CrashGetLastSynthesizedIntakeID(ctx)
	if err != nil {
		return 0
	}
	return id
}

func (e *IntakeEngine) advanceLastSynthesizedIntakeID(ctx context.Context, intakeID int64) int64 {
	if e == nil || e.app == nil || e.app.DB == nil || intakeID <= 0 {
		return intakeID
	}
	if err := dbgen.New(e.app.DB).CoordinatorEnsureSettings(ctx); err != nil {
		return intakeID
	}
	persisted, err := crashdb.New(e.app.DB).CrashAdvanceLastSynthesizedIntakeID(ctx, intakeID)
	if err != nil {
		return intakeID
	}
	return persisted
}

func (a *Services) RegisterCoordinatorIntakeAPI(api huma.API) {
	eng, engine := a.IntakeEngine(), a.CoordinatorEngine()
	eng.Start()
	errs := []int{http.StatusBadRequest, http.StatusForbidden, http.StatusNotFound, http.StatusInternalServerError}
	opOnly := func(ctx context.Context) error {
		if !deskkit.PrincipalFromContext(ctx).IsOperator() {
			return huma.Error403Forbidden(coordinatorOperatorOnlyMsg)
		}
		return nil
	}
	allowAgent := func(ctx context.Context) error {
		if p := deskkit.PrincipalFromContext(ctx); !p.IsAgent() && !p.IsOperator() {
			return huma.Error403Forbidden(agentReadOnlyDenyMsg)
		}
		return nil
	}
	huma.Register(api, huma.Operation{OperationID: "get-coordinator-intake", Method: http.MethodGet, Path: "/api/coordinator/intake", Summary: "List coordinator intake jobs including private entries (operator-only)", Errors: errs}, func(ctx context.Context, in *intakeListInput) (*intakeListOutput, error) {
		if err := opOnly(ctx); err != nil {
			return nil, err
		}
		jobs, err := eng.ListJobs(ctx, in.Status, in.Limit, true)
		return &intakeListOutput{Body: CoordinatorIntakeListResponse{Jobs: jobs}}, mapIntakeErr(err)
	})
	huma.Register(api, huma.Operation{OperationID: "get-coordinator-intake-by-id", Method: http.MethodGet, Path: "/api/coordinator/intake/{id}", Summary: "Get a coordinator intake job by ID including private entries (operator-only)", Errors: errs}, func(ctx context.Context, in *intakeIDInput) (*intakeJobOutput, error) {
		if err := opOnly(ctx); err != nil {
			return nil, err
		}
		job, err := eng.getJob(ctx, in.ID, true)
		return &intakeJobOutput{Body: job}, mapIntakeErr(err)
	})
	huma.Register(api, huma.Operation{OperationID: "post-coordinator-intake-enqueue", Method: http.MethodPost, Path: "/api/coordinator/intake/enqueue", DefaultStatus: http.StatusAccepted, MaxBodyBytes: deskkit.MaxAPIBodyBytes, SkipValidateBody: true, Summary: "Enqueue sanitized blob or text into Contour 1 Quarantined Intake Spoke (operator-only)", Errors: errs}, func(ctx context.Context, in *intakeEnqueueInput) (*intakeJobOutput, error) {
		if err := opOnly(ctx); err != nil {
			return nil, err
		}
		job, err := eng.enqueue(ctx, in.Body)
		return &intakeJobOutput{Body: job}, mapIntakeErr(err)
	})
	huma.Register(api, huma.Operation{OperationID: "get-agent-coordinator-intake", Method: http.MethodGet, Path: "/api/agent/coordinator/intake", Summary: "List public sanitized IntakeBrief jobs (agent read-only)", Errors: errs}, func(ctx context.Context, in *intakeListInput) (*intakeListOutput, error) {
		if err := allowAgent(ctx); err != nil {
			return nil, err
		}
		jobs, err := eng.ListJobs(ctx, in.Status, in.Limit, false)
		return &intakeListOutput{Body: CoordinatorIntakeListResponse{Jobs: jobs}}, mapIntakeErr(err)
	})
	huma.Register(api, huma.Operation{OperationID: "get-agent-coordinator-intake-by-id", Method: http.MethodGet, Path: "/api/agent/coordinator/intake/{id}", Summary: "Show a single public sanitized IntakeBrief job (agent read-only)", Errors: errs}, func(ctx context.Context, in *intakeIDInput) (*intakeJobOutput, error) {
		if err := allowAgent(ctx); err != nil {
			return nil, err
		}
		job, err := eng.getJob(ctx, in.ID, false)
		return &intakeJobOutput{Body: job}, mapIntakeErr(err)
	})
	huma.Register(api, huma.Operation{OperationID: "get-agent-coordinator-fleet-status", Method: http.MethodGet, Path: "/api/agent/coordinator/fleet/status", Summary: "Read-only fleet status of coordinator workers and schedule (agent read-only)", Errors: errs}, func(ctx context.Context, _ *struct{}) (*agentFleetStatusOutput, error) {
		if err := allowAgent(ctx); err != nil {
			return nil, err
		}
		status, err := engine.Status(ctx)
		return &agentFleetStatusOutput{Body: coord.ProjectAgentFleetStatus(status)}, deskkit.MapAPIError(err)
	})
	huma.Register(api, huma.Operation{OperationID: "get-agent-coordinator-fleet-logs", Method: http.MethodGet, Path: "/api/agent/coordinator/fleet/logs/{id}", Summary: "Read sanitized trailing log lines of a coordinator worker dispatch (agent read-only)", Errors: errs}, func(ctx context.Context, in *agentFleetLogsInput) (*agentFleetLogsOutput, error) {
		if err := allowAgent(ctx); err != nil {
			return nil, err
		}
		res, err := coord.ReadAgentFleetLogs(ctx, eng.intakeQueries(), engine.readDispatchLogs, in.ID, in.Tail)
		return &agentFleetLogsOutput{Body: res}, mapDispatchErr(err)
	})
}

func (a *Services) EnqueueCoordinatorIntake(ctx context.Context, req CoordinatorIntakeEnqueueRequest) (CoordinatorIntakeJobView, error) {
	return a.IntakeEngine().enqueue(ctx, req)
}

func (a *Services) ProcessCoordinatorIntakeJob(ctx context.Context, jobID int64) (CoordinatorIntakeJobView, error) {
	return a.IntakeEngine().processSynchronousJob(ctx, jobID, "")
}

func (e *IntakeEngine) enqueue(ctx context.Context, req CoordinatorIntakeEnqueueRequest) (CoordinatorIntakeJobView, error) {
	if e.app.DB == nil {
		return CoordinatorIntakeJobView{}, errors.New("база данных не инициализирована")
	}
	sourceKind, sourceRef := strings.ToLower(strings.TrimSpace(req.SourceKind)), strings.TrimSpace(req.SourceRef)
	if !coordinator.ValidIntakeSourceKind(sourceKind) || sourceRef == "" {
		return CoordinatorIntakeJobView{}, deskkit.Problem("Укажите корректные source_kind (eml|jira|mcp|external_ai|derived) и source_ref")
	}
	q, conf := dbgen.New(e.app.DB), coordinator.NormalizeIntakeConfidentiality(req.Confidentiality)
	if req.LetterID > 0 {
		if prov, err := q.ClaimGetOriginMessageProvenance(ctx, req.LetterID); err == nil && prov.Confidentiality == coordinator.IntakeConfidentialityPrivate {
			conf = coordinator.IntakeConfidentialityPrivate
		}
	}
	blobSHA := strings.ToLower(strings.TrimSpace(req.SourceBlobSHA256))
	if blobSHA == "" {
		if strings.TrimSpace(req.Body) == "" {
			return CoordinatorIntakeJobView{}, deskkit.Problem("Укажите source_blob_sha256 или body")
		}
		var err error
		if blobSHA, err = sanitizeAndStoreIntakeBlob(ctx, q, req.Body); err != nil {
			return CoordinatorIntakeJobView{}, err
		}
	} else if _, err := q.ZoneGetBlob(ctx, blobSHA); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return CoordinatorIntakeJobView{}, errIntakeJobNotFound
		}
		return CoordinatorIntakeJobView{}, err
	}
	row, err := q.CoordinatorIntakeInsertJob(ctx, dbgen.CoordinatorIntakeInsertJobParams{
		SourceKind: sourceKind, SourceRef: sourceRef, SourceBlobSha256: blobSHA,
		InputDigest: coordinator.CanonicalIntakeDigest(sourceKind, sourceRef, blobSHA, conf), Confidentiality: conf,
	})
	if err != nil {
		return CoordinatorIntakeJobView{}, err
	}
	rev, _ := q.GetDeskRev(ctx)
	e.app.PublishEvent(StreamEvent{Rev: rev, Kind: "coordinator_intake", Private: conf == coordinator.IntakeConfidentialityPrivate})
	if req.Sync {
		return e.processSynchronousJob(ctx, row.ID, req.Header)
	}
	e.notifyDrain()
	return coord.MapIntakeJobRow(row), nil
}

func (e *IntakeEngine) processSynchronousJob(ctx context.Context, jobID int64, header string) (CoordinatorIntakeJobView, error) {
	timeout := e.app.CoordinatorEngine().ExecutionConfig().IntakeExecutionTimeout()
	ctx, cancel := context.WithTimeout(ctx, SynchronousIntakeJobBudget(timeout))
	defer cancel()
	return e.processJob(ctx, jobID, header, timeout)
}

func (e *IntakeEngine) processJob(ctx context.Context, jobID int64, header string, timeout time.Duration) (CoordinatorIntakeJobView, error) {
	if e.app.DB == nil {
		return CoordinatorIntakeJobView{}, errors.New("база данных не инициализирована")
	}
	q := dbgen.New(e.app.DB)
	row, err := q.CoordinatorIntakeGetJobByID(ctx, jobID)
	if errors.Is(err, pgx.ErrNoRows) {
		return CoordinatorIntakeJobView{}, errIntakeJobNotFound
	}
	if err != nil {
		return CoordinatorIntakeJobView{}, err
	}
	blob, err := q.ZoneGetBlob(ctx, row.SourceBlobSha256)
	if err != nil {
		return e.failJob(ctx, q, row.ID, coordinator.IntakeStatusFailed, "исходный desk_blob не найден")
	}
	cleaned, _ := security.StripIngressUnicode(string(blob.Data))
	sanitized, _, err := security.Redact(ctx, cleaned)
	if err != nil {
		return e.failJob(ctx, q, row.ID, coordinator.IntakeStatusFailedValidation, "ошибка редактирования секретов входного текста")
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
			_, _ = q.CoordinatorIntakeUpdateProgress(pCtx, dbgen.CoordinatorIntakeUpdateProgressParams{ID: row.ID, Status: status, ChunkCount: int32(chunkCount)})
		},
	}
	res, runErr := spoke.Process(ctx, coordinator.IntakeInput{SourceKind: row.SourceKind, SourceRef: row.SourceRef, SourceBlobSHA256: row.SourceBlobSha256, Header: header, Body: sanitized, Confidentiality: row.Confidentiality})
	if runErr != nil {
		var valErr *coordinator.IntakeValidationError
		status := coordinator.IntakeStatusFailed
		if errors.As(runErr, &valErr) {
			status = coordinator.IntakeStatusFailedValidation
		}
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			persistCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), coordinatorRefreshWindow)
			defer cancel()
			return e.failJob(persistCtx, q, row.ID, status, runErr.Error())
		}
		return e.failJob(ctx, q, row.ID, status, runErr.Error())
	}
	completed, err := q.CoordinatorIntakeCompleteJob(ctx, dbgen.CoordinatorIntakeCompleteJobParams{ID: row.ID, ChunkCount: int32(res.ChunkCount), IntakeBrief: res.BriefJSON})
	if err != nil {
		return CoordinatorIntakeJobView{}, err
	}
	rev, isPriv := int64(0), completed.Confidentiality == coordinator.IntakeConfidentialityPrivate
	rev, _ = q.GetDeskRev(ctx)
	e.app.PublishEvent(StreamEvent{Rev: rev, Kind: "coordinator_intake", Private: isPriv})
	if !isPriv {
		e.app.PublishEvent(StreamEvent{Rev: rev, Kind: "intake_ready", Private: false})
	}
	return coord.MapIntakeJobRow(completed), nil
}

func (e *IntakeEngine) failJob(ctx context.Context, q *dbgen.Queries, id int64, status, reason string) (CoordinatorIntakeJobView, error) {
	failed, err := q.CoordinatorIntakeFailJob(ctx, dbgen.CoordinatorIntakeFailJobParams{ID: id, Status: status, ValidationError: strings.TrimSpace(reason)})
	if err != nil {
		return CoordinatorIntakeJobView{}, err
	}
	rev, _ := q.GetDeskRev(ctx)
	e.app.PublishEvent(StreamEvent{Rev: rev, Kind: "coordinator_intake", Private: failed.Confidentiality == coordinator.IntakeConfidentialityPrivate})
	return coord.MapIntakeJobRow(failed), nil
}

func mapIntakeErr(err error) error {
	if errors.Is(err, errIntakeJobNotFound) {
		return huma.Error404NotFound(err.Error())
	}
	return deskkit.MapAPIError(err)
}

func (e *IntakeEngine) resolveIntakeProfile(ctx context.Context, q *dbgen.Queries) (string, coordinator.RunnerProfile) {
	engine := e.app.CoordinatorEngine()
	engine.mu.RLock()
	cfg, look := engine.runnersCfg, engine.lookPath
	engine.mu.RUnlock()
	return coord.ResolveIntakeProfile(ctx, q, cfg, look)
}

func (e *IntakeEngine) handleExternalMailSignal(ctx context.Context, letterID int64) {
	if e.app.DB == nil || letterID <= 0 {
		return
	}
	rCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var rawState json.RawMessage
	if err := e.app.DB.QueryRow(rCtx, e.app.StateQuery).Scan(&rawState); err != nil {
		return
	}
	coord.HandleExternalMail(rCtx, dbgen.New(e.app.DB), rawState, letterID, e.enqueue)
}

func (e *IntakeEngine) intakeQueries() *dbgen.Queries {
	if e.app.DB == nil {
		return nil
	}
	return dbgen.New(e.app.DB)
}

func (e *IntakeEngine) ListJobs(ctx context.Context, status string, limit int, includePrivate bool) ([]CoordinatorIntakeJobView, error) {
	return coord.ListIntakeJobs(ctx, e.intakeQueries(), status, limit, includePrivate)
}

func (e *IntakeEngine) getJob(ctx context.Context, id int64, includePrivate bool) (CoordinatorIntakeJobView, error) {
	return coord.GetIntakeJob(ctx, e.intakeQueries(), id, includePrivate)
}

func sanitizeAndStoreIntakeBlob(ctx context.Context, q *dbgen.Queries, raw string) (string, error) {
	return coord.SanitizeAndStoreIntakeBlob(ctx, q, raw, knowledge.MaxBlobBytes)
}
func (e *IntakeEngine) Stopped() bool { e.mu.RLock(); defer e.mu.RUnlock(); return e.stopped }
