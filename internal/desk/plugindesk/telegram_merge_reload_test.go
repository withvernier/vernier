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

type fakeMergeReloadActions struct {
	fakeTelegramExtendedActions

	mu                  sync.Mutex
	mergeList           TelegramMergeList
	mergeListErr        error
	mergeTaskRes        TelegramMergeResult
	mergeTaskErr        error
	mergeAllRes         TelegramMergeResult
	mergeAllErr         error
	mergeTaskCalls      []string
	mergeTaskRevs       []int64
	mergeAllCalls       int
	reloadTarget        TelegramReloadTarget
	reloadTargetErr     error
	reloadStartRes      TelegramReloadResult
	reloadStartErr      error
	reloadStartCalls    int
	reloadFailureToFire *TelegramReloadNotification
	pendingNotif        *TelegramReloadNotification
	notifConsumed       bool
	notifCh             chan struct{}
}

func (a *fakeMergeReloadActions) ListMerges(_ context.Context) (TelegramMergeList, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.mergeList, a.mergeListErr
}

func (a *fakeMergeReloadActions) ExecuteMergeTask(_ context.Context, taskKey string, rev int64) (TelegramMergeResult, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.mergeTaskCalls = append(a.mergeTaskCalls, taskKey)
	a.mergeTaskRevs = append(a.mergeTaskRevs, rev)
	return a.mergeTaskRes, a.mergeTaskErr
}

func (a *fakeMergeReloadActions) ExecuteMergeAll(_ context.Context, _ int64) (TelegramMergeResult, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.mergeAllCalls++
	return a.mergeAllRes, a.mergeAllErr
}

func (a *fakeMergeReloadActions) InspectReloadTarget(_ context.Context) (TelegramReloadTarget, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.reloadTarget, a.reloadTargetErr
}

func (a *fakeMergeReloadActions) StartProjectReload(_ context.Context, onFailure func(TelegramReloadNotification)) (TelegramReloadResult, error) {
	a.mu.Lock()
	a.reloadStartCalls++
	res, err := a.reloadStartRes, a.reloadStartErr
	failNotif := a.reloadFailureToFire
	a.mu.Unlock()
	if err == nil && failNotif != nil && onFailure != nil {
		onFailure(*failNotif)
	}
	return res, err
}

func (a *fakeMergeReloadActions) ConsumeReloadNotification(_ context.Context) (*TelegramReloadNotification, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.notifConsumed || a.pendingNotif == nil {
		return nil, nil
	}
	a.notifConsumed = true
	cp := *a.pendingNotif
	if a.notifCh != nil {
		close(a.notifCh)
	}
	return &cp, nil
}

func extractInlineButtons(t *testing.T, raw any) [][]TelegramInlineButton {
	t.Helper()
	kb, ok := raw.(*TelegramInlineKeyboardMarkup)
	if !ok || kb == nil {
		t.Fatalf("expected *TelegramInlineKeyboardMarkup, got %T (%v)", raw, raw)
	}
	return kb.InlineKeyboard
}

