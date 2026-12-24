package desk

import (
	"context"
	"encoding/json"
	"mime"
	"net/http"
	"reflect"
	"strings"

	"github.com/danielgtaylor/huma/v2"
	"github.com/jackc/pgx/v5/pgxpool"

	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/observability"
	"vernier/internal/desk/orchestration/coordination"
	"vernier/internal/desk/orchestration/reports"
	"vernier/internal/desk/routes"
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
		var (
			db       *pgxpool.Pool
			repoPath string
			opts     reports.ActivityTimelineOptions
		)
		if a != nil {
			db = a.db
			br := branchesFor(a)
			opts.TaskPrefix = br.LoadActivePolicy().EffectiveTaskPrefix() //nolint:contextcheck // branches.Service.LoadActivePolicy takes no context
			targetBranch := strings.TrimSpace(br.ActiveBranch())
			if repo, ok := a.repos[a.project]; ok {
				repoPath = repo.Path
				if targetBranch == "" {
					targetBranch = strings.TrimSpace(repo.Branch)
				}
			}
			opts.TargetBranch = qualifyLocalBranchRef(targetBranch)
		}
		resp, err := reports.ReadActivityTimelineWithOptions(ctx, db, repoPath, in.Window, opts)
		if err != nil {
			return nil, deskkit.MapAPIError(err)
		}
		return &activityTimelineOutput{Body: resp}, nil
	})
}

func qualifyLocalBranchRef(branch string) string {
	branch = strings.TrimSpace(branch)
	if branch == "" || branch == "HEAD" || strings.HasPrefix(branch, "refs/") || strings.HasPrefix(branch, "-") {
		return branch
	}
	return "refs/heads/" + branch
}

func registerMetricsFeatureRoutes(reg *RouteRegistry) {
	reg.MustRegisterAPI("optimization-metrics", func(api huma.API, a *App) { reportsFor(a).RegisterMetrics(api) })
	reg.MustRegisterAPI("activity-timeline", func(api huma.API, a *App) { registerActivityTimelineRoute(api, a) })
	reg.MustRegisterAPI("trace-import", registerTraceImportRoute)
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

type traceImportInput struct {
	RawBody []byte `contentType:"application/json"`
}

type traceImportOutput struct {
	Body reports.TraceImportResult
}

func registerTraceImportRoute(api huma.API, a *App) {
	const path = "/api/trace/import"
	requestBody := &huma.RequestBody{}
	huma.Register(api, huma.Operation{
		OperationID:      "import-trace",
		Method:           http.MethodPost,
		Path:             path,
		Summary:          "Import canonical external episode traces into the selected local project",
		MaxBodyBytes:     reports.MaxTraceImportBodyBytes,
		SkipValidateBody: true,
		RequestBody:      requestBody,
		Errors: []int{
			http.StatusBadRequest, http.StatusForbidden, http.StatusConflict,
			http.StatusRequestEntityTooLarge, http.StatusUnsupportedMediaType, http.StatusServiceUnavailable,
		},
		Middlewares: huma.Middlewares{func(ctx huma.Context, next func(huma.Context)) {
			requestCtx := ctx.Context()
			if routes.ServerPolicyFromContext(requestCtx).IsRemote() || !deskkit.PrincipalFromContext(requestCtx).IsOperator() {
				_ = huma.WriteErr(api, ctx, http.StatusForbidden, "Trace import requires a verified local operator.")
				return
			}
			mediaType, _, err := mime.ParseMediaType(ctx.Header("Content-Type"))
			if err != nil || mediaType != "application/json" {
				_ = huma.WriteErr(api, ctx, http.StatusUnsupportedMediaType, "Trace import requires application/json.")
				return
			}
			next(ctx)
		}},
	}, func(ctx context.Context, in *traceImportInput) (*traceImportOutput, error) {
		result, err := reports.ImportTraceBatch(ctx, a.db, branchesFor(a).ProjectRepoPath(), a.identity.ProjectID, in.RawBody)
		if err != nil {
			return nil, deskkit.MapAPIError(err)
		}
		return &traceImportOutput{Body: result}, nil
	})
	// Huma's RawBody preserves the original trace bytes and avoids its JSON errors
	// that echo submitted values. Replace the inferred binary schema for clients.
	registry := api.OpenAPI().Components.Schemas
	requestBody.Content["application/json"].Schema = registry.Schema(reflect.TypeFor[reports.TraceImportRequest](), true, "")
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
