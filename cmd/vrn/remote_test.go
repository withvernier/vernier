package main

import (
	"bytes"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"vernier/internal/agentcli/deskclient"
	"vernier/internal/agentcli/mcp"
)

type capturedRemoteReq struct {
	method string
	path   string
	auth   string
	origin string
	actor  string
}

func writeRemoteTestCA(t *testing.T, srv *httptest.Server) string {
	t.Helper()
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
	p := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(p, pemBytes, 0o600); err != nil {
		t.Fatalf("write CA pem: %v", err)
	}
	return p
}

func startRemoteMockTLSServer(t *testing.T, validToken, projectSlug string) (*httptest.Server, *sync.Mutex, *[]capturedRemoteReq) {
	t.Helper()
	var mu sync.Mutex
	var seen []capturedRemoteReq
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, capturedRemoteReq{
			method: r.Method,
			path:   r.URL.Path,
			auth:   r.Header.Get("Authorization"),
			origin: r.Header.Get("Origin"),
			actor:  r.Header.Get("X-VRN-Actor"),
		})
		mu.Unlock()

		w.Header().Set(deskclient.HeaderRepoHash, strings.Repeat("f", 64))
		w.Header().Set(deskclient.HeaderProjectID, projectSlug)

		if r.Header.Get("Authorization") != "Bearer "+validToken {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		subPath := strings.TrimPrefix(r.URL.Path, "/p/"+projectSlug)
		switch subPath {
		case "/api/auth/me":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"authenticated":true,"actor":{"id":"usr:1","login":"alex","display_name":"Alex"}}`))
		case "/api/auth/logout":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true}`))
		case "/api/revision":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`88`))
		case "/api/state":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"project":"proj-remote","data":{"rev":88,"tasks":[],"letters":[]},"merges":[],"repos":{}}`))
		case "/api/metrics/optimization":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"window":"7d","current_skill_sha":"abc123"}`))
		case "/api/rag/sources":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"sources":[],"embedder":{"mode":"lexical_only"}}`))
		case "/mcp":
			raw, _ := io.ReadAll(r.Body)
			var req struct {
				ID json.RawMessage `json:"id"`
			}
			_ = json.Unmarshal(raw, &req)
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"ok":true}}`, req.ID)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &mu, &seen
}

func assertRemoteProfileCommands(t *testing.T, serverURL, projectSlug string) {
	t.Helper()
	var out, errOut bytes.Buffer

	if err := runWithProgram(t.Context(), "vrn", []string{"open", "VRN-42", "--print"}, strings.NewReader(""), &out, &errOut); err != nil {
		t.Fatalf("vrn open: %v", err)
	}
	wantOpen := serverURL + "/p/" + projectSlug + "/#task-42"
	if got := strings.TrimSpace(out.String()); got != wantOpen {
		t.Fatalf("open URL = %q, want %q", got, wantOpen)
	}

	out.Reset()
	if err := runWithProgram(t.Context(), "vrn", []string{"desk", "status"}, strings.NewReader(""), &out, &errOut); err != nil {
		t.Fatalf("vrn desk status: %v (out=%s)", err, out.String())
	}
	if !strings.Contains(out.String(), `"rev":88`) || !strings.Contains(out.String(), serverURL+"/p/"+projectSlug) {
		t.Fatalf("unexpected desk status output: %s", out.String())
	}

	out.Reset()
	if err := runWithProgram(t.Context(), "vrn", []string{"metrics", "-export", "json"}, strings.NewReader(""), &out, &errOut); err != nil {
		t.Fatalf("vrn metrics: %v", err)
	}
	if !strings.Contains(out.String(), `"current_skill_sha":"abc123"`) {
		t.Fatalf("unexpected metrics output: %s", out.String())
	}

	out.Reset()
	if err := runWithProgram(t.Context(), "vrn", []string{"rag", "status", "-json"}, strings.NewReader(""), &out, &errOut); err != nil {
		t.Fatalf("vrn rag status: %v", err)
	}
	if !strings.Contains(out.String(), `"lexical_only"`) {
		t.Fatalf("unexpected rag status output: %s", out.String())
	}

	out.Reset()
	if err := runWithProgram(t.Context(), "vrn", []string{"agent", "brief"}, strings.NewReader(""), &out, &errOut); err != nil {
		t.Fatalf("vrn agent brief: %v", err)
	}
	if !strings.Contains(out.String(), `"rev":88`) {
		t.Fatalf("unexpected agent brief output: %s", out.String())
	}

	out.Reset()
	errOut.Reset()
	mcpIn := `{"jsonrpc":"2.0","id":11,"method":"ping"}` + "\n"
	if err := runWithProgram(t.Context(), "vrn", []string{"mcp"}, strings.NewReader(mcpIn), &out, &errOut); err != nil {
		t.Fatalf("vrn mcp: %v (stderr=%s)", err, errOut.String())
	}
	if !strings.Contains(out.String(), `"id":11`) || !strings.Contains(out.String(), `"ok":true`) {
		t.Fatalf("unexpected mcp stdout: %s", out.String())
	}
	_ = mcp.ProtocolVersion
}

