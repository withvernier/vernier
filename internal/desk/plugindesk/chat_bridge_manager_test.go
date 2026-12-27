package plugindesk

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"go.uber.org/goleak"

	"vernier/internal/plugins"
	"vernier/pkg/pluginapi"
)

type fakeChatPluginSource struct {
	mu      sync.Mutex
	plugins map[string]ChatPluginDescriptor
	secrets map[string][]plugins.SecretStatus
}

func newFakeChatPluginSource() *fakeChatPluginSource {
	return &fakeChatPluginSource{
		plugins: make(map[string]ChatPluginDescriptor),
		secrets: make(map[string][]plugins.SecretStatus),
	}
}

func (s *fakeChatPluginSource) setPlugin(desc ChatPluginDescriptor, secs []plugins.SecretStatus) {
	s.mu.Lock()
	defer s.mu.Unlock()
	desc.Config = maps.Clone(desc.Config)
	s.plugins[desc.PluginID] = desc
	s.secrets[desc.PluginID] = slices.Clone(secs)
}

func (s *fakeChatPluginSource) ListChatPlugins() []ChatPluginDescriptor {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]ChatPluginDescriptor, 0, len(s.plugins))
	for _, d := range s.plugins {
		d.Config = maps.Clone(d.Config)
		out = append(out, d)
	}
	return out
}

func (s *fakeChatPluginSource) GetChatPlugin(pluginID string) (ChatPluginDescriptor, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, ok := s.plugins[pluginID]
	if ok {
		d.Config = maps.Clone(d.Config)
	}
	return d, ok
}

func (s *fakeChatPluginSource) ListSecretStatus(pluginID string) ([]plugins.SecretStatus, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.secrets[pluginID]), nil
}

func makeChatPluginDesc(id, channelID string, enabled, trusted bool, secretKeys []string) ChatPluginDescriptor {
	fields := make([]pluginapi.ConfigField, 0, len(secretKeys)+2)
	fields = append(fields,
		pluginapi.ConfigField{Name: "channel_id", Type: pluginapi.FieldTypeString, Required: true},
		pluginapi.ConfigField{Name: "allowed_user_ids", Type: pluginapi.FieldTypeStringList, Required: true},
	)
	for _, k := range secretKeys {
		fields = append(fields, pluginapi.ConfigField{Name: k, Type: pluginapi.FieldTypeString, Required: true, Secret: true})
	}
	return ChatPluginDescriptor{
		PluginID: id,
		Status: plugins.PluginStatus{
			ID:           id,
			Enabled:      enabled,
			Trusted:      trusted,
			State:        plugins.PluginStateReady,
			Capabilities: []pluginapi.Capability{pluginapi.CapabilityChatInteractive, pluginapi.CapabilityNotifySend},
			BinarySHA256: "sha-" + id,
		},
		Discovered: plugins.DiscoveredPlugin{
			ID: id,
			Manifest: &pluginapi.Manifest{
				ManifestVersion: pluginapi.ManifestVersionV1,
				ID:              id,
				Name:            id,
				Version:         "1.0.0",
				Capabilities:    []pluginapi.Capability{pluginapi.CapabilityChatInteractive, pluginapi.CapabilityNotifySend},
				Permissions:     pluginapi.Permissions{Secrets: slices.Clone(secretKeys)},
				ConfigSchema:    pluginapi.ConfigSchema{Fields: fields},
			},
		},
		Config: map[string]any{
			"channel_id":             channelID,
			"allowed_user_ids":       []string{"user-1"},
			"allow_remote_decisions": true,
		},
	}
}

func configuredSecrets(keys ...string) []plugins.SecretStatus {
	now := time.Unix(1700000000, 0).UTC()
	out := make([]plugins.SecretStatus, 0, len(keys))
	for _, k := range keys {
		out = append(out, plugins.SecretStatus{Key: k, Configured: true, UpdatedAt: &now})
	}
	return out
}

