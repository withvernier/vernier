package routes

import (
	"mime"
	"net/http"
	"strings"

	"vernier/internal/desk/deskkit"
)

const contentSecurityPolicy = "default-src 'self'; style-src 'self' 'unsafe-inline'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'; connect-src 'self'"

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

// SecurityMiddleware enforces security headers, Host/Origin/CrossOriginProtection checks,
// MCP guards, body limits, /files/ ACL, and deny-by-default /api/* route authorization.
func SecurityMiddleware(opts SecurityOptions) func(http.Handler) http.Handler {
	cp := http.NewCrossOriginProtection()
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			applySecurityHeaders(w, r, opts.UIVersion)
			if opts.Permissive {
				p := resolvePrincipal(opts, r)
				next.ServeHTTP(w, r.WithContext(deskkit.WithPrincipal(r.Context(), p)))
				return
			}
			if r.Host != opts.Host || (strings.HasPrefix(r.URL.Path, "/api/") && r.Header.Get("Sec-Fetch-Site") == "cross-site") {
				deskkit.WriteSecurityError(w, r, http.StatusForbidden, "Откройте приложение по локальному адресу")
				return
			}
			if opts.AllowMCP && r.URL.Path == "/mcp" {
				if !checkMCPRequest(w, r, cp, opts) {
					return
				}
				p := resolvePrincipal(opts, r)
				next.ServeHTTP(w, r.WithContext(deskkit.WithPrincipal(r.Context(), p)))
				return
			}
			if cp.Check(r) != nil {
				deskkit.WriteSecurityError(w, r, http.StatusForbidden, "Недоступный источник")
				return
			}
			if !checkAPIOriginAndLimits(w, r, opts) {
				return
			}
			p := resolvePrincipal(opts, r)
			if opts.OverridePrincipal != nil {
				p = opts.OverridePrincipal(r, opts.Host, p)
			}
			if !checkRequestACL(w, r, p, opts) {
				return
			}
			next.ServeHTTP(w, r.WithContext(deskkit.WithPrincipal(r.Context(), p)))
		})
	}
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

func checkMCPRequest(w http.ResponseWriter, r *http.Request, cp *http.CrossOriginProtection, opts SecurityOptions) bool {
	if cp.Check(r) != nil || r.Header.Get("Sec-Fetch-Site") == "cross-site" {
		http.Error(w, "Межсайтовые запросы к /mcp запрещены", http.StatusForbidden)
		return false
	}
	if orig := r.Header.Get("Origin"); orig != "" && orig != "http://"+opts.Host {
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

func checkAPIOriginAndLimits(w http.ResponseWriter, r *http.Request, opts SecurityOptions) bool {
	hasBearer := strings.HasPrefix(strings.ToLower(strings.TrimSpace(r.Header.Get("Authorization"))), "bearer ")
	if r.Method == http.MethodGet && opts.StreamGetMatch != nil && opts.StreamGetMatch(r.URL.Path) {
		site, orig := r.Header.Get("Sec-Fetch-Site"), r.Header.Get("Origin")
		if site == "cross-site" || site == "same-site" ||
			(orig != "" && orig != "http://"+opts.Host) ||
			(!hasBearer && r.Header.Get("X-VRN-Desk") != "1" && site != "same-origin") {
			deskkit.WriteSecurityError(w, r, http.StatusForbidden, "Недоступный источник")
			return false
		}
		return true
	}
	if !strings.HasPrefix(r.URL.Path, "/api/") {
		return true
	}
	if hasBearer {
		if orig := r.Header.Get("Origin"); orig != "" && orig != "http://"+opts.Host {
			deskkit.WriteSecurityError(w, r, http.StatusForbidden, "Недоступный источник")
			return false
		}
	} else if r.Header.Get("X-VRN-Desk") != "1" || (r.Method == http.MethodPost && r.Header.Get("Origin") != "http://"+opts.Host) {
		deskkit.WriteSecurityError(w, r, http.StatusForbidden, "Недоступный источник")
		return false
	}
	if opts.RequireMergeSameOrigin != nil && opts.RequireMergeSameOrigin(r) {
		media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if err != nil || media != "application/json" || r.Header.Get("Sec-Fetch-Site") != "same-origin" {
			deskkit.WriteSecurityError(w, r, http.StatusForbidden, "Откройте письмо в рабочей почте проекта.")
			return false
		}
	}
	if opts.BodyLimit != nil {
		r.Body = http.MaxBytesReader(w, r.Body, opts.BodyLimit(r))
	}
	return true
}

func checkRequestACL(w http.ResponseWriter, r *http.Request, p deskkit.Principal, opts SecurityOptions) bool {
	if strings.HasPrefix(r.URL.Path, "/api/") {
		allowed := opts.CanAccess != nil && opts.CanAccess(p, r.Method, r.URL.Path)
		if !allowed {
			deskkit.WriteSecurityError(w, r, http.StatusForbidden, "Недостаточно прав для выполнения операции.")
			return false
		}
		return true
	}
	if opts.CheckFilesACL && strings.HasPrefix(r.URL.Path, "/files/") {
		if !p.IsOperator() && !p.IsAgent() {
			deskkit.WriteSecurityError(w, r, http.StatusForbidden, "Откройте документ из письма")
			return false
		}
	}
	return true
}
