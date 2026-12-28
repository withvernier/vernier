package plugindesk

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"go.uber.org/goleak"

	"vernier/internal/plugins"
	"vernier/pkg/pluginapi"
)

type fakeDevChatFacade struct {
	fakeDeskChatFacade
	devMu        sync.Mutex
	logsTargets  []string
	retryTargets []string
	breakerCalls int
	pruneCalls   int
	logContent   string
}

func (f *fakeDevChatFacade) RunDeveloperCommand(_ context.Context, action, target string, redaction pluginapi.NotifyRedactionMode) (ChatSemanticMessage, error) {
	f.devMu.Lock()
	defer f.devMu.Unlock()
	switch action {
	case "fleet":
		return ChatSemanticMessage{Text: "**Fleet**\n• Wave: `4/10`\n• `VRN-1348 R2` running", Format: pluginapi.ChatFormatMarkdown}, nil
	case "logs":
		f.logsTargets = append(f.logsTargets, target)
		if redaction == pluginapi.NotifyRedactionMetadataOnly {
			return ChatSemanticMessage{Text: "Logs metadata only (dispatch #42)", Format: pluginapi.ChatFormatPlain}, nil
		}
		lines := f.logContent
		if lines == "" {
			lines = "line1\nPASS ok"
		}
		return ChatSemanticMessage{Text: "Logs #" + target + "\n" + lines, Format: pluginapi.ChatFormatPlain}, nil
	case "doctor":
		return ChatSemanticMessage{Text: "**Doctor**\n• Disk: 12345 MB\n• vrn-plugin-telegram=healthy", Format: pluginapi.ChatFormatMarkdown}, nil
	case "git":
		return ChatSemanticMessage{Text: "**Git**\n• `7c00fd51` dirty (2)", Format: pluginapi.ChatFormatMarkdown}, nil
	case "prune":
		return ChatSemanticMessage{
			Text:    "**🧹 Аудит worktree**\n• `vrn-old-r1`",
			Format:  pluginapi.ChatFormatMarkdown,
			Buttons: BuildChatDeveloperPruneConfirmButtons(),
		}, nil
	case "prune:confirm":
		f.pruneCalls++
		return ChatSemanticMessage{Text: "Pruned 1 worktree", Format: pluginapi.ChatFormatPlain}, nil
	case "breaker":
		f.breakerCalls++
		return ChatSemanticMessage{Text: "Breaker reset -> suggest", Format: pluginapi.ChatFormatPlain}, nil
	case "retry":
		f.retryTargets = append(f.retryTargets, target)
		return ChatSemanticMessage{Text: "Retried " + target, Format: pluginapi.ChatFormatPlain}, nil
	default:
		return ChatSemanticMessage{}, ErrChatActionUnsupported
	}
}

func decodeStrictDevNotifyPayload(t *testing.T, raw []byte) pluginapi.NotifySendParams {
	t.Helper()
	var payload pluginapi.NotifySendParams
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatalf("strict decode notify/send payload failed: %v (%s)", err, string(raw))
	}
	return payload
}

