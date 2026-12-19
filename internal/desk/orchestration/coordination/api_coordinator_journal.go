package coordination

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"vernier/internal/coordinator"
	"vernier/internal/desk/coord"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
)

type CoordinatorJournalEntryView = coord.CoordinatorJournalEntryView
type CoordinatorJournalListResponse = coord.CoordinatorJournalListResponse
type CoordinatorJournalNoteRequest = coord.CoordinatorJournalNoteRequest
type CoordinatorJournalPinRequest = coord.CoordinatorJournalPinRequest
type CoordinatorJournalDigestRequest = coord.CoordinatorJournalDigestRequest

type coordinatorJournalListInput struct {
	Pinned bool   `query:"pinned" required:"false" doc:"Return only pinned lessons"`
	Kind   string `query:"kind" required:"false" doc:"Filter by kind: note, wave_summary, daily_digest, operator_note"`
	Q      string `query:"q" required:"false" doc:"Full-text search query"`
	Date   string `query:"date" required:"false" doc:"Filter by exact YYYY-MM-DD entry_date"`
	From   string `query:"from" required:"false" doc:"Filter entries from YYYY-MM-DD (inclusive)"`
	To     string `query:"to" required:"false" doc:"Filter entries to YYYY-MM-DD (inclusive)"`
	Limit  int    `query:"limit" required:"false" doc:"Maximum number of entries to return"`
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

	huma.Register(api, huma.Operation{
		OperationID: "get-coordinator-journal", Method: http.MethodGet, Path: "/api/coordinator/journal",
		Summary: "List and search Coordinator Journal entries (operator-only)", Errors: errs,
	}, func(ctx context.Context, in *coordinatorJournalListInput) (*coordinatorJournalListOutput, error) {
		if err := opOnly(ctx); err != nil {
			return nil, err
		}
		res, err := eng.Journal().List(ctx, coord.JournalListFilter{
			Kind: in.Kind, PinnedOnly: in.Pinned, EntryDate: in.Date,
			DateFrom: in.From, DateTo: in.To, Query: in.Q, Limit: in.Limit,
		})
		return &coordinatorJournalListOutput{Body: res}, mapJournalErr(err)
	})

	huma.Register(api, huma.Operation{
		OperationID: "get-coordinator-journal-by-id", Method: http.MethodGet, Path: "/api/coordinator/journal/{id}",
		Summary: "Get a single Coordinator Journal entry by ID (operator-only)", Errors: errs,
	}, func(ctx context.Context, in *coordinatorJournalIDInput) (*coordinatorJournalEntryOutput, error) {
		if err := opOnly(ctx); err != nil {
			return nil, err
		}
		res, err := eng.Journal().Get(ctx, in.ID)
		return &coordinatorJournalEntryOutput{Body: res}, mapJournalErr(err)
	})

	huma.Register(api, huma.Operation{
		OperationID: "post-coordinator-journal", Method: http.MethodPost, Path: "/api/coordinator/journal",
		Summary:      "Create an operator_note entry in Coordinator Journal with IFC and reference checks (operator-only)",
		MaxBodyBytes: deskkit.MaxAPIBodyBytes, SkipValidateBody: true, Errors: errs,
	}, func(ctx context.Context, in *coordinatorJournalNoteInput) (*coordinatorJournalEntryOutput, error) {
		if err := opOnly(ctx); err != nil {
			return nil, err
		}
		res, err := eng.Journal().CreateOperatorNote(ctx, in.Body)
		return &coordinatorJournalEntryOutput{Body: res}, mapJournalErr(err)
	})

	huma.Register(api, huma.Operation{
		OperationID: "post-coordinator-journal-pin", Method: http.MethodPost, Path: "/api/coordinator/journal/{id}/pin",
		Summary:      "Pin or unpin a Coordinator Journal entry as a lesson for future Chief sessions (operator-only)",
		MaxBodyBytes: deskkit.MaxAPIBodyBytes, SkipValidateBody: true, Errors: errs,
	}, func(ctx context.Context, in *coordinatorJournalPinInput) (*coordinatorJournalEntryOutput, error) {
		if err := opOnly(ctx); err != nil {
			return nil, err
		}
		res, err := eng.Journal().SetPinned(ctx, in.ID, in.Body.Pinned)
		return &coordinatorJournalEntryOutput{Body: res}, mapJournalErr(err)
	})

	huma.Register(api, huma.Operation{
		OperationID: "post-coordinator-journal-digest", Method: http.MethodPost, Path: "/api/coordinator/journal/digest",
		Summary:      "Generate a daily_digest or wave_summary entry from PG17 facts via fast profile (operator-only)",
		MaxBodyBytes: deskkit.MaxAPIBodyBytes, SkipValidateBody: true, Errors: errs,
	}, func(ctx context.Context, in *coordinatorJournalDigestInput) (*coordinatorJournalEntryOutput, error) {
		if err := opOnly(ctx); err != nil {
			return nil, err
		}
		res, err := eng.Journal().GenerateDigest(ctx, in.Body, eng.journalDigestRunner())
		return &coordinatorJournalEntryOutput{Body: res}, mapJournalErr(err)
	})

	huma.Register(api, huma.Operation{
		OperationID: "get-agent-coordinator-journal", Method: http.MethodGet, Path: "/api/agent/coordinator/journal",
		Summary: "List and search public Coordinator Journal entries (agent read-only)", Errors: errs,
	}, func(ctx context.Context, in *coordinatorJournalListInput) (*coordinatorJournalListOutput, error) {
		if err := allowAgent(ctx); err != nil {
			return nil, err
		}
		res, err := eng.Journal().List(ctx, coord.JournalListFilter{
			Kind: in.Kind, PinnedOnly: in.Pinned, EntryDate: in.Date,
			DateFrom: in.From, DateTo: in.To, Query: in.Q, Limit: in.Limit,
		})
		return &coordinatorJournalListOutput{Body: res}, mapJournalErr(err)
	})

	huma.Register(api, huma.Operation{
		OperationID: "get-agent-coordinator-journal-by-id", Method: http.MethodGet, Path: "/api/agent/coordinator/journal/{id}",
		Summary: "Show a single public Coordinator Journal entry by ID (agent read-only)", Errors: errs,
	}, func(ctx context.Context, in *coordinatorJournalIDInput) (*coordinatorJournalEntryOutput, error) {
		if err := allowAgent(ctx); err != nil {
			return nil, err
		}
		res, err := eng.Journal().Get(ctx, in.ID)
		return &coordinatorJournalEntryOutput{Body: res}, mapJournalErr(err)
	})
}

