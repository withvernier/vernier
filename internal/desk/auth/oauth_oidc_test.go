package auth

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"vernier/internal/desk/deskkit"
)

const (
	oidcDeskOrigin = "https://desk.example.com"
	oidcClientID   = "gitlab-client"
)

type oidcTestReply struct {
	challenge string
	idToken   string
	keyID     string
	publicKey *rsa.PublicKey
}

type oidcTestIssuer struct {
	server       *httptest.Server
	clientSecret string
	accessToken  string
	reply        atomic.Pointer[oidcTestReply]
	exchanges    atomic.Int32
	keyRequests  atomic.Int32
	profileReads atomic.Int32
}

func newOIDCTestIssuer(t *testing.T) *oidcTestIssuer {
	t.Helper()
	issuer := &oidcTestIssuer{clientSecret: randomURLSafeToken(32), accessToken: randomURLSafeToken(32)}
	issuer.server = httptest.NewTLSServer(http.HandlerFunc(issuer.serveHTTP))
	t.Cleanup(issuer.server.Close)
	return issuer
}

func (i *oidcTestIssuer) serveHTTP(w http.ResponseWriter, r *http.Request) {
	base := "https://" + r.Host
	switch r.URL.Path {
	case "/.well-known/openid-configuration":
		deskkit.WriteJSON(w, http.StatusOK, map[string]any{
			"issuer":                                base,
			"authorization_endpoint":                base + "/oidc/authorize",
			"token_endpoint":                        base + "/oidc/token",
			"jwks_uri":                              base + "/oidc/keys",
			"id_token_signing_alg_values_supported": []string{"RS256"},
		})
	case "/oidc/token":
		i.exchanges.Add(1)
		reply := i.reply.Load()
		if reply == nil || r.Method != http.MethodPost || r.ParseForm() != nil ||
			r.Form.Get("grant_type") != "authorization_code" || r.Form.Get("code") != "oidc-code" ||
			r.Form.Get("client_id") != oidcClientID || r.Form.Get("client_secret") != i.clientSecret ||
			r.Form.Get("redirect_uri") != oidcDeskOrigin+"/api/auth/callback/gitlab" ||
			ComputePKCEChallenge(r.Form.Get("code_verifier")) != reply.challenge {
			http.Error(w, "unexpected token request", http.StatusBadRequest)
			return
		}
		tokens := map[string]string{"access_token": i.accessToken, "token_type": "Bearer"}
		if reply.idToken != "" {
			tokens["id_token"] = reply.idToken
		}
		deskkit.WriteJSON(w, http.StatusOK, tokens)
	case "/oidc/keys":
		i.keyRequests.Add(1)
		reply := i.reply.Load()
		encode := base64.RawURLEncoding.EncodeToString
		key := map[string]string{
			"kty": "RSA", "alg": "RS256", "use": "sig", "kid": reply.keyID,
			"n": encode(reply.publicKey.N.Bytes()), "e": encode(big.NewInt(int64(reply.publicKey.E)).Bytes()),
		}
		deskkit.WriteJSON(w, http.StatusOK, map[string]any{"keys": []any{key}})
	case "/api/v4/user":
		i.profileReads.Add(1)
		if r.Header.Get("Authorization") != "Bearer "+i.accessToken {
			http.Error(w, "missing access token", http.StatusUnauthorized)
			return
		}
		deskkit.WriteJSON(w, http.StatusOK, map[string]any{"id": 71, "username": "alice", "email_verified": false})
	default:
		http.NotFound(w, r)
	}
}

func newOIDCTestHandler(store *IdentityStore, server *httptest.Server, clientSecret string) http.Handler {
	var creds Credentials
	creds.EnsureAuth("")
	creds.SetServerConfig(ServerConfig{Mode: ModeRemote, PublicOrigin: oidcDeskOrigin})
	creds.SetIdentityStore(store)
	creds.SetOAuthConfig(OAuthConfig{
		GitLab:          &OAuthProviderConfig{BaseURL: server.URL, ClientID: oidcClientID, ClientSecret: clientSecret},
		IssuerAllowlist: []string{server.URL},
		HTTPClient:      server.Client(),
	})
	mux := http.NewServeMux()
	RegisterAuthMux(mux, &creds)
	return mux
}

