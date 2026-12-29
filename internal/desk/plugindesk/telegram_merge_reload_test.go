package plugindesk

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"go.uber.org/goleak"

	"vernier/internal/plugins"
	"vernier/pkg/pluginapi"
)

type fakeChatMergeReloadFacade struct {
	fakeDeskChatFacade

	mrMu                sync.Mutex
	mergeList           ChatMergeList
	mergeListErr        error
	mergeTaskRes        ChatMergeResult
	mergeTaskErr        error
	mergeAllRes         ChatMergeResult
	mergeAllErr         error
	mergeTaskCalls      []string
	mergeTaskRevs       []int64
	mergeAllCalls       int
	reloadTarget        ChatReloadTarget
	reloadTargetErr     error
	reloadStartRes      ChatReloadResult
	reloadStartErr      error
	reloadStartCalls    int
	reloadFailureToFire *ChatReloadNotification
	pendingNotif        *ChatReloadNotification
	notifConsumed       bool
	notifCh             chan struct{}
}

func (f *fakeChatMergeReloadFacade) ListMerges(_ context.Context) (ChatMergeList, error) {
	f.mrMu.Lock()
	defer f.mrMu.Unlock()
	return f.mergeList, f.mergeListErr
}

func (f *fakeChatMergeReloadFacade) ExecuteMergeTask(_ context.Context, taskKey string, rev int64) (ChatMergeResult, error) {
	f.mrMu.Lock()
	defer f.mrMu.Unlock()
	f.mergeTaskCalls = append(f.mergeTaskCalls, taskKey)
	f.mergeTaskRevs = append(f.mergeTaskRevs, rev)
	return f.mergeTaskRes, f.mergeTaskErr
}

func (f *fakeChatMergeReloadFacade) ExecuteMergeAll(_ context.Context, _ int64) (ChatMergeResult, error) {
	f.mrMu.Lock()
	defer f.mrMu.Unlock()
	f.mergeAllCalls++
	return f.mergeAllRes, f.mergeAllErr
}

func (f *fakeChatMergeReloadFacade) InspectReloadTarget(_ context.Context) (ChatReloadTarget, error) {
	f.mrMu.Lock()
	defer f.mrMu.Unlock()
	return f.reloadTarget, f.reloadTargetErr
}

func (f *fakeChatMergeReloadFacade) StartProjectReload(_ context.Context, onFailure func(ChatReloadNotification)) (ChatReloadResult, error) {
	f.mrMu.Lock()
	f.reloadStartCalls++
	res, err := f.reloadStartRes, f.reloadStartErr
	failNotif := f.reloadFailureToFire
	f.mrMu.Unlock()
	if err == nil && failNotif != nil && onFailure != nil {
		onFailure(*failNotif)
	}
	return res, err
}

func (f *fakeChatMergeReloadFacade) ConsumeReloadNotification(_ context.Context) (*ChatReloadNotification, error) {
	f.mrMu.Lock()
	defer f.mrMu.Unlock()
	if f.notifConsumed || f.pendingNotif == nil {
		return nil, nil
	}
	f.notifConsumed = true
	cp := *f.pendingNotif
	if f.notifCh != nil {
		close(f.notifCh)
	}
	return &cp, nil
}

func extractInlineButtons(t *testing.T, rows [][]pluginapi.ChatButton) [][]pluginapi.ChatButton {
	t.Helper()
	if len(rows) == 0 {
		t.Fatalf("expected non-empty semantic chat buttons, got %v", rows)
	}
	return rows
}

