package integration_test

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"mime"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/google/go-cmp/cmp"

	"vernier/internal/desk/artifacts"
	"vernier/internal/desk/auth"
	"vernier/internal/desk/commands"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/merge"
	"vernier/internal/desk/orchestration/integration"
	"vernier/internal/desk/projection"
	"vernier/internal/desk/routes"
	"vernier/internal/desk/transaction"
	"vernier/internal/gitcheck"
)

var agentAllowedActions = map[string]bool{
	"receive": true, "ask": true, "critical": true, "plan": true,
	"start": true, "stop": true, "submit": true, "taint_run": true,
	"consult": true, "handoff_offer": true, "handoff_accept": true,
	"handoff_decline": true, "handoff_cancel": true,
	"record_input_check": true, "sync_input_checks": true,
}

func (a *App) Handler(host string) http.Handler {
	a.auth.EnsureAuth(a.authRoot)
	r := chi.NewRouter()
	r.Use(a.securityMiddleware(host))
	featureMux := http.NewServeMux()
	r.Use(routes.DispatchMiddleware(featureMux))

	cfg := huma.DefaultConfig("Vernier Desk API", "1.0.0")
	cfg.OpenAPIPath = ""
	cfg.DocsPath = ""
	cfg.SchemasPath = ""
	cfg.CreateHooks = nil
	api := humachi.New(r, cfg)

	a.registerTestStateAndActionAPI(api)
	merge.RegisterChecksAPI(api, a.primaryRepo, a.repos)
	a.registerExtraAPI(featureMux, api)
	if a.project != "" {
		a.registerTestWorkAPI(api)
	}

	r.Get("/*", func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path == "/" || req.URL.Path == "/index.html" {
			a.auth.IssueOperatorSessionCookie(w, req, host)
			w.WriteHeader(http.StatusOK)
			return
		}
		http.NotFound(w, req)
	})
	return r
}

func (a *App) securityMiddleware(host string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			if r.Host != host || (strings.HasPrefix(r.URL.Path, "/api/") && r.Header.Get("Sec-Fetch-Site") == "cross-site") {
				deskkit.WriteSecurityError(w, r, http.StatusForbidden, "Откройте приложение по локальному адресу")
				return
			}
			if r.Method == http.MethodGet && artifacts.IsContentPath(r.URL.Path) {
				hasBearer := strings.HasPrefix(strings.ToLower(strings.TrimSpace(r.Header.Get("Authorization"))), "bearer ")
				site := r.Header.Get("Sec-Fetch-Site")
				if site == "cross-site" || site == "same-site" {
					deskkit.WriteSecurityError(w, r, http.StatusForbidden, "Недоступный источник")
					return
				}
				if orig := r.Header.Get("Origin"); orig != "" && orig != "http://"+host {
					deskkit.WriteSecurityError(w, r, http.StatusForbidden, "Недоступный источник")
					return
				}
				if !hasBearer && r.Header.Get("X-VRN-Desk") != "1" && site != "same-origin" {
					deskkit.WriteSecurityError(w, r, http.StatusForbidden, "Недоступный источник")
					return
				}
			} else if strings.HasPrefix(r.URL.Path, "/api/") {
				hasBearer := strings.HasPrefix(strings.ToLower(strings.TrimSpace(r.Header.Get("Authorization"))), "bearer ")
				if hasBearer {
					if orig := r.Header.Get("Origin"); orig != "" && orig != "http://"+host {
						deskkit.WriteSecurityError(w, r, http.StatusForbidden, "Недоступный источник")
						return
					}
				} else if r.Header.Get("X-VRN-Desk") != "1" || (r.Method == http.MethodPost && r.Header.Get("Origin") != "http://"+host) {
					deskkit.WriteSecurityError(w, r, http.StatusForbidden, "Недоступный источник")
					return
				}
				if (r.URL.Path == "/api/git/merge" || r.URL.Path == "/api/git/merge-batch") && r.Method == http.MethodPost && a.project != "" {
					media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
					if err != nil || media != "application/json" || r.Header.Get("Sec-Fetch-Site") != "same-origin" {
						deskkit.WriteSecurityError(w, r, http.StatusForbidden, "Откройте письмо в рабочей почте проекта.")
						return
					}
				}
				r.Body = http.MaxBytesReader(w, r.Body, apiBodyLimitForRequest(r))
			}
			p := resolveReviewArtifactImgPrincipal(a, r, host, a.auth.ResolvePrincipal(r, host))
			if strings.HasPrefix(r.URL.Path, "/api/") && !canAccessTestAPI(p, r.Method, r.URL.Path) {
				deskkit.WriteSecurityError(w, r, http.StatusForbidden, "Недостаточно прав для выполнения операции.")
				return
			}
			next.ServeHTTP(w, r.WithContext(deskkit.WithPrincipal(r.Context(), p)))
		})
	}
}