func mapJournalErr(err error) error {
	if errors.Is(err, coord.ErrJournalEntryNotFound) {
		return huma.Error404NotFound(err.Error())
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
	return coord.Journal{Queries: q, Project: e.ProjectKey(), WorkDir: e.ProjectWorkDir(), References: e.referenceVerifier(), Publish: e.app.PublishEvent}
}

func (e *ChiefEngine) journalDigestRunner() coord.JournalDigestRunner {
	return coord.JournalDigestRunner{
		Runners: func() (coordinator.RunnersConfig, func(string) (string, error)) {
			engine := e.app.CoordinatorEngine()
			engine.mu.RLock()
			defer engine.mu.RUnlock()
			return engine.runnersCfg, engine.lookPath
		},
		ChiefProfile: e.resolveChiefProfile,
		Executor:     e.resolveExecutor,
		Timeout:      func() time.Duration { return e.app.CoordinatorEngine().ExecutionConfig().ChiefExecutionTimeout() },
	}
}

func (e *ChiefEngine) recordChiefTurnJournalNote(ctx context.Context, q *dbgen.Queries, turnID int64, note *coordinator.ChiefJournalNote) error {
	return e.journalWithQueries(q).RecordTurnNote(ctx, turnID, note)
}

func (e *ChiefEngine) loadJournalContextForPacket(ctx context.Context, q *dbgen.Queries) []coordinator.ChiefJournalContext {
	return coord.JournalContext(ctx, q)
}