func TestTelegramDeveloperNotifyRichNormalAndDevMode(t *testing.T) {
	defer goleak.VerifyNone(t)
	ctx := t.Context()

	rpc := &capturingChatNotifyRPC{}
	client := NewRegistryChatClient(nil, rpc)
	bridge, err := NewChatBridge(client, &fakeDevChatFacade{}, ChatBridgeConfig{
		PluginID:      DefaultTelegramPluginID,
		Policy:        plugins.IngressPolicy{AllowedUsers: map[string]bool{"10": true}, AllowedChannelID: "10", AllowRemoteDecisions: true},
		RedactionMode: pluginapi.NotifyRedactionSummary,
	})
	if err != nil {
		t.Fatalf("NewChatBridge: %v", err)
	}
	if bridge.DeveloperMode() {
		t.Fatal("developer_mode must start false")
	}

	richEvent := pluginapi.NotifyEvent{
		Kind: pluginapi.NotifyEventDecisionBlocked, Priority: pluginapi.NotifyPriorityP1,
		RiskLevel: pluginapi.NotifyRiskHigh, TaskKey: "VRN-1348", DedupeKey: "dev-normal-1",
		Title: "Проверка R2", Summary: "Сборка и тесты пройдены",
		StateDigest: "rev-14056",
		Attributes: map[string]string{
			"gate_level":  "A2",
			"review_id":   "88",
			"rev":         "14056",
			"part":        "R2",
			"checks":      "go test -race PASS (18/18)",
			"commit_sha":  "abcdef1234",
			"run_id":      "2764",
			"dispatch_id": "912",
		},
	}
	if err := bridge.Notify(ctx, richEvent, "public"); err != nil {
		t.Fatalf("Notify normal mode: %v", err)
	}
	if err := bridge.SetDeveloperMode(ctx, true); err != nil {
		t.Fatalf("SetDeveloperMode(true): %v", err)
	}
	if !bridge.DeveloperMode() {
		t.Fatal("DeveloperMode() = false after SetDeveloperMode(true)")
	}
	if err := bridge.Notify(ctx, richEvent, "private"); err != nil {
		t.Fatalf("Notify private: %v", err)
	}
	devEvent := richEvent
	devEvent.DedupeKey = "dev-enabled-2"
	if err := bridge.Notify(ctx, devEvent, "public"); err != nil {
		t.Fatalf("Notify dev mode: %v", err)
	}

	rpc.mu.Lock()
	payloads := slices.Clone(rpc.payloads)
	rpc.mu.Unlock()
	if len(payloads) != 2 {
		t.Fatalf("sent payloads = %d, want 2 (normal + dev; private dropped)", len(payloads))
	}
	normal := decodeStrictDevNotifyPayload(t, payloads[0])
	dev := decodeStrictDevNotifyPayload(t, payloads[1])
	if normal.Event.Attributes["part"] != "R2" || normal.Event.Attributes["commit_sha"] != "abcdef1234" {
		t.Fatalf("normal mode missing rich details: %+v", normal.Event.Attributes)
	}
	if normal.Event.Attributes["checks"] != "go test -race PASS (18/18)" {
		t.Fatalf("normal mode missing checks: %+v", normal.Event.Attributes)
	}
	if normal.Event.Attributes[ChatMetaDeveloperMode] != "" {
		t.Fatalf("normal mode must not set developer_mode attr: %+v", normal.Event.Attributes)
	}
	if dev.Event.Attributes[ChatMetaDeveloperMode] != "true" {
		t.Fatalf("dev mode missing developer_mode=true attr: %+v", dev.Event.Attributes)
	}
	if dev.Event.Attributes["rev"] != "14056" || dev.Event.Attributes["run_id"] != "2764" || dev.Event.Attributes["dispatch_id"] != "912" {
		t.Fatalf("dev mode missing tech attrs: %+v", dev.Event.Attributes)
	}

	metaRPC := &capturingChatNotifyRPC{}
	metaBridge, err := NewChatBridge(NewRegistryChatClient(nil, metaRPC), &fakeDevChatFacade{}, ChatBridgeConfig{
		PluginID:      DefaultTelegramPluginID,
		Policy:        plugins.IngressPolicy{AllowedUsers: map[string]bool{"10": true}, AllowedChannelID: "10"},
		RedactionMode: pluginapi.NotifyRedactionMetadataOnly,
	})
	if err != nil {
		t.Fatalf("NewChatBridge(meta): %v", err)
	}
	if err := metaBridge.SetDeveloperMode(ctx, true); err != nil {
		t.Fatalf("metaBridge.SetDeveloperMode(true): %v", err)
	}
	metaEv := richEvent
	metaEv.DedupeKey = "dev-meta-3"
	if err := metaBridge.Notify(ctx, metaEv, "public"); err != nil {
		t.Fatalf("Notify metadata_only: %v", err)
	}
	metaRPC.mu.Lock()
	metaPayloads := slices.Clone(metaRPC.payloads)
	metaRPC.mu.Unlock()
	if len(metaPayloads) != 1 {
		t.Fatalf("meta payloads = %d, want 1", len(metaPayloads))
	}
	metaDecoded := decodeStrictDevNotifyPayload(t, metaPayloads[0])
	if metaDecoded.Event.Title != "" || metaDecoded.Event.Summary != "" {
		t.Fatalf("metadata_only leaked title/summary: %+v", metaDecoded.Event)
	}
	if metaDecoded.Event.Attributes[ChatMetaDeveloperMode] != "" {
		t.Fatalf("metadata_only must not add developer_mode attr: %+v", metaDecoded.Event.Attributes)
	}
}

