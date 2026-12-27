package plugindesk

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"go.uber.org/goleak"

	"vernier/internal/plugins"
	"vernier/pkg/pluginapi"
)

type fakeDeveloperDeskActions struct {
	mu           sync.Mutex
	prompts      []string
	fleetRep     TelegramDeveloperFleetReport
	logsRep      TelegramDeveloperLogsReport
	logsTargets  []string
	doctorRep    TelegramDeveloperDoctorReport
	gitRep       TelegramDeveloperGitReport
	breakerRep   TelegramDeveloperBreakerReport
	breakerCalls int
	retryRep     TelegramDeveloperRetryReport
	retryTargets []string
	auditRep     TelegramDeveloperPruneAudit
	pruneRep     TelegramDeveloperPruneResult
	pruneCalls   int
}

func (f *fakeDeveloperDeskActions) SendCoordinatorPrompt(_ context.Context, text string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.prompts = append(f.prompts, text)
	return "ok", nil
}
func (f *fakeDeveloperDeskActions) AnswerQuestion(_ context.Context, _, _, _ string) (string, error) {
	return "ok", nil
}
func (f *fakeDeveloperDeskActions) GetShiftStatus(_ context.Context) (string, error) {
	return "ok", nil
}
func (f *fakeDeveloperDeskActions) StopTaskRun(_ context.Context, _ string) (string, error) {
	return "ok", nil
}
func (f *fakeDeveloperDeskActions) DecideReview(_ context.Context, _, _ int64, _, _ string) (string, error) {
	return "ok", nil
}
func (f *fakeDeveloperDeskActions) GetDeveloperFleet(_ context.Context) (TelegramDeveloperFleetReport, error) {
	return f.fleetRep, nil
}
func (f *fakeDeveloperDeskActions) GetDeveloperLogs(_ context.Context, target string, _ int) (TelegramDeveloperLogsReport, error) {
	f.mu.Lock()
	f.logsTargets = append(f.logsTargets, target)
	f.mu.Unlock()
	return f.logsRep, nil
}
func (f *fakeDeveloperDeskActions) GetDeveloperDoctor(_ context.Context) (TelegramDeveloperDoctorReport, error) {
	return f.doctorRep, nil
}
func (f *fakeDeveloperDeskActions) GetDeveloperGit(_ context.Context) (TelegramDeveloperGitReport, error) {
	return f.gitRep, nil
}
func (f *fakeDeveloperDeskActions) ResetCoordinatorBreaker(_ context.Context) (TelegramDeveloperBreakerReport, error) {
	f.mu.Lock()
	f.breakerCalls++
	f.mu.Unlock()
	return f.breakerRep, nil
}
func (f *fakeDeveloperDeskActions) RetryDeveloperDispatches(_ context.Context, target string) (TelegramDeveloperRetryReport, error) {
	f.mu.Lock()
	f.retryTargets = append(f.retryTargets, target)
	f.mu.Unlock()
	return f.retryRep, nil
}
func (f *fakeDeveloperDeskActions) AuditDeveloperWorktrees(_ context.Context) (TelegramDeveloperPruneAudit, error) {
	return f.auditRep, nil
}
func (f *fakeDeveloperDeskActions) PruneDeveloperWorktrees(_ context.Context) (TelegramDeveloperPruneResult, error) {
	f.mu.Lock()
	f.pruneCalls++
	f.mu.Unlock()
	return f.pruneRep, nil
}

type fakeDeveloperClient struct {
	mu      sync.Mutex
	events  []TelegramInboundEvent
	replies []TelegramReplyParams
	edits   []TelegramEditMessageParams
	notifs  []pluginapi.NotifySendParams
}

func (c *fakeDeveloperClient) PollOnce(_ context.Context, _ string, _ TelegramPollOnceParams) (TelegramPollOnceResult, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	evs := c.events
	c.events = nil
	return TelegramPollOnceResult{Events: evs}, nil
}
func (c *fakeDeveloperClient) Reply(_ context.Context, _ string, p TelegramReplyParams) (TelegramReplyResult, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.replies = append(c.replies, p)
	return TelegramReplyResult{MessageID: int64(len(c.replies) + 100)}, nil
}
func (c *fakeDeveloperClient) EditMessage(_ context.Context, _ string, p TelegramEditMessageParams) (TelegramEditMessageResult, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.edits = append(c.edits, p)
	return TelegramEditMessageResult{MessageID: p.MessageID}, nil
}
func (c *fakeDeveloperClient) SendNotification(_ context.Context, _ string, p pluginapi.NotifySendParams) (pluginapi.NotifySendResult, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.notifs = append(c.notifs, p)
	return pluginapi.NotifySendResult{Delivered: true, MessageID: "501"}, nil
}

