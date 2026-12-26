package desk

import (
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path"
	"slices"
	"sort"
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
	"vernier/internal/desk/routes"
	"vernier/internal/desk/runtime"
	"vernier/internal/desk/transaction"
	"vernier/internal/desk/workspace"
)

//go:embed ui
var assets embed.FS

const missingUIHTML = `<!doctype html>
<html lang="ru">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>Vernier</title>
<style>body{font-family:system-ui,-apple-system,sans-serif;max-width:40rem;margin:4rem auto;padding:0 1.5rem;line-height:1.5;color:#1f2328}code{background:#f3f4f6;padding:.15rem .35rem;border-radius:4px}</style>
</head>
<body>
<h1>Vernier Desk UI не собран</h1>
<p>Встроенный бандл <code>internal/desk/ui/dist</code> отсутствует в этом бинарнике.</p>
<p>Соберите UI и перезапустите сервер командой <code>make web-build &amp;&amp; make build</code> или передайте <code>-ui-dir internal/desk/ui/dist</code>.</p>
</body>
</html>
`

func embeddedUIFS(fsys fs.FS) (fs.FS, bool) {
	if _, err := fs.Stat(fsys, "ui/dist/index.html"); err != nil {
		return nil, false
	}
	sub, err := fs.Sub(fsys, "ui/dist")
	if err != nil {
		return nil, false
	}
	return sub, true
}

func serveUIHandler(ui fs.FS) http.Handler {
	if ui != nil {
		fileServer := http.FileServer(http.FS(ui))
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			clean := path.Clean("/" + req.URL.Path)
			rel := strings.TrimPrefix(clean, "/")
			if info, err := fs.Stat(ui, rel); rel == "" || rel == "index.html" || (err == nil && !info.IsDir()) {
				fileServer.ServeHTTP(w, req)
				return
			}
			isBlocked := clean == "/api" || clean == "/files" || clean == "/assets" ||
				strings.HasPrefix(clean, "/api/") || strings.HasPrefix(clean, "/files/") || strings.HasPrefix(clean, "/assets/")
			if req.Method == http.MethodGet && !isBlocked && path.Ext(clean) == "" && strings.Contains(req.Header.Get("Accept"), "text/html") {
				if data, err := fs.ReadFile(ui, "index.html"); err == nil {
					w.Header().Set("Content-Type", "text/html; charset=utf-8")
					w.WriteHeader(http.StatusOK)
					_, _ = w.Write(data)
					return
				}
			}
			http.NotFound(w, req)
		})
	}
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path == "/" || req.URL.Path == "/index.html" {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(missingUIHTML))
			return
		}
		http.NotFound(w, req)
	})
}

// The version identifies the complete UI served by this process.
var uiVersion = func() string {
	var paths []string
	_ = fs.WalkDir(assets, "ui", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		paths = append(paths, path)
		return nil
	})
	sort.Strings(paths)
	h := sha256.New()
	for _, name := range paths {
		data, err := assets.ReadFile(name)
		if err != nil {
			panic(err)
		}
		h.Write([]byte(name))
		h.Write([]byte{0})
		sum := sha256.Sum256(data)
		h.Write(sum[:])
	}
	return hex.EncodeToString(h.Sum(nil)[:12])
}()

type preLockTaskCollector struct {
	ctx  context.Context
	q    *dbgen.Queries
	seen map[string]struct{}
	ids  []string
}

func (tc *preLockTaskCollector) add(id string) {
	id = strings.TrimSpace(id)
	if !deskkit.IsUUID(id) {
		return
	}
	if _, dup := tc.seen[id]; dup {
		return
	}
	tc.seen[id] = struct{}{}
	tc.ids = append(tc.ids, id)
}

func (tc *preLockTaskCollector) addByNumber(num int) {
	if num <= 0 {
		return
	}
	n32 := int32(num)
	if id, err := tc.q.SubmitGetTaskIDByNumber(tc.ctx, &n32); err == nil {
		tc.add(id)
	}
}

func (tc *preLockTaskCollector) addRef(ref string) {
	ref = strings.TrimSpace(ref)
	if deskkit.IsUUID(ref) {
		tc.add(ref)
		return
	}
	upper := strings.ToUpper(ref)
	if !planning.IsTask(upper) {
		return
	}
	if _, numPart, ok := strings.Cut(upper, "-"); ok {
		if num, err := strconv.Atoi(numPart); err == nil {
			tc.addByNumber(num)
		}
	}
}