func canAccessTestAPI(p deskkit.Principal, method, path string) bool {
	if p.Role == deskkit.RoleOperator {
		return true
	}
	if p.Role != deskkit.RoleAgent {
		return false
	}
	switch {
	case path == "/api/state" && method == http.MethodGet:
		return true
	case path == "/api/events" && method == http.MethodGet:
		return true
	case path == "/api/action" && method == http.MethodPost:
		return true
	case path == "/api/agent/merge-checks" && method == http.MethodGet:
		return true
	case path == "/api/hook/binding" && method == http.MethodGet:
		return true
	case method == http.MethodPost && strings.HasPrefix(path, "/api/oob/") && strings.HasSuffix(path, "/check-drift"):
		return true
	case (path == "/api/review-artifacts" && (method == http.MethodPost || method == http.MethodGet)) ||
		(method == http.MethodGet && artifacts.IsContentPath(path)):
		return true
	case strings.HasPrefix(path, "/api/claims") && (method == http.MethodGet || method == http.MethodPost):
		return true
	case (path == "/api/check-write" || path == "/api/check-outcome") && method == http.MethodPost:
		return true
	default:
		return false
	}
}

func (a *App) registerTestStateAndActionAPI(api huma.API) {
	type stateOutput struct {
		Body struct {
			Merges  []gitcheck.Integration         `json:"merges"`
			Project string                         `json:"project"`
			Data    json.RawMessage                `json:"data"`
			Repos   map[string]gitcheck.Repository `json:"repos"`
			Scope   string                         `json:"scope"`
		}
	}
	huma.Register(api, huma.Operation{
		OperationID: "get-state", Method: http.MethodGet, Path: "/api/state",
	}, func(ctx context.Context, _ *struct{}) (*stateOutput, error) {
		var raw json.RawMessage
		if err := a.db.QueryRow(ctx, a.stateQuery).Scan(&raw); err != nil {
			return nil, deskkit.MapAPIError(err)
		}
		if !deskkit.PrincipalFromContext(ctx).IsOperator() {
			var err error
			raw, err = projection.FilterStateForAgent(raw)
			if err != nil {
				return nil, deskkit.MapAPIError(err)
			}
		}
		out := &stateOutput{}
		out.Body.Project = a.project
		out.Body.Repos = a.repos
		out.Body.Data = raw
		out.Body.Merges = a.mergeService().Integrations(ctx, raw)
		return out, nil
	})

	type actionInput struct {
		Body Command
	}
	type actionOutput struct {
		Body transaction.Result
	}
	huma.Register(api, huma.Operation{
		OperationID: "post-action", Method: http.MethodPost, Path: "/api/action", SkipValidateBody: true,
	}, func(ctx context.Context, in *actionInput) (*actionOutput, error) {
		p := deskkit.PrincipalFromContext(ctx)
		if !p.IsOperator() && (!p.IsAgent() || !agentAllowedActions[strings.TrimSpace(in.Body.Action)]) {
			return nil, huma.Error403Forbidden("Действие доступно только разработчику в Почте.")
		}
		payload := in.Body
		payload.CommandID = ""
		res, err := commands.ExecuteIdempotent(ctx, commandsFor(a), p.CommandActor(), "action", in.Body.CommandID, payload, func() (transaction.Result, bool, error) {
			r, err := a.change(ctx, in.Body)
			return r, false, err
		})
		if err != nil {
			return nil, deskkit.MapAPIError(err)
		}
		return &actionOutput{Body: res}, nil
	})
}

