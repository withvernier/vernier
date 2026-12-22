package deskclient_test

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"vernier/internal/agentcli/deskclient"
)

func writeTLSServerCAFile(t *testing.T, srv *httptest.Server) string {
	t.Helper()
	cert := srv.Certificate()
	if cert == nil {
		t.Fatal("httptest TLS server has no certificate")
	}
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Raw})
	caPath := filepath.Join(t.TempDir(), "test-ca.pem")
	if err := os.WriteFile(caPath, pemBytes, 0o600); err != nil {
		t.Fatalf("write CA pem: %v", err)
	}
	return caPath
}

func TestCredentialsStoragePermissionsAndPriority(t *testing.T) {
	cfgDir := filepath.Join(t.TempDir(), "vernier-cfg")
	t.Setenv("VRN_CONFIG_DIR", cfgDir)
	t.Setenv("VRN_TOKEN", "")

	if err := deskclient.SaveHostToken("https://Desk.Example.COM:443/p/alpha", "vrn_pat_saved", "alice"); err != nil {
		t.Fatalf("SaveHostToken: %v", err)
	}

	dirInfo, err := os.Stat(cfgDir)
	if err != nil {
		t.Fatalf("stat config dir: %v", err)
	}
	if perm := dirInfo.Mode().Perm(); perm != 0o700 {
		t.Fatalf("config dir perm = %04o, want 0700", perm)
	}
	credInfo, err := os.Stat(deskclient.CredentialsPath())
	if err != nil {
		t.Fatalf("stat credentials.json: %v", err)
	}
	if perm := credInfo.Mode().Perm(); perm != 0o600 {
		t.Fatalf("credentials.json perm = %04o, want 0600", perm)
	}

	// Host normalization matches with or without default :443 port and path.
	if got := deskclient.LookupHostToken("https://desk.example.com"); got != "vrn_pat_saved" {
		t.Fatalf("LookupHostToken = %q, want vrn_pat_saved", got)
	}

	origLoader := deskclient.OperatorBearerTokenLoader
	deskclient.OperatorBearerTokenLoader = func() string { return "local_op_tok" }
	t.Cleanup(func() { deskclient.OperatorBearerTokenLoader = origLoader })

	// 1. Explicit flag wins over VRN_TOKEN and credentials.json.
	t.Setenv("VRN_TOKEN", "vrn_pat_env")
	if got := deskclient.ResolveBearerToken("vrn_pat_flag", "https://desk.example.com", "operator", true); got != "vrn_pat_flag" {
		t.Fatalf("explicit priority got %q", got)
	}
	// 2. VRN_TOKEN wins over credentials.json.
	if got := deskclient.ResolveBearerToken("", "https://desk.example.com", "agent", true); got != "vrn_pat_env" {
		t.Fatalf("VRN_TOKEN priority got %q", got)
	}
	// 3. credentials.json wins over local operator.token.
	t.Setenv("VRN_TOKEN", "")
	if got := deskclient.ResolveBearerToken("", "https://desk.example.com", "agent", true); got != "vrn_pat_saved" {
		t.Fatalf("credentials.json priority got %q", got)
	}
	// 4. Local operator.token fallback applies only to local operator mode.
	if got := deskclient.ResolveBearerToken("", "http://127.0.0.1:8791", "operator", false); got != "local_op_tok" {
		t.Fatalf("local operator fallback got %q", got)
	}
	if got := deskclient.ResolveBearerToken("", "https://other.example.com", "operator", true); got != "" {
		t.Fatalf("remote unknown host must not leak local operator.token, got %q", got)
	}

	removed, err := deskclient.DeleteHostToken("https://desk.example.com:443")
	if err != nil || !removed {
		t.Fatalf("DeleteHostToken = (%v, %v), want (true, nil)", removed, err)
	}
	if got := deskclient.LookupHostToken("https://desk.example.com"); got != "" {
		t.Fatalf("expected deleted token to be empty, got %q", got)
	}
}