func startOIDCTestLogin(t *testing.T, handler http.Handler, issuer string) (url.Values, *http.Cookie) {
	t.Helper()
	login := httptest.NewRecorder()
	handler.ServeHTTP(login, httptest.NewRequest(http.MethodGet, oidcDeskOrigin+"/api/auth/login/gitlab?redirect=/projects", nil))
	if login.Code != http.StatusFound {
		t.Fatalf("login status = %d, body = %s", login.Code, login.Body.String())
	}
	authorizeURL, err := url.Parse(login.Header().Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	q := authorizeURL.Query()
	if authorizeURL.Scheme+"://"+authorizeURL.Host+authorizeURL.Path != issuer+"/oidc/authorize" ||
		q.Get("client_id") != oidcClientID || q.Get("response_type") != "code" ||
		q.Get("redirect_uri") != oidcDeskOrigin+"/api/auth/callback/gitlab" ||
		q.Get("scope") != "openid profile email read_user" || q.Get("state") == "" || q.Get("nonce") == "" ||
		q.Get("code_challenge_method") != "S256" || len(q.Get("code_challenge")) != 43 {
		t.Fatalf("unexpected authorization URL %s", authorizeURL)
	}
	cookie := oidcTestCookie(login, OAuthStateCookieName)
	if cookie == nil || !cookie.HttpOnly || !cookie.Secure || cookie.SameSite != http.SameSiteLaxMode {
		t.Fatalf("unexpected authorization state cookie: %+v", cookie)
	}
	return q, cookie
}

func oidcTestCookie(rec *httptest.ResponseRecorder, name string) *http.Cookie {
	for _, cookie := range rec.Result().Cookies() {
		if cookie.Name == name {
			return cookie
		}
	}
	return nil
}

func oidcTestCallback(handler http.Handler, cookie *http.Cookie, state string) *httptest.ResponseRecorder {
	callback := httptest.NewRequest(http.MethodGet, oidcDeskOrigin+"/api/auth/callback/gitlab?code=oidc-code&state="+url.QueryEscape(state), nil)
	callback.AddCookie(cookie)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, callback)
	return rec
}

func oidcTestKey(t *testing.T) *rsa.PrivateKey {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func signOIDCTestToken(t *testing.T, key *rsa.PrivateKey, kid string, claims map[string]any) string {
	t.Helper()
	header, err := json.Marshal(map[string]string{"alg": "RS256", "kid": kid})
	if err != nil {
		t.Fatal(err)
	}
	payload, err := json.Marshal(claims)
	if err != nil {
		t.Fatal(err)
	}
	encode := base64.RawURLEncoding.EncodeToString
	unsigned := encode(header) + "." + encode(payload)
	digest := sha256.Sum256([]byte(unsigned))
	signature, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest[:])
	if err != nil {
		t.Fatal(err)
	}
	return unsigned + "." + encode(signature)
}

func oidcTestClaims(issuer, nonce string) map[string]any {
	now := time.Now()
	return map[string]any{
		"iss": issuer, "sub": "71", "aud": oidcClientID, "nonce": nonce,
		"iat": now.Unix(), "exp": now.Add(time.Hour).Unix(),
	}
}

func TestOAuthOIDCLoginAndJWKSRotation(t *testing.T) {
	pool := openAuthTestPG(t)
	issuer := newOIDCTestIssuer(t)
	store := NewIdentityStore(pool, func() string { return "proj-alpha" })
	handler := newOIDCTestHandler(store, issuer.server, issuer.clientSecret)
	var actorID string
	for _, kid := range []string{"original", "rotated"} {
		query, stateCookie := startOIDCTestLogin(t, handler, issuer.server.URL)
		key := oidcTestKey(t)
		issuer.reply.Store(&oidcTestReply{
			challenge: query.Get("code_challenge"), keyID: kid, publicKey: &key.PublicKey,
			idToken: signOIDCTestToken(t, key, kid, oidcTestClaims(issuer.server.URL, query.Get("nonce"))),
		})
		callback := oidcTestCallback(handler, stateCookie, query.Get("state"))
		if callback.Code != http.StatusFound || callback.Header().Get("Location") != "/projects" {
			t.Fatalf("callback with %s key = %d, body = %s", kid, callback.Code, callback.Body.String())
		}
		session := oidcTestCookie(callback, UserSessionCookieName)
		if session == nil || session.Value == "" {
			t.Fatalf("callback with %s key did not issue a session", kid)
		}
		principal, found, err := store.ResolveSession(t.Context(), session.Value)
		if err != nil || !found || principal.ActorID == "" {
			t.Fatalf("resolve session created with %s key: actor = %q, found = %t, error = %v", kid, principal.ActorID, found, err)
		}
		identity, found, err := store.PrimaryGitIdentity(t.Context(), principal.ActorID)
		if err != nil || !found || identity.Provider != "gitlab" || identity.ExternalSubjectID != "71" {
			t.Fatalf("resolve GitLab identity created with %s key: identity = %+v, found = %t, error = %v", kid, identity, found, err)
		}
		if actorID != "" && actorID != principal.ActorID {
			t.Fatalf("actor ID = %q after key %s, previous actor ID = %q", principal.ActorID, kid, actorID)
		}
		actorID = principal.ActorID
	}
	if issuer.keyRequests.Load() < 2 || issuer.profileReads.Load() != 2 {
		t.Fatalf("JWKS fetches = %d, profile fetches = %d", issuer.keyRequests.Load(), issuer.profileReads.Load())
	}
}

