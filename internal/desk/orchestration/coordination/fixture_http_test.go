package coordination_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"

	"vernier/internal/desk/auth"
	"vernier/internal/desk/coord"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/desktest"
	"vernier/internal/desk/locale"
	"vernier/internal/desk/onboarding"
	"vernier/internal/desk/orchestration/coordination"
	"vernier/internal/desk/projection"
	"vernier/internal/desk/routes"
	"vernier/internal/desk/transaction"
)

var agentAllowedActions = map[string]bool{
	"receive": true, "ask": true, "critical": true, "plan": true,
	"start": true, "stop": true, "submit": true, "taint_run": true,
	"consult": true, "handoff_offer": true, "handoff_accept": true,
	"handoff_decline": true, "handoff_cancel": true,
	"record_input_check": true, "sync_input_checks": true,
}

func isLongRunningWriteRoute(method, path string) bool {
	return routes.IsLongRunningWriteRoute(method, path)
}

func operationResponseTimeout(a *App, path string) time.Duration {
	switch routes.StripProjectAPIPrefix(path) {
	case "/api/coordinator/chief/wake":
		return max(longRunningWriteTimeout, coord.ChiefRecoveryBudget(a.coordination().CoordinatorEngine().ExecutionConfig()))
	case "/api/coordinator/journal/digest":
		return max(longRunningWriteTimeout, a.coordination().CoordinatorEngine().ExecutionConfig().ChiefExecutionTimeout()+15*time.Second)
	case "/api/coordinator/intake", "/api/coordinator/intake/enqueue":
		return coordination.SynchronousIntakeJobBudget(a.coordination().CoordinatorEngine().ExecutionConfig().IntakeExecutionTimeout()) + 15*time.Second
	default:
		return longRunningWriteTimeout
	}
}

func writeDeadlineMiddleware(a *App, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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

func (a *App) Handler(host string) http.Handler {
	credentials(a)
	r := chi.NewRouter()
	r.Use(testSecurityMiddleware(a, host))
	r.Use(func(next http.Handler) http.Handler { return writeDeadlineMiddleware(a, next) })
	featureMux := http.NewServeMux()
	r.Use(routes.DispatchMiddleware(featureMux))
	r.Use(locale.Middleware)

	cfg := huma.DefaultConfig("Vernier Desk Coordination Test API", "1.0.0")
	cfg.OpenAPIPath = "/api/openapi"
	cfg.DocsPath = ""
	cfg.SchemasPath = ""
	cfg.CreateHooks = nil
	api := humachi.New(r, cfg)

	registerTestCoreAPI(a, api)
	a.coordination().RegisterCoordinatorAPI(api, host)
	a.coordination().RegisterCoordinatorIntakeAPI(api)
	a.coordination().RegisterCoordinatorJournalAPI(api)
	onboarding.RegisterAPI(api, a.coordination().OnboardingService(a.onboardingProbes))
	registerExtraAPIs(a, r, api, host)
	applyRegisteredFeatureRoutes(api, featureMux, a)

	r.Get("/api/coordinator/chief/stream", a.coordination().HandleCoordinatorChiefStream)
	r.Get("/", func(w http.ResponseWriter, req *http.Request) {
		credentials(a).IssueOperatorSessionCookie(w, req, host)
		w.WriteHeader(http.StatusOK)
	})
	return r
}

func testSecurityMiddleware(a *App, host string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			if r.Host != host || (strings.HasPrefix(r.URL.Path, "/api/") && r.Header.Get("Sec-Fetch-Site") == "cross-site") {
				deskkit.WriteSecurityError(w, r, http.StatusForbidden, "Откройте приложение по локальному адресу")
				return
			}
			hasBearer := strings.HasPrefix(strings.ToLower(strings.TrimSpace(r.Header.Get("Authorization"))), "bearer ")
			if r.URL.Path == "/api/coordinator/chief/stream" && r.Method == http.MethodGet {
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
			p := credentials(a).ResolvePrincipal(r, host)
			if strings.HasPrefix(r.URL.Path, "/api/") && !testPrincipalCanAccess(p, r.Method, r.URL.Path) {
				deskkit.WriteSecurityError(w, r, http.StatusForbidden, "Недостаточно прав для выполнения операции.")
				return
			}
			next.ServeHTTP(w, r.WithContext(deskkit.WithPrincipal(r.Context(), p)))
		})
	}
}