func assertDeveloperPanelKeyboard(t *testing.T, rows [][]pluginapi.ChatButton) {
	t.Helper()
	if len(rows) == 0 {
		t.Fatal("expected panel buttons on /developer")
	}
	wantCB := map[string]bool{
		"dev:toggle": false, "dev:fleet": false, "dev:logs": false, "dev:doctor": false,
		"dev:git": false, "dev:breaker": false, "dev:retry": false, "dev:prune": false,
	}
	for _, row := range rows {
		for _, btn := range row {
			if _, tracked := wantCB[btn.ActionData]; tracked {
				wantCB[btn.ActionData] = true
			}
		}
	}
	for cb, found := range wantCB {
		if !found {
			t.Fatalf("missing panel button %q in %+v", cb, rows)
		}
	}
}

func TestTelegramDeveloperModePersistenceAndChiefPrompt(t *testing.T) {
	pool := openChatStateTestPool(t)
	ctx := t.Context()

	store1, err := NewPGChatBridgeStateStore(pool, "proj-dev-persist", DefaultTelegramPluginID)
	if err != nil {
		t.Fatalf("NewPGChatBridgeStateStore(1): %v", err)
	}
	if _, err := store1.Save(ctx, ChatBridgeState{
		Cursor:        "300",
		CorrMap:       map[string]ChatCorrelationEntry{"777": {TaskKey: "VRN-1348", RecordedAtUnix: 1700000000}},
		SeenDecisions: map[string]int64{"55:1": 1700000001},
		Metadata:      map[string]any{},
	}); err != nil {
		t.Fatalf("seed state: %v", err)
	}

	facade := &fakeDevChatFacade{}
	client := &fakeChatPluginClient{}
	policy := plugins.IngressPolicy{
		AllowedUsers: map[string]bool{"42": true}, AllowedChannelID: "42",
		AllowRemoteDecisions: true, RequirePrivateChatForDecisions: true,
	}
	bridge1, err := NewChatBridge(client, facade, ChatBridgeConfig{
		PluginID: DefaultTelegramPluginID, Policy: policy, StateStore: store1, RedactionMode: pluginapi.NotifyRedactionSummary,
	})
	if err != nil {
		t.Fatalf("NewChatBridge(1): %v", err)
	}
	if bridge1.DeveloperMode() {
		t.Fatal("developer_mode must default to false")
	}

	client.batches = []fakeChatPollBatch{{res: pluginapi.ChatPollOnceResult{
		NextCursor: "305",
		Events: []pluginapi.ChatInboundEvent{
			{Kind: pluginapi.ChatEventKindCommand, EventID: "1", MessageID: "10", UserID: "42", ChannelID: "42", ChannelScope: pluginapi.ChatChannelScopePrivate, Command: "developer"},
			{Kind: pluginapi.ChatEventKindMessage, EventID: "2", MessageID: "11", UserID: "42", ChannelID: "42", ChannelScope: pluginapi.ChatChannelScopePrivate, Text: "Что сломалось в миграции?"},
			{Kind: pluginapi.ChatEventKindCommand, EventID: "3", MessageID: "12", UserID: "42", ChannelID: "42", ChannelScope: pluginapi.ChatChannelScopePrivate, Command: "developer", Text: "on"},
			{Kind: pluginapi.ChatEventKindMessage, EventID: "4", MessageID: "13", UserID: "42", ChannelID: "42", ChannelScope: pluginapi.ChatChannelScopePrivate, Text: "Покажи первопричину ошибки"},
		},
	}}}
	if n, err := bridge1.PollOnce(ctx); err != nil || n != 4 {
		t.Fatalf("PollOnce(1) = (%d, %v), want (4, nil)", n, err)
	}
	if !bridge1.DeveloperMode() {
		t.Fatal("expected developer_mode=true after /developer on")
	}
	if len(facade.prompts) != 2 {
		t.Fatalf("prompts = %d, want 2", len(facade.prompts))
	}
	if strings.Contains(facade.prompts[0], "Developer Mode") {
		t.Fatalf("normal mode prompt must not have engineer prefix: %q", facade.prompts[0])
	}
	if !strings.HasPrefix(facade.prompts[1], chatDeveloperPromptPrefix) || !strings.Contains(facade.prompts[1], "Покажи первопричину ошибки") {
		t.Fatalf("developer_mode=true prompt missing engineer prefix: %q", facade.prompts[1])
	}
	if len(client.replies) < 1 {
		t.Fatalf("expected panel reply, got %d", len(client.replies))
	}
	assertDeveloperPanelKeyboard(t, client.replies[0].Buttons)

	store2, err := NewPGChatBridgeStateStore(pool, "proj-dev-persist", DefaultTelegramPluginID)
	if err != nil {
		t.Fatalf("NewPGChatBridgeStateStore(2): %v", err)
	}
	persisted, err := store2.Load(ctx)
	if err != nil {
		t.Fatalf("store2.Load: %v", err)
	}
	if !persisted.DeveloperMode() || persisted.Cursor != "305" {
		t.Fatalf("persisted developer_mode/cursor mismatch: %+v", persisted)
	}
	if persisted.CorrMap["777"].TaskKey != "VRN-1348" {
		t.Fatalf("persisted CorrMap[777] lost: %+v", persisted.CorrMap)
	}
	if persisted.SeenDecisions["55:1"] != 1700000001 {
		t.Fatalf("persisted SeenDecisions[55:1] lost: %+v", persisted.SeenDecisions)
	}
	if _, leakedSentinel := persisted.SeenDecisions[ChatMetaDeveloperMode]; leakedSentinel {
		t.Fatalf("developer_mode leaked into SeenDecisions: %+v", persisted.SeenDecisions)
	}

	client2 := &fakeChatPluginClient{}
	bridge2, err := NewChatBridge(client2, facade, ChatBridgeConfig{
		PluginID: DefaultTelegramPluginID, Policy: policy, StateStore: store2, RedactionMode: pluginapi.NotifyRedactionSummary,
	})
	if err != nil {
		t.Fatalf("NewChatBridge(2): %v", err)
	}
	if !bridge2.DeveloperMode() {
		t.Fatal("expected developer_mode=true restored across restart")
	}

	client2.batches = []fakeChatPollBatch{{res: pluginapi.ChatPollOnceResult{
		NextCursor: "306",
		Events: []pluginapi.ChatInboundEvent{
			{Kind: pluginapi.ChatEventKindAction, EventID: "5", MessageID: "55", ActionEventID: "cb-1", ActionData: "dev:toggle", UserID: "42", ChannelID: "42", ChannelScope: pluginapi.ChatChannelScopePrivate},
		},
	}}}
	if n, err := bridge2.PollOnce(ctx); err != nil || n != 1 {
		t.Fatalf("PollOnce(toggle) = (%d, %v), want (1, nil)", n, err)
	}
	if bridge2.DeveloperMode() {
		t.Fatal("expected developer_mode=false after dev:toggle")
	}
	if len(client2.edits) != 1 || !strings.Contains(client2.edits[0].Text, "OFF") {
		t.Fatalf("expected panel edited in place to OFF, got edits=%+v", client2.edits)
	}
	reloaded, err := store2.Load(ctx)
	if err != nil {
		t.Fatalf("store2.Load(after toggle): %v", err)
	}
	if reloaded.DeveloperMode() {
		t.Fatalf("expected persisted DeveloperMode=false after toggle, got %+v", reloaded)
	}
}

