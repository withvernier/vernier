package desk

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/orchestration/coordination"
	"vernier/internal/desk/plugindesk"
	"vernier/internal/plugins"
	"vernier/pkg/pluginapi"
)

type stubChatPluginClient struct {
	mu     sync.Mutex
	notifs []pluginapi.NotifySendParams
}

func (c *stubChatPluginClient) PollOnce(context.Context, string, pluginapi.ChatPollOnceParams) (pluginapi.ChatPollOnceResult, error) {
	return pluginapi.ChatPollOnceResult{}, nil
}
func (c *stubChatPluginClient) Reply(context.Context, string, pluginapi.ChatReplyParams) (pluginapi.ChatReplyResult, error) {
	return pluginapi.ChatReplyResult{MessageID: "msg-1", Delivered: true}, nil
}
func (c *stubChatPluginClient) EditMessage(context.Context, string, pluginapi.ChatEditMessageParams) (pluginapi.ChatEditMessageResult, error) {
	return pluginapi.ChatEditMessageResult{MessageID: "msg-1", Edited: true}, nil
}
func (c *stubChatPluginClient) Typing(context.Context, string, pluginapi.ChatTypingParams) (pluginapi.ChatTypingResult, error) {
	return pluginapi.ChatTypingResult{OK: true}, nil
}
func (c *stubChatPluginClient) AckAction(context.Context, string, pluginapi.ChatAckActionParams) (pluginapi.ChatAckActionResult, error) {
	return pluginapi.ChatAckActionResult{OK: true}, nil
}
func (c *stubChatPluginClient) SendNotification(_ context.Context, pluginID string, p pluginapi.NotifySendParams) (pluginapi.NotifySendResult, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.notifs = append(c.notifs, p)
	return pluginapi.NotifySendResult{Delivered: true, MessageID: fmt.Sprintf("m-%d", len(c.notifs)), Provider: pluginID}, nil
}
func (c *stubChatPluginClient) snapshotNotifs() []pluginapi.NotifySendParams {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.notifs)
}

type stubChatPluginSource struct {
	descs []plugindesk.ChatPluginDescriptor
}

func (s stubChatPluginSource) ListChatPlugins() []plugindesk.ChatPluginDescriptor {
	return slices.Clone(s.descs)
}
func (s stubChatPluginSource) GetChatPlugin(id string) (plugindesk.ChatPluginDescriptor, bool) {
	for _, d := range s.descs {
		if d.PluginID == id {
			return d, true
		}
	}
	return plugindesk.ChatPluginDescriptor{}, false
}
func (s stubChatPluginSource) ListSecretStatus(string) ([]plugins.SecretStatus, error) {
	return nil, nil
}

func makeStubChatDesc(pluginID, channelID string) plugindesk.ChatPluginDescriptor {
	return plugindesk.ChatPluginDescriptor{
		PluginID: pluginID,
		Status: plugins.PluginStatus{
			ID:           pluginID,
			Enabled:      true,
			Trusted:      true,
			State:        plugins.PluginStateReady,
			Capabilities: []pluginapi.Capability{pluginapi.CapabilityChatInteractive, pluginapi.CapabilityNotifySend},
			BinarySHA256: "sha-" + pluginID,
		},
		Discovered: plugins.DiscoveredPlugin{
			ID: pluginID,
			Manifest: &pluginapi.Manifest{
				ManifestVersion: pluginapi.ManifestVersionV1,
				ID:              pluginID,
				Name:            pluginID,
				Version:         "1.0.0",
				Capabilities:    []pluginapi.Capability{pluginapi.CapabilityChatInteractive, pluginapi.CapabilityNotifySend},
			},
		},
		Config: map[string]any{
			"channel_id":             channelID,
			"allowed_user_ids":       []string{"user-1"},
			"allow_remote_decisions": true,
		},
	}
}

