package coordination_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"vernier/internal/desk/coord"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/desktest"
	"vernier/internal/desk/desktest/harness"
	"vernier/internal/desk/locale"
	"vernier/internal/desk/onboarding"
	"vernier/internal/desk/orchestration/coordination"
	"vernier/internal/desk/routes"
	"vernier/internal/desk/transaction"
)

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
	b := a.base()
	creds := b.Credentials()
	featureMux := http.NewServeMux()
	r, api := harness.NewHumaRouter("Vernier Desk Coordination Test API", "/api/openapi",
		harness.SecurityMiddleware(harness.SecurityOptions{
			Host:           host,
			Creds:          creds,
			StreamGetMatch: func(p string) bool { return p == "/api/coordinator/chief/stream" },
			CanAccess:      func(p deskkit.Principal, m, path string) bool { return Principal(p).canAccessAPI(m, path) },
		}),
		func(next http.Handler) http.Handler { return writeDeadlineMiddleware(a, next) },
		routes.DispatchMiddleware(featureMux),
		locale.Middleware,
	)

	registerTestCoreAPI(a, api)
	a.coordination().RegisterCoordinatorAPI(api, host)
	a.coordination().RegisterCoordinatorIntakeAPI(api)
	a.coordination().RegisterCoordinatorJournalAPI(api)
	onboarding.RegisterAPI(api, a.coordination().OnboardingService(a.onboardingProbes))
	registerExtraAPIs(a, r, api, host)
	applyRegisteredFeatureRoutes(api, featureMux, a)

	r.Get("/api/coordinator/chief/stream", a.coordination().HandleCoordinatorChiefStream)
	harness.RegisterRootCookie(r, creds, host)
	return r
}

func registerTestCoreAPI(a *App, api huma.API) {
	b := a.base()
	harness.RegisterCoreAPI(api, harness.CoreAPIOptions{
		Base: b, Change: a.change, CheckAgentAction: true, RegisterRevision: true, SkipState: true,
		ActionForbiddenMsg: "Действие доступно только оператору.",
	})
	huma.Register(api, huma.Operation{
		OperationID: "test-get-state", Method: http.MethodGet, Path: "/api/state",
	}, func(ctx context.Context, _ *struct{}) (*struct{ Body StateSnapshot }, error) {
		raw, err := b.ReadRawState(ctx)
		if err != nil {
			return nil, deskkit.MapAPIError(err)
		}
		if deskkit.PrincipalFromContext(ctx).IsAgent() {
			if raw, err = harness.FilterStateForAgent(raw); err != nil {
				return nil, deskkit.MapAPIError(err)
			}
		}
		if annotated, err := a.coordination().CoordinatorEngine().AnnotateTaskPriorities(raw); err == nil {
			raw = annotated
		}
		return &struct{ Body StateSnapshot }{Body: StateSnapshot{Data: raw, Project: a.project, Repos: a.repos}}, nil
	})
}

func boolPtr(v bool) *bool    { return &v }
func intPtr(v int) *int       { return &v }
func strPtr(v string) *string { return &v }

type mergeFixture struct {
	t *testing.T
	client
	app *App
}

func newMergeFixture(t *testing.T) *mergeFixture {
	t.Helper()
	t.Setenv("VRN_OV_HUB_REPO", "")
	a := featureProject(t, "")
	root := a.repos[a.project].Path
	desktest.RunGit(t, root, "commit", "--allow-empty", "-m", "test: baseline")
	desktest.RunGit(t, root, "switch", "-c", "feat/one")
	h := a.Handler(testHost)
	f := &mergeFixture{t: t, client: client{Client: harness.Client{Handler: h}, handler: h}, app: a}
	f.read(t)
	return f
}

func operatorCookieForHandler(h http.Handler, host string) *http.Cookie {
	return harness.OperatorCookie(h, host)
}

func postFeature(h http.Handler, cmd Command) *httptest.ResponseRecorder {
	return harness.PostFeature(h, cmd)
}

func acceptedAction(t *testing.T, rec *httptest.ResponseRecorder) transaction.Result {
	t.Helper()
	res, err := harness.DecodeActionResult(rec)
	if err != nil {
		t.Fatal(err)
	}
	return res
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
	rdr, err := harness.MarshalJSONBody(body)
	if err != nil {
		t.Fatal(err)
	}
	return harness.SendJSON(f.handler, testHost, method, path, rdr, body != nil, func(req *http.Request) {
		req.Header.Del("Origin")
		if asAgent {
			req.Header.Set("X-VRN-Actor", "agent")
		} else {
			req.Header.Set("Authorization", "Bearer "+f.app.OperatorToken())
		}
	})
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
