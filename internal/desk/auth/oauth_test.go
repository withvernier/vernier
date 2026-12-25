package auth

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/desktest"
	"vernier/internal/desk/pgops"
)

func openAuthTestPG(t *testing.T) *pgxpool.Pool {
	t.Helper()
	desktest.RequirePG(t)
	ctx := t.Context()
	res, err := pgops.ResolveLocal(ctx)
	if err != nil {
		t.Fatalf("resolve local PG17: %v", err)
	}
	dir := desktest.TempDeskDir(t, "vrn-auth-pg-")
	pgData := filepath.Join(dir, "postgres")
	if err := pgops.InitLocal(ctx, res.BinDir, pgData, false); err != nil {
		t.Fatalf("init local PG17: %v", err)
	}
	conf, err := os.OpenFile(filepath.Join(pgData, "postgresql.conf"), os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	_, writeErr := fmt.Fprintf(conf, "\nlisten_addresses = ''\nunix_socket_directories = '%s'\nunix_socket_permissions = 0700\nmax_connections = 14\nshared_buffers = '16MB'\n", dir)
	_ = conf.Close()
	if writeErr != nil {
		t.Fatal(writeErr)
	}
	stopPG, err := pgops.EnsureLocalRunning(ctx, res.BinDir, dir, pgData)
	if err != nil {
		t.Fatalf("start local PG17: %v", err)
	}
	t.Cleanup(stopPG)

	cfg, err := pgxpool.ParseConfig("user=ctx_local dbname=postgres sslmode=disable port=5432")
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.Host, cfg.ConnConfig.Fallbacks = dir, nil
	cfg.ConnConfig.RuntimeParams = map[string]string{"search_path": "ctx_next,pg_catalog", "statement_timeout": "6000", "jit": "off"}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)

	root := desktest.ModuleRoot(t)
	for _, rel := range []string{
		"internal/desk/sql/schema/schema.sql",
		"internal/desk/sql/schema/tables.sql",
		"internal/desk/sql/schema/extensions.sql",
		"internal/desk/sql/migrations/extra/044_multi_user_git_identity_and_sessions.sql",
	} {
		raw, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		tx, err := pool.Begin(ctx)
		if err != nil {
			t.Fatalf("begin for %s: %v", rel, err)
		}
		if _, err := tx.Exec(ctx, string(raw)); err != nil {
			_ = tx.Rollback(ctx)
			t.Fatalf("exec %s: %v", rel, err)
		}
		if err := tx.Commit(ctx); err != nil {
			t.Fatalf("commit %s: %v", rel, err)
		}
	}
	return pool
}

