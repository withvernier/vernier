package search_test

import (
	"context"
	"encoding/json"
	"net/http"
	"os/exec"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/commands"
	"vernier/internal/desk/core/revision"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/knowledge"
	"vernier/internal/desk/orchestration/search"
	"vernier/internal/desk/projection"
	"vernier/internal/desk/routes"
	"vernier/internal/desk/transaction"
)

var defaultRouteRegistry = routes.NewRouteRegistry[*App]()

func init() {
	must := func(err error) {
		if err != nil {
			panic(err)
		}
	}
	must(defaultRouteRegistry.RegisterMux("git-file-preview", func(mux *http.ServeMux, a *App) {
		mux.HandleFunc("GET "+knowledge.GitFilePreviewPath, func(w http.ResponseWriter, r *http.Request) {
			preview := knowledge.GitPreview{Repo: a.search().KnowledgeRepo, Project: a.project, ValidSHA: transaction.GitSHAPattern.MatchString}
			preview.ServeHTTP(w, r)
		})
	}))
	must(defaultRouteRegistry.RegisterACL(routes.RouteACLRule{
		Method: http.MethodGet, Path: knowledge.GitFilePreviewPath, AllowedRoles: []PrincipalRole{RoleOperator},
	}))

	opOnly, readRoles := []PrincipalRole{RoleOperator}, []PrincipalRole{RoleOperator, RoleAgent}
	ragRoutes := []struct {
		method, path string
		roles        []PrincipalRole
		fn           func(*knowledge.RAGHandler, http.ResponseWriter, *http.Request)
	}{
		{http.MethodGet, "/api/rag/sources", readRoles, (*knowledge.RAGHandler).ListSources},
		{http.MethodPost, "/api/rag/sources", opOnly, (*knowledge.RAGHandler).UpsertSource},
		{http.MethodDelete, "/api/rag/sources/{key}", opOnly, (*knowledge.RAGHandler).DeleteSource},
		{http.MethodPost, "/api/rag/reindex", opOnly, (*knowledge.RAGHandler).Reindex},
		{http.MethodGet, "/api/rag/search", readRoles, (*knowledge.RAGHandler).Search},
		{http.MethodGet, "/api/rag/read", readRoles, (*knowledge.RAGHandler).Read},
	}
	must(defaultRouteRegistry.RegisterMux("rag", func(mux *http.ServeMux, a *App) {
		for _, rt := range ragRoutes {
			fn := rt.fn
			mux.HandleFunc(rt.method+" "+rt.path, func(w http.ResponseWriter, r *http.Request) {
				if a == nil || a.db == nil {
					deskkit.WriteSecurityError(w, r, http.StatusServiceUnavailable, "База данных недоступна.")
					return
				}
				fn(ragHandler(a), w, r)
			})
		}
	}))
	for _, rt := range ragRoutes {
		must(defaultRouteRegistry.RegisterACL(routes.RouteACLRule{Method: rt.method, Path: rt.path, AllowedRoles: rt.roles}))
	}
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func ragHandler(a *App) *knowledge.RAGHandler {
	return &knowledge.RAGHandler{Service: a.retrieval.RAG(a.db), WriteJSON: writeJSON}
}

func (a *App) Handler(host string) http.Handler {
	a.auth.EnsureAuth(a.authRoot)
	r := chi.NewRouter()
	r.Use(a.securityMiddleware(host))
	featureMux := http.NewServeMux()
	r.Use(routes.DispatchMiddleware(featureMux))

	cfg := huma.DefaultConfig("Vernier Search Test API", "1.0.0")
	cfg.OpenAPIPath = ""
	cfg.DocsPath = ""
	cfg.SchemasPath = ""
	cfg.CreateHooks = nil
	api := humachi.New(r, cfg)

	search.RegisterAPI(api, a.search, func() *knowledge.UniversalSearch {
		return a.search().Universal(a.readState, runReadOnlyGit)
	})
	registerSearchTestKnowledgeAPI(a, api)
	registerSearchTestGitAPI(a, api)
	registerSearchTestClaimsAPI(a, api)
	defaultRouteRegistry.ApplyRoutes(api, featureMux, a)

	r.Post("/api/rag/models/pull", func(w http.ResponseWriter, req *http.Request) {
		ragHandler(a).PullModel(w, req)
	})
	r.Get("/api/state", a.handleState)
	r.Post("/api/action", a.handleAction)
	r.Get("/", func(w http.ResponseWriter, req *http.Request) {
		a.auth.IssueOperatorSessionCookie(w, req, host)
		w.WriteHeader(http.StatusOK)
	})
	return r
}

func registerSearchTestKnowledgeAPI(a *App, api huma.API) {
	type knowledgeOutput struct{ Body knowledge.KnowledgeResponse }
	type knowledgeDocInput struct {
		Path string `query:"path" required:"false"`
		URI  string `query:"uri" required:"false"`
	}
	type knowledgeDocOutput struct{ Body knowledge.KnowledgeDocResponse }
	huma.Register(api, huma.Operation{
		OperationID: "get-knowledge", Method: http.MethodGet, Path: "/api/knowledge",
	}, func(ctx context.Context, _ *struct{}) (*knowledgeOutput, error) {
		resp, err := a.search().ReadKnowledge(ctx)
		if err != nil {
			return nil, deskkit.MapAPIError(err)
		}
		return &knowledgeOutput{Body: resp}, nil
	})
	huma.Register(api, huma.Operation{
		OperationID: "get-knowledge-doc", Method: http.MethodGet, Path: "/api/knowledge/doc",
	}, func(ctx context.Context, in *knowledgeDocInput) (*knowledgeDocOutput, error) {
		resp, err := a.search().ReadKnowledgeDoc(ctx, in.Path, in.URI)
		if err != nil {
			return nil, deskkit.MapAPIError(err)
		}
		return &knowledgeDocOutput{Body: resp}, nil
	})
}

func registerSearchTestGitAPI(a *App, api huma.API) {
	type gitStatusInput struct {
		SHA string `path:"sha"`
	}
	type gitStatusBody struct {
		Target   string            `json:"target"`
		Branches map[string]string `json:"branches"`
	}
	type gitStatusOutput struct{ Body gitStatusBody }
	huma.Register(api, huma.Operation{
		OperationID: "get-git-diff", Method: http.MethodGet, Path: "/api/git/diff",
	}, func(ctx context.Context, in *knowledge.GitDiffInput) (*knowledge.GitDiffOutput, error) {
		resp, err := knowledge.ReadGitDiff(ctx, a.repos, a.project, in.Repo, in.Base, in.Head)
		if err != nil {
			return nil, deskkit.MapAPIError(err)
		}
		return &knowledge.GitDiffOutput{Body: resp}, nil
	})
	huma.Register(api, huma.Operation{
		OperationID: "get-git-status", Method: http.MethodGet, Path: "/api/git/{sha}",
	}, func(ctx context.Context, in *gitStatusInput) (*gitStatusOutput, error) {
		repo := a.repos[a.project]
		branches, err := dbgen.New(a.db).OpsListPendingGitBranchesBySHA(ctx, dbgen.OpsListPendingGitBranchesBySHAParams{
			Repo: repo.Key, Branch: repo.Branch, Commits: json.RawMessage(in.SHA),
		})
		if err != nil {
			return nil, deskkit.MapAPIError(err)
		}
		head, _ := repo.Head(ctx, repo.Branch)
		tips := map[string]string{}
		for _, br := range branches {
			tips[br], _ = repo.Head(ctx, br)
		}
		return &gitStatusOutput{Body: gitStatusBody{Target: head, Branches: tips}}, nil
	})
}

func claimCommand[T any](a *App) knowledge.ClaimCommand[T] {
	return func(ctx context.Context, operation, id string, payload any, apply func() (T, bool, error)) (T, error) {
		return commands.ExecuteIdempotent(ctx, commandsFor(a), "developer", operation, id, payload, apply)
	}
}

func registerSearchTestClaimsAPI(a *App, api huma.API) {
	handlers := knowledge.ClaimHandlers{
		Claims:   func() *knowledge.Claims { return claimsFor(a) },
		Create:   claimCommand[knowledge.ClaimView](a),
		Evidence: claimCommand[knowledge.ClaimEvidenceRecord](a),
	}
	handlers.Register(api)
}

func (a *App) readState(ctx context.Context) (json.RawMessage, error) {
	var raw json.RawMessage
	err := a.db.QueryRow(ctx, a.stateQuery).Scan(&raw)
	return raw, err
}

func (a *App) handleState(w http.ResponseWriter, r *http.Request) {
	raw, err := a.readState(r.Context())
	if err != nil {
		deskkit.WriteSecurityError(w, r, http.StatusInternalServerError, deskkit.InternalAPIErrorMessage)
		return
	}
	if deskkit.PrincipalFromContext(r.Context()).IsAgent() {
		raw, err = projection.FilterStateForAgent(raw)
		if err != nil {
			deskkit.WriteSecurityError(w, r, http.StatusInternalServerError, deskkit.InternalAPIErrorMessage)
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": raw, "scope": ""})
}

func (a *App) handleAction(w http.ResponseWriter, r *http.Request) {
	var c Command
	if err := json.NewDecoder(r.Body).Decode(&c); err != nil {
		deskkit.WriteSecurityError(w, r, http.StatusBadRequest, "invalid json")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	var preLock []string
	if task := strings.TrimSpace(c.Task); deskkit.IsUUID(task) {
		preLock = append(preLock, task)
	}
	if (c.Action == "approve" || c.Action == "return") && c.ID > 0 {
		if id, err := dbgen.New(a.db).SubmitGetInboxTaskID(ctx, c.ID); err == nil && deskkit.IsUUID(id) {
			preLock = append(preLock, id)
		}
	}
	var result transaction.Result
	err := pgx.BeginFunc(ctx, a.db, func(tx pgx.Tx) error {
		locked, err := revision.Acquire(ctx, tx, c, preLock, a.project)
		if err != nil {
			return err
		}
		var changed []string
		result.Task, err = a.transactions().NewWork(ctx, tx).Apply(c, &result, &changed)
		if err != nil {
			return err
		}
		result.Rev, err = locked.Advance(ctx, result.Task, changed)
		return err
	})
	if err != nil {
		deskkit.WriteSecurityError(w, r, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (a *App) securityMiddleware(host string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			if r.Host != host || (strings.HasPrefix(r.URL.Path, "/api/") && r.Header.Get("Sec-Fetch-Site") == "cross-site") {
				deskkit.WriteSecurityError(w, r, http.StatusForbidden, "Откройте приложение по локальному адресу")
				return
			}
			hasBearer := strings.HasPrefix(strings.ToLower(strings.TrimSpace(r.Header.Get("Authorization"))), "bearer ")
			if strings.HasPrefix(r.URL.Path, "/api/") {
				if hasBearer {
					if orig := r.Header.Get("Origin"); orig != "" && orig != "http://"+host {
						deskkit.WriteSecurityError(w, r, http.StatusForbidden, "Недоступный источник")
						return
					}
				} else if r.Header.Get("X-VRN-Desk") != "1" || (r.Method == http.MethodPost && r.Header.Get("Origin") != "http://"+host) {
					deskkit.WriteSecurityError(w, r, http.StatusForbidden, "Недоступный источник")
					return
				}
			}
			p := a.auth.ResolvePrincipal(r, host)
			if strings.HasPrefix(r.URL.Path, "/api/") && !canAccessAPI(p, r.Method, r.URL.Path) {
				deskkit.WriteSecurityError(w, r, http.StatusForbidden, "Недостаточно прав для выполнения операции.")
				return
			}
			next.ServeHTTP(w, r.WithContext(deskkit.WithPrincipal(r.Context(), p)))
		})
	}
}

func canAccessAPI(p deskkit.Principal, method, path string) bool {
	if path == "/api/rag/models/pull" {
		return p.Role == RoleOperator
	}
	if allowed, matched := defaultRouteRegistry.Authorize(p.Role, method, path); matched {
		return allowed
	}
	if p.Role == RoleOperator {
		return true
	}
	if p.Role != RoleAgent {
		return false
	}
	switch {
	case path == "/api/state" && method == http.MethodGet:
		return true
	case path == "/api/action" && method == http.MethodPost:
		return true
	case (path == "/api/search" || path == "/api/find") && method == http.MethodPost:
		return true
	case (path == "/api/knowledge" || path == "/api/knowledge/doc") && method == http.MethodGet:
		return true
	case strings.HasPrefix(path, "/api/git/") && method == http.MethodGet:
		return true
	case strings.HasPrefix(path, "/api/claims") && method == http.MethodGet:
		return true
	default:
		return false
	}
}

func runReadOnlyGit(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
	out, err := cmd.Output()
	return string(out), err
}
