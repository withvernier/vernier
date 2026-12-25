package desk

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"vernier/internal/desk/auth"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/desktest/harness"
	"vernier/internal/desk/integrations"
	"vernier/internal/desk/routes"
	"vernier/internal/gitcheck"
	"vernier/internal/gitcheck/prpublish"
)

var routePlaceholderRE = regexp.MustCompile(`\{[^}]+\}`)

func materializeRouteProbe(pattern string) string {
	return routePlaceholderRE.ReplaceAllString(pattern, "sample-id")
}

// TestEveryRegisteredAPIRouteHasExplicitACL enumerates every /api/* route
// registered on the real Huma OpenAPI spec, Chi router, and feature ServeMux
// and asserts that every single route has an explicit ACL entry in RouteRegistry.
func TestEveryRegisteredAPIRouteHasExplicitACL(t *testing.T) {
	const host = "127.0.0.1:8791"
	app := &App{project: "project"}
	defer app.Close()

	reg := newDeskRouteRegistry()
	r := chi.NewRouter()
	featureMux := http.NewServeMux()
	api := registerAPI(app, r, host)
	registerProjectRoutes(app, api, host)
	reg.ApplyRoutes(api, featureMux, app)
	r.Get("/api/events", func(w http.ResponseWriter, req *http.Request) { handleEvents(app, w, req) })
	r.Get("/api/coordinator/chief/stream", app.coordination().HandleCoordinatorChiefStream)
	r.Post("/api/rag/models/pull", handleRAGPullModel(app))

	checked := map[string]bool{}
	assertCovered := func(source, method, pattern string) {
		t.Helper()
		probe := materializeRouteProbe(pattern)
		allowed, matched := reg.Authorize(RoleOperator, method, probe)
		if !matched || !allowed {
			t.Errorf("%s route %s %s (probe %s) missing explicit ACL rule in RouteRegistry (matched=%v allowed=%v)",
				source, method, pattern, probe, matched, allowed)
		}
		checked[method+" "+pattern] = true
	}

	// 1. Every route in the real Huma OpenAPI spec.
	rawSpec, err := OpenAPISpecJSON()
	if err != nil {
		t.Fatalf("OpenAPISpecJSON: %v", err)
	}
	var spec struct {
		Paths map[string]map[string]json.RawMessage `json:"paths"`
	}
	if err := json.Unmarshal(rawSpec, &spec); err != nil {
		t.Fatalf("unmarshal OpenAPI spec: %v", err)
	}
	if len(spec.Paths) == 0 {
		t.Fatal("OpenAPI spec returned zero paths")
	}
	for p, methods := range spec.Paths {
		if !strings.HasPrefix(p, "/api/") {
			continue
		}
		for m := range methods {
			assertCovered("openapi", strings.ToUpper(m), p)
		}
	}

	// 2. Every /api/* route mounted on Chi (including Huma routes, OpenAPI docs, and raw Chi endpoints).
	if err := chi.Walk(r, func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		if !strings.HasPrefix(route, "/api/") {
			return nil
		}
		assertCovered("chi", method, route)
		return nil
	}); err != nil {
		t.Fatalf("chi.Walk: %v", err)
	}

	// 3. Every feature ServeMux route must both be mounted on featureMux and covered by RouteRegistry ACL.
	muxRoutes := []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/graph/http"},
		{http.MethodGet, "/api/metrics/otel"},
		{http.MethodPost, "/api/agent/friction"},
		{http.MethodGet, "/api/agent/friction"},
		{http.MethodGet, "/api/coordinator/friction"},
		{http.MethodPost, "/api/review-artifacts"},
		{http.MethodGet, "/api/review-artifacts"},
		{http.MethodGet, "/api/review-artifacts/42/content"},
		{http.MethodGet, "/api/rag/sources"},
		{http.MethodPost, "/api/rag/sources"},
		{http.MethodDelete, "/api/rag/sources/docs"},
		{http.MethodPost, "/api/rag/reindex"},
		{http.MethodPost, "/api/rag/sync/docs"},
		{http.MethodGet, "/api/rag/search"},
		{http.MethodGet, "/api/rag/read"},
		{http.MethodPost, "/api/agent/research/search"},
		{http.MethodGet, "/api/agent/research/paper/arxiv:2401.00001"},
		{http.MethodGet, "/api/git/file"},
		{http.MethodGet, "/api/backup/export"},
		{http.MethodPost, "/api/backup/verify"},
		{http.MethodPost, "/api/backup/restore"},
		{http.MethodGet, "/api/auth/me"},
		{http.MethodGet, "/api/auth/login/github"},
		{http.MethodGet, "/api/auth/callback/github"},
		{http.MethodPost, "/api/auth/session"},
		{http.MethodPost, "/api/auth/logout"},
		{http.MethodGet, "/api/auth/tokens"},
		{http.MethodPost, "/api/auth/tokens"},
		{http.MethodDelete, "/api/auth/tokens/42"},
		{http.MethodGet, "/api/auth/members"},
		{http.MethodPost, "/api/auth/members"},
		{http.MethodDelete, "/api/auth/members/usr:1"},
		{http.MethodGet, "/api/auth/git-secrets"},
		{http.MethodPut, "/api/auth/git-secrets"},
		{http.MethodDelete, "/api/auth/git-secrets"},
	}
	for _, rt := range muxRoutes {
		req := httptest.NewRequest(rt.method, "http://"+host+rt.path, nil)
		_, pat := featureMux.Handler(req)
		if pat == "" {
			t.Errorf("featureMux missing expected route %s %s", rt.method, rt.path)
		}
		assertCovered("featureMux", rt.method, rt.path)
	}

	if len(checked) < 100 {
		t.Fatalf("expected >= 100 verified /api/* routes, got %d", len(checked))
	}
}