func TestOAuthOIDCRejectsInvalidCallbacks(t *testing.T) {
	key := oidcTestKey(t)
	otherKey := oidcTestKey(t)
	for _, tc := range []struct {
		name       string
		claim      string
		value      any
		wantStatus int
	}{
		{name: "missing ID token"},
		{name: "wrong signature"},
		{name: "wrong issuer", claim: "iss", value: "https://elsewhere.example"},
		{name: "wrong audience", claim: "aud", value: "another-client"},
		{name: "wrong authorized party", claim: "azp", value: "another-client"},
		{name: "expired", claim: "exp", value: time.Now().Add(-time.Hour).Unix()},
		{name: "wrong nonce", claim: "nonce", value: "different-login"},
		{name: "missing nonce", claim: "nonce"},
		{name: "missing subject", claim: "sub"},
		{name: "wrong profile subject", claim: "sub", value: "72"},
		{name: "wrong access token hash", claim: "at_hash", value: "invalid-hash"},
		{name: "wrong state", wantStatus: http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			issuer := newOIDCTestIssuer(t)
			// Rejections must occur before any database operation.
			handler := newOIDCTestHandler(&IdentityStore{}, issuer.server, issuer.clientSecret)
			query, cookie := startOIDCTestLogin(t, handler, issuer.server.URL)
			state := query.Get("state")
			if tc.name == "wrong state" {
				state += "-different"
			}
			claims := oidcTestClaims(issuer.server.URL, query.Get("nonce"))
			if tc.claim != "" {
				if tc.value == nil {
					delete(claims, tc.claim)
				} else {
					claims[tc.claim] = tc.value
				}
			}
			signer := key
			if tc.name == "wrong signature" {
				signer = otherKey
			}
			reply := &oidcTestReply{challenge: query.Get("code_challenge"), keyID: "test-key", publicKey: &key.PublicKey}
			if tc.name != "missing ID token" {
				reply.idToken = signOIDCTestToken(t, signer, reply.keyID, claims)
			}
			issuer.reply.Store(reply)
			callback := oidcTestCallback(handler, cookie, state)
			wantStatus := tc.wantStatus
			if wantStatus == 0 {
				wantStatus = http.StatusUnauthorized
			}
			if callback.Code != wantStatus || oidcTestCookie(callback, UserSessionCookieName) != nil {
				t.Fatalf("callback status = %d, want %d without a session, body = %s", callback.Code, wantStatus, callback.Body.String())
			}
			if deleted := oidcTestCookie(callback, OAuthStateCookieName); deleted == nil || deleted.MaxAge >= 0 {
				t.Fatal("callback did not clear the state cookie")
			}
			wantProfiles := int32(0)
			if tc.name == "wrong profile subject" {
				wantProfiles = 1
			}
			if got := issuer.profileReads.Load(); got != wantProfiles {
				t.Errorf("profile requests = %d, want %d", got, wantProfiles)
			}
			if tc.name == "wrong state" && issuer.exchanges.Load() != 0 {
				t.Fatal("invalid state reached the token endpoint")
			}
		})
	}
}

func TestOAuthOIDCDiscoveryRejectsIssuerAndEndpointChanges(t *testing.T) {
	for _, field := range []string{"issuer", "authorization_endpoint", "token_endpoint", "jwks_uri", "redirect"} {
		t.Run(field, func(t *testing.T) {
			foreign := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				t.Error("OIDC client contacted an untrusted origin")
				http.Error(w, "untrusted", http.StatusForbidden)
			}))
			defer foreign.Close()
			issuer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if field == "redirect" {
					http.Redirect(w, r, foreign.URL, http.StatusTemporaryRedirect)
					return
				}
				base := "https://" + r.Host
				metadata := map[string]string{
					"issuer": base, "authorization_endpoint": base + "/auth", "token_endpoint": base + "/token", "jwks_uri": base + "/keys",
				}
				metadata[field] = foreign.URL
				deskkit.WriteJSON(w, http.StatusOK, metadata)
			}))
			defer issuer.Close()
			login := httptest.NewRecorder()
			handler := newOIDCTestHandler(nil, issuer, randomURLSafeToken(32))
			handler.ServeHTTP(login, httptest.NewRequest(http.MethodGet, oidcDeskOrigin+"/api/auth/login/gitlab", nil))
			if login.Code != http.StatusBadGateway || strings.TrimSpace(login.Header().Get("Location")) != "" || oidcTestCookie(login, OAuthStateCookieName) != nil {
				t.Fatalf("untrusted discovery returned %d and Location %q", login.Code, login.Header().Get("Location"))
			}
		})
	}
}