func TestTelegramDeveloperConsoleActions(t *testing.T) {
	defer goleak.VerifyNone(t)
	ctx := t.Context()

	facade := &fakeDevChatFacade{}
	client := &fakeChatPluginClient{
		batches: []fakeChatPollBatch{{res: pluginapi.ChatPollOnceResult{
			NextCursor: "11",
			Events: []pluginapi.ChatInboundEvent{
				{Kind: pluginapi.ChatEventKindCommand, EventID: "1", MessageID: "1", UserID: "42", ChannelID: "42", ChannelScope: pluginapi.ChatChannelScopePrivate, Command: "developer", Text: "fleet"},
				{Kind: pluginapi.ChatEventKindCommand, EventID: "2", MessageID: "2", UserID: "42", ChannelID: "42", ChannelScope: pluginapi.ChatChannelScopePrivate, Command: "developer", Text: "logs 42"},
				{Kind: pluginapi.ChatEventKindCommand, EventID: "3", MessageID: "3", UserID: "42", ChannelID: "42", ChannelScope: pluginapi.ChatChannelScopePrivate, Command: "developer", Text: "doctor"},
				{Kind: pluginapi.ChatEventKindCommand, EventID: "4", MessageID: "4", UserID: "42", ChannelID: "42", ChannelScope: pluginapi.ChatChannelScopePrivate, Command: "developer", Text: "git"},
				{Kind: pluginapi.ChatEventKindCommand, EventID: "5", MessageID: "5", UserID: "42", ChannelID: "42", ChannelScope: pluginapi.ChatChannelScopePrivate, Command: "developer", Text: "prune"},
				{Kind: pluginapi.ChatEventKindAction, EventID: "6", MessageID: "6", ActionEventID: "a6", ActionData: "dev:prune:cancel", UserID: "42", ChannelID: "42", ChannelScope: pluginapi.ChatChannelScopePrivate},
				{Kind: pluginapi.ChatEventKindAction, EventID: "7", MessageID: "7", ActionEventID: "a7", ActionData: "dev:prune:confirm", UserID: "42", ChannelID: "42", ChannelScope: pluginapi.ChatChannelScopePrivate},
				{Kind: pluginapi.ChatEventKindAction, EventID: "8", MessageID: "8", ActionEventID: "a8", ActionData: "dev:breaker", UserID: "42", ChannelID: "42", ChannelScope: pluginapi.ChatChannelScopePrivate},
				{Kind: pluginapi.ChatEventKindCommand, EventID: "9", MessageID: "9", UserID: "42", ChannelID: "42", ChannelScope: pluginapi.ChatChannelScopePrivate, Command: "developer", Text: "retry 42"},
				{Kind: pluginapi.ChatEventKindCommand, EventID: "10", MessageID: "10", UserID: "42", ChannelID: "42", ChannelScope: pluginapi.ChatChannelScopePrivate, Command: "help"},
			},
		}}},
	}
	bridge, err := NewChatBridge(client, facade, ChatBridgeConfig{
		PluginID:      DefaultTelegramPluginID,
		Policy:        plugins.IngressPolicy{AllowedUsers: map[string]bool{"42": true}, AllowedChannelID: "42", AllowRemoteDecisions: true},
		RedactionMode: pluginapi.NotifyRedactionSummary,
	})
	if err != nil {
		t.Fatalf("NewChatBridge: %v", err)
	}
	if n, err := bridge.PollOnce(ctx); err != nil || n != 10 {
		t.Fatalf("PollOnce(all) = (%d, %v), want (10, nil)", n, err)
	}
	if !strings.Contains(client.replies[0].Text, "`4/10`") || !strings.Contains(client.replies[0].Text, "VRN-1348 R2") {
		t.Fatalf("unexpected fleet output: %s", client.replies[0].Text)
	}
	if len(facade.logsTargets) != 1 || facade.logsTargets[0] != "42" || !strings.Contains(client.replies[1].Text, "PASS ok") {
		t.Fatalf("unexpected logs output/target: targets=%v text=%s", facade.logsTargets, client.replies[1].Text)
	}
	if !strings.Contains(client.replies[2].Text, "12345 MB") || !strings.Contains(client.replies[2].Text, "vrn-plugin-telegram=healthy") {
		t.Fatalf("unexpected doctor output: %s", client.replies[2].Text)
	}
	if !strings.Contains(client.replies[3].Text, "7c00fd51") || !strings.Contains(client.replies[3].Text, "dirty (2)") {
		t.Fatalf("unexpected git output: %s", client.replies[3].Text)
	}
	pruneBtns := client.replies[4].Buttons
	if len(pruneBtns) != 1 || len(pruneBtns[0]) != 2 || pruneBtns[0][0].ActionData != "dev:prune:confirm" || pruneBtns[0][1].ActionData != "dev:prune:cancel" {
		t.Fatalf("unexpected prune confirm buttons: %+v", pruneBtns)
	}
	if !strings.Contains(client.replies[5].Text, "отменена") {
		t.Fatalf("unexpected prune cancel reply: %s", client.replies[5].Text)
	}
	if facade.pruneCalls != 1 || facade.breakerCalls != 1 {
		t.Fatalf("unexpected mutating calls: prune=%d breaker=%d", facade.pruneCalls, facade.breakerCalls)
	}
	if len(facade.retryTargets) != 1 || facade.retryTargets[0] != "42" {
		t.Fatalf("unexpected retryTargets: %v", facade.retryTargets)
	}
	if !strings.Contains(client.replies[9].Text, "/developer") {
		t.Fatalf("/help missing /developer: %s", client.replies[9].Text)
	}
}

