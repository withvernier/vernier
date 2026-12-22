package auth

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/gitcheck/prpublish"
)

func TestOAuthReturnToSessionTTLAndRuntimeConfigIssuers(t *testing.T) {
	cfgDir := t.TempDir()
	cfgPath := filepath.Join(cfgDir, "runtime.yaml")
	rawYAML := "auth:\n  session_ttl: 12h\n  allowed_oauth_issuers:\n    - https://gitea.runtime.local\n"
	if err := os.WriteFile(cfgPath, []byte(rawYAML), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(cfgDir, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("VRN_CONFIG_FILE", cfgPath)
	t.Setenv("VRN_AUTH_SESSION_TTL", "")
	t.Setenv("VRN_OAUTH_ISSUER_ALLOWLIST", "")
	t.Setenv("VRN_OAUTH_GITEA_URL", "https://gitea.runtime.local")
	t.Setenv("VRN_OAUTH_GITEA_CLIENT_ID", "gt-id")
	t.Setenv("VRN_OAUTH_GITEA_CLIENT_SECRET", "gt-sec")

	loaded := LoadOAuthConfigFromEnv()
	if _, err := loaded.ResolveProvider("gitea"); err != nil {
		t.Fatalf("expected runtime.yaml auth.allowed_oauth_issuers to allow gitea: %v", err)
	}
	var creds Credentials
	creds.EnsureAuth("")
	if got := creds.EffectiveSessionTTL(); got != 12*time.Hour {
		t.Fatalf("EffectiveSessionTTL from runtime.yaml = %v, want 12h", got)
	}

	t.Setenv("VRN_AUTH_SESSION_TTL", "2h")
	if got := creds.EffectiveSessionTTL(); got != 2*time.Hour {
		t.Fatalf("EffectiveSessionTTL from VRN_AUTH_SESSION_TTL = %v, want 2h", got)
	}

	// Verify HandleOAuthLogin accepts ?return_to= fallback and prioritizes ?redirect=.
	creds.SetServerConfig(ServerConfig{Mode: ModeRemote, PublicOrigin: "https://desk.example.com"})
	creds.SetOAuthConfig(OAuthConfig{
		GitHub: &OAuthProviderConfig{ClientID: "gh-id", ClientSecret: "gh-sec"},
	})
	mux := http.NewServeMux()
	RegisterAuthMux(mux, &creds)

	reqReturnTo := httptest.NewRequest(http.MethodGet, "https://desk.example.com/api/auth/login/github?return_to="+url.QueryEscape("/p/proj-1/inbox"), nil)
	recReturnTo := httptest.NewRecorder()
	mux.ServeHTTP(recReturnTo, reqReturnTo)
	if recReturnTo.Code != http.StatusFound {
		t.Fatalf("login with return_to = %d body=%s", recReturnTo.Code, recReturnTo.Body.String())
	}
	var stateCookie *http.Cookie
	for _, ck := range recReturnTo.Result().Cookies() {
		if ck.Name == OAuthStateCookieName {
			stateCookie = ck
		}
	}
	if stateCookie == nil {
		t.Fatal("missing oauth state cookie")
	}
	st, err := openOAuthState(creds.SessionSecret(), stateCookie.Value)
	if err != nil || st.Redirect != "/p/proj-1/inbox" {
		t.Fatalf("return_to redirect state = (%+v, %v), want /p/proj-1/inbox", st, err)
	}

	// redirect takes precedence over return_to.
	reqBoth := httptest.NewRequest(http.MethodGet, "https://desk.example.com/api/auth/login/github?redirect=/first&return_to=/second", nil)
	recBoth := httptest.NewRecorder()
	mux.ServeHTTP(recBoth, reqBoth)
	for _, ck := range recBoth.Result().Cookies() {
		if ck.Name == OAuthStateCookieName {
			st2, err := openOAuthState(creds.SessionSecret(), ck.Value)
			if err != nil || st2.Redirect != "/first" {
				t.Fatalf("redirect priority state = (%+v, %v), want /first", st2, err)
			}
		}
	}
}

func TestPATSessionBootstrapAdminMembersAndGitSecretsPG(t *testing.T) {
	pool := openAuthTestPG(t)
	ctx := t.Context()

	t.Setenv("VRN_ADMIN_LOGINS", "OpsAdmin,Second-Admin")
	t.Setenv("VRN_AUTH_SESSION_TTL", "4h")

	var creds Credentials
	creds.EnsureAuth("")
	creds.SetServerConfig(ServerConfig{Mode: ModeRemote, PublicOrigin: "https://desk.example.com"})
	store := NewIdentityStore(pool, func() string { return "proj-ops" })
	creds.SetIdentityStore(store)

	mux := http.NewServeMux()
	RegisterAuthMux(mux, &creds)
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := creds.ResolvePrincipal(r, "desk.example.com")
		mux.ServeHTTP(w, r.WithContext(deskkit.WithPrincipal(r.Context(), p)))
	})

	// 1. First user on clean project automatically bootstraps as admin.
	firstActor, _, firstRole, err := store.UpsertActorFromGitIdentity(ctx, GitUserProfile{
		Provider: "github", Host: "github.com", ExternalSubjectID: "101",
		Login: "firstuser", DisplayName: "First User", Email: "first@example.org", EmailVerified: true,
	}, deskkit.ProjectRoleViewer)
	if err != nil || firstRole != deskkit.ProjectRoleAdmin {
		t.Fatalf("first user bootstrap = (%q, %v), want admin", firstRole, err)
	}

	// 2. Second ordinary user gets default viewer role.
	viewerActor, _, viewerRole, err := store.UpsertActorFromGitIdentity(ctx, GitUserProfile{
		Provider: "github", Host: "github.com", ExternalSubjectID: "102",
		Login: "regularuser", DisplayName: "Regular User", Email: "regular@example.org", EmailVerified: true,
	}, deskkit.ProjectRoleViewer)
	if err != nil || viewerRole != deskkit.ProjectRoleViewer {
		t.Fatalf("second user role = (%q, %v), want viewer", viewerRole, err)
	}

	// 3. Third user matching VRN_ADMIN_LOGINS (case-insensitive) gets admin + bootstrap_admin audit.
	envAdminActor, _, envAdminRole, err := store.UpsertActorFromGitIdentity(ctx, GitUserProfile{
		Provider: "gitlab", Host: "gitlab.com", ExternalSubjectID: "103",
		Login: "opsadmin", DisplayName: "Ops Admin", Email: "ops@example.org", EmailVerified: true,
	}, deskkit.ProjectRoleViewer)
	if err != nil || envAdminRole != deskkit.ProjectRoleAdmin {
		t.Fatalf("VRN_ADMIN_LOGINS bootstrap = (%q, %v), want admin", envAdminRole, err)
	}

	// 4. POST /api/auth/session exchanges PAT (JSON body or Bearer) for HttpOnly cookie + optional session_token.
	adminPAT, err := store.CreateAPIToken(ctx, CreateAPITokenInput{
		ActorID: firstActor.ID, Prefix: TokenPrefixPAT, Role: deskkit.ProjectRoleAdmin, Label: "web-login",
	})
	if err != nil {
		t.Fatal(err)
	}
	sessReq := httptest.NewRequest(http.MethodPost, "https://desk.example.com/api/auth/session?include_token=1", strings.NewReader(`{"token":"`+adminPAT.Token+`"}`))
	sessReq.Header.Set("Origin", "https://desk.example.com")
	sessReq.Header.Set("X-VRN-Desk", "1")
	sessRec := httptest.NewRecorder()
	handler.ServeHTTP(sessRec, sessReq)
	if sessRec.Code != http.StatusOK {
		t.Fatalf("POST /api/auth/session = %d body=%s", sessRec.Code, sessRec.Body.String())
	}
	var sessResp AuthSessionResponse
	if err := json.Unmarshal(sessRec.Body.Bytes(), &sessResp); err != nil {
		t.Fatal(err)
	}
	if !sessResp.Authenticated || sessResp.ActorID != firstActor.ID || sessResp.Login != "firstuser" || sessResp.Provider != "github" ||
		sessResp.CookieName != UserSessionCookieName || sessResp.SessionToken == "" {
		t.Fatalf("unexpected POST /api/auth/session payload: %+v", sessResp)
	}
	var sessionCookie *http.Cookie
	for _, ck := range sessRec.Result().Cookies() {
		if ck.Name == UserSessionCookieName {
			sessionCookie = ck
		}
	}
	if sessionCookie == nil || sessionCookie.Value != sessResp.SessionToken || !sessionCookie.HttpOnly || sessionCookie.MaxAge != int((4*time.Hour).Seconds()) {
		t.Fatalf("unexpected session cookie from POST /api/auth/session: %+v", sessionCookie)
	}

	// Invalid PAT rejected with 401 + WWW-Authenticate.
	badSessReq := httptest.NewRequest(http.MethodPost, "https://desk.example.com/api/auth/session", strings.NewReader(`{"token":"vrn_pat_invalid"}`))
	badSessRec := httptest.NewRecorder()
	handler.ServeHTTP(badSessRec, badSessReq)
	if badSessRec.Code != http.StatusUnauthorized || badSessRec.Header().Get("WWW-Authenticate") != bearerAuthChallenge {
		t.Fatalf("invalid PAT session = (%d, %q), want 401", badSessRec.Code, badSessRec.Header().Get("WWW-Authenticate"))
	}

	// 5. /api/auth/members CRUD and last-admin protection.
	doCookieReq := func(method, target, body string, ck *http.Cookie) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "https://desk.example.com"+target, strings.NewReader(body))
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		req.Header.Set("X-VRN-Desk", "1")
		if ck != nil {
			req.AddCookie(ck)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}

	verifyMembersCRUDAndLastAdmin(t, doCookieReq, sessionCookie, firstActor.ID, viewerActor.ID, envAdminActor.ID)
	verifyGitSecretsAEADCRUD(t, store, doCookieReq, sessionCookie, firstActor.ID)
}

