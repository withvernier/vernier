package plugindesk

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"go.uber.org/goleak"

	"vernier/internal/plugins"
	"vernier/internal/security"
	"vernier/pkg/pluginapi"
)

type fakeConfluenceClient struct {
	mu      sync.Mutex
	calls   []ConfluencePollUpdatesParams
	results []ConfluencePollUpdatesResult
	errs    []error
	idx     int
}

func (f *fakeConfluenceClient) PollUpdates(_ context.Context, _ string, params ConfluencePollUpdatesParams) (ConfluencePollUpdatesResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, params)
	i := f.idx
	f.idx++
	var err error
	if i < len(f.errs) {
		err = f.errs[i]
	}
	if err != nil {
		return ConfluencePollUpdatesResult{}, err
	}
	if i < len(f.results) {
		return f.results[i], nil
	}
	return ConfluencePollUpdatesResult{}, nil
}

func testConfluenceManifest() pluginapi.Manifest {
	return pluginapi.Manifest{
		ManifestVersion: pluginapi.ManifestVersionV1,
		ID:              DefaultConfluencePluginID,
		Name:            "Vernier Confluence Server/DC Plugin",
		Version:         "1.0.0",
		Description:     "Confluence bridge lifecycle test manifest",
		Capabilities: []pluginapi.Capability{
			pluginapi.CapabilitySourceProvide,
			pluginapi.CapabilityToolsProvide,
			pluginapi.CapabilityCommentPublish,
			CapabilitySignalConfluence,
		},
		Permissions: pluginapi.Permissions{
			Secrets: []string{"api_token"},
		},
		ConfigSchema: pluginapi.ConfigSchema{
			Fields: []pluginapi.ConfigField{
				{Name: "base_url", Type: pluginapi.FieldTypeURL, Required: true},
				{Name: "space_keys", Type: pluginapi.FieldTypeStringList},
				{Name: "cql_filter", Type: pluginapi.FieldTypeString},
				{Name: "poll_enabled", Type: pluginapi.FieldTypeBool, Default: true},
				{Name: "include_comments", Type: pluginapi.FieldTypeBool, Default: true},
				{Name: "poll_interval_seconds", Type: pluginapi.FieldTypeInt, Default: 60},
				{Name: "api_token", Type: pluginapi.FieldTypeString, Required: true, Secret: true},
			},
		},
	}
}

func testConfluencePollResults(syntheticPAT string) []ConfluencePollUpdatesResult {
	rev2 := ConfluenceSignalV1{
		Schema: "signal.v1", Op: "observe", Item: "confluence:ARCH:page:101",
		Revision: "rev-2", Replaces: "rev-1", Title: "ARCH/101: Updated", Text: "Second revision",
	}
	return []ConfluencePollUpdatesResult{
		{
			SpaceKeys: []string{"ARCH"}, NextSince: "2026-12-27T12:00:00Z",
			Signals: []ConfluenceSignalV1{
				{
					Schema: "signal.v1", Op: "observe", Item: "confluence:ARCH:page:101", Revision: "rev-1",
					Title: "ARCH/101: Architecture", Text: "Leaked token=" + syntheticPAT,
					Author: ConfluenceSignalAuthor{Label: "alice", Kind: "human"}, Path: "wiki/pages/101",
				},
				{Schema: "signal.v1", Op: "delete_all", Item: "bad", Revision: "r1"},
				{Schema: "signal.v1", Op: "observe", Item: "confluence:ARCH:page:101", Revision: "rev-1", Title: "dup", Text: "dup"},
			},
		},
		{SpaceKeys: []string{"ARCH"}, NextSince: "2026-12-27T12:05:00Z", Signals: []ConfluenceSignalV1{rev2}},
		{SpaceKeys: []string{"ARCH"}, NextSince: "2026-12-27T12:05:00Z", Signals: []ConfluenceSignalV1{rev2}},
	}
}

