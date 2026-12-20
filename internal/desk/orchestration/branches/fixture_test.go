package branches_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"vernier/internal/desk/auth"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/desktest"
	"vernier/internal/desk/orchestration/branches"
	"vernier/internal/desk/project"
	"vernier/internal/gitcheck"
)

const (
	testHost = "127.0.0.1:19876"
	origin   = "http://" + testHost
)

func initTestGitRepo(t *testing.T) string          { return desktest.InitGitRepo(t) }
func newTempDeskDir(t *testing.T, p string) string { return desktest.TempDeskDir(t, p) }

func attachOperatorSession(r *http.Request, h http.Handler, host string) {
	req := httptest.NewRequest(http.MethodGet, "http://"+host+"/", nil)
	req.Host = host
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	for _, ck := range rec.Result().Cookies() {
		if ck.Name == auth.OperatorSessionCookieName {
			r.AddCookie(ck)
			r.Header.Set("Sec-Fetch-Site", "same-origin")
			return
		}
	}
}

type App struct {
	db         *pgxpool.Pool
	project    string
	repos      map[string]gitcheck.Repository
	identity   branches.ProjectIdentity
	branches   branches.Mirror
	listenPort branches.RuntimePort
	auth       auth.Credentials
	authRoot   string
	stateQuery string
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
	a.auth.EnsureAuth(dir)
	sql013 := desktest.ReadDeskSQL(t, "sql/migrations/013_create_desk_project.sql")
	sql014 := desktest.ReadDeskSQL(t, "sql/migrations/014_alter_desk_project_ids.sql")
	sql032 := desktest.ReadDeskSQL(t, "sql/migrations/extra/032_project_branches.sql")
	err = pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		for _, stmt := range []string{sql013} {
			if _, err := tx.Exec(ctx, stmt); err != nil {
				return err
			}
		}
		q := dbgen.New(tx)
		if err := q.InsertDeskProject(ctx, a.project); err != nil {
			return err
		}
		for _, stmt := range []string{sql014, sql032} {
			if _, err := tx.Exec(ctx, stmt); err != nil {
				return err
			}
		}
		binding, err := project.LoadBinding(ctx, q, a.project, repo.Branch)
		if err != nil {
			return err
		}
		a.identity = binding.Identity
		branchesFor(a).SetBranchMirror(binding.BaseBranch, binding.ActiveBranch)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func (a *App) Handler(host string) http.Handler {
	a.auth.EnsureAuth(a.authRoot)
	r := chi.NewRouter()
	r.Use(a.securityMiddleware(host))
	r.Get("/", func(w http.ResponseWriter, req *http.Request) {
		a.auth.IssueOperatorSessionCookie(w, req, host)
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
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(rev)
	})
	r.Get("/api/state", func(w http.ResponseWriter, req *http.Request) {
		var raw json.RawMessage
		if err := a.db.QueryRow(req.Context(), a.stateQuery).Scan(&raw); err != nil {
			deskkit.WriteSecurityError(w, req, http.StatusInternalServerError, deskkit.InternalAPIErrorMessage)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data":          raw,
			"project":       a.project,
			"project_id":    a.identity.ProjectID,
			"repository_id": a.identity.RepositoryID,
			"base_branch":   branchesFor(a).BaseBranch(),
			"active_branch": branchesFor(a).ActiveBranch(),
			"repos":         a.repos,
		})
	})
	return branchesFor(a).WithProjectIdentityHeader(branchesFor(a).ProjectRoutes(r))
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
			if strings.HasPrefix(r.URL.Path, "/api/") && !p.IsOperator() && !p.IsAgent() {
				deskkit.WriteSecurityError(w, r, http.StatusForbidden, "Недостаточно прав для выполнения операции.")
				return
			}
			next.ServeHTTP(w, r.WithContext(deskkit.WithPrincipal(r.Context(), p)))
		})
	}
}
