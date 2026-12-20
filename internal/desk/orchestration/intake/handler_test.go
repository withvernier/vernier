package intake_test

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/auth"
	"vernier/internal/desk/commands"
	"vernier/internal/desk/core/revision"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/events"
	"vernier/internal/desk/integrations"
	"vernier/internal/desk/knowledge"
	"vernier/internal/desk/mail"
	"vernier/internal/desk/observability"
	"vernier/internal/desk/orchestration/intake"
	"vernier/internal/desk/projection"
	"vernier/internal/desk/transaction"
	"vernier/internal/gitcheck"
	"vernier/internal/rag"
	"vernier/internal/security"
)

var agentAllowedActions = map[string]bool{
	"receive": true, "ask": true, "critical": true, "plan": true,
	"start": true, "stop": true, "submit": true, "taint_run": true,
	"consult": true, "handoff_offer": true, "handoff_accept": true,
	"handoff_decline": true, "handoff_cancel": true,
	"record_input_check": true, "sync_input_checks": true,
}

func (a *App) credentials() *auth.Credentials {
	a.auth.EnsureAuth(a.authRoot)
	return &a.auth
}

func (a *App) transactions() *transaction.Services {
	br := branchesFor(a)
	return &transaction.Services{
		DB: a.db, Project: a.project, Repos: a.repos, StateQuery: stateQuery,
		ActiveRepo:    br.ActiveRepo,
		ActiveBranch:  br.ActiveBranch,
		RepoForBranch: br.RepoForBranch,
		PublishEvent:  a.stream.Publish,
	}
}

func (a *App) readRawState(ctx context.Context) (json.RawMessage, error) {
	var raw json.RawMessage
	if err := a.db.QueryRow(ctx, stateQuery).Scan(&raw); err != nil {
		return nil, err
	}
	return raw, nil
}

func (a *App) ImportMail(ctx context.Context, dir string) (int, error) {
	svc := &intake.Service{
		DB: a.db, Publish: a.stream.Publish, NewWork: a.transactions().NewWork, MapError: deskkit.MapAPIError,
	}
	return svc.ImportMail(ctx, dir)
}

func (a *App) searchService() *knowledge.SearchService {
	br := branchesFor(a)
	var hybrid *knowledge.HybridIndex
	if a.db != nil {
		hybrid = &knowledge.HybridIndex{
			DB: a.db, IndexLock: &a.indexMu, Embedder: a.currentEmbedder(),
		}
	}
	return &knowledge.SearchService{
		Repo: br.primaryRepo, Active: br.ActiveRepo, BaseBranch: br.BaseBranch,
		Cache: &a.cache, Hybrid: hybrid,
	}
}

func (a *App) mcpHandler() http.Handler {
	tools := integrations.MCP[SearchResponse]{
		Repo: a.searchService().Repo,
		ListTasks: func(ctx context.Context, filter string) ([]integrations.MCPTaskSummary, error) {
			return integrations.ListMCPTasks(ctx, a.db, filter)
		},
		Search: func(ctx context.Context, query string) SearchResponse {
			resp, _ := a.searchService().Search(ctx, query)
			if resp.Hits == nil {
				resp.Hits = []rag.Hit{}
			}
			if resp.GitRef != nil && resp.GitRef.Refs == nil {
				resp.GitRef.Refs = []gitcheck.ResolvedRef{}
			}
			return resp
		},
	}
	if a.db != nil {
		tools.Propose = func(ctx context.Context, title, body string, findings []security.AuditFinding) (int64, string, error) {
			title = mail.NormalizeTitle(title)
			id, err := a.createMCPProposalLetter(ctx, title, body, findings)
			return id, title, err
		}
	}
	return tools.Handler()
}

func (a *App) createMCPProposalLetter(ctx context.Context, title, body string, findings []security.AuditFinding) (int64, error) {
	txCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var letterID int64
	err := pgx.BeginFunc(txCtx, a.db, func(tx pgx.Tx) error {
		q := dbgen.New(tx)
		if _, err := q.LockDeskRevForUpdate(txCtx); err != nil {
			return err
		}
		w := a.transactions().NewWork(txCtx, tx)
		prov := transaction.ProvenanceInput{
			Channel: "mcp", SenderKind: "agent", IngressPrincipalID: "agent:mcp",
			Integrity: "untrusted", Confidentiality: "public", AuditFindings: findings,
		}
		_, id, _, err := w.ReceiveWithProvenance(Command{Sender: "MCP", Title: title, Body: body}, "mcp", "", prov, true)
		if err != nil {
			return err
		}
		letterID = id
		_, err = q.BumpDeskRev(txCtx)
		return err
	})
	return letterID, err
}