func TestRemoteLoginLogoutAndCommandsOverTLS(t *testing.T) {
	cfgDir := filepath.Join(t.TempDir(), "vernier-config")
	t.Setenv("VRN_CONFIG_DIR", cfgDir)
	t.Setenv("VRN_SERVER_URL", "")
	t.Setenv("VRN_PROJECT", "")
	t.Setenv("VRN_TOKEN", "")
	t.Setenv("VRN_CA_CERT", "")
	t.Setenv("SSL_CERT_FILE", "")
	t.Setenv("VRN_PROFILE", "")

	const validToken = "vrn_pat_remote_ok"
	const projectSlug = "proj-remote"

	srv, mu, seen := startRemoteMockTLSServer(t, validToken, projectSlug)
	caFile := writeRemoteTestCA(t, srv)

	// 1. Bad token is rejected and NOT stored.
	var out, errOut bytes.Buffer
	err := runWithProgram(t.Context(), "vrn", []string{
		"login", "--server", srv.URL, "--project", projectSlug, "--token", "vrn_pat_wrong", "--ca-cert", caFile,
	}, strings.NewReader(""), &out, &errOut)
	if !errors.Is(err, deskclient.ErrUnauthorized) {
		t.Fatalf("bad login err = %v, want ErrUnauthorized", err)
	}
	if _, statErr := os.Stat(deskclient.CredentialsPath()); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("credentials.json should not exist after failed login, statErr=%v", statErr)
	}

	// 2. Valid login validates via /api/auth/me, saves 0600 credentials.json + config.yaml profile.
	out.Reset()
	errOut.Reset()
	if err := runWithProgram(t.Context(), "vrn", []string{
		"login", "--server", srv.URL, "--project", projectSlug, "--token", validToken, "--ca-cert", caFile, "--json",
	}, strings.NewReader(""), &out, &errOut); err != nil {
		t.Fatalf("vrn login failed: %v (errOut=%s)", err, errOut.String())
	}
	var loginRes map[string]any
	if err := json.Unmarshal(out.Bytes(), &loginRes); err != nil {
		t.Fatalf("unmarshal login json: %v\n%s", err, out.String())
	}
	if loginRes["validated_via"] != "/api/auth/me" || loginRes["actor"] != "alex" || loginRes["project"] != projectSlug {
		t.Fatalf("unexpected login result: %#v", loginRes)
	}
	credInfo, err := os.Stat(deskclient.CredentialsPath())
	if err != nil || credInfo.Mode().Perm() != 0o600 {
		t.Fatalf("credentials.json perm = %v err = %v, want 0600", credInfo, err)
	}

	// 3-5. Commands use saved profile + credentials automatically (including agent role Bearer auth and vrn mcp).
	assertRemoteProfileCommands(t, srv.URL, projectSlug)

	wantOrigin := deskclient.OriginFromURL(srv.URL)
	foundAgentState := false
	mu.Lock()
	for _, r := range *seen {
		if r.origin != wantOrigin {
			t.Fatalf("request %s %s sent Origin=%q, want %q", r.method, r.path, r.origin, wantOrigin)
		}
		if r.path == "/p/"+projectSlug+"/api/state" && r.actor == "agent" && r.auth == "Bearer "+validToken {
			foundAgentState = true
		}
	}
	mu.Unlock()
	if !foundAgentState {
		t.Fatal("expected vrn agent brief to send Bearer token with X-VRN-Actor: agent")
	}

	// 6. Logout invokes best-effort POST /api/auth/logout, removes credentials, and clears current_profile.
	out.Reset()
	if err := runWithProgram(t.Context(), "vrn", []string{"logout", "--json"}, strings.NewReader(""), &out, &errOut); err != nil {
		t.Fatalf("vrn logout: %v", err)
	}
	if !strings.Contains(out.String(), `"removed": true`) {
		t.Fatalf("unexpected logout output: %s", out.String())
	}
	if got := deskclient.LookupHostToken(srv.URL); got != "" {
		t.Fatalf("expected token removed after logout, got %q", got)
	}
	foundLogoutPost := false
	mu.Lock()
	for _, r := range *seen {
		if r.method == http.MethodPost && r.path == "/p/"+projectSlug+"/api/auth/logout" && r.auth == "Bearer "+validToken {
			foundLogoutPost = true
		}
	}
	mu.Unlock()
	if !foundLogoutPost {
		t.Fatal("expected vrn logout to POST /p/<project>/api/auth/logout with Bearer token")
	}
}