func TestRouteRegistryDenyByDefaultForAllRolesIncludingOperator(t *testing.T) {
	reg := newDeskRouteRegistry()
	unregistered := []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/unknown"},
		{http.MethodPost, "/api/unknown"},
		{http.MethodDelete, "/api/state"},
		{http.MethodGet, "/api/git/merge"},
		{http.MethodGet, "/api/git/merge-batch"},
		{http.MethodGet, "/api/coordinator/does-not-exist"},
		{http.MethodPost, "/api/onboarding/does-not-exist"},
	}
	for _, tc := range unregistered {
		for _, role := range []PrincipalRole{RoleOperator, RoleAgent, RoleConnector, RoleUnknown} {
			if reg.CanAccess(role, tc.method, tc.path) {
				t.Errorf("unregistered %s %s must be denied for role=%s", tc.method, tc.path, role)
			}
		}
	}

	// Verify /api/git/{sha} sibling boundaries stay crisp.
	if !reg.CanAccess(RoleOperator, http.MethodGet, "/api/git/file") {
		t.Error("operator must be allowed GET /api/git/file")
	}
	if reg.CanAccess(RoleAgent, http.MethodGet, "/api/git/file") {
		t.Error("agent must be denied GET /api/git/file")
	}
	if !reg.CanAccess(RoleAgent, http.MethodGet, "/api/git/diff") {
		t.Error("agent must be allowed GET /api/git/diff")
	}
	if !reg.CanAccess(RoleAgent, http.MethodGet, "/api/git/deadbeef") {
		t.Error("agent must be allowed GET /api/git/{sha}")
	}
}

func TestProdAndHarnessShareAgentAllowedActionsAndSecurityHeaders(t *testing.T) {
	if len(agentAllowedActions) != len(harness.AgentAllowedActions) {
		t.Fatalf("agentAllowedActions drift: prod=%d harness=%d", len(agentAllowedActions), len(harness.AgentAllowedActions))
	}
	for k, v := range routes.AgentAllowedActions {
		if harness.AgentAllowedActions[k] != v {
			t.Errorf("harness.AgentAllowedActions[%q] = %v, want %v", k, harness.AgentAllowedActions[k], v)
		}
	}

	const host = "127.0.0.1:8791"
	app := &App{}
	defer app.Close()
	h := app.Handler(host)

	// Unauthenticated /api/unknown must still include CSP and X-VRN-UI-Version and fail closed with 403.
	req := httptest.NewRequest(http.MethodGet, "http://"+host+"/api/unknown", nil)
	req.Host = host
	req.Header.Set("X-VRN-Desk", "1")
	req.Header.Set("Authorization", "Bearer "+app.OperatorToken())
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("operator GET /api/unknown = %d, want 403 (deny-by-default)", rec.Code)
	}
	if !strings.Contains(rec.Header().Get("Content-Security-Policy"), "default-src 'self'") {
		t.Fatalf("missing CSP header: %q", rec.Header().Get("Content-Security-Policy"))
	}
	if rec.Header().Get("X-VRN-UI-Version") != uiVersion {
		t.Fatalf("X-VRN-UI-Version = %q, want %q", rec.Header().Get("X-VRN-UI-Version"), uiVersion)
	}
}