func TestConfluenceBridgePollSanitizeDedupAndRetry(t *testing.T) {
	defer goleak.VerifyNone(t)
	syntheticPAT := "ghp_" + strings.Repeat("Z9y8X7w6V5", 4)
	client := &fakeConfluenceClient{results: testConfluencePollResults(syntheticPAT)}

	var delivered []ConfluenceSignalV1
	failOnce := true
	bridge, err := NewConfluenceBridge(client, ConfluenceSignalSinkFunc(func(_ context.Context, baseURL string, sig ConfluenceSignalV1) error {
		if baseURL != "https://confluence.corp.example.com/wiki" {
			t.Fatalf("unexpected baseURL %q", baseURL)
		}
		if sig.Revision == "rev-2" && failOnce {
			failOnce = false
			return errors.New("transient pg error")
		}
		delivered = append(delivered, sig)
		return nil
	}), ConfluenceBridgeConfig{
		BaseURL:         "https://confluence.corp.example.com/wiki/",
		SpaceKeys:       []string{"ARCH", "SEC"},
		CQLFilter:       `label = "adr"`,
		IncludeComments: false,
		PollInterval:    20 * time.Millisecond,
		MaxDedup:        2,
		PublishedCommentIDs: func(context.Context) []string {
			return []string{"5002"}
		},
	})
	if err != nil {
		t.Fatalf("NewConfluenceBridge: %v", err)
	}
	if !slices.Equal(bridge.SpaceKeys(), []string{"ARCH", "SEC"}) {
		t.Fatalf("unexpected space keys: %v", bridge.SpaceKeys())
	}

	ctx := context.Background()
	n, err := bridge.PollOnce(ctx)
	if err != nil || n != 1 || len(delivered) != 1 {
		t.Fatalf("poll 1: n=%d err=%v delivered=%d", n, err, len(delivered))
	}
	if strings.Contains(delivered[0].Text, "ghp_") {
		t.Fatalf("secret leaked in delivered Confluence signal: %q", delivered[0].Text)
	}
	if st := bridge.Stats(); st.Since != "2026-12-27T12:00:00Z" || st.Duplicates != 1 || st.Delivered != 1 {
		t.Fatalf("unexpected stats after poll 1: %+v", st)
	}

	// Poll 2 fails sink delivery; since must remain at 12:00:00Z and rev-2 must not be marked seen.
	if _, err := bridge.PollOnce(ctx); err == nil {
		t.Fatal("poll 2 expected sink error")
	}
	if st := bridge.Stats(); st.Since != "2026-12-27T12:00:00Z" || st.Errors != 1 || st.LastError == "" {
		t.Fatalf("unexpected stats after failed poll 2: %+v", st)
	}

	// Poll 3 retries rev-2 and advances since.
	n, err = bridge.PollOnce(ctx)
	if err != nil || n != 1 || len(delivered) != 2 {
		t.Fatalf("poll 3: n=%d err=%v delivered=%d", n, err, len(delivered))
	}
	if st := bridge.Stats(); st.Since != "2026-12-27T12:05:00Z" || st.LastError != "" || st.Delivered != 2 {
		t.Fatalf("unexpected stats after poll 3: %+v", st)
	}

	// Verify PollUpdates received explicit include_comments=false, cql_filter, published_comment_ids, and since cursor.
	if len(client.calls) != 3 || client.calls[1].Since != "2026-12-27T12:00:00Z" ||
		client.calls[0].CQLFilter != `label = "adr"` ||
		client.calls[0].IncludeComments == nil || *client.calls[0].IncludeComments ||
		!slices.Equal(client.calls[0].PublishedCommentIDs, []string{"5002"}) {
		t.Fatalf("unexpected poll params: %+v", client.calls)
	}
}

func TestConfluenceBridgeValidationConfigAndSandbox(t *testing.T) {
	sink := ConfluenceSignalSinkFunc(func(context.Context, string, ConfluenceSignalV1) error { return nil })
	fc := &fakeConfluenceClient{}
	if _, err := NewConfluenceBridge(nil, sink, ConfluenceBridgeConfig{BaseURL: "https://wiki.example.com"}); err == nil {
		t.Fatal("expected error for nil client")
	}
	if _, err := NewConfluenceBridge(fc, nil, ConfluenceBridgeConfig{BaseURL: "https://wiki.example.com"}); err == nil {
		t.Fatal("expected error for nil sink")
	}
	for _, bad := range []string{"", "http://wiki.example.com", "https://user:pass@wiki.example.com", "https://wiki.example.com?a=1"} {
		if _, err := NewConfluenceBridge(fc, sink, ConfluenceBridgeConfig{BaseURL: bad}); err == nil {
			t.Fatalf("expected validation error for base_url %q", bad)
		}
	}
	if b, err := NewConfluenceBridge(fc, sink, ConfluenceBridgeConfig{BaseURL: "http://127.0.0.1:8090/wiki/"}); err != nil || b.BaseURL() != "http://127.0.0.1:8090/wiki" {
		t.Fatalf("loopback base_url failed: b=%v err=%v", b, err)
	}

	if _, ok := buildConfluenceBridgeConfig(map[string]any{"base_url": "https://wiki.example.com", "poll_enabled": false}, 0, 0, nil); ok {
		t.Fatal("poll_enabled=false must disable Confluence bridge config")
	}
	cfg, ok := buildConfluenceBridgeConfig(map[string]any{
		"base_url":              "https://wiki.example.com/confluence/",
		"space_keys":            "ARCH, OPS",
		"cql_filter":            "type = page",
		"include_comments":      false,
		"poll_interval_seconds": json.Number("45"),
	}, 0, 0, nil)
	if !ok || cfg.BaseURL != "https://wiki.example.com/confluence" || !slices.Equal(cfg.SpaceKeys, []string{"ARCH", "OPS"}) ||
		cfg.IncludeComments || cfg.PollInterval != 45*time.Second || cfg.CQLFilter != "type = page" {
		t.Fatalf("unexpected ConfluenceBridgeConfig: ok=%v cfg=%+v", ok, cfg)
	}

	m := testConfluenceManifest()
	spec := buildConfluenceSandboxSpec(plugins.DiscoveredPlugin{BinaryPath: "/opt/plugins/vrn-plugin-confluence", Manifest: &m}, "/tmp/cf", map[string]any{"base_url": "https://wiki.example.com/confluence"})
	if spec == nil || spec.NetworkMode != "allowlist_https" || !slices.Equal(spec.AllowedHosts, []string{"wiki.example.com"}) {
		t.Fatalf("unexpected sandbox spec: %+v", spec)
	}
}