func TestChatSurfaceFacadeDeskOperationsAndStateStore(t *testing.T) {
	requireDeskPostgres(t)
	a := openSharedProjectApp(t, filepath.Join(t.TempDir(), "data"), "", "main")
	ctx := t.Context()

	facade := newAppChatSurfaceFacade(a)

	// 1. PGChatBridgeStateStore isolates state per (project_id, plugin_id) in plugin_bridge_state.
	storeA, err := facade.ChatStateStore("proj-chat", "vrn-plugin-chat-alpha")
	if err != nil {
		t.Fatalf("ChatStateStore(alpha): %v", err)
	}
	storeB, err := facade.ChatStateStore("proj-chat", "vrn-plugin-chat-beta")
	if err != nil {
		t.Fatalf("ChatStateStore(beta): %v", err)
	}
	if _, err := storeA.UpdateCursor(ctx, "cursor-alpha-10"); err != nil {
		t.Fatalf("storeA.UpdateCursor: %v", err)
	}
	if err := storeA.SetMetadata(ctx, plugindesk.ChatMetaDeveloperMode, true); err != nil {
		t.Fatalf("storeA.SetMetadata: %v", err)
	}
	if _, err := storeB.UpdateCursor(ctx, "cursor-beta-20"); err != nil {
		t.Fatalf("storeB.UpdateCursor: %v", err)
	}
	stA, err := storeA.Load(ctx)
	if err != nil || stA.Cursor != "cursor-alpha-10" || !stA.DeveloperMode() {
		t.Fatalf("storeA.Load = (%+v, %v)", stA, err)
	}
	stB, err := storeB.Load(ctx)
	if err != nil || stB.Cursor != "cursor-beta-20" || stB.DeveloperMode() {
		t.Fatalf("storeB.Load = (%+v, %v)", stB, err)
	}

	// 2. Shift status, coordinator mode, and wave controls work end-to-end.
	status, err := facade.GetShiftStatus(ctx)
	if err != nil || !strings.Contains(status, "Смена Vernier") {
		t.Fatalf("GetShiftStatus = (%q, %v)", status, err)
	}
	wave, err := facade.UpdateWaveControl(ctx, "parallel", "3")
	if err != nil || wave.MaxParallel != 3 {
		t.Fatalf("UpdateWaveControl(parallel=3) = (%+v, %v)", wave, err)
	}
	mode, err := facade.SetCoordinatorPaused(ctx, true)
	if err != nil || mode != "paused" {
		t.Fatalf("SetCoordinatorPaused(true) = (%q, %v)", mode, err)
	}
	gotMode, err := facade.GetCoordinatorMode(ctx)
	if err != nil || gotMode != "paused" {
		t.Fatalf("GetCoordinatorMode = (%q, %v)", gotMode, err)
	}

	// 3. Pending cards and private card 2D IFC fail-closed guard.
	q := dbgen.New(a.db)
	sess, err := q.CoordinatorChiefCreateSession(ctx, dbgen.CoordinatorChiefCreateSessionParams{ProjectKey: a.coordination().ChiefEngine().ProjectKey(), ProfileID: "agy"})
	if err != nil {
		t.Fatalf("create chief session: %v", err)
	}
	turn, err := q.CoordinatorChiefInsertTurn(ctx, dbgen.CoordinatorChiefInsertTurnParams{SessionID: sess.ID, TriggerBatchID: "chat-priv-batch", TriggerKinds: []byte(`["operator_message"]`), TriggerRev: 1, InputDigest: "d1"})
	if err != nil {
		t.Fatalf("insert chief turn: %v", err)
	}
	privCard, err := q.CoordinatorCardInsert(ctx, dbgen.CoordinatorCardInsertParams{
		TurnID: turn.ID, Kind: "recovery_action", Priority: 1, RiskLevel: "low", Confidentiality: "private",
		DedupeKey: "chat-private-card-1", StateDigest: "d1", TaskKey: "VRN-1", Title: "Secret card", Summary: "body",
		Rationale: []byte(`[]`), ProposedAction: []byte(`{}`),
	})
	if err != nil {
		t.Fatalf("insert private card: %v", err)
	}
	privCardID := privCard.ID
	cards, err := facade.ListPendingCards(ctx)
	if err != nil {
		t.Fatalf("ListPendingCards: %v", err)
	}
	for _, c := range cards {
		if c.ID == privCardID {
			t.Fatalf("ListPendingCards leaked private card #%d", privCardID)
		}
	}
	if _, err := facade.DecideActionCard(ctx, privCardID, "approve"); err == nil {
		t.Fatal("DecideActionCard must fail closed on private card")
	}

	// 4. Uninitialized App fails closed without panicking.
	uninit := newAppChatSurfaceFacade(&App{})
	if _, err := uninit.ChatStateStore("p", "vrn-plugin-chat-alpha"); err == nil {
		t.Fatal("expected error for uninitialized ChatStateStore")
	}
	if _, err := uninit.GetShiftStatus(ctx); err == nil {
		t.Fatal("expected error for uninitialized GetShiftStatus")
	}
}