func TestResolveTargetPriority(t *testing.T) {
	cfgDir := filepath.Join(t.TempDir(), "cfg")
	t.Setenv("VRN_CONFIG_DIR", cfgDir)
	t.Setenv("VRN_SERVER_URL", "")
	t.Setenv("VRN_PROJECT", "")
	t.Setenv("VRN_TOKEN", "")
	t.Setenv("VRN_PORT", "")
	t.Setenv("VRN_PROFILE", "")

	// Save a named profile in config.yaml.
	err := deskclient.UpsertProfile("corp", deskclient.ProfileConfig{
		URL:     "https://corp.example.com",
		Project: "proj-corp",
		CACert:  "/etc/ssl/corp.pem",
	}, true)
	if err != nil {
		t.Fatalf("UpsertProfile: %v", err)
	}

	// 3. Active config.yaml profile overrides VRN_PORT fallback.
	t.Setenv("VRN_PORT", "8795")
	tgt, err := deskclient.ResolveTarget(deskclient.TargetOptions{Port: 8791, Actor: "agent"})
	if err != nil {
		t.Fatalf("ResolveTarget(profile): %v", err)
	}
	if !tgt.Remote || tgt.BaseURL != "https://corp.example.com/p/proj-corp" || tgt.CACert != "/etc/ssl/corp.pem" {
		t.Fatalf("profile target = %+v", tgt)
	}

	// 2. VRN_SERVER_URL overrides config.yaml profile.
	t.Setenv("VRN_SERVER_URL", "https://env.example.com")
	t.Setenv("VRN_PROJECT", "proj-env")
	tgt, err = deskclient.ResolveTarget(deskclient.TargetOptions{Port: 8791, Actor: "agent"})
	if err != nil {
		t.Fatalf("ResolveTarget(env): %v", err)
	}
	if !tgt.Remote || tgt.BaseURL != "https://env.example.com/p/proj-env" {
		t.Fatalf("env target = %+v", tgt)
	}

	// 1. Explicit --server overrides VRN_SERVER_URL and profile.
	tgt, err = deskclient.ResolveTarget(deskclient.TargetOptions{
		Server:         "https://flag.example.com",
		ServerExplicit: true,
		Project:        "proj-flag",
		Port:           8791,
		Actor:          "operator",
	})
	if err != nil {
		t.Fatalf("ResolveTarget(flag): %v", err)
	}
	if !tgt.Remote || tgt.BaseURL != "https://flag.example.com/p/proj-flag" || tgt.Origin != "https://flag.example.com" {
		t.Fatalf("flag target = %+v", tgt)
	}

	// 4. Local fallback when no remote server or active profile exists.
	t.Setenv("VRN_SERVER_URL", "")
	t.Setenv("VRN_PROJECT", "")
	if err := deskclient.ClearCurrentProfileIfMatches("https://corp.example.com"); err != nil {
		t.Fatalf("ClearCurrentProfileIfMatches: %v", err)
	}
	tgt, err = deskclient.ResolveTarget(deskclient.TargetOptions{Port: 8791, Actor: "agent"})
	if err != nil {
		t.Fatalf("ResolveTarget(local): %v", err)
	}
	if tgt.Remote || tgt.Port != 8795 || tgt.BaseURL != "http://127.0.0.1:8795" {
		t.Fatalf("local fallback target = %+v", tgt)
	}
}