func TestLoginFallbackToCapabilitiesAndInteractiveStdin(t *testing.T) {
	t.Setenv("VRN_CONFIG_DIR", filepath.Join(t.TempDir(), "cfg"))
	t.Setenv("VRN_SERVER_URL", "")
	t.Setenv("VRN_TOKEN", "")
	t.Setenv("VRN_CA_CERT", "")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/auth/me":
			w.WriteHeader(http.StatusNotFound)
		case "/api/capabilities":
			// Public capabilities endpoint returns 200 regardless of token and must NOT validate login.
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"mode":"remote","auth_required":true}`))
		case "/api/revision":
			if r.Header.Get("Authorization") != "Bearer vrn_agt_stdin_tok" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`42`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)

	// Invalid token must be rejected via protected /api/revision even when public /api/capabilities returns 200.
	var badOut, badErr bytes.Buffer
	badLoginErr := runWithProgram(t.Context(), "vrn", []string{
		"login", "--server", srv.URL, "--token", "vrn_agt_invalid",
	}, strings.NewReader(""), &badOut, &badErr)
	if !errors.Is(badLoginErr, deskclient.ErrUnauthorized) {
		t.Fatalf("bad login fallback err = %v, want ErrUnauthorized", badLoginErr)
	}

	var out, errOut bytes.Buffer
	err := runWithProgram(t.Context(), "vrn", []string{
		"login", "--server", srv.URL, "--json",
	}, strings.NewReader("vrn_agt_stdin_tok\n"), &out, &errOut)
	if err != nil {
		t.Fatalf("vrn login via revision fallback: %v", err)
	}
	if !strings.Contains(out.String(), `"/api/revision"`) {
		t.Fatalf("expected /api/revision fallback, got: %s", out.String())
	}
	if got := deskclient.LookupHostToken(srv.URL); got != "vrn_agt_stdin_tok" {
		t.Fatalf("saved token = %q, want vrn_agt_stdin_tok", got)
	}
}

func TestProfileFlagForwardingAndNonDestructiveActiveTarget(t *testing.T) {
	cfgDir := filepath.Join(t.TempDir(), "cfg")
	t.Setenv("VRN_CONFIG_DIR", cfgDir)
	t.Setenv("VRN_SERVER_URL", "")
	t.Setenv("VRN_PROJECT", "")
	t.Setenv("VRN_TOKEN", "")
	t.Setenv("VRN_CA_CERT", "")
	t.Setenv("SSL_CERT_FILE", "")
	t.Setenv("VRN_PROFILE", "")
	t.Cleanup(deskclient.ClearActiveTarget)

	srvAlpha, muA, seenA := startRemoteMockTLSServer(t, "vrn_agt_alpha", "proj-alpha")
	srvBeta, muB, seenB := startRemoteMockTLSServer(t, "vrn_agt_beta", "proj-beta")
	caAlpha := writeRemoteTestCA(t, srvAlpha)
	caBeta := writeRemoteTestCA(t, srvBeta)

	if err := deskclient.SaveHostToken(srvAlpha.URL, "vrn_agt_alpha", "alpha"); err != nil {
		t.Fatalf("SaveHostToken alpha: %v", err)
	}
	if err := deskclient.SaveHostToken(srvBeta.URL, "vrn_agt_beta", "beta"); err != nil {
		t.Fatalf("SaveHostToken beta: %v", err)
	}
	if err := deskclient.UpsertProfile("alpha", deskclient.ProfileConfig{
		URL:     srvAlpha.URL,
		Project: "proj-alpha",
		CACert:  caAlpha,
	}, true); err != nil {
		t.Fatalf("UpsertProfile alpha: %v", err)
	}
	if err := deskclient.UpsertProfile("beta", deskclient.ProfileConfig{
		URL:     srvBeta.URL,
		Project: "proj-beta",
		CACert:  caBeta,
	}, false); err != nil {
		t.Fatalf("UpsertProfile beta: %v", err)
	}

	// 1. Root `vrn --profile beta agent brief` forwards --remote-profile=beta instead of using default alpha.
	var out, errOut bytes.Buffer
	if err := runWithProgram(t.Context(), "vrn", []string{"--profile", "beta", "agent", "brief"}, strings.NewReader(""), &out, &errOut); err != nil {
		t.Fatalf("vrn --profile beta agent brief: %v (err=%s)", err, errOut.String())
	}
	if !strings.Contains(out.String(), `"rev":88`) {
		t.Fatalf("unexpected brief output: %s", out.String())
	}

	// 2. Direct `vrn-agent --profile beta brief` resolves beta profile and keeps ActiveTarget non-destructively.
	out.Reset()
	errOut.Reset()
	if err := runWithProgram(t.Context(), "vrn-agent", []string{"--profile", "beta", "brief"}, strings.NewReader(""), &out, &errOut); err != nil {
		t.Fatalf("vrn-agent --profile beta brief: %v (err=%s)", err, errOut.String())
	}
	if !strings.Contains(out.String(), `"rev":88`) {
		t.Fatalf("unexpected vrn-agent brief output: %s", out.String())
	}

	// Repeated LocalWithActor calls still resolve beta without losing the active target.
	c1 := deskclient.LocalWithActor(deskclient.DefaultPort, "agent")
	defer c1.Close()
	c2 := deskclient.LocalWithActor(deskclient.DefaultPort, "agent")
	defer c2.Close()
	wantBetaBase := srvBeta.URL + "/p/proj-beta"
	if !c1.IsRemote() || c1.EffectiveBaseURL() != wantBetaBase || !c2.IsRemote() || c2.EffectiveBaseURL() != wantBetaBase {
		t.Fatalf("repeated LocalWithActor lost profile target: c1=%q c2=%q want=%q", c1.EffectiveBaseURL(), c2.EffectiveBaseURL(), wantBetaBase)
	}

	muA.Lock()
	alphaHits := len(*seenA)
	muA.Unlock()
	muB.Lock()
	betaHits := len(*seenB)
	muB.Unlock()
	if alphaHits != 0 || betaHits < 2 {
		t.Fatalf("expected all requests to hit beta (alpha=%d, beta=%d)", alphaHits, betaHits)
	}
}