func TestPrincipalHelpersLocalAndRemote(t *testing.T) {
	localOp := deskkit.Principal{Role: deskkit.RoleOperator, ID: "operator:session"}
	if localOp.CommandActor() != "developer" || !localOp.CanAdmin() || !localOp.CanReviewOrMerge() || localOp.IsViewer() {
		t.Fatalf("local operator helpers broken: %+v", localOp)
	}

	cases := []struct {
		name      string
		p         deskkit.Principal
		wantActor string
		canAdmin  bool
		canReview bool
		isViewer  bool
	}{
		{
			name:      "remote admin",
			p:         deskkit.Principal{Role: deskkit.RoleOperator, ActorID: "usr:admin-1", ProjectRole: deskkit.ProjectRoleAdmin},
			wantActor: "usr:admin-1", canAdmin: true, canReview: true, isViewer: false,
		},
		{
			name:      "remote maintainer",
			p:         deskkit.Principal{Role: deskkit.RoleOperator, ActorID: "usr:maint-1", ProjectRole: deskkit.ProjectRoleMaintainer},
			wantActor: "usr:maint-1", canAdmin: false, canReview: true, isViewer: false,
		},
		{
			name:      "remote member",
			p:         deskkit.Principal{Role: deskkit.RoleOperator, ActorID: "usr:mem-1", ProjectRole: deskkit.ProjectRoleMember},
			wantActor: "usr:mem-1", canAdmin: false, canReview: false, isViewer: false,
		},
		{
			name:      "remote viewer",
			p:         deskkit.Principal{Role: deskkit.RoleOperator, ActorID: "usr:view-1", ProjectRole: deskkit.ProjectRoleViewer},
			wantActor: "usr:view-1", canAdmin: false, canReview: false, isViewer: true,
		},
		{
			name:      "remote user without project role fails closed",
			p:         deskkit.Principal{Role: deskkit.RoleOperator, ActorID: "usr:unmapped"},
			wantActor: "usr:unmapped", canAdmin: false, canReview: false, isViewer: true,
		},
		{
			name:      "agent with actor_id",
			p:         deskkit.Principal{Role: deskkit.RoleAgent, ActorID: "agent:ci-1"},
			wantActor: "agent:ci-1", canAdmin: false, canReview: false, isViewer: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.p.CommandActor(); got != tc.wantActor {
				t.Errorf("CommandActor() = %q, want %q", got, tc.wantActor)
			}
			if got := tc.p.CanAdmin(); got != tc.canAdmin {
				t.Errorf("CanAdmin() = %v, want %v", got, tc.canAdmin)
			}
			if got := tc.p.CanReviewOrMerge(); got != tc.canReview {
				t.Errorf("CanReviewOrMerge() = %v, want %v", got, tc.canReview)
			}
			if got := tc.p.IsViewer(); got != tc.isViewer {
				t.Errorf("IsViewer() = %v, want %v", got, tc.isViewer)
			}
		})
	}
}

func TestOAuthConfigScopesAllowlistAndRedirects(t *testing.T) {
	cfg := OAuthConfig{
		GitHub: &OAuthProviderConfig{ClientID: "gh-id", ClientSecret: "gh-sec"},
		GitLab: &OAuthProviderConfig{BaseURL: "https://gitlab.corp.local", ClientID: "gl-id", ClientSecret: "gl-sec"},
		Gitea:  &OAuthProviderConfig{BaseURL: "https://gitea.corp.local", ClientID: "gt-id", ClientSecret: "gt-sec"},
	}
	// Self-hosted GitLab and Gitea must be rejected without IssuerAllowlist.
	if enabled := cfg.EnabledProviders(); len(enabled) != 1 || enabled[0] != "github" {
		t.Fatalf("without allowlist enabled=%v, want [github]", enabled)
	}

	// Non-HTTPS issuer is rejected when AllowInsecureHTTPForTest is false.
	cfgHTTP := OAuthConfig{
		Gitea:           &OAuthProviderConfig{BaseURL: "http://gitea.corp.local", ClientID: "gt-id", ClientSecret: "gt-sec"},
		IssuerAllowlist: []string{"http://gitea.corp.local"},
	}
	if _, err := cfgHTTP.ResolveProvider("gitea"); err == nil {
		t.Fatal("expected HTTP oauth issuer to be rejected without AllowInsecureHTTPForTest")
	}

	// Allowlisted HTTPS self-hosted providers pass.
	cfg.IssuerAllowlist = []string{"https://github.com", "https://api.github.com", "https://gitlab.corp.local", "https://gitea.corp.local"}
	if enabled := cfg.EnabledProviders(); strings.Join(enabled, ",") != "github,gitlab,gitea" {
		t.Fatalf("allowlisted enabled=%v, want github,gitlab,gitea", enabled)
	}

	// Minimal identity scopes ONLY: never repo or write_repository.
	for _, name := range []string{"github", "gitlab", "gitea"} {
		p, err := cfg.ResolveProvider(name)
		if err != nil {
			t.Fatalf("ResolveProvider(%s): %v", name, err)
		}
		_, _, scopes := providerEndpoints(p)
		joined := strings.Join(scopes, " ")
		if strings.Contains(joined, "repo") || strings.Contains(joined, "write_repository") {
			t.Fatalf("provider %s requests forbidden broad scope: %q", name, joined)
		}
	}

	// Redirect target allowlist.
	for _, okTarget := range []string{"", "/", "/p/proj-1", NativeAuthCallbackURL} {
		if _, err := ValidateOAuthRedirectTarget(okTarget); err != nil {
			t.Errorf("ValidateOAuthRedirectTarget(%q) unexpectedly failed: %v", okTarget, err)
		}
	}
	for _, badTarget := range []string{"https://evil.example", "//evil.example/path", "javascript:alert(1)", "vernier://other-host"} {
		if _, err := ValidateOAuthRedirectTarget(badTarget); err == nil {
			t.Errorf("ValidateOAuthRedirectTarget(%q) unexpectedly succeeded", badTarget)
		}
	}
}

