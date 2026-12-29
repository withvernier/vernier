package plugindesk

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
	"sync/atomic"
	"testing"
	"time"

	"go.uber.org/goleak"

	"vernier/internal/plugins"
	"vernier/internal/security"
	"vernier/pkg/pluginapi"
)

func testPluginsAPIManifest() pluginapi.Manifest {
	minVal, maxVal := 1.0, 100.0
	return pluginapi.Manifest{
		ManifestVersion: pluginapi.ManifestVersionV1, ID: "vernier.demo", Name: "Demo Plugin", Version: "1.2.3",
		Description: "End-to-end test plugin for /api/plugins/*", Capabilities: []pluginapi.Capability{pluginapi.CapabilityDocumentExtract},
		Permissions: pluginapi.Permissions{Secrets: []string{"api_token"}},
		ConfigSchema: pluginapi.ConfigSchema{Fields: []pluginapi.ConfigField{
			{Name: "mode", Type: pluginapi.FieldTypeString, Enum: []string{"fast", "strict"}, Default: "fast"},
			{Name: "limit", Type: pluginapi.FieldTypeInt, Min: &minVal, Max: &maxVal},
			{Name: "api_token", Type: pluginapi.FieldTypeString, Secret: true},
		}},
	}
}
func testTelegramManifest() pluginapi.Manifest {
	return pluginapi.Manifest{
		ManifestVersion: pluginapi.ManifestVersionV1, ID: DefaultTelegramPluginID, Name: "Vernier Telegram Plugin", Version: "1.0.0",
		Description: "Telegram bridge auto-start test manifest", Capabilities: []pluginapi.Capability{pluginapi.CapabilityNotifySend, pluginapi.CapabilityChatInteractive},
		Permissions: pluginapi.Permissions{Network: []string{"api.telegram.org"}, Secrets: []string{"bot_token"}},
		ConfigSchema: pluginapi.ConfigSchema{Fields: []pluginapi.ConfigField{
			{Name: "chat_id", Type: pluginapi.FieldTypeString, Required: true},
			{Name: "allowed_user_ids", Type: pluginapi.FieldTypeStringList, Required: true},
			{Name: "redaction_mode", Type: pluginapi.FieldTypeString, Enum: []string{"summary", "metadata_only"}, Default: "summary"},
			{Name: "allow_remote_decisions", Type: pluginapi.FieldTypeBool, Default: false},
			{Name: "bot_token", Type: pluginapi.FieldTypeString, Required: true, Secret: true},
		}},
	}
}
func testChatSurfaceManifest(id, name string, secretKeys []string) pluginapi.Manifest {
	fields := []pluginapi.ConfigField{
		{Name: "channel_id", Type: pluginapi.FieldTypeString, Required: true},
		{Name: "allowed_user_ids", Type: pluginapi.FieldTypeStringList, Required: true},
		{Name: "redaction_mode", Type: pluginapi.FieldTypeString, Enum: []string{"summary", "metadata_only"}, Default: "summary"},
		{Name: "allow_remote_decisions", Type: pluginapi.FieldTypeBool, Default: false},
	}
	for _, k := range secretKeys {
		fields = append(fields, pluginapi.ConfigField{Name: k, Type: pluginapi.FieldTypeString, Required: true, Secret: true})
	}
	return pluginapi.Manifest{
		ManifestVersion: pluginapi.ManifestVersionV1, ID: id, Name: name, Version: "1.0.0", Description: "Universal chat surface test manifest",
		Capabilities: []pluginapi.Capability{pluginapi.CapabilityNotifySend, pluginapi.CapabilityChatInteractive},
		Permissions:  pluginapi.Permissions{Network: []string{"chat.example.test"}, Secrets: secretKeys}, ConfigSchema: pluginapi.ConfigSchema{Fields: fields},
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
	manifest, withTools := testPluginsAPIManifest(), slices.Contains(os.Args, "--vrn-tools-provide")
	if withTools {
		manifest.Capabilities = append(manifest.Capabilities, pluginapi.CapabilityToolsProvide)
	}
	srv, err := pluginapi.NewServer(manifest, pluginapi.ServerOptions{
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
	if withTools {
		_ = srv.Handle(pluginapi.MethodToolsList, func(context.Context, json.RawMessage) (any, error) {
			return pluginapi.ToolsListResult{Tools: []pluginapi.PluginToolSpec{{Name: "demo.read", Description: "Read demo", ReadOnly: true}}}, nil
		})
	}
	if err := srv.Serve(context.Background(), os.Stdin, os.Stdout); err != nil {
		os.Exit(3)
	}
	os.Exit(0)
}
func setupTestPluginFixtureWithManifest(t *testing.T, dirName, binName string, manifest pluginapi.Manifest) (pluginsDir, binPath string) {
	t.Helper()
	pluginsDir = filepath.Join(t.TempDir(), "plugins")
	pluginDir := filepath.Join(pluginsDir, dirName)
	if err := os.MkdirAll(pluginDir, 0o700); err != nil {
		t.Fatalf("mkdir pluginDir: %v", err)
	}
	mRaw, err := json.Marshal(manifest)
	if err != nil {
		t.Fatalf("marshal manifest: %v", err)
	}
	if err := os.WriteFile(filepath.Join(pluginDir, "manifest.json"), mRaw, 0o600); err != nil {
		t.Fatalf("write manifest: %v", err)
	}
	binPath = filepath.Join(pluginDir, binName)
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
	return pluginsDir, binPath
}
func setupTestRuntimeAndMux(t *testing.T, manifests ...pluginapi.Manifest) (*Runtime, *http.ServeMux, string, pluginapi.Manifest) {
	t.Helper()
	manifest := testPluginsAPIManifest()
	if len(manifests) > 0 {
		manifest = manifests[0]
	}
	pluginsDir, binPath := setupTestPluginFixtureWithManifest(t, "demo", "vrn-plugin-demo", manifest)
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
	extraArgs := []string{"-test.run=^TestPluginsAPIHelperProcess$", "--", "--vrn-plugins-api-helper"}
	if slices.Contains(manifest.Capabilities, pluginapi.CapabilityToolsProvide) {
		extraArgs = append(extraArgs, "--vrn-tools-provide")
	}
	reg, err := plugins.NewRegistry(plugins.RegistryOptions{
		Discover: discOpts, PinStore: plugins.NewPinStore(filepath.Join(t.TempDir(), "pins.json")), SecretBox: box, ProjectID: "proj-e2e",
		DefaultPoolMode: plugins.PoolModePooled, IdleTTL: 3 * time.Second, ShutdownGrace: 300 * time.Millisecond, DisableSandbox: true,
		ExtraArgsForPlugin: func(plugins.DiscoveredPlugin) []string { return extraArgs },
	})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	rt, err := OpenRuntime(RuntimeOptions{AuthRoot: t.TempDir(), ProjectID: "proj-e2e", Discover: &discOpts, Registry: reg, SecretBox: box})
	if err != nil {
		t.Fatalf("OpenRuntime: %v", err)
	}
	mux := http.NewServeMux()
	rt.MountMux(mux)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		_ = rt.Close(ctx)
		_ = reg.Shutdown(ctx)
		cancel()
	})
	return rt, mux, binPath, manifest
}
func doMuxRequest(h http.Handler, method, reqPath, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "http://127.0.0.1:8791"+reqPath, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}
func TestPluginsAPIOperatorLifecycleAndHealth(t *testing.T) {
	_, h, binPath, manifest := setupTestRuntimeAndMux(t)
	listRec := doMuxRequest(h, http.MethodGet, "/api/plugins", "")
	if listRec.Code != http.StatusOK {
		t.Fatalf("GET /api/plugins = %d: %s", listRec.Code, listRec.Body.String())
	}
	var listResp struct {
		Plugins []PluginInfo `json:"plugins"`
	}
	if err := json.Unmarshal(listRec.Body.Bytes(), &listResp); err != nil || len(listResp.Plugins) != 1 {
		t.Fatalf("decode list = (%+v, %v)", listResp, err)
	}
	if got := listResp.Plugins[0]; got.ID != manifest.ID || got.State != "pending_operator_approval" || got.Enabled {
		t.Fatalf("initial plugin info = %+v", got)
	}
	if rec := doMuxRequest(h, http.MethodGet, "/api/plugins/unknown.plugin", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("GET unknown plugin = %d, want 404", rec.Code)
	}
	if rec := doMuxRequest(h, http.MethodPost, "/api/plugins/"+manifest.ID+"/enable", ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("enable before trust = %d, want 400", rec.Code)
	}
	if rec := doMuxRequest(h, http.MethodPost, "/api/plugins/"+manifest.ID+"/trust", ""); rec.Code != http.StatusOK {
		t.Fatalf("POST /trust = %d: %s", rec.Code, rec.Body.String())
	}
	if rec := doMuxRequest(h, http.MethodPost, "/api/plugins/"+manifest.ID+"/enable", ""); rec.Code != http.StatusOK {
		t.Fatalf("POST /enable = %d: %s", rec.Code, rec.Body.String())
	}
	testRec := doMuxRequest(h, http.MethodPost, "/api/plugins/"+manifest.ID+"/test", "")
	var health struct {
		OK             bool `json:"ok"`
		Status, Detail string
	}
	if testRec.Code != http.StatusOK || json.Unmarshal(testRec.Body.Bytes(), &health) != nil || !health.OK || health.Status != "ok" {
		t.Fatalf("POST /test = %d %+v", testRec.Code, health)
	}
	if rec := doMuxRequest(h, http.MethodPost, "/api/plugins/"+manifest.ID+"/disable", ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"enabled":false`) {
		t.Fatalf("POST /disable = %d: %s", rec.Code, rec.Body.String())
	}
	f, err := os.OpenFile(binPath, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatalf("open binary for tamper: %v", err)
	}
	_, _ = f.WriteString("\x00drift")
	_ = f.Close()
	if rec := doMuxRequest(h, http.MethodPost, "/api/plugins/"+manifest.ID+"/enable", ""); rec.Code != http.StatusConflict {
		t.Fatalf("POST /enable after tamper = %d, want 409: %s", rec.Code, rec.Body.String())
	}
}
func TestPluginsAPIConfigValidationAndWriteOnlySecrets(t *testing.T) {
	const secretVal = "vrn-test-secret-do-not-echo-987654321"
	_, h, _, manifest := setupTestRuntimeAndMux(t)
	for _, payload := range []string{`{"api_token":"leaked"}`, `{"config":{"api_token":"leaked"}}`} {
		rec := doMuxRequest(h, http.MethodPatch, "/api/plugins/"+manifest.ID+"/config", payload)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "PUT /api/plugins/"+manifest.ID+"/secrets/api_token") {
			t.Fatalf("PATCH secret (%s) = %d %s, want 400 with PUT hint", payload, rec.Code, rec.Body.String())
		}
	}
	if rec := doMuxRequest(h, http.MethodPatch, "/api/plugins/"+manifest.ID+"/config", `{"mode":"invalid"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("PATCH invalid enum = %d, want 400", rec.Code)
	}
	for _, payload := range []string{`{"mode":"strict","limit":5}`, `{"config":{"mode":"fast"}}`} {
		if rec := doMuxRequest(h, http.MethodPatch, "/api/plugins/"+manifest.ID+"/config", payload); rec.Code != http.StatusOK {
			t.Fatalf("PATCH valid (%s) = %d: %s", payload, rec.Code, rec.Body.String())
		}
	}
	if rec := doMuxRequest(h, http.MethodPut, "/api/plugins/"+manifest.ID+"/secrets/not_a_secret", `{"value":"x"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("PUT unknown secret = %d, want 400", rec.Code)
	}
	if rec := doMuxRequest(h, http.MethodPut, "/api/plugins/"+manifest.ID+"/secrets/api_token", `{"value":""}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("PUT empty secret = %d, want 400", rec.Code)
	}
	if rec := doMuxRequest(h, http.MethodPut, "/api/plugins/"+manifest.ID+"/secrets/api_token", `{"value":"`+strings.Repeat("a", maxPluginSecretBytes+1)+`"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("PUT oversized secret = %d, want 400", rec.Code)
	}
	putRec := doMuxRequest(h, http.MethodPut, "/api/plugins/"+manifest.ID+"/secrets/api_token", `{"value":"`+secretVal+`"}`)
	if putRec.Code != http.StatusOK || strings.Contains(putRec.Body.String(), secretVal) || !strings.Contains(putRec.Body.String(), `"configured":true`) {
		t.Fatalf("PUT secret = %d: %s", putRec.Code, putRec.Body.String())
	}
	for _, getPath := range []string{"/api/plugins", "/api/plugins/" + manifest.ID} {
		rec := doMuxRequest(h, http.MethodGet, getPath, "")
		if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), secretVal) {
			t.Fatalf("GET %s = %d (leaked plaintext or bad status)", getPath, rec.Code)
		}
	}
	getRec := doMuxRequest(h, http.MethodGet, "/api/plugins/"+manifest.ID, "")
	var single PluginInfo
	if err := json.Unmarshal(getRec.Body.Bytes(), &single); err != nil {
		t.Fatalf("unmarshal single: %v", err)
	}
	if _, hasSecInCfg := single.Config["api_token"]; hasSecInCfg || !single.Secrets["api_token"].Configured {
		t.Fatalf("single config/secrets invalid: cfg=%+v secrets=%+v", single.Config, single.Secrets)
	}
	_ = doMuxRequest(h, http.MethodPost, "/api/plugins/"+manifest.ID+"/trust", "")
	_ = doMuxRequest(h, http.MethodPost, "/api/plugins/"+manifest.ID+"/enable", "")
	testRec := doMuxRequest(h, http.MethodPost, "/api/plugins/"+manifest.ID+"/test", "")
	if testRec.Code != http.StatusOK || !strings.Contains(testRec.Body.String(), `"healthy-with-secret"`) || strings.Contains(testRec.Body.String(), secretVal) {
		t.Fatalf("POST /test with secret = %d: %s", testRec.Code, testRec.Body.String())
	}
	delSec := doMuxRequest(h, http.MethodDelete, "/api/plugins/"+manifest.ID+"/secrets/api_token", "")
	if delSec.Code != http.StatusOK || !strings.Contains(delSec.Body.String(), `"configured":false`) {
		t.Fatalf("DELETE secret = %d: %s", delSec.Code, delSec.Body.String())
	}
}
func TestPluginsAPILazyInitAndPersistenceAcrossRestart(t *testing.T) {
	const secretVal = "vrn-persisted-secret-must-be-aead-only-42"
	manifest := testPluginsAPIManifest()
	pluginsDir, _ := setupTestPluginFixtureWithManifest(t, "demo", "vrn-plugin-demo", manifest)
	root := t.TempDir()
	t.Setenv("VRN_PLUGINS_DIR", pluginsDir)
	t.Setenv("VRN_MASTER_KEY", "")
	t.Setenv("VRN_PLUGIN_PINS_FILE", "")
	t.Setenv("HOME", t.TempDir())
	opts := RuntimeOptions{AuthRoot: root, ProjectID: "proj-persist", OperatorToken: "op-token-persist"}
	rt1, err := OpenRuntime(opts)
	if err != nil {
		t.Fatalf("OpenRuntime rt1: %v", err)
	}
	h1 := http.NewServeMux()
	rt1.MountMux(h1)
	for _, step := range []struct{ method, path, body string }{
		{http.MethodPost, "/api/plugins/" + manifest.ID + "/trust", ""},
		{http.MethodPatch, "/api/plugins/" + manifest.ID + "/config", `{"mode":"strict"}`},
		{http.MethodPut, "/api/plugins/" + manifest.ID + "/secrets/api_token", `{"value":"` + secretVal + `"}`},
		{http.MethodPost, "/api/plugins/" + manifest.ID + "/enable", ""},
	} {
		if rec := doMuxRequest(h1, step.method, step.path, step.body); rec.Code != http.StatusOK {
			t.Fatalf("%s %s = %d: %s", step.method, step.path, rec.Code, rec.Body.String())
		}
	}
	statePath := filepath.Join(root, StateFilename)
	fi, err := os.Stat(statePath)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("state file stat = (%v, %v), want mode 0600", fi, err)
	}
	if rawState, err := os.ReadFile(statePath); err != nil || strings.Contains(string(rawState), secretVal) {
		t.Fatalf("plugins-state.json leaked plaintext or unreadable: err=%v", err)
	}
	if err := rt1.Close(context.Background()); err != nil {
		t.Fatalf("rt1.Close: %v", err)
	}
	rt2, err := OpenRuntime(opts)
	if err != nil {
		t.Fatalf("OpenRuntime rt2: %v", err)
	}
	defer func() { _ = rt2.Close(context.Background()) }()
	h2 := http.NewServeMux()
	rt2.MountMux(h2)
	rec := doMuxRequest(h2, http.MethodGet, "/api/plugins/"+manifest.ID, "")
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), secretVal) {
		t.Fatalf("GET after restart = %d: %s", rec.Code, rec.Body.String())
	}
	var restored PluginInfo
	if err := json.Unmarshal(rec.Body.Bytes(), &restored); err != nil {
		t.Fatalf("unmarshal restored: %v", err)
	}
	if !restored.Enabled || restored.Config["mode"] != "strict" || !restored.Secrets["api_token"].Configured {
		t.Fatalf("restored state mismatch: %+v", restored)
	}
}
func TestPluginsAPITelegramBridgeAutoStartAndStop(t *testing.T) {
	defer goleak.VerifyNone(t)
	manifest, root := testTelegramManifest(), t.TempDir()
	pluginsDir, _ := setupTestPluginFixtureWithManifest(t, "telegram", DefaultTelegramPluginID, manifest)
	t.Setenv("VRN_PLUGINS_DIR", pluginsDir)
	t.Setenv("VRN_MASTER_KEY", "")
	t.Setenv("VRN_PLUGIN_PINS_FILE", "")
	t.Setenv("HOME", t.TempDir())
	facade, replyCh := &chatCmdTestFacade{}, make(chan int, 8)
	var cleanups atomic.Int32
	var lastCfg ChatBridgeConfig
	factory := func(_ *plugins.Registry, _ ChatPluginDescriptor, cfg ChatBridgeConfig) (ChatPluginClient, func(context.Context) error, error) {
		lastCfg = cfg
		client := &chatCmdTestClient{replyNotify: replyCh, fakeChatPluginClient: fakeChatPluginClient{batches: []fakeChatPollBatch{{res: pluginapi.ChatPollOnceResult{
			NextCursor: "902", Events: []pluginapi.ChatInboundEvent{{Kind: pluginapi.ChatEventKindCommand, EventID: "901", MessageID: "1", UserID: "86481605", ChannelID: "86481605", ChannelScope: pluginapi.ChatChannelScopePrivate, Command: "status"}},
		}}}}}
		return client, func(context.Context) error { cleanups.Add(1); return nil }, nil
	}
	rt, err := OpenRuntime(RuntimeOptions{AuthRoot: root, ProjectID: "proj-tg", OperatorToken: "op-tg", ChatFacade: facade})
	if err != nil {
		t.Fatalf("OpenRuntime: %v", err)
	}
	rt.SetChatPollTiming(10*time.Millisecond, 30*time.Millisecond)
	rt.SetChatClientFactory(factory)
	h := http.NewServeMux()
	rt.MountMux(h)
	if rec := doMuxRequest(h, http.MethodPost, "/api/plugins/"+DefaultTelegramPluginID+"/trust", ""); rec.Code != http.StatusOK {
		t.Fatalf("trust = %d: %s", rec.Code, rec.Body.String())
	}
	if rec := doMuxRequest(h, http.MethodPut, "/api/plugins/"+DefaultTelegramPluginID+"/secrets/bot_token", `{"value":"123456:fake-telegram-token-value"}`); rec.Code != http.StatusOK {
		t.Fatalf("secret = %d: %s", rec.Code, rec.Body.String())
	}
	if rec := doMuxRequest(h, http.MethodPatch, "/api/plugins/"+DefaultTelegramPluginID+"/config", `{"chat_id":"86481605","allowed_user_ids":["86481605"],"allow_remote_decisions":true,"redaction_mode":"metadata_only"}`); rec.Code != http.StatusOK {
		t.Fatalf("config = %d: %s", rec.Code, rec.Body.String())
	}
	if rt.ChatBridgeManager().Bridge(DefaultTelegramPluginID) != nil {
		t.Fatal("ChatBridge must not start before plugin is enabled")
	}
	if rec := doMuxRequest(h, http.MethodPost, "/api/plugins/"+DefaultTelegramPluginID+"/enable", ""); rec.Code != http.StatusOK {
		t.Fatalf("enable = %d: %s", rec.Code, rec.Body.String())
	}
	if rt.ChatBridgeManager().Bridge(DefaultTelegramPluginID) == nil {
		t.Fatal("ChatBridge did not auto-start on enable")
	}
	if lastCfg.Policy.AllowedChannelID != "86481605" || !lastCfg.Policy.AllowRemoteDecisions || lastCfg.RedactionMode != pluginapi.NotifyRedactionMetadataOnly {
		t.Fatalf("unexpected auto-start config: %+v", lastCfg)
	}
	select {
	case <-replyCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for auto-started ChatBridge to process inbound status")
	}
	if rec := doMuxRequest(h, http.MethodPost, "/api/plugins/"+DefaultTelegramPluginID+"/disable", ""); rec.Code != http.StatusOK {
		t.Fatalf("disable = %d: %s", rec.Code, rec.Body.String())
	}
	if rt.ChatBridgeManager().Bridge(DefaultTelegramPluginID) != nil || cleanups.Load() != 1 {
		t.Fatalf("disable did not stop bridge cleanly: bridge=%v cleanups=%d", rt.ChatBridgeManager().Bridge(DefaultTelegramPluginID), cleanups.Load())
	}
	if rec := doMuxRequest(h, http.MethodPost, "/api/plugins/"+DefaultTelegramPluginID+"/enable", ""); rec.Code != http.StatusOK {
		t.Fatalf("re-enable = %d: %s", rec.Code, rec.Body.String())
	}
	if err := rt.Close(context.Background()); err != nil {
		t.Fatalf("rt.Close: %v", err)
	}
	if rt.ChatBridgeManager().Bridge(DefaultTelegramPluginID) != nil || cleanups.Load() != 2 {
		t.Fatalf("Close did not stop bridge cleanly: bridge=%v cleanups=%d", rt.ChatBridgeManager().Bridge(DefaultTelegramPluginID), cleanups.Load())
	}
	rt2, err := OpenRuntime(RuntimeOptions{AuthRoot: root, ProjectID: "proj-tg", OperatorToken: "op-tg"})
	if err != nil {
		t.Fatalf("OpenRuntime rt2: %v", err)
	}
	rt2.SetChatPollTiming(10*time.Millisecond, 30*time.Millisecond)
	rt2.SetChatClientFactory(factory)
	rt2.SetChatFacade(facade)
	if rt2.ChatBridgeManager().Bridge(DefaultTelegramPluginID) == nil {
		t.Fatal("ChatBridge did not auto-start from persisted enabled state")
	}
	if err := rt2.Close(context.Background()); err != nil {
		t.Fatalf("rt2.Close: %v", err)
	}
	if cleanups.Load() != 3 {
		t.Fatalf("expected 3 cleanups total, got %d", cleanups.Load())
	}
}
func TestPluginsAPIChatBridgeManagerMultiPluginAndSecrets(t *testing.T) {
	defer goleak.VerifyNone(t)
	const alphaID, betaID = "vrn-plugin-chat-alpha", "vrn-plugin-chat-beta"
	pluginsDir, _ := setupTestPluginFixtureWithManifest(t, "chat-alpha", alphaID, testChatSurfaceManifest(alphaID, "Chat Alpha", []string{"api_key"}))
	betaDir := filepath.Join(pluginsDir, "chat-beta")
	if err := os.MkdirAll(betaDir, 0o700); err != nil {
		t.Fatalf("mkdir beta: %v", err)
	}
	bRaw, _ := json.Marshal(testChatSurfaceManifest(betaID, "Chat Beta", []string{"oauth_token", "signing_secret"}))
	if err := os.WriteFile(filepath.Join(betaDir, "manifest.json"), bRaw, 0o600); err != nil {
		t.Fatalf("write beta manifest: %v", err)
	}
	if rawBin, err := os.ReadFile(filepath.Join(pluginsDir, "chat-alpha", alphaID)); err != nil || os.WriteFile(filepath.Join(betaDir, betaID), rawBin, 0o700) != nil {
		t.Fatalf("copy beta bin: %v", err)
	}
	root := t.TempDir()
	t.Setenv("VRN_PLUGINS_DIR", pluginsDir)
	t.Setenv("VRN_MASTER_KEY", "")
	t.Setenv("VRN_PLUGIN_PINS_FILE", "")
	t.Setenv("HOME", t.TempDir())
	opened, clients := map[string]map[string]string{}, map[string]*fakeChatPluginClient{}
	var cleanups atomic.Int32
	factory := func(_ *plugins.Registry, desc ChatPluginDescriptor, cfg ChatBridgeConfig) (ChatPluginClient, func(context.Context) error, error) {
		sec, err := desc.OpenSecrets()
		if err != nil {
			return nil, nil, err
		}
		opened[cfg.PluginID] = sec
		cl := &fakeChatPluginClient{}
		if cfg.PluginID == alphaID {
			cl.batches = []fakeChatPollBatch{{res: pluginapi.ChatPollOnceResult{NextCursor: "c-2", Events: []pluginapi.ChatInboundEvent{{EventID: "e-1", Kind: pluginapi.ChatEventKindCommand, ChannelID: "ch-alpha", ChannelScope: pluginapi.ChatChannelScopePrivate, UserID: "u-1", Command: "status"}}}}}
		}
		clients[cfg.PluginID] = cl
		return cl, func(context.Context) error { cleanups.Add(1); return nil }, nil
	}
	rt, err := OpenRuntime(RuntimeOptions{AuthRoot: root, ProjectID: "proj-chat", OperatorToken: "op-chat", ChatFacade: &fakeDeskChatFacade{}})
	if err != nil {
		t.Fatalf("OpenRuntime: %v", err)
	}
	rt.SetChatPollTiming(10*time.Millisecond, 30*time.Millisecond)
	rt.SetChatClientFactory(factory)
	h := http.NewServeMux()
	rt.MountMux(h)
	for _, s := range [][3]string{
		{http.MethodPost, "/api/plugins/" + alphaID + "/trust", ""}, {http.MethodPut, "/api/plugins/" + alphaID + "/secrets/api_key", `{"value":"alpha-secret-token-value"}`},
		{http.MethodPatch, "/api/plugins/" + alphaID + "/config", `{"channel_id":"ch-alpha","allowed_user_ids":["u-1"],"allow_remote_decisions":true}`},
		{http.MethodPost, "/api/plugins/" + betaID + "/trust", ""}, {http.MethodPut, "/api/plugins/" + betaID + "/secrets/oauth_token", `{"value":"beta-oauth-token-value"}`},
		{http.MethodPost, "/api/plugins/" + betaID + "/enable", ""},
	} {
		if rec := doMuxRequest(h, s[0], s[1], s[2]); rec.Code != http.StatusOK {
			t.Fatalf("%s %s = %d: %s", s[0], s[1], rec.Code, rec.Body.String())
		}
	}
	if rec := doMuxRequest(h, http.MethodPatch, "/api/plugins/"+betaID+"/config", `{"channel_id":"ch-beta","allowed_user_ids":["u-1"]}`); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "signing_secret") {
		t.Fatalf("expected 400 missing signing_secret, got %d: %s", rec.Code, rec.Body.String())
	}
	if rt.ChatBridgeManager().Count() != 0 {
		t.Fatalf("beta started without signing_secret: %v", rt.ChatBridgeManager().ActivePluginIDs())
	}
	for _, s := range [][3]string{
		{http.MethodPut, "/api/plugins/" + betaID + "/secrets/signing_secret", `{"value":"beta-signing-secret-value"}`},
		{http.MethodPatch, "/api/plugins/" + betaID + "/config", `{"channel_id":"ch-beta","allowed_user_ids":["u-1"]}`},
		{http.MethodPost, "/api/plugins/" + alphaID + "/enable", ""},
	} {
		if rec := doMuxRequest(h, s[0], s[1], s[2]); rec.Code != http.StatusOK {
			t.Fatalf("%s %s = %d: %s", s[0], s[1], rec.Code, rec.Body.String())
		}
	}
	if got := rt.ChatBridgeManager().ActivePluginIDs(); !slices.Equal(got, []string{alphaID, betaID}) {
		t.Fatalf("active bridges = %v, want [%s %s]", got, alphaID, betaID)
	}
	if opened[alphaID]["api_key"] != "alpha-secret-token-value" || opened[betaID]["oauth_token"] != "beta-oauth-token-value" || opened[betaID]["signing_secret"] != "beta-signing-secret-value" {
		t.Fatalf("manifest secrets mismatch: %+v", opened)
	}
	if err := rt.NotifyDeskEventSync(context.Background(), DeskNotifyPayload{Kind: pluginapi.NotifyEventDecisionBlocked, TaskKey: "VRN-42", Title: "Broadcast"}); err != nil {
		t.Fatalf("NotifyDeskEventSync: %v", err)
	}
	_ = rt.NotifyDeskEventSync(context.Background(), DeskNotifyPayload{Kind: pluginapi.NotifyEventDecisionBlocked, TaskKey: "VRN-42", Title: "Secret", Private: true})
	for _, id := range []string{alphaID, betaID} {
		clients[id].mu.Lock()
		n := len(clients[id].notifications)
		clients[id].mu.Unlock()
		if n != 1 {
			t.Fatalf("%s notifications = %d, want 1", id, n)
		}
	}
	if err := rt.Close(context.Background()); err != nil || cleanups.Load() != 2 {
		t.Fatalf("Close = (%v, cleanups=%d)", err, cleanups.Load())
	}
}
func TestTrustSeparatesConfigSchemaFromToolSchema(t *testing.T) {
	rt, h, _, manifest := setupTestRuntimeAndMux(t)
	wantConfigSHA, err := plugins.ComputeConfigSchemaSHA256(manifest)
	if err != nil {
		t.Fatalf("ComputeConfigSchemaSHA256: %v", err)
	}
	if rec := doMuxRequest(h, http.MethodPost, "/api/plugins/"+manifest.ID+"/trust", ""); rec.Code != http.StatusOK {
		t.Fatalf("POST /trust (empty) = %d: %s", rec.Code, rec.Body.String())
	}
	st, ok := rt.reg.Get(manifest.ID)
	if !ok {
		t.Fatalf("plugin %s missing from registry", manifest.ID)
	}
	if st.ConfigSchemaSHA256 != wantConfigSHA {
		t.Fatalf("ConfigSchemaSHA256 = %q, want %q", st.ConfigSchemaSHA256, wantConfigSHA)
	}
	if st.ToolSchemaSHA256 != "" {
		t.Fatalf("ToolSchemaSHA256 = %q, want empty after default trust", st.ToolSchemaSHA256)
	}
	explicitToolSHA := strings.Repeat("a", 64)
	if rec := doMuxRequest(h, http.MethodPost, "/api/plugins/"+manifest.ID+"/trust", `{"tool_schema_sha256":"`+explicitToolSHA+`"}`); rec.Code != http.StatusOK {
		t.Fatalf("POST /trust (explicit tool schema) = %d: %s", rec.Code, rec.Body.String())
	}
	st, ok = rt.reg.Get(manifest.ID)
	if !ok {
		t.Fatalf("plugin %s missing from registry", manifest.ID)
	}
	if st.ConfigSchemaSHA256 != wantConfigSHA {
		t.Fatalf("ConfigSchemaSHA256 = %q, want %q", st.ConfigSchemaSHA256, wantConfigSHA)
	}
	if st.ToolSchemaSHA256 != explicitToolSHA {
		t.Fatalf("ToolSchemaSHA256 = %q, want %q", st.ToolSchemaSHA256, explicitToolSHA)
	}
	if rec := doMuxRequest(h, http.MethodPost, "/api/plugins/"+manifest.ID+"/trust", `{}`); rec.Code != http.StatusOK {
		t.Fatalf("POST /trust (re-trust empty json) = %d: %s", rec.Code, rec.Body.String())
	}
	st, ok = rt.reg.Get(manifest.ID)
	if !ok {
		t.Fatalf("plugin %s missing from registry", manifest.ID)
	}
	if st.ConfigSchemaSHA256 != wantConfigSHA {
		t.Fatalf("ConfigSchemaSHA256 after re-trust = %q, want %q", st.ConfigSchemaSHA256, wantConfigSHA)
	}
	if st.ToolSchemaSHA256 != explicitToolSHA {
		t.Fatalf("ToolSchemaSHA256 after re-trust = %q, want preserved %q", st.ToolSchemaSHA256, explicitToolSHA)
	}
}
func TestTrustAutoPinsToolSchemaForToolsProvide(t *testing.T) {
	manifest := testPluginsAPIManifest()
	manifest.Capabilities = append(manifest.Capabilities, pluginapi.CapabilityToolsProvide)
	rt, h, _, manifest := setupTestRuntimeAndMux(t, manifest)
	wantToolSHA, err := pluginapi.CanonicalToolSpecsSHA256([]pluginapi.PluginToolSpec{{Name: "demo.read", Description: "Read demo", ReadOnly: true}})
	if err != nil {
		t.Fatalf("CanonicalToolSpecsSHA256: %v", err)
	}
	if rec := doMuxRequest(h, http.MethodPost, "/api/plugins/"+manifest.ID+"/trust", ""); rec.Code != http.StatusOK {
		t.Fatalf("POST /trust (auto-probe) = %d: %s", rec.Code, rec.Body.String())
	}
	st, ok := rt.reg.Get(manifest.ID)
	if !ok || st.ToolSchemaSHA256 != wantToolSHA || st.ToolSchemaSHA256 == st.ConfigSchemaSHA256 {
		t.Fatalf("auto-pinned status = (%+v, %v), want ToolSchemaSHA256=%q", st, ok, wantToolSHA)
	}
	explicitSHA := strings.Repeat("c", 64)
	if rec := doMuxRequest(h, http.MethodPost, "/api/plugins/"+manifest.ID+"/trust", `{"tool_schema_sha256":"`+explicitSHA+`"}`); rec.Code != http.StatusOK {
		t.Fatalf("POST /trust (explicit) = %d: %s", rec.Code, rec.Body.String())
	}
	if st, _ = rt.reg.Get(manifest.ID); st.ToolSchemaSHA256 != explicitSHA {
		t.Fatalf("explicit ToolSchemaSHA256 = %q, want %q", st.ToolSchemaSHA256, explicitSHA)
	}
}