func decodeStrictDevNotifyPayload(t *testing.T, raw []byte) telegramNotifySendPayload {
	t.Helper()
	var payload telegramNotifySendPayload
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&payload); err != nil {
		t.Fatalf("strict decode notify/send payload failed: %v (%s)", err, string(raw))
	}
	return payload
}

func TestTelegramDeveloperNotifyRichNormalAndDevMode(t *testing.T) {
	defer goleak.VerifyNone(t)
	ctx := t.Context()

	rpc := &capturingNotifyRPC{}
	client := NewRegistryTelegramClient(nil, rpc)
	bridge, err := NewTelegramBridge(client, &fakeDeveloperDeskActions{}, TelegramBridgeConfig{
		Policy:        plugins.IngressPolicy{AllowedUsers: map[string]bool{"10": true}, AllowedChannelID: "10", AllowRemoteDecisions: true},
		RedactionMode: pluginapi.NotifyRedactionSummary,
	})
	if err != nil {
		t.Fatalf("NewTelegramBridge: %v", err)
	}

	// 1. Normal mode (developer_mode=false) MUST include rich structured details (part, checks, sha, error_reason, details)
	// while NOT emitting developer_mode/run_id/dispatch_id/tree_sha attributes.
	richEvent := pluginapi.NotifyEvent{
		Kind: pluginapi.NotifyEventDecisionBlocked, Priority: pluginapi.NotifyPriorityP1,
		RiskLevel: pluginapi.NotifyRiskHigh, TaskKey: "VRN-1348", DedupeKey: "dev-normal-1",
		Title: "Проверка R2", Summary: "Сборка и тесты пройдены",
		StateDigest: "rev-14056",
		Attributes: map[string]string{
			"gate_level":   "A2",
			"review_id":    "88",
			"rev":          "14056",
			"chat_type":    "private",
			"part":         "R2",
			"checks":       "go test -race PASS (18/18)",
			"commit_sha":   "abcdef1234",
			"error_reason": "нет ошибок",
			"details":      "Изменено 7 файлов, покрытие 100%",
			"run_id":       "2764",
			"dispatch_id":  "912",
			"tree_sha":     "9bf34948",
			"error_code":   "E_TIMEOUT",
		},
	}
	if err := bridge.Notify(ctx, richEvent, "public"); err != nil {
		t.Fatalf("Notify normal mode: %v", err)
	}

	// 2. Private event MUST be hard-dropped fail-closed even in developer_mode=true.
	if err := bridge.SetDeveloperMode(ctx, true); err != nil {
		t.Fatalf("SetDeveloperMode(true): %v", err)
	}
	if err := bridge.Notify(ctx, richEvent, "private"); err != nil {
		t.Fatalf("Notify private: %v", err)
	}

	// 3. Developer mode (developer_mode=true) MUST include normal details PLUS developer_mode=true and tech fields.
	devEvent := richEvent
	devEvent.DedupeKey = "dev-enabled-2"
	if err := bridge.Notify(ctx, devEvent, "public"); err != nil {
		t.Fatalf("Notify dev mode: %v", err)
	}

	rpc.mu.Lock()
	payloads := append([][]byte(nil), rpc.payloads...)
	rpc.mu.Unlock()
	if len(payloads) != 2 {
		t.Fatalf("sent payloads = %d, want 2 (normal + dev; private dropped)", len(payloads))
	}

	normal := decodeStrictDevNotifyPayload(t, payloads[0])
	if normal.Part != "R2" || normal.Checks != "go test -race PASS (18/18)" || normal.CommitSHA != "abcdef1234" ||
		normal.ErrorReason != "нет ошибок" || normal.Details != "Изменено 7 файлов, покрытие 100%" {
		t.Fatalf("normal mode missing rich details: %+v", normal)
	}
	if len(normal.Attributes) != 0 {
		t.Fatalf("normal mode must not leak developer attributes, got: %+v", normal.Attributes)
	}

	dev := decodeStrictDevNotifyPayload(t, payloads[1])
	if dev.Part != "R2" || dev.CommitSHA != "abcdef1234" {
		t.Fatalf("dev mode missing normal details: %+v", dev)
	}
	if dev.Attributes["developer_mode"] != "true" || dev.Attributes["rev"] != "14056" ||
		dev.Attributes["run_id"] != "2764" || dev.Attributes["dispatch_id"] != "912" ||
		dev.Attributes["tree_sha"] != "9bf34948" || dev.Attributes["error_code"] != "E_TIMEOUT" {
		t.Fatalf("dev mode missing tech attributes: %+v", dev.Attributes)
	}
	if !strings.Contains(dev.ErrorReason, "E_TIMEOUT") {
		t.Fatalf("expected error_code appended to ErrorReason in dev mode, got %q", dev.ErrorReason)
	}

	// 4. metadata_only MUST strip ALL details and attributes even when developer_mode=true.
	metaRPC := &capturingNotifyRPC{}
	metaBridge, err := NewTelegramBridge(NewRegistryTelegramClient(nil, metaRPC), &fakeDeveloperDeskActions{}, TelegramBridgeConfig{
		Policy:        plugins.IngressPolicy{AllowedUsers: map[string]bool{"10": true}, AllowedChannelID: "10"},
		RedactionMode: pluginapi.NotifyRedactionMetadataOnly,
	})
	if err != nil {
		t.Fatalf("NewTelegramBridge(meta): %v", err)
	}
	_ = metaBridge.SetDeveloperMode(ctx, true)
	metaEv := richEvent
	metaEv.DedupeKey = "dev-meta-3"
	if err := metaBridge.Notify(ctx, metaEv, "public"); err != nil {
		t.Fatalf("Notify metadata_only: %v", err)
	}
	metaRPC.mu.Lock()
	metaPayloads := append([][]byte(nil), metaRPC.payloads...)
	metaRPC.mu.Unlock()
	if len(metaPayloads) != 1 {
		t.Fatalf("meta payloads = %d, want 1", len(metaPayloads))
	}
	metaDecoded := decodeStrictDevNotifyPayload(t, metaPayloads[0])
	if metaDecoded.Title != "" || metaDecoded.Summary != "" || metaDecoded.Part != "" ||
		metaDecoded.Checks != "" || metaDecoded.CommitSHA != "" || metaDecoded.ErrorReason != "" ||
		metaDecoded.Details != "" || len(metaDecoded.Attributes) != 0 {
		t.Fatalf("metadata_only leaked details: %+v", metaDecoded)
	}
}