func verifyMembersCRUDAndLastAdmin(
	t *testing.T,
	doCookieReq func(method, target, body string, ck *http.Cookie) *httptest.ResponseRecorder,
	sessionCookie *http.Cookie,
	firstActorID, viewerActorID, envAdminActorID string,
) {
	t.Helper()
	listRec := doCookieReq(http.MethodGet, "/api/auth/members", "", sessionCookie)
	if listRec.Code != http.StatusOK {
		t.Fatalf("GET /api/auth/members = %d body=%s", listRec.Code, listRec.Body.String())
	}
	var memResp struct {
		Members []ProjectMemberSummary `json:"members"`
	}
	if err := json.Unmarshal(listRec.Body.Bytes(), &memResp); err != nil || len(memResp.Members) != 3 {
		t.Fatalf("expected 3 members, got %+v (err=%v)", memResp.Members, err)
	}
	if updRec := doCookieReq(http.MethodPost, "/api/auth/members", `{"actor_id":"`+viewerActorID+`","role":"maintainer"}`, sessionCookie); updRec.Code != http.StatusOK {
		t.Fatalf("POST /api/auth/members = %d body=%s", updRec.Code, updRec.Body.String())
	}
	if delSecond := doCookieReq(http.MethodDelete, "/api/auth/members/"+url.PathEscape(envAdminActorID), "", sessionCookie); delSecond.Code != http.StatusOK {
		t.Fatalf("DELETE second admin = %d body=%s", delSecond.Code, delSecond.Body.String())
	}
	if delLast := doCookieReq(http.MethodDelete, "/api/auth/members/"+url.PathEscape(firstActorID), "", sessionCookie); delLast.Code != http.StatusConflict {
		t.Fatalf("DELETE last admin = %d, want 409 body=%s", delLast.Code, delLast.Body.String())
	}
	if demoteLast := doCookieReq(http.MethodPost, "/api/auth/members", `{"actor_id":"`+firstActorID+`","role":"viewer"}`, sessionCookie); demoteLast.Code != http.StatusConflict {
		t.Fatalf("demote last admin = %d, want 409 body=%s", demoteLast.Code, demoteLast.Body.String())
	}
}