func TestTelegramMergeListAndExecuteSingleBatchAndReloadButton(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreCurrent())
	ctx := context.Background()

	client := &fakeChatPluginClient{
		batches: []fakeChatPollBatch{{res: pluginapi.ChatPollOnceResult{
			NextCursor: "910",
			Events: []pluginapi.ChatInboundEvent{
				{Kind: pluginapi.ChatEventKindCommand, EventID: "901", MessageID: "11", UserID: "42", ChannelID: "42", ChannelScope: pluginapi.ChatChannelScopePrivate, Command: "merge"},
				{Kind: pluginapi.ChatEventKindAction, EventID: "902", MessageID: "12", ActionEventID: "a902", ActionData: "m:VRN-101:77", UserID: "42", ChannelID: "42", ChannelScope: pluginapi.ChatChannelScopePrivate},
				{Kind: pluginapi.ChatEventKindAction, EventID: "903", MessageID: "13", ActionEventID: "a903", ActionData: "m:all", UserID: "42", ChannelID: "42", ChannelScope: pluginapi.ChatChannelScopePrivate},
			},
		}}},
	}
	facade := &fakeChatMergeReloadFacade{
		mergeList: ChatMergeList{
			Project: "vernier",
			Rev:     77,
			Ready: []ChatMergeItem{
				{TaskKey: "VRN-101", Title: "Первая задача", Target: "main", CanMerge: true, MergeMode: "fast_forward", Rev: 77},
				{TaskKey: "VRN-102", Title: "Вторая задача", Target: "main", CanMerge: true, MergeMode: "three_way", Rev: 77},
			},
			Blocked: []ChatMergeItem{
				{TaskKey: "VRN-103", Title: "Конфликт", Target: "main", CanMerge: false, MergeBlocked: "грязное рабочее дерево"},
			},
			Reloadable: true,
		},
		mergeTaskRes: ChatMergeResult{
			Project: "vernier", Target: "main", MergedTasks: []string{"VRN-101"}, MergedCount: 1,
			Mode: "fast_forward", Verified: true, Rev: 78, Reloadable: true,
		},
		mergeAllRes: ChatMergeResult{
			Project: "vernier", Target: "main", MergedTasks: []string{"VRN-101", "VRN-102"}, MergedCount: 2,
			Mode: "three_way", Verified: true, Rev: 79, Reloadable: false,
		},
	}
	bridge := newTestChatBridgeCustom(t, client, facade, plugins.IngressPolicy{
		AllowedUsers: map[string]bool{"42": true}, AllowedChannelID: "42", AllowRemoteDecisions: true,
	}, pluginapi.NotifyRedactionSummary)

	n, err := bridge.PollOnce(ctx)
	if err != nil || n != 3 {
		t.Fatalf("PollOnce = (%d, %v), want (3, nil)", n, err)
	}
	if len(client.replies) != 3 {
		t.Fatalf("replies = %d, want 3", len(client.replies))
	}
	if !strings.Contains(client.replies[0].Text, "VRN-101") || !strings.Contains(client.replies[0].Text, "VRN-103") || !strings.Contains(client.replies[0].Text, "грязное рабочее дерево") {
		t.Fatalf("unexpected /merge list text: %s", client.replies[0].Text)
	}
	rows0 := extractInlineButtons(t, client.replies[0].Buttons)
	if len(rows0) != 3 || rows0[0][0].ActionData != "m:VRN-101:77" || rows0[1][0].ActionData != "m:VRN-102:77" || rows0[2][0].ActionData != "m:all" {
		t.Fatalf("unexpected /merge buttons: %+v", rows0)
	}
	if !strings.Contains(rows0[2][0].Label, "Слить все (2)") {
		t.Fatalf("batch button label = %q, want Слить все (2)", rows0[2][0].Label)
	}
	if !strings.Contains(client.replies[1].Text, "VRN-101") || !strings.Contains(client.replies[1].Text, "A4-слияние выполнено") {
		t.Fatalf("unexpected single merge reply: %s", client.replies[1].Text)
	}
	rows1 := extractInlineButtons(t, client.replies[1].Buttons)
	if len(rows1) != 1 || rows1[0][0].ActionData != "rel:confirm" || !strings.Contains(rows1[0][0].Label, "Пересобрать и перезапустить vernier") {
		t.Fatalf("unexpected post-merge reload button: %+v", rows1)
	}
	if !strings.Contains(client.replies[2].Text, "Пакетное A4-слияние выполнено (2)") || len(client.replies[2].Buttons) != 0 {
		t.Fatalf("unexpected batch merge reply: text=%q buttons=%+v", client.replies[2].Text, client.replies[2].Buttons)
	}
	if len(facade.mergeTaskCalls) != 1 || facade.mergeTaskCalls[0] != "VRN-101" || facade.mergeTaskRevs[0] != 77 || facade.mergeAllCalls != 1 {
		t.Fatalf("unexpected action calls: task=%v revs=%v all=%d", facade.mergeTaskCalls, facade.mergeTaskRevs, facade.mergeAllCalls)
	}
}