func TestChatBridgeManagerMultiPluginLifecycle(t *testing.T) {
	defer goleak.VerifyNone(t)

	src := newFakeChatPluginSource()
	src.setPlugin(makeChatPluginDesc("vrn-plugin-chat-alpha", "ch-a", true, true, []string{"api_token"}), configuredSecrets("api_token"))
	src.setPlugin(makeChatPluginDesc("vrn-plugin-chat-beta", "ch-b", true, true, []string{"oauth_token", "signing_secret"}), configuredSecrets("oauth_token", "signing_secret"))
	src.setPlugin(makeChatPluginDesc("vrn-plugin-chat-gamma", "ch-c", true, true, nil), nil)

	var (
		mu       sync.Mutex
		clients  = map[string]*fakeChatPluginClient{}
		cleanups = map[string]int{}
		stores   = map[string]*memChatStateStore{}
	)
	facade := &fakeDeskChatFacade{
		stateStoreForID: func(projectID, pluginID string) (ChatBridgeStateStore, error) {
			mu.Lock()
			defer mu.Unlock()
			key := projectID + ":" + pluginID
			if stores[key] == nil {
				stores[key] = newMemChatStateStore()
			}
			return stores[key], nil
		},
	}

	mgr := NewChatBridgeManager(ChatBridgeManagerConfig{
		ProjectID:    "proj-multi",
		Source:       src,
		Facade:       facade,
		PollInterval: 50 * time.Millisecond,
		ClientFactory: func(_ *plugins.Registry, desc ChatPluginDescriptor, _ ChatBridgeConfig) (ChatPluginClient, func(context.Context) error, error) {
			c := &fakeChatPluginClient{}
			mu.Lock()
			clients[desc.PluginID] = c
			mu.Unlock()
			return c, func(context.Context) error {
				mu.Lock()
				cleanups[desc.PluginID]++
				mu.Unlock()
				return nil
			}, nil
		},
	})
	defer func() {
		if err := mgr.Close(t.Context()); err != nil {
			t.Fatalf("Close: %v", err)
		}
	}()

	mgr.ReconcileAll(t.Context())
	wantIDs := []string{"vrn-plugin-chat-alpha", "vrn-plugin-chat-beta", "vrn-plugin-chat-gamma"}
	if got := mgr.ActivePluginIDs(); !slices.Equal(got, wantIDs) {
		t.Fatalf("ActivePluginIDs = %v, want %v", got, wantIDs)
	}
	alphaBefore := mgr.Bridge("vrn-plugin-chat-alpha")
	gammaBefore := mgr.Bridge("vrn-plugin-chat-gamma")

	// Idempotent reconcile must NOT restart unchanged bridges.
	mgr.ReconcileAll(t.Context())
	if mgr.Bridge("vrn-plugin-chat-alpha") != alphaBefore || mgr.Bridge("vrn-plugin-chat-gamma") != gammaBefore {
		t.Fatal("unchanged bridges were unexpectedly restarted")
	}

	// Disable beta: only beta stops; alpha and gamma remain intact.
	beta := makeChatPluginDesc("vrn-plugin-chat-beta", "ch-b", false, true, []string{"oauth_token", "signing_secret"})
	src.setPlugin(beta, configuredSecrets("oauth_token", "signing_secret"))
	mgr.ReconcilePlugin(t.Context(), "vrn-plugin-chat-beta")
	if got := mgr.ActivePluginIDs(); !slices.Equal(got, []string{"vrn-plugin-chat-alpha", "vrn-plugin-chat-gamma"}) {
		t.Fatalf("after disable beta ActivePluginIDs = %v", got)
	}
	if mgr.Bridge("vrn-plugin-chat-alpha") != alphaBefore || mgr.Bridge("vrn-plugin-chat-gamma") != gammaBefore {
		t.Fatal("disabling beta unexpectedly restarted other plugins")
	}

	// Update config on alpha: only alpha restarts; gamma stays untouched.
	alphaUpdated := makeChatPluginDesc("vrn-plugin-chat-alpha", "ch-a-v2", true, true, []string{"api_token"})
	src.setPlugin(alphaUpdated, configuredSecrets("api_token"))
	mgr.ReconcilePlugin(t.Context(), "vrn-plugin-chat-alpha")
	if mgr.Bridge("vrn-plugin-chat-alpha") == alphaBefore || mgr.Bridge("vrn-plugin-chat-alpha").ChannelID() != "ch-a-v2" {
		t.Fatal("expected alpha bridge to restart with new channel_id")
	}
	if mgr.Bridge("vrn-plugin-chat-gamma") != gammaBefore {
		t.Fatal("updating alpha unexpectedly restarted gamma")
	}

	// Verify per-plugin isolated state stores were requested with distinct plugin IDs.
	mu.Lock()
	if len(stores) != 3 || cleanups["vrn-plugin-chat-beta"] != 1 || cleanups["vrn-plugin-chat-alpha"] != 1 {
		t.Fatalf("unexpected stores=%d cleanups=%+v", len(stores), cleanups)
	}
	mu.Unlock()
}