func testPrincipalCanAccess(p deskkit.Principal, method, path string) bool {
	return Principal(p).canAccessAPI(method, path)
}

func registerTestCoreAPI(a *App, api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "test-get-revision", Method: http.MethodGet, Path: "/api/revision",
	}, func(ctx context.Context, _ *struct{}) (*struct{ Body int64 }, error) {
		rev, err := dbgen.New(a.db).GetDeskRev(ctx)
		return &struct{ Body int64 }{Body: rev}, deskkit.MapAPIError(err)
	})

	huma.Register(api, huma.Operation{
		OperationID: "test-get-state", Method: http.MethodGet, Path: "/api/state",
	}, func(ctx context.Context, _ *struct{}) (*struct{ Body StateSnapshot }, error) {
		var raw json.RawMessage
		if err := a.db.QueryRow(ctx, stateQuery).Scan(&raw); err != nil {
			return nil, deskkit.MapAPIError(err)
		}
		if deskkit.PrincipalFromContext(ctx).IsAgent() {
			var err error
			if raw, err = projection.FilterStateForAgent(raw); err != nil {
				return nil, deskkit.MapAPIError(err)
			}
		}
		if annotated, err := a.coordination().CoordinatorEngine().AnnotateTaskPriorities(raw); err == nil {
			raw = annotated
		}
		return &struct{ Body StateSnapshot }{Body: StateSnapshot{Data: raw, Project: a.project, Repos: a.repos}}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "test-post-action", Method: http.MethodPost, Path: "/api/action",
		MaxBodyBytes: deskkit.MaxAPIBodyBytes, SkipValidateBody: true,
	}, func(ctx context.Context, in *struct{ Body Command }) (*struct{ Body transaction.Result }, error) {
		if deskkit.PrincipalFromContext(ctx).IsAgent() && !agentAllowedActions[in.Body.Action] {
			return nil, huma.Error403Forbidden("Действие доступно только оператору.")
		}
		res, err := a.change(ctx, in.Body)
		return &struct{ Body transaction.Result }{Body: res}, deskkit.MapAPIError(err)
	})
}

func boolPtr(v bool) *bool    { return &v }
func intPtr(v int) *int       { return &v }
func strPtr(v string) *string { return &v }

type mergeFixture struct {
	t       *testing.T
	app     *App
	handler http.Handler
	Rev     int64
}

func newMergeFixture(t *testing.T) *mergeFixture {
	t.Helper()
	t.Setenv("VRN_OV_HUB_REPO", "")
	a := featureProject(t, "")
	root := a.repos[a.project].Path
	desktest.RunGit(t, root, "commit", "--allow-empty", "-m", "test: baseline")
	desktest.RunGit(t, root, "switch", "-c", "feat/one")
	f := &mergeFixture{t: t, app: a, handler: a.Handler(testHost)}
	f.read(t)
	return f
}

func operatorCookieForHandler(h http.Handler, host string) *http.Cookie {
	req := httptest.NewRequest(http.MethodGet, "http://"+host+"/", nil)
	req.Host = host
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	for _, ck := range rec.Result().Cookies() {
		if ck.Name == auth.OperatorSessionCookieName || ck.Name == auth.OperatorSessionCookieNameForHost(host) {
			return ck
		}
	}
	return nil
}

func (f *mergeFixture) read(t *testing.T) {
	t.Helper()
	ck := operatorCookieForHandler(f.handler, testHost)
	if ck == nil {
		t.Fatal("GET / did not issue operator session cookie")
	}
	req := httptest.NewRequest(http.MethodGet, origin+"/api/state", nil)
	req.Header.Set("X-VRN-Desk", "1")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.AddCookie(ck)
	rec := httptest.NewRecorder()
	f.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/state = %d: %s", rec.Code, rec.Body.String())
	}
	var view struct {
		Data struct{ Rev int64 }
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	f.Rev = view.Data.Rev
}

