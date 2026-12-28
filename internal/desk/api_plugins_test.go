package desk

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"vernier/internal/desk/plugindesk"
	"vernier/internal/plugins"
	"vernier/internal/security"
	"vernier/pkg/pluginapi"
)

const testMaxPluginSecretBytes = 16 << 10

func testPluginsAPIManifest() pluginapi.Manifest {
	minVal, maxVal := 1.0, 100.0
	return pluginapi.Manifest{
		ManifestVersion: pluginapi.ManifestVersionV1,
		ID:              "vernier.demo",
		Name:            "Demo Plugin",
		Version:         "1.2.3",
		Description:     "End-to-end test plugin for /api/plugins/*",
		Capabilities: []pluginapi.Capability{
			pluginapi.CapabilityDocumentExtract,
			pluginapi.CapabilityToolsProvide,
			pluginapi.CapabilitySourceProvide,
		},
		Permissions: pluginapi.Permissions{Secrets: []string{"api_token"}},
		ConfigSchema: pluginapi.ConfigSchema{
			Fields: []pluginapi.ConfigField{
				{Name: "mode", Type: pluginapi.FieldTypeString, Enum: []string{"fast", "strict"}, Default: "fast"},
				{Name: "limit", Type: pluginapi.FieldTypeInt, Min: &minVal, Max: &maxVal},
				{Name: "api_token", Type: pluginapi.FieldTypeString, Secret: true},
			},
		},
	}
}

func testPluginsAPIToolSpecs() []pluginapi.PluginToolSpec {
	return []pluginapi.PluginToolSpec{
		{Name: "demo.read", Description: "Read demo issue", ReadOnly: true},
		{Name: "demo.write", Description: "Write demo issue", ReadOnly: false},
	}
}

func TestPluginsAPIHelperProcess(t *testing.T) {
	if !slices.Contains(os.Args, "--vrn-plugins-api-helper") {
		if err := testPluginsAPIManifest().Validate(); err != nil {
			t.Fatalf("testPluginsAPIManifest invalid: %v", err)
		}
		return
	}
	secrets, err := plugins.ReadSecretsFD3()
	if err != nil {
		os.Exit(2)
	}
	srv, err := pluginapi.NewServer(testPluginsAPIManifest(), pluginapi.ServerOptions{
		OnInitialize: func(context.Context, pluginapi.InitContext) error { return nil },
		OnHealth: func(context.Context) (pluginapi.HealthResult, error) {
			msg := "healthy"
			if secrets["api_token"] != "" {
				msg = "healthy-with-secret"
			}
			return pluginapi.HealthResult{Status: pluginapi.HealthStatusOK, Message: msg}, nil
		},
	})
	if err != nil {
		os.Exit(2)
	}
	_ = srv.Handle(pluginapi.MethodToolsList, func(context.Context, json.RawMessage) (any, error) {
		return pluginapi.ToolsListResult{Tools: testPluginsAPIToolSpecs()}, nil
	})
	_ = srv.Handle(pluginapi.MethodToolsCall, func(_ context.Context, raw json.RawMessage) (any, error) {
		var p pluginapi.ToolCallParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, pluginapi.NewRPCError(pluginapi.ErrCodeInvalidParams, err.Error())
		}
		return pluginapi.ToolCallResult{Content: "called:" + p.Name + ":" + p.CallerRole}, nil
	})
	_ = srv.Handle(pluginapi.MethodSourceList, func(context.Context, json.RawMessage) (any, error) {
		return pluginapi.SourceListResult{Items: []pluginapi.SourceItem{{URI: "gh://org/app/issues/1", Title: "#1: Demo"}}}, nil
	})
	_ = srv.Handle(pluginapi.MethodSourceFetch, func(_ context.Context, raw json.RawMessage) (any, error) {
		var p pluginapi.SourceFetchParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, pluginapi.NewRPCError(pluginapi.ErrCodeInvalidParams, err.Error())
		}
		return pluginapi.SourceFetchResult{
			Item:    pluginapi.SourceItem{URI: p.URI, Title: "#1: Demo", MIMEType: "text/markdown"},
			Content: "# org/app#1\nBody text",
		}, nil
	})
	if err := srv.Serve(context.Background(), os.Stdin, os.Stdout); err != nil {
		os.Exit(3)
	}
	os.Exit(0)
}