func (a *App) registerTestWorkAPI(api huma.API) {
	type mergeInput struct{ Body integration.MergeRequest }
	type mergeOutput struct{ Body integration.MergeResponse }
	huma.Register(api, huma.Operation{
		OperationID: "post-git-merge", Method: http.MethodPost, Path: "/api/git/merge",
	}, func(ctx context.Context, in *mergeInput) (*mergeOutput, error) {
		if !deskkit.PrincipalFromContext(ctx).IsOperator() {
			return nil, huma.Error403Forbidden("Слияние в целевую ветку доступно только разработчику в Почте.")
		}
		if in.Body.Background {
			resp, err := a.mergeService().QueueMerge(ctx, "developer", in.Body)
			if err != nil {
				return nil, deskkit.MapAPIError(err)
			}
			return &mergeOutput{Body: resp}, nil
		}
		payload := in.Body
		payload.CommandID = ""
		resp, err := commands.ExecuteIdempotent(ctx, commandsFor(a), "developer", "git_merge", in.Body.CommandID, payload, func() (integration.MergeResponse, bool, error) {
			res, err := a.mergeService().MergeFromMail(ctx, in.Body)
			return res, res.Merged, err
		})
		if err != nil {
			return nil, deskkit.MapAPIError(err)
		}
		return &mergeOutput{Body: resp}, nil
	})

	type batchInput struct{ Body integration.MergeBatchRequest }
	type batchOutput struct {
		Body integration.MergeBatchResponse
	}
	huma.Register(api, huma.Operation{
		OperationID: "post-git-merge-batch", Method: http.MethodPost, Path: "/api/git/merge-batch",
	}, func(ctx context.Context, in *batchInput) (*batchOutput, error) {
		if !deskkit.PrincipalFromContext(ctx).IsOperator() {
			return nil, huma.Error403Forbidden("Пакетное слияние в целевую ветку доступно только разработчику в Почте.")
		}
		payload := in.Body
		payload.CommandID = ""
		resp, err := commands.ExecuteIdempotent(ctx, commandsFor(a), "developer", "git_merge_batch", in.Body.CommandID, payload, func() (integration.MergeBatchResponse, bool, error) {
			res, err := a.mergeService().MergeBatchFromMail(ctx, in.Body)
			return res, res.Merged, err
		})
		if err != nil {
			return nil, deskkit.MapAPIError(err)
		}
		return &batchOutput{Body: resp}, nil
	})

	type outcomeInput struct {
		Body transaction.CheckOutcomeRequest
	}
	type outcomeOutput struct {
		Body transaction.CheckOutcomeResponse
	}
	huma.Register(api, huma.Operation{
		OperationID: "post-check-outcome", Method: http.MethodPost, Path: "/api/check-outcome",
	}, func(ctx context.Context, in *outcomeInput) (*outcomeOutput, error) {
		resp, err := a.transactions().ExecuteRecordCheckOutcome(ctx, in.Body)
		if err != nil {
			return nil, deskkit.MapAPIError(err)
		}
		return &outcomeOutput{Body: resp}, nil
	})

	a.mergeService().EnsureMergePrewarmListener()
}

func operatorCookieForHandler(h http.Handler, host string) *http.Cookie {
	req := httptest.NewRequest(http.MethodGet, "http://"+host+"/", nil)
	req.Host = host
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	for _, ck := range rec.Result().Cookies() {
		if ck.Name == auth.OperatorSessionCookieName {
			return ck
		}
	}
	return nil
}

