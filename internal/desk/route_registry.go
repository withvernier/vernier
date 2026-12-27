package desk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"
	"unicode"

	"github.com/danielgtaylor/huma/v2"
	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/auth"
	"vernier/internal/desk/coord"
	"vernier/internal/desk/core/planning"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/knowledge"
	"vernier/internal/desk/observability"
	"vernier/internal/desk/orchestration/coordination"
	"vernier/internal/desk/orchestration/reports"
	"vernier/internal/desk/routes"
	"vernier/internal/desk/runtime"
	"vernier/internal/gitcheck"
)

type FeatureAPIMount = routes.FeatureAPIMount[*App]
type FeatureMuxMount = routes.FeatureMuxMount[*App]
type RouteACLRule = routes.RouteACLRule
type RouteRegistry = routes.RouteRegistry[*App]

func NewRouteRegistry() *RouteRegistry { return routes.NewRouteRegistry[*App]() }

const httpRegistryPath = "/api/graph/http"

// newDeskRouteRegistry assembles the complete Desk feature mounts and
// declarative deny-by-default ACL registry without package-global init() state.
func newDeskRouteRegistry() *RouteRegistry {
	reg := NewRouteRegistry()
	if err := routes.RegisterDefaultACL(reg); err != nil {
		panic(fmt.Sprintf("desk route registry: %v", err))
	}
	if _, matched := reg.Authorize(RoleOperator, http.MethodPost, "/api/rag/sync/docs"); !matched {
		reg.MustRegisterACL(RouteACLRule{
			Method:       http.MethodPost,
			Path:         "/api/rag/sync/docs",
			AllowedRoles: []PrincipalRole{RoleOperator},
			MinAccess:    routes.AccessAdmin,
		})
	}
	reg.MustRegisterMux("http-registry", func(mux *http.ServeMux, a *App) {
		mux.HandleFunc("GET "+httpRegistryPath, func(w http.ResponseWriter, r *http.Request) { handleHTTPRegistry(a, w, r) })
	})
	reg.MustRegisterMux("auth", func(mux *http.ServeMux, a *App) {
		auth.RegisterAuthMux(mux, credentials(a))
	})
	reg.MustRegisterAPI("run-snapshots", func(api huma.API, a *App) {
		runtime.RegisterSnapshotsAPI(api, snapshotServiceFor(a))
	})
	isRemote := func(ctx context.Context) bool {
		return routes.ServerPolicyFromContext(ctx).IsRemote()
	}
	diffBaseURL := func(runID int64) string {
		return fmt.Sprintf("/api/runs/%d/snapshots/diff", runID)
	}
	reg.MustRegisterAPI("live-stream", func(api huma.API, a *App) {
		coordination.RegisterLiveStreamAPI(api, a.coordination(), isRemote, diffBaseURL)
	})
	reg.MustRegisterMux("live-stream-sse", func(mux *http.ServeMux, a *App) {
		var stream coordination.EventStream
		if a != nil {
			stream = &a.stream
		}
		coordination.RegisterLiveStreamSSE(mux, a.coordination(), stream, []string{sseTopicOperator, sseTopicAgent}, isRemote, diffBaseURL)
	})
	registerCoreFeatureRoutes(reg)
	reg.MustRegisterAPI("config-effective", registerConfigAPI)
	reg.MustRegisterAPI("provenance", func(api huma.API, a *App) {
		deps := reports.ProvenanceDeps{IsTaskKey: planning.IsTask}
		if a != nil {
			deps.DB = a.db
		}
		reports.RegisterProvenanceAPI(api, deps)
	})
	registerMetricsFeatureRoutes(reg, isRemote)
	registerRetrievalFeatureRoutes(reg)
	return reg
}