func TestChatBridgeManagerManifestSecretsAndEligibility(t *testing.T) {
	defer goleak.VerifyNone(t)

	src := newFakeChatPluginSource()
	// 1. Missing required secret declared in manifest -> must NOT start.
	descMissingSec := makeChatPluginDesc("vrn-plugin-chat-sec", "ch-s", true, true, []string{"webhook_secret", "api_key"})
	src.setPlugin(descMissingSec, configuredSecrets("api_key"))

	// 2. Non-chat plugin -> must be ignored.
	nonChat := makeChatPluginDesc("vrn-plugin-docs", "ch-d", true, true, nil)
	nonChat.Status.Capabilities = []pluginapi.Capability{pluginapi.CapabilityDocumentExtract}
	src.setPlugin(nonChat, nil)

	// 3. Untrusted chat plugin -> must NOT start.
	src.setPlugin(makeChatPluginDesc("vrn-plugin-chat-untrusted", "ch-u", true, false, nil), nil)

	// 4. Drifted chat plugin -> must NOT start.
	drifted := makeChatPluginDesc("vrn-plugin-chat-drifted", "ch-dr", true, true, nil)
	drifted.Status.State = plugins.PluginStatePausedDrift
	src.setPlugin(drifted, nil)

	// 5. Missing allowed_user_ids -> must NOT start.
	noUsers := makeChatPluginDesc("vrn-plugin-chat-nousers", "ch-n", true, true, nil)
	delete(noUsers.Config, "allowed_user_ids")
	src.setPlugin(noUsers, nil)

	mgr := NewChatBridgeManager(ChatBridgeManagerConfig{
		ProjectID:    "proj-sec",
		Source:       src,
		Facade:       &fakeDeskChatFacade{},
		PollInterval: 50 * time.Millisecond,
		ClientFactory: func(_ *plugins.Registry, _ ChatPluginDescriptor, _ ChatBridgeConfig) (ChatPluginClient, func(context.Context) error, error) {
			return &fakeChatPluginClient{}, nil, nil
		},
	})
	defer func() { _ = mgr.Close(t.Context()) }()

	mgr.ReconcileAll(t.Context())
	if mgr.Count() != 0 {
		t.Fatalf("expected 0 active bridges for ineligible/incomplete plugins, got %v", mgr.ActivePluginIDs())
	}

	// Verify RequiredManifestSecretKeys returns sorted union.
	reqKeys := RequiredManifestSecretKeys(descMissingSec.Discovered.Manifest)
	if !slices.Equal(reqKeys, []string{"api_key", "webhook_secret"}) {
		t.Fatalf("RequiredManifestSecretKeys = %v", reqKeys)
	}

	// Configure the second required secret and reconcile -> plugin starts immediately!
	src.setPlugin(descMissingSec, configuredSecrets("api_key", "webhook_secret"))
	mgr.ReconcilePlugin(t.Context(), "vrn-plugin-chat-sec")
	if got := mgr.ActivePluginIDs(); !slices.Equal(got, []string{"vrn-plugin-chat-sec"}) {
		t.Fatalf("expected vrn-plugin-chat-sec to start after secrets configured, got %v", got)
	}
}