func assertDeveloperPanelKeyboard(t *testing.T, markup any) {
	t.Helper()
	panelKB, ok := markup.(*TelegramInlineKeyboardMarkup)
	if !ok || panelKB == nil {
		t.Fatalf("expected panel inline keyboard on /developer, got %T", markup)
	}
	wantCB := map[string]bool{
		"dev:toggle": false, "dev:fleet": false, "dev:logs": false, "dev:doctor": false,
		"dev:git": false, "dev:breaker": false, "dev:retry": false, "dev:prune": false,
	}
	for _, row := range panelKB.InlineKeyboard {
		for _, btn := range row {
			if _, tracked := wantCB[btn.CallbackData]; tracked {
				wantCB[btn.CallbackData] = true
			}
		}
	}
	for cb, found := range wantCB {
		if !found {
			t.Fatalf("missing panel button %q in keyboard %+v", cb, panelKB)
		}
	}
}

func TestTelegramDeveloperModePersistenceAndChiefPrompt(t *testing.T) {
	pool := openTelegramStateTestPool(t)
	ctx := t.Context()

	store1, err := NewPGTelegramStateStore(pool, "proj-dev-persist", DefaultTelegramPluginID)
	if err != nil {
		t.Fatalf("NewPGTelegramStateStore(1): %v", err)
	}
	// Seed existing state to prove toggling developer_mode preserves PollOffset, CorrMap, and SeenDecisions.
	if _, err := store1.Save(ctx, TelegramBridgeState{
		PollOffset:    300,
		CorrMap:       map[string]TelegramCorrelationEntry{"777": {TaskKey: "VRN-1348", RecordedAtUnix: 1700000000}},
		SeenDecisions: map[string]int64{"55:1": 1700000001},
	}); err != nil {
		t.Fatalf("seed state: %v", err)
	}

	actions := &fakeDeveloperDeskActions{}
	client := &fakeDeveloperClient{}
	policy := plugins.IngressPolicy{
		AllowedUsers: map[string]bool{"42": true}, AllowedChannelID: "42",
		AllowRemoteDecisions: true, RequirePrivateChatForDecisions: true,
	}
	bridge1, err := NewTelegramBridge(client, actions, TelegramBridgeConfig{
		Policy: policy, StateStore: store1, RedactionMode: pluginapi.NotifyRedactionSummary,
	})
	if err != nil {
		t.Fatalf("NewTelegramBridge(1): %v", err)
	}
	if bridge1.DeveloperMode() {
		t.Fatal("developer_mode must default to false")
	}

	// 1. Open /developer panel (OFF) and send chat prompt (must NOT have engineer prefix yet).
	client.events = []TelegramInboundEvent{
		{Kind: "command", UpdateID: 1, MessageID: 10, UserID: "42", ChatID: "42", ChatType: "private", Command: "developer"},
		{Kind: "coordinator_chat", UpdateID: 2, MessageID: 11, UserID: "42", ChatID: "42", ChatType: "private", Text: "Что сломалось в миграции?"},
		{Kind: "command", UpdateID: 3, MessageID: 12, UserID: "42", ChatID: "42", ChatType: "private", Command: "developer", Action: "on", Text: "on"},
		{Kind: "coordinator_chat", UpdateID: 4, MessageID: 13, UserID: "42", ChatID: "42", ChatType: "private", Text: "Покажи первопричину ошибки"},
	}
	if n, err := bridge1.PollOnce(ctx); err != nil || n != 4 {
		t.Fatalf("PollOnce(1) = (%d, %v), want (4, nil)", n, err)
	}
	if !bridge1.DeveloperMode() {
		t.Fatal("expected developer_mode=true after /developer on")
	}
	if len(actions.prompts) != 2 {
		t.Fatalf("prompts = %d, want 2", len(actions.prompts))
	}
	if strings.Contains(actions.prompts[0], "Developer Mode") {
		t.Fatalf("normal mode prompt must not have engineer prefix: %q", actions.prompts[0])
	}
	if !strings.HasPrefix(actions.prompts[1], telegramDeveloperPromptPrefix) || !strings.Contains(actions.prompts[1], "Покажи первопричину ошибки") {
		t.Fatalf("developer_mode=true prompt missing engineer prefix: %q", actions.prompts[1])
	}
	// Verify /developer panel attached dev:* inline buttons matching R1.
	assertDeveloperPanelKeyboard(t, client.replies[0].ReplyMarkup)

	// 2. Simulate Desk restart with a fresh PGTelegramStateStore + TelegramBridge: developer_mode=true MUST persist!
	store2, err := NewPGTelegramStateStore(pool, "proj-dev-persist", DefaultTelegramPluginID)
	if err != nil {
		t.Fatalf("NewPGTelegramStateStore(2): %v", err)
	}
	persisted, err := store2.Load(ctx)
	if err != nil {
		t.Fatalf("store2.Load: %v", err)
	}
	if !persisted.DeveloperMode || persisted.PollOffset != 300 || persisted.CorrMap["777"].TaskKey != "VRN-1348" || persisted.SeenDecisions["55:1"] != 1700000001 {
		t.Fatalf("persisted state mismatch after developer_mode=on: %+v", persisted)
	}
	if _, leakedSentinel := persisted.SeenDecisions[telegramStateDeveloperModeKey]; leakedSentinel {
		t.Fatalf("internal developer_mode sentinel leaked into SeenDecisions: %+v", persisted.SeenDecisions)
	}

	client2 := &fakeDeveloperClient{}
	bridge2, err := NewTelegramBridge(client2, actions, TelegramBridgeConfig{
		Policy: policy, StateStore: store2, RedactionMode: pluginapi.NotifyRedactionSummary,
	})
	if err != nil {
		t.Fatalf("NewTelegramBridge(2): %v", err)
	}
	if !bridge2.DeveloperMode() {
		t.Fatal("expected developer_mode=true restored across restart")
	}

	// Toggle OFF via inline callback dev:toggle and verify edit-in-place + persistence.
	client2.events = []TelegramInboundEvent{
		{Kind: "command", UpdateID: 5, MessageID: 55, CallbackQueryID: "cb-1", CallbackData: "dev:toggle", UserID: "42", ChatID: "42", ChatType: "private", Command: "developer_action", Action: "toggle", Text: "toggle"},
	}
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
	if err != nil || reloaded.DeveloperMode {
		t.Fatalf("expected persisted DeveloperMode=false after toggle, got (%+v, %v)", reloaded, err)
	}
}