func TestTelegramMergeAndReloadFailClosedOnPolicyAndGroupChat(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreCurrent())
	ctx := context.Background()

	clientOff := &fakeChatPluginClient{
		batches: []fakeChatPollBatch{{res: pluginapi.ChatPollOnceResult{
			NextCursor: "1005",
			Events: []pluginapi.ChatInboundEvent{
				{Kind: pluginapi.ChatEventKindCommand, EventID: "1001", MessageID: "21", UserID: "42", ChannelID: "42", ChannelScope: pluginapi.ChatChannelScopePrivate, Command: "merge"},
				{Kind: pluginapi.ChatEventKindCommand, EventID: "1002", MessageID: "22", UserID: "42", ChannelID: "42", ChannelScope: pluginapi.ChatChannelScopePrivate, Command: "merge", TaskKey: "VRN-1", Text: "VRN-1"},
				{Kind: pluginapi.ChatEventKindAction, EventID: "1003", MessageID: "23", ActionEventID: "a1003", ActionData: "m:all", UserID: "42", ChannelID: "42", ChannelScope: pluginapi.ChatChannelScopePrivate},
				{Kind: pluginapi.ChatEventKindCommand, EventID: "1004", MessageID: "24", UserID: "42", ChannelID: "42", ChannelScope: pluginapi.ChatChannelScopePrivate, Command: "reload"},
				{Kind: pluginapi.ChatEventKindAction, EventID: "1005", MessageID: "25", ActionEventID: "a1005", ActionData: "rel:confirm", UserID: "42", ChannelID: "42", ChannelScope: pluginapi.ChatChannelScopePrivate},
			},
		}}},
	}
	facadeOff := &fakeChatMergeReloadFacade{
		mergeList:    ChatMergeList{Project: "vernier", Rev: 10, Ready: []ChatMergeItem{{TaskKey: "VRN-1", CanMerge: true, Rev: 10}}},
		reloadTarget: ChatReloadTarget{Project: "vernier", RepoPath: "/repo/vernier", Configured: true},
	}
	bridgeOff := newTestChatBridgeCustom(t, clientOff, facadeOff, plugins.IngressPolicy{
		AllowedUsers: map[string]bool{"42": true}, AllowedChannelID: "42", AllowRemoteDecisions: false,
	}, pluginapi.NotifyRedactionSummary)

	n, err := bridgeOff.PollOnce(ctx)
	if err != nil || n != 1 {
		t.Fatalf("PollOnce(remote=off) = (%d, %v), want (1, nil) only read-only /merge list", n, err)
	}
	if len(clientOff.replies) != 1 {
		t.Fatalf("repliesOff = %d, want 1 (only read-only /merge list; forbidden actions silent fail-closed)", len(clientOff.replies))
	}
	if len(clientOff.replies[0].Buttons) != 0 {
		t.Fatalf("/merge list must hide buttons when remote decisions disabled: %+v", clientOff.replies[0].Buttons)
	}
	if len(clientOff.acks) != 2 || clientOff.acks[0].Accepted || clientOff.acks[1].Accepted {
		t.Fatalf("expected 2 rejected acks for disabled remote actions, got %+v", clientOff.acks)
	}
	if len(facadeOff.mergeTaskCalls) != 0 || facadeOff.mergeAllCalls != 0 || facadeOff.reloadStartCalls != 0 {
		t.Fatalf("disabled remote decisions must never execute merge or reload")
	}

	clientGrp := &fakeChatPluginClient{
		batches: []fakeChatPollBatch{{res: pluginapi.ChatPollOnceResult{
			NextCursor: "1012",
			Events: []pluginapi.ChatInboundEvent{
				{Kind: pluginapi.ChatEventKindCommand, EventID: "1010", MessageID: "31", UserID: "42", ChannelID: "-10042", ChannelScope: pluginapi.ChatChannelScopeGroup, Command: "merge", TaskKey: "VRN-1", Text: "VRN-1"},
				{Kind: pluginapi.ChatEventKindAction, EventID: "1011", MessageID: "32", ActionEventID: "a1011", ActionData: "rel:confirm", UserID: "42", ChannelID: "-10042", ChannelScope: pluginapi.ChatChannelScopeGroup},
			},
		}}},
	}
	facadeGrp := &fakeChatMergeReloadFacade{}
	bridgeGrp := newTestChatBridgeCustom(t, clientGrp, facadeGrp, plugins.IngressPolicy{
		AllowedUsers: map[string]bool{"42": true}, AllowedChannelID: "-10042", AllowRemoteDecisions: true,
	}, pluginapi.NotifyRedactionSummary)

	n, err = bridgeGrp.PollOnce(ctx)
	if err != nil || n != 0 {
		t.Fatalf("PollOnce(group) = (%d, %v), want (0, nil)", n, err)
	}
	if len(clientGrp.replies) != 0 {
		t.Fatalf("repliesGrp = %d, want 0 fail-closed in group chat", len(clientGrp.replies))
	}
	if len(clientGrp.acks) != 1 || clientGrp.acks[0].Accepted {
		t.Fatalf("expected rejected ack in group chat, got %+v", clientGrp.acks)
	}
}

