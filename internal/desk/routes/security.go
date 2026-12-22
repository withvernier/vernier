package routes

import (
	"mime"
	"net/http"
	"net/netip"
	"strings"

	"vernier/internal/desk/deskkit"
)

const (
	contentSecurityPolicy = "default-src 'self'; style-src 'self' 'unsafe-inline'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'; connect-src 'self'"
	bearerAuthChallenge   = `Bearer realm="vernier"`
)

// AgentAllowedActions is the strict fail-closed allowlist of /api/action commands
// permitted for agent principals. Human decision commands (approve, return, decide,
// decide_critical, answer, take, link, dismiss, endorse_run, verify, request_sync,
// close_task, create, note) are forbidden.
var AgentAllowedActions = map[string]bool{
	"receive":            true,
	"ask":                true,
	"critical":           true,
	"plan":               true,
	"start":              true,
	"stop":               true,
	"submit":             true,
	"taint_run":          true,
	"consult":            true,
	"handoff_offer":      true,
	"handoff_accept":     true,
	"handoff_decline":    true,
	"handoff_cancel":     true,
	"record_input_check": true,
	"sync_input_checks":  true,
}

// SecurityOptions configures the shared production and test Desk security middleware.
type SecurityOptions struct {
	Host                   string
	Mode                   string
	PublicOrigin           string
	TrustedProxies         []netip.Prefix
	ServerPolicy           *ServerPolicy
	UIVersion              string
	ResolvePrincipal       func(*http.Request, string) deskkit.Principal
	Permissive             bool
	AllowMCP               bool
	MCPMaxBodyBytes        int64
	MCPProtocolVersion     string
	StreamGetMatch         func(path string) bool
	RequireMergeSameOrigin func(*http.Request) bool
	BodyLimit              func(*http.Request) int64
	OverridePrincipal      func(*http.Request, string, deskkit.Principal) deskkit.Principal
	CanAccess              func(deskkit.Principal, string, string) bool
	CheckFilesACL          bool
}

func (o SecurityOptions) isRemote() bool {
	if o.ServerPolicy != nil && o.ServerPolicy.IsRemote() {
		return true
	}
	return strings.EqualFold(strings.TrimSpace(o.Mode), "remote")
}

func (o SecurityOptions) resolvedPolicy() ServerPolicy {
	if o.ServerPolicy != nil {
		p := *o.ServerPolicy
		if p.Mode == "" {
			p.Mode = o.Mode
		}
		if p.PublicOrigin == "" {
			p.PublicOrigin = o.PublicOrigin
		}
		return p
	}
	return ServerPolicy{Mode: o.Mode, PublicOrigin: o.PublicOrigin}
}

// SecurityMiddleware enforces security headers, Host/Origin/CrossOriginProtection checks,
// MCP guards, body limits, /files/ ACL, and deny-by-default /api/* route authorization.
func SecurityMiddleware(opts SecurityOptions) func(http.Handler) http.Handler {
	expectedOrigin := ExpectedOrigin(opts.Host, opts.PublicOrigin)
	policy := opts.resolvedPolicy()
	cp := http.NewCrossOriginProtection()
	if strings.TrimSpace(opts.PublicOrigin) != "" {
		_ = cp.AddTrustedOrigin(expectedOrigin)
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			applySecurityHeaders(w, r, opts.UIVersion)
			r = r.WithContext(WithServerPolicy(r.Context(), policy))
			if opts.Permissive {
				p := resolvePrincipal(opts, r)
				next.ServeHTTP(w, r.WithContext(deskkit.WithPrincipal(r.Context(), p)))
				return
			}
			eff := ResolveEffectiveRequest(r, opts.TrustedProxies)
			if !HostMatches(eff.Host, opts.Host) {
				deskkit.WriteSecurityError(w, r, http.StatusForbidden, hostMismatchMessage(opts.isRemote()))
				return
			}
			if isPublicAuthFlowRequest(r) {
				next.ServeHTTP(w, r)
				return
			}
			if strings.HasPrefix(r.URL.Path, "/api/") && r.Header.Get("Sec-Fetch-Site") == "cross-site" {
				deskkit.WriteSecurityError(w, r, http.StatusForbidden, hostMismatchMessage(opts.isRemote()))
				return
			}
			if opts.AllowMCP && r.URL.Path == "/mcp" {
				if !checkMCPRequest(w, r, cp, opts, expectedOrigin) {
					return
				}
				p := resolvePrincipal(opts, r)
				if !checkMCPPrincipal(w, r, p, opts) {
					return
				}
				next.ServeHTTP(w, r.WithContext(deskkit.WithPrincipal(r.Context(), p)))
				return
			}
			if r.Header.Get("Sec-Fetch-Site") == "cross-site" || cp.Check(r) != nil {
				deskkit.WriteSecurityError(w, r, http.StatusForbidden, "Недоступный источник")
				return
			}
			hasBearer := hasBearerAuthorization(r)
			if !checkAPIOriginAndLimits(w, r, opts, expectedOrigin, hasBearer) {
				return
			}
			p := resolvePrincipal(opts, r)
			if opts.OverridePrincipal != nil {
				p = opts.OverridePrincipal(r, opts.Host, p)
			}
			if !checkMergeSameOrigin(w, r, p, opts, hasBearer) {
				return
			}
			if !checkRequestACL(w, r, p, opts) {
				return
			}
			next.ServeHTTP(w, r.WithContext(deskkit.WithPrincipal(r.Context(), p)))
		})
	}
}