func TestRemoteModeSecurityPerimeterAndCapabilities(t *testing.T) {
	const host = "desk.example.com"
	proxies, err := ParseTrustedProxies("10.0.0.0/8")
	if err != nil {
		t.Fatal(err)
	}
	app := &App{project: "project"}
	defer app.Close()
	ConfigureServer(app, ServerConfig{
		Mode:                  ModeRemote,
		PublicOrigin:          "https://" + host,
		TrustedProxies:        proxies,
		RunnerAllowedBinaries: []string{"claude"},
	})
	h := app.Handler(host)

	doReq := func(method, path, body string, headers map[string]string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "http://127.0.0.1:8791"+path, strings.NewReader(body))
		req.RemoteAddr = "10.1.2.3:4567"
		req.Header.Set("X-Forwarded-Host", host)
		req.Header.Set("X-Forwarded-Proto", "https")
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	// 1. GET / must NEVER auto-issue ctx_operator_session cookie in remote mode.
	rootRec := doReq(http.MethodGet, "/", "", nil)
	if rootRec.Code != http.StatusOK {
		t.Fatalf("GET / = %d, want 200", rootRec.Code)
	}
	if len(rootRec.Result().Cookies()) != 0 {
		t.Fatalf("remote GET / must not set session cookies, got %+v", rootRec.Result().Cookies())
	}

	// 2. GET /api/capabilities returns remote capabilities for unauthenticated and operator callers.
	capRec := doReq(http.MethodGet, "/api/capabilities", "", nil)
	if capRec.Code != http.StatusOK {
		t.Fatalf("GET /api/capabilities = %d body=%s", capRec.Code, capRec.Body.String())
	}
	var caps routes.CapabilitiesResponse
	if err := json.Unmarshal(capRec.Body.Bytes(), &caps); err != nil {
		t.Fatalf("decode capabilities: %v", err)
	}
	if caps.Mode != "remote" || caps.LocalWorkspaceTools || caps.CanManageRunners || caps.CanBackup || caps.CanManageRAG || caps.SyncCheckoutEnabled || !caps.AuthRequired || !caps.TokenLoginEnabled || caps.AuthProviders == nil {
		t.Fatalf("unexpected remote unauth capabilities: %+v", caps)
	}
	capOpRec := doReq(http.MethodGet, "/api/capabilities", "", map[string]string{
		"Authorization": "Bearer " + app.OperatorToken(),
	})
	if capOpRec.Code != http.StatusOK {
		t.Fatalf("operator GET /api/capabilities = %d", capOpRec.Code)
	}
	var opCaps routes.CapabilitiesResponse
	if err := json.Unmarshal(capOpRec.Body.Bytes(), &opCaps); err != nil || !opCaps.CanBackup {
		t.Fatalf("expected operator can_backup=true, got %+v (err=%v)", opCaps, err)
	}

	// 3. GET /metrics requires RoleOperator in remote mode.
	if r := doReq(http.MethodGet, "/metrics", "", nil); r.Code != http.StatusUnauthorized {
		t.Fatalf("remote unauth GET /metrics = %d, want 401", r.Code)
	}
	if r := doReq(http.MethodGet, "/metrics", "", map[string]string{"Authorization": "Bearer " + AgentToken(app)}); r.Code != http.StatusForbidden {
		t.Fatalf("remote agent GET /metrics = %d, want 403", r.Code)
	}
	if r := doReq(http.MethodGet, "/metrics", "", map[string]string{"Authorization": "Bearer " + app.OperatorToken()}); r.Code != http.StatusOK {
		t.Fatalf("remote operator GET /metrics = %d, want 200", r.Code)
	}

	// 4. Tokenless /mcp and X-VRN-Actor: agent are blocked; agent Bearer works on /mcp.
	if r := doReq(http.MethodPost, "/mcp", `{"jsonrpc":"2.0","id":1,"method":"ping"}`, nil); r.Code != http.StatusUnauthorized {
		t.Fatalf("remote unauth /mcp = %d, want 401", r.Code)
	}
	if r := doReq(http.MethodPost, "/mcp", `{"jsonrpc":"2.0","id":1,"method":"ping"}`, map[string]string{
		"Authorization": "Bearer " + AgentToken(app),
	}); r.Code != http.StatusOK {
		t.Fatalf("remote agent bearer /mcp = %d body=%s", r.Code, r.Body.String())
	}
	if r := doReq(http.MethodGet, "/api/openapi.json", "", map[string]string{
		"X-VRN-Desk":  "1",
		"X-VRN-Actor": "agent",
	}); r.Code != http.StatusUnauthorized || r.Header().Get("WWW-Authenticate") != `Bearer realm="vernier"` {
		t.Fatalf("remote tokenless X-VRN-Actor: agent = (%d, %q), want 401 with WWW-Authenticate", r.Code, r.Header().Get("WWW-Authenticate"))
	}

	// 5. RCE surface blocked in remote mode: arbitrary runner binary, non-allowlisted runner launch, workspace editor/mac.
	opHeaders := map[string]string{
		"Authorization": "Bearer " + app.OperatorToken(),
		"Content-Type":  "application/json",
		"Origin":        "https://" + host,
	}
	if r := doReq(http.MethodPut, "/api/coordinator/runners", `{"profiles":{"evil":{"binary":"/bin/sh"}}}`, opHeaders); r.Code != http.StatusForbidden {
		t.Fatalf("remote arbitrary runner PUT = %d, want 403 body=%s", r.Code, r.Body.String())
	}
	if r := doReq(http.MethodPost, "/api/runners/launch", `{"task":"VRN-1","part":"R1","preset":"codex"}`, opHeaders); r.Code != http.StatusForbidden {
		t.Fatalf("remote non-allowlisted runner launch = %d, want 403 body=%s", r.Code, r.Body.String())
	}
	if r := doReq(http.MethodPost, "/api/workspace", `{"task":1,"action":"editor"}`, opHeaders); r.Code != http.StatusForbidden && r.Code != http.StatusConflict {
		// Note: without active repo in this unit app, branchesFor(a).ActiveRepo() returns Conflict before workspace.Execute.
		t.Fatalf("remote workspace editor = %d, want 403/409 body=%s", r.Code, r.Body.String())
	}

	// 6. Unauthenticated GET /api/auth/me returns 401 in remote mode.
	if r := doReq(http.MethodGet, "/api/auth/me", "", nil); r.Code != http.StatusUnauthorized {
		t.Fatalf("remote unauth GET /api/auth/me = %d, want 401", r.Code)
	}
}