func setupTestPluginFixture(t *testing.T) (pluginsDir, binPath string, manifest pluginapi.Manifest) {
	t.Helper()
	pluginsDir = filepath.Join(t.TempDir(), "plugins")
	pluginDir := filepath.Join(pluginsDir, "demo")
	if err := os.MkdirAll(pluginDir, 0o700); err != nil {
		t.Fatalf("mkdir pluginDir: %v", err)
	}
	manifest = testPluginsAPIManifest()
	mRaw, err := json.Marshal(manifest)
	if err != nil {
		t.Fatalf("marshal manifest: %v", err)
	}
	if err := os.WriteFile(filepath.Join(pluginDir, "manifest.json"), mRaw, 0o600); err != nil {
		t.Fatalf("write manifest: %v", err)
	}
	binPath = filepath.Join(pluginDir, "vrn-plugin-demo")
	src, err := os.Open(os.Args[0])
	if err != nil {
		t.Fatalf("open test binary: %v", err)
	}
	defer src.Close()
	dst, err := os.OpenFile(binPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o700)
	if err != nil {
		t.Fatalf("create plugin binary: %v", err)
	}
	if _, err := io.Copy(dst, src); err != nil {
		_ = dst.Close()
		t.Fatalf("copy plugin binary: %v", err)
	}
	if err := dst.Close(); err != nil {
		t.Fatalf("close plugin binary: %v", err)
	}
	return pluginsDir, binPath, manifest
}

func setupTestPluginAppAndRegistry(t *testing.T, host string) (*App, http.Handler, string, pluginapi.Manifest) {
	t.Helper()
	pluginsDir, binPath, manifest := setupTestPluginFixture(t)
	t.Setenv("VRN_PLUGINS_DIR", pluginsDir)
	t.Setenv("HOME", t.TempDir())

	rawKey := make([]byte, security.SecretKeySize)
	for i := range rawKey {
		rawKey[i] = byte(i + 11)
	}
	cipher, err := security.NewSecretCipher(security.SecretKey{ID: "k1", Key: rawKey})
	if err != nil {
		t.Fatalf("NewSecretCipher: %v", err)
	}
	box, err := plugins.NewSecretBox(cipher)
	if err != nil {
		t.Fatalf("NewSecretBox: %v", err)
	}
	discOpts := plugins.DiscoverOptions{PluginsDir: pluginsDir, DisableSystemDir: true, DisableUserDir: true}
	reg, err := plugins.NewRegistry(plugins.RegistryOptions{
		Discover:        discOpts,
		PinStore:        plugins.NewPinStore(filepath.Join(t.TempDir(), "pins.json")),
		SecretBox:       box,
		ProjectID:       "proj-e2e",
		DefaultPoolMode: plugins.PoolModePooled,
		IdleTTL:         3 * time.Second,
		ShutdownGrace:   300 * time.Millisecond,
		DisableSandbox:  true,
		ExtraArgsForPlugin: func(plugins.DiscoveredPlugin) []string {
			return []string{"-test.run=^TestPluginsAPIHelperProcess$", "--", "--vrn-plugins-api-helper"}
		},
	})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	app := &App{authRoot: t.TempDir(), project: "proj-e2e"}
	rt, err := plugindesk.OpenRuntime(plugindesk.RuntimeOptions{
		AuthRoot: app.authRoot, ProjectID: "proj-e2e", Discover: &discOpts, Registry: reg, SecretBox: box,
	})
	if err != nil {
		t.Fatalf("OpenRuntime: %v", err)
	}
	app.pluginsMu.Lock()
	app.plugins = rt
	app.pluginsMu.Unlock()
	t.Cleanup(func() {
		app.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		_ = reg.Shutdown(ctx)
		cancel()
	})
	return app, app.Handler(host), binPath, manifest
}