func TestTelegramDeveloperConsoleSecurityGates(t *testing.T) {
	defer goleak.VerifyNone(t)
	ctx := t.Context()
	facade := &fakeDevChatFacade{}

	restrictedClient := &fakeChatPluginClient{
		batches: []fakeChatPollBatch{{res: pluginapi.ChatPollOnceResult{
			NextCursor: "26",
			Events: []pluginapi.ChatInboundEvent{
				{Kind: pluginapi.ChatEventKindCommand, EventID: "21", MessageID: "21", UserID: "42", ChannelID: "42", ChannelScope: pluginapi.ChatChannelScopePrivate, Command: "developer", Text: "breaker"},
				{Kind: pluginapi.ChatEventKindCommand, EventID: "22", MessageID: "22", UserID: "42", ChannelID: "42", ChannelScope: pluginapi.ChatChannelScopePrivate, Command: "developer", Text: "retry"},
				{Kind: pluginapi.ChatEventKindAction, EventID: "23", MessageID: "23", ActionEventID: "a23", ActionData: "dev:prune:confirm", UserID: "42", ChannelID: "42", ChannelScope: pluginapi.ChatChannelScopePrivate},
				{Kind: pluginapi.ChatEventKindCommand, EventID: "24", MessageID: "24", UserID: "42", ChannelID: "42", ChannelScope: pluginapi.ChatChannelScopePrivate, Command: "developer", Text: "logs"},
				{Kind: pluginapi.ChatEventKindCommand, EventID: "25", MessageID: "25", UserID: "42", ChannelID: "42", ChannelScope: pluginapi.ChatChannelScopePrivate, Command: "developer", Text: "prune"},
			},
		}}},
	}
	restrictedBridge, err := NewChatBridge(restrictedClient, facade, ChatBridgeConfig{
		PluginID:      DefaultTelegramPluginID,
		Policy:        plugins.IngressPolicy{AllowedUsers: map[string]bool{"42": true}, AllowedChannelID: "42", AllowRemoteDecisions: false},
		RedactionMode: pluginapi.NotifyRedactionMetadataOnly,
	})
	if err != nil {
		t.Fatalf("NewChatBridge(restricted): %v", err)
	}
	if n, err := restrictedBridge.PollOnce(ctx); err != nil || n != 2 {
		t.Fatalf("PollOnce(restricted) = (%d, %v), want (2, nil)", n, err)
	}
	if facade.pruneCalls != 0 || facade.breakerCalls != 0 || len(facade.retryTargets) != 0 {
		t.Fatalf("mutating actions executed despite allow_remote_decisions=false: prune=%d breaker=%d retry=%v", facade.pruneCalls, facade.breakerCalls, facade.retryTargets)
	}
	if len(restrictedClient.replies) != 2 {
		t.Fatalf("restricted replies = %d, want 2 (logs + prune)", len(restrictedClient.replies))
	}
	if strings.Contains(restrictedClient.replies[0].Text, "PASS ok") {
		t.Fatalf("metadata_only leaked log content: %s", restrictedClient.replies[0].Text)
	}
	if len(restrictedClient.replies[1].Buttons) != 0 {
		t.Fatalf("prune audit must strip confirm buttons when allow_remote_decisions=false: %+v", restrictedClient.replies[1].Buttons)
	}

	groupClient := &fakeChatPluginClient{
		batches: []fakeChatPollBatch{{res: pluginapi.ChatPollOnceResult{
			NextCursor: "34",
			Events: []pluginapi.ChatInboundEvent{
				{Kind: pluginapi.ChatEventKindCommand, EventID: "31", MessageID: "31", UserID: "42", ChannelID: "-100999", ChannelScope: pluginapi.ChatChannelScopeGroup, Command: "developer", Text: "breaker"},
				{Kind: pluginapi.ChatEventKindCommand, EventID: "32", MessageID: "32", UserID: "42", ChannelID: "-100999", ChannelScope: pluginapi.ChatChannelScopeGroup, Command: "developer", Text: "retry"},
				{Kind: pluginapi.ChatEventKindAction, EventID: "33", MessageID: "33", ActionEventID: "a33", ActionData: "dev:prune:confirm", UserID: "42", ChannelID: "-100999", ChannelScope: pluginapi.ChatChannelScopeGroup},
			},
		}}},
	}
	groupBridge, err := NewChatBridge(groupClient, facade, ChatBridgeConfig{
		PluginID:      DefaultTelegramPluginID,
		Policy:        plugins.IngressPolicy{AllowedUsers: map[string]bool{"42": true}, AllowedChannelID: "-100999", AllowRemoteDecisions: true},
		RedactionMode: pluginapi.NotifyRedactionSummary,
	})
	if err != nil {
		t.Fatalf("NewChatBridge(group): %v", err)
	}
	if n, err := groupBridge.PollOnce(ctx); err != nil || n != 0 {
		t.Fatalf("PollOnce(group) = (%d, %v), want (0, nil)", n, err)
	}
	if facade.pruneCalls != 0 || facade.breakerCalls != 0 || len(facade.retryTargets) != 0 {
		t.Fatalf("mutating actions executed in group channel: prune=%d breaker=%d retry=%v", facade.pruneCalls, facade.breakerCalls, facade.retryTargets)
	}

	secretFacade := &fakeDevChatFacade{logContent: "token=" + syntheticTestSecret()}
	secClient := &fakeChatPluginClient{
		batches: []fakeChatPollBatch{{res: pluginapi.ChatPollOnceResult{
			NextCursor: "42",
			Events: []pluginapi.ChatInboundEvent{
				{Kind: pluginapi.ChatEventKindCommand, EventID: "41", MessageID: "41", UserID: "42", ChannelID: "42", ChannelScope: pluginapi.ChatChannelScopePrivate, Command: "developer", Text: "logs"},
			},
		}}},
	}
	secBridge, err := NewChatBridge(secClient, secretFacade, ChatBridgeConfig{
		PluginID:      DefaultTelegramPluginID,
		Policy:        plugins.IngressPolicy{AllowedUsers: map[string]bool{"42": true}, AllowedChannelID: "42", AllowRemoteDecisions: true},
		RedactionMode: pluginapi.NotifyRedactionSummary,
		Now:           func() time.Time { return time.Unix(1700000000, 0) },
	})
	if err != nil {
		t.Fatalf("NewChatBridge(secret): %v", err)
	}
	if _, err := secBridge.PollOnce(ctx); err != nil {
		t.Fatalf("PollOnce(secret): %v", err)
	}
	if len(secClient.replies) != 1 || strings.Contains(secClient.replies[0].Text, syntheticTestSecret()) || secClient.replies[0].Text != chatSecretBlockedMsg {
		t.Fatalf("secret reply was not blocked: %+v", secClient.replies)
	}
}

