package plugindesk

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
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

const testGitHubSourcePluginID = "vrn-plugin-github"

type fakeGitHubClient struct {
	mu      sync.Mutex
	calls   []SourcePollParams
	results []SourcePollResult
	errs    []error
	idx     int
}

func (f *fakeGitHubClient) PollSignals(_ context.Context, _ string, params SourcePollParams) (SourcePollResult, error) {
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

func testGitHubManifest() pluginapi.Manifest {
	return pluginapi.Manifest{
		ManifestVersion: pluginapi.ManifestVersionV1,
		ID:              testGitHubSourcePluginID,
		Name:            "Vernier GitHub Issues Plugin",
		Version:         "1.0.0",
		Description:     "GitHub source signal lifecycle test manifest",
		Capabilities: []pluginapi.Capability{
			pluginapi.CapabilityToolsProvide,
			pluginapi.CapabilitySourceProvide,
			pluginapi.CapabilityCommentPublish,
			CapabilitySensorPoll,
		},
		Permissions: pluginapi.Permissions{
			Network: []string{"api.github.com"},
			Secrets: []string{"github_token"},
		},
		ConfigSchema: pluginapi.ConfigSchema{
			Fields: []pluginapi.ConfigField{
				{Name: "repository", Type: pluginapi.FieldTypeString, Required: true},
				{Name: "poll_enabled", Type: pluginapi.FieldTypeBool, Default: true},
				{Name: "poll_interval_seconds", Type: pluginapi.FieldTypeInt, Default: 60},
				{Name: "include_comments", Type: pluginapi.FieldTypeBool, Default: true},
				{Name: "poll_labels", Type: pluginapi.FieldTypeStringList},
				{Name: "github_token", Type: pluginapi.FieldTypeString, Required: true, Secret: true},
			},
		},
	}
}

func testGitHubPollResults(syntheticPAT string) []SourcePollResult {
	rev2 := SourceSignalV1{Schema: "signal.v1", Op: "observe", Item: "github:acme/vernier:issue:10", Revision: "rev-2", Replaces: "rev-1", Title: "Updated", Text: "Second revision"}
	return []SourcePollResult{
		{
			Scope: "acme/vernier", OriginHost: "api.github.com", NextSince: "2026-12-27T12:00:00Z",
			Signals: []SourceSignalV1{
				{Schema: "signal.v1", Op: "observe", Item: "github:acme/vernier:issue:10", Revision: "rev-1", Title: "Fix auth leak", Text: "Found token=" + syntheticPAT, Author: SourceSignalAuthor{Label: "alice", Kind: "human"}},
				{Schema: "signal.v1", Op: "delete_all", Item: "bad", Revision: "r1"},
				{Schema: "signal.v1", Op: "observe", Item: "github:acme/vernier:issue:10", Revision: "rev-1", Title: "Fix auth leak", Text: "dup"},
			},
		},
		{Scope: "acme/vernier", OriginHost: "api.github.com", NextSince: "2026-12-27T12:05:00Z", Signals: []SourceSignalV1{rev2}},
		{Scope: "acme/vernier", OriginHost: "api.github.com", NextSince: "2026-12-27T12:05:00Z", Signals: []SourceSignalV1{rev2}},
	}
}

func TestGitHubBridgePollSanitizeDedupAndRetry(t *testing.T) {
	defer goleak.VerifyNone(t)
	client := &fakeGitHubClient{results: testGitHubPollResults("ghp_" + strings.Repeat("Z9y8X7w6V5", 4))}

	var delivered []SourceSignalV1
	failOnce := true
	poller, err := NewSourceSignalPoller(client, SourceSignalSinkFunc(func(_ context.Context, d SourceSignalDelivery) error {
		if d.Scope != "acme/vernier" {
			t.Fatalf("unexpected scope %q", d.Scope)
		}
		if d.Signal.Revision == "rev-2" && failOnce {
			failOnce = false
			return errors.New("transient pg error")
		}
		delivered = append(delivered, d.Signal)
		return nil
	}), ManagedSourcePlugin{
		PluginID:   testGitHubSourcePluginID,
		Scope:      "acme/vernier",
		OriginHost: "api.github.com",
		Config:     map[string]any{"repository": "acme/vernier", "include_comments": true},
	}, SourceSignalBridgeManagerOptions{
		PollInterval: 20 * time.Millisecond,
		MaxDedup:     2,
		ExcludeIDs: func(context.Context, string) []string {
			return []string{"9001"}
		},
	})
	if err != nil {
		t.Fatalf("NewSourceSignalPoller: %v", err)
	}

	ctx := context.Background()
	n, err := poller.PollOnce(ctx)
	if err != nil || n != 1 || len(delivered) != 1 {
		t.Fatalf("poll 1: n=%d err=%v delivered=%d", n, err, len(delivered))
	}
	if strings.Contains(delivered[0].Text, "ghp_") {
		t.Fatalf("secret leaked in delivered GitHub signal: %q", delivered[0].Text)
	}
	if st := poller.Stats(); st.Since != "2026-12-27T12:00:00Z" || st.Duplicates != 1 || st.Delivered != 1 {
		t.Fatalf("unexpected stats after poll 1: %+v", st)
	}

	// Poll 2 fails sink delivery; since must remain at 12:00:00Z and rev-2 must not be marked seen.
	if _, err := poller.PollOnce(ctx); err == nil {
		t.Fatal("poll 2 expected sink error")
	}
	if st := poller.Stats(); st.Since != "2026-12-27T12:00:00Z" || st.Errors != 1 {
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

	// Verify PollSignals received exclude_ids and since cursor.
	if len(client.calls) != 3 || client.calls[1].Since != "2026-12-27T12:00:00Z" || len(client.calls[0].ExcludeIDs) != 1 || client.calls[0].ExcludeIDs[0] != "9001" {
		t.Fatalf("unexpected poll params: %+v", client.calls)
	}
}

func setupGitHubLifecycleRuntime(t *testing.T, sink SourceSignalSink) (*Runtime, *http.ServeMux, string) {
	t.Helper()
	pluginsDir, binPath := setupTestPluginFixtureWithManifest(t, "github", testGitHubSourcePluginID, testGitHubManifest())
	t.Setenv("VRN_PLUGINS_DIR", pluginsDir)
	t.Setenv("HOME", t.TempDir())
	rawKey := make([]byte, security.SecretKeySize)
	for i := range rawKey {
		rawKey[i] = byte(i + 31)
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
		SecretBox: box, ProjectID: "proj-gh-life", DefaultPoolMode: plugins.PoolModePooled, DisableSandbox: true,
	})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	rt, err := OpenRuntime(RuntimeOptions{AuthRoot: t.TempDir(), ProjectID: "proj-gh-life", Discover: &discOpts, Registry: reg, SecretBox: box, SourceSignalSink: sink})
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

func TestGitHubBridgeStartStopAndRuntimeLifecycle(t *testing.T) {
	defer goleak.VerifyNone(t)
	var deliveredCount atomic.Int32
	var cleanupCount atomic.Int32
	signalCh := make(chan SourceSignalV1, 4)
	rt, mux, binPath := setupGitHubLifecycleRuntime(t, SourceSignalSinkFunc(func(_ context.Context, d SourceSignalDelivery) error {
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
			fc := &fakeGitHubClient{
				results: []SourcePollResult{
					{
						Scope:     plugin.Scope,
						NextSince: "2026-12-27T13:00:00Z",
						Signals: []SourceSignalV1{
							{Schema: "signal.v1", Op: "observe", Item: "github:acme/app:issue:7", Revision: "r1", Title: "Issue 7", Text: "Hello"},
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

	if rt.SourceSignalManager().Poller(testGitHubSourcePluginID) != nil {
		t.Fatal("GitHub source poller must not start before plugin is trusted, configured, secret-set, and enabled")
	}

	binSHA, err := plugins.ComputeFileSHA256(binPath)
	if err != nil {
		t.Fatalf("ComputeFileSHA256: %v", err)
	}
	if rec := doToolsJSONReq(t, mux, http.MethodPost, "/api/plugins/"+testGitHubSourcePluginID+"/trust", map[string]any{"binary_sha256": binSHA}, nil); rec.Code != http.StatusOK {
		t.Fatalf("trust = %d: %s", rec.Code, rec.Body.String())
	}
	if rec := doToolsJSONReq(t, mux, http.MethodPut, "/api/plugins/"+testGitHubSourcePluginID+"/secrets/github_token", map[string]any{"value": "test-secret-value"}, nil); rec.Code != http.StatusOK {
		t.Fatalf("secret = %d: %s", rec.Code, rec.Body.String())
	}
	if rec := doToolsJSONReq(t, mux, http.MethodPatch, "/api/plugins/"+testGitHubSourcePluginID+"/config", map[string]any{"repository": "acme/app", "poll_enabled": true}, nil); rec.Code != http.StatusOK {
		t.Fatalf("config = %d: %s", rec.Code, rec.Body.String())
	}
	if rec := doToolsJSONReq(t, mux, http.MethodPost, "/api/plugins/"+testGitHubSourcePluginID+"/enable", nil, nil); rec.Code != http.StatusOK {
		t.Fatalf("enable = %d: %s", rec.Code, rec.Body.String())
	}

	managed, ok := rt.SourceSignalManager().ManagedPlugin(testGitHubSourcePluginID)
	if !ok || !managed.PollActive || managed.Scope != "acme/app" || rt.SourceSignalManager().Poller(testGitHubSourcePluginID) == nil {
		t.Fatalf("GitHub source poller failed to auto-start: ok=%v managed=%+v", ok, managed)
	}
	select {
	case sig := <-signalCh:
		if sig.Item != "github:acme/app:issue:7" {
			t.Fatalf("unexpected delivered signal: %+v", sig)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for auto-started GitHub source poller")
	}

	// Disabling the plugin stops the poller and invokes cleanup.
	if rec := doToolsJSONReq(t, mux, http.MethodPost, "/api/plugins/"+testGitHubSourcePluginID+"/disable", nil, nil); rec.Code != http.StatusOK {
		t.Fatalf("disable = %d: %s", rec.Code, rec.Body.String())
	}
	if rt.SourceSignalManager().Poller(testGitHubSourcePluginID) != nil {
		t.Fatal("GitHub source poller must stop when plugin is disabled")
	}
	if cleanupCount.Load() == 0 {
		t.Fatal("expected cleanup to be called on disable")
	}
}

type fakeGitHubRPCInvoker struct {
	gotMethod string
	gotParams SourcePollParams
}

func (f *fakeGitHubRPCInvoker) Call(_ context.Context, method string, params, out any) error {
	f.gotMethod = method
	if p, ok := params.(SourcePollParams); ok {
		f.gotParams = p
	}
	if res, ok := out.(*SourcePollResult); ok {
		*res = SourcePollResult{Scope: "acme/app", NextSince: "2026-12-27T14:00:00Z"}
	}
	return nil
}

func TestNewRegistryGitHubClientRPC(t *testing.T) {
	if _, err := NewRegistrySourcePollClient(nil).PollSignals(context.Background(), testGitHubSourcePluginID, SourcePollParams{}); err == nil {
		t.Fatal("expected error for nil RPC invoker")
	}
	inv := &fakeGitHubRPCInvoker{}
	res, err := NewRegistrySourcePollClient(inv).PollSignals(context.Background(), testGitHubSourcePluginID, SourcePollParams{
		Config: map[string]any{"repository": "acme/app", "include_comments": true},
	})
	if err != nil || inv.gotMethod != MethodSensorPoll || res.NextSince != "2026-12-27T14:00:00Z" {
		t.Fatalf("unexpected RPC call result: method=%q res=%+v err=%v", inv.gotMethod, res, err)
	}
}