func doPluginAPIRequest(h http.Handler, host, token, method, reqPath, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "http://"+host+reqPath, strings.NewReader(body))
	req.Host = host
	req.Header.Set("X-VRN-Desk", "1")
	req.Header.Set("Origin", "http://"+host)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestPluginsAPIACLForbidsAgentAndConnector(t *testing.T) {
	const host = "127.0.0.1:8791"
	pluginsDir, _, _ := setupTestPluginFixture(t)
	t.Setenv("VRN_PLUGINS_DIR", pluginsDir)
	t.Setenv("VRN_PLUGIN_PINS_FILE", filepath.Join(t.TempDir(), "pins.json"))
	t.Setenv("HOME", t.TempDir())

	app := &App{authRoot: t.TempDir(), project: "proj-acl"}
	defer app.Close()
	h := app.Handler(host)

	endpoints := []struct {
		method, path, body string
	}{
		{http.MethodGet, "/api/plugins", ""},
		{http.MethodGet, "/api/plugins/vernier.demo", ""},
		{http.MethodPost, "/api/plugins/vernier.demo/trust", ""},
		{http.MethodPost, "/api/plugins/vernier.demo/enable", ""},
		{http.MethodPost, "/api/plugins/vernier.demo/disable", ""},
		{http.MethodPost, "/api/plugins/vernier.demo/test", ""},
		{http.MethodPatch, "/api/plugins/vernier.demo/config", `{"mode":"strict"}`},
		{http.MethodPut, "/api/plugins/vernier.demo/secrets/api_token", `{"value":"tok"}`},
		{http.MethodDelete, "/api/plugins/vernier.demo/secrets/api_token", ""},
	}
	for _, tc := range endpoints {
		if rec := doPluginAPIRequest(h, host, AgentToken(app), tc.method, tc.path, tc.body); rec.Code != http.StatusForbidden {
			t.Errorf("RoleAgent %s %s = %d, want 403", tc.method, tc.path, rec.Code)
		}
		if rec := doPluginAPIRequest(h, host, app.ConnectorToken(), tc.method, tc.path, tc.body); rec.Code != http.StatusForbidden {
			t.Errorf("RoleConnector %s %s = %d, want 403", tc.method, tc.path, rec.Code)
		}
	}

	if rec := doPluginAPIRequest(h, host, app.OperatorToken(), http.MethodGet, "/api/plugins", ""); rec.Code != http.StatusOK {
		t.Fatalf("RoleOperator GET /api/plugins = %d, want 200: %s", rec.Code, rec.Body.String())
	}
}

