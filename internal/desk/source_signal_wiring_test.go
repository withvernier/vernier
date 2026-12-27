package desk

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/knowledge"
	"vernier/internal/desk/plugindesk"
	"vernier/internal/plugins"
	"vernier/pkg/pluginapi"
)

type staticSourcePollClient struct {
	mu      sync.Mutex
	results []plugindesk.SourcePollResult
	idx     int
}

func (c *staticSourcePollClient) PollSignals(_ context.Context, _ string, _ plugindesk.SourcePollParams) (plugindesk.SourcePollResult, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.idx >= len(c.results) {
		return plugindesk.SourcePollResult{}, nil
	}
	res := c.results[c.idx]
	c.idx++
	return res, nil
}

func readSourceSignalHead(t *testing.T, app *App, project, connID, item string) knowledge.SignalV1 {
	t.Helper()
	row, err := dbgen.New(app.db).GetSignalV1ItemHead(t.Context(), dbgen.GetSignalV1ItemHeadParams{
		ProjectID:    project,
		ConnectionID: connID,
		Item:         item,
	})
	if err != nil {
		t.Fatalf("GetSignalV1ItemHead(%s, %s): %v", connID, item, err)
	}
	var env knowledge.SignalV1
	if err := json.Unmarshal(row.Envelope, &env); err != nil {
		t.Fatalf("unmarshal signal head envelope: %v", err)
	}
	return env
}

func writeWiringTestPlugin(t *testing.T, pluginsDir, dirName, binName string, manifest pluginapi.Manifest) string {
	t.Helper()
	dir := filepath.Join(pluginsDir, dirName)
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
		t.Fatalf("read executable: %v", err)
	}
	binPath := filepath.Join(dir, binName)
	if err := os.WriteFile(binPath, data, 0o755); err != nil {
		t.Fatalf("write binary: %v", err)
	}
	return binPath
}

