package coordination

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"vernier/internal/coordinator"
	"vernier/internal/desk/coord"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/schedule"
)

type CoordinatorJournalEntryView = coord.CoordinatorJournalEntryView
type CoordinatorJournalListResponse = coord.CoordinatorJournalListResponse
type CoordinatorJournalNoteRequest = coord.CoordinatorJournalNoteRequest
type CoordinatorJournalPinRequest = coord.CoordinatorJournalPinRequest
type CoordinatorJournalDigestRequest = coord.CoordinatorJournalDigestRequest
type ChronicleWriteRequest = coord.ChronicleWriteRequest
type ChronicleEntryView = coord.ChronicleEntryView

type coordinatorJournalListInput struct {
	Pinned bool   `query:"pinned" required:"false" doc:"Return only pinned lessons"`
	Kind   string `query:"kind" required:"false" doc:"Filter by kind: note, wave_summary, daily_digest, operator_note, chronicle_note"`
	Q      string `query:"q" required:"false" doc:"Full-text search query"`
	Date   string `query:"date" required:"false" doc:"Filter by exact YYYY-MM-DD entry_date"`
	From   string `query:"from" required:"false" doc:"Filter entries from YYYY-MM-DD (inclusive)"`
	To     string `query:"to" required:"false" doc:"Filter entries to YYYY-MM-DD (inclusive)"`
	Task   string `query:"task" required:"false" doc:"Filter chronicle entries by task key (e.g. VRN-916)"`
	Paths  string `query:"paths" required:"false" doc:"Comma-separated relative paths to filter chronicle entries"`
	Limit  int    `query:"limit" required:"false" doc:"Maximum number of entries to return"`
}

type coordinatorChronicleWriteInput struct {
	Body ChronicleWriteRequest
}

type coordinatorChronicleEntryOutput struct {
	Body ChronicleEntryView
}

type coordinatorRunExitInterviewInput struct {
	ID   int64 `path:"id" doc:"Work run identifier"`
	Body ExitInterviewRequest
}

type coordinatorRunExitInterviewOutput struct {
	Body ExitInterviewResponse
}

type coordinatorJournalIDInput struct {
	ID int64 `path:"id" doc:"Coordinator journal entry identifier"`
}

type coordinatorJournalNoteInput struct {
	Body CoordinatorJournalNoteRequest
}

type coordinatorJournalPinInput struct {
	ID   int64 `path:"id" doc:"Coordinator journal entry identifier"`
	Body CoordinatorJournalPinRequest
}

type coordinatorJournalDigestInput struct {
	Body CoordinatorJournalDigestRequest
}

type coordinatorJournalListOutput struct {
	Body CoordinatorJournalListResponse
}

type coordinatorJournalEntryOutput struct {
	Body CoordinatorJournalEntryView
}

