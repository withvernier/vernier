package desk

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/core/planning"
	"vernier/internal/desk/core/revision"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/events"
	"vernier/internal/desk/knowledge"
	"vernier/internal/desk/orchestration/branches"
	"vernier/internal/desk/orchestration/coordination"
	"vernier/internal/desk/pgops"
	"vernier/internal/desk/plugindesk"
	"vernier/internal/desk/routes"
	"vernier/internal/desk/runtime"
	"vernier/internal/desk/transaction"
	"vernier/internal/desk/workspace"
	"vernier/internal/runtimeconfig"
)

//go:embed ui
var assets embed.FS

func embeddedUIFS(fsys fs.FS) (fs.FS, bool) { return runtime.EmbeddedUIFS(fsys) }

func serveUIHandler(ui fs.FS) http.Handler { return runtime.ServeUIHandler(ui) }

// The version identifies the complete UI served by this process.
var uiVersion = runtime.ComputeUIVersion(assets, "ui")

func resolvePreLockTaskIDs(a *App, ctx context.Context, c Command) []string {
	q := dbgen.New(a.db)
	tc := runtime.NewPreLockTaskCollector(ctx, q, planning.IsTask)
	if task := strings.TrimSpace(c.Task); deskkit.IsUUID(task) {
		tc.Add(task)
	}
	switch c.Action {
	case "approve", "return":
		if c.ID > 0 {
			if id, err := q.SubmitGetInboxTaskID(ctx, c.ID); err == nil {
				tc.Add(id)
			}
		}
	case "return_merge":
		tc.AddRef(c.Task)
		if c.ID > 0 {
			if rows, err := q.RecheckListApprovedReviewRequests(ctx, []int64{c.ID}); err == nil {
				for _, row := range rows {
					tc.Add(row.TaskID)
				}
			}
		}
		if tc.Len() == 0 && strings.TrimSpace(c.SHA) != "" {
			tc.AddAll(a.mergeService().ResolveReturnMergeSHATaskIDs(ctx, q, c.Repo, c.SHA))
		}
	case "answer":
		if c.ID > 0 {
			if id, err := q.GetMessageTaskID(ctx, c.ID); err == nil {
				tc.Add(id)
			}
		}
	case "close_task":
		tc.AddRef(c.Task)
	case "hold_enter", "hold_release":
		tc.AddRef(c.Task)
		if tc.Len() == 0 && c.Run > 0 {
			if row, err := q.RunGetActiveParentForWave(ctx, c.Run); err == nil {
				tc.Add(row.TaskID)
			}
		}
	case "decide":
		tc.AddAll(a.transactions().ResolveBatchDecisionTaskIDs(ctx, c.Decisions))
	case "request_sync":
		tc.AddRef(c.Task)
		tc.AddRefs(c.Tasks)
		for _, item := range c.SyncItems {
			tc.AddRefs(item.Tasks)
		}
	case "receive":
		if c.ID > 0 {
			if parent, err := q.SubmitGetReplyParent(ctx, c.ID); err == nil {
				tc.Add(parent.TaskID)
			}
		} else if tc.Len() == 0 && !transaction.DiscoveredFromLine.MatchString(c.Body) {
			tc.AddByNumber(singleTicketNumberFromMessage(c.Title, c.Body))
		}
	}
	return tc.SortedIDs()
}

func singleTicketNumberFromMessage(title, body string) int {
	text := body
	if start := transaction.QuoteStart.FindStringIndex(text); start != nil {
		text = text[:start[0]]
	}
	found := transaction.Ticket.FindAllStringSubmatch(title+" "+text, -1)
	if len(found) == 0 {
		return 0
	}
	num, _ := strconv.Atoi(found[0][1])
	for _, f := range found {
		if f[1] != found[0][1] {
			return 0
		}
	}
	return num
}

func preflightActionWithRevFloor(a *App, ctx context.Context, c Command) (*transaction.ActionPreflight, error) {
	pf, err := a.transactions().PreflightAction(ctx, c)
	if err == nil || !errors.Is(err, stale) || c.Rev < 1 {
		return pf, err
	}
	q := dbgen.New(a.db)
	if err := revision.CheckSnapshot(ctx, q, c); err != nil {
		return nil, err
	}
	switch c.Action {
	case "start":
		return a.transactions().PreflightStart(ctx, q, c)
	case "submit":
		return a.transactions().PreflightSubmit(ctx, q, c)
	default:
		return nil, nil
	}
}

const (
	defaultApplyChangeTimeout = 12 * time.Second
	submitApplyChangeTimeout  = 45 * time.Second
)

func applyChangeTimeout(action string) time.Duration {
	if action == "submit" {
		return submitApplyChangeTimeout
	}
	return defaultApplyChangeTimeout
}