func TestRemoteClientTLSBaseURLAndBearerForBothRoles(t *testing.T) {
	t.Setenv("VRN_CONFIG_DIR", t.TempDir())
	t.Setenv("VRN_TOKEN", "")
	t.Setenv("VRN_CA_CERT", "")
	t.Setenv("SSL_CERT_FILE", "")

	type captured struct {
		path   string
		origin string
		auth   string
		actor  string
	}
	var got []captured
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, captured{
			path:   r.URL.Path,
			origin: r.Header.Get("Origin"),
			auth:   r.Header.Get("Authorization"),
			actor:  r.Header.Get("X-VRN-Actor"),
		})
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set(deskclient.HeaderProjectID, "demo-slug")
		_, _ = w.Write([]byte(`42`))
	}))
	t.Cleanup(srv.Close)

	caFile := writeTLSServerCAFile(t, srv)

	// Test both operator and agent roles receive Authorization: Bearer and clean Origin without /p/<slug>.
	for _, tc := range []struct {
		actor  string
		token  string
		caCert string
		useEnv bool
	}{
		{actor: "operator", token: "vrn_pat_op123", caCert: caFile},
		{actor: "agent", token: "vrn_agt_ag456", useEnv: true},
	} {
		if tc.useEnv {
			t.Setenv("SSL_CERT_FILE", caFile)
		}
		c, err := deskclient.NewRemoteClient(deskclient.RemoteConfig{
			ServerURL: srv.URL,
			Project:   "demo-slug",
			Token:     tc.token,
			CACert:    tc.caCert,
			Actor:     tc.actor,
		})
		if err != nil {
			t.Fatalf("NewRemoteClient(%s): %v", tc.actor, err)
		}
		if !c.Remote || c.AutoPort {
			t.Fatalf("expected Remote=true AutoPort=false, got Remote=%v AutoPort=%v", c.Remote, c.AutoPort)
		}
		if wantLink := srv.URL + "/p/demo-slug/#review-7"; c.Link("review", 7) != wantLink {
			t.Fatalf("Link = %q, want %q", c.Link("review", 7), wantLink)
		}
		var rev int64
		if err := c.Request(t.Context(), http.MethodGet, "/api/revision", nil, &rev); err != nil {
			t.Fatalf("Request(%s): %v", tc.actor, err)
		}
		if rev != 42 {
			t.Fatalf("rev = %d, want 42", rev)
		}
	}

	if len(got) != 2 {
		t.Fatalf("expected 2 requests, got %d", len(got))
	}
	wantOrigin := deskclient.OriginFromURL(srv.URL)
	for i, want := range []captured{
		{path: "/p/demo-slug/api/revision", origin: wantOrigin, auth: "Bearer vrn_pat_op123", actor: "operator"},
		{path: "/p/demo-slug/api/revision", origin: wantOrigin, auth: "Bearer vrn_agt_ag456", actor: "agent"},
	} {
		if got[i] != want {
			t.Fatalf("req[%d] = %+v, want %+v", i, got[i], want)
		}
	}
}

func TestRemoteRepoGuardUsesProjectIDInsteadOfRepoHash(t *testing.T) {
	repo := initIsolationGitRepo(t)
	t.Chdir(repo)
	t.Setenv("VRN_CONFIG_DIR", t.TempDir())

	foreignHash := strings.Repeat("a", 64)
	var serverProjectID atomic.Value
	serverProjectID.Store("proj-alpha")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(deskclient.HeaderRepoHash, foreignHash)
		if pid, _ := serverProjectID.Load().(string); pid != "" {
			w.Header().Set(deskclient.HeaderProjectID, pid)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`7`))
	}))
	t.Cleanup(srv.Close)

	// 1. Local loopback client MUST reject mismatched X-VRN-Repo-Hash.
	u, _ := url.Parse(srv.URL)
	var port int
	_, _ = fmt.Sscanf(u.Port(), "%d", &port)
	localC := deskclient.NewLocalClient(port, "agent", true)
	var rev int64
	if err := localC.Request(t.Context(), http.MethodGet, "/api/revision", nil, &rev); !errors.Is(err, deskclient.ErrProjectIsolationMismatch) {
		t.Fatalf("local client err = %v, want ErrProjectIsolationMismatch", err)
	}

	// 2. Remote client with matching ProjectID ignores foreign X-VRN-Repo-Hash and succeeds.
	remoteC, err := deskclient.NewRemoteClient(deskclient.RemoteConfig{
		ServerURL: srv.URL,
		Project:   "proj-alpha",
		Token:     "vrn_agt_1",
		Actor:     "agent",
	})
	if err != nil {
		t.Fatalf("NewRemoteClient: %v", err)
	}
	if err := remoteC.Request(t.Context(), http.MethodGet, "/api/revision", nil, &rev); err != nil {
		t.Fatalf("remote client with matching X-VRN-Project-ID failed: %v", err)
	}

	// 3. Remote client rejects mismatched X-VRN-Project-ID.
	serverProjectID.Store("proj-beta")
	if err := remoteC.Request(t.Context(), http.MethodGet, "/api/revision", nil, &rev); !errors.Is(err, deskclient.ErrProjectIsolationMismatch) {
		t.Fatalf("remote client mismatch err = %v, want ErrProjectIsolationMismatch", err)
	}
}

