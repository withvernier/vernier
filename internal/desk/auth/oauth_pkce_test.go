package auth

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"vernier/internal/desk/routes"
)

const (
	// RFC 7636, Appendix B.
	testNativeVerifier  = "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk"
	testNativeChallenge = "E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM"
	testNativeState     = "app-state"
	testNativeProfile   = "https://desk.example.com"
)

func TestOAuthPKCEGrantBindings(t *testing.T) {
	projectID := "first-project"
	store := &IdentityStore{projectID: func() string { return projectID }}
	grant := nativeOAuthGrant{
		request:   nativeOAuthRequest{state: testNativeState, challenge: testNativeChallenge, profile: testNativeProfile},
		store:     store,
		projectID: projectID,
	}
	form := nativeExchangeForm("code-from-callback")
	if !grant.matches(form, testNativeProfile, store) {
		t.Fatal("RFC 7636 verifier did not match the grant")
	}
	for _, tt := range []struct{ field, value string }{
		{"code_verifier", testNativeChallenge},
		{"code_verifier", "too-short"},
		{"code_verifier", testNativeVerifier + " "},
		{"state", "different-state"},
		{"redirect_uri", NativeAuthCallbackURL + "/"},
	} {
		invalid := nativeExchangeForm("code-from-callback")
		invalid.Set(tt.field, tt.value)
		if grant.matches(invalid, testNativeProfile, store) {
			t.Errorf("accepted a mismatched %s", tt.field)
		}
	}
	if grant.matches(form, testNativeProfile+"/other", store) || grant.matches(form, testNativeProfile, &IdentityStore{}) {
		t.Error("accepted a different profile or identity store")
	}
	projectID = "second-project"
	if grant.matches(form, testNativeProfile, store) {
		t.Error("accepted a different project")
	}
}

func TestOAuthPKCECodeStore(t *testing.T) {
	codes := nativeOAuthCodeStore{grants: make(map[nativeOAuthCodeKey]nativeOAuthGrant)}
	owner, other := &Credentials{}, &Credentials{}
	now := time.Now()
	grant := nativeOAuthGrant{subject: oauthSessionSubject{actorID: "actor-1"}}
	expiringCode := codes.issue(owner, grant, now)
	if _, ok := codes.take(owner, expiringCode, now.Add(60*time.Second)); ok {
		t.Fatal("accepted the code at its expiration")
	}

	code := codes.issue(owner, grant, now)
	if code == "" || code == expiringCode {
		t.Fatal("did not issue a fresh code")
	}
	if _, ok := codes.take(other, code, now); ok {
		t.Fatal("accepted a code issued by another instance")
	}
	var accepted atomic.Int32
	var workers sync.WaitGroup
	for range 16 {
		workers.Go(func() {
			got, ok := codes.take(owner, code, now.Add(59*time.Second))
			if ok {
				if got.subject.actorID != grant.subject.actorID {
					t.Error("code resolved to the wrong actor")
				}
				accepted.Add(1)
			}
		})
	}
	workers.Wait()
	if got := accepted.Load(); got != 1 {
		t.Fatalf("concurrent takes succeeded %d times, want 1", got)
	}
}

func TestOAuthPKCENativeRequestValidation(t *testing.T) {
	for _, tt := range []struct {
		name  string
		key   string
		value []string
	}{
		{"missing challenge", "code_challenge", nil},
		{"invalid challenge encoding", "code_challenge", []string{testNativeChallenge[:42] + "N"}},
		{"plain", "code_challenge_method", []string{"plain"}},
		{"missing method", "code_challenge_method", nil},
		{"duplicate state", "state", []string{testNativeState, "alternate"}},
		{"verifier in URL", "code_verifier", []string{testNativeVerifier}},
		{"duplicate redirect", "redirect", []string{NativeAuthCallbackURL, NativeAuthCallbackURL}},
		{"redirect fragment", "redirect", []string{NativeAuthCallbackURL + "#fragment"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, h := nativeOAuthTestMux(nil)
			q := nativeLoginParams()
			q[tt.key] = tt.value
			resp := httptest.NewRecorder()
			h.ServeHTTP(resp, httptest.NewRequest(http.MethodGet, testNativeProfile+"/api/auth/login/github?"+q.Encode(), nil))
			if resp.Code != http.StatusBadRequest || resp.Header().Get("Location") != "" {
				t.Fatalf("invalid login returned %d and Location %q", resp.Code, resp.Header().Get("Location"))
			}
		})
	}
}

