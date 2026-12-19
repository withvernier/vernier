package desk

import (
	"context"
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
	"vernier/internal/schedule"
	"vernier/internal/security"
)

const (
	defaultIntakeListLimit, maxIntakeListLimit = 50, 200
	defaultFleetLogTail, maxFleetLogTail       = 120, 500
	agentReadOnlyDenyMsg                       = "Доступ к read-only проекциям координатора разрешён только агенту или оператору."
)

var (
	errIntakeJobNotFound = errors.New("задание intake не найдено")
	appIntakeEngines     sync.Map // map[*App]*deskIntakeEngine
)

type CoordinatorIntakeJobView struct {
	ID               int64                    `json:"id"`
	SourceKind       string                   `json:"source_kind"`
	SourceRef        string                   `json:"source_ref"`
	SourceBlobSHA256 string                   `json:"source_blob_sha256"`
	InputDigest      string                   `json:"input_digest"`
	Integrity        string                   `json:"integrity"`
	Confidentiality  string                   `json:"confidentiality"`
	ChunkCount       int                      `json:"chunk_count"`
	Status           string                   `json:"status"`
	IntakeBrief      *coordinator.IntakeBrief `json:"intake_brief,omitempty"`
	ValidationError  string                   `json:"validation_error,omitempty"`
	CreatedAt        time.Time                `json:"created_at"`
	CompletedAt      *time.Time               `json:"completed_at,omitempty"`
}

type CoordinatorIntakeListResponse struct {
	Jobs []CoordinatorIntakeJobView `json:"jobs"`
}

type CoordinatorIntakeEnqueueRequest struct {
	SourceKind       string `json:"source_kind"`
	SourceRef        string `json:"source_ref"`
	SourceBlobSHA256 string `json:"source_blob_sha256,omitempty"`
	LetterID         int64  `json:"letter_id,omitempty"`
	Header           string `json:"header,omitempty"`
	Body             string `json:"body,omitempty"`
	Confidentiality  string `json:"confidentiality,omitempty"`
	Sync             bool   `json:"sync,omitempty"`
}

type AgentFleetDispatchView struct {
	ID             int64      `json:"id"`
	TaskKey        string     `json:"task_key"`
	TaskTitle      string     `json:"task_title"`
	PartKey        string     `json:"part_key"`
	PlanVersion    int64      `json:"plan_version"`
	Repo           string     `json:"repo,omitempty"`
	Priority       int        `json:"priority"`
	ProfileID      string     `json:"profile_id,omitempty"`
	Holder         string     `json:"holder,omitempty"`
	Status         string     `json:"status"`
	WorkRunID      int64      `json:"work_run_id,omitempty"`
	Branch         string     `json:"branch,omitempty"`
	ExitCode       *int       `json:"exit_code,omitempty"`
	ErrorMessage   string     `json:"error_message,omitempty"`
	Paths          []string   `json:"paths"`
	CreatedAt      time.Time  `json:"created_at"`
	StartedAt      *time.Time `json:"started_at,omitempty"`
	LastActivityAt *time.Time `json:"last_activity_at,omitempty"`
	EndedAt        *time.Time `json:"ended_at,omitempty"`
	UpdatedAt      time.Time  `json:"updated_at"`
}

type AgentFleetRunnerView struct {
	ID            string `json:"id"`
	Label         string `json:"label"`
	Binary        string `json:"binary"`
	Available     bool   `json:"available"`
	HookSupported bool   `json:"hook_supported"`
	HookStatus    string `json:"hook_status"`
	Default       bool   `json:"default"`
	Builtin       bool   `json:"builtin"`
}