func newFixtureDeveloperActions() *fakeDeveloperDeskActions {
	return &fakeDeveloperDeskActions{
		fleetRep: TelegramDeveloperFleetReport{
			Mode: "armed", MaxParallel: 3, RunningCount: 1, QueuedCount: 1, WaveBudget: 10, WaveUsed: 4,
			Active:       []TelegramDeveloperDispatchItem{{ID: 10, TaskKey: "VRN-1348", PartKey: "R2", Status: "running", ProfileID: "codex"}},
			Queued:       []TelegramDeveloperDispatchItem{{ID: 11, TaskKey: "VRN-1349", PartKey: "R1", Status: "queued"}},
			RecentFailed: []TelegramDeveloperDispatchItem{{ID: 9, TaskKey: "VRN-1347", PartKey: "R1", Status: "failed", ErrorMessage: "exit status 1"}},
		},
		logsRep: TelegramDeveloperLogsReport{
			DispatchID: 42, TaskKey: "VRN-1348", PartKey: "R2", Status: "failed", Lines: "line1\nPASS ok",
		},
		doctorRep: TelegramDeveloperDoctorReport{
			Project: "vernier", DeskHealthy: true, PostgresOK: true, DiskFreeMB: 12345, DiskFreePct: 44.2,
			CoordinatorMode: "armed", BreakerOpen: false, ActiveRuns: 2,
			Plugins: []TelegramDeveloperPluginHealth{{ID: "vrn-plugin-telegram", Enabled: true, State: "healthy"}},
		},
		gitRep: TelegramDeveloperGitReport{
			Project: "vernier", ActiveBranch: "feat/vrn-1348-r2", TargetBranch: "main", Clean: false, DirtyFiles: 2,
			Commits: []TelegramDeveloperCommit{{ShortSHA: "7c00fd51", Subject: "feat(telegram): merge/reload", Age: "5 minutes ago"}},
		},
		breakerRep: TelegramDeveloperBreakerReport{Mode: "suggest", WasPaused: true, PreviousReason: "2 failures"},
		retryRep:   TelegramDeveloperRetryReport{Retried: []TelegramDeveloperDispatchItem{{ID: 50, TaskKey: "VRN-1348", PartKey: "R2", Status: "queued"}}},
		auditRep: TelegramDeveloperPruneAudit{
			Project: "vernier", TargetBranch: "main", ActiveCount: 1,
			SafeToPrune: []TelegramDeveloperWorktreeItem{{Path: "vrn-old-r1", Branch: "work/old", Reason: "merged"}},
		},
		pruneRep: TelegramDeveloperPruneResult{
			Project: "vernier", ActiveCount: 1,
			Pruned: []TelegramDeveloperWorktreeItem{{Path: "vrn-old-r1", Branch: "work/old"}},
		},
	}
}

