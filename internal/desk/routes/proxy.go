package routes

import (
	"context"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"vernier/internal/desk/deskkit"
)

// ServerPolicy carries immutable per-request server perimeter policy through context.
type ServerPolicy struct {
	Mode                  string
	PublicOrigin          string
	ProjectPrefix         string
	RAGAllowedRoots       []string
	RunnerAllowedBinaries []string
	MCPAllowedOrigins     []string
	AuthProviders         []string
}

// IsRemote reports whether the server is running in remote mode.
func (p ServerPolicy) IsRemote() bool {
	return strings.EqualFold(strings.TrimSpace(p.Mode), "remote")
}

// NormalizedMode returns "remote" or "local".
func (p ServerPolicy) NormalizedMode() string {
	if p.IsRemote() {
		return "remote"
	}
	return "local"
}

type serverPolicyCtxKey struct{}

// WithServerPolicy attaches ServerPolicy to ctx.
func WithServerPolicy(ctx context.Context, p ServerPolicy) context.Context {
	return context.WithValue(ctx, serverPolicyCtxKey{}, p)
}

// ServerPolicyFromContext retrieves the ServerPolicy attached to ctx, defaulting to local mode.
func ServerPolicyFromContext(ctx context.Context) ServerPolicy {
	if ctx == nil {
		return ServerPolicy{Mode: "local"}
	}
	if p, ok := ctx.Value(serverPolicyCtxKey{}).(ServerPolicy); ok {
		return p
	}
	return ServerPolicy{Mode: "local"}
}

type writeDeadlineExtenderCtxKey struct{}

// WithWriteDeadlineExtender attaches a callback that extends the HTTP response write deadline.
func WithWriteDeadlineExtender(ctx context.Context, fn func(time.Duration) error) context.Context {
	if fn == nil {
		return ctx
	}
	return context.WithValue(ctx, writeDeadlineExtenderCtxKey{}, fn)
}

// ExtendWriteDeadline extends the HTTP response write deadline if an extender was installed on ctx.
func ExtendWriteDeadline(ctx context.Context, d time.Duration) error {
	if ctx == nil || d <= 0 {
		return nil
	}
	if fn, ok := ctx.Value(writeDeadlineExtenderCtxKey{}).(func(time.Duration) error); ok && fn != nil {
		return fn(d)
	}
	return nil
}

// EffectiveRequestInfo describes the effective host, scheme, and client IP after
// applying trusted reverse-proxy headers only when RemoteAddr is trusted.
type EffectiveRequestInfo struct {
	Host             string
	Proto            string
	ClientIP         string
	FromTrustedProxy bool
}

// IsTrustedProxyAddr reports whether remoteAddr matches any trusted proxy prefix.
func IsTrustedProxyAddr(remoteAddr string, trusted []netip.Prefix) bool {
	if len(trusted) == 0 || strings.TrimSpace(remoteAddr) == "" {
		return false
	}
	addr, ok := parseRemoteIP(remoteAddr)
	if !ok {
		return false
	}
	for _, pfx := range trusted {
		if pfx.Contains(addr) {
			return true
		}
	}
	return false
}

func parseRemoteIP(remoteAddr string) (netip.Addr, bool) {
	host := strings.TrimSpace(remoteAddr)
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	addr, err := netip.ParseAddr(strings.Trim(host, "[]"))
	if err != nil {
		return netip.Addr{}, false
	}
	return addr.Unmap(), true
}

// ResolveEffectiveRequest computes effective Host, Proto, and ClientIP while ignoring
// X-Forwarded-* headers whenever RemoteAddr is outside trusted.
func ResolveEffectiveRequest(r *http.Request, trusted []netip.Prefix) EffectiveRequestInfo {
	info := EffectiveRequestInfo{
		Host:  strings.TrimSpace(r.Host),
		Proto: "http",
	}
	if r.TLS != nil {
		info.Proto = "https"
	}
	if addr, ok := parseRemoteIP(r.RemoteAddr); ok {
		info.ClientIP = addr.String()
	}
	if !IsTrustedProxyAddr(r.RemoteAddr, trusted) {
		return info
	}
	info.FromTrustedProxy = true
	if fwdHost := firstForwardedToken(r.Header.Get("X-Forwarded-Host")); fwdHost != "" {
		info.Host = fwdHost
	}
	if fwdProto := strings.ToLower(firstForwardedToken(r.Header.Get("X-Forwarded-Proto"))); fwdProto == "http" || fwdProto == "https" {
		info.Proto = fwdProto
	}
	if fwdFor := firstForwardedToken(r.Header.Get("X-Forwarded-For")); fwdFor != "" {
		if addr, ok := parseRemoteIP(fwdFor); ok {
			info.ClientIP = addr.String()
		}
	}
	return info
}