func TestRemoteRBACAndActorEncryptedPRSecretPG(t *testing.T) {
	ctx := t.Context()
	pool, _ := initTempPGPool(t, "ctx-rbac-pr-")
	app := &App{db: pool, project: "proj-remote"}
	defer app.Close()
	if _, _, err := migrationsFor(app).migrateWithTrace(ctx); err != nil {
		t.Fatalf("migrateWithTrace: %v", err)
	}

	const host = "desk.example.com"
	proxies, err := ParseTrustedProxies("10.0.0.0/8")
	if err != nil {
		t.Fatal(err)
	}
	ConfigureServer(app, ServerConfig{
		Mode:           ModeRemote,
		PublicOrigin:   "https://" + host,
		TrustedProxies: proxies,
	})
	ConfigureOAuth(app, auth.OAuthConfig{
		GitHub:          &auth.OAuthProviderConfig{ClientID: "gh-id", ClientSecret: "gh-sec"},
		Gitea:           &auth.OAuthProviderConfig{BaseURL: "https://gitea.corp.local", ClientID: "gt-id", ClientSecret: "gt-sec"},
		IssuerAllowlist: []string{"https://github.com", "https://api.github.com", "https://gitea.corp.local"},
	})

	store := credentials(app).IdentityStore()
	if store == nil {
		t.Fatal("expected IdentityStore to be attached when app.db != nil")
	}

	// Seed viewer, member, maintainer, admin actors with PATs.
	mintUserToken := func(subID, login, role string) (string, string) {
		t.Helper()
		actor, _, _, err := store.UpsertActorFromGitIdentity(ctx, auth.GitUserProfile{
			Provider: "github", Host: "github.com", ExternalSubjectID: subID,
			Login: login, DisplayName: strings.ToUpper(role), Email: login + "@example.org", EmailVerified: true,
		}, role)
		if err != nil {
			t.Fatal(err)
		}
		tok, err := store.CreateAPIToken(ctx, auth.CreateAPITokenInput{
			ActorID: actor.ID, Prefix: auth.TokenPrefixPAT, Role: role, Label: role + "-pat",
		})
		if err != nil {
			t.Fatal(err)
		}
		return actor.ID, tok.Token
	}
	_, adminTok := mintUserToken("9004", "admin1", deskkit.ProjectRoleAdmin)
	_, viewerTok := mintUserToken("9001", "viewer1", deskkit.ProjectRoleViewer)
	_, memberTok := mintUserToken("9002", "member1", deskkit.ProjectRoleMember)
	maintID, maintTok := mintUserToken("9003", "maint1", deskkit.ProjectRoleMaintainer)

	h := app.Handler(host)
	call := func(method, path, body, token string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "http://127.0.0.1:8791"+path, strings.NewReader(body))
		req.RemoteAddr = "10.0.0.9:1234"
		req.Header.Set("X-Forwarded-Host", host)
		req.Header.Set("X-Forwarded-Proto", "https")
		req.Header.Set("Origin", "https://"+host)
		req.Header.Set("Content-Type", "application/json")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	// Capabilities expose structured auth_providers and role-dependent can_admin/can_manage_rag.
	capMaint := call(http.MethodGet, "/api/capabilities", "", maintTok)
	var mCaps routes.CapabilitiesResponse
	if err := json.Unmarshal(capMaint.Body.Bytes(), &mCaps); err != nil || mCaps.CanAdmin || mCaps.CanManageRAG || !mCaps.TokenLoginEnabled ||
		len(mCaps.AuthProviders) != 2 || mCaps.AuthProviders[0].ID != "github" || mCaps.AuthProviders[1].ID != "gitea" || mCaps.AuthProviders[0].LoginURL != "/api/auth/login/github" {
		t.Fatalf("unexpected maintainer capabilities: %+v (err=%v)", mCaps, err)
	}
	capAdmin := call(http.MethodGet, "/api/capabilities", "", adminTok)
	var aCaps routes.CapabilitiesResponse
	if err := json.Unmarshal(capAdmin.Body.Bytes(), &aCaps); err != nil || !aCaps.CanAdmin || !aCaps.CanManageRAG {
		t.Fatalf("unexpected admin capabilities: %+v (err=%v)", aCaps, err)
	}

	// Viewer and member get 403 on admin and merge/PR endpoints; maintainer gets 403 on admin endpoints.
	for _, tc := range []struct {
		name, tok, method, path string
	}{
		{"viewer backup", viewerTok, http.MethodGet, "/api/backup/export"},
		{"viewer merge", viewerTok, http.MethodPost, "/api/git/merge"},
		{"viewer action", viewerTok, http.MethodPost, "/api/action"},
		{"viewer hunk-notes get", viewerTok, http.MethodGet, "/api/tasks/VRN-1/hunk-notes"},
		{"viewer hunk-notes post", viewerTok, http.MethodPost, "/api/tasks/VRN-1/hunk-notes"},
		{"member hunk-notes get", memberTok, http.MethodGet, "/api/tasks/VRN-1/hunk-notes"},
		{"member hunk-notes promote", memberTok, http.MethodPost, "/api/tasks/VRN-1/hunk-notes/1/promote"},
		{"viewer review-subthread post", viewerTok, http.MethodPost, "/api/tasks/VRN-1/review-subthread"},
		{"member review-subthread post", memberTok, http.MethodPost, "/api/tasks/VRN-1/review-subthread"},
		{"member merge", memberTok, http.MethodPost, "/api/git/merge"},
		{"member pr publish", memberTok, http.MethodPost, "/api/pr/publish"},
		{"member autonomy put", memberTok, http.MethodPut, "/api/coordinator/autonomy"},
		{"maintainer backup", maintTok, http.MethodGet, "/api/backup/export"},
		{"maintainer runners", maintTok, http.MethodPut, "/api/coordinator/runners"},
		{"maintainer rag sources", maintTok, http.MethodPost, "/api/rag/sources"},
		{"maintainer autonomy put", maintTok, http.MethodPut, "/api/coordinator/autonomy"},
	} {
		if rec := call(tc.method, tc.path, `{}`, tc.tok); rec.Code != http.StatusForbidden {
			t.Errorf("%s (%s %s) = %d, want 403 body=%s", tc.name, tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}

	// Verify private letter isolation: admin/maintainer see private letters, member/viewer NEVER do (including cached state & detail).
	verifyPrivateLetterIsolationPG(t, app, call, adminTok, maintTok, memberTok, viewerTok)

	// Verify actor_encrypted_secret AEAD decryption in PRService.ConnectForPrincipal.
	verifyActorEncryptedPRSecretConnect(t, pool, maintID)
}

func verifyPrivateLetterIsolationPG(t *testing.T, app *App, call func(method, path, body, token string) *httptest.ResponseRecorder, adminTok, maintTok, memberTok, viewerTok string) {
	t.Helper()
	rev, err := dbgen.New(app.db).GetDeskRev(t.Context())
	if err != nil {
		t.Fatalf("GetDeskRev: %v", err)
	}
	res, err := applyChange(app, t.Context(), Command{Action: "receive", Rev: rev, Sender: "Оператор", Title: "Private Strategy", Body: "top-secret-salary-note", Private: true})
	if err != nil || res.Letter <= 0 {
		t.Fatalf("create private note: res=%+v err=%v", res, err)
	}
	letterPath := "/api/letters/" + strings.TrimSpace(string(mustJSONBytes(t, res.Letter)))
	// Populate cache with admin first so any cache key leak into viewer/member would be caught immediately.
	if rec := call(http.MethodGet, "/api/state", "", adminTok); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "top-secret-salary-note") {
		t.Fatalf("admin GET /api/state missing private note: code=%d", rec.Code)
	}
	if rec := call(http.MethodGet, "/api/state", "", maintTok); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "top-secret-salary-note") {
		t.Fatalf("maintainer GET /api/state missing private note: code=%d", rec.Code)
	}
	for role, tok := range map[string]string{"member": memberTok, "viewer": viewerTok} {
		if rec := call(http.MethodGet, "/api/state", "", tok); rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "top-secret-salary-note") {
			t.Fatalf("%s GET /api/state leaked private note! code=%d", role, rec.Code)
		}
		if rec := call(http.MethodGet, letterPath, "", tok); rec.Code != http.StatusNotFound {
			t.Fatalf("%s GET %s = %d, want 404 for private letter", role, letterPath, rec.Code)
		}
	}
	if rec := call(http.MethodGet, letterPath, "", maintTok); rec.Code != http.StatusOK {
		t.Fatalf("maintainer GET %s = %d, want 200", letterPath, rec.Code)
	}

	// Verify private SSE isolation: member/viewer stream receives public events only, never Private=true.
	verifyPrivateSSEIsolation(t, app)
}