func (a *Services) RegisterCoordinatorJournalAPI(api huma.API) {
	eng := a.ChiefEngine()
	errs := []int{http.StatusBadRequest, http.StatusForbidden, http.StatusNotFound, http.StatusInternalServerError}

	huma.Register(api, huma.Operation{
		OperationID: "get-coordinator-journal", Method: http.MethodGet, Path: "/api/coordinator/journal",
		Summary: "List and search Coordinator Journal entries (operator-only)", Errors: errs,
	}, func(ctx context.Context, in *coordinatorJournalListInput) (*coordinatorJournalListOutput, error) {
		res, err := eng.Journal().List(ctx, coord.JournalListFilter{
			Kind: in.Kind, PinnedOnly: in.Pinned, EntryDate: in.Date,
			DateFrom: in.From, DateTo: in.To, Query: in.Q,
			Task: in.Task, Paths: splitCommaPaths(in.Paths), Limit: in.Limit,
		})
		return &coordinatorJournalListOutput{Body: res}, mapJournalErr(err)
	})

	huma.Register(api, huma.Operation{
		OperationID: "get-coordinator-journal-by-id", Method: http.MethodGet, Path: "/api/coordinator/journal/{id}",
		Summary: "Get a single Coordinator Journal entry by ID (operator-only)", Errors: errs,
	}, func(ctx context.Context, in *coordinatorJournalIDInput) (*coordinatorJournalEntryOutput, error) {
		res, err := eng.Journal().Get(ctx, in.ID)
		return &coordinatorJournalEntryOutput{Body: res}, mapJournalErr(err)
	})

	huma.Register(api, huma.Operation{
		OperationID: "post-coordinator-journal", Method: http.MethodPost, Path: "/api/coordinator/journal",
		Summary:      "Create an operator_note entry in Coordinator Journal with IFC and reference checks (operator-only)",
		MaxBodyBytes: deskkit.MaxAPIBodyBytes, SkipValidateBody: true, Errors: errs,
	}, func(ctx context.Context, in *coordinatorJournalNoteInput) (*coordinatorJournalEntryOutput, error) {
		res, err := eng.Journal().CreateOperatorNote(ctx, in.Body)
		return &coordinatorJournalEntryOutput{Body: res}, mapJournalErr(err)
	})

	huma.Register(api, huma.Operation{
		OperationID: "post-coordinator-journal-pin", Method: http.MethodPost, Path: "/api/coordinator/journal/{id}/pin",
		Summary:      "Pin or unpin a Coordinator Journal entry as a lesson for future Chief sessions (operator-only)",
		MaxBodyBytes: deskkit.MaxAPIBodyBytes, SkipValidateBody: true, Errors: errs,
	}, func(ctx context.Context, in *coordinatorJournalPinInput) (*coordinatorJournalEntryOutput, error) {
		res, err := eng.Journal().SetPinned(ctx, in.ID, in.Body.Pinned)
		return &coordinatorJournalEntryOutput{Body: res}, mapJournalErr(err)
	})

	huma.Register(api, huma.Operation{
		OperationID: "post-coordinator-journal-digest", Method: http.MethodPost, Path: "/api/coordinator/journal/digest",
		Summary:      "Generate a daily_digest or wave_summary entry from PG17 facts via fast profile (operator-only)",
		MaxBodyBytes: deskkit.MaxAPIBodyBytes, SkipValidateBody: true, Errors: errs,
	}, func(ctx context.Context, in *coordinatorJournalDigestInput) (*coordinatorJournalEntryOutput, error) {
		res, err := eng.Journal().GenerateDigest(ctx, in.Body, eng.journalDigestRunner())
		return &coordinatorJournalEntryOutput{Body: res}, mapJournalErr(err)
	})

	huma.Register(api, huma.Operation{
		OperationID: "get-agent-coordinator-journal", Method: http.MethodGet, Path: "/api/agent/coordinator/journal",
		Summary: "List and search public Coordinator Journal entries (agent read-only)", Errors: errs,
	}, func(ctx context.Context, in *coordinatorJournalListInput) (*coordinatorJournalListOutput, error) {
		res, err := eng.Journal().List(ctx, coord.JournalListFilter{
			Kind: in.Kind, PinnedOnly: in.Pinned, EntryDate: in.Date,
			DateFrom: in.From, DateTo: in.To, Query: in.Q,
			Task: in.Task, Paths: splitCommaPaths(in.Paths), Limit: in.Limit,
		})
		return &coordinatorJournalListOutput{Body: res}, mapJournalErr(err)
	})

	huma.Register(api, huma.Operation{
		OperationID: "post-agent-coordinator-journal", Method: http.MethodPost, Path: "/api/agent/coordinator/journal",
		Summary:          "Record a bounded worker chronicle_note with IFC taint gate and normative firewall",
		MaxBodyBytes:     deskkit.MaxAPIBodyBytes,
		SkipValidateBody: true,
		Errors:           []int{http.StatusBadRequest, http.StatusForbidden, http.StatusUnprocessableEntity, http.StatusInternalServerError},
	}, func(ctx context.Context, in *coordinatorChronicleWriteInput) (*coordinatorChronicleEntryOutput, error) {
		q := dbgen.New(a.DB)
		if err := checkChronicleTaintFailClosed(ctx, a, q, in.Body.RunID, in.Body.TaskKey); err != nil {
			return nil, mapJournalErr(err)
		}
		req := in.Body
		req.AuthorRole = coord.AuthorRoleWorker
		req.Pinned = false
		res, err := eng.Journal().CreateChronicleNote(ctx, req)
		return &coordinatorChronicleEntryOutput{Body: res}, mapJournalErr(err)
	})

	huma.Register(api, huma.Operation{
		OperationID: "post-coordinator-run-exit-interview", Method: http.MethodPost, Path: "/api/coordinator/runs/{id}/exit-interview",
		Summary:          "Evaluate and prepare or execute a read-only Guided Exit Interview for a worker run (operator-only)",
		MaxBodyBytes:     deskkit.MaxAPIBodyBytes,
		SkipValidateBody: true,
		Errors:           []int{http.StatusBadRequest, http.StatusForbidden, http.StatusNotFound, http.StatusUnprocessableEntity, http.StatusInternalServerError},
	}, func(ctx context.Context, in *coordinatorRunExitInterviewInput) (*coordinatorRunExitInterviewOutput, error) {
		res, err := a.RunExitInterview(ctx, in.ID, in.Body)
		return &coordinatorRunExitInterviewOutput{Body: res}, mapJournalErr(err)
	})

	huma.Register(api, huma.Operation{
		OperationID: "get-agent-coordinator-journal-by-id", Method: http.MethodGet, Path: "/api/agent/coordinator/journal/{id}",
		Summary: "Show a single public Coordinator Journal entry by ID (agent read-only)", Errors: errs,
	}, func(ctx context.Context, in *coordinatorJournalIDInput) (*coordinatorJournalEntryOutput, error) {
		res, err := eng.Journal().Get(ctx, in.ID)
		return &coordinatorJournalEntryOutput{Body: res}, mapJournalErr(err)
	})
}

