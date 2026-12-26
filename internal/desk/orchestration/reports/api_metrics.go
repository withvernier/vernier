package reports

import (
	"context"
	"mime"
	"net/http"
	"reflect"
	"strings"

	"github.com/danielgtaylor/huma/v2"
	"github.com/jackc/pgx/v5/pgxpool"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/observability"
)

// ActivityTimelineSource carries per-request repository and policy inputs for
// the shift activity timeline endpoint.
type ActivityTimelineSource struct {
	DB           *pgxpool.Pool
	RepoPath     string
	TaskPrefix   string
	TargetBranch string
}

type activityTimelineInput struct {
	Window string `query:"window" required:"false" default:"12h" doc:"Aggregation window: 1h, 6h, 12h, or 24h"`
}

type activityTimelineOutput struct {
	Body ActivityTimelineResponse
}

// RegisterActivityTimelineAPI mounts GET /api/reports/activity-timeline.
func RegisterActivityTimelineAPI(api huma.API, resolve func() ActivityTimelineSource) {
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
		var src ActivityTimelineSource
		if resolve != nil {
			src = resolve()
		}
		opts := ActivityTimelineOptions{
			TaskPrefix:   src.TaskPrefix,
			TargetBranch: qualifyLocalBranchRef(src.TargetBranch),
		}
		resp, err := ReadActivityTimelineWithOptions(ctx, src.DB, src.RepoPath, in.Window, opts)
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

// TraceImportDeps provides project context and remote-mode checks for trace import
// without coupling reports to routes or branches packages.
type TraceImportDeps struct {
	DB              *pgxpool.Pool
	ProjectRepoPath func() string
	ProjectID       func() string
	IsRemote        func(context.Context) bool
}

type traceImportInput struct {
	RawBody []byte `contentType:"application/json"`
}

type traceImportOutput struct {
	Body TraceImportResult
}

// RegisterTraceImportAPI mounts POST /api/trace/import with local-operator and
// application/json enforcement plus canonical OpenAPI request schema.
func RegisterTraceImportAPI(api huma.API, deps TraceImportDeps) {
	const path = "/api/trace/import"
	requestBody := &huma.RequestBody{}
	huma.Register(api, huma.Operation{
		OperationID:      "import-trace",
		Method:           http.MethodPost,
		Path:             path,
		Summary:          "Import canonical external episode traces into the selected local project",
		MaxBodyBytes:     MaxTraceImportBodyBytes,
		SkipValidateBody: true,
		RequestBody:      requestBody,
		Errors: []int{
			http.StatusBadRequest, http.StatusForbidden, http.StatusConflict,
			http.StatusRequestEntityTooLarge, http.StatusUnsupportedMediaType, http.StatusServiceUnavailable,
		},
		Middlewares: huma.Middlewares{func(ctx huma.Context, next func(huma.Context)) {
			requestCtx := ctx.Context()
			if (deps.IsRemote != nil && deps.IsRemote(requestCtx)) || !deskkit.PrincipalFromContext(requestCtx).IsOperator() {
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
		var repoPath, projectID string
		if deps.ProjectRepoPath != nil {
			repoPath = deps.ProjectRepoPath()
		}
		if deps.ProjectID != nil {
			projectID = deps.ProjectID()
		}
		result, err := ImportTraceBatch(ctx, deps.DB, repoPath, projectID, in.RawBody)
		if err != nil {
			return nil, deskkit.MapAPIError(err)
		}
		return &traceImportOutput{Body: result}, nil
	})
	// Huma's RawBody preserves the original trace bytes and avoids its JSON errors
	// that echo submitted values. Replace the inferred binary schema for clients.
	registry := api.OpenAPI().Components.Schemas
	requestBody.Content["application/json"].Schema = registry.Schema(reflect.TypeFor[TraceImportRequest](), true, "")
}

// FrictionMuxDeps provides metrics, task-key resolution, and stream publishing
// for the friction HTTP mux without coupling reports to orchestration/coordination.
type FrictionMuxDeps struct {
	Metrics     *observability.Metrics
	ResolveTask func(context.Context, *dbgen.Queries, string) (string, error)
	Publish     func(deskkit.StreamEvent)
}

// RegisterFrictionMux mounts the agent and coordinator friction HTTP routes.
func RegisterFrictionMux(mux *http.ServeMux, deps FrictionMuxDeps) {
	var db dbgen.DBTX
	if deps.Metrics != nil {
		db = deps.Metrics.DB
	}
	handler := &observability.FrictionHandler{
		Metrics:    deps.Metrics,
		CheckTaint: (Friction{ResolveTask: deps.ResolveTask, DB: db}).CheckTaint,
		Publish:    deps.Publish,
	}
	mux.HandleFunc("POST /api/agent/friction", handler.Submit)
	mux.HandleFunc("GET /api/agent/friction", handler.List)
	mux.HandleFunc("GET /api/coordinator/friction", handler.List)
}