func TestOAuthPKCEFailedExchangeBurnsCode(t *testing.T) {
	store := &IdentityStore{}
	creds, h := nativeOAuthTestMux(store)
	for _, tt := range []struct{ key, value string }{
		{"state", "incorrect"},
		{"code_verifier", strings.Repeat("a", 43)},
		{"code_verifier", ""},
		{"redirect_uri", "vernier://wrong"},
	} {
		t.Run(tt.key+"="+tt.value, func(t *testing.T) {
			code := nativeOAuthCodes.issue(creds, nativeOAuthGrant{
				request:   nativeOAuthRequest{state: testNativeState, challenge: testNativeChallenge, profile: testNativeProfile},
				store:     store,
				projectID: store.currentProjectID(),
			}, time.Now())
			wrong := nativeExchangeForm(code)
			wrong.Set(tt.key, tt.value)
			for _, form := range []url.Values{wrong, nativeExchangeForm(code)} {
				resp := httptest.NewRecorder()
				h.ServeHTTP(resp, nativeExchangeRequest(form))
				if resp.Code != http.StatusBadRequest || resp.Header().Get("Set-Cookie") != "" {
					t.Fatalf("invalid exchange returned %d, want 400 with no cookie", resp.Code)
				}
			}
		})
	}
}

func TestOAuthPKCENativeCallbackAndExchangePG(t *testing.T) {
	pool := openAuthTestPG(t)
	login := "alice"
	provider, providerVerifier := newMockOAuthProviderServer(t, &login, 10042, "alice@example.org", true)
	store := NewIdentityStore(pool, func() string { return "pkce-project" })
	creds, h := nativeOAuthTestMux(store)
	creds.SetOAuthConfig(OAuthConfig{
		GitHub:                   &OAuthProviderConfig{BaseURL: provider.URL, ClientID: "client", ClientSecret: "secret"},
		AllowInsecureHTTPForTest: true,
	})
	providerCallback := nativeProviderCallback(t, h)

	deny := providerCallback.Clone(t.Context())
	denyQuery := deny.URL.Query()
	denyQuery.Del("code")
	denyQuery.Set("error", "access_denied")
	denyQuery.Set("error_description", "provider detail")
	deny.URL.RawQuery = denyQuery.Encode()
	denied := httptest.NewRecorder()
	h.ServeHTTP(denied, deny)
	deniedQuery := nativeCallbackQuery(t, denied)
	if deniedQuery.Get("error") != "access_denied" || deniedQuery.Get("state") != testNativeState || len(deniedQuery) != 2 {
		t.Fatalf("unexpected denial parameters: %v", deniedQuery)
	}

	resp := httptest.NewRecorder()
	h.ServeHTTP(resp, nativeProviderCallback(t, h))
	callback := nativeCallbackQuery(t, resp)
	if len(callback) != 2 || len(callback["code"]) != 1 || callback.Get("code") == "" || callback.Get("state") != testNativeState {
		t.Fatal("native callback must contain only code and client state")
	}
	if resp.Body.Len() != 0 || resp.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("native redirect returned a body or allowed caching")
	}
	if *providerVerifier == testNativeVerifier || !validOAuthUnreserved(*providerVerifier, 43, 128) {
		t.Fatal("provider exchange did not use an independent verifier")
	}
	for _, cookie := range resp.Result().Cookies() {
		if cookie.Name == UserSessionCookieName {
			t.Fatal("browser callback created a session")
		}
	}

	form := nativeExchangeForm(callback.Get("code"))
	exchanged := httptest.NewRecorder()
	h.ServeHTTP(exchanged, nativeExchangeRequest(form))
	if exchanged.Code != http.StatusNoContent || exchanged.Body.Len() != 0 {
		t.Fatalf("exchange returned %d, want 204 and an empty body", exchanged.Code)
	}
	cookies := exchanged.Result().Cookies()
	if len(cookies) != 1 || cookies[0].Name != UserSessionCookieName || !cookies[0].Secure ||
		!cookies[0].HttpOnly || cookies[0].SameSite != http.SameSiteLaxMode {
		t.Fatal("exchange did not issue the secure session cookie")
	}
	principal, found, err := store.ResolveSession(t.Context(), cookies[0].Value)
	if err != nil || !found || principal.GitEmail != "alice@example.org" {
		t.Fatalf("session did not resolve to the authenticated actor: %v", err)
	}
	replay := httptest.NewRecorder()
	h.ServeHTTP(replay, nativeExchangeRequest(form))
	if replay.Code != http.StatusBadRequest || replay.Header().Get("Set-Cookie") != "" {
		t.Fatal("replay issued a session")
	}
}

