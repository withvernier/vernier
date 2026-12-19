package desk

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/pgops"
)

// Keep the Desk API source-compatible for callers that import these types.
type PrincipalRole = deskkit.PrincipalRole

// Principal keeps canAccessAPI and the route registry local to the HTTP host.
type Principal deskkit.Principal

func (p Principal) IsOperator() bool     { return deskkit.Principal(p).IsOperator() }
func (p Principal) IsAgent() bool        { return deskkit.Principal(p).IsAgent() }
func (p Principal) IsConnector() bool    { return deskkit.Principal(p).IsConnector() }
func (p Principal) CommandActor() string { return deskkit.Principal(p).CommandActor() }

const (
	RoleOperator  = deskkit.RoleOperator
	RoleAgent     = deskkit.RoleAgent
	RoleConnector = deskkit.RoleConnector
	RoleUnknown   = deskkit.RoleUnknown

	operatorSessionCookieName    = "ctx_operator_session"
	operatorTokenFileName        = "operator.token"
	connectorTokenFileName       = "connector.token"
	sessionSecretDerivationLabel = "vrn-session-secret-v1"
)

func withPrincipal(ctx context.Context, p Principal) context.Context {
	return deskkit.WithPrincipal(ctx, deskkit.Principal(p))
}

func principalFromContext(ctx context.Context) Principal {
	return Principal(deskkit.PrincipalFromContext(ctx))
}