func (a *App) resolvePreLockTaskIDs(ctx context.Context, c Command) []string {
	var ids []string
	seen := map[string]bool{}
	add := func(id string) {
		id = strings.TrimSpace(id)
		if deskkit.IsUUID(id) && !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	q := dbgen.New(a.db)
	addRef := func(ref string) {
		ref = strings.TrimSpace(ref)
		if deskkit.IsUUID(ref) {
			add(ref)
			return
		}
		upper := strings.ToUpper(ref)
		if strings.HasPrefix(upper, "VRN-") {
			if num, err := strconv.Atoi(strings.TrimPrefix(upper, "VRN-")); err == nil && num > 0 {
				n32 := int32(num)
				if id, err := q.SubmitGetTaskIDByNumber(ctx, &n32); err == nil {
					add(id)
				}
			}
		}
	}
	add(c.Task)
	switch c.Action {
	case "approve", "return":
		if c.ID > 0 {
			if id, err := q.SubmitGetInboxTaskID(ctx, c.ID); err == nil {
				add(id)
			}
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
		}
	}
	slices.Sort(ids)
	return ids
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

func (a *App) change(ctx context.Context, c Command) (transaction.Result, error) {
	perTask := revision.PerTask(c)
	if perTask && (c.Action == "start" || c.Action == "submit") {
		pf, err := a.transactions().PreflightAction(ctx, c)
		if err != nil {
			return transaction.Result{}, err
		}
		ctx = transaction.WithActionPreflight(ctx, pf)
	}
	var preLockTasks []string
	if !perTask {
		preLockTasks = a.resolvePreLockTaskIDs(ctx, c)
	}
	var (
		result  transaction.Result
		nextRev int64
	)
	err := pgx.BeginFunc(ctx, a.db, func(tx pgx.Tx) error {
		locked, err := revision.Acquire(ctx, tx, c, preLockTasks, a.project)
		if err != nil {
			return err
		}
		var changedTasks []string
		result.Task, err = a.transactions().NewWork(ctx, tx).Apply(c, &result, &changedTasks)
		if err != nil {
			return err
		}
		nextRev, err = locked.Advance(ctx, result.Task, changedTasks)
		return err
	})
	if err == nil {
		result.Rev = nextRev
		a.stream.Publish(StreamEvent{
			Rev: nextRev, Kind: eventKindForAction(c.Action),
			Task: result.Task, Letter: result.Letter, Request: result.Request, Private: result.Private,
		})
	}
	return result, err
}

func canAccessAPI(p deskkit.Principal, method, path string) bool {
	if path == "/api/ingest" {
		return p.IsOperator() || p.IsConnector()
	}
	if p.IsOperator() {
		return true
	}
	if !p.IsAgent() {
		return false
	}
	switch {
	case (path == "/api/revision" || path == "/api/state" || path == "/api/day" || path == "/api/events") && method == http.MethodGet:
		return true
	case (path == "/api/action" || path == "/api/search") && method == http.MethodPost:
		return true
	case path == "/api/zones" && (method == http.MethodGet || method == http.MethodPost):
		return true
	case path == "/api/blobs" && method == http.MethodPost:
		return true
	case strings.HasPrefix(path, "/api/blobs/") && method == http.MethodGet:
		return true
	case path == "/api/telemetry" && (method == http.MethodGet || method == http.MethodPost):
		return true
	case strings.HasPrefix(path, "/api/claims") && method == http.MethodGet:
		return true
	default:
		return false
	}
}

func (a *App) securityMiddleware(host string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("X-Content-Type-Options", "nosniff")
			w.Header().Set("Referrer-Policy", "no-referrer")
			if r.Host != host || (strings.HasPrefix(r.URL.Path, "/api/") && r.Header.Get("Sec-Fetch-Site") == "cross-site") {
				deskkit.WriteSecurityError(w, r, http.StatusForbidden, "Откройте приложение по локальному адресу")
				return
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
				if r.ContentLength > integrations.MCPMaxBodyBytes {
					http.Error(w, "Тело MCP-запроса превышает 128 КиБ", http.StatusRequestEntityTooLarge)
					return
				}
				w.Header().Set("MCP-Protocol-Version", mcpProtocolVersion)
				r.Body = http.MaxBytesReader(w, r.Body, integrations.MCPMaxBodyBytes)
				p := a.credentials().ResolvePrincipal(r, host)
				next.ServeHTTP(w, r.WithContext(deskkit.WithPrincipal(r.Context(), p)))
				return
			}
			hasBearer := strings.HasPrefix(strings.ToLower(strings.TrimSpace(r.Header.Get("Authorization"))), "bearer ")
			if r.URL.Path == "/api/events" && r.Method == http.MethodGet {
				site := r.Header.Get("Sec-Fetch-Site")
				if site == "cross-site" || site == "same-site" || (r.Header.Get("Origin") != "" && r.Header.Get("Origin") != "http://"+host) || (!hasBearer && r.Header.Get("X-VRN-Desk") != "1" && site != "same-origin") {
					deskkit.WriteSecurityError(w, r, http.StatusForbidden, "Недоступный источник")
					return
				}
			} else if strings.HasPrefix(r.URL.Path, "/api/") {
				if hasBearer {
					if orig := r.Header.Get("Origin"); orig != "" && orig != "http://"+host {
						deskkit.WriteSecurityError(w, r, http.StatusForbidden, "Недоступный источник")
						return
					}
				} else if r.Header.Get("X-VRN-Desk") != "1" || (r.Method == http.MethodPost && r.Header.Get("Origin") != "http://"+host) {
					deskkit.WriteSecurityError(w, r, http.StatusForbidden, "Недоступный источник")
					return
				}
				r.Body = http.MaxBytesReader(w, r.Body, deskkit.MaxAPIBodyBytes)
			}
			p := a.credentials().ResolvePrincipal(r, host)
			if strings.HasPrefix(r.URL.Path, "/api/") && !canAccessAPI(p, r.Method, r.URL.Path) {
				deskkit.WriteSecurityError(w, r, http.StatusForbidden, "Недостаточно прав для выполнения операции.")
				return
			}
			next.ServeHTTP(w, r.WithContext(deskkit.WithPrincipal(r.Context(), p)))
		})
	}
}