func TestPluginsAPIOperatorLifecycleAndHealth(t *testing.T) {
	const host = "127.0.0.1:8791"
	app, h, binPath, manifest := setupTestPluginAppAndRegistry(t, host)
	opTok := app.OperatorToken()

	listRec := doPluginAPIRequest(h, host, opTok, http.MethodGet, "/api/plugins", "")
	if listRec.Code != http.StatusOK {
		t.Fatalf("GET /api/plugins = %d: %s", listRec.Code, listRec.Body.String())
	}
	var listResp struct {
		Plugins []plugindesk.PluginInfo `json:"plugins"`
	}
	if err := json.Unmarshal(listRec.Body.Bytes(), &listResp); err != nil || len(listResp.Plugins) != 1 {
		t.Fatalf("decode list = (%+v, %v)", listResp, err)
	}
	if got := listResp.Plugins[0]; got.ID != manifest.ID || got.State != "pending_operator_approval" || got.Enabled {
		t.Fatalf("initial plugin info = %+v", got)
	}
	if rec := doPluginAPIRequest(h, host, opTok, http.MethodGet, "/api/plugins/unknown.plugin", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("GET unknown plugin = %d, want 404", rec.Code)
	}
	if rec := doPluginAPIRequest(h, host, opTok, http.MethodPost, "/api/plugins/"+manifest.ID+"/enable", ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("enable before trust = %d, want 400", rec.Code)
	}
	if rec := doPluginAPIRequest(h, host, opTok, http.MethodPost, "/api/plugins/"+manifest.ID+"/trust", ""); rec.Code != http.StatusOK {
		t.Fatalf("POST /trust = %d: %s", rec.Code, rec.Body.String())
	}
	if rec := doPluginAPIRequest(h, host, opTok, http.MethodPost, "/api/plugins/"+manifest.ID+"/enable", ""); rec.Code != http.StatusOK {
		t.Fatalf("POST /enable = %d: %s", rec.Code, rec.Body.String())
	}
	testRec := doPluginAPIRequest(h, host, opTok, http.MethodPost, "/api/plugins/"+manifest.ID+"/test", "")
	var health struct {
		OK     bool   `json:"ok"`
		Status string `json:"status"`
		Detail string `json:"detail"`
	}
	if testRec.Code != http.StatusOK || json.Unmarshal(testRec.Body.Bytes(), &health) != nil || !health.OK || health.Status != "ok" {
		t.Fatalf("POST /test = %d %+v", testRec.Code, health)
	}
	if rec := doPluginAPIRequest(h, host, opTok, http.MethodPost, "/api/plugins/"+manifest.ID+"/disable", ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"enabled":false`) {
		t.Fatalf("POST /disable = %d: %s", rec.Code, rec.Body.String())
	}

	f, err := os.OpenFile(binPath, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatalf("open binary for tamper: %v", err)
	}
	_, _ = f.WriteString("\x00drift")
	_ = f.Close()
	if rec := doPluginAPIRequest(h, host, opTok, http.MethodPost, "/api/plugins/"+manifest.ID+"/enable", ""); rec.Code != http.StatusConflict {
		t.Fatalf("POST /enable after tamper = %d, want 409: %s", rec.Code, rec.Body.String())
	}
}

func TestPluginsAPIConfigValidationAndWriteOnlySecrets(t *testing.T) {
	const host = "127.0.0.1:8791"
	const secretVal = "vrn-test-secret-do-not-echo-987654321"
	app, h, _, manifest := setupTestPluginAppAndRegistry(t, host)
	opTok := app.OperatorToken()

	for _, payload := range []string{`{"api_token":"leaked"}`, `{"config":{"api_token":"leaked"}}`} {
		rec := doPluginAPIRequest(h, host, opTok, http.MethodPatch, "/api/plugins/"+manifest.ID+"/config", payload)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "PUT /api/plugins/"+manifest.ID+"/secrets/api_token") {
			t.Fatalf("PATCH secret (%s) = %d %s, want 400 with PUT hint", payload, rec.Code, rec.Body.String())
		}
	}
	if rec := doPluginAPIRequest(h, host, opTok, http.MethodPatch, "/api/plugins/"+manifest.ID+"/config", `{"mode":"invalid"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("PATCH invalid enum = %d, want 400", rec.Code)
	}
	for _, payload := range []string{`{"mode":"strict","limit":5}`, `{"config":{"mode":"fast"}}`} {
		if rec := doPluginAPIRequest(h, host, opTok, http.MethodPatch, "/api/plugins/"+manifest.ID+"/config", payload); rec.Code != http.StatusOK {
			t.Fatalf("PATCH valid (%s) = %d: %s", payload, rec.Code, rec.Body.String())
		}
	}
	if rec := doPluginAPIRequest(h, host, opTok, http.MethodPut, "/api/plugins/"+manifest.ID+"/secrets/not_a_secret", `{"value":"x"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("PUT unknown secret = %d, want 400", rec.Code)
	}
	if rec := doPluginAPIRequest(h, host, opTok, http.MethodPut, "/api/plugins/"+manifest.ID+"/secrets/api_token", `{"value":""}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("PUT empty secret = %d, want 400", rec.Code)
	}
	oversized := `{"value":"` + strings.Repeat("a", testMaxPluginSecretBytes+1) + `"}`
	if rec := doPluginAPIRequest(h, host, opTok, http.MethodPut, "/api/plugins/"+manifest.ID+"/secrets/api_token", oversized); rec.Code != http.StatusBadRequest {
		t.Fatalf("PUT oversized secret = %d, want 400", rec.Code)
	}

	putSec := doPluginAPIRequest(h, host, opTok, http.MethodPut, "/api/plugins/"+manifest.ID+"/secrets/api_token", `{"value":"`+secretVal+`"}`)
	if putSec.Code != http.StatusOK || strings.Contains(putSec.Body.String(), secretVal) {
		t.Fatalf("PUT secret = %d body=%s (must be 200 without plaintext)", putSec.Code, putSec.Body.String())
	}
	for _, getPath := range []string{"/api/plugins", "/api/plugins/" + manifest.ID} {
		rec := doPluginAPIRequest(h, host, opTok, http.MethodGet, getPath, "")
		if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), secretVal) {
			t.Fatalf("GET %s = %d (leaked plaintext or bad status)", getPath, rec.Code)
		}
	}

	getRec := doPluginAPIRequest(h, host, opTok, http.MethodGet, "/api/plugins/"+manifest.ID, "")
	var single plugindesk.PluginInfo
	if err := json.Unmarshal(getRec.Body.Bytes(), &single); err != nil {
		t.Fatalf("unmarshal single: %v", err)
	}
	if _, hasSecInCfg := single.Config["api_token"]; hasSecInCfg || !single.Secrets["api_token"].Configured {
		t.Fatalf("single config/secrets invalid: cfg=%+v secrets=%+v", single.Config, single.Secrets)
	}

	// Verify fd:3 secret delivery reaches plugin/health.
	_ = doPluginAPIRequest(h, host, opTok, http.MethodPost, "/api/plugins/"+manifest.ID+"/trust", "")
	_ = doPluginAPIRequest(h, host, opTok, http.MethodPost, "/api/plugins/"+manifest.ID+"/enable", "")
	testRec := doPluginAPIRequest(h, host, opTok, http.MethodPost, "/api/plugins/"+manifest.ID+"/test", "")
	if testRec.Code != http.StatusOK || !strings.Contains(testRec.Body.String(), `"healthy-with-secret"`) || strings.Contains(testRec.Body.String(), secretVal) {
		t.Fatalf("POST /test with secret = %d: %s", testRec.Code, testRec.Body.String())
	}
	delSec := doPluginAPIRequest(h, host, opTok, http.MethodDelete, "/api/plugins/"+manifest.ID+"/secrets/api_token", "")
	if delSec.Code != http.StatusOK || !strings.Contains(delSec.Body.String(), `"configured":false`) {
		t.Fatalf("DELETE secret = %d: %s", delSec.Code, delSec.Body.String())
	}
}

