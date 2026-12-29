package auth

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/pgops"
)

const (
	RoleOperator  = deskkit.RoleOperator
	RoleAgent     = deskkit.RoleAgent
	RoleConnector = deskkit.RoleConnector
	RoleUnknown   = deskkit.RoleUnknown

	OperatorSessionCookieName    = "ctx_operator_session"
	OperatorTokenFileName        = "operator.token"
	connectorTokenFileName       = "connector.token"
	sessionSecretDerivationLabel = "vrn-session-secret-v1"
)

func RandomHexToken(numBytes int) string {
	b := make([]byte, numBytes)
	if _, err := rand.Read(b); err != nil {
		panic("crypto/rand failed: " + err.Error())
	}
	return hex.EncodeToString(b)
}

func loadOrCreateTokenFile(path string) (string, error) {
	if raw, err := os.ReadFile(path); err == nil {
		tok := strings.TrimSpace(string(raw))
		if len(tok) >= 32 {
			_ = os.Chmod(path, 0600)
			return tok, nil
		}
	}
	tok := RandomHexToken(32)
	if err := pgops.WriteFileDurable(path, []byte(tok+"\n"), 0600); err != nil {
		return "", err
	}
	return tok, nil
}

func deriveSessionSecret(operatorToken string) []byte {
	mac := hmac.New(sha256.New, []byte(operatorToken))
	mac.Write([]byte(sessionSecretDerivationLabel))
	return mac.Sum(nil)
}

func (a *Credentials) EnsureAuth(root string) {
	a.authOnce.Do(func() {
		if root != "" {
			if tok, err := loadOrCreateTokenFile(filepath.Join(root, OperatorTokenFileName)); err == nil {
				a.operatorToken = tok
			} else {
				slog.Warn(fmt.Sprintf("auth: failed to load or persist %s: %v", OperatorTokenFileName, err))
			}
			if tok, err := loadOrCreateTokenFile(filepath.Join(root, connectorTokenFileName)); err == nil {
				a.connectorToken = tok
			} else {
				slog.Warn(fmt.Sprintf("auth: failed to load or persist %s: %v", connectorTokenFileName, err))
			}
		}
		if envAgent := strings.TrimSpace(os.Getenv(AgentTokenEnvVar)); envAgent != "" {
			a.agentToken = envAgent
		} else if root != "" {
			if tok, err := loadOrCreateTokenFile(filepath.Join(root, AgentTokenFileName)); err == nil {
				a.agentToken = tok
			} else {
				slog.Warn(fmt.Sprintf("auth: failed to load or persist %s: %v", AgentTokenFileName, err))
			}
		}
		if a.operatorToken == "" {
			a.operatorToken = RandomHexToken(32)
		}
		if a.connectorToken == "" {
			a.connectorToken = RandomHexToken(32)
		}
		if a.agentToken == "" {
			a.agentToken = RandomHexToken(32)
		}
		a.sessionSecret = deriveSessionSecret(a.operatorToken)
	})
}

// OperatorToken returns the per-instance operator bearer token (stored 0600 in $DATA_DIR/operator.token).
func (a *Credentials) OperatorToken() string {

	return a.operatorToken
}

// ConnectorToken returns the per-instance external connector token (stored 0600 in $DATA_DIR/connector.token).
func (a *Credentials) ConnectorToken() string {

	return a.connectorToken
}

// AgentToken returns the per-instance agent bearer token (from VRN_AGENT_TOKEN or $DATA_DIR/agent.token).
func (a *Credentials) AgentToken() string {
	return a.agentToken
}

// SetServerConfig updates the runtime server perimeter configuration for this Desk instance.
func (a *Credentials) SetServerConfig(cfg ServerConfig) {
	a.cfgMu.Lock()
	a.serverCfg = cfg
	a.cfgMu.Unlock()
}

// ServerConfig returns the active server perimeter configuration.
func (a *Credentials) ServerConfig() ServerConfig {
	a.cfgMu.RLock()
	cfg := a.serverCfg
	a.cfgMu.RUnlock()
	return cfg
}

// IsRemote reports whether this Desk instance is running in remote server mode.
func (a *Credentials) IsRemote() bool {
	return a.ServerConfig().IsRemote()
}

// SetIdentityStore attaches a PostgreSQL-backed IdentityStore for DB sessions and scoped API tokens.
func (a *Credentials) SetIdentityStore(store *IdentityStore) {
	a.cfgMu.Lock()
	a.identityStore = store
	a.cfgMu.Unlock()
}

// IdentityStore returns the active IdentityStore, if configured.
func (a *Credentials) IdentityStore() *IdentityStore {
	a.cfgMu.RLock()
	store := a.identityStore
	a.cfgMu.RUnlock()
	return store
}

// SetOAuthConfig overrides the OAuth2/OIDC provider configuration for this Desk instance.
func (a *Credentials) SetOAuthConfig(cfg OAuthConfig) {
	cp := cfg
	a.cfgMu.Lock()
	a.oauthCfg = &cp
	a.cfgMu.Unlock()
}