func setupConfluenceLifecycleRuntime(t *testing.T, sink ConfluenceSignalSink) (*Runtime, *http.ServeMux, string) {
	t.Helper()
	pluginsDir, binPath := setupTestPluginFixtureWithManifest(t, "confluence", DefaultConfluencePluginID, testConfluenceManifest())
	t.Setenv("VRN_PLUGINS_DIR", pluginsDir)
	t.Setenv("HOME", t.TempDir())
	rawKey := make([]byte, security.SecretKeySize)
	for i := range rawKey {
		rawKey[i] = byte(i + 41)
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
		Discover: discOpts, PinStore: plugins.NewPinStore(filepath.Join(t.TempDir(), "pins.json")),
		SecretBox: box, ProjectID: "proj-cf-life", DefaultPoolMode: plugins.PoolModePooled, DisableSandbox: true,
	})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	rt, err := OpenRuntime(RuntimeOptions{AuthRoot: t.TempDir(), ProjectID: "proj-cf-life", Discover: &discOpts, Registry: reg, SecretBox: box, ConfluenceSink: sink})
	if err != nil {
		t.Fatalf("OpenRuntime: %v", err)
	}
	mux := http.NewServeMux()
	rt.MountMux(mux)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = rt.Close(ctx)
		_ = reg.Shutdown(ctx)
	})
	return rt, mux, binPath
}