func firstForwardedToken(raw string) string {
	first, _, _ := strings.Cut(raw, ",")
	return strings.TrimSpace(first)
}

// ExpectedOrigin computes the canonical allowed Origin header for the server.
func ExpectedOrigin(host, publicOrigin string) string {
	if trimmed := strings.TrimRight(strings.TrimSpace(publicOrigin), "/"); trimmed != "" {
		return trimmed
	}
	return "http://" + strings.TrimSpace(host)
}

// HostMatches compares an incoming effective Host header with the configured expected host.
func HostMatches(actual, expected string) bool {
	return strings.EqualFold(strings.TrimSpace(actual), strings.TrimSpace(expected))
}

// AuthProviderInfo describes an enabled OAuth2/OIDC sign-in provider for thin clients.
type AuthProviderInfo struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	LoginURL string `json:"login_url"`
}

// CapabilitiesResponse is returned by GET /api/capabilities for thin-client UI adaptation.
type CapabilitiesResponse struct {
	Mode                string             `json:"mode"`
	LocalWorkspaceTools bool               `json:"local_workspace_tools"`
	CanManageRunners    bool               `json:"can_manage_runners"`
	CanBackup           bool               `json:"can_backup"`
	CanAdmin            bool               `json:"can_admin"`
	CanManageRAG        bool               `json:"can_manage_rag"`
	SyncCheckoutEnabled bool               `json:"sync_checkout_enabled"`
	AuthRequired        bool               `json:"auth_required"`
	TokenLoginEnabled   bool               `json:"token_login_enabled"`
	AuthProviders       []AuthProviderInfo `json:"auth_providers" nullable:"false"`
	ProjectPrefix       string             `json:"project_prefix,omitempty"`
}

func authProviderDisplayName(id string) string {
	switch id {
	case "github":
		return "GitHub"
	case "gitlab":
		return "GitLab"
	case "gitea":
		return "Gitea"
	default:
		return id
	}
}

func buildAuthProviderInfos(raw []string) []AuthProviderInfo {
	providers := make([]AuthProviderInfo, 0, len(raw))
	for _, entry := range raw {
		id := strings.ToLower(strings.TrimSpace(entry))
		if id == "" {
			continue
		}
		providers = append(providers, AuthProviderInfo{
			ID:       id,
			Name:     authProviderDisplayName(id),
			LoginURL: "/api/auth/login/" + id,
		})
	}
	return providers
}

// BuildCapabilities computes the thin-client capability payload for the active server policy and caller.
func BuildCapabilities(policy ServerPolicy, p deskkit.Principal) CapabilitiesResponse {
	providers := buildAuthProviderInfos(policy.AuthProviders)
	projectPrefix := strings.TrimSpace(policy.ProjectPrefix)
	if policy.IsRemote() {
		canAdmin := p.CanAdmin()
		return CapabilitiesResponse{
			Mode:                "remote",
			LocalWorkspaceTools: false,
			CanManageRunners:    false,
			CanBackup:           canAdmin,
			CanAdmin:            canAdmin,
			CanManageRAG:        canAdmin,
			SyncCheckoutEnabled: false,
			AuthRequired:        true,
			TokenLoginEnabled:   true,
			AuthProviders:       providers,
			ProjectPrefix:       projectPrefix,
		}
	}
	canAdmin := p.Role == deskkit.RoleUnknown || p.CanAdmin()
	return CapabilitiesResponse{
		Mode:                "local",
		LocalWorkspaceTools: true,
		CanManageRunners:    true,
		CanBackup:           true,
		CanAdmin:            canAdmin,
		CanManageRAG:        canAdmin,
		SyncCheckoutEnabled: true,
		AuthRequired:        false,
		TokenLoginEnabled:   false,
		AuthProviders:       providers,
		ProjectPrefix:       projectPrefix,
	}
}