func TestTelegramMergeListAndExecuteSingleBatchAndReloadButton(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreCurrent())
	ctx := context.Background()

	client := &fakeTelegramPluginClient{
		batches: []fakeTelegramPollBatch{{res: TelegramPollOnceResult{
			NextOffset: 910,
			Events: []TelegramInboundEvent{
				{Kind: "command", UpdateID: 901, MessageID: 11, UserID: "42", ChatID: "42", ChatType: "private", Command: "merge"},
				{Kind: "command", UpdateID: 902, MessageID: 12, UserID: "42", ChatID: "42", ChatType: "private", Command: "merge_action", Action: "single", TaskKey: "VRN-101", Text: "VRN-101", Rev: 77},
				{Kind: "command", UpdateID: 903, MessageID: 13, UserID: "42", ChatID: "42", ChatType: "private", Command: "merge_action", Action: "all", Text: "all"},
			},
		}}},
	}
	actions := &fakeMergeReloadActions{
		mergeList: TelegramMergeList{
			Project: "vernier",
			Rev:     77,
			Ready: []TelegramMergeItem{
				{TaskKey: "VRN-101", Title: "Первая задача", Target: "main", CanMerge: true, MergeMode: "fast_forward", Rev: 77},
				{TaskKey: "VRN-102", Title: "Вторая задача", Target: "main", CanMerge: true, MergeMode: "three_way", Rev: 77},
			},
			Blocked: []TelegramMergeItem{
				{TaskKey: "VRN-103", Title: "Конфликт", Target: "main", CanMerge: false, MergeBlocked: "грязное рабочее дерево"},
			},
			Reloadable: true,
		},
		mergeTaskRes: TelegramMergeResult{
			Project:     "vernier",
			Target:      "main",
			MergedTasks: []string{"VRN-101"},
			MergedCount: 1,
			Mode:        "fast_forward",
			Verified:    true,
			Rev:         78,
			Reloadable:  true,
		},
		mergeAllRes: TelegramMergeResult{
			Project:     "vernier",
			Target:      "main",
			MergedTasks: []string{"VRN-101", "VRN-102"},
			MergedCount: 2,
			Mode:        "three_way",
			Verified:    true,
			Rev:         79,
			Reloadable:  false,
		},
	}
	bridge := newTestTelegramBridge(t, client, actions, plugins.IngressPolicy{
		AllowedUsers:         map[string]bool{"42": true},
		AllowedChannelID:     "42",
		AllowRemoteDecisions: true,
	}, pluginapi.NotifyRedactionSummary)

	n, err := bridge.PollOnce(ctx)
	if err != nil || n != 3 {
		t.Fatalf("PollOnce = (%d, %v), want (3, nil)", n, err)
	}
	replies, _, _ := client.snapshot()
	if len(replies) != 3 {
		t.Fatalf("replies = %d, want 3", len(replies))
	}
	// 1. /merge lists ready + blocked and attaches m:VRN-101:77, m:VRN-102:77, m:all buttons.
	if !strings.Contains(replies[0].Text, "VRN-101") || !strings.Contains(replies[0].Text, "VRN-103") || !strings.Contains(replies[0].Text, "грязное рабочее дерево") {
		t.Fatalf("unexpected /merge list text: %s", replies[0].Text)
	}
	rows0 := extractInlineButtons(t, replies[0].ReplyMarkup)
	if len(rows0) != 3 || rows0[0][0].CallbackData != "m:VRN-101:77" || rows0[1][0].CallbackData != "m:VRN-102:77" || rows0[2][0].CallbackData != "m:all" {
		t.Fatalf("unexpected /merge buttons: %+v", rows0)
	}
	if !strings.Contains(rows0[2][0].Text, "Слить все (2)") {
		t.Fatalf("batch button label = %q, want Слить все (2)", rows0[2][0].Text)
	}

	// 2. Single merge success attaches 1-tap reload button for reloadable project.
	if !strings.Contains(replies[1].Text, "VRN-101") || !strings.Contains(replies[1].Text, "A4-слияние выполнено") {
		t.Fatalf("unexpected single merge reply: %s", replies[1].Text)
	}
	rows1 := extractInlineButtons(t, replies[1].ReplyMarkup)
	if len(rows1) != 1 || rows1[0][0].CallbackData != "rel:confirm" || !strings.Contains(rows1[0][0].Text, "Пересобрать и перезапустить vernier") {
		t.Fatalf("unexpected post-merge reload button: %+v", rows1)
	}

	// 3. Batch merge with Reloadable=false omits reload button.
	if !strings.Contains(replies[2].Text, "Пакетное A4-слияние выполнено (2)") || replies[2].ReplyMarkup != nil {
		t.Fatalf("unexpected batch merge reply: text=%q markup=%v", replies[2].Text, replies[2].ReplyMarkup)
	}
	if len(actions.mergeTaskCalls) != 1 || actions.mergeTaskCalls[0] != "VRN-101" || actions.mergeTaskRevs[0] != 77 || actions.mergeAllCalls != 1 {
		t.Fatalf("unexpected action calls: task=%v revs=%v all=%d", actions.mergeTaskCalls, actions.mergeTaskRevs, actions.mergeAllCalls)
	}
}

