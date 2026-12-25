package desk

import (
	"context"
	"encoding/json"
	"log"
	"mime"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"time"
	"unicode"

	"github.com/danielgtaylor/huma/v2"
	"github.com/jackc/pgx/v5/pgxpool"

	"vernier/internal/desk/auth"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/knowledge"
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

const (
	signalsPath               = "/api/signals"
	signalRevisionsPath       = signalsPath + "/{id}/revisions"
	signalConnectionScope     = "signals:connection:"
	signalConnectionPrincipal = "connector:signal:"
)

func registerSignalsMux(mux *http.ServeMux, a *App) {
	var store *knowledge.SignalV1Store
	if a.db != nil {
		store = knowledge.NewSignalV1Store(a.db)
	}
	ingress := knowledge.NewSignalV1Handler(store, func(ctx context.Context, _ string) (knowledge.SignalV1Scope, bool) {
		p := principalFromContext(ctx)
		connection, ok := strings.CutPrefix(p.ID, signalConnectionPrincipal)
		return knowledge.SignalV1Scope{ProjectID: projectIDForIdentity(a), ConnectionID: connection}, p.IsConnector() && ok
	})
	mux.HandleFunc("POST "+signalsPath, func(w http.ResponseWriter, r *http.Request) {
		ingress.ServeHTTP(signalDispatchResponse{ResponseWriter: w, wake: func() { wakeSignalRiver(a) }}, r)
	})
	mux.HandleFunc("GET "+signalsPath, func(w http.ResponseWriter, r *http.Request) { readSignals(a, w, r) })
	mux.HandleFunc("GET "+signalRevisionsPath, func(w http.ResponseWriter, r *http.Request) { readSignals(a, w, r) })
}

type signalDispatchResponse struct {
	http.ResponseWriter
	wake func()
}

func (w signalDispatchResponse) WriteHeader(status int) {
	w.ResponseWriter.WriteHeader(status)
	if status == http.StatusOK {
		// The receipt follows the commit of both the revision and its outbox
		// row. River's periodic sweep also recovers rows after a missed wake.
		w.wake()
	}
}

// Signal delivery accepts connector tokens minted with exactly one project_id
// and one scope, "signals:connection:<connection_id>". The dedicated scope
// only grants delivery here. The Signal v1 store checks the live connection.
func resolveSignalPrincipal(a *App, r *http.Request) (deskkit.Principal, bool) {
	if a.db == nil || r.Method != http.MethodPost || r.URL.Path != signalsPath {
		return deskkit.Principal{}, false
	}
	headers := r.Header.Values("Authorization")
	if len(headers) != 1 {
		return deskkit.Principal{}, false
	}
	scheme, token, _ := strings.Cut(headers[0], " ")
	token = strings.TrimLeft(token, " ")
	if !strings.EqualFold(scheme, "Bearer") || !strings.HasPrefix(token, auth.TokenPrefixConnector) {
		return deskkit.Principal{}, false
	}
	ctx := r.Context()
	q := dbgen.New(a.db)
	row, err := q.IdentityGetActiveAPITokenByHash(ctx, auth.HashToken(token))
	project := projectIDForIdentity(a)
	if err != nil || row.Prefix != auth.TokenPrefixConnector || row.Role != string(RoleConnector) ||
		project == "" || len(row.ProjectIds) != 1 || row.ProjectIds[0] != project || len(row.Scopes) != 1 {
		return deskkit.Principal{}, false
	}
	connection, ok := strings.CutPrefix(row.Scopes[0], signalConnectionScope)
	if !ok || strings.TrimSpace(connection) == "" {
		return deskkit.Principal{}, false
	}
	if err := q.IdentityTouchAPIToken(ctx, row.ID); err != nil {
		log.Printf("auth: failed to touch signal connector token: %v", err)
	}
	return deskkit.Principal{Role: RoleConnector, ID: signalConnectionPrincipal + connection, ActorID: row.ActorID}, true
}

type signalRequestURLKey struct{}

// The ACL sees decoded paths, while signal item IDs occupy one escaped URL
// segment and may themselves contain slashes. Restore the URL for ServeMux
// so it can match the original segment and decode the item ID.
func signalRevisionACLPath(secure func(http.Handler) http.Handler) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		secured := secure(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if original, ok := r.Context().Value(signalRequestURLKey{}).(*url.URL); ok {
				r.URL = original
			}
			next.ServeHTTP(w, r)
		}))
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, signalsPath+"/") {
				escaped := r.URL.EscapedPath()
				item, hasPrefix := strings.CutPrefix(escaped, signalsPath+"/")
				item, hasSuffix := strings.CutSuffix(item, "/revisions")
				if escaped != r.URL.Path && hasPrefix && hasSuffix && item != "" && !strings.Contains(item, "/") {
					original := r.URL
					r = r.WithContext(context.WithValue(r.Context(), signalRequestURLKey{}, original))
					normalized := *original
					normalized.Path, normalized.RawPath = signalsPath+"/_/revisions", ""
					r.URL = &normalized
				}
			}
			secured.ServeHTTP(w, r)
		})
	}
}