func TestChatSurfaceFacadeDeveloperAndMergeReload(t *testing.T) {
	requireDeskPostgres(t)
	a := openSharedProjectApp(t, filepath.Join(t.TempDir(), "data"), "", "main")
	ctx := t.Context()

	facade := newAppChatSurfaceFacade(a)

	for _, cmd := range []string{"fleet", "doctor", "breaker"} {
		msg, err := facade.RunDeveloperCommand(ctx, cmd, "", pluginapi.NotifyRedactionSummary)
		if err != nil {
			t.Fatalf("RunDeveloperCommand(%s): %v", cmd, err)
		}
		if err := msg.Validate(); err != nil {
			t.Fatalf("RunDeveloperCommand(%s) invalid semantic message: %v", cmd, err)
		}
		if strings.Contains(msg.Text, "<b>") || strings.Contains(msg.Text, "<code>") {
			t.Fatalf("RunDeveloperCommand(%s) must emit Markdown, not raw HTML: %s", cmd, msg.Text)
		}
	}

	if _, err := facade.RunDeveloperCommand(ctx, "unknown-subcmd", "", pluginapi.NotifyRedactionSummary); err == nil {
		t.Fatal("expected error for unsupported developer subcommand")
	}

	// Demo/empty project repo fails closed on git/merge/reload operations.
	if _, err := facade.ListMerges(ctx); err == nil {
		t.Fatal("ListMerges must fail closed when no active project repo is bound")
	}
	if _, err := facade.InspectReloadTarget(ctx); err == nil {
		t.Fatal("InspectReloadTarget must fail closed when no active project repo is bound")
	}
	if notif, err := facade.ConsumeReloadNotification(ctx); err != nil || notif != nil {
		t.Fatalf("ConsumeReloadNotification = (%+v, %v), want (nil, nil)", notif, err)
	}
}