func TestRemoteDoDeskRetriesIdempotentGETWithRetryAfterAndSkipsPOST(t *testing.T) {
	origBase := deskclient.RemoteRetryBaseBackoffFunc
	origMax := deskclient.RemoteRetryMaxAttemptsFunc
	deskclient.RemoteRetryBaseBackoffFunc = func() time.Duration { return 5 * time.Millisecond }
	deskclient.RemoteRetryMaxAttemptsFunc = func() int { return 3 }
	t.Cleanup(func() {
		deskclient.RemoteRetryBaseBackoffFunc = origBase
		deskclient.RemoteRetryMaxAttemptsFunc = origMax
	})

	var getHits, postHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			postHits.Add(1)
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		n := getHits.Add(1)
		switch n {
		case 1:
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusTooManyRequests)
		case 2:
			w.WriteHeader(http.StatusBadGateway)
		default:
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`99`))
		}
	}))
	t.Cleanup(srv.Close)

	c, err := deskclient.NewRemoteClient(deskclient.RemoteConfig{
		ServerURL: srv.URL,
		Token:     "vrn_agt_retry",
		Actor:     "agent",
	})
	if err != nil {
		t.Fatalf("NewRemoteClient: %v", err)
	}

	// RebindPort and TryReResolvePort are disabled in remote mode.
	origBaseURL := c.BaseURL
	c.RebindPort(9999)
	if c.BaseURL != origBaseURL || c.TryReResolvePort() {
		t.Fatalf("remote client must not rebind port: baseURL=%q", c.BaseURL)
	}

	var rev int64
	if err := c.Request(t.Context(), http.MethodGet, "/api/revision", nil, &rev); err != nil {
		t.Fatalf("GET with retries failed: %v", err)
	}
	if rev != 99 || getHits.Load() != 3 {
		t.Fatalf("rev=%d hits=%d, want rev=99 hits=3", rev, getHits.Load())
	}

	// Non-idempotent POST must NOT be retried.
	res, err := c.DoDesk(t.Context(), http.MethodPost, "/api/action", []byte(`{}`), "")
	if err != nil {
		t.Fatalf("POST DoDesk: %v", err)
	}
	_ = res.Body.Close()
	if res.StatusCode != http.StatusServiceUnavailable || postHits.Load() != 1 {
		t.Fatalf("POST status=%d hits=%d, want 503 hits=1", res.StatusCode, postHits.Load())
	}
}