func TestTelegramMergePendingButtonsAndErrorDiagnostic(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreCurrent())
	ctx := context.Background()

	client := &fakeChatPluginClient{
		batches: []fakeChatPollBatch{{res: pluginapi.ChatPollOnceResult{
			NextCursor: "1105",
			Events: []pluginapi.ChatInboundEvent{
				{Kind: pluginapi.ChatEventKindCommand, EventID: "1101", MessageID: "41", UserID: "42", ChannelID: "42", ChannelScope: pluginapi.ChatChannelScopePrivate, Command: "pending"},
				{Kind: pluginapi.ChatEventKindCommand, EventID: "1102", MessageID: "42", UserID: "42", ChannelID: "42", ChannelScope: pluginapi.ChatChannelScopePrivate, Command: "merge", TaskKey: "VRN-77", Text: "VRN-77"},
			},
		}}},
	}
	facade := &fakeChatMergeReloadFacade{
		fakeDeskChatFacade: fakeDeskChatFacade{
			pendingItems: []ChatPendingItem{
				{GateLevel: "A4", Kind: "merge", TaskKey: "VRN-77", Title: "Готова к слиянию", Rev: 55, Confidentiality: "public"},
			},
		},
		mergeList:    ChatMergeList{Project: "vernier", Rev: 55, Ready: []ChatMergeItem{{TaskKey: "VRN-77", CanMerge: true, Rev: 55}}},
		mergeTaskErr: errors.New("слияние VRN-77 заблокировано: конфликт в api.go"),
	}
	bridge := newTestChatBridgeCustom(t, client, facade, plugins.IngressPolicy{
		AllowedUsers: map[string]bool{"42": true}, AllowedChannelID: "42", AllowRemoteDecisions: true,
	}, pluginapi.NotifyRedactionSummary)

	if _, err := bridge.PollOnce(ctx); err != nil {
		t.Fatalf("PollOnce: %v", err)
	}
	if len(client.replies) != 2 {
		t.Fatalf("replies = %d, want 2", len(client.replies))
	}
	if !strings.Contains(client.replies[0].Text, "Слияния (A4)") {
		t.Fatalf("/pending missing A4 section: %s", client.replies[0].Text)
	}
	rows := extractInlineButtons(t, client.replies[0].Buttons)
	if len(rows) != 2 || rows[0][0].ActionData != "m:VRN-77:55" || rows[1][0].ActionData != "m:all" {
		t.Fatalf("/pending merge buttons mismatch: %+v", rows)
	}
	if !strings.Contains(client.replies[1].Text, "конфликт в api.go") {
		t.Fatalf("merge error reply must surface honest Russian diagnostic, got: %q", client.replies[1].Text)
	}
}

