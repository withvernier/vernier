package desk

import (
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"mime"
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
	"vernier/internal/desk/routes"
	"vernier/internal/desk/transaction"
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

func resolvePreLockTaskIDs(a *App, ctx context.Context, c Command) []string {
	seen := make(map[string]struct{})
	var ids []string
	add := func(id string) {
		id = strings.TrimSpace(id)
		if !deskkit.IsUUID(id) {
			return
		}
		if _, dup := seen[id]; dup {
			return
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	q := dbgen.New(a.db)
	addRef := func(ref string) {
		ref = strings.TrimSpace(ref)
		if deskkit.IsUUID(ref) {
			add(ref)
			return
		}
		upper := strings.ToUpper(ref)
		if planning.IsTask(upper) {
			if num, err := strconv.Atoi(strings.TrimPrefix(upper, "VRN-")); err == nil && num > 0 {
				n32 := int32(num)
				if id, err := q.SubmitGetTaskIDByNumber(ctx, &n32); err == nil {
					add(id)
				}
			}
		}
	}

	if task := strings.TrimSpace(c.Task); deskkit.IsUUID(task) {
		add(task)
	}
	switch c.Action {
	case "approve", "return":
		if c.ID > 0 {
			if id, err := q.SubmitGetInboxTaskID(ctx, c.ID); err == nil {
				add(id)
			}
		}
	case "return_merge":
		addRef(c.Task)
		if c.ID > 0 {
			if rows, err := q.RecheckListApprovedReviewRequests(ctx, []int64{c.ID}); err == nil {
				for _, row := range rows {
					add(row.TaskID)
				}
			}
		}
		if len(ids) == 0 && strings.TrimSpace(c.SHA) != "" {
			for _, taskID := range a.mergeService().ResolveReturnMergeSHATaskIDs(ctx, q, c.Repo, c.SHA) {
				add(taskID)
			}
		}
	case "answer":
		if c.ID > 0 {
			if id, err := q.GetMessageTaskID(ctx, c.ID); err == nil {
				add(id)
			}
		}
	case "close_task":
		addRef(c.Task)
	case "decide":
		for _, id := range a.transactions().ResolveBatchDecisionTaskIDs(ctx, c.Decisions) {
			add(id)
		}
	case "request_sync":
		addRef(c.Task)
		for _, ref := range c.Tasks {
			addRef(ref)
		}
		for _, item := range c.SyncItems {
			for _, ref := range item.Tasks {
				addRef(ref)
			}
		}
	case "receive":
		if c.ID > 0 {
			if parent, err := q.SubmitGetReplyParent(ctx, c.ID); err == nil {
				add(parent.TaskID)
			}
		} else if len(ids) == 0 && !transaction.DiscoveredFromLine.MatchString(c.Body) {
			text := c.Body
			if start := transaction.QuoteStart.FindStringIndex(text); start != nil {
				text = text[:start[0]]
			}
			if found := transaction.Ticket.FindAllStringSubmatch(c.Title+" "+text, -1); len(found) > 0 {
				num, _ := strconv.Atoi(found[0][1])
				for _, f := range found {
					if f[1] != found[0][1] {
						num = 0
					}
				}
				if num > 0 {
					n32 := int32(num)
					if id, err := q.SubmitGetTaskIDByNumber(ctx, &n32); err == nil {
						add(id)
					}
				}
			}
		}
	}
	slices.Sort(ids)
	return ids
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

func (a *App) change(ctx context.Context, c Command) (transaction.Result, error) {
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
	if err == nil {
		result.Rev = nextRev
		kind := eventKindForAction(c.Action)
		if c.Action == "return_merge" {
			kind = "decision"
		}
		a.stream.Publish(StreamEvent{Rev: nextRev, Kind: kind, Task: result.Task, Letter: result.Letter, Request: result.Request, Private: result.Private})
	}
	if err == nil && result.Delivery == "pending" {
		result.Delivery = deliveryFor(a).PublishComment(ctx, result.Request)
	}
	if err == nil && event != nil && a.notifier != nil {
		a.notifier.Notify(*event)
	}
	return result, err
}

func (a *App) Handler(host string) http.Handler {
	credentials(a)
	r := chi.NewRouter()
	r.Use(securityMiddleware(a, host))
	r.Use(func(next http.Handler) http.Handler { return writeDeadlineMiddleware(a, next) })
	featureMux := http.NewServeMux()
	r.Use(routes.DispatchMiddleware(featureMux))

	// Register all typed JSON endpoints and /api/openapi.json via Huma v2 on Chi.
	api := registerAPI(a, r, host)
	registerProjectRoutes(a, api, host)
	applyRegisteredFeatureRoutes(api, featureMux, a)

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
		if req.URL.Path == "/" || req.URL.Path == "/index.html" {
			credentials(a).IssueOperatorSessionCookie(w, req, host)
		}
		uiHandler.ServeHTTP(w, req)
	})

	return branchesFor(a).WithProjectIdentityHeader(branchesFor(a).ProjectRoutes(r))
}

func securityMiddleware(a *App, host string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'; connect-src 'self'")
			w.Header().Set("X-Content-Type-Options", "nosniff")
			w.Header().Set("Referrer-Policy", "no-referrer")

			if r.Host != host || (strings.HasPrefix(r.URL.Path, "/api/") && r.Header.Get("Sec-Fetch-Site") == "cross-site") {
				writeSecurityError(w, r, http.StatusForbidden, "Откройте приложение по локальному адресу")
				return
			}
			if strings.HasPrefix(r.URL.Path, "/api/") {
				w.Header().Set("X-VRN-UI-Version", uiVersion)
			}
			if r.URL.Path == "/mcp" {
				if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
					http.Error(w, "Межсайтовые запросы к /mcp запрещены", http.StatusForbidden)
					return
				}
				if orig := r.Header.Get("Origin"); orig != "" && orig != "http://"+host {
					http.Error(w, "Недоступный источник для /mcp", http.StatusForbidden)
					return
				}
				if r.ContentLength > mcpMaxBodyBytes {
					http.Error(w, "Тело MCP-запроса превышает 128 КиБ", http.StatusRequestEntityTooLarge)
					return
				}
				w.Header().Set("MCP-Protocol-Version", mcpProtocolVersion)
				r.Body = http.MaxBytesReader(w, r.Body, mcpMaxBodyBytes)
				p := a.ResolvePrincipal(r, host)
				next.ServeHTTP(w, r.WithContext(withPrincipal(r.Context(), p)))
				return
			}

			hasBearer := strings.HasPrefix(strings.ToLower(strings.TrimSpace(r.Header.Get("Authorization"))), "bearer ")
			if (r.URL.Path == "/api/events" || r.URL.Path == "/api/coordinator/chief/stream" || isReviewArtifactContentPath(r.URL.Path)) && r.Method == http.MethodGet {
				site := r.Header.Get("Sec-Fetch-Site")
				if site == "cross-site" || site == "same-site" {
					writeSecurityError(w, r, http.StatusForbidden, "Недоступный источник")
					return
				}
				if orig := r.Header.Get("Origin"); orig != "" && orig != "http://"+host {
					writeSecurityError(w, r, http.StatusForbidden, "Недоступный источник")
					return
				}
				if !hasBearer && r.Header.Get("X-VRN-Desk") != "1" && site != "same-origin" {
					writeSecurityError(w, r, http.StatusForbidden, "Недоступный источник")
					return
				}
			} else if strings.HasPrefix(r.URL.Path, "/api/") {
				if hasBearer {
					if orig := r.Header.Get("Origin"); orig != "" && orig != "http://"+host {
						writeSecurityError(w, r, http.StatusForbidden, "Недоступный источник")
						return
					}
				} else {
					if r.Header.Get("X-VRN-Desk") != "1" || (r.Method == http.MethodPost && r.Header.Get("Origin") != "http://"+host) {
						writeSecurityError(w, r, http.StatusForbidden, "Недоступный источник")
						return
					}
				}
				if (r.URL.Path == "/api/git/merge" || r.URL.Path == "/api/git/merge-batch") && r.Method == http.MethodPost && a.project != "" {
					media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
					if err != nil || media != "application/json" || r.Header.Get("Sec-Fetch-Site") != "same-origin" {
						writeSecurityError(w, r, http.StatusForbidden, "Откройте письмо в рабочей почте проекта.")
						return
					}
				}
				r.Body = http.MaxBytesReader(w, r.Body, apiBodyLimitForRequest(r))
			}

			p := resolveReviewArtifactImgPrincipal(a, r, host, a.ResolvePrincipal(r, host))
			if strings.HasPrefix(r.URL.Path, "/api/") {
				if !p.canAccessAPI(r.Method, r.URL.Path) && !isAgentExtraRoute(p, r.Method, r.URL.Path) {
					writeSecurityError(w, r, http.StatusForbidden, "Недостаточно прав для выполнения операции.")
					return
				}
			} else if strings.HasPrefix(r.URL.Path, "/files/") {
				if !p.IsOperator() && !p.IsAgent() {
					writeSecurityError(w, r, http.StatusForbidden, "Откройте документ из письма")
					return
				}
			}
			next.ServeHTTP(w, r.WithContext(withPrincipal(r.Context(), p)))
		})
	}
}

func isAgentExtraRoute(p Principal, method, path string) bool {
	if !p.IsAgent() {
		return false
	}
	return (method == http.MethodGet && path == "/api/hook/binding") ||
		(method == http.MethodPost && path == "/api/waves/spawn") ||
		(method == http.MethodGet && strings.HasPrefix(path, "/api/waves/")) ||
		(method == http.MethodPost && strings.HasPrefix(path, "/api/oob/") && strings.HasSuffix(path, "/check-drift"))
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
		topic = sseTopicOperator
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
	case "answer", "take", "link", "dismiss", "decide_critical", "decide", "approve", "return", "plan", "submit":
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
const defaultSSEHeartbeat = events.DefaultSSEHeartbeat
