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

type fakeGitHubClient struct {
	mu      sync.Mutex
	calls   []GitHubPollIssuesParams
	results []GitHubPollIssuesResult
	errs    []error
	idx     int
}

func (f *fakeGitHubClient) PollIssues(_ context.Context, _ string, params GitHubPollIssuesParams) (GitHubPollIssuesResult, error) {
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
		return GitHubPollIssuesResult{}, err
	}
	if i < len(f.results) {
		return f.results[i], nil
	}
	return GitHubPollIssuesResult{}, nil
}

func testGitHubManifest() pluginapi.Manifest {
	return pluginapi.Manifest{
		ManifestVersion: pluginapi.ManifestVersionV1,
		ID:              DefaultGitHubPluginID,
		Name:            "Vernier GitHub Issues Plugin",
		Version:         "1.0.0",
		Description:     "GitHub bridge lifecycle test manifest",
		Capabilities: []pluginapi.Capability{
			pluginapi.CapabilityToolsProvide,
			pluginapi.CapabilitySourceProvide,
			pluginapi.CapabilityCommentPublish,
			CapabilitySignalGitHub,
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

func testGitHubPollResults(syntheticPAT string) []GitHubPollIssuesResult {
	rev2 := GitHubSignalV1{Schema: "signal.v1", Op: "observe", Item: "github:acme/vernier:issue:10", Revision: "rev-2", Replaces: "rev-1", Title: "Updated", Text: "Second revision"}
	return []GitHubPollIssuesResult{
		{
			Repository: "acme/vernier", NextSince: "2026-12-27T12:00:00Z",
			Signals: []GitHubSignalV1{
				{Schema: "signal.v1", Op: "observe", Item: "github:acme/vernier:issue:10", Revision: "rev-1", Title: "Fix auth leak", Text: "Found token=" + syntheticPAT, Author: GitHubSignalAuthor{Label: "alice", Kind: "human"}},
				{Schema: "signal.v1", Op: "delete_all", Item: "bad", Revision: "r1"},
				{Schema: "signal.v1", Op: "observe", Item: "github:acme/vernier:issue:10", Revision: "rev-1", Title: "Fix auth leak", Text: "dup"},
			},
		},
		{Repository: "acme/vernier", NextSince: "2026-12-27T12:05:00Z", Signals: []GitHubSignalV1{rev2}},
		{Repository: "acme/vernier", NextSince: "2026-12-27T12:05:00Z", Signals: []GitHubSignalV1{rev2}},
	}
}

func TestGitHubBridgePollSanitizeDedupAndRetry(t *testing.T) {
	defer goleak.VerifyNone(t)
	client := &fakeGitHubClient{results: testGitHubPollResults("ghp_" + strings.Repeat("Z9y8X7w6V5", 4))}

	var delivered []GitHubSignalV1
	failOnce := true
	bridge, err := NewGitHubBridge(client, GitHubSignalSinkFunc(func(_ context.Context, repo string, sig GitHubSignalV1) error {
		if repo != "acme/vernier" {
			t.Fatalf("unexpected repo %q", repo)
		}
		if sig.Revision == "rev-2" && failOnce {
			failOnce = false
			return errors.New("transient pg error")
		}
		delivered = append(delivered, sig)
		return nil
	}), GitHubBridgeConfig{
		Repository:      "acme/vernier",
		Labels:          []string{"bug", "triage"},
		IncludeComments: true,
		PollInterval:    20 * time.Millisecond,
		MaxDedup:        2,
		PublishedCommentIDs: func(context.Context) []string {
			return []string{"9001"}
		},
	})
	if err != nil {
		t.Fatalf("NewGitHubBridge: %v", err)
	}

	ctx := context.Background()
	n, err := bridge.PollOnce(ctx)
	if err != nil || n != 1 || len(delivered) != 1 {
		t.Fatalf("poll 1: n=%d err=%v delivered=%d", n, err, len(delivered))
	}
	if strings.Contains(delivered[0].Text, "ghp_") {
		t.Fatalf("secret leaked in delivered GitHub signal: %q", delivered[0].Text)
	}
	if st := bridge.Stats(); st.Since != "2026-12-27T12:00:00Z" || st.Duplicates != 1 || st.Delivered != 1 {
		t.Fatalf("unexpected stats after poll 1: %+v", st)
	}

	// Poll 2 fails sink delivery; since must remain at 12:00:00Z and rev-2 must not be marked seen.
	if _, err := bridge.PollOnce(ctx); err == nil {
		t.Fatal("poll 2 expected sink error")
	}
	if st := bridge.Stats(); st.Since != "2026-12-27T12:00:00Z" || st.Errors != 1 {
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

	// Verify PollIssues received published_comment_ids and since cursor.
	if len(client.calls) != 3 || client.calls[1].Since != "2026-12-27T12:00:00Z" || len(client.calls[0].PublishedCommentIDs) != 1 || client.calls[0].PublishedCommentIDs[0] != "9001" {
		t.Fatalf("unexpected poll params: %+v", client.calls)
	}
}

func setupGitHubLifecycleRuntime(t *testing.T, sink GitHubSignalSink) (*Runtime, *http.ServeMux, string) {
	t.Helper()
	pluginsDir, binPath := setupTestPluginFixtureWithManifest(t, "github", DefaultGitHubPluginID, testGitHubManifest())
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
	rt, err := OpenRuntime(RuntimeOptions{AuthRoot: t.TempDir(), ProjectID: "proj-gh-life", Discover: &discOpts, Registry: reg, SecretBox: box, GitHubSink: sink})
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
	signalCh := make(chan GitHubSignalV1, 4)
	rt, mux, binPath := setupGitHubLifecycleRuntime(t, GitHubSignalSinkFunc(func(_ context.Context, _ string, sig GitHubSignalV1) error {
		deliveredCount.Add(1)
		select {
		case signalCh <- sig:
		default:
		}
		return nil
	}))

	rt.SetGitHubPollTiming(15*time.Millisecond, 50*time.Millisecond)
	rt.SetGitHubClientFactory(func(_ *plugins.Registry, cfg GitHubBridgeConfig) (GitHubPluginClient, func(context.Context) error, error) {
		fc := &fakeGitHubClient{
			results: []GitHubPollIssuesResult{
				{
					Repository: cfg.Repository,
					NextSince:  "2026-12-27T13:00:00Z",
					Signals: []GitHubSignalV1{
						{Schema: "signal.v1", Op: "observe", Item: "github:acme/app:issue:7", Revision: "r1", Title: "Issue 7", Text: "Hello"},
					},
				},
			},
		}
		return fc, func(context.Context) error {
			cleanupCount.Add(1)
			return nil
		}, nil
	})

	if rt.GitHubBridge() != nil {
		t.Fatal("GitHubBridge must not start before plugin is trusted, configured, secret-set, and enabled")
	}

	binSHA, err := plugins.ComputeFileSHA256(binPath)
	if err != nil {
		t.Fatalf("ComputeFileSHA256: %v", err)
	}
	if rec := doToolsJSONReq(t, mux, http.MethodPost, "/api/plugins/"+DefaultGitHubPluginID+"/trust", map[string]any{"binary_sha256": binSHA}, nil); rec.Code != http.StatusOK {
		t.Fatalf("trust = %d: %s", rec.Code, rec.Body.String())
	}
	if rec := doToolsJSONReq(t, mux, http.MethodPut, "/api/plugins/"+DefaultGitHubPluginID+"/secrets/github_token", map[string]any{"value": "test-secret-value"}, nil); rec.Code != http.StatusOK {
		t.Fatalf("secret = %d: %s", rec.Code, rec.Body.String())
	}
	if rec := doToolsJSONReq(t, mux, http.MethodPatch, "/api/plugins/"+DefaultGitHubPluginID+"/config", map[string]any{"repository": "acme/app", "poll_enabled": true}, nil); rec.Code != http.StatusOK {
		t.Fatalf("config = %d: %s", rec.Code, rec.Body.String())
	}
	if rec := doToolsJSONReq(t, mux, http.MethodPost, "/api/plugins/"+DefaultGitHubPluginID+"/enable", nil, nil); rec.Code != http.StatusOK {
		t.Fatalf("enable = %d: %s", rec.Code, rec.Body.String())
	}

	if rt.GitHubBridge() == nil || rt.GitHubBridge().Repository() != "acme/app" {
		t.Fatalf("GitHubBridge failed to auto-start: %v", rt.GitHubBridge())
	}
	select {
	case sig := <-signalCh:
		if sig.Item != "github:acme/app:issue:7" {
			t.Fatalf("unexpected delivered signal: %+v", sig)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for auto-started GitHubBridge poll")
	}

	// Disabling the plugin stops the bridge and invokes cleanup.
	if rec := doToolsJSONReq(t, mux, http.MethodPost, "/api/plugins/"+DefaultGitHubPluginID+"/disable", nil, nil); rec.Code != http.StatusOK {
		t.Fatalf("disable = %d: %s", rec.Code, rec.Body.String())
	}
	if rt.GitHubBridge() != nil {
		t.Fatal("GitHubBridge must stop when plugin is disabled")
	}
	if cleanupCount.Load() == 0 {
		t.Fatal("expected cleanup to be called on disable")
	}
}

type fakeGitHubRPCInvoker struct {
	gotMethod string
	gotParams GitHubPollIssuesParams
}

func (f *fakeGitHubRPCInvoker) Call(_ context.Context, method string, params, out any) error {
	f.gotMethod = method
	if p, ok := params.(GitHubPollIssuesParams); ok {
		f.gotParams = p
	}
	if res, ok := out.(*GitHubPollIssuesResult); ok {
		*res = GitHubPollIssuesResult{Repository: "acme/app", NextSince: "2026-12-27T14:00:00Z"}
	}
	return nil
}

func TestNewRegistryGitHubClientRPC(t *testing.T) {
	if _, err := NewRegistryGitHubClient(nil).PollIssues(context.Background(), DefaultGitHubPluginID, GitHubPollIssuesParams{}); err == nil {
		t.Fatal("expected error for nil RPC invoker")
	}
	inv := &fakeGitHubRPCInvoker{}
	res, err := NewRegistryGitHubClient(inv).PollIssues(context.Background(), DefaultGitHubPluginID, GitHubPollIssuesParams{
		Repository:      "acme/app",
		IncludeComments: true,
	})
	if err != nil || inv.gotMethod != githubMethodPollIssues || res.NextSince != "2026-12-27T14:00:00Z" {
		t.Fatalf("unexpected RPC call result: method=%q res=%+v err=%v", inv.gotMethod, res, err)
	}
}