func hostMismatchMessage(remote bool) string {
	if remote {
		return "Недопустимый заголовок Host"
	}
	return "Откройте приложение по локальному адресу"
}

func hasBearerAuthorization(r *http.Request) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(r.Header.Get("Authorization"))), "bearer ")
}

func applySecurityHeaders(w http.ResponseWriter, r *http.Request, uiVersion string) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Security-Policy", contentSecurityPolicy)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	if uiVersion != "" && strings.HasPrefix(r.URL.Path, "/api/") {
		w.Header().Set("X-VRN-UI-Version", uiVersion)
	}
}

func resolvePrincipal(opts SecurityOptions, r *http.Request) deskkit.Principal {
	if opts.ResolvePrincipal == nil {
		return deskkit.Principal{Role: deskkit.RoleUnknown, ID: "unknown"}
	}
	return opts.ResolvePrincipal(r, opts.Host)
}

func checkMCPRequest(w http.ResponseWriter, r *http.Request, cp *http.CrossOriginProtection, opts SecurityOptions, expectedOrigin string) bool {
	if cp.Check(r) != nil || r.Header.Get("Sec-Fetch-Site") == "cross-site" {
		http.Error(w, "Межсайтовые запросы к /mcp запрещены", http.StatusForbidden)
		return false
	}
	if orig := r.Header.Get("Origin"); orig != "" && !strings.EqualFold(orig, expectedOrigin) {
		http.Error(w, "Недоступный источник для /mcp", http.StatusForbidden)
		return false
	}
	if opts.MCPMaxBodyBytes > 0 && r.ContentLength > opts.MCPMaxBodyBytes {
		http.Error(w, "Тело MCP-запроса превышает 128 КиБ", http.StatusRequestEntityTooLarge)
		return false
	}
	if opts.MCPProtocolVersion != "" {
		w.Header().Set("MCP-Protocol-Version", opts.MCPProtocolVersion)
	}
	if opts.MCPMaxBodyBytes > 0 {
		r.Body = http.MaxBytesReader(w, r.Body, opts.MCPMaxBodyBytes)
	}
	return true
}

func checkMCPPrincipal(w http.ResponseWriter, r *http.Request, p deskkit.Principal, opts SecurityOptions) bool {
	if !opts.isRemote() {
		return true
	}
	if p.IsAgent() || p.IsOperator() {
		return true
	}
	if p.Role == deskkit.RoleUnknown {
		w.Header().Set("WWW-Authenticate", bearerAuthChallenge)
		deskkit.WriteSecurityError(w, r, http.StatusUnauthorized, "Для доступа к /mcp требуется Bearer-токен.")
		return false
	}
	deskkit.WriteSecurityError(w, r, http.StatusForbidden, "Недостаточно прав для доступа к /mcp.")
	return false
}

func isPublicCapabilitiesRequest(r *http.Request) bool {
	return r.Method == http.MethodGet && r.URL.Path == "/api/capabilities"
}

func isAuthMeRequest(r *http.Request) bool {
	return r.Method == http.MethodGet && r.URL.Path == "/api/auth/me"
}

func isAuthLogoutRequest(r *http.Request) bool {
	return r.Method == http.MethodPost && r.URL.Path == "/api/auth/logout"
}

func isAuthSessionRequest(r *http.Request) bool {
	return r.Method == http.MethodPost && r.URL.Path == "/api/auth/session"
}

func isPublicAuthFlowRequest(r *http.Request) bool {
	if r.Method != http.MethodGet {
		return false
	}
	return strings.HasPrefix(r.URL.Path, "/api/auth/login/") || strings.HasPrefix(r.URL.Path, "/api/auth/callback/")
}

