package desk

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/danielgtaylor/huma/v2"
	"github.com/jackc/pgx/v5/pgxpool"

	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/observability"
	"vernier/internal/desk/orchestration/coordination"
	"vernier/internal/desk/orchestration/reports"
)

type activityTimelineInput struct {
	Window string `query:"window" required:"false" default:"12h" doc:"Aggregation window: 1h, 6h, 12h, or 24h"`
}

type activityTimelineOutput struct {
	Body reports.ActivityTimelineResponse
}

func registerActivityTimelineRoute(api huma.API, a *App) {
	huma.Register(api, huma.Operation{
		OperationID: "get-activity-timeline",
		Method:      http.MethodGet,
		Path:        "/api/reports/activity-timeline",
		Summary:     "Read Today shift activity timeline (concurrent agent runs, main branch commits, and shift friction)",
		Errors: []int{
			http.StatusBadRequest,
			http.StatusForbidden,
			http.StatusInternalServerError,
		},
	}, func(ctx context.Context, in *activityTimelineInput) (*activityTimelineOutput, error) {
		var db *pgxpool.Pool
		var repoPath string
		if a != nil {
			db = a.db
			if repo, ok := a.repos[a.project]; ok {
				repoPath = repo.Path
			}
		}
		resp, err := reports.ReadActivityTimeline(ctx, db, repoPath, in.Window)
		if err != nil {
			return nil, deskkit.MapAPIError(err)
		}
		return &activityTimelineOutput{Body: resp}, nil
	})
}

func registerMetricsFeatureRoutes(reg *RouteRegistry) {
	reg.MustRegisterAPI("optimization-metrics", func(api huma.API, a *App) { reportsFor(a).RegisterMetrics(api) })
	reg.MustRegisterAPI("activity-timeline", func(api huma.API, a *App) { registerActivityTimelineRoute(api, a) })
	reg.MustRegisterMux("optimization-metrics-otel", func(mux *http.ServeMux, a *App) { mux.HandleFunc("GET /api/metrics/otel", reportsFor(a).ExportOTel) })
	reg.MustRegisterMux("agent-friction", func(mux *http.ServeMux, a *App) {
		metrics := reportsFor(a).Metrics
		handler := &observability.FrictionHandler{
			Metrics:    metrics,
			CheckTaint: (reports.Friction{ResolveTask: coordination.ResolveChiefTaskID, DB: metrics.DB}).CheckTaint,
			Publish:    a.stream.Publish,
		}
		mux.HandleFunc("POST /api/agent/friction", handler.Submit)
		mux.HandleFunc("GET /api/agent/friction", handler.List)
		mux.HandleFunc("GET /api/coordinator/friction", handler.List)
	})
}

type HarnessEventIngestRequest = observability.HarnessEventIngestRequest
type HarnessEventIngestResponse = observability.HarnessEventIngestResponse

func readState(a *App) func(context.Context) (json.RawMessage, error) {
	return func(ctx context.Context) (json.RawMessage, error) {
		var raw json.RawMessage
		err := a.db.QueryRow(ctx, stateQuery).Scan(&raw)
		return raw, err
	}
}

func readSummaryState(a *App) func(context.Context, int, bool) (json.RawMessage, error) {
	return func(ctx context.Context, closedLimit int, includeSources bool) (json.RawMessage, error) {
		var raw json.RawMessage
		err := a.db.QueryRow(ctx, stateSummaryQuery, closedLimit, includeSources).Scan(&raw)
		return raw, err
	}
}

func reportL4Codes() observability.L4Codes {
	return observability.L4Codes{
		MissingCmd:  l4CodeMissingCmd,
		CheckFailed: l4CodeCheckFailed,
		DirtyEval:   l4CodeDirtyEval,
	}
}

func reportsFor(a *App) reports.Service {
	if a == nil {
		return reports.New(nil, "", nil, reportL4Codes(), currentSkillSHA)
	}
	return reports.New(a.db, a.project, readState(a), reportL4Codes(), currentSkillSHA)
}

// Preserve the Desk API for callers of the friction endpoints.
const (
	FrictionStatusOpen     = observability.FrictionStatusOpen
	FrictionStatusTriaged  = observability.FrictionStatusTriaged
	FrictionStatusResolved = observability.FrictionStatusResolved
	FrictionStatusWontFix  = observability.FrictionStatusWontFix
	FrictionCorroborated   = observability.FrictionCorroborated
	FrictionUncorroborated = observability.FrictionUncorroborated
	FrictionContradicted   = observability.FrictionContradicted
)

type FrictionSubmitRequest = observability.FrictionSubmitRequest
type AgentFrictionSubmitResponse = observability.AgentFrictionSubmitResponse
type AgentFrictionReportView = observability.AgentFrictionReportView
type OperatorFrictionReportView = observability.OperatorFrictionReportView