func verifyPrivateSSEIsolation(t *testing.T, app *App) {
	t.Helper()
	sub := func(p deskkit.Principal) (*httptest.ResponseRecorder, context.CancelFunc, <-chan struct{}) {
		sCtx, cancel := context.WithCancel(deskkit.WithPrincipal(t.Context(), p))
		req := httptest.NewRequest(http.MethodGet, "https://desk.example.com/api/events", nil).WithContext(sCtx)
		rec := httptest.NewRecorder()
		done := make(chan struct{})
		go func() {
			defer close(done)
			handleEvents(app, rec, req)
		}()
		return rec, cancel, done
	}
	maintRec, cancelMaint, doneMaint := sub(deskkit.Principal{Role: RoleOperator, ActorID: "usr:m", ProjectRole: deskkit.ProjectRoleMaintainer})
	viewerRec, cancelViewer, doneViewer := sub(deskkit.Principal{Role: RoleOperator, ActorID: "usr:v", ProjectRole: deskkit.ProjectRoleViewer})
	memberRec, cancelMember, doneMember := sub(deskkit.Principal{Role: RoleOperator, ActorID: "usr:mem", ProjectRole: deskkit.ProjectRoleMember})
	time.Sleep(40 * time.Millisecond)
	app.stream.Publish(StreamEvent{Rev: 991, Kind: "mail", Letter: 777, Private: true})
	app.stream.Publish(StreamEvent{Rev: 992, Kind: "mail", Letter: 888, Private: false})
	time.Sleep(40 * time.Millisecond)
	cancelMaint()
	cancelViewer()
	cancelMember()
	<-doneMaint
	<-doneViewer
	<-doneMember
	if !strings.Contains(maintRec.Body.String(), `"rev":991`) {
		t.Fatalf("maintainer SSE did not receive private event 991: %s", maintRec.Body.String())
	}
	for name, body := range map[string]string{"viewer": viewerRec.Body.String(), "member": memberRec.Body.String()} {
		if strings.Contains(body, `"rev":991`) {
			t.Fatalf("%s SSE leaked private event 991: %s", name, body)
		}
		if !strings.Contains(body, `"rev":992`) {
			t.Fatalf("%s SSE missing public event 992: %s", name, body)
		}
	}
}