func nativeOAuthTestMux(store *IdentityStore) (*Credentials, http.Handler) {
	creds := &Credentials{sessionSecret: []byte("native-oauth-test")}
	creds.SetIdentityStore(store)
	creds.SetServerConfig(ServerConfig{Mode: ModeRemote, PublicOrigin: testNativeProfile})
	creds.SetOAuthConfig(OAuthConfig{GitHub: &OAuthProviderConfig{ClientID: "client", ClientSecret: "secret"}})
	mux := http.NewServeMux()
	RegisterAuthMux(mux, creds)
	return creds, routes.SecurityMiddleware(routes.SecurityOptions{
		Host: "desk.example.com", Mode: "remote", PublicOrigin: testNativeProfile,
	})(mux)
}

func nativeLoginParams() url.Values {
	return url.Values{
		"redirect":              {NativeAuthCallbackURL},
		"state":                 {testNativeState},
		"code_challenge":        {testNativeChallenge},
		"code_challenge_method": {"S256"},
	}
}

func nativeProviderCallback(t *testing.T, h http.Handler) *http.Request {
	t.Helper()
	login := httptest.NewRecorder()
	h.ServeHTTP(login, httptest.NewRequest(http.MethodGet, testNativeProfile+"/api/auth/login/github?"+nativeLoginParams().Encode(), nil))
	if login.Code != http.StatusFound {
		t.Fatalf("login returned %d, want redirect", login.Code)
	}
	location, err := url.Parse(login.Header().Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	q := location.Query()
	if q.Get("state") == testNativeState || q.Get("state") == "" || q.Get("code_challenge") == testNativeChallenge {
		t.Fatal("native flow forwarded app state or challenge to the provider")
	}
	cb := httptest.NewRequest(http.MethodGet, q.Get("redirect_uri")+"?code=mock-auth-code&state="+url.QueryEscape(q.Get("state")), nil)
	for _, cookie := range login.Result().Cookies() {
		cb.AddCookie(cookie)
	}
	return cb
}

func nativeCallbackQuery(t *testing.T, resp *httptest.ResponseRecorder) url.Values {
	t.Helper()
	target, raw, ok := strings.Cut(resp.Header().Get("Location"), "?")
	if resp.Code != http.StatusFound || !ok || target != NativeAuthCallbackURL {
		t.Fatalf("callback returned %d, want native redirect", resp.Code)
	}
	query, err := url.ParseQuery(raw)
	if err != nil {
		t.Fatal(err)
	}
	return query
}

func nativeExchangeForm(code string) url.Values {
	return url.Values{
		"code":          {code},
		"code_verifier": {testNativeVerifier},
		"state":         {testNativeState},
		"redirect_uri":  {NativeAuthCallbackURL},
	}
}

func nativeExchangeRequest(form url.Values) *http.Request {
	req := httptest.NewRequest(http.MethodPost, testNativeProfile+"/api/auth/session", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", nativeOAuthFormType)
	req.Header.Set("Origin", testNativeProfile)
	req.Header.Set("X-VRN-Desk", "1")
	return req
}