// EffectiveOAuthConfig returns the explicit OAuthConfig if set, or loads it from VRN_OAUTH_* env vars.
func (a *Credentials) EffectiveOAuthConfig() OAuthConfig {
	a.cfgMu.RLock()
	cfg := a.oauthCfg
	a.cfgMu.RUnlock()
	if cfg != nil {
		return *cfg
	}
	return LoadOAuthConfigFromEnv()
}

// OAuthProviderNames returns the sorted list of enabled OAuth providers.
func (a *Credentials) OAuthProviderNames() []string {
	return a.EffectiveOAuthConfig().EnabledProviders()
}

func (a *Credentials) ExpectedSessionCookie(host string) string {

	mac := hmac.New(sha256.New, a.sessionSecret)
	mac.Write([]byte("ctx-operator-session:"))
	mac.Write([]byte(host))
	return hex.EncodeToString(mac.Sum(nil))
}

func OperatorSessionCookieNameForHost(host string) string {
	_, port, err := net.SplitHostPort(strings.TrimSpace(host))
	if err != nil || port == "" {
		return OperatorSessionCookieName
	}
	for i := 0; i < len(port); i++ {
		if port[i] < '0' || port[i] > '9' {
			return OperatorSessionCookieName
		}
	}
	return OperatorSessionCookieName + "_" + port
}

func (a *Credentials) HasValidOperatorSessionCookie(r *http.Request, host string) bool {
	expected := a.ExpectedSessionCookie(host)
	cookieName := OperatorSessionCookieNameForHost(host)
	if c, err := r.Cookie(cookieName); err == nil && constantTimeEqual(c.Value, expected) {
		return true
	}
	if cookieName != OperatorSessionCookieName {
		if c, err := r.Cookie(OperatorSessionCookieName); err == nil && constantTimeEqual(c.Value, expected) {
			return true
		}
	}
	return false
}

func (a *Credentials) IssueOperatorSessionCookie(w http.ResponseWriter, r *http.Request, host string) {
	cfg := a.ServerConfig()
	if !strings.EqualFold(EffectiveHost(r, cfg), strings.TrimSpace(host)) {
		return
	}
	expected := a.ExpectedSessionCookie(host)
	cookieName := OperatorSessionCookieNameForHost(host)
	if c, err := r.Cookie(cookieName); err == nil && constantTimeEqual(c.Value, expected) {
		return
	}
	secure := IsRequestHTTPS(r, cfg)
	http.SetCookie(w, &http.Cookie{
		Name:     cookieName,
		Value:    expected,
		Path:     "/",
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteStrictMode,
	})
	if cookieName != OperatorSessionCookieName {
		// Also set the legacy cookie name for pre-upgrade callers; concurrent
		// browser tabs on different ports remain isolated via their port-scoped cookies.
		http.SetCookie(w, &http.Cookie{
			Name:     OperatorSessionCookieName,
			Value:    expected,
			Path:     "/",
			HttpOnly: true,
			Secure:   secure,
			SameSite: http.SameSiteStrictMode,
		})
	}
}

