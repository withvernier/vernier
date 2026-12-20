package branches_test

import (
	"net/http"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/desktest"
	"vernier/internal/desk/desktest/harness"
	"vernier/internal/desk/orchestration/branches"
	"vernier/internal/gitcheck"
)

const (
	testHost = "127.0.0.1:19876"
	origin   = "http://" + testHost
)

func initTestGitRepo(t *testing.T) string                              { return desktest.InitGitRepo(t) }
func newTempDeskDir(t *testing.T, p string) string                     { return desktest.TempDeskDir(t, p) }
func attachOperatorSession(r *http.Request, h http.Handler, host string) { harness.AttachOperatorSession(r, h, host) }

type App struct {
	db         *pgxpool.Pool
	project    string
	repos      map[string]gitcheck.Repository
	identity   branches.ProjectIdentity
	branches   branches.Mirror
	listenPort branches.RuntimePort
	authRoot   string
	stateQuery string
	h          harness.Base
}

func (a *App) base() *harness.Base {
	a.h.Sync(a.db, a.project, a.repos, a.authRoot, a.stateQuery, nil, nil)
	return &a.h
}

func (a *App) Close() {}

func branchesFor(a *App) *branches.Service {
	if a == nil {
		return nil
	}
	return &branches.Service{
		Mirror: &a.branches, DB: a.db, Project: a.project, Repos: a.repos,
		ListenPortState: &a.listenPort, Identity: &a.identity,
		Publish: func(deskkit.StreamEvent) {},
	}
}

func identityProject(t *testing.T, dir, repoPath string) *App {
	t.Helper()
	t.Setenv("VRN_OV_HUB_REPO", "")
	t.Setenv("VRN_OV_URL", "")
	t.Setenv("VRN_EMBED_MODEL", "")
	t.Setenv("VRN_EMBED_URL", "")
	ctx := t.Context()
	repo, err := gitcheck.Open(ctx, repoPath, "main")
	if err != nil {
		t.Fatal(err)
	}
	_, pool := pgSuite.Database(t, desktest.Project)
	a := &App{
		db:         pool,
		project:    repo.Key,
		repos:      map[string]gitcheck.Repository{repo.Key: repo},
		authRoot:   dir,
		stateQuery: desktest.ReadDeskSQL(t, "state.sql"),
	}
	a.base().Credentials()
	binding, err := harness.BindProject(ctx, t, pool, repo)
	if err != nil {
		t.Fatal(err)
	}
	a.identity = binding.Identity
	branchesFor(a).SetBranchMirror(binding.BaseBranch, binding.ActiveBranch)
	return a
}

func (a *App) Handler(host string) http.Handler {
	creds := a.base().Credentials()
	r := chi.NewRouter()
	r.Use(harness.SecurityMiddleware(harness.SecurityOptions{
		Host:  host,
		Creds: creds,
		CanAccess: func(p deskkit.Principal, _, _ string) bool {
			return p.IsOperator() || p.IsAgent()
		},
	}))
	r.Get("/", func(w http.ResponseWriter, req *http.Request) {
		creds.IssueOperatorSessionCookie(w, req, host)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("<!doctype html><html><body>Vernier</body></html>"))
	})
	r.Get("/api/revision", func(w http.ResponseWriter, req *http.Request) {
		rev, err := dbgen.New(a.db).GetDeskRev(req.Context())
		if err != nil {
			deskkit.WriteSecurityError(w, req, http.StatusInternalServerError, deskkit.InternalAPIErrorMessage)
			return
		}
		harness.WriteJSON(w, http.StatusOK, rev)
	})
	r.Get("/api/state", func(w http.ResponseWriter, req *http.Request) {
		raw, err := a.base().ReadRawState(req.Context())
		if err != nil {
			deskkit.WriteSecurityError(w, req, http.StatusInternalServerError, deskkit.InternalAPIErrorMessage)
			return
		}
		harness.WriteJSON(w, http.StatusOK, map[string]any{
			"data": raw, "project": a.project,
			"project_id": a.identity.ProjectID, "repository_id": a.identity.RepositoryID,
			"base_branch": branchesFor(a).BaseBranch(), "active_branch": branchesFor(a).ActiveBranch(),
			"repos": a.repos,
		})
	})
	return branchesFor(a).WithProjectIdentityHeader(branchesFor(a).ProjectRoutes(r))
}