func (a *App) handleEvents(w http.ResponseWriter, r *http.Request) {
	p := deskkit.PrincipalFromContext(r.Context())
	topic := ""
	switch p.Role {
	case deskkit.RoleOperator:
		topic = events.SseTopicOperator
	case deskkit.RoleAgent:
		topic = events.SseTopicAgent
	default:
		deskkit.WriteSecurityError(w, r, http.StatusForbidden, "Недостаточно прав для подключения к потоку событий.")
		return
	}
	broker := a.stream.Ensure()
	if a.db != nil {
		qCtx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		rev, err := dbgen.New(a.db).GetDeskRev(qCtx)
		cancel()
		if err != nil {
			deskkit.WriteSecurityError(w, r, http.StatusInternalServerError, "Ошибка чтения ревизии.")
			return
		}
		broker.ObserveRev(rev)
	}
	broker.ServeTopic(w, r, topic)
}

func (a *App) registerCoreAPI(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "get-revision", Method: http.MethodGet, Path: "/api/revision",
	}, func(ctx context.Context, _ *struct{}) (*struct{ Body int64 }, error) {
		rev, err := dbgen.New(a.db).GetDeskRev(ctx)
		if err != nil {
			return nil, deskkit.MapAPIError(err)
		}
		return &struct{ Body int64 }{Body: rev}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "get-state", Method: http.MethodGet, Path: "/api/state",
	}, func(ctx context.Context, _ *struct{}) (*struct {
		Body struct {
			Data  json.RawMessage `json:"data"`
			Scope string          `json:"scope,omitempty"`
		}
	}, error) {
		raw, err := a.readRawState(ctx)
		if err != nil {
			return nil, deskkit.MapAPIError(err)
		}
		if !deskkit.PrincipalFromContext(ctx).IsOperator() {
			if raw, err = projection.FilterStateForAgent(raw); err != nil {
				return nil, deskkit.MapAPIError(err)
			}
		}
		out := &struct {
			Body struct {
				Data  json.RawMessage `json:"data"`
				Scope string          `json:"scope,omitempty"`
			}
		}{}
		out.Body.Data = raw
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "post-action", Method: http.MethodPost, Path: "/api/action", SkipValidateBody: true,
	}, func(ctx context.Context, in *struct{ Body Command }) (*struct{ Body transaction.Result }, error) {
		p := deskkit.PrincipalFromContext(ctx)
		if !p.IsOperator() && (!p.IsAgent() || !agentAllowedActions[strings.TrimSpace(in.Body.Action)]) {
			return nil, huma.Error403Forbidden("Действие доступно только разработчику в Почте.")
		}
		payload := in.Body
		payload.CommandID = ""
		res, err := commands.ExecuteIdempotent(ctx, &commands.Store{DB: a.db}, p.CommandActor(), "action", in.Body.CommandID, payload, func() (transaction.Result, bool, error) {
			r, e := a.change(ctx, in.Body)
			return r, false, e
		})
		if err != nil {
			return nil, deskkit.MapAPIError(err)
		}
		return &struct{ Body transaction.Result }{Body: res}, nil
	})

	(&intake.Service{
		DB: a.db, Publish: a.stream.Publish, NewWork: a.transactions().NewWork, MapError: deskkit.MapAPIError,
	}).RegisterIngestAPI(api)
}