func TestTelegramDeveloperConsoleActions(t *testing.T) {
	defer goleak.VerifyNone(t)
	ctx := t.Context()

	actions := newFixtureDeveloperActions()
	// Authorized private chat with allow_remote_decisions=true exercises every console action + prune confirmation.
	client := &fakeDeveloperClient{}
	bridge, err := NewTelegramBridge(client, actions, TelegramBridgeConfig{
		Policy:        plugins.IngressPolicy{AllowedUsers: map[string]bool{"42": true}, AllowedChannelID: "42", AllowRemoteDecisions: true, RequirePrivateChatForDecisions: true},
		RedactionMode: pluginapi.NotifyRedactionSummary,
	})
	if err != nil {
		t.Fatalf("NewTelegramBridge: %v", err)
	}
	client.events = []TelegramInboundEvent{
		{Kind: "command", UpdateID: 1, MessageID: 1, UserID: "42", ChatID: "42", ChatType: "private", Command: "developer", Action: "fleet", Text: "fleet"},
		{Kind: "command", UpdateID: 2, MessageID: 2, UserID: "42", ChatID: "42", ChatType: "private", Command: "developer", Action: "logs", Text: "logs 42"},
		{Kind: "command", UpdateID: 3, MessageID: 3, UserID: "42", ChatID: "42", ChatType: "private", Command: "developer", Action: "doctor", Text: "doctor"},
		{Kind: "command", UpdateID: 4, MessageID: 4, UserID: "42", ChatID: "42", ChatType: "private", Command: "developer", Action: "git", Text: "git"},
		{Kind: "command", UpdateID: 5, MessageID: 5, UserID: "42", ChatID: "42", ChatType: "private", Command: "developer", Action: "prune", Text: "prune"},
		{Kind: "command", UpdateID: 6, MessageID: 6, UserID: "42", ChatID: "42", ChatType: "private", Command: "developer_action", Action: "prune:cancel", Text: "prune:cancel"},
		{Kind: "command", UpdateID: 7, MessageID: 7, UserID: "42", ChatID: "42", ChatType: "private", Command: "developer_action", Action: "prune:confirm", Text: "prune:confirm"},
		{Kind: "command", UpdateID: 8, MessageID: 8, UserID: "42", ChatID: "42", ChatType: "private", Command: "developer_action", Action: "breaker", Text: "breaker"},
		{Kind: "command", UpdateID: 9, MessageID: 9, UserID: "42", ChatID: "42", ChatType: "private", Command: "developer", Action: "retry", Text: "retry 42"},
		{Kind: "command", UpdateID: 10, MessageID: 10, UserID: "42", ChatID: "42", ChatType: "private", Command: "help"},
	}
	if n, err := bridge.PollOnce(ctx); err != nil || n != 10 {
		t.Fatalf("PollOnce(all) = (%d, %v), want (10, nil)", n, err)
	}
	if !strings.Contains(client.replies[0].Text, "Wave: <code>4/10</code>") || !strings.Contains(client.replies[0].Text, "VRN-1348 R2") {
		t.Fatalf("unexpected fleet output: %s", client.replies[0].Text)
	}
	if len(actions.logsTargets) != 1 || actions.logsTargets[0] != "42" || !strings.Contains(client.replies[1].Text, "PASS ok") {
		t.Fatalf("unexpected logs output/target: targets=%v text=%s", actions.logsTargets, client.replies[1].Text)
	}
	if !strings.Contains(client.replies[2].Text, "12345 MB") || !strings.Contains(client.replies[2].Text, "vrn-plugin-telegram=healthy") {
		t.Fatalf("unexpected doctor output: %s", client.replies[2].Text)
	}
	if !strings.Contains(client.replies[3].Text, "7c00fd51") || !strings.Contains(client.replies[3].Text, "dirty (2)") {
		t.Fatalf("unexpected git output: %s", client.replies[3].Text)
	}
	pruneKB, ok := client.replies[4].ReplyMarkup.(*TelegramInlineKeyboardMarkup)
	if !ok || pruneKB == nil || len(pruneKB.InlineKeyboard) != 1 || pruneKB.InlineKeyboard[0][0].CallbackData != "dev:prune:confirm" || pruneKB.InlineKeyboard[0][1].CallbackData != "dev:prune:cancel" {
		t.Fatalf("unexpected prune confirm keyboard: %+v", client.replies[4].ReplyMarkup)
	}
	if !strings.Contains(client.replies[5].Text, "отменена") {
		t.Fatalf("unexpected prune cancel reply: %s", client.replies[5].Text)
	}
	if actions.pruneCalls != 1 || actions.breakerCalls != 1 || len(actions.retryTargets) != 1 || actions.retryTargets[0] != "42" {
		t.Fatalf("unexpected mutating calls: prune=%d breaker=%d retry=%v", actions.pruneCalls, actions.breakerCalls, actions.retryTargets)
	}
	if !strings.Contains(client.replies[9].Text, "/developer") {
		t.Fatalf("/help missing /developer: %s", client.replies[9].Text)
	}
}