func TestSSEUnauthorizedFailFastAndReconnectBackoff(t *testing.T) {
	origInit := deskclient.WatchReconnectInitialFunc
	origMax := deskclient.WatchReconnectMaxFunc
	origRemoteMax := deskclient.WatchRemoteReconnectMaxFunc
	deskclient.WatchReconnectInitialFunc = func() time.Duration { return 10 * time.Millisecond }
	deskclient.WatchReconnectMaxFunc = func() time.Duration { return 40 * time.Millisecond }
	deskclient.WatchRemoteReconnectMaxFunc = func() time.Duration { return 40 * time.Millisecond }
	t.Cleanup(func() {
		deskclient.WatchReconnectInitialFunc = origInit
		deskclient.WatchReconnectMaxFunc = origMax
		deskclient.WatchRemoteReconnectMaxFunc = origRemoteMax
	})

	// 1. 401 and 403 must fail fast with ErrUnauthorized (never ErrSSEUnavailable or silent polling).
	for _, code := range []int{http.StatusUnauthorized, http.StatusForbidden} {
		var sseCalls, revCalls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/events":
				sseCalls.Add(1)
				w.WriteHeader(code)
			case "/api/revision":
				revCalls.Add(1)
				w.WriteHeader(code)
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		c, err := deskclient.NewRemoteClient(deskclient.RemoteConfig{ServerURL: srv.URL, Token: "bad", Actor: "agent"})
		if err != nil {
			srv.Close()
			t.Fatalf("NewRemoteClient: %v", err)
		}
		err = c.WaitRevisionEvent(t.Context(), 10)
		if !errors.Is(err, deskclient.ErrUnauthorized) {
			srv.Close()
			t.Fatalf("WaitRevisionEvent(%d) err = %v, want ErrUnauthorized", code, err)
		}
		w := deskclient.RevisionWaiter{Watch: true, Last: 10}
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		_, err = w.Next(ctx, &c)
		cancel()
		srv.Close()
		if !errors.Is(err, deskclient.ErrUnauthorized) {
			t.Fatalf("RevisionWaiter.Next(%d) err = %v, want ErrUnauthorized", code, err)
		}
		if revCalls.Load() != 0 {
			t.Fatalf("RevisionWaiter(%d) fell back to /api/revision polling (%d calls)", code, revCalls.Load())
		}
	}

	// 2. Transient 503 errors reconnect with exponential backoff + jitter and recover cleanly.
	var stateCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/state":
			if stateCalls.Add(1) <= 2 {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"project": "demo",
				"data":    map[string]any{"rev": 15, "tasks": []any{}, "letters": []any{}},
			})
		default:
			w.WriteHeader(http.StatusServiceUnavailable)
		}
	}))
	t.Cleanup(srv.Close)

	origMaxRetries := deskclient.RemoteRetryMaxAttemptsFunc
	deskclient.RemoteRetryMaxAttemptsFunc = func() int { return 0 }
	t.Cleanup(func() { deskclient.RemoteRetryMaxAttemptsFunc = origMaxRetries })

	c, err := deskclient.NewRemoteClient(deskclient.RemoteConfig{ServerURL: srv.URL, Token: "tok", Actor: "agent"})
	if err != nil {
		t.Fatalf("NewRemoteClient: %v", err)
	}
	w := deskclient.RevisionWaiter{Watch: true, Last: 0}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	st, err := w.Next(ctx, &c)
	if err != nil {
		t.Fatalf("RevisionWaiter.Next recovery failed: %v", err)
	}
	if st.Data.Rev != 15 || stateCalls.Load() != 3 {
		t.Fatalf("rev=%d calls=%d, want rev=15 calls=3", st.Data.Rev, stateCalls.Load())
	}
}

func TestBuildHTTPTransportIdleTimeoutAndProxyFromEnvironment(t *testing.T) {
	tr, err := deskclient.BuildHTTPTransport("")
	if err != nil {
		t.Fatalf("BuildHTTPTransport: %v", err)
	}
	if tr.IdleConnTimeout != 45*time.Second {
		t.Fatalf("IdleConnTimeout = %v, want 45s", tr.IdleConnTimeout)
	}
	if tr.Proxy == nil {
		t.Fatal("expected Proxy to use http.ProxyFromEnvironment, got nil")
	}
}