func checkAPIOriginAndLimits(w http.ResponseWriter, r *http.Request, opts SecurityOptions, expectedOrigin string, hasBearer bool) bool {
	if r.Method == http.MethodGet && opts.StreamGetMatch != nil && opts.StreamGetMatch(r.URL.Path) {
		site, orig := r.Header.Get("Sec-Fetch-Site"), r.Header.Get("Origin")
		if site == "cross-site" || site == "same-site" ||
			(orig != "" && !strings.EqualFold(orig, expectedOrigin)) ||
			(!hasBearer && r.Header.Get("X-VRN-Desk") != "1" && site != "same-origin") {
			deskkit.WriteSecurityError(w, r, http.StatusForbidden, "Недоступный источник")
			return false
		}
		return true
	}
	if !strings.HasPrefix(r.URL.Path, "/api/") {
		return true
	}
	if isPublicCapabilitiesRequest(r) || isAuthMeRequest(r) {
		if orig := r.Header.Get("Origin"); orig != "" && !strings.EqualFold(orig, expectedOrigin) {
			deskkit.WriteSecurityError(w, r, http.StatusForbidden, "Недоступный источник")
			return false
		}
		return true
	}
	if hasBearer {
		if orig := r.Header.Get("Origin"); orig != "" && !strings.EqualFold(orig, expectedOrigin) {
			deskkit.WriteSecurityError(w, r, http.StatusForbidden, "Недоступный источник")
			return false
		}
	} else if r.Header.Get("X-VRN-Desk") != "1" || (r.Method == http.MethodPost && !strings.EqualFold(r.Header.Get("Origin"), expectedOrigin)) {
		deskkit.WriteSecurityError(w, r, http.StatusForbidden, "Недоступный источник")
		return false
	}
	if opts.BodyLimit != nil {
		r.Body = http.MaxBytesReader(w, r.Body, opts.BodyLimit(r))
	}
	return true
}

func checkMergeSameOrigin(w http.ResponseWriter, r *http.Request, p deskkit.Principal, opts SecurityOptions, hasBearer bool) bool {
	if opts.RequireMergeSameOrigin == nil || !opts.RequireMergeSameOrigin(r) {
		return true
	}
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || media != "application/json" {
		deskkit.WriteSecurityError(w, r, http.StatusForbidden, "Откройте письмо в рабочей почте проекта.")
		return false
	}
	site := r.Header.Get("Sec-Fetch-Site")
	if opts.isRemote() && hasBearer && p.CanReviewOrMerge() {
		if site == "" || site == "none" || site == "same-origin" {
			return true
		}
		deskkit.WriteSecurityError(w, r, http.StatusForbidden, "Откройте письмо в рабочей почте проекта.")
		return false
	}
	if site != "same-origin" {
		deskkit.WriteSecurityError(w, r, http.StatusForbidden, "Откройте письмо в рабочей почте проекта.")
		return false
	}
	return true
}

func checkRequestACL(w http.ResponseWriter, r *http.Request, p deskkit.Principal, opts SecurityOptions) bool {
	if isPublicCapabilitiesRequest(r) || isAuthMeRequest(r) || isAuthLogoutRequest(r) || isAuthSessionRequest(r) {
		return true
	}
	if opts.isRemote() && r.URL.Path == "/metrics" {
		if p.CanAdmin() {
			return true
		}
		if p.Role == deskkit.RoleUnknown {
			w.Header().Set("WWW-Authenticate", bearerAuthChallenge)
			deskkit.WriteSecurityError(w, r, http.StatusUnauthorized, "Для доступа к /metrics требуется авторизация оператора.")
			return false
		}
		deskkit.WriteSecurityError(w, r, http.StatusForbidden, "Доступ к /metrics разрешён только администратору.")
		return false
	}
	if strings.HasPrefix(r.URL.Path, "/api/") {
		allowed := opts.CanAccess != nil && opts.CanAccess(p, r.Method, r.URL.Path)
		if !allowed {
			if opts.isRemote() && p.Role == deskkit.RoleUnknown {
				w.Header().Set("WWW-Authenticate", bearerAuthChallenge)
				deskkit.WriteSecurityError(w, r, http.StatusUnauthorized, "Требуется аутентификация.")
				return false
			}
			deskkit.WriteSecurityError(w, r, http.StatusForbidden, "Недостаточно прав для выполнения операции.")
			return false
		}
		return true
	}
	if opts.CheckFilesACL && strings.HasPrefix(r.URL.Path, "/files/") {
		if !p.IsOperator() && !p.IsAgent() {
			if opts.isRemote() && p.Role == deskkit.RoleUnknown {
				w.Header().Set("WWW-Authenticate", bearerAuthChallenge)
				deskkit.WriteSecurityError(w, r, http.StatusUnauthorized, "Требуется аутентификация.")
				return false
			}
			deskkit.WriteSecurityError(w, r, http.StatusForbidden, "Откройте документ из письма")
			return false
		}
	}
	return true
}