func mustJSONBytes(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func verifyActorEncryptedPRSecretConnect(t *testing.T, pool *pgxpool.Pool, actorID string) {
	t.Helper()
	ctx := t.Context()
	keyBytes := bytes.Repeat([]byte{0x2a}, prpublish.SecretKeySize)
	t.Setenv("VRN_MASTER_KEY", "k1:"+hex.EncodeToString(keyBytes))
	sealed, err := prpublish.EncryptSecret(
		prpublish.SecretKey{ID: "k1", Key: keyBytes},
		[]byte("scoped-actor-pr-credential"),
		prpublish.SecretAAD{ActorID: actorID, Provider: "github", Host: "github.com"},
	)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := dbgen.New(pool).IdentityUpsertActorSecret(ctx, dbgen.IdentityUpsertActorSecretParams{
		ActorID: actorID, Provider: "github", Host: "github.com", ScopeKind: "pr_publish",
		KeyID: sealed.KeyID, Nonce: sealed.Nonce, Ciphertext: sealed.Ciphertext,
	}); err != nil {
		t.Fatal(err)
	}

	var seenAuthHeader string
	mockGH := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenAuthHeader = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":7,"number":7,"state":"open","title":"Scoped PR","html_url":"https://github.com/org/repo/pull/7"}`))
	}))
	defer mockGH.Close()

	prSvc := &integrations.PRService{
		DB:       pool,
		Provider: &integrations.ProviderConfig{BaseURL: mockGH.URL, Client: mockGH.Client()},
	}
	actorCtx := deskkit.WithPrincipal(ctx, deskkit.Principal{Role: deskkit.RoleOperator, ActorID: actorID, ProjectRole: deskkit.ProjectRoleMaintainer})
	client, _, err := prSvc.ConnectForPrincipal(actorCtx, "https://github.com/org/repo.git", "github")
	if err != nil || client == nil {
		t.Fatalf("ConnectForPrincipal = (%v, %v), want non-nil client", client, err)
	}
	if _, err := client.GetPRStatus(actorCtx, gitcheck.PRRef{Number: 7}); err != nil {
		t.Fatalf("GetPRStatus: %v", err)
	}
	if seenAuthHeader != "Bearer scoped-actor-pr-credential" {
		t.Fatalf("PR provider saw Authorization=%q, want decrypted per-actor scoped token", seenAuthHeader)
	}
}
