package plugindesk

import (
	"context"
	"encoding/json"
	"errors"
	"os"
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

type fakeSourcePollClient struct {
	mu      sync.Mutex
	calls   []SourcePollParams
	results []SourcePollResult
	errs    []error
	idx     int
}

func (f *fakeSourcePollClient) PollSignals(_ context.Context, _ string, params SourcePollParams) (SourcePollResult, error) {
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

func testSourceACLManifest() pluginapi.Manifest {
	return pluginapi.Manifest{
		ManifestVersion: pluginapi.ManifestVersionV1,
		ID:              "vrn-plugin-alpha-tools",
		Name:            "Alpha Tools and Sources Plugin",
		Version:         "1.0.0",
		Description:     "Vendor-agnostic test plugin for SourceSignalBridgeManager ToolsBridge ACL",
		Capabilities: []pluginapi.Capability{
			pluginapi.CapabilityToolsProvide,
			CapabilityToolsExec,
			pluginapi.CapabilitySourceProvide,
			CapabilitySourcesSearch,
		},
		Permissions: pluginapi.Permissions{Network: []string{"api.alpha.example.com"}},
	}
}

func testSourceACLToolSpecs() []pluginapi.PluginToolSpec {
	return []pluginapi.PluginToolSpec{
		{Name: "alpha.list_items", Description: "List items from Alpha", ReadOnly: true},
		{Name: "alpha.create_item", Description: "Create item in Alpha", ReadOnly: false},
	}
}

func TestSourceSignalBridgeManagerHelperProcess(t *testing.T) {
	if !slices.Contains(os.Args, "--vrn-source-manager-helper") {
		if err := testSourceACLManifest().Validate(); err != nil {
			t.Fatalf("testSourceACLManifest invalid: %v", err)
		}
		return
	}
	srv, err := pluginapi.NewServer(testSourceACLManifest(), pluginapi.ServerOptions{
		OnInitialize: func(context.Context, pluginapi.InitContext) error { return nil },
		OnHealth: func(context.Context) (pluginapi.HealthResult, error) {
			return pluginapi.HealthResult{Status: pluginapi.HealthStatusOK}, nil
		},
	})
	if err != nil {
		os.Exit(2)
	}
	srv.Handle(pluginapi.MethodToolsList, func(context.Context, json.RawMessage) (any, error) {
		return pluginapi.ToolsListResult{Tools: testSourceACLToolSpecs()}, nil
	})
	srv.Handle(pluginapi.MethodToolsCall, func(_ context.Context, raw json.RawMessage) (any, error) {
		var p pluginapi.ToolCallParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		syntheticSecret := "ghp_" + strings.Repeat("Q1w2E3r4T5", 4)
		return pluginapi.ToolCallResult{
			Content:    "Result for " + p.Name + " token=" + syntheticSecret,
			Structured: map[string]any{"caller_role": p.CallerRole, "approval": p.BoundApprovalDigest},
		}, nil
	})
	srv.Handle(pluginapi.MethodSourceList, func(context.Context, json.RawMessage) (any, error) {
		return pluginapi.SourceListResult{Items: []pluginapi.SourceItem{{URI: "alpha://ws/doc/1", Title: "Doc 1"}}}, nil
	})
	srv.Handle(pluginapi.MethodSourceFetch, func(_ context.Context, raw json.RawMessage) (any, error) {
		var p pluginapi.SourceFetchParams
		_ = json.Unmarshal(raw, &p)
		return pluginapi.SourceFetchResult{Item: pluginapi.SourceItem{URI: p.URI, Title: "Doc 1"}, Content: "Alpha document body"}, nil
	})
	if err := srv.Serve(context.Background(), os.Stdin, os.Stdout); err != nil {
		os.Exit(3)
	}
	os.Exit(0)
}

func writeTestPluginInDir(t *testing.T, pluginsRoot, dirName, binName string, manifest pluginapi.Manifest) string {
	t.Helper()
	dir := filepath.Join(pluginsRoot, dirName)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir plugin dir: %v", err)
	}
	raw, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		t.Fatalf("marshal manifest: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), raw, 0o644); err != nil {
		t.Fatalf("write manifest: %v", err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	data, err := os.ReadFile(exe)
	if err != nil {
		t.Fatalf("read test executable: %v", err)
	}
	binPath := filepath.Join(dir, binName)
	if err := os.WriteFile(binPath, data, 0o755); err != nil {
		t.Fatalf("write plugin binary: %v", err)
	}
	return binPath
}

func newTestSecretBox(t *testing.T) *plugins.SecretBox {
	t.Helper()
	rawKey := make([]byte, security.SecretKeySize)
	for i := range rawKey {
		rawKey[i] = byte(i + 17)
	}
	cipher, err := security.NewSecretCipher(security.SecretKey{ID: "k1", Key: rawKey})
	if err != nil {
		t.Fatalf("NewSecretCipher: %v", err)
	}
	box, err := plugins.NewSecretBox(cipher)
	if err != nil {
		t.Fatalf("NewSecretBox: %v", err)
	}
	return box
}

func TestSourceSignalBridgeManagerPollerSanitizeDedupBackoffAndRetry(t *testing.T) {
	defer goleak.VerifyNone(t)

	syntheticToken := "ghp_" + strings.Repeat("Z9y8X7w6V5", 4)
	rev2 := SourceSignalV1{Schema: "signal.v1", Op: "observe", Item: "tracker:team/core:item:10", Revision: "rev-2", Replaces: "rev-1", Title: "Updated", Text: "Second revision"}
	client := &fakeSourcePollClient{
		results: []SourcePollResult{
			{
				Scope: "team/core", NextCursor: "cur-1", NextSince: "2026-12-27T10:00:00Z",
				Signals: []SourceSignalV1{
					{Schema: "signal.v1", Op: "observe", Item: "tracker:team/core:item:10", Revision: "rev-1", Title: "Auth alert", Text: "Leaked=" + syntheticToken, Author: SourceSignalAuthor{Label: "alice", Kind: "human"}},
					{Schema: "signal.v1", Op: "delete_all", Item: "bad", Revision: "r1"},
					{Schema: "signal.v1", Op: "observe", Item: "tracker:team/core:item:10", Revision: "rev-1", Title: "Auth alert", Text: "dup"},
				},
			},
			{Scope: "team/core", NextCursor: "cur-2", NextSince: "2026-12-27T10:05:00Z", Signals: []SourceSignalV1{rev2}},
			{Scope: "team/core", NextCursor: "cur-2", NextSince: "2026-12-27T10:05:00Z", Signals: []SourceSignalV1{rev2}},
		},
	}

	var delivered []SourceSignalDelivery
	failOnce := true
	poller, err := NewSourceSignalPoller(client, SourceSignalSinkFunc(func(_ context.Context, d SourceSignalDelivery) error {
		if d.Signal.Revision == "rev-2" && failOnce {
			failOnce = false
			return errors.New("transient store error token=" + syntheticToken)
		}
		delivered = append(delivered, d)
		return nil
	}), ManagedSourcePlugin{
		PluginID: "vrn-plugin-alpha-tracker", Scope: "team/core", OriginHost: "tracker.example.com",
	}, SourceSignalBridgeManagerOptions{
		PollInterval: 15 * time.Millisecond, MaxBackoff: 60 * time.Millisecond, MaxDedup: 2,
		ExcludeIDs: func(context.Context, string) []string { return []string{"ex-1"} },
	})
	if err != nil {
		t.Fatalf("NewSourceSignalPoller: %v", err)
	}

	ctx := context.Background()
	n, err := poller.PollOnce(ctx)
	if err != nil || n != 1 || len(delivered) != 1 {
		t.Fatalf("poll 1 = (%d, %v), delivered=%d", n, err, len(delivered))
	}
	if strings.Contains(delivered[0].Signal.Text, "ghp_") {
		t.Fatalf("secret leaked in delivered signal: %q", delivered[0].Signal.Text)
	}
	if st := poller.Stats(); st.Cursor != "cur-1" || st.Since != "2026-12-27T10:00:00Z" || st.Duplicates != 1 || st.Delivered != 1 {
		t.Fatalf("unexpected stats after poll 1: %+v", st)
	}

	// Poll 2 fails sink delivery; cursor must NOT advance and error text must be sanitized.
	if _, err := poller.PollOnce(ctx); err == nil {
		t.Fatal("poll 2 expected sink error")
	}
	if st := poller.Stats(); st.Cursor != "cur-1" || st.Errors != 1 || strings.Contains(st.LastError, "ghp_") {
		t.Fatalf("unexpected stats after failed poll 2: %+v", st)
	}

	// Poll 3 retries rev-2 and advances cursor.
	n, err = poller.PollOnce(ctx)
	if err != nil || n != 1 || len(delivered) != 2 {
		t.Fatalf("poll 3 = (%d, %v), delivered=%d", n, err, len(delivered))
	}
	if st := poller.Stats(); st.Cursor != "cur-2" || st.LastError != "" || st.Delivered != 2 {
		t.Fatalf("unexpected stats after poll 3: %+v", st)
	}
	if len(client.calls) != 3 || client.calls[1].Cursor != "cur-1" || len(client.calls[0].ExcludeIDs) != 1 {
		t.Fatalf("unexpected poll params: %+v", client.calls)
	}

	// Backoff + context cancellation check with nil/RPC client validation.
	if _, err := NewRegistrySourcePollClient(nil).PollSignals(ctx, "p1", SourcePollParams{}); err == nil {
		t.Fatal("expected error for nil RPC invoker")
	}
	backoffClient := &fakeSourcePollClient{errs: []error{errors.New("err-1"), errors.New("err-2")}}
	bp, err := NewSourceSignalPoller(backoffClient, SourceSignalSinkFunc(func(context.Context, SourceSignalDelivery) error { return nil }),
		ManagedSourcePlugin{PluginID: "vrn-plugin-backoff"}, SourceSignalBridgeManagerOptions{PollInterval: 10 * time.Millisecond, MaxBackoff: 30 * time.Millisecond})
	if err != nil {
		t.Fatalf("NewSourceSignalPoller(backoff): %v", err)
	}
	bp.Start(ctx)
	deadline := time.Now().Add(2 * time.Second)
	for bp.Stats().Errors < 2 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if err := bp.Stop(ctx); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if bp.Stats().Errors < 2 {
		t.Fatalf("expected >=2 backoff poll errors, got %+v", bp.Stats())
	}
}

type multiPluginFixture struct {
	reg        *plugins.Registry
	alphaID    string
	betaID     string
	discovered map[string]plugins.DiscoveredPlugin
	configs    map[string]map[string]any
}

func setupMultiPluginTestFixture(t *testing.T) multiPluginFixture {
	t.Helper()
	pluginsDir := t.TempDir()
	alphaManifest := pluginapi.Manifest{
		ManifestVersion: pluginapi.ManifestVersionV1, ID: "vrn-plugin-alpha-tracker", Name: "Alpha Tracker", Version: "1.0.0",
		Capabilities: []pluginapi.Capability{CapabilitySensorPoll, pluginapi.CapabilitySourceProvide},
		Permissions:  pluginapi.Permissions{Network: []string{"tracker.example.com"}, Secrets: []string{"api_token"}},
		ConfigSchema: pluginapi.ConfigSchema{Fields: []pluginapi.ConfigField{
			{Name: "scope", Type: pluginapi.FieldTypeString},
			{Name: "base_url", Type: pluginapi.FieldTypeURL},
			{Name: "poll_enabled", Type: pluginapi.FieldTypeBool, Default: true},
			{Name: "api_token", Type: pluginapi.FieldTypeString, Required: true, Secret: true},
		}},
	}
	betaManifest := pluginapi.Manifest{
		ManifestVersion: pluginapi.ManifestVersionV1, ID: "vrn-plugin-beta-wiki", Name: "Beta Wiki", Version: "1.0.0",
		Capabilities: []pluginapi.Capability{CapabilitySensorPoll, CapabilitySourcesSearch},
		Permissions:  pluginapi.Permissions{Network: []string{"wiki.example.com"}},
		ConfigSchema: pluginapi.ConfigSchema{Fields: []pluginapi.ConfigField{
			{Name: "space", Type: pluginapi.FieldTypeString},
		}},
	}
	docManifest := pluginapi.Manifest{
		ManifestVersion: pluginapi.ManifestVersionV1, ID: "vrn-plugin-doc-only", Name: "Doc Only", Version: "1.0.0",
		Capabilities: []pluginapi.Capability{pluginapi.CapabilityDocumentExtract},
	}

	alphaBin := writeTestPluginInDir(t, pluginsDir, "alpha", alphaManifest.ID, alphaManifest)
	betaBin := writeTestPluginInDir(t, pluginsDir, "beta", betaManifest.ID, betaManifest)
	docBin := writeTestPluginInDir(t, pluginsDir, "doc", docManifest.ID, docManifest)

	discOpts := plugins.DiscoverOptions{PluginsDir: pluginsDir, DisableSystemDir: true, DisableUserDir: true}
	reg, err := plugins.NewRegistry(plugins.RegistryOptions{
		Discover: discOpts, PinStore: plugins.NewPinStore(filepath.Join(t.TempDir(), "pins.json")),
		SecretBox: newTestSecretBox(t), ProjectID: "proj-multi", DisableSandbox: true,
	})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	t.Cleanup(func() { _ = reg.Shutdown(context.Background()) })

	for _, item := range []struct{ id, bin string }{{alphaManifest.ID, alphaBin}, {betaManifest.ID, betaBin}, {docManifest.ID, docBin}} {
		sha, err := plugins.ComputeFileSHA256(item.bin)
		if err != nil {
			t.Fatalf("ComputeFileSHA256(%s): %v", item.id, err)
		}
		if err := reg.Trust(item.id, plugins.TrustPin{PluginID: item.id, Version: "1.0.0", BinarySHA256: sha}); err != nil {
			t.Fatalf("Trust(%s): %v", item.id, err)
		}
		if err := reg.Enable(item.id); err != nil {
			t.Fatalf("Enable(%s): %v", item.id, err)
		}
	}

	return multiPluginFixture{
		reg: reg, alphaID: alphaManifest.ID, betaID: betaManifest.ID,
		discovered: map[string]plugins.DiscoveredPlugin{
			alphaManifest.ID: {ID: alphaManifest.ID, Manifest: &alphaManifest, BinaryPath: alphaBin, Executable: true},
			betaManifest.ID:  {ID: betaManifest.ID, Manifest: &betaManifest, BinaryPath: betaBin, Executable: true},
			docManifest.ID:   {ID: docManifest.ID, Manifest: &docManifest, BinaryPath: docBin, Executable: true},
		},
		configs: map[string]map[string]any{
			alphaManifest.ID: {"scope": "org/alpha", "base_url": "https://custom-tracker.example.org/v1", "poll_enabled": true},
			betaManifest.ID:  {"space": "ENG"},
		},
	}
}

func TestSourceSignalBridgeManagerMultiPluginDiscoveryAndReconcile(t *testing.T) {
	t.Cleanup(func() { goleak.VerifyNone(t) })
	fx := setupMultiPluginTestFixture(t)

	var mu sync.Mutex
	deliveredByPlugin := map[string]int{}
	signalCh := make(chan SourceSignalDelivery, 16)
	var cleanups atomic.Int32

	mgr, err := NewSourceSignalBridgeManager(SourceSignalBridgeManagerOptions{
		Registry:     fx.reg,
		PollInterval: 15 * time.Millisecond,
		MaxBackoff:   40 * time.Millisecond,
		Discovered:   func(id string) (plugins.DiscoveredPlugin, bool) { d, ok := fx.discovered[id]; return d, ok },
		ConfigFor:    func(id string) map[string]any { return fx.configs[id] },
		Sink: SourceSignalSinkFunc(func(_ context.Context, d SourceSignalDelivery) error {
			mu.Lock()
			deliveredByPlugin[d.PluginID]++
			mu.Unlock()
			select {
			case signalCh <- d:
			default:
			}
			return nil
		}),
		ClientFactory: func(_ *plugins.Registry, plugin ManagedSourcePlugin) (SourcePollClient, func(context.Context) error, error) {
			fc := &fakeSourcePollClient{
				results: []SourcePollResult{{
					Scope: plugin.Scope, NextCursor: "c1",
					Signals: []SourceSignalV1{{Schema: "signal.v1", Op: "observe", Item: plugin.PluginID + ":item:1", Revision: "r1", Title: "Title", Text: "Body", Author: SourceSignalAuthor{Label: "bot", Kind: "human"}}},
				}},
			}
			return fc, func(context.Context) error { cleanups.Add(1); return nil }, nil
		},
	})
	if err != nil {
		t.Fatalf("NewSourceSignalBridgeManager: %v", err)
	}

	ctx := context.Background()
	if err := mgr.ReconcileAll(ctx); err != nil {
		t.Fatalf("ReconcileAll(1): %v", err)
	}
	managed := mgr.ManagedPlugins()
	if len(managed) != 2 || managed[0].PluginID != fx.alphaID || managed[1].PluginID != fx.betaID {
		t.Fatalf("unexpected managed plugins: %+v", managed)
	}
	if mgr.Poller(fx.alphaID) != nil || mgr.Poller(fx.betaID) == nil {
		t.Fatalf("expected beta active and alpha waiting for secret: alpha=%v beta=%v", mgr.Poller(fx.alphaID), mgr.Poller(fx.betaID))
	}
	if managed[0].OriginHost != "custom-tracker.example.org" || managed[1].OriginHost != "wiki.example.com" {
		t.Fatalf("unexpected origin hosts: alpha=%q beta=%q", managed[0].OriginHost, managed[1].OriginHost)
	}

	if err := fx.reg.SetSecret("proj-multi", fx.alphaID, "api_token", "secret-val"); err != nil {
		t.Fatalf("SetSecret: %v", err)
	}
	if err := mgr.ReconcilePlugin(ctx, fx.alphaID); err != nil {
		t.Fatalf("ReconcilePlugin(alpha): %v", err)
	}
	if mgr.Poller(fx.alphaID) == nil {
		t.Fatal("expected alpha poller to start after setting required secret")
	}

	for deadline := time.After(2 * time.Second); ; {
		mu.Lock()
		done := deliveredByPlugin[fx.alphaID] >= 1 && deliveredByPlugin[fx.betaID] >= 1
		mu.Unlock()
		if done {
			break
		}
		select {
		case <-signalCh:
		case <-deadline:
			t.Fatalf("timed out waiting for multi-plugin poll deliveries: %+v", deliveredByPlugin)
		}
	}

	if err := fx.reg.Disable(fx.betaID); err != nil {
		t.Fatalf("Disable(beta): %v", err)
	}
	if err := mgr.ReconcilePlugin(ctx, fx.betaID); err != nil {
		t.Fatalf("ReconcilePlugin(beta): %v", err)
	}
	if mgr.Poller(fx.betaID) != nil || cleanups.Load() < 1 || mgr.Poller(fx.alphaID) == nil {
		t.Fatalf("expected beta stopped/cleaned and alpha still active: cleanups=%d", cleanups.Load())
	}
	if _, ok := mgr.ManagedPlugin(fx.betaID); ok {
		t.Fatal("disabled beta must be removed from managed plugins")
	}
	if err := mgr.Close(ctx); err != nil || cleanups.Load() < 2 {
		t.Fatalf("Close = %v, cleanups = %d", err, cleanups.Load())
	}
	if err := mgr.ReconcileAll(ctx); !errors.Is(err, ErrSourceManagerClosed) {
		t.Fatalf("ReconcileAll after Close = %v, want ErrSourceManagerClosed", err)
	}
}

func TestSourceSignalBridgeManagerToolsBridgeACL(t *testing.T) {
	t.Cleanup(func() { goleak.VerifyNone(t) })

	pluginsDir := t.TempDir()
	toolsManifest := testSourceACLManifest()
	sensorOnlyManifest := pluginapi.Manifest{
		ManifestVersion: pluginapi.ManifestVersionV1, ID: "vrn-plugin-sensor-only", Name: "Sensor Only", Version: "1.0.0",
		Capabilities: []pluginapi.Capability{CapabilitySensorPoll},
	}
	toolsBin := writeTestPluginInDir(t, pluginsDir, "alpha-tools", "vrn-plugin-alpha-tools", toolsManifest)
	sensorBin := writeTestPluginInDir(t, pluginsDir, "sensor-only", "vrn-plugin-sensor-only", sensorOnlyManifest)

	discOpts := plugins.DiscoverOptions{PluginsDir: pluginsDir, DisableSystemDir: true, DisableUserDir: true}
	reg, err := plugins.NewRegistry(plugins.RegistryOptions{
		Discover: discOpts, PinStore: plugins.NewPinStore(filepath.Join(t.TempDir(), "pins.json")),
		ProjectID: "proj-acl", DefaultPoolMode: plugins.PoolModePooled, IdleTTL: 2 * time.Second, ShutdownGrace: 300 * time.Millisecond, DisableSandbox: true,
		ExtraArgsForPlugin: func(plugins.DiscoveredPlugin) []string {
			return []string{"-test.run=^TestSourceSignalBridgeManagerHelperProcess$", "--", "--vrn-source-manager-helper"}
		},
	})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	t.Cleanup(func() { _ = reg.Shutdown(context.Background()) })

	toolsBinSHA, _ := plugins.ComputeFileSHA256(toolsBin)
	schemaSHA, _ := pluginapi.CanonicalToolSpecsSHA256(testSourceACLToolSpecs())
	if err := reg.Trust(toolsManifest.ID, plugins.TrustPin{PluginID: toolsManifest.ID, Version: "1.0.0", BinarySHA256: toolsBinSHA, ToolSchemaSHA256: schemaSHA}); err != nil {
		t.Fatalf("Trust(tools): %v", err)
	}
	if err := reg.Enable(toolsManifest.ID); err != nil {
		t.Fatalf("Enable(tools): %v", err)
	}
	sensorSHA, _ := plugins.ComputeFileSHA256(sensorBin)
	if err := reg.Trust(sensorOnlyManifest.ID, plugins.TrustPin{PluginID: sensorOnlyManifest.ID, Version: "1.0.0", BinarySHA256: sensorSHA}); err != nil {
		t.Fatalf("Trust(sensor): %v", err)
	}
	if err := reg.Enable(sensorOnlyManifest.ID); err != nil {
		t.Fatalf("Enable(sensor): %v", err)
	}

	mgr, err := NewSourceSignalBridgeManager(SourceSignalBridgeManagerOptions{
		Registry: reg,
		Discovered: func(id string) (plugins.DiscoveredPlugin, bool) {
			if id == toolsManifest.ID {
				return plugins.DiscoveredPlugin{ID: id, Manifest: &toolsManifest, BinaryPath: toolsBin, Executable: true}, true
			}
			return plugins.DiscoveredPlugin{ID: id, Manifest: &sensorOnlyManifest, BinaryPath: sensorBin, Executable: true}, true
		},
	})
	if err != nil {
		t.Fatalf("NewSourceSignalBridgeManager: %v", err)
	}
	t.Cleanup(func() { _ = mgr.Close(context.Background()) })

	ctx := context.Background()
	if err := mgr.ReconcileAll(ctx); err != nil {
		t.Fatalf("ReconcileAll: %v", err)
	}

	// Sensor-only plugin is denied tools/sources actions fail-closed.
	if err := mgr.CheckToolsACL(sensorOnlyManifest.ID, "tools.exec", plugins.CallerRoleAgent); !errors.Is(err, ErrSourceToolsACLDenied) {
		t.Fatalf("sensor-only tools.exec = %v, want ErrSourceToolsACLDenied", err)
	}
	if err := mgr.CheckToolsACL(toolsManifest.ID, "tools.exec", "superuser"); !errors.Is(err, ErrSourceToolsACLDenied) {
		t.Fatalf("unknown role = %v, want ErrSourceToolsACLDenied", err)
	}
	if err := mgr.CheckToolsACL(toolsManifest.ID, "sources.search", plugins.CallerRoleAgent); err != nil {
		t.Fatalf("sources.search ACL failed: %v", err)
	}

	// End-to-end ToolsBridge calls through SourceSignalBridgeManager with 2D IFC + write approval gate.
	specs, gotSHA, err := mgr.ListTools(ctx, toolsManifest.ID)
	if err != nil || len(specs) != 2 || gotSHA != schemaSHA {
		t.Fatalf("ListTools = (%d, %q, %v)", len(specs), gotSHA, err)
	}
	readOut, err := mgr.CallTool(ctx, toolsManifest.ID, pluginapi.ToolCallParams{Name: "alpha.list_items", CallerRole: plugins.CallerRoleAgent})
	if err != nil || readOut.Integrity != plugins.IntegrityUntrustedExternal || readOut.PromptSurface != plugins.PromptSurfaceDynamicTailOnly || strings.Contains(readOut.Content, "ghp_") {
		t.Fatalf("CallTool(read) = (%+v, %v)", readOut, err)
	}
	if _, err := mgr.CallTool(ctx, toolsManifest.ID, pluginapi.ToolCallParams{Name: "alpha.create_item", CallerRole: plugins.CallerRoleAgent}); !errors.Is(err, plugins.ErrWriteToolApprovalRequired) {
		t.Fatalf("CallTool(write without digest) = %v, want ErrWriteToolApprovalRequired", err)
	}
	writeOut, err := mgr.CallTool(ctx, toolsManifest.ID, pluginapi.ToolCallParams{Name: "alpha.create_item", CallerRole: plugins.CallerRoleAgent, BoundApprovalDigest: strings.Repeat("a", 64)})
	if err != nil || writeOut.Structured["approval"] != strings.Repeat("a", 64) {
		t.Fatalf("CallTool(write with digest) = (%+v, %v)", writeOut, err)
	}
	listOut, err := mgr.ListSources(ctx, toolsManifest.ID, pluginapi.SourceListParams{Limit: 10})
	if err != nil || len(listOut.Items) != 1 {
		t.Fatalf("ListSources = (%+v, %v)", listOut, err)
	}
	fetchOut, err := mgr.FetchSource(ctx, toolsManifest.ID, pluginapi.SourceFetchParams{URI: "alpha://ws/doc/1"})
	if err != nil || fetchOut.Content != "Alpha document body" {
		t.Fatalf("FetchSource = (%+v, %v)", fetchOut, err)
	}
}

func TestSourceSignalBridgeManagerOriginHostResolution(t *testing.T) {
	m := &pluginapi.Manifest{
		Permissions: pluginapi.Permissions{Network: []string{"net.example.com"}},
		ConfigSchema: pluginapi.ConfigSchema{Fields: []pluginapi.ConfigField{
			{Name: "base_url", Type: pluginapi.FieldTypeURL, Default: "https://default.example.com/api"},
		}},
	}
	if got := ResolveManifestOriginHost(m, map[string]any{"base_url": "https://Custom.Example.Org:8443/v2"}); got != "custom.example.org:8443" {
		t.Fatalf("config base_url = %q, want custom.example.org:8443", got)
	}
	if got := ResolveManifestOriginHost(m, nil); got != "default.example.com" {
		t.Fatalf("manifest default = %q, want default.example.com", got)
	}
	mNoDef := &pluginapi.Manifest{Permissions: pluginapi.Permissions{Network: []string{"net.example.com"}}}
	if got := ResolveManifestOriginHost(mNoDef, nil); got != "net.example.com" {
		t.Fatalf("manifest network = %q, want net.example.com", got)
	}
	for _, bad := range []string{"", "ftp://bad.example.com", "https://user:pass@evil.example.com", "bad host/path"} {
		if got := NormalizeOriginHost(bad); got != "" {
			t.Fatalf("NormalizeOriginHost(%q) = %q, want empty", bad, got)
		}
	}
}
