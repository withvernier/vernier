package auth

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
)

// ServerMode defines whether vrn-desk runs as a local single-user workstation
// server or as a network-facing remote server behind an HTTPS reverse proxy.
type ServerMode string

const (
	ModeLocal  ServerMode = "local"
	ModeRemote ServerMode = "remote"

	AgentTokenFileName = "agent.token"
	AgentTokenEnvVar   = "VRN_AGENT_TOKEN"
)

// ServerConfig holds runtime perimeter settings for a Desk instance.
type ServerConfig struct {
	Mode                  ServerMode
	PublicOrigin          string
	TrustedProxies        []netip.Prefix
	RAGAllowedRoots       []string
	RunnerAllowedBinaries []string
	MCPAllowedOrigins     []string
}

// IsRemote reports whether the server is configured for remote mode.
func (c ServerConfig) IsRemote() bool {
	return c.Mode == ModeRemote
}

// NormalizedMode returns ModeRemote for remote mode and ModeLocal otherwise.
func (c ServerConfig) NormalizedMode() ServerMode {
	if c.Mode == ModeRemote {
		return ModeRemote
	}
	return ModeLocal
}

// ParseServerMode parses a CLI/env mode string, defaulting empty to ModeLocal.
func ParseServerMode(raw string) (ServerMode, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", string(ModeLocal):
		return ModeLocal, nil
	case string(ModeRemote):
		return ModeRemote, nil
	default:
		return "", fmt.Errorf("некорректный режим сервера %q (допустимы: local, remote)", raw)
	}
}

// ParseCSVList splits a comma-separated list into trimmed non-empty entries.
func ParseCSVList(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

// ParseTrustedProxies parses a comma-separated list of IP addresses or CIDRs.
func ParseTrustedProxies(raw string) ([]netip.Prefix, error) {
	entries := ParseCSVList(raw)
	if len(entries) == 0 {
		return nil, nil
	}
	out := make([]netip.Prefix, 0, len(entries))
	for _, item := range entries {
		if strings.Contains(item, "/") {
			pfx, err := netip.ParsePrefix(item)
			if err != nil {
				return nil, fmt.Errorf("некорректный CIDR доверенного прокси %q: %w", item, err)
			}
			out = append(out, netip.PrefixFrom(pfx.Addr().Unmap(), pfx.Bits()).Masked())
			continue
		}
		addr, err := netip.ParseAddr(item)
		if err != nil {
			return nil, fmt.Errorf("некорректный IP доверенного прокси %q: %w", item, err)
		}
		addr = addr.Unmap()
		out = append(out, netip.PrefixFrom(addr, addr.BitLen()))
	}
	return out, nil
}

// NormalizePublicURL validates an http/https public URL and returns its canonical
// origin ("scheme://host[:port]") and host ("host[:port]") with default ports stripped.
func NormalizePublicURL(raw string) (origin string, host string, err error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", "", errors.New("пустой public-url")
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return "", "", fmt.Errorf("некорректный public-url %q: %w", raw, err)
	}
	scheme := strings.ToLower(strings.TrimSpace(u.Scheme))
	if scheme != "http" && scheme != "https" {
		return "", "", fmt.Errorf("public-url должен использовать схему http или https: %q", raw)
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return "", "", fmt.Errorf("public-url не должен содержать путь, userinfo, query или fragment: %q", raw)
	}
	hostname := strings.ToLower(strings.TrimSpace(u.Hostname()))
	if hostname == "" {
		return "", "", fmt.Errorf("в public-url отсутствует хост: %q", raw)
	}
	port := strings.TrimSpace(u.Port())
	if (scheme == "https" && port == "443") || (scheme == "http" && port == "80") {
		port = ""
	}
	if port != "" {
		host = net.JoinHostPort(hostname, port)
	} else if strings.Contains(hostname, ":") {
		host = "[" + hostname + "]"
	} else {
		host = hostname
	}
	return scheme + "://" + host, host, nil
}

// IsTrustedProxyAddr reports whether remoteAddr belongs to one of the trusted prefixes.
func IsTrustedProxyAddr(remoteAddr string, trusted []netip.Prefix) bool {
	if len(trusted) == 0 || strings.TrimSpace(remoteAddr) == "" {
		return false
	}
	host := strings.TrimSpace(remoteAddr)
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	addr, err := netip.ParseAddr(strings.Trim(host, "[]"))
	if err != nil {
		return false
	}
	addr = addr.Unmap()
	for _, pfx := range trusted {
		if pfx.Contains(addr) {
			return true
		}
	}
	return false
}

// EffectiveHost returns X-Forwarded-Host when r.RemoteAddr is a trusted proxy, else r.Host.
func EffectiveHost(r *http.Request, cfg ServerConfig) string {
	if r == nil {
		return ""
	}
	if IsTrustedProxyAddr(r.RemoteAddr, cfg.TrustedProxies) {
		if fwd := firstForwardedValue(r.Header.Get("X-Forwarded-Host")); fwd != "" {
			return fwd
		}
	}
	return strings.TrimSpace(r.Host)
}

// IsRequestHTTPS reports whether the request arrived over HTTPS directly,
// via a trusted HTTPS reverse proxy, or is configured with an https:// PublicOrigin.
func IsRequestHTTPS(r *http.Request, cfg ServerConfig) bool {
	if r != nil && r.TLS != nil {
		return true
	}
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(cfg.PublicOrigin)), "https://") {
		return true
	}
	if r != nil && IsTrustedProxyAddr(r.RemoteAddr, cfg.TrustedProxies) {
		if strings.EqualFold(firstForwardedValue(r.Header.Get("X-Forwarded-Proto")), "https") {
			return true
		}
	}
	return false
}

func firstForwardedValue(raw string) string {
	first, _, _ := strings.Cut(raw, ",")
	return strings.TrimSpace(first)
}