func TestTelegramReloadConfirmCancelAsyncFailureAndStartNotification(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreCurrent())
	ctx := context.Background()

	notifDone := make(chan struct{})
	client := &chatCmdTestClient{
		replyNotify: make(chan int, 16),
		fakeChatPluginClient: fakeChatPluginClient{
			batches: []fakeChatPollBatch{{res: pluginapi.ChatPollOnceResult{
				NextCursor: "1210",
				Events: []pluginapi.ChatInboundEvent{
					{Kind: pluginapi.ChatEventKindCommand, EventID: "1201", MessageID: "51", UserID: "42", ChannelID: "42", ChannelScope: pluginapi.ChatChannelScopePrivate, Command: "reload"},
					{Kind: pluginapi.ChatEventKindAction, EventID: "1202", MessageID: "52", ActionEventID: "a1202", ActionData: "rel:cancel", UserID: "42", ChannelID: "42", ChannelScope: pluginapi.ChatChannelScopePrivate},
					{Kind: pluginapi.ChatEventKindAction, EventID: "1203", MessageID: "53", ActionEventID: "a1203", ActionData: "rel:confirm", UserID: "42", ChannelID: "42", ChannelScope: pluginapi.ChatChannelScopePrivate},
				},
			}}},
		},
	}
	facade := &fakeChatMergeReloadFacade{
		reloadTarget: ChatReloadTarget{
			Project: "vernier", RepoPath: "/workspace/vernier", Branch: "main", ShortSHA: "2b83674",
			Strategy: "sync_app", Configured: true, ActiveRuns: 2,
			ActiveRunLines: []string{"VRN-1343 R2 (run #2740)", "VRN-1344 R3 (run #2728)"},
		},
		reloadStartRes: ChatReloadResult{Project: "vernier", RepoPath: "/workspace/vernier", Branch: "main", ShortSHA: "2b83674", Strategy: "sync_app"},
		reloadFailureToFire: &ChatReloadNotification{
			Project: "vernier", Branch: "main", ShortSHA: "2b83674", Success: false, Detail: "go build failed: syntax error",
		},
		pendingNotif: &ChatReloadNotification{
			Project: "vernier", Branch: "main", ShortSHA: "9a8b7c6", Success: true,
		},
		notifCh: notifDone,
	}
	bridge := newTestChatBridgeCustom(t, client, facade, plugins.IngressPolicy{
		AllowedUsers: map[string]bool{"42": true}, AllowedChannelID: "42", AllowRemoteDecisions: true,
	}, pluginapi.NotifyRedactionSummary)

	bridge.Start(ctx)
	select {
	case <-notifDone:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for ConsumeReloadNotification on Start")
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if len(client.snapshotReplies()) >= 5 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if err := bridge.Stop(ctx); err != nil {
		t.Fatalf("bridge.Stop: %v", err)
	}

	replies := client.snapshotReplies()
	if len(replies) < 5 {
		t.Fatalf("replies = %d, want >= 5; got %+v", len(replies), replies)
	}
	joined := make([]string, 0, len(replies))
	for _, r := range replies {
		joined = append(joined, r.Text)
	}
	allText := strings.Join(joined, "\n---\n")
	for _, want := range []string{
		"перезапущен",
		"main@9a8b7c6",
		"vernier · /workspace/vernier · main@2b83674",
		"активных запусков: 2",
		"VRN-1343 R2 (run #2740)",
		"Перезапуск отменён.",
		"Запускаю пересборку vernier",
		"Ошибка пересборки",
		"go build failed: syntax error",
	} {
		if !strings.Contains(allText, want) {
			t.Fatalf("expected %q in replies:\n%s", want, allText)
		}
	}
	foundReloadKB := false
	for _, r := range replies {
		if len(r.Buttons) == 1 && len(r.Buttons[0]) == 2 && r.Buttons[0][0].ActionData == "rel:confirm" && r.Buttons[0][1].ActionData == "rel:cancel" {
			foundReloadKB = true
		}
	}
	if !foundReloadKB {
		t.Fatalf("missing rel:confirm / rel:cancel buttons in /reload confirmation")
	}
}