func TestTelegramMergeAndReloadFailClosedOnPolicyAndGroupChat(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreCurrent())
	ctx := context.Background()

	// Case 1: allow_remote_decisions=false -> /merge VRN-1, /merge all, m:..., /reload, rel:confirm all rejected with Russian message; /merge list shows no buttons.
	clientOff := &fakeTelegramPluginClient{
		batches: []fakeTelegramPollBatch{{res: TelegramPollOnceResult{
			NextOffset: 1005,
			Events: []TelegramInboundEvent{
				{Kind: "command", UpdateID: 1001, MessageID: 21, UserID: "42", ChatID: "42", ChatType: "private", Command: "merge"},
				{Kind: "command", UpdateID: 1002, MessageID: 22, UserID: "42", ChatID: "42", ChatType: "private", Command: "merge", TaskKey: "VRN-1", Text: "VRN-1"},
				{Kind: "command", UpdateID: 1003, MessageID: 23, UserID: "42", ChatID: "42", ChatType: "private", Command: "merge_action", Action: "all", Text: "all"},
				{Kind: "command", UpdateID: 1004, MessageID: 24, UserID: "42", ChatID: "42", ChatType: "private", Command: "reload"},
				{Kind: "command", UpdateID: 1005, MessageID: 25, UserID: "42", ChatID: "42", ChatType: "private", Command: "reload_action", Action: "confirm", Text: "confirm"},
			},
		}}},
	}
	actionsOff := &fakeMergeReloadActions{
		mergeList: TelegramMergeList{
			Project: "vernier",
			Rev:     10,
			Ready:   []TelegramMergeItem{{TaskKey: "VRN-1", CanMerge: true, Rev: 10}},
		},
		reloadTarget: TelegramReloadTarget{Project: "vernier", RepoPath: "/repo/vernier", Configured: true},
	}
	bridgeOff := newTestTelegramBridge(t, clientOff, actionsOff, plugins.IngressPolicy{
		AllowedUsers:         map[string]bool{"42": true},
		AllowedChannelID:     "42",
		AllowRemoteDecisions: false,
	}, pluginapi.NotifyRedactionSummary)

	n, err := bridgeOff.PollOnce(ctx)
	if err != nil || n != 1 {
		t.Fatalf("PollOnce(remote=off) = (%d, %v), want (1, nil) only read-only /merge list", n, err)
	}
	repliesOff, _, _ := clientOff.snapshot()
	if len(repliesOff) != 5 {
		t.Fatalf("repliesOff = %d, want 5 (1 list + 4 Russian rejections)", len(repliesOff))
	}
	if repliesOff[0].ReplyMarkup != nil {
		t.Fatalf("/merge list must hide inline buttons when remote decisions disabled")
	}
	for i := 1; i < len(repliesOff); i++ {
		if !strings.Contains(repliesOff[i].Text, "удалённые решения отключены") {
			t.Fatalf("reply[%d] = %q, want clear Russian remote-decisions disabled message", i, repliesOff[i].Text)
		}
	}
	if len(actionsOff.mergeTaskCalls) != 0 || actionsOff.mergeAllCalls != 0 || actionsOff.reloadStartCalls != 0 {
		t.Fatalf("disabled remote decisions must never execute merge or reload")
	}

	// Case 2: group chat must reject /merge VRN-1 and /reload even when allow_remote_decisions=true.
	clientGrp := &fakeTelegramPluginClient{
		batches: []fakeTelegramPollBatch{{res: TelegramPollOnceResult{
			NextOffset: 1012,
			Events: []TelegramInboundEvent{
				{Kind: "command", UpdateID: 1010, MessageID: 31, UserID: "42", ChatID: "-10042", ChatType: "group", Command: "merge", TaskKey: "VRN-1", Text: "VRN-1"},
				{Kind: "command", UpdateID: 1011, MessageID: 32, UserID: "42", ChatID: "-10042", ChatType: "group", Command: "reload"},
			},
		}}},
	}
	actionsGrp := &fakeMergeReloadActions{}
	bridgeGrp := newTestTelegramBridge(t, clientGrp, actionsGrp, plugins.IngressPolicy{
		AllowedUsers:         map[string]bool{"42": true},
		AllowedChannelID:     "-10042",
		AllowRemoteDecisions: true,
	}, pluginapi.NotifyRedactionSummary)

	n, err = bridgeGrp.PollOnce(ctx)
	if err != nil || n != 0 {
		t.Fatalf("PollOnce(group) = (%d, %v), want (0, nil)", n, err)
	}
	repliesGrp, _, _ := clientGrp.snapshot()
	if len(repliesGrp) != 2 {
		t.Fatalf("repliesGrp = %d, want 2 Russian group-chat rejections", len(repliesGrp))
	}
	for i, r := range repliesGrp {
		if !strings.Contains(r.Text, "только в личном чате") {
			t.Fatalf("group reply[%d] = %q, want private-chat Russian rejection", i, r.Text)
		}
	}
}