func TestTelegramDeveloperConsoleSecurityGates(t *testing.T) {
	defer goleak.VerifyNone(t)
	ctx := t.Context()
	actions := newFixtureDeveloperActions()

	// 1. allow_remote_decisions=false MUST block breaker, retry, and prune:confirm while allowing read-only logs/prune audit (without confirm button).
	restrictedClient := &fakeDeveloperClient{}
	restrictedBridge, err := NewTelegramBridge(restrictedClient, actions, TelegramBridgeConfig{
		Policy:        plugins.IngressPolicy{AllowedUsers: map[string]bool{"42": true}, AllowedChannelID: "42", AllowRemoteDecisions: false},
		RedactionMode: pluginapi.NotifyRedactionMetadataOnly,
	})
	if err != nil {
		t.Fatalf("NewTelegramBridge(restricted): %v", err)
	}
	restrictedClient.events = []TelegramInboundEvent{
		{Kind: "command", UpdateID: 21, MessageID: 21, UserID: "42", ChatID: "42", ChatType: "private", Command: "developer", Action: "breaker", Text: "breaker"},
		{Kind: "command", UpdateID: 22, MessageID: 22, UserID: "42", ChatID: "42", ChatType: "private", Command: "developer", Action: "retry", Text: "retry"},
		{Kind: "command", UpdateID: 23, MessageID: 23, UserID: "42", ChatID: "42", ChatType: "private", Command: "developer_action", Action: "prune:confirm", Text: "prune:confirm"},
		{Kind: "command", UpdateID: 24, MessageID: 24, UserID: "42", ChatID: "42", ChatType: "private", Command: "developer", Action: "logs", Text: "logs"},
		{Kind: "command", UpdateID: 25, MessageID: 25, UserID: "42", ChatID: "42", ChatType: "private", Command: "developer", Action: "prune", Text: "prune"},
	}
	if n, err := restrictedBridge.PollOnce(ctx); err != nil || n != 2 {
		t.Fatalf("PollOnce(restricted) = (%d, %v), want (2, nil) only read-only logs + prune audit", n, err)
	}
	if actions.pruneCalls != 0 || actions.breakerCalls != 0 || len(actions.retryTargets) != 0 {
		t.Fatalf("mutating actions executed despite allow_remote_decisions=false! prune=%d breaker=%d retry=%v", actions.pruneCalls, actions.breakerCalls, actions.retryTargets)
	}
	if strings.Contains(restrictedClient.replies[3].Text, "PASS ok") {
		t.Fatalf("metadata_only leaked log content: %s", restrictedClient.replies[3].Text)
	}
	if restrictedClient.replies[4].ReplyMarkup != nil {
		t.Fatalf("prune audit must not attach confirm button when allow_remote_decisions=false")
	}

	// 2. Group chat MUST reject breaker/retry/prune:confirm even when allow_remote_decisions=true.
	groupClient := &fakeDeveloperClient{}
	groupBridge, err := NewTelegramBridge(groupClient, actions, TelegramBridgeConfig{
		Policy:        plugins.IngressPolicy{AllowedUsers: map[string]bool{"42": true}, AllowedChannelID: "-100999", AllowRemoteDecisions: true, RequirePrivateChatForDecisions: true},
		RedactionMode: pluginapi.NotifyRedactionSummary,
	})
	if err != nil {
		t.Fatalf("NewTelegramBridge(group): %v", err)
	}
	groupClient.events = []TelegramInboundEvent{
		{Kind: "command", UpdateID: 31, MessageID: 31, UserID: "42", ChatID: "-100999", ChatType: "group", Command: "developer", Action: "breaker", Text: "breaker"},
		{Kind: "command", UpdateID: 32, MessageID: 32, UserID: "42", ChatID: "-100999", ChatType: "group", Command: "developer", Action: "retry", Text: "retry"},
		{Kind: "command", UpdateID: 33, MessageID: 33, UserID: "42", ChatID: "-100999", ChatType: "group", Command: "developer_action", Action: "prune:confirm", Text: "prune:confirm"},
	}
	if n, err := groupBridge.PollOnce(ctx); err != nil || n != 0 {
		t.Fatalf("PollOnce(group) = (%d, %v), want (0, nil)", n, err)
	}
	if actions.pruneCalls != 0 || actions.breakerCalls != 0 || len(actions.retryTargets) != 0 {
		t.Fatalf("mutating actions executed in group chat! prune=%d breaker=%d retry=%v", actions.pruneCalls, actions.breakerCalls, actions.retryTargets)
	}

	// 3. Outbound secret filter MUST redact/block secret leakage from developer logs reply.
	secretActions := &fakeDeveloperDeskActions{
		logsRep: TelegramDeveloperLogsReport{
			DispatchID: 99, Status: "failed", Lines: "token=" + syntheticTestSecret(),
		},
	}
	secClient := &fakeDeveloperClient{}
	secBridge, err := NewTelegramBridge(secClient, secretActions, TelegramBridgeConfig{
		Policy:        plugins.IngressPolicy{AllowedUsers: map[string]bool{"42": true}, AllowedChannelID: "42", AllowRemoteDecisions: true},
		RedactionMode: pluginapi.NotifyRedactionSummary,
		Now:           func() time.Time { return time.Unix(1700000000, 0) },
	})
	if err != nil {
		t.Fatalf("NewTelegramBridge(secret): %v", err)
	}
	secClient.events = []TelegramInboundEvent{
		{Kind: "command", UpdateID: 41, MessageID: 41, UserID: "42", ChatID: "42", ChatType: "private", Command: "developer", Action: "logs", Text: "logs"},
	}
	if _, err := secBridge.PollOnce(ctx); err != nil {
		t.Fatalf("PollOnce(secret): %v", err)
	}
	if len(secClient.replies) != 1 || strings.Contains(secClient.replies[0].Text, syntheticTestSecret()) ||
		(!strings.Contains(secClient.replies[0].Text, "[REDACTED") && !strings.Contains(secClient.replies[0].Text, "фильтром безопасности")) {
		t.Fatalf("secret reply was not redacted or blocked: %+v", secClient.replies)
	}
}