func newMockOAuthProviderServer(t *testing.T, login *string, subjectID int64, email string, emailVerified bool) (*httptest.Server, *string) {
	t.Helper()
	var seenVerifier string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/login/oauth/access_token", "/oauth/token":
			if err := r.ParseForm(); err != nil {
				http.Error(w, "bad form", http.StatusBadRequest)
				return
			}
			seenVerifier = r.FormValue("code_verifier")
			if r.FormValue("code") != "mock-auth-code" || len(seenVerifier) < 20 {
				http.Error(w, "invalid code or verifier", http.StatusBadRequest)
				return
			}
			deskkit.WriteJSON(w, http.StatusOK, map[string]any{"access_token": "mock-access-tok", "token_type": "bearer"})
		case "/user":
			deskkit.WriteJSON(w, http.StatusOK, map[string]any{
				"id":         subjectID,
				"login":      *login,
				"name":       "Alice Engineer",
				"email":      email,
				"avatar_url": "https://avatars.example/alice.png",
			})
		case "/user/emails":
			deskkit.WriteJSON(w, http.StatusOK, []map[string]any{
				{"email": email, "primary": true, "verified": emailVerified},
			})
		case "/api/v4/user":
			confirmedAt := ""
			if emailVerified {
				confirmedAt = "2026-01-01T00:00:00Z"
			}
			deskkit.WriteJSON(w, http.StatusOK, map[string]any{
				"id":           subjectID,
				"username":     *login,
				"name":         "GitLab User",
				"email":        email,
				"avatar_url":   "https://gitlab.example/avatar.png",
				"confirmed_at": confirmedAt,
			})
		case "/api/v1/user":
			deskkit.WriteJSON(w, http.StatusOK, map[string]any{
				"id":             subjectID,
				"login":          *login,
				"full_name":      "Gitea User",
				"email":          email,
				"avatar_url":     "https://gitea.example/avatar.png",
				"active":         true,
				"prohibit_login": false,
				"email_verified": emailVerified,
			})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &seenVerifier
}