func applyChange(a *App, ctx context.Context, c Command) (transaction.Result, error) {
	timeout := applyChangeTimeout(c.Action)
	if c.Action == "submit" {
		_ = routes.ExtendWriteDeadline(ctx, timeout+5*time.Second)
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if c.Action == "return_merge" {
		unlock, err := a.mergeService().GuardMergeReturn(ctx)
		if err != nil {
			return transaction.Result{}, err
		}
		defer unlock()
	}
	perTask := revision.PerTask(c)
	var preflight *transaction.ActionPreflight
	if perTask && (c.Action == "start" || c.Action == "submit") {
		var err error
		preflight, err = preflightActionWithRevFloor(a, ctx, c)
		if err != nil {
			return transaction.Result{}, err
		}
		ctx = transaction.WithActionPreflight(ctx, preflight)
	}
	var preLockTasks []string
	if !perTask {
		preLockTasks = resolvePreLockTaskIDs(a, ctx, c)
	}
	ctx, postCommit := transaction.WithPostCommitHooks(ctx)
	var result transaction.Result
	var event *NotifyEvent
	var nextRev int64
	err := pgx.BeginFunc(ctx, a.db, func(tx pgx.Tx) error {
		postCommit.Reset()
		repo := a.project
		if repo == "" && preflight != nil {
			repo = preflight.Repository()
		}
		locked, err := revision.Acquire(ctx, tx, c, preLockTasks, repo)
		if err != nil {
			return err
		}
		var changedTasks []string
		result.Task, err = (a.transactions().NewWork(ctx, tx)).Apply(c, &result, &changedTasks)
		if err != nil {
			return err
		}
		nextRev, err = locked.Advance(ctx, result.Task, changedTasks)
		if err != nil {
			return err
		}
		if a.notifier != nil || hasActiveTelegramBridge(a) {
			event = buildNotifyEvent(ctx, tx, c, result, nextRev)
		}
		return nil
	})
	if err != nil {
		return result, err
	}
	postCommit.Run(ctx)
	publishChangeResult(ctx, a, c, &result, nextRev, event)
	return result, nil
}

func publishChangeResult(ctx context.Context, a *App, c Command, result *transaction.Result, nextRev int64, event *NotifyEvent) {
	result.Rev = nextRev
	kind := eventKindForAction(c.Action)
	a.stream.Publish(StreamEvent{Rev: nextRev, Kind: kind, Task: result.Task, Letter: result.Letter, Request: result.Request, Private: result.Private})
	publishHoldLeaseEvent(a, c, *result, nextRev)
	if result.Delivery == "pending" {
		result.Delivery = deliveryFor(a).PublishComment(ctx, result.Request)
	}
	if event != nil && a.notifier != nil {
		a.notifier.Notify(*event)
	}
	notifyTelegramBridge(a, event)
	if (c.Action == "approve" || c.Action == "decide_batch") && a.db != nil && len(a.repos) > 0 && ctx.Err() == nil && !runtimeconfig.BoolValue(effectiveDeskGitConfig().AutoFetch, false) {
		obsCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		if err := a.mergeService().ObserveGit(obsCtx); err != nil && ctx.Err() == nil {
			pgops.LogNonFatalErrf(err, "observe git (action=%s rev=%d task=%s request=%d)", c.Action, nextRev, result.Task, result.Request)
		}
	}
}

func effectiveDeskGitConfig() runtimeconfig.Git {
	if snap := runtimeconfig.CurrentSnapshot(); snap != nil {
		return snap.Config.Git
	}
	if snap, err := runtimeconfig.LoadSnapshot(runtimeconfig.LoadOptions{}); err == nil && snap != nil {
		return snap.Config.Git
	}
	return runtimeconfig.Git{}
}

func hasActiveTelegramBridge(a *App) bool {
	rt := currentPlugins(a)
	return rt != nil && rt.TelegramBridge() != nil
}

func notifyTelegramBridge(a *App, event *NotifyEvent) {
	if event == nil || event.Private {
		return
	}
	rt := currentPlugins(a)
	if rt == nil || rt.TelegramBridge() == nil {
		return
	}
	rt.NotifyDeskEvent(plugindesk.DeskNotifyPayload{
		Level:       event.Level,
		Action:      event.Action,
		TaskKey:     event.TaskKey,
		Title:       event.Title,
		Body:        event.Body,
		Options:     event.Options,
		Recommended: event.Recommended,
		ReviewID:    event.ReviewID,
		QuestionID:  event.QuestionID,
		LetterID:    event.LetterID,
		Rev:         event.Rev,
		Private:     event.Private,
	})
}

func publishHoldLeaseEvent(a *App, c Command, result transaction.Result, nextRev int64) {
	if a == nil || result.Run <= 0 {
		return
	}
	reason := ""
	if c.Action == "hold_enter" {
		reason = runtime.LeaseInvalidationReasonHoldActive
	} else if c.Action == "hold_release" {
		reason = runtime.LeaseInvalidationReasonHoldReleased
	} else {
		return
	}
	task := strings.TrimSpace(result.Task)
	if upper := strings.ToUpper(strings.TrimSpace(c.Task)); planning.IsTask(upper) {
		task = upper
	}
	runtime.PublishPolicyLeaseInvalidation(&a.stream, nextRev, task, result.Part, result.Run, result.LeaseFingerprint, reason)
}

func (a *App) Handler(host string) http.Handler {
	credentials(a)
	reg := newDeskRouteRegistry()
	reg.MustRegisterAPI("actionability", registerActionabilityAPI)
	reg.MustRegisterMux("signals", registerSignalsMux)
	reg.MustRegisterMux("shared-context", registerSharedContextMux)
	reg.MustRegisterMux("plugins", mountPluginsMux)
	r := chi.NewRouter()
	r.Use(securityMiddleware(a, host, reg))
	r.Use(a.coordination().OperatorLocaleMiddleware)
	r.Use(func(next http.Handler) http.Handler { return serverPolicyContextMiddleware(a, next) })
	r.Use(func(next http.Handler) http.Handler { return writeDeadlineMiddleware(a, next) })
	featureMux := http.NewServeMux()
	r.Use(routes.DispatchMiddleware(featureMux))

	// Register all typed JSON endpoints and /api/openapi.json via Huma v2 on Chi.
	api := registerAPI(a, r, host)
	registerProjectRoutes(a, api, host)
	reg.ApplyRoutes(api, featureMux, a)

	// Non-JSON routes remain directly on Chi without Huma JSON wrapping.
	r.Get("/metrics", reportsFor(a).Metrics.HandlePrometheus)
	r.Get("/files/{id}/{name}", reviewArtifacts(a).PDF)
	r.Get("/api/events", func(w http.ResponseWriter, r *http.Request) { handleEvents(a, w, r) })
	r.Get("/api/coordinator/chief/stream", a.coordination().HandleCoordinatorChiefStream)
	r.Post("/api/rag/models/pull", handleRAGPullModel(a))
	mcpH := mcpHandler(a)
	r.Method(http.MethodPost, "/mcp", mcpH)
	r.Method(http.MethodGet, "/mcp", mcpH)
	r.Method(http.MethodDelete, "/mcp", mcpH)

	var ui fs.FS
	if dir := strings.TrimSpace(a.uiDir); dir != "" {
		ui = os.DirFS(dir)
	} else if sub, ok := embeddedUIFS(assets); ok {
		ui = sub
	}
	uiHandler := serveUIHandler(ui)
	r.Get("/*", func(w http.ResponseWriter, req *http.Request) {
		if (req.URL.Path == "/" || req.URL.Path == "/index.html") && !credentials(a).IsRemote() {
			credentials(a).IssueOperatorSessionCookie(w, req, host)
		}
		uiHandler.ServeHTTP(w, req)
	})

	return branchesFor(a).WithProjectIdentityHeader(branchesFor(a).ProjectRoutes(r))
}

func serverPolicyContextMiddleware(a *App, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cfg := credentials(a).ServerConfig()
		ctx := r.Context()
		extendDeadline := func(d time.Duration) error {
			return http.NewResponseController(w).SetWriteDeadline(time.Now().Add(d))
		}
		if cfg.IsRemote() {
			repoRoot := ""
			if repo, ok := branchesFor(a).PrimaryRepo(); ok {
				repoRoot = repo.Path
			}
			ctx = knowledge.WithRAGPathPolicy(ctx, knowledge.RAGPathPolicy{
				Remote:       true,
				RepoRoot:     repoRoot,
				AllowedRoots: cfg.RAGAllowedRoots,
			})
			ctx = workspace.WithRemoteMode(ctx, true)
			ctx = branches.WithRemoteMode(ctx, true)
			ctx = runtime.WithRunnerRemotePolicy(ctx, runtime.RunnerRemotePolicy{
				Remote:          true,
				AllowedBinaries: cfg.RunnerAllowedBinaries,
			})
		}
		ctx = coordination.WithRunnerRemotePolicy(ctx, coordination.RunnerRemotePolicy{
			Remote:              cfg.IsRemote(),
			AllowedBinaries:     cfg.RunnerAllowedBinaries,
			ExtendWriteDeadline: extendDeadline,
		})
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func securityMiddleware(a *App, host string, reg *RouteRegistry) func(http.Handler) http.Handler {
	creds := credentials(a)
	cfg := creds.ServerConfig()
	projectPrefix := ""
	if pid := strings.TrimSpace(a.identity.ProjectID); pid != "" {
		projectPrefix = "/p/" + pid
	}
	policy := &routes.ServerPolicy{
		Mode:                  string(cfg.NormalizedMode()),
		PublicOrigin:          cfg.PublicOrigin,
		ProjectPrefix:         projectPrefix,
		RAGAllowedRoots:       cfg.RAGAllowedRoots,
		RunnerAllowedBinaries: cfg.RunnerAllowedBinaries,
		MCPAllowedOrigins:     cfg.MCPAllowedOrigins,
		AuthProviders:         creds.OAuthProviderNames(),
	}
	return signalRevisionACLPath(routes.SecurityMiddleware(routes.SecurityOptions{
		Host:           host,
		Mode:           string(cfg.NormalizedMode()),
		PublicOrigin:   cfg.PublicOrigin,
		TrustedProxies: cfg.TrustedProxies,
		ServerPolicy:   policy,
		UIVersion:      uiVersion,
		ResolvePrincipal: func(r *http.Request, h string) deskkit.Principal {
			if p, ok := resolveSignalPrincipal(a, r); ok {
				return p
			}
			return deskkit.Principal(a.ResolvePrincipal(r, h))
		},
		AllowMCP:           true,
		MCPMaxBodyBytes:    mcpMaxBodyBytes,
		MCPProtocolVersion: mcpProtocolVersion,
		StreamGetMatch: func(path string) bool {
			return path == "/api/events" || path == "/api/coordinator/chief/stream" || isReviewArtifactContentPath(path)
		},
		RequireMergeSameOrigin: func(r *http.Request) bool {
			return (r.URL.Path == "/api/git/merge" || r.URL.Path == "/api/git/merge-batch") &&
				r.Method == http.MethodPost && a.project != ""
		},
		BodyLimit: apiBodyLimitForRequest,
		OverridePrincipal: func(r *http.Request, h string, p deskkit.Principal) deskkit.Principal {
			return deskkit.Principal(resolveReviewArtifactImgPrincipal(a, r, h, Principal(p)))
		},
		CanAccess: func(p deskkit.Principal, method, path string) bool {
			return reg.CanAccessPrincipal(p, method, path, cfg.IsRemote())
		},
		CheckFilesACL: true,
	}))
}

func writeSecurityError(w http.ResponseWriter, r *http.Request, status int, detail string) {
	deskkit.WriteSecurityError(w, r, status, detail)
}

// readGitStatus only reads branch tips. The watcher records confirmed inclusion.
func readGitStatus(a *App, ctx context.Context, sha string) (gitStatusResponse, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	repo := a.repos[a.project]
	branches, err := dbgen.New(a.db).OpsListPendingGitBranchesBySHA(ctx, dbgen.OpsListPendingGitBranchesBySHAParams{
		Repo:    repo.Key,
		Branch:  repo.Branch,
		Commits: json.RawMessage(sha),
	})
	if err != nil {
		return gitStatusResponse{}, err
	}
	head, _ := repo.Head(ctx, repo.Branch)
	tips := map[string]string{}
	for _, branch := range branches {
		tips[branch], _ = repo.Head(ctx, branch)
	}
	return gitStatusResponse{Target: head, Branches: tips}, nil
}

// ShutdownEvents terminates active SSE subscriptions and Desk runner processes
// so HTTP server shutdown and App.Close return cleanly without orphaned children.
func (a *App) ShutdownEvents(ctx context.Context) error {
	runners(a).Shutdown(ctx)
	return a.stream.Shutdown(ctx)
}

func handleEvents(a *App, w http.ResponseWriter, r *http.Request) {
	topic, ok := runtime.ResolveSSETopic(deskkit.Principal(principalFromContext(r.Context())), sseTopicOperator, sseTopicAgent)
	if !ok {
		writeSecurityError(w, r, http.StatusForbidden, "Недостаточно прав для подключения к потоку событий.")
		return
	}
	broker := a.stream.Ensure()
	if a.db != nil {
		qCtx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		rev, err := dbgen.New(a.db).GetDeskRev(qCtx)
		cancel()
		if err != nil {
			writeSecurityError(w, r, http.StatusInternalServerError, internalAPIErrorMessage)
			return
		}
		broker.ObserveRev(rev)
	}
	broker.ServeTopic(w, r, topic)
}

func eventKindForAction(action string) string {
	switch action {
	case "critical":
		return "critical"
	case "receive", "ask", "note", "request_sync":
		return "mail"
	case "approve", "decide":
		return "decision"
	case "verify":
		return "git"
	default:
		return "revision"
	}
}

type StreamEvent = events.StreamEvent

const sseTopicOperator = events.SseTopicOperator
const sseTopicAgent = events.SseTopicAgent