func TestTelegramMergePendingButtonsAndErrorDiagnostic(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreCurrent())
	ctx := context.Background()

	client := &fakeTelegramPluginClient{
		batches: []fakeTelegramPollBatch{{res: TelegramPollOnceResult{
			NextOffset: 1105,
			Events: []TelegramInboundEvent{
				{Kind: "command", UpdateID: 1101, MessageID: 41, UserID: "42", ChatID: "42", ChatType: "private", Command: "pending"},
				{Kind: "command", UpdateID: 1102, MessageID: 42, UserID: "42", ChatID: "42", ChatType: "private", Command: "merge", TaskKey: "VRN-77", Text: "VRN-77"},
			},
		}}},
	}
	actions := &fakeMergeReloadActions{
		fakeTelegramExtendedActions: fakeTelegramExtendedActions{
			pending: []TelegramPendingItem{
				{GateLevel: "A4", Kind: "merge", TaskKey: "VRN-77", Title: "Готова к слиянию", Rev: 55, Confidentiality: "public"},
			},
		},
		mergeList: TelegramMergeList{
			Project: "vernier",
			Rev:     55,
			Ready:   []TelegramMergeItem{{TaskKey: "VRN-77", CanMerge: true, Rev: 55}},
		},
		mergeTaskErr: errors.New("слияние VRN-77 заблокировано: конфликт в api.go"),
	}
	bridge := newTestTelegramBridge(t, client, actions, plugins.IngressPolicy{
		AllowedUsers:         map[string]bool{"42": true},
		AllowedChannelID:     "42",
		AllowRemoteDecisions: true,
	}, pluginapi.NotifyRedactionSummary)

	_, err := bridge.PollOnce(ctx)
	if err != nil {
		t.Fatalf("PollOnce: %v", err)
	}
	replies, _, _ := client.snapshot()
	if len(replies) != 2 {
		t.Fatalf("replies = %d, want 2", len(replies))
	}
	if !strings.Contains(replies[0].Text, "Слияния (A4)") {
		t.Fatalf("/pending missing A4 section: %s", replies[0].Text)
	}
	rows := extractInlineButtons(t, replies[0].ReplyMarkup)
	if len(rows) != 2 || rows[0][0].CallbackData != "m:VRN-77:55" || rows[1][0].CallbackData != "m:all" {
		t.Fatalf("/pending inline merge buttons mismatch: %+v", rows)
	}
	if !strings.Contains(replies[1].Text, "конфликт в api.go") {
		t.Fatalf("merge error reply must surface honest Russian diagnostic, got: %q", replies[1].Text)
	}
}