func attachOperatorSession(req *http.Request, h http.Handler, host string) {
	if ck := operatorCookieForHandler(h, host); ck != nil {
		req.AddCookie(ck)
		req.Header.Set("Sec-Fetch-Site", "same-origin")
	}
}

type client struct {
	handler http.Handler
	cookie  *http.Cookie
	snapshot
}

func (c *client) ensureSession(t *testing.T) {
	t.Helper()
	ck := operatorCookieForHandler(c.handler, testHost)
	if ck == nil {
		t.Fatalf("GET / did not issue %s cookie", auth.OperatorSessionCookieName)
	}
	c.cookie = ck
}

func (c *client) read(t *testing.T) {
	t.Helper()
	c.ensureSession(t)
	req := httptest.NewRequest("GET", origin+"/api/state", nil)
	req.Header.Set("X-VRN-Desk", "1")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.AddCookie(c.cookie)
	rec := httptest.NewRecorder()
	c.handler.ServeHTTP(rec, req)
	var view struct {
		Data  snapshot
		Scope string
	}
	if rec.Code != 200 || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("state HTTP %d: %s", rec.Code, rec.Body)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	if view.Scope != "" {
		t.Fatal("OpenViking unexpectedly enabled")
	}
	c.snapshot = view.Data
}

func (c *client) post(t *testing.T, cmd Command, want int) string {
	t.Helper()
	c.ensureSession(t)
	before := c.snapshot
	if cmd.Rev == 0 {
		cmd.Rev = before.Rev
	}
	body, err := json.Marshal(cmd)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("POST", origin+"/api/action", bytes.NewReader(body))
	req.Header.Set("X-VRN-Desk", "1")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", origin)
	req.AddCookie(c.cookie)
	rec := httptest.NewRecorder()
	c.handler.ServeHTTP(rec, req)
	if rec.Code != want {
		t.Fatalf("%s HTTP %d, want %d: %s", cmd.Action, rec.Code, want, rec.Body)
	}
	c.read(t)
	if want != 200 {
		if diff := cmp.Diff(before, c.snapshot); diff != "" {
			t.Fatalf("desk state (-want +got):\n%s", diff)
		}
		return ""
	}
	if c.Rev != before.Rev+1 {
		t.Fatalf("%s revision %d after %d", cmd.Action, c.Rev, before.Rev)
	}
	var result struct{ Task string }
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	return result.Task
}

type projectFixture struct {
	client
	app *App
	git func(...string) string
}

func newProjectFixture(t *testing.T) *projectFixture {
	t.Helper()
	t.Setenv("VRN_OV_HUB_REPO", "")
	a := featureProject(t, "")
	root := a.repos[a.project].Path
	runTestGit(t, root, "commit", "--allow-empty", "-m", "test: baseline")
	runTestGit(t, root, "switch", "-c", "feat/one")
	return projectFixtureForApp(t, a)
}

func projectFixtureForApp(t *testing.T, a *App) *projectFixture {
	t.Helper()
	root := a.repos[a.project].Path
	f := &projectFixture{
		client: client{handler: a.Handler(testHost)},
		app:    a,
		git: func(args ...string) string {
			t.Helper()
			return runTestGit(t, root, args...)
		},
	}
	f.read(t)
	return f
}

func (f *projectFixture) postCheckOutcome(t *testing.T, in transaction.CheckOutcomeRequest, want int) map[string]any {
	t.Helper()
	raw, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("POST", origin+"/api/check-outcome", bytes.NewReader(raw))
	req.Header.Set("X-VRN-Desk", "1")
	req.Header.Set("Origin", origin)
	req.Header.Set("Content-Type", "application/json")
	attachOperatorSession(req, f.handler, testHost)
	rec := httptest.NewRecorder()
	f.handler.ServeHTTP(rec, req)
	if rec.Code != want {
		t.Fatalf("POST /api/check-outcome HTTP %d want %d: %s", rec.Code, want, rec.Body)
	}
	if want != 200 {
		return nil
	}
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode reply: %v (%s)", err, rec.Body)
	}
	f.read(t)
	return out
}