type AgentFleetStatusResponse struct {
	Mode            string                   `json:"mode"`
	MaxParallel     int                      `json:"max_parallel"`
	WaveBudget      int                      `json:"wave_budget"`
	WaveUsed        int                      `json:"wave_used"`
	DefaultProfile  string                   `json:"default_profile,omitempty"`
	PauseReason     string                   `json:"pause_reason,omitempty"`
	PausedByBreaker bool                     `json:"paused_by_breaker"`
	Rev             int64                    `json:"rev"`
	ActiveCount     int                      `json:"active_count"`
	ReadyCount      int                      `json:"ready_count"`
	StalledCount    int                      `json:"stalled_count"`
	Dispatches      []AgentFleetDispatchView `json:"dispatches"`
	Waiting         []schedule.Waiting       `json:"waiting"`
	Runners         []AgentFleetRunnerView   `json:"runners"`
}

type AgentFleetLogsResponse struct {
	DispatchID int64  `json:"dispatch_id"`
	TaskKey    string `json:"task_key,omitempty"`
	PartKey    string `json:"part_key,omitempty"`
	Status     string `json:"status"`
	Lines      string `json:"lines"`
}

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

type deskIntakeEngine struct {
	app      *App
	mu       sync.RWMutex
	drainMu  sync.Mutex
	drainCh  chan struct{}
	executor coordinator.IntakeExecutor
	started  bool
	cancel   context.CancelFunc
	wg       sync.WaitGroup
}

func (a *App) intakeEngine() *deskIntakeEngine {
	if v, ok := appIntakeEngines.Load(a); ok {
		return v.(*deskIntakeEngine)
	}
	actual, _ := appIntakeEngines.LoadOrStore(a, &deskIntakeEngine{
		app: a, drainCh: make(chan struct{}, 1),
	})
	return actual.(*deskIntakeEngine)
}

func (a *App) SetCoordinatorIntakeExecutor(exec coordinator.IntakeExecutor) {
	eng := a.intakeEngine()
	eng.mu.Lock()
	eng.executor = exec
	eng.mu.Unlock()
}

func (a *App) StopCoordinatorIntake() {
	if v, ok := appIntakeEngines.LoadAndDelete(a); ok {
		eng := v.(*deskIntakeEngine)
		eng.mu.Lock()
		cancel := eng.cancel
		eng.mu.Unlock()
		if cancel != nil {
			cancel()
		}
		eng.wg.Wait()
	}
}