func runTwoPluginPollCycle(t *testing.T, ctx context.Context, app *App, sink plugindesk.SourceSignalSink) (string, string) {
	t.Helper()
	pluginsDir := t.TempDir()
	alphaManifest := pluginapi.Manifest{
		ManifestVersion: pluginapi.ManifestVersionV1, ID: "vrn-plugin-alpha-tracker", Name: "Alpha Tracker", Version: "1.0.0",
		Capabilities: []pluginapi.Capability{plugindesk.CapabilitySensorPoll, pluginapi.CapabilitySourceProvide},
		Permissions:  pluginapi.Permissions{Network: []string{"tracker.example.com"}},
	}
	betaManifest := pluginapi.Manifest{
		ManifestVersion: pluginapi.ManifestVersionV1, ID: "vrn-plugin-beta-wiki", Name: "Beta Wiki", Version: "1.0.0",
		Capabilities: []pluginapi.Capability{plugindesk.CapabilitySensorPoll, plugindesk.CapabilitySourcesSearch},
		Permissions:  pluginapi.Permissions{Network: []string{"wiki.example.com"}},
	}
	alphaBin := writeWiringTestPlugin(t, pluginsDir, "alpha", alphaManifest.ID, alphaManifest)
	betaBin := writeWiringTestPlugin(t, pluginsDir, "beta", betaManifest.ID, betaManifest)

	discOpts := plugins.DiscoverOptions{PluginsDir: pluginsDir, DisableSystemDir: true, DisableUserDir: true}
	reg, err := plugins.NewRegistry(plugins.RegistryOptions{
		Discover: discOpts, PinStore: plugins.NewPinStore(filepath.Join(t.TempDir(), "pins.json")),
		ProjectID: projectIDForIdentity(app), DisableSandbox: true,
	})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	t.Cleanup(func() { _ = reg.Shutdown(context.Background()) })

	for _, p := range []struct{ id, bin string }{{alphaManifest.ID, alphaBin}, {betaManifest.ID, betaBin}} {
		sha, err := plugins.ComputeFileSHA256(p.bin)
		if err != nil {
			t.Fatalf("ComputeFileSHA256: %v", err)
		}
		if err := reg.Trust(p.id, plugins.TrustPin{PluginID: p.id, Version: "1.0.0", BinarySHA256: sha}); err != nil {
			t.Fatalf("Trust(%s): %v", p.id, err)
		}
		if err := reg.Enable(p.id); err != nil {
			t.Fatalf("Enable(%s): %v", p.id, err)
		}
	}

	discMap := map[string]plugins.DiscoveredPlugin{
		alphaManifest.ID: {ID: alphaManifest.ID, Manifest: &alphaManifest, BinaryPath: alphaBin, Executable: true},
		betaManifest.ID:  {ID: betaManifest.ID, Manifest: &betaManifest, BinaryPath: betaBin, Executable: true},
	}
	cfgMap := map[string]map[string]any{
		alphaManifest.ID: {"scope": "team/core", "base_url": "https://alpha-custom.example.org/api"},
		betaManifest.ID:  {"space": "ARCH"},
	}
	mgr, err := plugindesk.NewSourceSignalBridgeManager(plugindesk.SourceSignalBridgeManagerOptions{
		Registry: reg, Sink: sink, PollInterval: 20 * time.Millisecond, MaxBackoff: 50 * time.Millisecond,
		Discovered: func(id string) (plugins.DiscoveredPlugin, bool) { d, ok := discMap[id]; return d, ok },
		ConfigFor:  func(id string) map[string]any { return cfgMap[id] },
		ClientFactory: func(_ *plugins.Registry, plugin plugindesk.ManagedSourcePlugin) (plugindesk.SourcePollClient, func(context.Context) error, error) {
			if plugin.PluginID == alphaManifest.ID {
				return &staticSourcePollClient{results: []plugindesk.SourcePollResult{{
					Scope: "team/core", NextCursor: "a-1",
					Signals: []plugindesk.SourceSignalV1{{
						Schema: "signal.v1", Op: "observe", Item: "alpha:team/core:ticket:42", Revision: "rev-42-v1",
						Thread: "alpha:team/core#42", Title: "Fix retry loop", Text: "Ensure retry runs only before write.",
						Author: plugindesk.SourceSignalAuthor{Label: "alice", Kind: "human"}, Path: "/team/core/tickets/42#c1",
					}},
				}}}, nil, nil
			}
			return &staticSourcePollClient{results: []plugindesk.SourcePollResult{{
				Scope: "ARCH", NextCursor: "b-1",
				Signals: []plugindesk.SourceSignalV1{{
					Schema: "signal.v1", Op: "observe", Item: "beta:ARCH:page:7", Revision: "rev-7-v1",
					Thread: "beta:ARCH#7", Title: "Architecture Note", Text: "Use capability-based managers.",
					Author: plugindesk.SourceSignalAuthor{Label: "bob", Kind: "human"}, Path: "spaces/ARCH/pages/7?view=full",
				}},
			}}}, nil, nil
		},
	})
	if err != nil {
		t.Fatalf("NewSourceSignalBridgeManager: %v", err)
	}
	if err := mgr.ReconcileAll(ctx); err != nil {
		t.Fatalf("ReconcileAll: %v", err)
	}
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(15 * time.Millisecond) {
		pa, pb := mgr.Poller(alphaManifest.ID), mgr.Poller(betaManifest.ID)
		if pa != nil && pb != nil && pa.Stats().Delivered >= 1 && pb.Stats().Delivered >= 1 {
			break
		}
	}
	if err := mgr.Close(ctx); err != nil {
		t.Fatalf("mgr.Close: %v", err)
	}
	return alphaManifest.ID, betaManifest.ID
}