func splitCommaPaths(raw string) []string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	var out []string
	for part := range strings.SplitSeq(trimmed, ",") {
		if s := strings.TrimSpace(part); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func mapJournalErr(err error) error {
	if errors.Is(err, coord.ErrJournalEntryNotFound) {
		return huma.Error404NotFound(err.Error())
	}
	if errors.Is(err, coord.ErrChronicleNormativeViolation) || errors.Is(err, coord.ErrChronicleEpistemicViolation) {
		return huma.Error422UnprocessableEntity(err.Error())
	}
	return deskkit.MapAPIError(err)
}

func (e *ChiefEngine) Journal() coord.Journal {
	if e.app == nil || e.app.DB == nil {
		return coord.Journal{}
	}
	return e.journalWithQueries(dbgen.New(e.app.DB))
}

func (e *ChiefEngine) journalWithQueries(q *dbgen.Queries) coord.Journal {
	return coord.Journal{Queries: q, Project: e.ProjectKey(), WorkDir: e.ProjectWorkDir(), References: e.referenceVerifier(), Events: e.app}
}

func (e *ChiefEngine) journalDigestRunner() coord.DigestRuntime {
	return chiefDigestRuntime{e: e}
}

type chiefDigestRuntime struct{ e *ChiefEngine }

func (r chiefDigestRuntime) Runners() (coordinator.RunnersConfig, func(string) (string, error)) {
	engine := r.e.app.CoordinatorEngine()
	engine.mu.RLock()
	defer engine.mu.RUnlock()
	return engine.runnersCfg, engine.lookPath
}

func (r chiefDigestRuntime) ChiefProfile(cs dbgen.CoordinatorChiefGetSettingsRow, requested string) (string, coordinator.RunnerProfile) {
	return r.e.resolveChiefProfile(cs, requested)
}

func (r chiefDigestRuntime) Executor() coordinator.ChiefExecutor { return r.e.resolveExecutor() }

func (r chiefDigestRuntime) Timeout() time.Duration {
	return r.e.app.CoordinatorEngine().ExecutionConfig().ChiefExecutionTimeout()
}

type chiefCardSnapshotSource struct{ e *ChiefEngine }

func (s chiefCardSnapshotSource) ScheduleWithState(ctx context.Context) (schedule.Report, json.RawMessage, error) {
	return s.e.computeScheduleReportWithState(ctx)
}

func (s chiefCardSnapshotSource) ControlLevel(ctx context.Context, q *dbgen.Queries) string {
	cfg, _ := loadAutonomySettings(ctx, q)
	return cfg.ControlLevel
}

func (s chiefCardSnapshotSource) PendingDecisions(ctx context.Context, rawState json.RawMessage, ctrlLevel string) []coordinator.ChiefPendingDecision {
	return coord.PendingDecisions(ctx, rawState, ctrlLevel, s.e.app.Integrations)
}

type chiefCardVerificationRuntime struct{ e *ChiefEngine }

func (r chiefCardVerificationRuntime) BreakerOpen() bool                   { return r.e.isSupervisorBreakerOpen() }
func (r chiefCardVerificationRuntime) PublishEvent(ev deskkit.StreamEvent) { r.e.app.PublishEvent(ev) }

type engineRecoveryController struct{ engine *Engine }

func (c engineRecoveryController) ResetBreaker() {
	if sup, ok := c.engine.ResolveSupervisor().(*DeskCoordinatorSupervisor); ok && sup != nil {
		sup.ResetBreaker()
	}
}

func (c engineRecoveryController) RetryDispatch(ctx context.Context, id int64, profileID string) (coordinator.Dispatch, error) {
	return c.engine.retryDispatch(ctx, id, profileID)
}

func (c engineRecoveryController) ResumeDispatch(ctx context.Context, id int64, req coordinator.ResumeRequest) (coordinator.Dispatch, error) {
	return c.engine.resumeDispatch(ctx, id, req)
}

type chiefGateExecutor struct {
	e    *ChiefEngine
	ctx  context.Context
	q    *dbgen.Queries
	card dbgen.CoordinatorActionCard
}

func (g chiefGateExecutor) ApplyGateCommand(in coord.GateCommand) (string, error) {
	cmd := Command{Action: in.Action, ID: in.ID, Answer: in.Answer, Reason: in.Reason}
	if in.Action == "take" {
		cmd.Repo = g.e.app.Project
	}
	res, err := g.e.applyDeskCmd(g.ctx, g.q, cmd)
	return res.Task, err
}

func (g chiefGateExecutor) MergeGateResult(in coordinator.UnblockConflictPayload) ([]CoordinatorDispatch, string, error) {
	return g.e.routeUnblockMergeResultContour3(g.ctx, g.card, in)
}

func (e *ChiefEngine) recordChiefTurnJournalNote(ctx context.Context, q *dbgen.Queries, turnID int64, note *coordinator.ChiefJournalNote) error {
	return e.journalWithQueries(q).RecordTurnNote(ctx, turnID, note)
}

func (e *ChiefEngine) loadJournalContextForPacket(ctx context.Context, q *dbgen.Queries) []coordinator.ChiefJournalContext {
	return coord.JournalContext(ctx, q)
}