type deskSignalRevision struct {
	ConnectionID    string                `json:"connection_id"`
	Envelope        knowledge.SignalV1    `json:"envelope"`
	DeliveredBy     knowledge.DeliveredBy `json:"delivered_by"`
	Integrity       string                `json:"integrity"`
	Confidentiality string                `json:"confidentiality"`
	ContentSHA256   string                `json:"content_sha256"`
	ValidFrom       time.Time             `json:"valid_from"`
	RecordedAt      time.Time             `json:"recorded_at"`
	ValidTo         *time.Time            `json:"valid_to,omitempty"`
	SupersededAt    *time.Time            `json:"superseded_at,omitempty"`
	InvalidatedAt   *time.Time            `json:"invalidated_at,omitempty"`
	StaleInput      bool                  `json:"stale_input"`
}

func readSignals(a *App, w http.ResponseWriter, r *http.Request) {
	project := projectIDForIdentity(a)
	if a.db == nil || project == "" {
		writeSecurityError(w, r, http.StatusServiceUnavailable, "Signal v1 storage is unavailable.")
		return
	}
	item := r.PathValue("id")
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		writeSecurityError(w, r, http.StatusBadRequest, "Invalid query string.")
		return
	}
	if asserted, present := query["project_id"]; present && (len(asserted) != 1 || asserted[0] != project) {
		writeSecurityError(w, r, http.StatusForbidden, "Requested project does not match this Desk.")
		return
	}
	connection := query.Get("connection_id")
	if len(query["connection_id"]) > 1 || (item != "" &&
		(strings.TrimSpace(connection) == "" || strings.TrimSpace(item) == "" || strings.ContainsFunc(item, unicode.IsControl))) {
		writeSecurityError(w, r, http.StatusBadRequest, "Revision history requires a connection_id and a valid item identifier.")
		return
	}
	rows, err := listDeskSignalRevisions(r.Context(), a, project, connection, item)
	if err != nil {
		writeSecurityError(w, r, http.StatusInternalServerError, deskkit.InternalAPIErrorMessage)
		return
	}
	field := "signals"
	if item != "" {
		if len(rows) == 0 {
			writeSecurityError(w, r, http.StatusNotFound, "Signal item was not found.")
			return
		}
		field = "revisions"
	}
	deskkit.WriteJSON(w, http.StatusOK, map[string][]deskSignalRevision{field: rows})
}

func listDeskSignalRevisions(ctx context.Context, a *App, project, connection, item string) ([]deskSignalRevision, error) {
	rows, err := dbgen.New(a.db).ListDeskSignalRevisions(ctx, dbgen.ListDeskSignalRevisionsParams{
		Item:         item,
		ProjectID:    project,
		ConnectionID: connection,
	})
	if err != nil {
		return nil, err
	}
	revisions := make([]deskSignalRevision, 0, len(rows))
	for _, row := range rows {
		var env knowledge.SignalV1
		if err := json.Unmarshal(row.Envelope, &env); err != nil {
			return nil, err
		}
		revisions = append(revisions, deskSignalRevision{
			ConnectionID:    row.ConnectionID,
			Envelope:        env,
			DeliveredBy:     knowledge.DeliveredBy(row.DeliveredBy),
			Integrity:       row.Integrity,
			Confidentiality: row.Confidentiality,
			ContentSHA256:   row.ContentSha256,
			ValidFrom:       row.ValidFrom,
			RecordedAt:      row.RecordedAt,
			ValidTo:         row.ValidTo,
			SupersededAt:    row.SupersededAt,
			InvalidatedAt:   row.InvalidatedAt,
			StaleInput:      row.StaleInput,
		})
	}
	return revisions, nil
}