func registerMetricsFeatureRoutes(reg *RouteRegistry, isRemote func(context.Context) bool) {
	reg.MustRegisterAPI("optimization-metrics", func(api huma.API, a *App) { reportsFor(a).RegisterMetrics(api) })
	reg.MustRegisterAPI("activity-timeline", func(api huma.API, a *App) {
		reports.RegisterActivityTimelineAPI(api, func() reports.ActivityTimelineSource {
			if a == nil {
				return reports.ActivityTimelineSource{}
			}
			br := branchesFor(a)
			src := reports.ActivityTimelineSource{
				DB:           a.db,
				TaskPrefix:   br.LoadActivePolicy().EffectiveTaskPrefix(), //nolint:contextcheck // branches.Service.LoadActivePolicy takes no context
				TargetBranch: strings.TrimSpace(br.ActiveBranch()),
			}
			if repo, ok := a.repos[a.project]; ok {
				src.RepoPath = repo.Path
				if src.TargetBranch == "" {
					src.TargetBranch = strings.TrimSpace(repo.Branch)
				}
			}
			return src
		})
	})
	reg.MustRegisterAPI("trace-import", func(api huma.API, a *App) {
		deps := reports.TraceImportDeps{IsRemote: isRemote}
		if a != nil {
			deps.DB = a.db
			deps.ProjectRepoPath = func() string { return branchesFor(a).ProjectRepoPath() }
			deps.ProjectID = func() string { return a.identity.ProjectID }
		}
		reports.RegisterTraceImportAPI(api, deps)
	})
	reg.MustRegisterMux("optimization-metrics-otel", func(mux *http.ServeMux, a *App) { mux.HandleFunc("GET /api/metrics/otel", reportsFor(a).ExportOTel) })
	reg.MustRegisterMux("agent-friction", func(mux *http.ServeMux, a *App) {
		deps := reports.FrictionMuxDeps{
			Metrics:     reportsFor(a).Metrics,
			ResolveTask: coordination.ResolveChiefTaskID,
		}
		if a != nil {
			deps.Publish = a.stream.Publish
		}
		reports.RegisterFrictionMux(mux, deps)
	})
}

type (
	ReviewProvenanceResponse = reports.ReviewProvenanceResponse
	projectedReviewRecord    = reports.ProjectedReviewRecord
	projectedGitSnapshot     = reports.ProjectedGitSnapshot
	projectedFactSheetHolder = reports.ProjectedFactSheetHolder
)

var (
	requireProvenancePrincipal     = reports.RequireProvenancePrincipal
	extractDiffFilesAndStoredHunks = reports.ExtractDiffFilesAndStoredHunks
	attachStoredHunks              = reports.AttachStoredHunks
)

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
	return observability.L4Codes{MissingCmd: l4CodeMissingCmd, CheckFailed: l4CodeCheckFailed, DirtyEval: l4CodeDirtyEval}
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

type (
	FrictionSubmitRequest       = observability.FrictionSubmitRequest
	AgentFrictionSubmitResponse = observability.AgentFrictionSubmitResponse
	AgentFrictionReportView     = observability.AgentFrictionReportView
	OperatorFrictionReportView  = observability.OperatorFrictionReportView
)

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
		Item: item, ProjectID: project, ConnectionID: connection,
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
			ConnectionID: row.ConnectionID, Envelope: env, DeliveredBy: knowledge.DeliveredBy(row.DeliveredBy),
			Integrity: row.Integrity, Confidentiality: row.Confidentiality, ContentSHA256: row.ContentSha256,
			ValidFrom: row.ValidFrom, RecordedAt: row.RecordedAt, ValidTo: row.ValidTo,
			SupersededAt: row.SupersededAt, InvalidatedAt: row.InvalidatedAt, StaleInput: row.StaleInput,
		})
	}
	return revisions, nil
}

func handleHTTPRegistry(a *App, w http.ResponseWriter, r *http.Request) {
	routes.ServeCatalog(w, r, a.repos[a.project].Path)
}

const longRunningWriteTimeout = 6 * time.Minute

func isLongRunningWriteRoute(method, path string) bool {
	return routes.IsLongRunningWriteRoute(method, path) ||
		(method == http.MethodPost && routes.StripProjectAPIPrefix(path) == "/api/rag/sync/docs")
}