func assertWiringIdempotencyAndPause(t *testing.T, ctx context.Context, app *App, sink plugindesk.SourceSignalSink, alphaID, betaID string) {
	t.Helper()
	store, project := knowledge.NewSignalV1Store(app.db), projectIDForIdentity(app)
	alphaConnID, betaConnID := SourceSignalConnectionID(alphaID), SourceSignalConnectionID(betaID)

	v1Delivery := plugindesk.SourceSignalDelivery{
		PluginID: alphaID, Scope: "team/core", OriginHost: "alpha-custom.example.org",
		Signal: plugindesk.SourceSignalV1{
			Schema: "signal.v1", Op: "observe", Item: "alpha:team/core:ticket:42", Revision: "rev-42-v1",
			Thread: "alpha:team/core#42", Title: "Fix retry loop", Text: "Ensure retry runs only before write.",
			Author: plugindesk.SourceSignalAuthor{Label: "alice", Kind: "human"}, Path: "/team/core/tickets/42#c1",
		},
	}
	if err := sink.DeliverSourceSignal(ctx, v1Delivery); err != nil {
		t.Fatalf("duplicate v1 delivery: %v", err)
	}
	if jobsAfterDup, err := dbgen.New(app.db).CoordinatorIntakeListQueuedJobs(ctx, 20); err != nil || len(jobsAfterDup) != 2 {
		t.Fatalf("duplicate v1 must not add intake job: len=%d err=%v", len(jobsAfterDup), err)
	}

	v2Delivery := v1Delivery
	v2Delivery.Signal.Revision = "rev-42-v2"
	v2Delivery.Signal.Text = "Updated body with root cause."
	if err := sink.DeliverSourceSignal(ctx, v2Delivery); err != nil {
		t.Fatalf("v2 delivery: %v", err)
	}
	if head := readSourceSignalHead(t, app, project, alphaConnID, "alpha:team/core:ticket:42"); head.Revision != "rev-42-v2" || head.Replaces != "rev-42-v1" {
		t.Fatalf("expected v2 chained to v1, got %+v", head)
	}
	if err := sink.DeliverSourceSignal(ctx, v2Delivery); err != nil {
		t.Fatalf("duplicate v2 delivery must be idempotent: %v", err)
	}

	withdrawDelivery := v2Delivery
	withdrawDelivery.Signal.Op = "withdraw"
	withdrawDelivery.Signal.Revision = "rev-42-v3"
	withdrawDelivery.Signal.Replaces = ""
	if err := sink.DeliverSourceSignal(ctx, withdrawDelivery); err != nil {
		t.Fatalf("withdraw delivery: %v", err)
	}
	if jobsAfterWithdraw, err := dbgen.New(app.db).CoordinatorIntakeListQueuedJobs(ctx, 20); err != nil || len(jobsAfterWithdraw) != 3 {
		t.Fatalf("withdraw must not add intake job (want 3 total): len=%d err=%v", len(jobsAfterWithdraw), err)
	}
	if processed, err := NewSignalPipeline(app.db).ProcessPending(ctx, 20); err != nil || processed == 0 {
		t.Fatalf("SignalPipeline.ProcessPending = (%d, %v), want >0", processed, err)
	}

	betaConn, err := store.Connection(ctx, project, betaConnID)
	if err != nil {
		t.Fatalf("Connection(beta): %v", err)
	}
	betaConn.State = knowledge.ConnectionPaused
	if err := store.PutConnection(ctx, betaConn); err != nil {
		t.Fatalf("PutConnection(paused): %v", err)
	}
	pausedDelivery := plugindesk.SourceSignalDelivery{
		PluginID: betaID, Scope: "ARCH", OriginHost: "wiki.example.com",
		Signal: plugindesk.SourceSignalV1{
			Schema: "signal.v1", Op: "observe", Item: "beta:ARCH:page:99", Revision: "rev-99-v1",
			Title: "Paused item", Text: "Should not persist", Author: plugindesk.SourceSignalAuthor{Label: "bob", Kind: "human"},
		},
	}
	if err := sink.DeliverSourceSignal(ctx, pausedDelivery); err != nil {
		t.Fatalf("paused delivery returned error: %v", err)
	}
	if _, err := dbgen.New(app.db).GetSignalV1ItemHead(ctx, dbgen.GetSignalV1ItemHeadParams{
		ProjectID: project, ConnectionID: betaConnID, Item: "beta:ARCH:page:99",
	}); err == nil {
		t.Fatal("paused connection must not persist new signal items")
	}
}