func randomHexToken(numBytes int) string {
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
	tok := randomHexToken(32)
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

func (a *App) ensureAuth() {
	a.authOnce.Do(func() {
		if a.authRoot != "" {
			if tok, err := loadOrCreateTokenFile(filepath.Join(a.authRoot, operatorTokenFileName)); err == nil {
				a.operatorToken = tok
			}
			if tok, err := loadOrCreateTokenFile(filepath.Join(a.authRoot, connectorTokenFileName)); err == nil {
				a.connectorToken = tok
			}
		}
		if a.operatorToken == "" {
			a.operatorToken = randomHexToken(32)
		}
		if a.connectorToken == "" {
			a.connectorToken = randomHexToken(32)
		}
		a.sessionSecret = deriveSessionSecret(a.operatorToken)
	})
}

// OperatorToken returns the per-instance operator bearer token (stored 0600 in $DATA_DIR/operator.token).
func (a *App) OperatorToken() string {
	a.ensureAuth()
	return a.operatorToken
}

// ConnectorToken returns the per-instance external connector token (stored 0600 in $DATA_DIR/connector.token).
func (a *App) ConnectorToken() string {
	a.ensureAuth()
	return a.connectorToken
}

func (a *App) expectedSessionCookie(host string) string {
	a.ensureAuth()
	mac := hmac.New(sha256.New, a.sessionSecret)
	mac.Write([]byte("ctx-operator-session:"))
	mac.Write([]byte(host))
	return hex.EncodeToString(mac.Sum(nil))
}

func operatorSessionCookieNameForHost(host string) string {
	_, port, err := net.SplitHostPort(strings.TrimSpace(host))
	if err != nil || port == "" {
		return operatorSessionCookieName
	}
	for i := 0; i < len(port); i++ {
		if port[i] < '0' || port[i] > '9' {
			return operatorSessionCookieName
		}
	}
	return operatorSessionCookieName + "_" + port
}

func (a *App) hasValidOperatorSessionCookie(r *http.Request, host string) bool {
	expected := a.expectedSessionCookie(host)
	cookieName := operatorSessionCookieNameForHost(host)
	if c, err := r.Cookie(cookieName); err == nil && constantTimeEqual(c.Value, expected) {
		return true
	}
	if cookieName != operatorSessionCookieName {
		if c, err := r.Cookie(operatorSessionCookieName); err == nil && constantTimeEqual(c.Value, expected) {
			return true
		}
	}
	return false
}

func (a *App) issueOperatorSessionCookie(w http.ResponseWriter, r *http.Request, host string) {
	if r.Host != host {
		return
	}
	expected := a.expectedSessionCookie(host)
	cookieName := operatorSessionCookieNameForHost(host)
	if c, err := r.Cookie(cookieName); err == nil && constantTimeEqual(c.Value, expected) {
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     cookieName,
		Value:    expected,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
	})
	if cookieName != operatorSessionCookieName {
		// Also set the legacy cookie name for pre-upgrade callers; concurrent
		// browser tabs on different ports remain isolated via their port-scoped cookies.
		http.SetCookie(w, &http.Cookie{
			Name:     operatorSessionCookieName,
			Value:    expected,
			Path:     "/",
			HttpOnly: true,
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

// ResolvePrincipal computes the caller's role strictly from verified transport credentials.
// Client-declared X-VRN-Actor NEVER grants operator or connector privileges.
func (a *App) ResolvePrincipal(r *http.Request, host string) Principal {
	a.ensureAuth()
	path := r.URL.Path

	// Loopback /mcp is strictly agent-scoped (read-only + quarantine sdd_propose_note).
	if path == "/mcp" {
		return Principal{Role: RoleAgent, ID: "agent:mcp"}
	}

	// 1. Bearer token authentication (operator.token or connector.token).
	if authz := strings.TrimSpace(r.Header.Get("Authorization")); authz != "" {
		scheme, tok, ok := strings.Cut(authz, " ")
		tok = strings.TrimSpace(tok)
		if !ok || !strings.EqualFold(scheme, "Bearer") || tok == "" {
			return Principal{Role: RoleUnknown, ID: "unknown"}
		}
		if constantTimeEqual(tok, a.operatorToken) {
			return Principal{Role: RoleOperator, ID: "operator:token"}
		}
		if constantTimeEqual(tok, a.connectorToken) {
			return Principal{Role: RoleConnector, ID: "connector:token"}
		}
		return Principal{Role: RoleUnknown, ID: "unknown"}
	}

	// 2. Browser HttpOnly SameSite=Strict session cookie bound to host (port-scoped with legacy fallback).
	if a.hasValidOperatorSessionCookie(r, host) {
		site := r.Header.Get("Sec-Fetch-Site")
		if strings.HasPrefix(path, "/api/") {
			if site == "same-origin" {
				if path == "/api/events" || path == "/api/coordinator/events" || path == "/api/coordinator/chief/stream" || strings.HasSuffix(path, "/logs/stream") || r.Header.Get("X-VRN-Desk") == "1" {
					return Principal{Role: RoleOperator, ID: "operator:session"}
				}
			}
			return Principal{Role: RoleUnknown, ID: "unknown"}
		}
		if strings.HasPrefix(path, "/files/") {
			if site == "" || site == "none" || site == "same-origin" {
				return Principal{Role: RoleOperator, ID: "operator:session"}
			}
			return Principal{Role: RoleUnknown, ID: "unknown"}
		}
		return Principal{Role: RoleOperator, ID: "operator:session"}
	}

	// 3. Local agent CLI / hooks explicitly identifying as agent (restricted to agent allowlist & public projection).
	if strings.EqualFold(strings.TrimSpace(r.Header.Get("X-VRN-Actor")), "agent") {
		if r.Header.Get("X-VRN-Desk") == "1" {
			return Principal{Role: RoleAgent, ID: "agent:local"}
		}
	}

	// 4. Fail-closed: everything else (including bare X-VRN-Actor: operator or empty actor) is unknown.
	return Principal{Role: RoleUnknown, ID: "unknown"}
}

func (p Principal) canAccessAPI(method, path string) bool {
	if strings.HasPrefix(path, "/api/coordinator") {
		return p.Role == RoleOperator
	}
	if path == "/api/ingest" {
		return p.Role == RoleOperator || p.Role == RoleConnector
	}
	if path == "/api/rag/models/pull" {
		return p.Role == RoleOperator
	}
	if allowed, matched := defaultRouteRegistry.Authorize(p.Role, method, path); matched {
		return allowed
	}
	if p.Role == RoleOperator {
		return true
	}
	if p.Role != RoleAgent {
		return false
	}
	// Agent role: strict route allowlist.
	switch {
	case path == "/api/revision" && method == http.MethodGet:
		return true
	case path == "/api/openapi.json" && method == http.MethodGet:
		return true
	case path == "/api/state" && method == http.MethodGet:
		return true
	case path == "/api/day" && method == http.MethodGet:
		return true
	case path == "/api/events" && method == http.MethodGet:
		return true
	case path == "/api/action" && method == http.MethodPost:
		return true
	case strings.HasPrefix(path, "/api/commands/") && method == http.MethodGet:
		return true
	case (path == "/api/search" || path == "/api/find") && method == http.MethodPost:
		return true
	case (path == "/api/knowledge" || path == "/api/knowledge/doc") && method == http.MethodGet:
		return true
	case strings.HasPrefix(path, "/api/plan-diff/") && method == http.MethodGet:
		return true
	case strings.HasPrefix(path, "/api/git/") && path != "/api/git/merge" && path != "/api/git/merge-batch" && method == http.MethodGet:
		return true
	case (path == "/api/check-write" || path == "/api/check-outcome" || path == "/api/plan-check") && method == http.MethodPost:
		return true
	case path == "/api/zones" && (method == http.MethodGet || method == http.MethodPost):
		return true
	case path == "/api/blobs" && method == http.MethodPost:
		return true
	case strings.HasPrefix(path, "/api/blobs/") && method == http.MethodGet:
		return true
	case path == "/api/telemetry" && (method == http.MethodGet || method == http.MethodPost):
		return true
	case strings.HasPrefix(path, "/api/claims") && method == http.MethodGet:
		return true
	case method == http.MethodGet && (path == "/api/agent/coordinator/intake" || isSingleSubpath(path, "/api/agent/coordinator/intake/")):
		return true
	case method == http.MethodGet && (path == "/api/agent/coordinator/fleet/status" || isSingleSubpath(path, "/api/agent/coordinator/fleet/logs/")):
		return true
	case method == http.MethodGet && (path == "/api/agent/coordinator/journal" || isSingleSubpath(path, "/api/agent/coordinator/journal/")):
		return true
	case method == http.MethodGet && path == "/api/agent/merge-checks":
		return true
	default:
		return false
	}
}

func isSingleSubpath(path, prefix string) bool {
	rest, ok := strings.CutPrefix(path, prefix)
	return ok && rest != "" && !strings.Contains(rest, "/")
}