func operationResponseTimeout(a *App, path string) time.Duration {
	normalized := routes.StripProjectAPIPrefix(path)
	switch normalized {
	case "/api/coordinator/chief/wake":
		return max(longRunningWriteTimeout, coord.ChiefRecoveryBudget(a.coordination().CoordinatorEngine().ExecutionConfig()))
	case "/api/coordinator/journal/digest":
		return max(longRunningWriteTimeout, a.coordination().CoordinatorEngine().ExecutionConfig().ChiefExecutionTimeout()+15*time.Second)
	case "/api/coordinator/intake", "/api/coordinator/intake/enqueue":
		return synchronousIntakeJobBudget(a.coordination().CoordinatorEngine().ExecutionConfig().IntakeExecutionTimeout()) + 15*time.Second
	case "/api/git/merge", "/api/git/merge-batch":
		return mergeResponseTimeout(a)
	case "/api/rag/reindex", "/api/rag/sync/docs":
		return 10 * time.Minute
	default:
		if routes.IsCoordinatorRunnerDryRunRoute(normalized) {
			return 2 * time.Minute
		}
		return longRunningWriteTimeout
	}
}

func mergeResponseTimeout(a *App) time.Duration {
	return max(longRunningWriteTimeout, a.mergeService().MergeOperationBudget()+15*time.Second)
}

func writeDeadlineMiddleware(a *App, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r = r.WithContext(routes.WithWriteDeadlineExtender(r.Context(), func(d time.Duration) error {
			return http.NewResponseController(w).SetWriteDeadline(time.Now().Add(d))
		}))
		if isLongRunningWriteRoute(r.Method, r.URL.Path) {
			var deadline time.Time
			if timeout := operationResponseTimeout(a, r.URL.Path); timeout > 0 {
				deadline = time.Now().Add(timeout)
			}
			_ = http.NewResponseController(w).SetWriteDeadline(deadline)
		}
		next.ServeHTTP(w, r)
	})
}

// Keep the Desk API source-compatible for callers that import these types.
type PrincipalRole = deskkit.PrincipalRole

// Principal keeps Desk principal helpers compatible with callers in package desk.
type Principal deskkit.Principal

func (p Principal) IsOperator() bool       { return deskkit.Principal(p).IsOperator() }
func (p Principal) IsAgent() bool          { return deskkit.Principal(p).IsAgent() }
func (p Principal) IsConnector() bool      { return deskkit.Principal(p).IsConnector() }
func (p Principal) CanAdmin() bool         { return deskkit.Principal(p).CanAdmin() }
func (p Principal) CanReviewOrMerge() bool { return deskkit.Principal(p).CanReviewOrMerge() }
func (p Principal) CommandActor() string   { return deskkit.Principal(p).CommandActor() }

const (
	RoleOperator  = deskkit.RoleOperator
	RoleAgent     = deskkit.RoleAgent
	RoleConnector = deskkit.RoleConnector
	RoleUnknown   = deskkit.RoleUnknown
)

func principalFromContext(ctx context.Context) Principal {
	return Principal(deskkit.PrincipalFromContext(ctx))
}

type ServerMode = auth.ServerMode
type ServerConfig = auth.ServerConfig

const (
	ModeLocal  = auth.ModeLocal
	ModeRemote = auth.ModeRemote
)

func ParseServerMode(raw string) (ServerMode, error) { return auth.ParseServerMode(raw) }
func ParseTrustedProxies(raw string) ([]netip.Prefix, error) {
	return auth.ParseTrustedProxies(raw)
}
func NormalizePublicURL(raw string) (string, string, error) { return auth.NormalizePublicURL(raw) }
func ParseCSVList(raw string) []string                      { return auth.ParseCSVList(raw) }
func ConfigureServer(a *App, cfg ServerConfig)              { credentials(a).SetServerConfig(cfg) }
func ConfigureOAuth(a *App, cfg auth.OAuthConfig)           { credentials(a).SetOAuthConfig(cfg) }
func AgentToken(a *App) string                              { return credentials(a).AgentToken() }

const operatorSessionCookieName = auth.OperatorSessionCookieName