func resolvePreLockTaskIDs(a *App, ctx context.Context, c Command) []string {
	tc := &preLockTaskCollector{
		ctx:  ctx,
		q:    dbgen.New(a.db),
		seen: make(map[string]struct{}),
	}
	if task := strings.TrimSpace(c.Task); deskkit.IsUUID(task) {
		tc.add(task)
	}
	switch c.Action {
	case "approve", "return":
		if c.ID > 0 {
			if id, err := tc.q.SubmitGetInboxTaskID(ctx, c.ID); err == nil {
				tc.add(id)
			}
		}
	case "return_merge":
		resolveReturnMergePreLockTasks(a, tc, c)
	case "answer":
		if c.ID > 0 {
			if id, err := tc.q.GetMessageTaskID(ctx, c.ID); err == nil {
				tc.add(id)
			}
		}
	case "close_task":
		tc.addRef(c.Task)
	case "hold_enter", "hold_release":
		tc.addRef(c.Task)
		if len(tc.ids) == 0 && c.Run > 0 {
			if row, err := tc.q.RunGetActiveParentForWave(ctx, c.Run); err == nil {
				tc.add(row.TaskID)
			}
		}
	case "decide":
		for _, id := range a.transactions().ResolveBatchDecisionTaskIDs(ctx, c.Decisions) {
			tc.add(id)
		}
	case "request_sync":
		resolveRequestSyncPreLockTasks(tc, c)
	case "receive":
		resolveReceivePreLockTasks(tc, c)
	}
	slices.Sort(tc.ids)
	return tc.ids
}

func resolveReturnMergePreLockTasks(a *App, tc *preLockTaskCollector, c Command) {
	tc.addRef(c.Task)
	if c.ID > 0 {
		if rows, err := tc.q.RecheckListApprovedReviewRequests(tc.ctx, []int64{c.ID}); err == nil {
			for _, row := range rows {
				tc.add(row.TaskID)
			}
		}
	}
	if len(tc.ids) == 0 && strings.TrimSpace(c.SHA) != "" {
		for _, taskID := range a.mergeService().ResolveReturnMergeSHATaskIDs(tc.ctx, tc.q, c.Repo, c.SHA) {
			tc.add(taskID)
		}
	}
}

func resolveRequestSyncPreLockTasks(tc *preLockTaskCollector, c Command) {
	tc.addRef(c.Task)
	for _, ref := range c.Tasks {
		tc.addRef(ref)
	}
	for _, item := range c.SyncItems {
		for _, ref := range item.Tasks {
			tc.addRef(ref)
		}
	}
}

func resolveReceivePreLockTasks(tc *preLockTaskCollector, c Command) {
	if c.ID > 0 {
		if parent, err := tc.q.SubmitGetReplyParent(tc.ctx, c.ID); err == nil {
			tc.add(parent.TaskID)
		}
		return
	}
	if len(tc.ids) > 0 || transaction.DiscoveredFromLine.MatchString(c.Body) {
		return
	}
	tc.addByNumber(singleTicketNumberFromMessage(c.Title, c.Body))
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

func applyChange(a *App, ctx context.Context, c Command) (transaction.Result, error) {
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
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
	var result transaction.Result
	var event *NotifyEvent
	var nextRev int64
	err := pgx.BeginFunc(ctx, a.db, func(tx pgx.Tx) error {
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
		if a.notifier != nil {
			event = buildNotifyEvent(ctx, tx, c, result, nextRev)
		}
		return nil
	})
	if err != nil {
		return result, err
	}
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
	if (c.Action == "approve" || c.Action == "decide_batch") && a.db != nil && len(a.repos) > 0 && ctx.Err() == nil && os.Getenv("VRN_GIT_AUTO_FETCH") != "1" {
		obsCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		_ = a.mergeService().ObserveGit(obsCtx)
	}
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
	reg.MustRegisterMux("plugins", registerPluginsMux)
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
	p := principalFromContext(r.Context())
	topic := ""
	switch p.Role {
	case RoleOperator:
		if p.CanReviewOrMerge() {
			topic = sseTopicOperator
		} else {
			topic = sseTopicAgent
		}
	case RoleAgent:
		topic = sseTopicAgent
	default:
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
	case "receive", "ask", "critical", "note", "request_sync":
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