func (f *mergeFixture) post(t *testing.T, cmd Command, want int) string {
	t.Helper()
	if cmd.Rev == 0 {
		cmd.Rev = f.Rev
	}
	rec := postFeature(f.handler, cmd)
	if rec.Code != want {
		t.Fatalf("%s HTTP %d, want %d: %s", cmd.Action, rec.Code, want, rec.Body.String())
	}
	f.read(t)
	if want != http.StatusOK {
		return ""
	}
	var res struct{ Task string }
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	return res.Task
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
	if ck := operatorCookieForHandler(h, testHost); ck != nil {
		req.AddCookie(ck)
		req.Header.Set("Sec-Fetch-Site", "same-origin")
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func acceptedAction(t *testing.T, rec *httptest.ResponseRecorder) transaction.Result {
	t.Helper()
	var result transaction.Result
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &result) != nil {
		t.Fatalf("action failed: HTTP %d: %s", rec.Code, rec.Body.String())
	}
	return result
}

func postActionRes(t *testing.T, f *mergeFixture, cmd Command) transaction.Result {
	t.Helper()
	cmd.Rev = f.Rev
	res := acceptedAction(t, postFeature(f.handler, cmd))
	f.read(t)
	return res
}

func callAutonomyAPI(t *testing.T, f *mergeFixture, asAgent bool, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var rdr *bytes.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		rdr = bytes.NewReader(raw)
	} else {
		rdr = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, origin+path, rdr)
	req.Host = testHost
	req.Header.Set("X-VRN-Desk", "1")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if asAgent {
		req.Header.Set("X-VRN-Actor", "agent")
	} else {
		req.Header.Set("Authorization", "Bearer "+f.app.OperatorToken())
	}
	rec := httptest.NewRecorder()
	f.handler.ServeHTTP(rec, req)
	return rec
}

func putAutonomySettings(t *testing.T, f *mergeFixture, req coordination.CoordinatorAutonomyUpdateRequest) coordination.CoordinatorAutonomyStatusResponse {
	t.Helper()
	rec := callAutonomyAPI(t, f, false, http.MethodPut, "/api/coordinator/autonomy", req)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT /api/coordinator/autonomy HTTP %d: %s", rec.Code, rec.Body.String())
	}
	var out coordination.CoordinatorAutonomyStatusResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode autonomy status: %v", err)
	}
	return out
}

func getAutonomyStatus(t *testing.T, f *mergeFixture) coordination.CoordinatorAutonomyStatusResponse {
	t.Helper()
	rec := callAutonomyAPI(t, f, false, http.MethodGet, "/api/coordinator/autonomy", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/coordinator/autonomy HTTP %d: %s", rec.Code, rec.Body.String())
	}
	var out coordination.CoordinatorAutonomyStatusResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode autonomy status: %v", err)
	}
	return out
}

func assertDecisionActor(t *testing.T, f *mergeFixture, reqID int64, wantActor string) {
	t.Helper()
	var actor, verdict string
	err := f.app.db.QueryRow(t.Context(), "SELECT actor_id, verdict FROM ctx_next.decision WHERE request_id = $1", reqID).Scan(&actor, &verdict)
	if wantActor == "" {
		if err == nil {
			t.Fatalf("expected no auto-decision for request %d, got actor=%q verdict=%q", reqID, actor, verdict)
		}
		return
	}
	if err != nil || actor != wantActor || verdict != "approve" {
		st := getAutonomyStatus(t, f)
		raw, _ := json.MarshalIndent(st.AuditLog, "", "  ")
		t.Fatalf("request %d decision=(%q,%q,err=%v), want (%q,'approve'); audit=%s", reqID, actor, verdict, err, wantActor, raw)
	}
}
