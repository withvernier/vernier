package plugindesk

import (
	"context"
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

const testConfluenceSourcePluginID = "vrn-plugin-confluence"

type fakeConfluenceClient struct {
	mu      sync.Mutex
	calls   []SourcePollParams
	results []SourcePollResult
	errs    []error
	idx     int
}

func (f *fakeConfluenceClient) PollSignals(_ context.Context, _ string, params SourcePollParams) (SourcePollResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, params)
	i := f.idx
	f.idx++
	if i < len(f.errs) && f.errs[i] != nil {
		return SourcePollResult{}, f.errs[i]
	}
	if i < len(f.results) {
		return f.results[i], nil
	}
	return SourcePollResult{}, nil
}

func testConfluenceManifest() pluginapi.Manifest {
	return pluginapi.Manifest{
		ManifestVersion: pluginapi.ManifestVersionV1,
		ID:              testConfluenceSourcePluginID,
		Name:            "Vernier Confluence Server/DC Plugin",
		Version:         "1.0.0",
		Description:     "Confluence source signal lifecycle test manifest",
		Capabilities: []pluginapi.Capability{
			pluginapi.CapabilitySourceProvide,
			pluginapi.CapabilityToolsProvide,
			pluginapi.CapabilityCommentPublish,
			CapabilitySensorPoll,
		},
		Permissions: pluginapi.Permissions{
			Network: []string{"confluence.corp.example.com"},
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

func testConfluencePollResults(syntheticPAT string) []SourcePollResult {
	rev2 := SourceSignalV1{
		Schema: "signal.v1", Op: "observe", Item: "confluence:ARCH:page:101",
		Revision: "rev-2", Replaces: "rev-1", Title: "ARCH/101: Updated", Text: "Second revision",
	}
	return []SourcePollResult{
		{
			Scope: "ARCH", OriginHost: "confluence.corp.example.com", NextSince: "2026-12-27T12:00:00Z",
			Signals: []SourceSignalV1{
				{
					Schema: "signal.v1", Op: "observe", Item: "confluence:ARCH:page:101", Revision: "rev-1",
					Title: "ARCH/101: Architecture", Text: "Leaked token=" + syntheticPAT,
					Author: SourceSignalAuthor{Label: "alice", Kind: "human"}, Path: "wiki/pages/101",
				},
				{Schema: "signal.v1", Op: "delete_all", Item: "bad", Revision: "r1"},
				{Schema: "signal.v1", Op: "observe", Item: "confluence:ARCH:page:101", Revision: "rev-1", Title: "dup", Text: "dup"},
			},
		},
		{Scope: "ARCH", OriginHost: "confluence.corp.example.com", NextSince: "2026-12-27T12:05:00Z", Signals: []SourceSignalV1{rev2}},
		{Scope: "ARCH", OriginHost: "confluence.corp.example.com", NextSince: "2026-12-27T12:05:00Z", Signals: []SourceSignalV1{rev2}},
	}
}

func TestConfluenceBridgePollSanitizeDedupAndRetry(t *testing.T) {
	defer goleak.VerifyNone(t)
	syntheticPAT := "ghp_" + strings.Repeat("Z9y8X7w6V5", 4)
	client := &fakeConfluenceClient{results: testConfluencePollResults(syntheticPAT)}

	var delivered []SourceSignalV1
	failOnce := true
	poller, err := NewSourceSignalPoller(client, SourceSignalSinkFunc(func(_ context.Context, d SourceSignalDelivery) error {
		if d.OriginHost != "confluence.corp.example.com" {
			t.Fatalf("unexpected origin_host %q", d.OriginHost)
		}
		if d.Signal.Revision == "rev-2" && failOnce {
			failOnce = false
			return errors.New("transient pg error")
		}
		delivered = append(delivered, d.Signal)
		return nil
	}), ManagedSourcePlugin{
		PluginID:   testConfluenceSourcePluginID,
		Scope:      "ARCH",
		OriginHost: "https://confluence.corp.example.com/wiki/",
		Config: map[string]any{
			"base_url":         "https://confluence.corp.example.com/wiki/",
			"space_keys":       []string{"ARCH", "SEC"},
			"cql_filter":       `label = "adr"`,
			"include_comments": false,
		},
	}, SourceSignalBridgeManagerOptions{
		PollInterval: 20 * time.Millisecond,
		MaxDedup:     2,
		ExcludeIDs: func(context.Context, string) []string {
			return []string{"5002"}
		},
	})
	if err != nil {
		t.Fatalf("NewSourceSignalPoller: %v", err)
	}
	if poller.plugin.OriginHost != "confluence.corp.example.com" {
		t.Fatalf("unexpected normalized origin_host: %q", poller.plugin.OriginHost)
	}

	ctx := context.Background()
	n, err := poller.PollOnce(ctx)
	if err != nil || n != 1 || len(delivered) != 1 {
		t.Fatalf("poll 1: n=%d err=%v delivered=%d", n, err, len(delivered))
	}
	if strings.Contains(delivered[0].Text, "ghp_") {
		t.Fatalf("secret leaked in delivered Confluence signal: %q", delivered[0].Text)
	}
	if st := poller.Stats(); st.Since != "2026-12-27T12:00:00Z" || st.Duplicates != 1 || st.Delivered != 1 {
		t.Fatalf("unexpected stats after poll 1: %+v", st)
	}

	// Poll 2 fails sink delivery; since must remain at 12:00:00Z and rev-2 must not be marked seen.
	if _, err := poller.PollOnce(ctx); err == nil {
		t.Fatal("poll 2 expected sink error")
	}
	if st := poller.Stats(); st.Since != "2026-12-27T12:00:00Z" || st.Errors != 1 || st.LastError == "" {
		t.Fatalf("unexpected stats after failed poll 2: %+v", st)
	}

	// Poll 3 retries rev-2 and advances since.
	n, err = poller.PollOnce(ctx)
	if err != nil || n != 1 || len(delivered) != 2 {
		t.Fatalf("poll 3: n=%d err=%v delivered=%d", n, err, len(delivered))
	}
	if st := poller.Stats(); st.Since != "2026-12-27T12:05:00Z" || st.LastError != "" || st.Delivered != 2 {
		t.Fatalf("unexpected stats after poll 3: %+v", st)
	}

	// Verify PollSignals received config, exclude_ids, and since cursor.
	if len(client.calls) != 3 || client.calls[1].Since != "2026-12-27T12:00:00Z" ||
		client.calls[0].Config["cql_filter"] != `label = "adr"` ||
		client.calls[0].Config["include_comments"] != false ||
		!slices.Equal(client.calls[0].ExcludeIDs, []string{"5002"}) {
		t.Fatalf("unexpected poll params: %+v", client.calls)
	}
}

func TestConfluenceBridgeValidationConfigAndSandbox(t *testing.T) {
	sink := SourceSignalSinkFunc(func(context.Context, SourceSignalDelivery) error { return nil })
	fc := &fakeConfluenceClient{}
	validPlugin := ManagedSourcePlugin{PluginID: testConfluenceSourcePluginID, OriginHost: "https://wiki.example.com"}
	if _, err := NewSourceSignalPoller(nil, sink, validPlugin, SourceSignalBridgeManagerOptions{}); err == nil {
		t.Fatal("expected error for nil client")
	}
	if _, err := NewSourceSignalPoller(fc, nil, validPlugin, SourceSignalBridgeManagerOptions{}); err == nil {
		t.Fatal("expected error for nil sink")
	}
	for _, bad := range []string{"", "../bad", "bad/id", "bad id"} {
		if _, err := NewSourceSignalPoller(fc, sink, ManagedSourcePlugin{PluginID: bad}, SourceSignalBridgeManagerOptions{}); err == nil {
			t.Fatalf("expected validation error for plugin_id %q", bad)
		}
	}
	if p, err := NewSourceSignalPoller(fc, sink, ManagedSourcePlugin{PluginID: testConfluenceSourcePluginID, OriginHost: "http://127.0.0.1:8090/wiki/"}, SourceSignalBridgeManagerOptions{}); err != nil || p.plugin.OriginHost != "127.0.0.1:8090" {
		t.Fatalf("loopback origin_host failed: p=%v err=%v", p, err)
	}

	for _, badHost := range []string{"", "https://user:pass@wiki.example.com", "ftp://wiki.example.com"} {
		if got := NormalizeOriginHost(badHost); got != "" {
			t.Fatalf("NormalizeOriginHost(%q) = %q, want empty", badHost, got)
		}
	}
	if d := resolvePollInterval(0, map[string]any{"poll_interval_seconds": 45}); d != 45*time.Second {
		t.Fatalf("resolvePollInterval = %v, want 45s", d)
	}

	m := testConfluenceManifest()
	if host := ResolveManifestOriginHost(&m, map[string]any{"base_url": "https://wiki.example.com/confluence"}); host != "wiki.example.com" {
		t.Fatalf("ResolveManifestOriginHost(cfg) = %q, want wiki.example.com", host)
	}
	if host := ResolveManifestOriginHost(&m, nil); host != "confluence.corp.example.com" {
		t.Fatalf("ResolveManifestOriginHost(manifest) = %q, want confluence.corp.example.com", host)
	}
}

func setupConfluenceLifecycleRuntime(t *testing.T, sink SourceSignalSink) (*Runtime, *http.ServeMux, string) {
	t.Helper()
	pluginsDir, binPath := setupTestPluginFixtureWithManifest(t, "confluence", testConfluenceSourcePluginID, testConfluenceManifest())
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
	rt, err := OpenRuntime(RuntimeOptions{AuthRoot: t.TempDir(), ProjectID: "proj-cf-life", Discover: &discOpts, Registry: reg, SecretBox: box, SourceSignalSink: sink})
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
	signalCh := make(chan SourceSignalV1, 4)
	rt, mux, binPath := setupConfluenceLifecycleRuntime(t, SourceSignalSinkFunc(func(_ context.Context, d SourceSignalDelivery) error {
		deliveredCount.Add(1)
		select {
		case signalCh <- d.Signal:
		default:
		}
		return nil
	}))

	rt.configureSourceManager(func(o *SourceSignalBridgeManagerOptions) {
		o.PollInterval = 15 * time.Millisecond
		o.MaxBackoff = 50 * time.Millisecond
		o.ClientFactory = func(_ *plugins.Registry, plugin ManagedSourcePlugin) (SourcePollClient, func(context.Context) error, error) {
			fc := &fakeConfluenceClient{
				results: []SourcePollResult{
					{
						Scope:     plugin.Scope,
						NextSince: "2026-12-27T13:00:00Z",
						Signals: []SourceSignalV1{
							{Schema: "signal.v1", Op: "observe", Item: "confluence:ARCH:page:7", Revision: "r1", Title: "ARCH/7: Spec", Text: "Hello"},
						},
					},
				},
			}
			return fc, func(context.Context) error {
				cleanupCount.Add(1)
				return nil
			}, nil
		}
	})

	if rt.SourceSignalManager().Poller(testConfluenceSourcePluginID) != nil {
		t.Fatal("Confluence source poller must not start before plugin is trusted, configured, secret-set, and enabled")
	}

	binSHA, err := plugins.ComputeFileSHA256(binPath)
	if err != nil {
		t.Fatalf("ComputeFileSHA256: %v", err)
	}
	if rec := doToolsJSONReq(t, mux, http.MethodPost, "/api/plugins/"+testConfluenceSourcePluginID+"/trust", map[string]any{"binary_sha256": binSHA}, nil); rec.Code != http.StatusOK {
		t.Fatalf("trust = %d: %s", rec.Code, rec.Body.String())
	}
	if rec := doToolsJSONReq(t, mux, http.MethodPut, "/api/plugins/"+testConfluenceSourcePluginID+"/secrets/api_token", map[string]any{"value": "test-pat-value"}, nil); rec.Code != http.StatusOK {
		t.Fatalf("secret = %d: %s", rec.Code, rec.Body.String())
	}
	if rec := doToolsJSONReq(t, mux, http.MethodPatch, "/api/plugins/"+testConfluenceSourcePluginID+"/config", map[string]any{"base_url": "https://confluence.corp.example.com/wiki", "space_keys": []string{"ARCH"}, "poll_enabled": true}, nil); rec.Code != http.StatusOK {
		t.Fatalf("config = %d: %s", rec.Code, rec.Body.String())
	}
	if rec := doToolsJSONReq(t, mux, http.MethodPost, "/api/plugins/"+testConfluenceSourcePluginID+"/enable", nil, nil); rec.Code != http.StatusOK {
		t.Fatalf("enable = %d: %s", rec.Code, rec.Body.String())
	}

	managed, ok := rt.SourceSignalManager().ManagedPlugin(testConfluenceSourcePluginID)
	if !ok || !managed.PollActive || managed.OriginHost != "confluence.corp.example.com" || rt.SourceSignalManager().Poller(testConfluenceSourcePluginID) == nil {
		t.Fatalf("Confluence source poller failed to auto-start: ok=%v managed=%+v", ok, managed)
	}
	select {
	case sig := <-signalCh:
		if sig.Item != "confluence:ARCH:page:7" {
			t.Fatalf("unexpected delivered signal: %+v", sig)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for auto-started Confluence source poller")
	}

	// Disabling polling via config patch stops the poller; re-enabling restarts it.
	if rec := doToolsJSONReq(t, mux, http.MethodPatch, "/api/plugins/"+testConfluenceSourcePluginID+"/config", map[string]any{"poll_enabled": false}, nil); rec.Code != http.StatusOK {
		t.Fatalf("config disable poll = %d: %s", rec.Code, rec.Body.String())
	}
	if rt.SourceSignalManager().Poller(testConfluenceSourcePluginID) != nil {
		t.Fatal("Confluence source poller must stop when poll_enabled becomes false")
	}
	if rec := doToolsJSONReq(t, mux, http.MethodPatch, "/api/plugins/"+testConfluenceSourcePluginID+"/config", map[string]any{"poll_enabled": true}, nil); rec.Code != http.StatusOK {
		t.Fatalf("config enable poll = %d: %s", rec.Code, rec.Body.String())
	}
	if rt.SourceSignalManager().Poller(testConfluenceSourcePluginID) == nil {
		t.Fatal("Confluence source poller must restart when poll_enabled becomes true")
	}

	// Disabling the plugin stops the poller and invokes cleanup.
	if rec := doToolsJSONReq(t, mux, http.MethodPost, "/api/plugins/"+testConfluenceSourcePluginID+"/disable", nil, nil); rec.Code != http.StatusOK {
		t.Fatalf("disable = %d: %s", rec.Code, rec.Body.String())
	}
	if rt.SourceSignalManager().Poller(testConfluenceSourcePluginID) != nil {
		t.Fatal("Confluence source poller must stop when plugin is disabled")
	}
	if cleanupCount.Load() < 2 {
		t.Fatalf("expected cleanup to be called on reconcile/disable, got %d", cleanupCount.Load())
	}
}

type fakeConfluenceRPCInvoker struct {
	gotMethod string
	gotParams SourcePollParams
}

func (f *fakeConfluenceRPCInvoker) Call(_ context.Context, method string, params, out any) error {
	f.gotMethod = method
	if p, ok := params.(SourcePollParams); ok {
		f.gotParams = p
	}
	if res, ok := out.(*SourcePollResult); ok {
		*res = SourcePollResult{Scope: "ARCH", NextSince: "2026-12-27T14:00:00Z"}
	}
	return nil
}

func TestNewRegistryConfluenceClientRPC(t *testing.T) {
	if _, err := NewRegistrySourcePollClient(nil).PollSignals(context.Background(), testConfluenceSourcePluginID, SourcePollParams{}); err == nil {
		t.Fatal("expected error for nil RPC invoker")
	}
	inv := &fakeConfluenceRPCInvoker{}
	res, err := NewRegistrySourcePollClient(inv).PollSignals(context.Background(), testConfluenceSourcePluginID, SourcePollParams{
		Config: map[string]any{"space_keys": []string{"ARCH"}, "include_comments": true},
	})
	if err != nil || inv.gotMethod != MethodSensorPoll || res.NextSince != "2026-12-27T14:00:00Z" ||
		inv.gotParams.Config["include_comments"] != true {
		t.Fatalf("unexpected RPC call result: method=%q params=%+v res=%+v err=%v", inv.gotMethod, inv.gotParams, res, err)
	}
}