func TestOAuthCallbackFlowSessionsTokensAndAuditPG(t *testing.T) {
	pool := openAuthTestPG(t)
	ctx := t.Context()

	ghLogin := "alice-old"
	ghSrv, ghVerifier := newMockOAuthProviderServer(t, &ghLogin, 10042, "alice@example.org", true)
	glOIDC := newOIDCTestIssuer(t)
	gtLogin := "bob-gitea"
	gtSrv, gtVerifier := newMockOAuthProviderServer(t, &gtLogin, 30077, "bob@example.org", true)

	var creds Credentials
	creds.EnsureAuth("")
	creds.SetServerConfig(ServerConfig{Mode: ModeRemote, PublicOrigin: "https://desk.example.com"})
	store := NewIdentityStore(pool, func() string { return "proj-alpha" })
	creds.SetIdentityStore(store)
	creds.SetOAuthConfig(OAuthConfig{
		GitHub:                   &OAuthProviderConfig{BaseURL: ghSrv.URL, APIBaseURL: ghSrv.URL, ClientID: "gh-id", ClientSecret: "gh-sec"},
		GitLab:                   &OAuthProviderConfig{BaseURL: glOIDC.server.URL, APIBaseURL: glOIDC.server.URL, ClientID: oidcClientID, ClientSecret: glOIDC.clientSecret},
		Gitea:                    &OAuthProviderConfig{BaseURL: gtSrv.URL, APIBaseURL: gtSrv.URL, ClientID: "gt-id", ClientSecret: "gt-sec"},
		IssuerAllowlist:          []string{ghSrv.URL, glOIDC.server.URL, gtSrv.URL},
		HTTPClient:               glOIDC.server.Client(),
		DefaultRole:              deskkit.ProjectRoleMaintainer,
		AllowInsecureHTTPForTest: true,
	})

	mux := http.NewServeMux()
	RegisterAuthMux(mux, &creds)
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := creds.ResolvePrincipal(r, "desk.example.com")
		mux.ServeHTTP(w, r.WithContext(deskkit.WithPrincipal(r.Context(), p)))
	})

	// 1. Unauthenticated GET /api/auth/me returns 401 in remote mode.
	meUnauth := httptest.NewRequest(http.MethodGet, "https://desk.example.com/api/auth/me", nil)
	recUnauth := httptest.NewRecorder()
	handler.ServeHTTP(recUnauth, meUnauth)
	if recUnauth.Code != http.StatusUnauthorized {
		t.Fatalf("unauth GET /api/auth/me = %d, want 401", recUnauth.Code)
	}
	// 2. Full GitHub OAuth login + PKCE S256 callback with native macOS redirect.
	sessionCookie, aliceActorID := runOAuthLoginFlow(t, handler, "github", NativeAuthCallbackURL, ghVerifier)
	if sessionCookie == nil || !sessionCookie.HttpOnly || !sessionCookie.Secure || sessionCookie.SameSite != http.SameSiteLaxMode {
		t.Fatalf("unexpected vrn_user_session cookie attributes: %+v", sessionCookie)
	}
	// 3. GET /api/auth/me with vrn_user_session returns authenticated profile.
	meReq := httptest.NewRequest(http.MethodGet, "https://desk.example.com/api/auth/me", nil)
	meReq.Header.Set("Sec-Fetch-Site", "same-origin")
	meReq.AddCookie(sessionCookie)
	meRec := httptest.NewRecorder()
	handler.ServeHTTP(meRec, meReq)
	if meRec.Code != http.StatusOK {
		t.Fatalf("authenticated GET /api/auth/me = %d body=%s", meRec.Code, meRec.Body.String())
	}
	var me AuthMeResponse
	if err := json.Unmarshal(meRec.Body.Bytes(), &me); err != nil {
		t.Fatal(err)
	}
	if !me.Authenticated || me.ActorID != aliceActorID || me.Login != "alice-old" || me.Email != "alice@example.org" || me.Provider != "github" ||
		me.GitName != "Alice Engineer" || me.GitEmail != "alice@example.org" || me.Role != "admin" || me.Mode != "remote" {
		t.Fatalf("unexpected /api/auth/me payload (first user must bootstrap admin): %+v", me)
	}
	// 4. Changing login at GitHub while keeping immutable numeric external_subject_id preserves the same actor_id.
	ghLogin = "alice-renamed"
	_, aliceAgainID := runOAuthLoginFlow(t, handler, "github", "/", ghVerifier)
	if aliceAgainID != aliceActorID {
		t.Fatalf("renamed login created new actor %q, want same %q", aliceAgainID, aliceActorID)
	}

	// 5. GitLab OIDC account with SAME unverified email must NOT auto-merge into Alice's actor.
	glKey := oidcTestKey(t)
	glQ, glStateCookie := startOIDCTestLogin(t, handler, glOIDC.server.URL)
	glClaims := oidcTestClaims(glOIDC.server.URL, glQ.Get("nonce"))
	glClaims["email"], glClaims["email_verified"], glClaims["preferred_username"] = "alice@example.org", false, "alice-gl"
	glOIDC.reply.Store(&oidcTestReply{challenge: glQ.Get("code_challenge"), keyID: "gl-k1", publicKey: &glKey.PublicKey, idToken: signOIDCTestToken(t, glKey, "gl-k1", glClaims)})
	glCB := oidcTestCallback(handler, glStateCookie, glQ.Get("state"))
	if glCB.Code != http.StatusFound || glCB.Header().Get("Location") != "/projects" {
		t.Fatalf("gitlab OIDC callback = %d loc=%q body=%s", glCB.Code, glCB.Header().Get("Location"), glCB.Body.String())
	}
	glCookie := oidcTestCookie(glCB, UserSessionCookieName)
	if glCookie == nil || !glCookie.HttpOnly || !glCookie.Secure || glCookie.SameSite != http.SameSiteLaxMode {
		t.Fatalf("unexpected gitlab session cookie: %+v", glCookie)
	}
	if glOIDC.exchanges.Load() != 1 {
		t.Fatalf("unexpected gitlab OIDC exchanges=%d", glOIDC.exchanges.Load())
	}
	if glOIDC.keyRequests.Load() != 1 {
		t.Fatalf("unexpected gitlab OIDC keyRequests=%d", glOIDC.keyRequests.Load())
	}
	glActorID := fetchOAuthActorID(t, handler, glCookie)
	if glActorID == "" {
		t.Fatal("empty gitlab actor_id")
	}
	if glActorID == aliceActorID {
		t.Fatalf("unverified GitLab email must never auto-merge with GitHub actor %q", aliceActorID)
	}
	// Gitea login also creates a distinct actor with DefaultRole (maintainer, since admin already exists).
	gtSessionCookie, gtActorID := runOAuthLoginFlow(t, handler, "gitea", "/", gtVerifier)
	if gtActorID == "" || gtActorID == aliceActorID || gtActorID == glActorID {
		t.Fatalf("unexpected gitea actor_id %q", gtActorID)
	}

	// 6. Tampered OAuth state must fail with 400.
	badCB := httptest.NewRequest(http.MethodGet, "https://desk.example.com/api/auth/callback/github?code=mock-auth-code&state=tampered", nil)
	badRec := httptest.NewRecorder()
	handler.ServeHTTP(badRec, badCB)
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("tampered callback = %d, want 400", badRec.Code)
	}
	// 7. Scoped API token CRUD + auth + privilege escalation block + revoke (using maintainer Gitea user).
	verifyTokenLifecycleHTTP(t, ctx, pool, handler, gtSessionCookie, gtActorID)
	// 8. Logout + audit log verification.
	verifyLogoutAndAuditLogPG(t, ctx, pool, handler, sessionCookie)
}
func verifyLogoutAndAuditLogPG(t *testing.T, ctx context.Context, pool *pgxpool.Pool, handler http.Handler, sessionCookie *http.Cookie) {
	t.Helper()
	logoutReq := httptest.NewRequest(http.MethodPost, "https://desk.example.com/api/auth/logout", nil)
	logoutReq.Header.Set("Sec-Fetch-Site", "same-origin")
	logoutReq.Header.Set("X-VRN-Desk", "1")
	logoutReq.AddCookie(sessionCookie)
	logoutRec := httptest.NewRecorder()
	handler.ServeHTTP(logoutRec, logoutReq)
	if logoutRec.Code != http.StatusOK {
		t.Fatalf("POST /api/auth/logout = %d body=%s", logoutRec.Code, logoutRec.Body.String())
	}
	meAfterLogout := httptest.NewRequest(http.MethodGet, "https://desk.example.com/api/auth/me", nil)
	meAfterLogout.Header.Set("Sec-Fetch-Site", "same-origin")
	meAfterLogout.AddCookie(sessionCookie)
	recAfterLogout := httptest.NewRecorder()
	handler.ServeHTTP(recAfterLogout, meAfterLogout)
	if recAfterLogout.Code != http.StatusUnauthorized {
		t.Fatalf("revoked session GET /api/auth/me = %d, want 401", recAfterLogout.Code)
	}

	auditRows, err := dbgen.New(pool).IdentityListRecentSecurityAuditLog(ctx, 50)
	if err != nil {
		t.Fatal(err)
	}
	seenActions := map[string]bool{}
	for _, row := range auditRows {
		seenActions[row.Action] = true
	}
	for _, required := range []string{"bootstrap_admin", "login", "token_created", "token_revoked", "logout"} {
		if !seenActions[required] {
			t.Errorf("missing %q event in security_audit_log (seen=%v)", required, seenActions)
		}
	}
}