func TestSourceSignalWiringEndToEndPollSinkAndIntake(t *testing.T) {
	requireDeskPostgres(t)
	app := openSharedProjectApp(t, newTempDeskDir(t, "source-signal-wiring-"), initTestGitRepo(t), "main")
	ctx := t.Context()

	sink := NewAppSourceSignalSink(app)
	if sink == nil {
		t.Fatal("NewAppSourceSignalSink returned nil")
	}
	alphaID, betaID := runTwoPluginPollCycle(t, ctx, app, sink)

	store, project := knowledge.NewSignalV1Store(app.db), projectIDForIdentity(app)
	alphaConnID, betaConnID := SourceSignalConnectionID(alphaID), SourceSignalConnectionID(betaID)

	alphaConn, err := store.Connection(ctx, project, alphaConnID)
	if err != nil || alphaConn.OriginHost != "alpha-custom.example.org" || alphaConn.State != knowledge.ConnectionEnabled {
		t.Fatalf("unexpected alpha connection: (%+v, %v)", alphaConn, err)
	}
	betaConn, err := store.Connection(ctx, project, betaConnID)
	if err != nil || betaConn.OriginHost != "wiki.example.com" || betaConn.State != knowledge.ConnectionEnabled {
		t.Fatalf("unexpected beta connection: (%+v, %v)", betaConn, err)
	}
	if head := readSourceSignalHead(t, app, project, alphaConnID, "alpha:team/core:ticket:42"); head.Revision != "rev-42-v1" || head.Path != "team/core/tickets/42" {
		t.Fatalf("unexpected alpha head: %+v", head)
	}
	if head := readSourceSignalHead(t, app, project, betaConnID, "beta:ARCH:page:7"); head.Revision != "rev-7-v1" || head.Path != "spaces/ARCH/pages/7" {
		t.Fatalf("unexpected beta head: %+v", head)
	}
	jobs, err := dbgen.New(app.db).CoordinatorIntakeListQueuedJobs(ctx, 20)
	if err != nil || len(jobs) != 2 {
		t.Fatalf("expected 2 intake jobs from 2 plugins, got len=%d err=%v", len(jobs), err)
	}
	for _, j := range jobs {
		if j.SourceKind != coordinator.IntakeSourceMCP {
			t.Fatalf("unexpected intake source kind: %+v", j)
		}
	}
	assertWiringIdempotencyAndPause(t, ctx, app, sink, alphaID, betaID)
}

func TestSourceSignalWiringNormalizationAndFailClosed(t *testing.T) {
	if NewAppSourceSignalSink(nil) != nil {
		t.Fatal("NewAppSourceSignalSink(nil) must return nil")
	}
	if err := (appSourceSignalSink{}).DeliverSourceSignal(context.Background(), plugindesk.SourceSignalDelivery{PluginID: "p1"}); err == nil {
		t.Fatal("nil app db must fail closed")
	}
	for _, badID := range []string{"", "../escape", "bad/id", "has space"} {
		if got := SourceSignalConnectionID(badID); got != "" {
			t.Fatalf("SourceSignalConnectionID(%q) = %q, want empty", badID, got)
		}
	}
	if got := SourceSignalConnectionID("vrn-plugin-demo"); got != "plugin:vrn-plugin-demo" {
		t.Fatalf("SourceSignalConnectionID = %q, want plugin:vrn-plugin-demo", got)
	}
	env := normalizeSourceSignalEnvelope(plugindesk.SourceSignalV1{
		Op: "OBSERVE", Item: "src:item:1", Revision: "r1", Path: "/space/pages/1?a=1#frag",
		Author: plugindesk.SourceSignalAuthor{Label: "carol", Kind: "human"},
	})
	if env.Schema != knowledge.SignalV1Schema || env.Op != knowledge.SignalV1Observe || env.Path != "space/pages/1" {
		t.Fatalf("unexpected normalized envelope: %+v", env)
	}
	if host := fallbackSourceOriginHost("vrn_plugin.alpha"); host != "vrn-plugin-alpha.plugin.local" {
		t.Fatalf("fallbackSourceOriginHost = %q", host)
	}
	if host := resolveSourceOriginHost(nil, "vrn-plugin-demo", ""); host != "vrn-plugin-demo.plugin.local" {
		t.Fatalf("resolveSourceOriginHost fallback = %q", host)
	}
}