func TestPluginsAPILazyInitAndPersistenceAcrossRestart(t *testing.T) {
	const host = "127.0.0.1:8791"
	const secretVal = "vrn-persisted-secret-must-be-aead-only-42"

	pluginsDir, _, manifest := setupTestPluginFixture(t)
	// Lazy-init persistence test does not inject ExtraArgsForPlugin to spawn the test binary as a helper,
	// so keep its fixture on document.extract while tools.provide auto-probing is covered with helper args.
	manifest.Capabilities = []pluginapi.Capability{pluginapi.CapabilityDocumentExtract}
	if rawManifest, err := json.Marshal(manifest); err != nil {
		t.Fatalf("marshal persistence manifest: %v", err)
	} else if err := os.WriteFile(filepath.Join(pluginsDir, "demo", "manifest.json"), rawManifest, 0o600); err != nil {
		t.Fatalf("write persistence manifest: %v", err)
	}
	root := t.TempDir()
	t.Setenv("VRN_PLUGINS_DIR", pluginsDir)
	t.Setenv("VRN_MASTER_KEY", "")
	t.Setenv("VRN_PLUGIN_PINS_FILE", "")
	t.Setenv("HOME", t.TempDir())

	app1 := &App{authRoot: root, project: "proj-persist"}
	h1 := app1.Handler(host)
	opTok := app1.OperatorToken()
	for _, step := range []struct{ method, path, body string }{
		{http.MethodPost, "/api/plugins/" + manifest.ID + "/trust", ""},
		{http.MethodPatch, "/api/plugins/" + manifest.ID + "/config", `{"mode":"strict"}`},
		{http.MethodPut, "/api/plugins/" + manifest.ID + "/secrets/api_token", `{"value":"` + secretVal + `"}`},
		{http.MethodPost, "/api/plugins/" + manifest.ID + "/enable", ""},
	} {
		if rec := doPluginAPIRequest(h1, host, opTok, step.method, step.path, step.body); rec.Code != http.StatusOK {
			t.Fatalf("%s %s = %d: %s", step.method, step.path, rec.Code, rec.Body.String())
		}
	}

	statePath := filepath.Join(root, plugindesk.StateFilename)
	fi, err := os.Stat(statePath)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("state file stat = (%v, %v), want mode 0600", fi, err)
	}
	if rawState, err := os.ReadFile(statePath); err != nil || strings.Contains(string(rawState), secretVal) {
		t.Fatalf("plugins-state.json leaked plaintext or unreadable: err=%v", err)
	}

	app1.Close()

	app2 := &App{authRoot: root, project: "proj-persist"}
	defer app2.Close()
	rec := doPluginAPIRequest(app2.Handler(host), host, app2.OperatorToken(), http.MethodGet, "/api/plugins/"+manifest.ID, "")
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), secretVal) {
		t.Fatalf("GET after restart = %d: %s", rec.Code, rec.Body.String())
	}
	var restored plugindesk.PluginInfo
	if err := json.Unmarshal(rec.Body.Bytes(), &restored); err != nil {
		t.Fatalf("unmarshal restored: %v", err)
	}
	if !restored.Enabled || restored.Config["mode"] != "strict" || !restored.Secrets["api_token"].Configured {
		t.Fatalf("restored state mismatch: %+v", restored)
	}
}