func runOAuthLoginFlow(t *testing.T, h http.Handler, provider, redirect string, seenVerifier *string) (*http.Cookie, string) {
	t.Helper()
	loginURL := "https://desk.example.com/api/auth/login/" + provider
	if redirect == NativeAuthCallbackURL {
		loginURL += "?" + nativeLoginParams().Encode()
	} else if redirect != "" {
		loginURL += "?redirect=" + url.QueryEscape(redirect)
	}
	loginRec := httptest.NewRecorder()
	h.ServeHTTP(loginRec, httptest.NewRequest(http.MethodGet, loginURL, nil))
	if loginRec.Code != http.StatusFound {
		t.Fatalf("login %s = %d body=%s", provider, loginRec.Code, loginRec.Body.String())
	}
	loc, err := url.Parse(loginRec.Header().Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	if loc.Query().Get("code_challenge_method") != "S256" || loc.Query().Get("state") == "" || loc.Query().Get("nonce") == "" {
		t.Fatalf("missing PKCE/state/nonce in redirect %s", loc.String())
	}
	if strings.Contains(loc.Query().Get("scope"), "repo") {
		t.Fatalf("forbidden broad scope in login redirect: %q", loc.Query().Get("scope"))
	}
	stateCookie := oidcTestCookie(loginRec, OAuthStateCookieName)
	if stateCookie == nil {
		t.Fatalf("missing %s cookie", OAuthStateCookieName)
	}
	cbReq := httptest.NewRequest(http.MethodGet, "https://desk.example.com/api/auth/callback/"+provider+"?code=mock-auth-code&state="+url.QueryEscape(loc.Query().Get("state")), nil)
	cbReq.AddCookie(stateCookie)
	cbRec := httptest.NewRecorder()
	h.ServeHTTP(cbRec, cbReq)
	if cbRec.Code != http.StatusFound {
		t.Fatalf("callback %s = %d body=%s", provider, cbRec.Code, cbRec.Body.String())
	}
	wantRedirect := redirect
	if wantRedirect == "" {
		wantRedirect = "/"
	}
	gotLoc := cbRec.Header().Get("Location")
	var sessionCookie *http.Cookie
	if wantRedirect == NativeAuthCallbackURL {
		parsedLoc, parseErr := url.Parse(gotLoc)
		if parseErr != nil || parsedLoc.Scheme+"://"+parsedLoc.Host != NativeAuthCallbackURL {
			t.Fatalf("native callback redirect = %q, want %s?...", gotLoc, NativeAuthCallbackURL)
		}
		if parsedLoc.Query().Get("session_token") != "" || parsedLoc.Query().Get("cookie_name") != "" {
			t.Fatalf("native callback must not leak session token: %q", gotLoc)
		}
		code := parsedLoc.Query().Get("code")
		if code == "" || parsedLoc.Query().Get("state") != testNativeState {
			t.Fatalf("native callback invalid code/state: %q", gotLoc)
		}
		if oidcTestCookie(cbRec, UserSessionCookieName) != nil {
			t.Fatalf("native callback must not set %s before exchange", UserSessionCookieName)
		}
		exchRec := httptest.NewRecorder()
		h.ServeHTTP(exchRec, nativeExchangeRequest(nativeExchangeForm(code)))
		if exchRec.Code != http.StatusNoContent {
			t.Fatalf("native exchange %s = %d body=%s", provider, exchRec.Code, exchRec.Body.String())
		}
		sessionCookie = oidcTestCookie(exchRec, UserSessionCookieName)
	} else {
		sessionCookie = oidcTestCookie(cbRec, UserSessionCookieName)
		if gotLoc != wantRedirect || strings.Contains(gotLoc, "session_token") {
			t.Fatalf("callback redirect = %q, want %q without session_token", gotLoc, wantRedirect)
		}
	}
	if sessionCookie == nil {
		t.Fatalf("oauth %s did not set %s", provider, UserSessionCookieName)
	}
	if seenVerifier != nil && *seenVerifier != "" && ComputePKCEChallenge(*seenVerifier) != loc.Query().Get("code_challenge") {
		t.Fatalf("PKCE code_verifier does not match S256 code_challenge")
	}
	return sessionCookie, fetchOAuthActorID(t, h, sessionCookie)
}

func fetchOAuthActorID(t *testing.T, h http.Handler, sessionCookie *http.Cookie) string {
	t.Helper()
	if sessionCookie == nil {
		t.Fatalf("missing %s cookie", UserSessionCookieName)
	}
	meReq := httptest.NewRequest(http.MethodGet, "https://desk.example.com/api/auth/me", nil)
	meReq.Header.Set("Sec-Fetch-Site", "same-origin")
	meReq.AddCookie(sessionCookie)
	meRec := httptest.NewRecorder()
	h.ServeHTTP(meRec, meReq)
	if meRec.Code != http.StatusOK {
		t.Fatalf("me after login = %d body=%s", meRec.Code, meRec.Body.String())
	}
	var me AuthMeResponse
	if err := json.Unmarshal(meRec.Body.Bytes(), &me); err != nil {
		t.Fatal(err)
	}
	return me.ActorID
}

func verifyTokenLifecycleHTTP(t *testing.T, ctx context.Context, pool *pgxpool.Pool, h http.Handler, sessionCookie *http.Cookie, actorID string) {
	t.Helper()

	// Maintainer cannot mint an admin PAT (privilege escalation blocked).
	escReq := httptest.NewRequest(http.MethodPost, "https://desk.example.com/api/auth/tokens", strings.NewReader(`{"label":"esc","kind":"pat","role":"admin"}`))
	escReq.Header.Set("Sec-Fetch-Site", "same-origin")
	escReq.Header.Set("X-VRN-Desk", "1")
	escReq.AddCookie(sessionCookie)
	escRec := httptest.NewRecorder()
	h.ServeHTTP(escRec, escReq)
	if escRec.Code != http.StatusForbidden {
		t.Fatalf("maintainer minting admin PAT = %d, want 403", escRec.Code)
	}

	// Mint maintainer PAT scoped to proj-alpha.
	createReq := httptest.NewRequest(http.MethodPost, "https://desk.example.com/api/auth/tokens", strings.NewReader(`{"label":"cli-laptop","kind":"pat","role":"maintainer","project_ids":["proj-alpha"],"expires_in_days":7}`))
	createReq.Header.Set("Sec-Fetch-Site", "same-origin")
	createReq.Header.Set("X-VRN-Desk", "1")
	createReq.AddCookie(sessionCookie)
	createRec := httptest.NewRecorder()
	h.ServeHTTP(createRec, createReq)
	if createRec.Code != http.StatusCreated {
		t.Fatalf("POST /api/auth/tokens = %d body=%s", createRec.Code, createRec.Body.String())
	}
	var created CreatedAPIToken
	if err := json.Unmarshal(createRec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(created.Token, TokenPrefixPAT) || created.Record.ID <= 0 {
		t.Fatalf("unexpected created token: %+v", created)
	}
	// Authenticate with Bearer vrn_pat_ token on GET /api/auth/me.
	patReq := httptest.NewRequest(http.MethodGet, "https://desk.example.com/api/auth/me", nil)
	patReq.Header.Set("Authorization", "Bearer "+created.Token)
	patRec := httptest.NewRecorder()
	h.ServeHTTP(patRec, patReq)
	if patRec.Code != http.StatusOK {
		t.Fatalf("PAT GET /api/auth/me = %d body=%s", patRec.Code, patRec.Body.String())
	}
	var me AuthMeResponse
	if err := json.Unmarshal(patRec.Body.Bytes(), &me); err != nil || me.ActorID != actorID || me.Role != "maintainer" || me.AvatarURL == "" || me.GitName == "" || me.GitEmail == "" {
		t.Fatalf("unexpected PAT /api/auth/me: %+v (err=%v)", me, err)
	}
	// GET /api/auth/tokens lists metadata without exposing raw token or hash and records last_used_at.
	listReq := httptest.NewRequest(http.MethodGet, "https://desk.example.com/api/auth/tokens", nil)
	listReq.Header.Set("Sec-Fetch-Site", "same-origin")
	listReq.Header.Set("X-VRN-Desk", "1")
	listReq.AddCookie(sessionCookie)
	listRec := httptest.NewRecorder()
	h.ServeHTTP(listRec, listReq)
	if listRec.Code != http.StatusOK || strings.Contains(listRec.Body.String(), created.Token) || strings.Contains(listRec.Body.String(), HashToken(created.Token)) {
		t.Fatalf("GET /api/auth/tokens invalid or leaked secret: %d %s", listRec.Code, listRec.Body.String())
	}
	var listed struct{ Tokens []APITokenSummary `json:"tokens"` }
	if err := json.Unmarshal(listRec.Body.Bytes(), &listed); err != nil || len(listed.Tokens) != 1 || listed.Tokens[0].LastUsedAt == nil {
		t.Fatalf("expected 1 token with last_used_at, got %+v (err=%v)", listed.Tokens, err)
	}
	// Revoke token via DELETE /api/auth/tokens/{id} -> Bearer immediately fails with 401.
	delReq := httptest.NewRequest(http.MethodDelete, "https://desk.example.com/api/auth/tokens/"+strings.TrimSpace(jsonNumberString(created.Record.ID)), nil)
	delReq.Header.Set("Sec-Fetch-Site", "same-origin")
	delReq.Header.Set("X-VRN-Desk", "1")
	delReq.AddCookie(sessionCookie)
	delRec := httptest.NewRecorder()
	h.ServeHTTP(delRec, delReq)
	if delRec.Code != http.StatusOK {
		t.Fatalf("DELETE /api/auth/tokens = %d body=%s", delRec.Code, delRec.Body.String())
	}
	patAfterRevoke := httptest.NewRequest(http.MethodGet, "https://desk.example.com/api/auth/me", nil)
	patAfterRevoke.Header.Set("Authorization", "Bearer "+created.Token)
	recAfterRevoke := httptest.NewRecorder()
	h.ServeHTTP(recAfterRevoke, patAfterRevoke)
	if recAfterRevoke.Code != http.StatusUnauthorized {
		t.Fatalf("revoked PAT GET /api/auth/me = %d, want 401", recAfterRevoke.Code)
	}
	// Verify expired token is rejected directly by ResolveAPIToken.
	past := time.Now().UTC().Add(-time.Minute)
	expTok, err := NewIdentityStore(pool, func() string { return "proj-alpha" }).CreateAPIToken(ctx, CreateAPITokenInput{
		ActorID: actorID, Prefix: TokenPrefixAgent, Role: string(deskkit.RoleAgent), Scopes: []string{"mcp:read"}, ExpiresAt: &past, Label: "expired",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok, err := NewIdentityStore(pool, func() string { return "proj-alpha" }).ResolveAPIToken(ctx, expTok.Token, http.MethodPost, "/mcp"); err != nil || ok {
		t.Fatalf("expired token must be rejected: ok=%v err=%v", ok, err)
	}
}
func jsonNumberString(v int64) string { b, _ := json.Marshal(v); return string(b) }