func TestChatBridgeManagerNotifyFanOutAndWatch(t *testing.T) {
	defer goleak.VerifyNone(t)

	src := newFakeChatPluginSource()
	src.setPlugin(makeChatPluginDesc("vrn-plugin-chat-a", "ch-a", true, true, nil), nil)
	src.setPlugin(makeChatPluginDesc("vrn-plugin-chat-b", "ch-b", true, true, nil), nil)

	var (
		mu      sync.Mutex
		clients = map[string]*fakeChatPluginClient{}
	)
	mgr := NewChatBridgeManager(ChatBridgeManagerConfig{
		ProjectID:    "proj-fanout",
		Source:       src,
		Facade:       &fakeDeskChatFacade{},
		PollInterval: 50 * time.Millisecond,
		ClientFactory: func(_ *plugins.Registry, desc ChatPluginDescriptor, _ ChatBridgeConfig) (ChatPluginClient, func(context.Context) error, error) {
			c := &fakeChatPluginClient{}
			mu.Lock()
			clients[desc.PluginID] = c
			mu.Unlock()
			return c, nil, nil
		},
	})
	defer func() { _ = mgr.Close(t.Context()) }()
	mgr.ReconcileAll(t.Context())

	// Private notification must be hard-dropped across all bridges.
	privEv := pluginapi.NotifyEvent{Kind: pluginapi.NotifyEventDecisionBlocked, Priority: pluginapi.NotifyPriorityP1, Title: "Private"}
	if err := mgr.NotifyAll(t.Context(), privEv, "private"); err != nil {
		t.Fatalf("NotifyAll(private): %v", err)
	}
	if len(clients["vrn-plugin-chat-a"].notifications) != 0 || len(clients["vrn-plugin-chat-b"].notifications) != 0 {
		t.Fatal("private notification leaked in NotifyAll")
	}

	// Public notification fans out to both; failure on plugin A must NOT block plugin B.
	clients["vrn-plugin-chat-a"].notifyErr = errors.New("plugin-a down")
	pubEv := pluginapi.NotifyEvent{Kind: pluginapi.NotifyEventDecisionBlocked, Priority: pluginapi.NotifyPriorityP0, TaskKey: "VRN-50", DedupeKey: "d-50", Title: "Critical"}
	err := mgr.NotifyAll(t.Context(), pubEv, "public")
	if err == nil || !strings.Contains(err.Error(), "vrn-plugin-chat-a") {
		t.Fatalf("expected joined error mentioning plugin A, got %v", err)
	}
	if len(clients["vrn-plugin-chat-b"].notifications) != 1 {
		t.Fatalf("expected plugin B to receive notification despite plugin A failure, got %d", len(clients["vrn-plugin-chat-b"].notifications))
	}

	// Clear error, test NotifyActionCardAll and NotifyWatchedTask.
	clients["vrn-plugin-chat-a"].notifyErr = nil
	if err := mgr.NotifyActionCardAll(t.Context(), ChatActionCard{ID: 7, TaskKey: "VRN-50", Title: "Card", Confidentiality: "public"}, "s1"); err != nil {
		t.Fatalf("NotifyActionCardAll: %v", err)
	}
	if err := mgr.NotifyActionCardAll(t.Context(), ChatActionCard{ID: 8, TaskKey: "VRN-50", Title: "Private Card", Confidentiality: "private"}, "s2"); err != nil {
		t.Fatalf("NotifyActionCardAll(private): %v", err)
	}
	if len(clients["vrn-plugin-chat-a"].notifications) != 1 || len(clients["vrn-plugin-chat-b"].notifications) != 2 {
		t.Fatalf("unexpected card fan-out counts: a=%d b=%d", len(clients["vrn-plugin-chat-a"].notifications), len(clients["vrn-plugin-chat-b"].notifications))
	}

	if _, err := mgr.Bridge("vrn-plugin-chat-a").WatchTask("VRN-77"); err != nil {
		t.Fatalf("WatchTask: %v", err)
	}
	if !mgr.IsTaskWatchedAny("VRN-77") || mgr.IsTaskWatchedAny("VRN-88") {
		t.Fatal("IsTaskWatchedAny mismatch")
	}
	watchEv := pluginapi.NotifyEvent{Kind: pluginapi.NotifyEventShiftSummary, Priority: pluginapi.NotifyPriorityP0, TaskKey: "VRN-77", DedupeKey: "w-77", Title: "Watched update"}
	if err := mgr.NotifyWatchedTask(t.Context(), "VRN-77", watchEv, "public"); err != nil {
		t.Fatalf("NotifyWatchedTask: %v", err)
	}
	if len(clients["vrn-plugin-chat-a"].notifications) != 2 || len(clients["vrn-plugin-chat-b"].notifications) != 2 {
		t.Fatalf("expected only watching bridge A to receive watched update: a=%d b=%d",
			len(clients["vrn-plugin-chat-a"].notifications), len(clients["vrn-plugin-chat-b"].notifications))
	}
	snap := mgr.Snapshot()
	if len(snap) != 2 || snap[0].PluginID != "vrn-plugin-chat-a" || !slices.Equal(snap[0].WatchedTasks, []string{"VRN-77"}) {
		t.Fatalf("unexpected Snapshot: %+v", snap)
	}
}