func constantTimeEqual(a, b string) bool {
	if len(a) == 0 || len(a) != len(b) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

func (a *Credentials) resolveBearerPrincipal(r *http.Request) (deskkit.Principal, bool) {
	authz := strings.TrimSpace(r.Header.Get("Authorization"))
	if authz == "" {
		return deskkit.Principal{Role: RoleUnknown, ID: "unknown"}, false
	}
	scheme, tok, ok := strings.Cut(authz, " ")
	tok = strings.TrimSpace(tok)
	if !ok || !strings.EqualFold(scheme, "Bearer") || tok == "" {
		return deskkit.Principal{Role: RoleUnknown, ID: "unknown"}, true
	}
	if constantTimeEqual(tok, a.operatorToken) {
		return deskkit.Principal{Role: RoleOperator, ID: "operator:token"}, true
	}
	if constantTimeEqual(tok, a.agentToken) {
		return deskkit.Principal{Role: RoleAgent, ID: "agent:token"}, true
	}
	if constantTimeEqual(tok, a.connectorToken) {
		return deskkit.Principal{Role: RoleConnector, ID: "connector:token"}, true
	}
	if store := a.IdentityStore(); store != nil && IsScopedAPIToken(tok) {
		p, found, err := store.ResolveAPIToken(r.Context(), tok, r.Method, r.URL.Path)
		if err != nil {
			slog.Warn(fmt.Sprintf("auth: failed to resolve api token: %v", err))
		} else if found {
			return p, true
		}
	}
	return deskkit.Principal{Role: RoleUnknown, ID: "unknown"}, true
}

func isSafeUserSessionRequest(r *http.Request, path string) bool {
	site := r.Header.Get("Sec-Fetch-Site")
	if site == "cross-site" || site == "same-site" {
		return false
	}
	if !strings.HasPrefix(path, "/api/") {
		return site == "" || site == "none" || site == "same-origin"
	}
	if r.Method == http.MethodGet && (path == "/api/auth/me" || path == "/api/capabilities") {
		return site == "" || site == "none" || site == "same-origin"
	}
	if path == "/api/events" || path == "/api/coordinator/events" || path == "/api/coordinator/chief/stream" || strings.HasSuffix(path, "/logs/stream") ||
		(strings.HasPrefix(path, "/api/review-artifacts/") && strings.HasSuffix(path, "/content")) {
		return site == "same-origin" || (site == "" && r.Header.Get("X-VRN-Desk") == "1")
	}
	return r.Header.Get("X-VRN-Desk") == "1" && (site == "same-origin" || site == "")
}

func (a *Credentials) resolveUserSessionPrincipal(r *http.Request, path string) (deskkit.Principal, bool) {
	store := a.IdentityStore()
	if store == nil {
		return deskkit.Principal{}, false
	}
	c, err := r.Cookie(UserSessionCookieName)
	if err != nil || strings.TrimSpace(c.Value) == "" {
		return deskkit.Principal{}, false
	}
	if !isSafeUserSessionRequest(r, path) {
		return deskkit.Principal{}, false
	}
	p, found, err := store.ResolveSession(r.Context(), c.Value)
	if err != nil {
		slog.Warn(fmt.Sprintf("auth: failed to resolve user session: %v", err))
		return deskkit.Principal{}, false
	}
	if !found {
		return deskkit.Principal{}, false
	}
	return p, true
}

// ResolvePrincipal computes the caller's role strictly from verified transport credentials.
// Client-declared X-VRN-Actor NEVER grants operator or connector privileges.
func (a *Credentials) ResolvePrincipal(r *http.Request, host string) deskkit.Principal {
	path := r.URL.Path
	remote := a.IsRemote()

	// Loopback /mcp is agent-scoped in local mode; remote mode requires a verified Bearer token.
	if path == "/mcp" {
		if !remote {
			return deskkit.Principal{Role: RoleAgent, ID: "agent:mcp"}
		}
		if p, hasAuthz := a.resolveBearerPrincipal(r); hasAuthz {
			return p
		}
		return deskkit.Principal{Role: RoleUnknown, ID: "unknown"}
	}

	// 1. Bearer token authentication (static tokens or DB-backed vrn_pat_/vrn_agt_/vrn_con_).
	if p, hasAuthz := a.resolveBearerPrincipal(r); hasAuthz {
		return p
	}

	// 2. DB-backed OAuth2/OIDC user session cookie (vrn_user_session).
	if p, ok := a.resolveUserSessionPrincipal(r, path); ok {
		return p
	}

	// 3. Local browser HttpOnly SameSite=Strict session cookie bound to host (local mode only).
	if !remote && a.HasValidOperatorSessionCookie(r, host) {
		site := r.Header.Get("Sec-Fetch-Site")
		if strings.HasPrefix(path, "/api/") {
			if site == "same-origin" {
				if path == "/api/events" || path == "/api/coordinator/events" || path == "/api/coordinator/chief/stream" || strings.HasSuffix(path, "/logs/stream") || r.Header.Get("X-VRN-Desk") == "1" {
					return deskkit.Principal{Role: RoleOperator, ID: "operator:session"}
				}
			}
			return deskkit.Principal{Role: RoleUnknown, ID: "unknown"}
		}
		if strings.HasPrefix(path, "/files/") {
			if site == "" || site == "none" || site == "same-origin" {
				return deskkit.Principal{Role: RoleOperator, ID: "operator:session"}
			}
			return deskkit.Principal{Role: RoleUnknown, ID: "unknown"}
		}
		return deskkit.Principal{Role: RoleOperator, ID: "operator:session"}
	}

	// 4. Local agent CLI / hooks explicitly identifying as agent (forbidden in remote mode).
	if !remote && strings.EqualFold(strings.TrimSpace(r.Header.Get("X-VRN-Actor")), "agent") {
		if r.Header.Get("X-VRN-Desk") == "1" {
			return deskkit.Principal{Role: RoleAgent, ID: "agent:local"}
		}
	}

	// 5. Fail-closed: everything else (including bare X-VRN-Actor: operator or empty actor) is unknown.
	return deskkit.Principal{Role: RoleUnknown, ID: "unknown"}
}

type Credentials struct {
	authOnce                                  sync.Once
	cfgMu                                     sync.RWMutex
	serverCfg                                 ServerConfig
	identityStore                             *IdentityStore
	oauthCfg                                  *OAuthConfig
	operatorToken, connectorToken, agentToken string
	sessionSecret                             []byte
}

func (a *Credentials) SessionSecret() []byte { return bytes.Clone(a.sessionSecret) }