func (a *App) registerKnowledgeAPI(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "post-search", Method: http.MethodPost, Path: "/api/search",
	}, func(ctx context.Context, in *struct{ Body knowledge.SearchQueryRequest }) (*struct {
		Status int
		Body   SearchResponse
	}, error) {
		resp, status := a.searchService().Search(ctx, in.Body.Query)
		return &struct {
			Status int
			Body   SearchResponse
		}{Status: status, Body: resp}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "post-search-universal", Method: http.MethodPost, Path: "/api/search/universal",
	}, func(ctx context.Context, in *struct{ Body knowledge.UniversalSearchRequest }) (*struct {
		Status int
		Body   UniversalSearchResponse
	}, error) {
		if !deskkit.PrincipalFromContext(ctx).IsOperator() {
			return nil, huma.Error403Forbidden("Универсальный поиск доступен только оператору.")
		}
		resp, status := a.search().Universal().SearchUniversal(ctx, in.Body)
		return &struct {
			Status int
			Body   UniversalSearchResponse
		}{Status: status, Body: resp}, nil
	})

	zones := func() *knowledge.Zones { return a.search().Zones() }
	knowledge.RegisterZonesAPI(api, zones, a.transactions().CheckAnyActiveRunTaint)
	knowledge.RegisterTelemetryAPI(api, zones)
	knowledge.RegisterSyncAPI(api, func(ctx context.Context) (syncSnapshotResponse, error) {
		return zones().BuildSyncSnapshot(ctx)
	})

	huma.Register(api, huma.Operation{
		OperationID: "get-day-summary", Method: http.MethodGet, Path: "/api/day",
	}, func(ctx context.Context, _ *struct{}) (*struct{ Body observability.DaySummaryResponse }, error) {
		m := &observability.Metrics{
			DB: a.db, Project: a.project,
			Reports: observability.NewReports(a.db, a.readRawState, observability.L4Codes{}),
		}
		resp, err := m.DaySummary(ctx)
		if err != nil {
			return nil, deskkit.MapAPIError(err)
		}
		return &struct{ Body observability.DaySummaryResponse }{Body: resp}, nil
	})

	knowledge.ClaimHandlers{
		Claims: func() *knowledge.Claims { return a.search().Claims(transaction.SyncUUIDPattern.MatchString) },
		Create: func(ctx context.Context, op, id string, payload any, apply func() (knowledge.ClaimView, bool, error)) (knowledge.ClaimView, error) {
			return commands.ExecuteIdempotent(ctx, &commands.Store{DB: a.db}, "developer", op, id, payload, apply)
		},
		Evidence: func(ctx context.Context, op, id string, payload any, apply func() (knowledge.ClaimEvidenceRecord, bool, error)) (knowledge.ClaimEvidenceRecord, error) {
			return commands.ExecuteIdempotent(ctx, &commands.Store{DB: a.db}, "developer", op, id, payload, apply)
		},
	}.Register(api)
}

func (a *App) Handler(host string) http.Handler {
	a.credentials()
	r := chi.NewRouter()
	r.Use(a.securityMiddleware(host))
	cfg := huma.DefaultConfig("Vernier Intake Test", "1.0.0")
	cfg.OpenAPIPath, cfg.DocsPath, cfg.SchemasPath, cfg.CreateHooks = "", "", "", nil
	api := humachi.New(r, cfg)

	a.registerCoreAPI(api)
	a.registerKnowledgeAPI(api)

	r.Get("/api/events", a.handleEvents)
	mcpH := a.mcpHandler()
	r.Method(http.MethodPost, "/mcp", mcpH)
	r.Method(http.MethodGet, "/mcp", mcpH)
	r.Method(http.MethodDelete, "/mcp", mcpH)

	r.Get("/", func(w http.ResponseWriter, req *http.Request) {
		a.credentials().IssueOperatorSessionCookie(w, req, host)
		w.WriteHeader(http.StatusOK)
	})
	return r
}