func TestTelegramReloadConfirmCancelAsyncFailureAndStartNotification(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreCurrent())
	ctx := context.Background()

	notifDone := make(chan struct{})
	client := &fakeTelegramPluginClient{
		replyNotifyCh: make(chan int, 8),
		batches: []fakeTelegramPollBatch{{res: TelegramPollOnceResult{
			NextOffset: 1210,
			Events: []TelegramInboundEvent{
				{Kind: "command", UpdateID: 1201, MessageID: 51, UserID: "42", ChatID: "42", ChatType: "private", Command: "reload"},
				{Kind: "command", UpdateID: 1202, MessageID: 52, UserID: "42", ChatID: "42", ChatType: "private", Command: "reload_action", Action: "cancel", Text: "cancel"},
				{Kind: "command", UpdateID: 1203, MessageID: 53, UserID: "42", ChatID: "42", ChatType: "private", Command: "reload_action", Action: "confirm", Text: "confirm"},
			},
		}}},
	}
	actions := &fakeMergeReloadActions{
		reloadTarget: TelegramReloadTarget{
			Project:        "vernier",
			RepoPath:       "/workspace/vernier",
			Branch:         "main",
			ShortSHA:       "2b83674",
			Strategy:       "sync_app",
			Configured:     true,
			ActiveRuns:     2,
			ActiveRunLines: []string{"VRN-1343 R2 (run #2740)", "VRN-1344 R3 (run #2728)"},
		},
		reloadStartRes: TelegramReloadResult{Project: "vernier", RepoPath: "/workspace/vernier", Branch: "main", ShortSHA: "2b83674", Strategy: "sync_app"},
		reloadFailureToFire: &TelegramReloadNotification{
			Project:  "vernier",
			Branch:   "main",
			ShortSHA: "2b83674",
			Success:  false,
			Detail:   "go build failed: syntax error",
		},
		pendingNotif: &TelegramReloadNotification{
			Project:  "vernier",
			Branch:   "main",
			ShortSHA: "9a8b7c6",
			Success:  true,
		},
		notifCh: notifDone,
	}
	bridge := newTestTelegramBridge(t, client, actions, plugins.IngressPolicy{
		AllowedUsers:         map[string]bool{"42": true},
		AllowedChannelID:     "42",
		AllowRemoteDecisions: true,
	}, pluginapi.NotifyRedactionSummary)

	// Start bridge so ConsumeReloadNotification runs on startup and sends post-restart success message.
	bridge.Start(ctx)
	select {
	case <-notifDone:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for ConsumeReloadNotification on Start")
	}
	// Wait until pollLoop finishes processing the 3 events and async notifications deliver.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		replies, _, _ := client.snapshot()
		if len(replies) >= 5 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if err := bridge.Stop(ctx); err != nil {
		t.Fatalf("bridge.Stop: %v", err)
	}

	replies, _, _ := client.snapshot()
	if len(replies) < 5 {
		t.Fatalf("replies = %d, want >= 5 (startup success + /reload confirm + cancel + launch ack + failure tail); got %+v", len(replies), replies)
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
		"Запускаю пересборку и перезапуск vernier",
		"Ошибка пересборки",
		"go build failed: syntax error",
	} {
		if !strings.Contains(allText, want) {
			t.Fatalf("expected %q in replies:\n%s", want, allText)
		}
	}
	// Verify /reload confirmation message included Confirm/Cancel buttons.
	foundReloadKB := false
	for _, r := range replies {
		if kb, ok := r.ReplyMarkup.(*TelegramInlineKeyboardMarkup); ok && kb != nil && len(kb.InlineKeyboard) == 1 && len(kb.InlineKeyboard[0]) == 2 {
			if kb.InlineKeyboard[0][0].CallbackData == "rel:confirm" && kb.InlineKeyboard[0][1].CallbackData == "rel:cancel" {
				foundReloadKB = true
			}
		}
	}
	if !foundReloadKB {
		t.Fatalf("missing rel:confirm / rel:cancel inline keyboard in /reload confirmation")
	}
}