func TestPluginsAPIToolsAndSourcesEndToEnd(t *testing.T) {
	const host = "127.0.0.1:8791"
	app, h, _, manifest := setupTestPluginAppAndRegistry(t, host)
	opTok, agTok := app.OperatorToken(), AgentToken(app)

	schemaSHA, err := pluginapi.CanonicalToolSpecsSHA256(testPluginsAPIToolSpecs())
	if err != nil {
		t.Fatalf("CanonicalToolSpecsSHA256: %v", err)
	}
	trustBody := `{"tool_schema_sha256":"` + schemaSHA + `"}`
	if rec := doPluginAPIRequest(h, host, opTok, http.MethodPost, "/api/plugins/"+manifest.ID+"/trust", trustBody); rec.Code != http.StatusOK {
		t.Fatalf("trust = %d: %s", rec.Code, rec.Body.String())
	}
	if rec := doPluginAPIRequest(h, host, opTok, http.MethodPost, "/api/plugins/"+manifest.ID+"/enable", ""); rec.Code != http.StatusOK {
		t.Fatalf("enable = %d: %s", rec.Code, rec.Body.String())
	}

	// Operator endpoints reject agents (403) and succeed for operators with 2D IFC labels.
	if rec := doPluginAPIRequest(h, host, agTok, http.MethodGet, "/api/plugins/"+manifest.ID+"/tools", ""); rec.Code != http.StatusForbidden {
		t.Fatalf("agent GET /api/plugins/{id}/tools = %d, want 403", rec.Code)
	}
	if rec := doPluginAPIRequest(h, host, opTok, http.MethodGet, "/api/plugins/"+manifest.ID+"/tools", ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"demo.read"`) {
		t.Fatalf("operator GET tools = %d: %s", rec.Code, rec.Body.String())
	}

	// Agent endpoints enforce 2D IFC quarantine and write-tool bound-approval gating.
	if rec := doPluginAPIRequest(h, host, agTok, http.MethodGet, "/api/agent/plugins/"+manifest.ID+"/tools", ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"untrusted_external"`) || !strings.Contains(rec.Body.String(), `"dynamic_tail_only"`) {
		t.Fatalf("agent GET tools = %d: %s", rec.Code, rec.Body.String())
	}
	if rec := doPluginAPIRequest(h, host, agTok, http.MethodPost, "/api/agent/plugins/"+manifest.ID+"/tools/call", `{"name":"demo.read"}`); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"called:demo.read:agent"`) {
		t.Fatalf("agent read tool = %d: %s", rec.Code, rec.Body.String())
	}
	if rec := doPluginAPIRequest(h, host, agTok, http.MethodPost, "/api/agent/plugins/"+manifest.ID+"/tools/call", `{"name":"demo.write"}`); rec.Code != http.StatusForbidden {
		t.Fatalf("agent write tool without approval = %d, want 403: %s", rec.Code, rec.Body.String())
	}
	validDigest := strings.Repeat("b", 64)
	writeBody := `{"name":"demo.write","bound_approval_digest":"` + validDigest + `"}`
	if rec := doPluginAPIRequest(h, host, agTok, http.MethodPost, "/api/agent/plugins/"+manifest.ID+"/tools/call", writeBody); rec.Code != http.StatusForbidden {
		t.Fatalf("agent write tool with unverified digest = %d, want 403: %s", rec.Code, rec.Body.String())
	}
	if err := app.plugins.SetWriteApprovalVerifier(plugins.WriteApprovalVerifierFunc(func(_ context.Context, check plugins.WriteApprovalCheck) error {
		if check.PluginID == manifest.ID && check.ToolName == "demo.write" && check.ToolSchemaSHA256 == schemaSHA && check.BoundApprovalDigest == validDigest {
			return nil
		}
		return plugins.ErrWriteToolApprovalRequired
	})); err != nil {
		t.Fatalf("SetWriteApprovalVerifier: %v", err)
	}
	if rec := doPluginAPIRequest(h, host, agTok, http.MethodPost, "/api/agent/plugins/"+manifest.ID+"/tools/call", writeBody); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"called:demo.write:agent"`) {
		t.Fatalf("agent write tool with verified approval = %d: %s", rec.Code, rec.Body.String())
	}
	if rec := doPluginAPIRequest(h, host, agTok, http.MethodGet, "/api/agent/plugins/"+manifest.ID+"/sources?prefix=gh://org/app/", ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `gh://org/app/issues/1`) {
		t.Fatalf("agent GET sources = %d: %s", rec.Code, rec.Body.String())
	}
	if rec := doPluginAPIRequest(h, host, agTok, http.MethodPost, "/api/agent/plugins/"+manifest.ID+"/sources/fetch", `{"uri":"gh://org/app/issues/1"}`); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `Body text`) {
		t.Fatalf("agent POST sources/fetch = %d: %s", rec.Code, rec.Body.String())
	}
}