func (e *deskIntakeEngine) start() {
	if e.app.db == nil || e.app.warmupCtx == nil {
		return
	}
	e.mu.Lock()
	if e.started {
		e.mu.Unlock()
		return
	}
	e.started = true
	ctx, cancel := context.WithCancel(e.app.warmupCtx)
	e.cancel = cancel
	e.mu.Unlock()
	evCh, broker := make(chan StreamEvent, 32), e.app.ensureBroker()
	e.wg.Add(3)
	go func() {
		defer e.wg.Done()
		defer close(evCh)
		_ = broker.joe.Subscribe(ctx, sse.Subscription{Client: &coordinatorSSEAdapter{ch: evCh}, Topics: []string{sseTopicOperator}})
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

func (e *deskIntakeEngine) notifyDrain() {
	if e == nil || e.drainCh == nil {
		return
	}
	select {
	case e.drainCh <- struct{}{}:
	default:
	}
}

func (e *deskIntakeEngine) runDrainLoop(ctx context.Context) {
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

func (e *deskIntakeEngine) drainQueuedJobs(ctx context.Context) {
	if e == nil || e.app == nil || e.app.db == nil {
		return
	}
	e.drainMu.Lock()
	defer e.drainMu.Unlock()
	attempted := make(map[int64]bool)
	q := dbgen.New(e.app.db)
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
			intakeTimeout := e.app.coordinatorEngine().executionConfig().IntakeExecutionTimeout()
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

func (e *deskIntakeEngine) lastSynthesizedIntakeID(ctx context.Context) int64 {
	if e == nil || e.app == nil || e.app.db == nil {
		return 0
	}
	if err := dbgen.New(e.app.db).CoordinatorEnsureSettings(ctx); err != nil {
		return 0
	}
	id, err := crashdb.New(e.app.db).CrashGetLastSynthesizedIntakeID(ctx)
	if err != nil {
		return 0
	}
	return id
}

func (e *deskIntakeEngine) advanceLastSynthesizedIntakeID(ctx context.Context, intakeID int64) int64 {
	if e == nil || e.app == nil || e.app.db == nil || intakeID <= 0 {
		return intakeID
	}
	if err := dbgen.New(e.app.db).CoordinatorEnsureSettings(ctx); err != nil {
		return intakeID
	}
	persisted, err := crashdb.New(e.app.db).CrashAdvanceLastSynthesizedIntakeID(ctx, intakeID)
	if err != nil {
		return intakeID
	}
	return persisted
}

func (a *App) registerCoordinatorIntakeAPI(api huma.API) {
	eng, coord := a.intakeEngine(), a.coordinatorEngine()
	eng.start()
	errs := []int{http.StatusBadRequest, http.StatusForbidden, http.StatusNotFound, http.StatusInternalServerError}
	opOnly := func(ctx context.Context) error {
		if !principalFromContext(ctx).IsOperator() {
			return huma.Error403Forbidden(coordinatorOperatorOnlyMsg)
		}
		return nil
	}
	allowAgent := func(ctx context.Context) error {
		if p := principalFromContext(ctx); !p.IsAgent() && !p.IsOperator() {
			return huma.Error403Forbidden(agentReadOnlyDenyMsg)
		}
		return nil
	}
	huma.Register(api, huma.Operation{OperationID: "get-coordinator-intake", Method: http.MethodGet, Path: "/api/coordinator/intake", Summary: "List coordinator intake jobs including private entries (operator-only)", Errors: errs}, func(ctx context.Context, in *intakeListInput) (*intakeListOutput, error) {
		if err := opOnly(ctx); err != nil {
			return nil, err
		}
		jobs, err := eng.listJobs(ctx, in.Status, in.Limit, true)
		return &intakeListOutput{Body: CoordinatorIntakeListResponse{Jobs: jobs}}, mapIntakeErr(err)
	})
	huma.Register(api, huma.Operation{OperationID: "get-coordinator-intake-by-id", Method: http.MethodGet, Path: "/api/coordinator/intake/{id}", Summary: "Get a coordinator intake job by ID including private entries (operator-only)", Errors: errs}, func(ctx context.Context, in *intakeIDInput) (*intakeJobOutput, error) {
		if err := opOnly(ctx); err != nil {
			return nil, err
		}
		job, err := eng.getJob(ctx, in.ID, true)
		return &intakeJobOutput{Body: job}, mapIntakeErr(err)
	})
	huma.Register(api, huma.Operation{OperationID: "post-coordinator-intake-enqueue", Method: http.MethodPost, Path: "/api/coordinator/intake/enqueue", DefaultStatus: http.StatusAccepted, MaxBodyBytes: maxAPIBodyBytes, SkipValidateBody: true, Summary: "Enqueue sanitized blob or text into Contour 1 Quarantined Intake Spoke (operator-only)", Errors: errs}, func(ctx context.Context, in *intakeEnqueueInput) (*intakeJobOutput, error) {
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
		jobs, err := eng.listJobs(ctx, in.Status, in.Limit, false)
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
		status, err := coord.Status(ctx)
		return &agentFleetStatusOutput{Body: projectAgentFleetStatus(status)}, mapAPIError(err)
	})
	huma.Register(api, huma.Operation{OperationID: "get-agent-coordinator-fleet-logs", Method: http.MethodGet, Path: "/api/agent/coordinator/fleet/logs/{id}", Summary: "Read sanitized trailing log lines of a coordinator worker dispatch (agent read-only)", Errors: errs}, func(ctx context.Context, in *agentFleetLogsInput) (*agentFleetLogsOutput, error) {
		if err := allowAgent(ctx); err != nil {
			return nil, err
		}
		res, err := eng.readAgentFleetLogs(ctx, coord, in.ID, in.Tail)
		return &agentFleetLogsOutput{Body: res}, mapDispatchErr(err)
	})
}

func (a *App) EnqueueCoordinatorIntake(ctx context.Context, req CoordinatorIntakeEnqueueRequest) (CoordinatorIntakeJobView, error) {
	return a.intakeEngine().enqueue(ctx, req)
}

func (a *App) ProcessCoordinatorIntakeJob(ctx context.Context, jobID int64) (CoordinatorIntakeJobView, error) {
	return a.intakeEngine().processSynchronousJob(ctx, jobID, "")
}

func (e *deskIntakeEngine) enqueue(ctx context.Context, req CoordinatorIntakeEnqueueRequest) (CoordinatorIntakeJobView, error) {
	if e.app.db == nil {
		return CoordinatorIntakeJobView{}, errors.New("база данных не инициализирована")
	}
	sourceKind, sourceRef := strings.ToLower(strings.TrimSpace(req.SourceKind)), strings.TrimSpace(req.SourceRef)
	if !coordinator.ValidIntakeSourceKind(sourceKind) || sourceRef == "" {
		return CoordinatorIntakeJobView{}, problem("Укажите корректные source_kind (eml|jira|mcp|external_ai|derived) и source_ref")
	}
	q, conf := dbgen.New(e.app.db), coordinator.NormalizeIntakeConfidentiality(req.Confidentiality)
	if req.LetterID > 0 {
		if prov, err := q.ClaimGetOriginMessageProvenance(ctx, req.LetterID); err == nil && prov.Confidentiality == coordinator.IntakeConfidentialityPrivate {
			conf = coordinator.IntakeConfidentialityPrivate
		}
	}
	blobSHA := strings.ToLower(strings.TrimSpace(req.SourceBlobSHA256))
	if blobSHA == "" {
		if strings.TrimSpace(req.Body) == "" {
			return CoordinatorIntakeJobView{}, problem("Укажите source_blob_sha256 или body")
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
	e.app.publishEvent(StreamEvent{Rev: rev, Kind: "coordinator_intake", Private: conf == coordinator.IntakeConfidentialityPrivate})
	if req.Sync {
		return e.processSynchronousJob(ctx, row.ID, req.Header)
	}
	e.notifyDrain()
	return mapIntakeJobRow(row), nil
}

func (e *deskIntakeEngine) processSynchronousJob(ctx context.Context, jobID int64, header string) (CoordinatorIntakeJobView, error) {
	timeout := e.app.coordinatorEngine().executionConfig().IntakeExecutionTimeout()
	ctx, cancel := context.WithTimeout(ctx, synchronousIntakeJobBudget(timeout))
	defer cancel()
	return e.processJob(ctx, jobID, header, timeout)
}

func (e *deskIntakeEngine) processJob(ctx context.Context, jobID int64, header string, timeout time.Duration) (CoordinatorIntakeJobView, error) {
	if e.app.db == nil {
		return CoordinatorIntakeJobView{}, errors.New("база данных не инициализирована")
	}
	q := dbgen.New(e.app.db)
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
		ProfileID: profileID, BaseProfile: baseProf, Executor: exec, Auditor: deskIntakeAuditText, Timeout: timeout,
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
	e.app.publishEvent(StreamEvent{Rev: rev, Kind: "coordinator_intake", Private: isPriv})
	if !isPriv {
		e.app.publishEvent(StreamEvent{Rev: rev, Kind: "intake_ready", Private: false})
	}
	return mapIntakeJobRow(completed), nil
}

func (e *deskIntakeEngine) failJob(ctx context.Context, q *dbgen.Queries, id int64, status, reason string) (CoordinatorIntakeJobView, error) {
	failed, err := q.CoordinatorIntakeFailJob(ctx, dbgen.CoordinatorIntakeFailJobParams{ID: id, Status: status, ValidationError: strings.TrimSpace(reason)})
	if err != nil {
		return CoordinatorIntakeJobView{}, err
	}
	rev, _ := q.GetDeskRev(ctx)
	e.app.publishEvent(StreamEvent{Rev: rev, Kind: "coordinator_intake", Private: failed.Confidentiality == coordinator.IntakeConfidentialityPrivate})
	return mapIntakeJobRow(failed), nil
}