func TestConfluenceBridgeStartStopAndRuntimeLifecycle(t *testing.T) {
	defer goleak.VerifyNone(t)
	var deliveredCount atomic.Int32
	var cleanupCount atomic.Int32
	signalCh := make(chan ConfluenceSignalV1, 4)
	rt, mux, binPath := setupConfluenceLifecycleRuntime(t, ConfluenceSignalSinkFunc(func(_ context.Context, _ string, sig ConfluenceSignalV1) error {
		deliveredCount.Add(1)
		select {
		case signalCh <- sig:
		default:
		}
		return nil
	}))

	rt.SetConfluencePollTiming(15*time.Millisecond, 50*time.Millisecond)
	rt.SetConfluenceClientFactory(func(_ *plugins.Registry, cfg ConfluenceBridgeConfig) (ConfluencePluginClient, func(context.Context) error, error) {
		fc := &fakeConfluenceClient{
			results: []ConfluencePollUpdatesResult{
				{
					SpaceKeys: cfg.SpaceKeys,
					NextSince: "2026-12-27T13:00:00Z",
					Signals: []ConfluenceSignalV1{
						{Schema: "signal.v1", Op: "observe", Item: "confluence:ARCH:page:7", Revision: "r1", Title: "ARCH/7: Spec", Text: "Hello"},
					},
				},
			},
		}
		return fc, func(context.Context) error {
			cleanupCount.Add(1)
			return nil
		}, nil
	})

	if rt.ConfluenceBridge() != nil {
		t.Fatal("ConfluenceBridge must not start before plugin is trusted, configured, secret-set, and enabled")
	}

	binSHA, err := plugins.ComputeFileSHA256(binPath)
	if err != nil {
		t.Fatalf("ComputeFileSHA256: %v", err)
	}
	if rec := doToolsJSONReq(t, mux, http.MethodPost, "/api/plugins/"+DefaultConfluencePluginID+"/trust", map[string]any{"binary_sha256": binSHA}, nil); rec.Code != http.StatusOK {
		t.Fatalf("trust = %d: %s", rec.Code, rec.Body.String())
	}
	if rec := doToolsJSONReq(t, mux, http.MethodPut, "/api/plugins/"+DefaultConfluencePluginID+"/secrets/api_token", map[string]any{"value": "test-pat-value"}, nil); rec.Code != http.StatusOK {
		t.Fatalf("secret = %d: %s", rec.Code, rec.Body.String())
	}
	if rec := doToolsJSONReq(t, mux, http.MethodPatch, "/api/plugins/"+DefaultConfluencePluginID+"/config", map[string]any{"base_url": "https://confluence.corp.example.com/wiki", "space_keys": []string{"ARCH"}, "poll_enabled": true}, nil); rec.Code != http.StatusOK {
		t.Fatalf("config = %d: %s", rec.Code, rec.Body.String())
	}
	if rec := doToolsJSONReq(t, mux, http.MethodPost, "/api/plugins/"+DefaultConfluencePluginID+"/enable", nil, nil); rec.Code != http.StatusOK {
		t.Fatalf("enable = %d: %s", rec.Code, rec.Body.String())
	}

	if rt.ConfluenceBridge() == nil || rt.ConfluenceBridge().BaseURL() != "https://confluence.corp.example.com/wiki" {
		t.Fatalf("ConfluenceBridge failed to auto-start: %v", rt.ConfluenceBridge())
	}
	select {
	case sig := <-signalCh:
		if sig.Item != "confluence:ARCH:page:7" {
			t.Fatalf("unexpected delivered signal: %+v", sig)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for auto-started ConfluenceBridge poll")
	}

	// Disabling polling via config patch stops the bridge; re-enabling restarts it.
	if rec := doToolsJSONReq(t, mux, http.MethodPatch, "/api/plugins/"+DefaultConfluencePluginID+"/config", map[string]any{"poll_enabled": false}, nil); rec.Code != http.StatusOK {
		t.Fatalf("config disable poll = %d: %s", rec.Code, rec.Body.String())
	}
	if rt.ConfluenceBridge() != nil {
		t.Fatal("ConfluenceBridge must stop when poll_enabled becomes false")
	}
	if rec := doToolsJSONReq(t, mux, http.MethodPatch, "/api/plugins/"+DefaultConfluencePluginID+"/config", map[string]any{"poll_enabled": true}, nil); rec.Code != http.StatusOK {
		t.Fatalf("config enable poll = %d: %s", rec.Code, rec.Body.String())
	}
	if rt.ConfluenceBridge() == nil {
		t.Fatal("ConfluenceBridge must restart when poll_enabled becomes true")
	}

	// Disabling the plugin stops the bridge and invokes cleanup.
	if rec := doToolsJSONReq(t, mux, http.MethodPost, "/api/plugins/"+DefaultConfluencePluginID+"/disable", nil, nil); rec.Code != http.StatusOK {
		t.Fatalf("disable = %d: %s", rec.Code, rec.Body.String())
	}
	if rt.ConfluenceBridge() != nil {
		t.Fatal("ConfluenceBridge must stop when plugin is disabled")
	}
	if cleanupCount.Load() < 2 {
		t.Fatalf("expected cleanup to be called on reconcile/disable, got %d", cleanupCount.Load())
	}
}

type fakeConfluenceRPCInvoker struct {
	gotMethod string
	gotParams ConfluencePollUpdatesParams
}

func (f *fakeConfluenceRPCInvoker) Call(_ context.Context, method string, params, out any) error {
	f.gotMethod = method
	if p, ok := params.(ConfluencePollUpdatesParams); ok {
		f.gotParams = p
	}
	if res, ok := out.(*ConfluencePollUpdatesResult); ok {
		*res = ConfluencePollUpdatesResult{SpaceKeys: []string{"ARCH"}, NextSince: "2026-12-27T14:00:00Z"}
	}
	return nil
}

func TestNewRegistryConfluenceClientRPC(t *testing.T) {
	if _, err := NewRegistryConfluenceClient(nil).PollUpdates(context.Background(), DefaultConfluencePluginID, ConfluencePollUpdatesParams{}); err == nil {
		t.Fatal("expected error for nil RPC invoker")
	}
	inc := true
	inv := &fakeConfluenceRPCInvoker{}
	res, err := NewRegistryConfluenceClient(inv).PollUpdates(context.Background(), DefaultConfluencePluginID, ConfluencePollUpdatesParams{
		SpaceKeys:       []string{"ARCH"},
		IncludeComments: &inc,
	})
	if err != nil || inv.gotMethod != confluenceMethodPollUpdates || res.NextSince != "2026-12-27T14:00:00Z" ||
		!slices.Equal(inv.gotParams.SpaceKeys, []string{"ARCH"}) || inv.gotParams.IncludeComments == nil || !*inv.gotParams.IncludeComments {
		t.Fatalf("unexpected RPC call result: method=%q params=%+v res=%+v err=%v", inv.gotMethod, inv.gotParams, res, err)
	}
}