func verifyGitSecretsAEADCRUD(
	t *testing.T,
	store *IdentityStore,
	doCookieReq func(method, target, body string, ck *http.Cookie) *httptest.ResponseRecorder,
	sessionCookie *http.Cookie,
	actorID string,
) {
	t.Helper()
	t.Setenv("VRN_MASTER_KEY", "")
	if noKeyRec := doCookieReq(http.MethodPut, "/api/auth/git-secrets", `{"provider":"github","host":"github.com","token":"ghp_secret_value"}`, sessionCookie); noKeyRec.Code != http.StatusServiceUnavailable {
		t.Fatalf("PUT /api/auth/git-secrets without VRN_MASTER_KEY = %d, want 503 body=%s", noKeyRec.Code, noKeyRec.Body.String())
	}

	keyBytes := bytes.Repeat([]byte{0x42}, prpublish.SecretKeySize)
	t.Setenv("VRN_MASTER_KEY", "k1:"+hex.EncodeToString(keyBytes))
	putSecRec := doCookieReq(http.MethodPut, "/api/auth/git-secrets", `{"provider":"github","host":"github.com","scope_kind":"pr_publish","token":"ghp_secret_value_123"}`, sessionCookie)
	if putSecRec.Code != http.StatusOK || strings.Contains(putSecRec.Body.String(), "ghp_secret_value_123") {
		t.Fatalf("PUT /api/auth/git-secrets failed or leaked token: %d %s", putSecRec.Code, putSecRec.Body.String())
	}

	getSecRec := doCookieReq(http.MethodGet, "/api/auth/git-secrets", "", sessionCookie)
	if getSecRec.Code != http.StatusOK || strings.Contains(getSecRec.Body.String(), "ghp_secret_value_123") {
		t.Fatalf("GET /api/auth/git-secrets failed or leaked token: %d %s", getSecRec.Code, getSecRec.Body.String())
	}
	var secList struct {
		Secrets []ActorGitSecretSummary `json:"secrets"`
	}
	if err := json.Unmarshal(getSecRec.Body.Bytes(), &secList); err != nil || len(secList.Secrets) != 1 || secList.Secrets[0].Provider != "github" {
		t.Fatalf("unexpected git secrets list: %+v (err=%v)", secList.Secrets, err)
	}

	storedRow, err := dbgen.New(store.db).IdentityGetActorSecret(t.Context(), dbgen.IdentityGetActorSecretParams{
		ActorID: actorID, Provider: "github", Host: "github.com", ScopeKind: "pr_publish",
	})
	if err != nil {
		t.Fatalf("IdentityGetActorSecret: %v", err)
	}
	plain, err := prpublish.DecryptSecret(
		prpublish.SecretKey{ID: "k1", Key: keyBytes},
		prpublish.EncryptedSecret{KeyID: storedRow.KeyID, Nonce: storedRow.Nonce, Ciphertext: storedRow.Ciphertext},
		prpublish.SecretAAD{ActorID: actorID, Provider: "github", Host: "github.com"},
	)
	if err != nil || string(plain) != "ghp_secret_value_123" {
		t.Fatalf("DecryptSecret = (%q, %v), want ghp_secret_value_123", string(plain), err)
	}

	if delSecRec := doCookieReq(http.MethodDelete, "/api/auth/git-secrets?provider=github&host=github.com&scope_kind=pr_publish", "", sessionCookie); delSecRec.Code != http.StatusOK {
		t.Fatalf("DELETE /api/auth/git-secrets = %d body=%s", delSecRec.Code, delSecRec.Body.String())
	}
	getAfterDel := doCookieReq(http.MethodGet, "/api/auth/git-secrets", "", sessionCookie)
	var afterList struct {
		Secrets []ActorGitSecretSummary `json:"secrets"`
	}
	if err := json.Unmarshal(getAfterDel.Body.Bytes(), &afterList); err != nil || len(afterList.Secrets) != 0 {
		t.Fatalf("expected 0 git secrets after delete, got %+v (err=%v)", afterList.Secrets, err)
	}

	// Regression: custom self-hosted host stored directly without any security_audit_log entry
	// must be returned via direct SELECT (IdentityListActorSecrets).
	customSealed, err := prpublish.EncryptSecret(
		prpublish.SecretKey{ID: "k1", Key: keyBytes},
		[]byte("gitea_custom_host_token"),
		prpublish.SecretAAD{ActorID: actorID, Provider: "gitea", Host: "git.custom-corp.internal"},
	)
	if err != nil {
		t.Fatalf("EncryptSecret custom host: %v", err)
	}
	if _, err := dbgen.New(store.db).IdentityUpsertActorSecret(t.Context(), dbgen.IdentityUpsertActorSecretParams{
		ActorID: actorID, Provider: "gitea", Host: "git.custom-corp.internal", ScopeKind: "pr_publish",
		KeyID: customSealed.KeyID, Nonce: customSealed.Nonce, Ciphertext: customSealed.Ciphertext,
	}); err != nil {
		t.Fatalf("IdentityUpsertActorSecret custom host: %v", err)
	}
	getCustomRec := doCookieReq(http.MethodGet, "/api/auth/git-secrets", "", sessionCookie)
	if getCustomRec.Code != http.StatusOK {
		t.Fatalf("GET /api/auth/git-secrets custom host = %d body=%s", getCustomRec.Code, getCustomRec.Body.String())
	}
	var customList struct {
		Secrets []ActorGitSecretSummary `json:"secrets"`
	}
	if err := json.Unmarshal(getCustomRec.Body.Bytes(), &customList); err != nil || len(customList.Secrets) != 1 ||
		customList.Secrets[0].Provider != "gitea" || customList.Secrets[0].Host != "git.custom-corp.internal" {
		t.Fatalf("expected custom host secret from direct SELECT without audit log, got %+v (err=%v)", customList.Secrets, err)
	}
}

func TestNormalizeGitSecretTargetAliasesPRPublish(t *testing.T) {
	for _, raw := range []string{"", "prpublish", "PRPUBLISH", "pr_publish"} {
		_, _, scope, err := normalizeGitSecretTarget("github", "github.com", raw)
		if err != nil || scope != defaultGitSecretScopeKind {
			t.Fatalf("normalizeGitSecretTarget(%q) = (%q, %v), want (%q, nil)", raw, scope, err, defaultGitSecretScopeKind)
		}
	}
}
