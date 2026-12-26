package desk

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/auth"
	"vernier/internal/desk/coord"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/orchestration/coordination"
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
	reg.MustRegisterAPI("provenance", registerProvenanceAPI)
	registerMetricsFeatureRoutes(reg)
	registerRetrievalFeatureRoutes(reg)
	return reg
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
