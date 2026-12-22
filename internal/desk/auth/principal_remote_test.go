package auth

import (
	"crypto/tls"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestServerConfigParsing(t *testing.T) {
	mode, err := ParseServerMode("")
	if err != nil || mode != ModeLocal {
		t.Fatalf("empty mode = (%q, %v), want local", mode, err)
	}
	mode, err = ParseServerMode("REMOTE")
	if err != nil || mode != ModeRemote {
		t.Fatalf("REMOTE mode = (%q, %v), want remote", mode, err)
	}
	if _, err := ParseServerMode("invalid"); err == nil {
		t.Fatal("expected error for invalid server mode")
	}

	proxies, err := ParseTrustedProxies("127.0.0.1, 10.0.0.0/8, ::1")
	if err != nil || len(proxies) != 3 {
		t.Fatalf("ParseTrustedProxies = (%v, %v), want 3 prefixes", proxies, err)
	}
	if !IsTrustedProxyAddr("10.2.3.4:54321", proxies) {
		t.Fatal("expected 10.2.3.4 to match 10.0.0.0/8")
	}
	if !IsTrustedProxyAddr("[::ffff:10.2.3.4]:54321", proxies) {
		t.Fatal("expected IPv4-mapped IPv6 address to match 10.0.0.0/8")
	}
	if IsTrustedProxyAddr("192.168.1.10:54321", proxies) {
		t.Fatal("unexpected trust for 192.168.1.10")
	}
	if _, err := ParseTrustedProxies("not-an-ip"); err == nil {
		t.Fatal("expected error for invalid proxy entry")
	}

	origin, host, err := NormalizePublicURL("https://Desk.Example.COM:443/")
	if err != nil || origin != "https://desk.example.com" || host != "desk.example.com" {
		t.Fatalf("NormalizePublicURL(:443) = (%q, %q, %v)", origin, host, err)
	}
	origin, host, err = NormalizePublicURL("https://desk.example.com:8443")
	if err != nil || origin != "https://desk.example.com:8443" || host != "desk.example.com:8443" {
		t.Fatalf("NormalizePublicURL(:8443) = (%q, %q, %v)", origin, host, err)
	}
	for _, bad := range []string{"", "ftp://desk.example.com", "https://user:pass@desk.example.com", "https://desk.example.com/sub", "https://desk.example.com?a=1"} {
		if _, _, err := NormalizePublicURL(bad); err == nil {
			t.Errorf("NormalizePublicURL(%q) unexpectedly succeeded", bad)
		}
	}
}

func TestAgentTokenLoadingFromEnvAndFile(t *testing.T) {
	dir := t.TempDir()
	var fileCreds Credentials
	t.Setenv(AgentTokenEnvVar, "")
	fileCreds.EnsureAuth(dir)
	if len(fileCreds.AgentToken()) < 32 {
		t.Fatalf("expected generated agent token, got len=%d", len(fileCreds.AgentToken()))
	}
	if _, err := os.Stat(filepath.Join(dir, AgentTokenFileName)); err != nil {
		t.Fatalf("expected %s file on disk: %v", AgentTokenFileName, err)
	}

	t.Setenv(AgentTokenEnvVar, "custom-remote-agent-secret-token")
	var envCreds Credentials
	envCreds.EnsureAuth(dir)
	if envCreds.AgentToken() != "custom-remote-agent-secret-token" {
		t.Fatalf("expected env agent token, got %q", envCreds.AgentToken())
	}
}

func TestIssueOperatorSessionCookieSecureFlag(t *testing.T) {
	proxies, err := ParseTrustedProxies("10.0.0.0/8")
	if err != nil {
		t.Fatal(err)
	}

	t.Run("local http cookie not secure", func(t *testing.T) {
		var creds Credentials
		creds.EnsureAuth("")
		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8791/", nil)
		req.Host = "127.0.0.1:8791"
		rec := httptest.NewRecorder()
		creds.IssueOperatorSessionCookie(rec, req, "127.0.0.1:8791")
		cookies := rec.Result().Cookies()
		if len(cookies) == 0 || cookies[0].Secure {
			t.Fatalf("expected non-secure local http cookie, got %+v", cookies)
		}
	})

	t.Run("direct TLS sets Secure", func(t *testing.T) {
		var creds Credentials
		creds.EnsureAuth("")
		req := httptest.NewRequest(http.MethodGet, "https://desk.example.com/", nil)
		req.Host = "desk.example.com"
		req.TLS = &tls.ConnectionState{}
		rec := httptest.NewRecorder()
		creds.IssueOperatorSessionCookie(rec, req, "desk.example.com")
		cookies := rec.Result().Cookies()
		if len(cookies) == 0 || !cookies[0].Secure {
			t.Fatalf("expected Secure cookie for TLS request, got %+v", cookies)
		}
	})

	t.Run("trusted HTTPS proxy sets Secure and untrusted does not", func(t *testing.T) {
		var creds Credentials
		creds.EnsureAuth("")
		creds.SetServerConfig(ServerConfig{Mode: ModeRemote, TrustedProxies: proxies})

		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8791/", nil)
		req.RemoteAddr = "10.0.0.5:4444"
		req.Header.Set("X-Forwarded-Host", "desk.example.com")
		req.Header.Set("X-Forwarded-Proto", "https")
		rec := httptest.NewRecorder()
		creds.IssueOperatorSessionCookie(rec, req, "desk.example.com")
		cookies := rec.Result().Cookies()
		if len(cookies) == 0 || !cookies[0].Secure {
			t.Fatalf("expected Secure cookie behind trusted HTTPS proxy, got %+v", cookies)
		}

		untrusted := httptest.NewRequest(http.MethodGet, "http://desk.example.com/", nil)
		untrusted.RemoteAddr = "203.0.113.9:4444"
		untrusted.Host = "desk.example.com"
		untrusted.Header.Set("X-Forwarded-Proto", "https")
		rec2 := httptest.NewRecorder()
		creds.IssueOperatorSessionCookie(rec2, untrusted, "desk.example.com")
		cookies2 := rec2.Result().Cookies()
		if len(cookies2) == 0 || cookies2[0].Secure {
			t.Fatalf("untrusted X-Forwarded-Proto must not be treated as HTTPS: %+v", cookies2)
		}
	})
}

func TestResolvePrincipalRemoteFailClosed(t *testing.T) {
	t.Setenv(AgentTokenEnvVar, "remote-agent-bearer-token-value")
	var creds Credentials
	creds.EnsureAuth("")
	creds.SetServerConfig(ServerConfig{Mode: ModeRemote, PublicOrigin: "https://desk.example.com"})

	// Tokenless X-VRN-Actor: agent is forbidden in remote mode.
	reqActor := httptest.NewRequest(http.MethodGet, "https://desk.example.com/api/state", nil)
	reqActor.Header.Set("X-VRN-Actor", "agent")
	reqActor.Header.Set("X-VRN-Desk", "1")
	if p := creds.ResolvePrincipal(reqActor, "desk.example.com"); p.Role != RoleUnknown {
		t.Fatalf("remote tokenless X-VRN-Actor: agent resolved to %+v, want unknown", p)
	}

	// Tokenless /mcp is forbidden in remote mode.
	reqMCP := httptest.NewRequest(http.MethodPost, "https://desk.example.com/mcp", nil)
	if p := creds.ResolvePrincipal(reqMCP, "desk.example.com"); p.Role != RoleUnknown {
		t.Fatalf("remote tokenless /mcp resolved to %+v, want unknown", p)
	}

	// Valid agent Bearer works on /mcp and /api/*.
	reqMCPAuth := httptest.NewRequest(http.MethodPost, "https://desk.example.com/mcp", nil)
	reqMCPAuth.Header.Set("Authorization", "Bearer "+creds.AgentToken())
	if p := creds.ResolvePrincipal(reqMCPAuth, "desk.example.com"); p.Role != RoleAgent || p.ID != "agent:token" {
		t.Fatalf("remote bearer /mcp resolved to %+v, want agent:token", p)
	}

	reqAPIAuth := httptest.NewRequest(http.MethodGet, "https://desk.example.com/api/state", nil)
	reqAPIAuth.Header.Set("Authorization", "Bearer "+creds.AgentToken())
	if p := creds.ResolvePrincipal(reqAPIAuth, "desk.example.com"); p.Role != RoleAgent {
		t.Fatalf("remote agent bearer /api/state resolved to %+v, want agent", p)
	}

	// Local mode preserves tokenless agent:local and agent:mcp compatibility.
	creds.SetServerConfig(ServerConfig{Mode: ModeLocal})
	if p := creds.ResolvePrincipal(reqActor, "127.0.0.1:8791"); p.Role != RoleAgent || p.ID != "agent:local" {
		t.Fatalf("local X-VRN-Actor: agent resolved to %+v, want agent:local", p)
	}
	if p := creds.ResolvePrincipal(reqMCP, "127.0.0.1:8791"); p.Role != RoleAgent || p.ID != "agent:mcp" {
		t.Fatalf("local /mcp resolved to %+v, want agent:mcp", p)
	}
}

func TestIsSafeUserSessionRequestAllowsCoordinatorEvents(t *testing.T) {
	for _, path := range []string{"/api/events", "/api/coordinator/events", "/api/coordinator/chief/stream"} {
		req := httptest.NewRequest(http.MethodGet, "https://desk.example.com"+path, nil)
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		if !isSafeUserSessionRequest(req, path) {
			t.Fatalf("same-origin %s must be allowed for user session", path)
		}
		req.Header.Set("Sec-Fetch-Site", "cross-site")
		if isSafeUserSessionRequest(req, path) {
			t.Fatalf("cross-site %s must be rejected for user session", path)
		}
	}
}
