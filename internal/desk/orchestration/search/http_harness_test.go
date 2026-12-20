package search_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/desktest/harness"
	"vernier/internal/desk/knowledge"
	"vernier/internal/desk/orchestration/search"
	"vernier/internal/desk/transaction"
)

var defaultRouteRegistry = harness.NewRouteRegistry[*App]()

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
	must(defaultRouteRegistry.RegisterACL(harness.RouteACLRule{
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
		must(defaultRouteRegistry.RegisterACL(harness.RouteACLRule{Method: rt.method, Path: rt.path, AllowedRoles: rt.roles}))
	}
}

func ragHandler(a *App) *knowledge.RAGHandler {
	return &knowledge.RAGHandler{Service: a.retrieval.RAG(a.db), WriteJSON: harness.WriteJSON}
}

func (a *App) Handler(host string) http.Handler {
	b := a.base()
	creds := b.Credentials()
	featureMux := http.NewServeMux()
	r, api := harness.NewHumaRouter("Vernier Search Test API", "",
		harness.SecurityMiddleware(harness.SecurityOptions{Host: host, Creds: creds, CanAccess: canAccessAPI}),
		harness.DispatchMiddleware(featureMux),
	)
	search.RegisterAPI(api, a.search, func() *knowledge.UniversalSearch {
		return a.search().Universal(b.ReadRawState, harness.RunReadOnlyGit)
	})
	registerSearchTestKnowledgeAPI(a, api)
	registerSearchTestGitAPI(a, api)
	harness.RegisterClaimAPI(api, b, func() *knowledge.Claims { return claimsFor(a) })
	defaultRouteRegistry.ApplyRoutes(api, featureMux, a)

	r.Post("/api/rag/models/pull", func(w http.ResponseWriter, req *http.Request) { ragHandler(a).PullModel(w, req) })
	r.Get("/api/state", a.handleState)
	r.Post("/api/action", a.handleAction)
	harness.RegisterRootCookie(r, creds, host)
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
		return &knowledgeOutput{Body: resp}, deskkit.MapAPIError(err)
	})
	huma.Register(api, huma.Operation{
		OperationID: "get-knowledge-doc", Method: http.MethodGet, Path: "/api/knowledge/doc",
	}, func(ctx context.Context, in *knowledgeDocInput) (*knowledgeDocOutput, error) {
		resp, err := a.search().ReadKnowledgeDoc(ctx, in.Path, in.URI)
		return &knowledgeDocOutput{Body: resp}, deskkit.MapAPIError(err)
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
		return &knowledge.GitDiffOutput{Body: resp}, deskkit.MapAPIError(err)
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

func (a *App) handleState(w http.ResponseWriter, r *http.Request) {
	raw, err := a.base().ReadRawState(r.Context())
	if err != nil {
		deskkit.WriteSecurityError(w, r, http.StatusInternalServerError, deskkit.InternalAPIErrorMessage)
		return
	}
	if deskkit.PrincipalFromContext(r.Context()).IsAgent() {
		if raw, err = harness.FilterStateForAgent(raw); err != nil {
			deskkit.WriteSecurityError(w, r, http.StatusInternalServerError, deskkit.InternalAPIErrorMessage)
			return
		}
	}
	harness.WriteJSON(w, http.StatusOK, map[string]any{"data": raw, "scope": ""})
}

func (a *App) handleAction(w http.ResponseWriter, r *http.Request) {
	var c Command
	if err := json.NewDecoder(r.Body).Decode(&c); err != nil {
		deskkit.WriteSecurityError(w, r, http.StatusBadRequest, "invalid json")
		return
	}
	result, err := a.base().Change(r.Context(), a.transactions(), c, harness.ChangeOptions{})
	if err != nil {
		deskkit.WriteSecurityError(w, r, http.StatusBadRequest, err.Error())
		return
	}
	harness.WriteJSON(w, http.StatusOK, result)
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