func projectIDForIdentity(a *App) string {
	if a == nil {
		return ""
	}
	if a.identity.ProjectID != "" {
		return a.identity.ProjectID
	}
	return a.project
}

func credentials(a *App) *auth.Credentials {
	a.auth.EnsureAuth(a.authRoot)
	if a.db != nil && a.auth.IdentityStore() == nil {
		a.auth.SetIdentityStore(auth.NewIdentityStore(a.db, func() string {
			return projectIDForIdentity(a)
		}))
	}
	return &a.auth
}
func (a *App) OperatorToken() string  { return credentials(a).OperatorToken() }
func (a *App) ConnectorToken() string { return credentials(a).ConnectorToken() }
func (a *App) ResolvePrincipal(r *http.Request, host string) Principal {
	return Principal(credentials(a).ResolvePrincipal(r, host))
}

func snapshotServiceFor(a *App) *runtime.SnapshotService {
	if a == nil {
		return &runtime.SnapshotService{}
	}
	return &runtime.SnapshotService{
		DB: a.db,
		RepoLookup: func(repoKey, targetBranch string) (gitcheck.Repository, bool) {
			return branchesFor(a).RepoForBranch(repoKey, targetBranch)
		},
	}
}

// PruneLiveSnapshotRefs deterministically removes orphaned refs/vernier/live/<run_id>
// refs for runs that are no longer active, without touching refs/vernier/runs/*.
func PruneLiveSnapshotRefs(ctx context.Context, a *App) ([]int64, error) {
	if a == nil || a.project == "" || a.db == nil {
		return nil, nil
	}
	repo, ok := branchesFor(a).PrimaryRepo()
	if !ok || strings.TrimSpace(repo.Path) == "" {
		return nil, nil
	}
	activeIDs, err := dbgen.New(a.db).RunSnapshotListActiveRunIDsByRepo(ctx, a.project)
	if err != nil {
		return nil, err
	}
	activeSet := make(map[int64]bool, len(activeIDs))
	for _, id := range activeIDs {
		activeSet[id] = true
	}
	return gitcheck.NewGitSnapshotBackend().PruneLiveSnapshotRefs(ctx, repo.Path, activeSet)
}

// RunWorktreeGC prunes stale managed worktrees for the active repository while
// protecting every worktree root currently referenced by an active work_run.
func RunWorktreeGC(ctx context.Context, a *App, olderThan time.Duration) (gitcheck.StaleWorktreeGCReport, error) {
	if a == nil || a.project == "" {
		return gitcheck.StaleWorktreeGCReport{}, nil
	}
	repo, ok := branchesFor(a).PrimaryRepo()
	if !ok || strings.TrimSpace(repo.Path) == "" {
		return gitcheck.StaleWorktreeGCReport{}, nil
	}
	protected := map[string]bool{repo.Path: true}
	if a.db != nil {
		q := dbgen.New(a.db)
		activeRuns, err := q.DayListActiveRuns(ctx)
		if err != nil {
			return gitcheck.StaleWorktreeGCReport{}, err
		}
		for _, run := range activeRuns {
			meta, mErr := q.CoordinatorJournalGetWorkRunExitMeta(ctx, run.ID)
			if errors.Is(mErr, pgx.ErrNoRows) {
				continue
			}
			if mErr != nil {
				return gitcheck.StaleWorktreeGCReport{}, mErr
			}
			if trimmed := strings.TrimSpace(meta.WorktreePath); trimmed != "" {
				protected[trimmed] = true
			}
		}
		_, _ = PruneLiveSnapshotRefs(ctx, a)
	}
	targetBranch := strings.TrimSpace(branchesFor(a).ActiveBranch())
	if targetBranch == "" {
		targetBranch = repo.Branch
	}
	return gitcheck.PruneStaleWorktrees(ctx, repo.Path, gitcheck.StaleWorktreeGCOptions{
		TargetBranch:        targetBranch,
		OlderThan:           olderThan,
		MergedOlderThan:     gitcheck.DefaultMergedWorktreeMaxAge,
		ProtectedRoots:      protected,
		ForceDirtyMerged:    true,
		PruneMergedBranches: true,
	})
}