func (f *projectFixture) recordPassedCheckOutcome(t *testing.T, runID int64, task string, repo gitcheck.Repository, branch, sha, tree, ref string) {
	t.Helper()
	f.postCheckOutcome(t, transaction.CheckOutcomeRequest{
		Rev: f.Rev, Run: runID, Plan: 1, Task: task, Part: "R1",
		Repo: repo.Key, Root: repo.Path, Branch: branch, SHA: sha, TreeSHA: tree, Source: "evaluate",
		Checks: []transaction.CheckOutcomeItem{{CheckKey: "unit", Passed: true, ExitCode: 0, DurationMS: 10, EvidenceRef: ref}},
	}, 200)
}

func postFeature(h http.Handler, cmd Command) *httptest.ResponseRecorder {
	raw, err := json.Marshal(cmd)
	if err != nil {
		panic(err)
	}
	req := httptest.NewRequest(http.MethodPost, origin+"/api/action", bytes.NewReader(raw))
	req.Header.Set("X-VRN-Desk", "1")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", origin)
	attachOperatorSession(req, h, testHost)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func acceptedAction(t *testing.T, rec *httptest.ResponseRecorder) transaction.Result {
	t.Helper()
	var result transaction.Result
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &result) != nil {
		t.Fatalf("action failed: HTTP %d: %s", rec.Code, rec.Body)
	}
	return result
}

type criticalLetterView struct {
	ID                 int64
	Task, Status, Body string
	Obsolete           bool
	Critical           *struct {
		Part, Before, Change, Verdict, Reason, Actor string
		PageSHA256                                   string `json:"page_sha256"`
		Plan                                         int
		Allowed                                      bool
	}
}

func criticalSnapshot(t *testing.T, c *client, task, part, want string, letter int64) criticalLetterView {
	t.Helper()
	req := httptest.NewRequest("GET", origin+"/api/state", nil)
	req.Header.Set("X-VRN-Desk", "1")
	attachOperatorSession(req, c.handler, testHost)
	rec := httptest.NewRecorder()
	c.handler.ServeHTTP(rec, req)
	var view struct {
		Data struct {
			Tasks []struct {
				ID    string
				Parts []struct {
					Key      string
					Critical *struct {
						Letter int64
						Status string
					}
				}
			}
			Letters []criticalLetterView
		}
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &view); err != nil || rec.Code != 200 {
		t.Fatalf("state HTTP %d: %v", rec.Code, err)
	}
	var matched bool
	for _, row := range view.Data.Tasks {
		if row.ID != task {
			continue
		}
		for _, p := range row.Parts {
			if p.Key != part {
				continue
			}
			if p.Critical == nil || p.Critical.Status != want || p.Critical.Letter != letter {
				t.Fatalf("%s got %+v, want %s letter %d", part, p.Critical, want, letter)
			}
			matched = true
		}
	}
	if !matched {
		t.Fatalf("part %s not found", part)
	}
	for _, l := range view.Data.Letters {
		if l.ID == letter && l.Task == task && l.Status == "linked" && l.Critical != nil {
			hash, err := hex.DecodeString(l.Critical.PageSHA256)
			if err != nil || len(hash) != 32 {
				t.Fatalf("bad critical page hash for %d", letter)
			}
			return l
		}
	}
	t.Fatalf("missing linked critical letter %d", letter)
	return criticalLetterView{}
}

func criticalAccept(t *testing.T, c *client, cmd Command) transaction.Result {
	t.Helper()
	cmd.Rev = c.Rev
	result := acceptedAction(t, postFeature(c.handler, cmd))
	c.read(t)
	return result
}