func TestTelegramDeveloperParseInvalidTargetRejected(t *testing.T) {
	defer goleak.VerifyNone(t)
	_, _, err := chatParseDeveloperSubcommand(pluginapi.ChatInboundEvent{Text: "logs ../etc/passwd"}, pluginapi.IngressCommand{})
	if err == nil {
		t.Fatal("expected path traversal target to be rejected")
	}
	_, _, err = chatParseDeveloperSubcommand(pluginapi.ChatInboundEvent{Text: "retry --all"}, pluginapi.IngressCommand{})
	if err == nil {
		t.Fatal("expected flag-like target to be rejected")
	}
	if err := (*ChatBridge)(nil).SetDeveloperMode(context.Background(), true); err == nil {
		t.Fatal("expected error for nil ChatBridge SetDeveloperMode")
	}
	if (*ChatBridge)(nil).DeveloperMode() {
		t.Fatal("nil ChatBridge DeveloperMode must be false")
	}
	if err := (*PGChatBridgeStateStore)(nil).SetMetadata(context.Background(), ChatMetaDeveloperMode, true); err == nil {
		t.Fatal("expected error for nil PGChatBridgeStateStore.SetMetadata")
	}
}

func TestTelegramDeveloperUnsupportedActionsFallback(t *testing.T) {
	defer goleak.VerifyNone(t)
	client := &fakeChatPluginClient{
		batches: []fakeChatPollBatch{{res: pluginapi.ChatPollOnceResult{
			NextCursor: "2",
			Events: []pluginapi.ChatInboundEvent{
				{Kind: pluginapi.ChatEventKindCommand, EventID: "1", MessageID: "1", UserID: "42", ChannelID: "42", ChannelScope: pluginapi.ChatChannelScopePrivate, Command: "developer", Text: "fleet"},
			},
		}}},
	}
	bridge, err := NewChatBridge(client, UnimplementedDeskChatFacade{}, ChatBridgeConfig{
		PluginID:      DefaultTelegramPluginID,
		Policy:        plugins.IngressPolicy{AllowedUsers: map[string]bool{"42": true}, AllowedChannelID: "42", AllowRemoteDecisions: true},
		RedactionMode: pluginapi.NotifyRedactionSummary,
	})
	if err != nil {
		t.Fatalf("NewChatBridge: %v", err)
	}
	if n, err := bridge.PollOnce(t.Context()); err != nil || n != 0 {
		t.Fatalf("PollOnce(unsupported actions) = (%d, %v), want (0, nil)", n, err)
	}
	if len(client.replies) != 1 || !strings.Contains(client.replies[0].Text, "Ошибка:") {
		t.Fatalf("expected error fallback reply, got %+v", client.replies)
	}
	if errors.Is(nil, ErrChatActionUnsupported) {
		t.Fatal("unreachable")
	}
}