type fakeChatRPCInvoker struct {
	mu      sync.Mutex
	methods []string
}

func (f *fakeChatRPCInvoker) Call(_ context.Context, method string, _ any, out any) error {
	f.mu.Lock()
	f.methods = append(f.methods, method)
	f.mu.Unlock()
	var payload any
	switch method {
	case pluginapi.MethodChatPollOnce:
		payload = pluginapi.ChatPollOnceResult{NextCursor: "cur-9"}
	case pluginapi.MethodChatReply:
		payload = pluginapi.ChatReplyResult{MessageID: "m-1", Delivered: true}
	case pluginapi.MethodChatEditMessage:
		payload = pluginapi.ChatEditMessageResult{MessageID: "m-1", Edited: true}
	case pluginapi.MethodChatTyping:
		payload = pluginapi.ChatTypingResult{OK: true}
	case pluginapi.MethodChatAckAction:
		payload = pluginapi.ChatAckActionResult{OK: true}
	case pluginapi.MethodNotifySend:
		payload = pluginapi.NotifySendResult{Delivered: true, MessageID: "n-1", Provider: "vrn-plugin-chat-rpc"}
	}
	raw, _ := json.Marshal(payload)
	return json.Unmarshal(raw, out)
}

func TestChatBridgeManagerRegistryClientRPC(t *testing.T) {
	defer goleak.VerifyNone(t)

	inv := &fakeChatRPCInvoker{}
	client := NewRegistryChatClient(nil, inv)
	ctx := t.Context()

	if res, err := client.PollOnce(ctx, "vrn-plugin-chat-rpc", pluginapi.ChatPollOnceParams{Cursor: "cur-1", Limit: 10}); err != nil || res.NextCursor != "cur-9" {
		t.Fatalf("PollOnce = (%+v, %v)", res, err)
	}
	if _, err := client.Reply(ctx, "vrn-plugin-chat-rpc", pluginapi.ChatReplyParams{ChannelID: "ch-1", Text: "hello **world**", Format: pluginapi.ChatFormatMarkdown}); err != nil {
		t.Fatalf("Reply: %v", err)
	}
	if _, err := client.Reply(ctx, "vrn-plugin-chat-rpc", pluginapi.ChatReplyParams{ChannelID: "ch-1", Text: "ghp" + "_123456789012345678901234567890123456"}); !errors.Is(err, plugins.ErrOutboundSecretBlocked) {
		t.Fatalf("expected outbound secret blocked on Reply, got %v", err)
	}
	if _, err := client.EditMessage(ctx, "vrn-plugin-chat-rpc", pluginapi.ChatEditMessageParams{ChannelID: "ch-1", MessageID: "m-1", Text: "updated", Format: pluginapi.ChatFormatPlain}); err != nil {
		t.Fatalf("EditMessage: %v", err)
	}
	if _, err := client.Typing(ctx, "vrn-plugin-chat-rpc", pluginapi.ChatTypingParams{ChannelID: "ch-1"}); err != nil {
		t.Fatalf("Typing: %v", err)
	}
	if _, err := client.AckAction(ctx, "vrn-plugin-chat-rpc", pluginapi.ChatAckActionParams{ActionEventID: "act-1", Accepted: true}); err != nil {
		t.Fatalf("AckAction: %v", err)
	}
	if res, err := client.SendNotification(ctx, "vrn-plugin-chat-rpc", pluginapi.NotifySendParams{
		Event: pluginapi.NotifyEvent{SchemaVersion: pluginapi.NotifySchemaVersion, Kind: pluginapi.NotifyEventDecisionBlocked, Priority: pluginapi.NotifyPriorityP1, RedactionMode: pluginapi.NotifyRedactionSummary, OccurredAt: time.Now().UTC(), Title: "Gate"},
	}); err != nil || !res.Delivered {
		t.Fatalf("SendNotification = (%+v, %v)", res, err)
	}
	wantMethods := []string{
		pluginapi.MethodChatPollOnce, pluginapi.MethodChatReply, pluginapi.MethodChatEditMessage,
		pluginapi.MethodChatTyping, pluginapi.MethodChatAckAction, pluginapi.MethodNotifySend,
	}
	if !slices.Equal(inv.methods, wantMethods) {
		t.Fatalf("RPC methods = %v, want %v", inv.methods, wantMethods)
	}
}