func TestChatSurfaceMultiPluginNotifyAndWatchPusher(t *testing.T) {
	ctx := context.Background()
	clients := map[string]*stubChatPluginClient{
		"vrn-plugin-chat-alpha": {},
		"vrn-plugin-chat-beta":  {},
	}
	src := stubChatPluginSource{
		descs: []plugindesk.ChatPluginDescriptor{
			makeStubChatDesc("vrn-plugin-chat-alpha", "ch-alpha"),
			makeStubChatDesc("vrn-plugin-chat-beta", "ch-beta"),
		},
	}
	mgr := plugindesk.NewChatBridgeManager(plugindesk.ChatBridgeManagerConfig{
		ProjectID:    "proj-fanout",
		Source:       src,
		Facade:       plugindesk.UnimplementedDeskChatFacade{},
		PollInterval: 500 * time.Millisecond,
		ClientFactory: func(_ *plugins.Registry, desc plugindesk.ChatPluginDescriptor, _ plugindesk.ChatBridgeConfig) (plugindesk.ChatPluginClient, func(context.Context) error, error) {
			return clients[desc.PluginID], nil, nil
		},
	})
	mgr.ReconcileAll(ctx)
	t.Cleanup(func() { _ = mgr.Close(context.Background()) })

	if mgr.Count() != 2 {
		t.Fatalf("mgr.Count() = %d, want 2 active chat bridges", mgr.Count())
	}

	rt := plugindesk.NewRuntimeWithChatManager("proj-fanout", mgr)
	if !rt.HasActiveChatBridge() {
		t.Fatal("HasActiveChatBridge = false, want true")
	}

	// 1. NotifyDeskEventSync fans out public events to BOTH active chat plugins and hard-drops Private=true.
	if err := rt.NotifyDeskEventSync(ctx, plugindesk.DeskNotifyPayload{
		Level:    "A2",
		Action:   "submit",
		TaskKey:  "VRN-42",
		Title:    "VRN-42 сдана на ревью",
		ReviewID: 101,
		Rev:      55,
		Private:  false,
	}); err != nil {
		t.Fatalf("NotifyDeskEventSync(public): %v", err)
	}
	if err := rt.NotifyDeskEventSync(ctx, plugindesk.DeskNotifyPayload{
		Level:   "A3",
		Action:  "critical",
		TaskKey: "VRN-99",
		Title:   "СЕКРЕТ",
		Private: true,
	}); err != nil {
		t.Fatalf("NotifyDeskEventSync(private): %v", err)
	}
	for id, c := range clients {
		if got := len(c.snapshotNotifs()); got != 1 {
			t.Fatalf("%s received %d notifications, want 1 (public only)", id, got)
		}
	}

	// 2. Watch pusher delivers ONLY to the plugin watching PROJ-77, auto-unwatches on close, and drops Private=true.
	if _, err := mgr.Bridge("vrn-plugin-chat-alpha").WatchTask("PROJ-77"); err != nil {
		t.Fatalf("WatchTask(alpha): %v", err)
	}
	app := &App{plugins: rt}
	handleChatWatchedTaskStreamEvent(app, coordination.StreamEvent{Rev: 60, Kind: "submit", Task: "PROJ-77", Private: true})
	handleChatWatchedTaskStreamEvent(app, coordination.StreamEvent{Rev: 61, Kind: "close", Task: "PROJ-77", Private: false})

	if mgr.Bridge("vrn-plugin-chat-alpha").IsTaskWatched("PROJ-77") {
		t.Fatal("PROJ-77 must be auto-unwatched after close event")
	}
	if got := len(clients["vrn-plugin-chat-alpha"].snapshotNotifs()); got != 2 {
		t.Fatalf("alpha notifications = %d, want 2 (1 broadcast + 1 watched close)", got)
	}
	if got := len(clients["vrn-plugin-chat-beta"].snapshotNotifs()); got != 1 {
		t.Fatalf("beta notifications = %d, want 1 (must not receive unwatched PROJ-77)", got)
	}

	// 3. Action card pusher fans out public pending cards and drops private cards.
	pushChatActionCards(ctx, app, []coordination.CoordinatorActionCardView{
		{ID: 7, Kind: "review", RiskLevel: "medium", TaskKey: "VRN-42", Title: "Public card", Status: "pending", Confidentiality: "public"},
		{ID: 8, Kind: "review", RiskLevel: "high", TaskKey: "VRN-42", Title: "Private card", Status: "pending", Confidentiality: "private"},
	})
	if got := len(clients["vrn-plugin-chat-alpha"].snapshotNotifs()); got != 3 {
		t.Fatalf("alpha notifications after card push = %d, want 3", got)
	}
	if got := len(clients["vrn-plugin-chat-beta"].snapshotNotifs()); got != 2 {
		t.Fatalf("beta notifications after card push = %d, want 2", got)
	}
}