func TestTelegramDeveloperParseInvalidTargetRejected(t *testing.T) {
	defer goleak.VerifyNone(t)
	_, _, err := parseDeveloperSubcommand(TelegramInboundEvent{Action: "logs", Text: "logs ../etc/passwd"}, pluginapi.IngressCommand{})
	if err == nil {
		t.Fatal("expected path traversal target to be rejected")
	}
	_, _, err = parseDeveloperSubcommand(TelegramInboundEvent{Action: "retry", Text: "retry --all"}, pluginapi.IngressCommand{})
	if err == nil {
		t.Fatal("expected flag-like target to be rejected")
	}
	if err := (*TelegramBridge)(nil).SetDeveloperMode(context.Background(), true); err == nil {
		t.Fatal("expected error for nil bridge SetDeveloperMode")
	}
	if (*TelegramBridge)(nil).DeveloperMode() {
		t.Fatal("nil bridge DeveloperMode must be false")
	}
	if err := (*PGTelegramStateStore)(nil).SetDeveloperMode(context.Background(), true); err == nil {
		t.Fatal("expected error for nil PGTelegramStateStore.SetDeveloperMode")
	}
}

func TestTelegramDeveloperUnsupportedActionsFallback(t *testing.T) {
	defer goleak.VerifyNone(t)
	client := &fakeDeveloperClient{}
	bridge, err := NewTelegramBridge(client, &fakeTelegramCardActions{}, TelegramBridgeConfig{
		Policy:        plugins.IngressPolicy{AllowedUsers: map[string]bool{"42": true}, AllowedChannelID: "42", AllowRemoteDecisions: true},
		RedactionMode: pluginapi.NotifyRedactionSummary,
	})
	if err != nil {
		t.Fatalf("NewTelegramBridge: %v", err)
	}
	client.events = []TelegramInboundEvent{
		{Kind: "command", UpdateID: 1, MessageID: 1, UserID: "42", ChatID: "42", ChatType: "private", Command: "developer", Action: "fleet", Text: "fleet"},
	}
	if n, err := bridge.PollOnce(t.Context()); err != nil || n != 0 {
		t.Fatalf("PollOnce(unsupported actions) = (%d, %v), want (0, nil)", n, err)
	}
	if len(client.replies) != 1 || !strings.Contains(client.replies[0].Text, "недоступен") {
		t.Fatalf("expected Russian unavailable message, got %+v", client.replies)
	}
	// Ensure error path preserves non-nil error check.
	if errors.Is(nil, errors.New("x")) {
		t.Fatal("unreachable")
	}
}
