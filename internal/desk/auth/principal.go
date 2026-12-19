package auth

import (
	"bytes"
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
			}
			if tok, err := loadOrCreateTokenFile(filepath.Join(root, connectorTokenFileName)); err == nil {
				a.connectorToken = tok
			}
		}
		if a.operatorToken == "" {
			a.operatorToken = RandomHexToken(32)
		}
		if a.connectorToken == "" {
			a.connectorToken = RandomHexToken(32)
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
	if r.Host != host {
		return
	}
	expected := a.ExpectedSessionCookie(host)
	cookieName := OperatorSessionCookieNameForHost(host)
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
	if cookieName != OperatorSessionCookieName {
		// Also set the legacy cookie name for pre-upgrade callers; concurrent
		// browser tabs on different ports remain isolated via their port-scoped cookies.
		http.SetCookie(w, &http.Cookie{
			Name:     OperatorSessionCookieName,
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
func (a *Credentials) ResolvePrincipal(r *http.Request, host string) deskkit.Principal {

	path := r.URL.Path

	// Loopback /mcp is strictly agent-scoped (read-only + quarantine sdd_propose_note).
	if path == "/mcp" {
		return deskkit.Principal{Role: RoleAgent, ID: "agent:mcp"}
	}

	// 1. Bearer token authentication (operator.token or connector.token).
	if authz := strings.TrimSpace(r.Header.Get("Authorization")); authz != "" {
		scheme, tok, ok := strings.Cut(authz, " ")
		tok = strings.TrimSpace(tok)
		if !ok || !strings.EqualFold(scheme, "Bearer") || tok == "" {
			return deskkit.Principal{Role: RoleUnknown, ID: "unknown"}
		}
		if constantTimeEqual(tok, a.operatorToken) {
			return deskkit.Principal{Role: RoleOperator, ID: "operator:token"}
		}
		if constantTimeEqual(tok, a.connectorToken) {
			return deskkit.Principal{Role: RoleConnector, ID: "connector:token"}
		}
		return deskkit.Principal{Role: RoleUnknown, ID: "unknown"}
	}

	// 2. Browser HttpOnly SameSite=Strict session cookie bound to host (port-scoped with legacy fallback).
	if a.HasValidOperatorSessionCookie(r, host) {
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

	// 3. Local agent CLI / hooks explicitly identifying as agent (restricted to agent allowlist & public projection).
	if strings.EqualFold(strings.TrimSpace(r.Header.Get("X-VRN-Actor")), "agent") {
		if r.Header.Get("X-VRN-Desk") == "1" {
			return deskkit.Principal{Role: RoleAgent, ID: "agent:local"}
		}
	}

	// 4. Fail-closed: everything else (including bare X-VRN-Actor: operator or empty actor) is unknown.
	return deskkit.Principal{Role: RoleUnknown, ID: "unknown"}
}

type Credentials struct {
	authOnce                      sync.Once
	operatorToken, connectorToken string
	sessionSecret                 []byte
}

func (a *Credentials) SessionSecret() []byte { return bytes.Clone(a.sessionSecret) }
