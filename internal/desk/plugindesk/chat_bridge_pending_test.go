package plugindesk

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"go.uber.org/goleak"

	"vernier/internal/plugins"
	"vernier/pkg/pluginapi"
)

type fakePendingProposalFacade struct {
	fakeDeskChatFacade
	propMu            sync.Mutex
	proposalDecisions []string
}

func (f *fakePendingProposalFacade) DecideProposal(_ context.Context, letterID, rev int64, action string) (string, error) {
	f.propMu.Lock()
	defer f.propMu.Unlock()
	f.proposalDecisions = append(f.proposalDecisions, fmt.Sprintf("%d:%d:%s", letterID, rev, action))
	if action == "take" {
		return fmt.Sprintf("✅ Предложение #%d принято в работу.", letterID), nil
	}
	return fmt.Sprintf("❌ Предложение #%d отклонено.", letterID), nil
}

func flattenButtonActionData(rows [][]pluginapi.ChatButton) []string {
	var out []string
	for _, r := range rows {
		for _, b := range r {
			out = append(out, b.ActionData)
		}
	}
	return out
}

func TestChatBridgePendingRenderAndInlineButtonsAllCategories(t *testing.T) {
	defer goleak.VerifyNone(t)
	ctx := context.Background()

	facade := &fakePendingProposalFacade{
		fakeDeskChatFacade: fakeDeskChatFacade{
			pendingCards: []ChatActionCard{
				{ID: 11, Kind: "dispatch_batch", TaskKey: "VRN-101", Part: "R1", Title: "Публичная карточка", Confidentiality: "public"},
				{ID: 12, Kind: "dispatch_batch", TaskKey: "VRN-901", Title: "Секретная карточка", Confidentiality: "private"},
			},
			pendingItems: []ChatPendingItem{
				{GateLevel: "A3", Kind: "critical", TaskKey: "VRN-102", Part: "R2", Title: "Критичный блокер", QuestionID: "21", Rev: 50, Confidentiality: "public"},
				{GateLevel: "A3", Kind: "critical", TaskKey: "VRN-902", Title: "Приватный A3", QuestionID: "22", Rev: 50, Confidentiality: "pri\u200Bvate"},
				{GateLevel: "A2", Kind: "result", TaskKey: "VRN-103", Part: "R1", Title: "Приёмка R1", ReviewID: 31, Rev: 50, Confidentiality: "public"},
				{GateLevel: "A2", Kind: "proposal", Title: "Входящее предложение 1", QuestionID: "41", Rev: 50, Confidentiality: "public"},
				{GateLevel: "A2", Kind: "proposal", Title: "Приватное предложение", QuestionID: "42", Rev: 50, Confidentiality: "private"},
				{GateLevel: "A4", Kind: "merge", TaskKey: "VRN-104", Title: "Слияние R1", Rev: 50, Confidentiality: "public"},
				{GateLevel: "A1", Kind: "question", TaskKey: "VRN-105", Title: "Какой адаптер?", QuestionID: "61", Rev: 50, Confidentiality: "public"},
				{GateLevel: "A1", Kind: "question", TaskKey: "VRN-905", Title: "Секретный вопрос", QuestionID: "62", Rev: 50, Confidentiality: "confidential"},
			},
			mergeList: ChatMergeList{
				Project: "vernier",
				Rev:     50,
				Ready:   []ChatMergeItem{{TaskKey: "VRN-104", CanMerge: true, Rev: 50}},
			},
			questionOpts: map[string][]string{
				"61": {"JSON", "Protobuf", "MsgPack"},
				"62": {"LeakA", "LeakB"},
			},
		},
	}

	client := &fakeChatPluginClient{
		batches: []fakeChatPollBatch{{res: pluginapi.ChatPollOnceResult{
			NextCursor: "100",
			Events: []pluginapi.ChatInboundEvent{
				{Kind: pluginapi.ChatEventKindCommand, EventID: "e-1", MessageID: "m-1", UserID: "42", ChannelID: "42", ChannelScope: pluginapi.ChatChannelScopePrivate, Command: "pending"},
			},
		}}},
	}
	bridge := newTestChatBridgeCustom(t, client, facade, plugins.IngressPolicy{
		AllowedUsers:         map[string]bool{"42": true},
		AllowedChannelID:     "42",
		AllowRemoteDecisions: true,
	}, pluginapi.NotifyRedactionSummary)

	if n, err := bridge.PollOnce(ctx); err != nil || n != 1 {
		t.Fatalf("PollOnce = (%d, %v), want (1, nil)", n, err)
	}
	if len(client.replies) != 1 {
		t.Fatalf("replies = %d, want 1", len(client.replies))
	}
	rep := client.replies[0]
	assertNoHTMLTags(t, "pending_all", rep.Text)
	if err := (ChatSemanticMessage{Text: rep.Text, Format: rep.Format, Buttons: rep.Buttons}).Validate(); err != nil {
		t.Fatalf("ChatSemanticMessage.Validate: %v", err)
	}
	for _, want := range []string{
		"**Ожидают решения (6)**",
		"**⚡ Карточки Координатора**",
		"**Карточка #11**",
		"**🚨 Блокеры (A3)**",
		"**🔀 Слияния (A4)**",
		"**📋 Приёмка (A2)**",
		"**📥 Предложения**",
		"**Предложение #41**",
		"Входящее предложение 1",
		"**💬 Вопросы (A1)**",
		"1. JSON",
		"2. Protobuf",
		"3. MsgPack",
	} {
		if !strings.Contains(rep.Text, want) {
			t.Fatalf("/pending markdown missing %q:\n%s", want, rep.Text)
		}
	}
	for _, secret := range []string{"VRN-901", "VRN-902", "VRN-905", "Секретная", "Приватный", "Приватное", "Секретный", "#42", "#62", "LeakA"} {
		if strings.Contains(rep.Text, secret) {
			t.Fatalf("private item leaked into /pending text (%q):\n%s", secret, rep.Text)
		}
	}

	gotActions := flattenButtonActionData(rep.Buttons)
	// Active items rendered: card #11 (1), A3 #21 (2), A2 #31 (3), proposal #41 (4), merge VRN-104 (5) => cap of 5 active items reached before A1 #61!
	for _, wantAct := range []string{
		"c:11:approve", "c:11:dismiss",
		"v:21:50:approve", "v:21:50:return",
		"v:31:50:approve", "v:31:50:return",
		"p:41:50:take", "p:41:50:dismiss",
		"m:VRN-104:50",
	} {
		if !slices.Contains(gotActions, wantAct) {
			t.Fatalf("missing action %q in buttons %v", wantAct, gotActions)
		}
	}
	if slices.ContainsFunc(gotActions, func(a string) bool { return strings.HasPrefix(a, "q:61:") }) {
		t.Fatalf("6th active item (q:61) must be excluded by 5-item cap, got %v", gotActions)
	}
}

func TestChatBridgePendingCapAtFiveAndQuestionButtonsIncludedWithinCap(t *testing.T) {
	defer goleak.VerifyNone(t)
	ctx := context.Background()

	facade := &fakePendingProposalFacade{
		fakeDeskChatFacade: fakeDeskChatFacade{
			pendingCards: []ChatActionCard{
				{ID: 1, TaskKey: "VRN-1", Title: "Card 1", Confidentiality: "public"},
			},
			pendingItems: []ChatPendingItem{
				{GateLevel: "A2", Kind: "plan", TaskKey: "VRN-2", Title: "Plan 2", ReviewID: 20, Rev: 10, Confidentiality: "public"},
				{GateLevel: "A2", Kind: "proposal", Title: "Proposal 3", QuestionID: "30", Rev: 10, Confidentiality: "public"},
				{GateLevel: "A4", Kind: "merge", TaskKey: "VRN-4", Title: "Merge 4", Rev: 10, Confidentiality: "public"},
				{GateLevel: "A1", Kind: "question", TaskKey: "VRN-5", Title: "Question 5", QuestionID: "50", Rev: 10, Confidentiality: "public"},
				{GateLevel: "A1", Kind: "question", TaskKey: "VRN-6", Title: "Question 6", QuestionID: "49", Rev: 10, Confidentiality: "public"},
			},
			mergeList: ChatMergeList{
				Project: "vernier",
				Rev:     10,
				Ready:   []ChatMergeItem{{TaskKey: "VRN-4", CanMerge: true, Rev: 10}},
			},
			questionOpts: map[string][]string{
				"50": {"Опция A", "Опция B", "Опция C"},
				"49": {"Опция X", "Опция Y"},
			},
		},
	}

	client := &fakeChatPluginClient{
		batches: []fakeChatPollBatch{{res: pluginapi.ChatPollOnceResult{
			NextCursor: "200",
			Events: []pluginapi.ChatInboundEvent{
				{Kind: pluginapi.ChatEventKindCommand, EventID: "e-cap", MessageID: "m-cap", UserID: "42", ChannelID: "42", ChannelScope: pluginapi.ChatChannelScopePrivate, Command: "pending"},
			},
		}}},
	}
	bridge := newTestChatBridgeCustom(t, client, facade, plugins.IngressPolicy{
		AllowedUsers:         map[string]bool{"42": true},
		AllowedChannelID:     "42",
		AllowRemoteDecisions: true,
	}, pluginapi.NotifyRedactionSummary)

	if n, err := bridge.PollOnce(ctx); err != nil || n != 1 {
		t.Fatalf("PollOnce = (%d, %v), want (1, nil)", n, err)
	}
	btns := client.replies[0].Buttons
	if err := pluginapi.ValidateChatButtons(btns, pluginapi.DefaultMaxChatActionDataBytes); err != nil {
		t.Fatalf("ValidateChatButtons: %v", err)
	}
	actions := flattenButtonActionData(btns)
	for _, want := range []string{
		"c:1:approve", "c:1:dismiss",
		"v:20:10:approve", "v:20:10:return",
		"p:30:10:take", "p:30:10:dismiss",
		"m:VRN-4:10",
		"q:50:1", "q:50:2", "q:50:3",
	} {
		if !slices.Contains(actions, want) {
			t.Fatalf("expected action %q within 5-item cap, got %v", want, actions)
		}
	}
	if slices.ContainsFunc(actions, func(a string) bool { return strings.HasPrefix(a, "q:49:") }) {
		t.Fatalf("6th item q:49 must be capped out, got %v", actions)
	}
}

func TestChatBridgePendingControlCaseRemoteDisabledGroupChatAndPrivateHidden(t *testing.T) {
	defer goleak.VerifyNone(t)
	ctx := context.Background()

	makeFacade := func() *fakePendingProposalFacade {
		return &fakePendingProposalFacade{
			fakeDeskChatFacade: fakeDeskChatFacade{
				pendingCards: []ChatActionCard{
					{ID: 7, TaskKey: "VRN-70", Title: "Публичная карточка", Confidentiality: "public"},
					{ID: 8, TaskKey: "VRN-71", Title: "Приватная карточка", Confidentiality: "private"},
				},
				pendingItems: []ChatPendingItem{
					{GateLevel: "A3", Kind: "critical", TaskKey: "VRN-72", Title: "Публичный A3", QuestionID: "72", Rev: 15, Confidentiality: "public"},
					{GateLevel: "A3", Kind: "critical", TaskKey: "VRN-73", Title: "Скрытый A3", QuestionID: "73", Rev: 15, Confidentiality: "private"},
					{GateLevel: "A2", Kind: "result", TaskKey: "VRN-74", Title: "Публичное ревью", ReviewID: 74, Rev: 15, Confidentiality: "public"},
					{GateLevel: "A2", Kind: "proposal", Title: "Публичное предложение", QuestionID: "75", Rev: 15, Confidentiality: "public"},
					{GateLevel: "A2", Kind: "proposal", Title: "Скрытое предложение", QuestionID: "76", Rev: 15, Confidentiality: "pri\u200Bvate"},
					{GateLevel: "A4", Kind: "merge", TaskKey: "VRN-77", Title: "Публичный merge", Rev: 15, Confidentiality: "public"},
					{GateLevel: "A1", Kind: "question", TaskKey: "VRN-78", Title: "Публичный вопрос", QuestionID: "78", Rev: 15, Confidentiality: "public"},
					{GateLevel: "A1", Kind: "question", TaskKey: "VRN-79", Title: "Скрытый вопрос", QuestionID: "79", Rev: 15, Confidentiality: "confidential"},
				},
				mergeList: ChatMergeList{
					Project: "vernier",
					Rev:     15,
					Ready:   []ChatMergeItem{{TaskKey: "VRN-77", CanMerge: true, Rev: 15}},
				},
				questionOpts: map[string][]string{"78": {"Да", "Нет"}, "79": {"Секрет1", "Секрет2"}},
			},
		}
	}

	cases := []struct {
		name   string
		policy plugins.IngressPolicy
		chID   string
		scope  pluginapi.ChatChannelScope
	}{
		{
			name:   "allow_remote_decisions_false",
			policy: plugins.IngressPolicy{AllowedUsers: map[string]bool{"42": true}, AllowedChannelID: "42", AllowRemoteDecisions: false},
			chID:   "42",
			scope:  pluginapi.ChatChannelScopePrivate,
		},
		{
			name:   "group_chat",
			policy: plugins.IngressPolicy{AllowedUsers: map[string]bool{"42": true}, AllowedChannelID: "-100999", AllowRemoteDecisions: true},
			chID:   "-100999",
			scope:  pluginapi.ChatChannelScopeGroup,
		},
		{
			name:   "multi_user_policy",
			policy: plugins.IngressPolicy{AllowedUsers: map[string]bool{"42": true, "43": true}, AllowedChannelID: "42", AllowRemoteDecisions: true},
			chID:   "42",
			scope:  pluginapi.ChatChannelScopePrivate,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			client := &fakeChatPluginClient{
				batches: []fakeChatPollBatch{{res: pluginapi.ChatPollOnceResult{
					NextCursor: "300",
					Events: []pluginapi.ChatInboundEvent{
						{Kind: pluginapi.ChatEventKindCommand, EventID: "e-ctrl", MessageID: "m-ctrl", UserID: "42", ChannelID: tc.chID, ChannelScope: tc.scope, Command: "pending"},
					},
				}}},
			}
			bridge := newTestChatBridgeCustom(t, client, makeFacade(), tc.policy, pluginapi.NotifyRedactionSummary)
			if n, err := bridge.PollOnce(ctx); err != nil || n != 1 {
				t.Fatalf("PollOnce(%s) = (%d, %v), want (1, nil)", tc.name, n, err)
			}
			if len(client.replies) != 1 {
				t.Fatalf("replies(%s) = %d, want 1", tc.name, len(client.replies))
			}
			rep := client.replies[0]
			if len(rep.Buttons) != 0 {
				t.Fatalf("%s must not attach action buttons, got %+v", tc.name, rep.Buttons)
			}
			for _, want := range []string{"Публичная карточка", "Публичный A3", "Публичное ревью", "Публичное предложение", "Публичный merge", "Публичный вопрос"} {
				if !strings.Contains(rep.Text, want) {
					t.Fatalf("%s missing public item %q:\n%s", tc.name, want, rep.Text)
				}
			}
			for _, hidden := range []string{"VRN-71", "VRN-73", "VRN-79", "Приватная карточка", "Скрытый A3", "Скрытое предложение", "Скрытый вопрос", "#76", "#79", "Секрет1"} {
				if strings.Contains(rep.Text, hidden) {
					t.Fatalf("%s leaked private element %q:\n%s", tc.name, hidden, rep.Text)
				}
			}
		})
	}
}

func TestChatBridgePendingProposalActionTakeDismissDedupAndFailClosed(t *testing.T) {
	defer goleak.VerifyNone(t)
	ctx := context.Background()

	store := newMemChatStateStore()
	facade := &fakePendingProposalFacade{}
	client := &fakeChatPluginClient{
		batches: []fakeChatPollBatch{{res: pluginapi.ChatPollOnceResult{
			NextCursor: "410",
			Events: []pluginapi.ChatInboundEvent{
				{Kind: pluginapi.ChatEventKindAction, EventID: "p-1", MessageID: "501", ActionEventID: "cb-p1", UserID: "42", ChannelID: "42", ChannelScope: pluginapi.ChatChannelScopePrivate, ActionData: "p:41:105:take"},
				{Kind: pluginapi.ChatEventKindAction, EventID: "p-1-dup", MessageID: "501", ActionEventID: "cb-p1-dup", UserID: "42", ChannelID: "42", ChannelScope: pluginapi.ChatChannelScopePrivate, ActionData: "p:41:105:dismiss"},
				{Kind: pluginapi.ChatEventKindAction, EventID: "p-2", MessageID: "502", ActionEventID: "cb-p2", UserID: "42", ChannelID: "42", ChannelScope: pluginapi.ChatChannelScopePrivate, ActionData: "p:42:106:dismiss"},
				{Kind: pluginapi.ChatEventKindAction, EventID: "p-grp", MessageID: "503", ActionEventID: "cb-grp", UserID: "42", ChannelID: "42", ChannelScope: pluginapi.ChatChannelScopeGroup, ActionData: "p:43:107:take"},
			},
		}}},
	}
	bridge, err := NewChatBridge(client, facade, ChatBridgeConfig{
		PluginID:   DefaultTelegramPluginID,
		Policy:     plugins.IngressPolicy{AllowedUsers: map[string]bool{"42": true}, AllowedChannelID: "42", AllowRemoteDecisions: true},
		StateStore: store,
	})
	if err != nil {
		t.Fatalf("NewChatBridge: %v", err)
	}

	if n, err := bridge.PollOnce(ctx); err != nil || n != 2 {
		t.Fatalf("PollOnce = (%d, %v), want (2, nil)", n, err)
	}
	want := []string{"41:105:take", "42:106:dismiss"}
	if !slices.Equal(facade.proposalDecisions, want) {
		t.Fatalf("proposalDecisions = %v, want %v", facade.proposalDecisions, want)
	}
	if len(client.acks) != 4 || !client.acks[0].Accepted || client.acks[0].DecisionKey != "p:41" || client.acks[1].Accepted || !client.acks[2].Accepted || client.acks[3].Accepted {
		t.Fatalf("unexpected proposal callback acks: %+v", client.acks)
	}

	// Verify allow_remote_decisions=false blocks proposal callbacks fail-closed.
	offClient := &fakeChatPluginClient{
		batches: []fakeChatPollBatch{{res: pluginapi.ChatPollOnceResult{
			NextCursor: "420",
			Events: []pluginapi.ChatInboundEvent{
				{Kind: pluginapi.ChatEventKindAction, EventID: "p-off", MessageID: "510", ActionEventID: "cb-off", UserID: "42", ChannelID: "42", ChannelScope: pluginapi.ChatChannelScopePrivate, ActionData: "p:99:110:take"},
			},
		}}},
	}
	offFacade := &fakePendingProposalFacade{}
	offBridge := newTestChatBridgeCustom(t, offClient, offFacade, plugins.IngressPolicy{
		AllowedUsers:         map[string]bool{"42": true},
		AllowedChannelID:     "42",
		AllowRemoteDecisions: false,
	}, pluginapi.NotifyRedactionSummary)
	if n, err := offBridge.PollOnce(ctx); err != nil || n != 0 || len(offFacade.proposalDecisions) != 0 || len(offClient.replies) != 0 {
		t.Fatalf("remote=false proposal callback must fail closed: n=%d err=%v decs=%v replies=%+v", n, err, offFacade.proposalDecisions, offClient.replies)
	}
}

func TestChatBridgePendingA1QuestionOptionsAndRedaction(t *testing.T) {
	defer goleak.VerifyNone(t)
	ctx := context.Background()

	makeFacade := func() *fakePendingProposalFacade {
		return &fakePendingProposalFacade{
			fakeDeskChatFacade: fakeDeskChatFacade{
				pendingItems: []ChatPendingItem{
					{GateLevel: "A1", Kind: "question", TaskKey: "VRN-1407", Title: "Какой движок БД выбрать?", QuestionID: "81", Rev: 70, Confidentiality: "public"},
					{GateLevel: "A1", Kind: "question", TaskKey: "VRN-1408", Title: "Свободный вопрос без вариантов", QuestionID: "82", Rev: 70, Confidentiality: "public"},
					{GateLevel: "A1", Kind: "question", TaskKey: "VRN-1409", Title: "Секретный вопрос", QuestionID: "83", Rev: 70, Confidentiality: "private"},
				},
				questionOpts: map[string][]string{
					"81": {"PostgreSQL", "SQLite", "DuckDB"},
					"83": {"SecretOpt1", "SecretOpt2"},
				},
			},
		}
	}

	// 1. Summary mode renders numbered A1 options in /pending text even when remote buttons are disabled.
	summaryClient := &fakeChatPluginClient{
		batches: []fakeChatPollBatch{{res: pluginapi.ChatPollOnceResult{
			NextCursor: "500",
			Events: []pluginapi.ChatInboundEvent{
				{Kind: pluginapi.ChatEventKindCommand, EventID: "e-a1-sum", MessageID: "m-a1-sum", UserID: "42", ChannelID: "42", ChannelScope: pluginapi.ChatChannelScopePrivate, Command: "pending"},
			},
		}}},
	}
	summaryBridge := newTestChatBridgeCustom(t, summaryClient, makeFacade(), plugins.IngressPolicy{
		AllowedUsers:         map[string]bool{"42": true},
		AllowedChannelID:     "42",
		AllowRemoteDecisions: false,
	}, pluginapi.NotifyRedactionSummary)
	if n, err := summaryBridge.PollOnce(ctx); err != nil || n != 1 {
		t.Fatalf("PollOnce(summary) = (%d, %v), want (1, nil)", n, err)
	}
	sumRep := summaryClient.replies[0]
	assertNoHTMLTags(t, "pending_a1_summary", sumRep.Text)
	if err := (ChatSemanticMessage{Text: sumRep.Text, Format: sumRep.Format, Buttons: sumRep.Buttons}).Validate(); err != nil {
		t.Fatalf("ChatSemanticMessage.Validate(summary): %v", err)
	}
	for _, want := range []string{
		"Какой движок БД выбрать?",
		"  1. PostgreSQL",
		"  2. SQLite",
		"  3. DuckDB",
		"Свободный вопрос без вариантов",
	} {
		if !strings.Contains(sumRep.Text, want) {
			t.Fatalf("summary /pending missing %q:\n%s", want, sumRep.Text)
		}
	}
	for _, hidden := range []string{"VRN-1409", "Секретный вопрос", "#83", "SecretOpt1", "SecretOpt2"} {
		if strings.Contains(sumRep.Text, hidden) {
			t.Fatalf("summary /pending leaked private item %q:\n%s", hidden, sumRep.Text)
		}
	}

	// 2. Metadata-only redaction hides both question title and numbered options fail-closed.
	metaClient := &fakeChatPluginClient{
		batches: []fakeChatPollBatch{{res: pluginapi.ChatPollOnceResult{
			NextCursor: "501",
			Events: []pluginapi.ChatInboundEvent{
				{Kind: pluginapi.ChatEventKindCommand, EventID: "e-a1-meta", MessageID: "m-a1-meta", UserID: "42", ChannelID: "42", ChannelScope: pluginapi.ChatChannelScopePrivate, Command: "pending"},
			},
		}}},
	}
	metaBridge := newTestChatBridgeCustom(t, metaClient, makeFacade(), plugins.IngressPolicy{
		AllowedUsers:         map[string]bool{"42": true},
		AllowedChannelID:     "42",
		AllowRemoteDecisions: true,
	}, pluginapi.NotifyRedactionMetadataOnly)
	if n, err := metaBridge.PollOnce(ctx); err != nil || n != 1 {
		t.Fatalf("PollOnce(metadata_only) = (%d, %v), want (1, nil)", n, err)
	}
	metaRep := metaClient.replies[0]
	if !strings.Contains(metaRep.Text, "#81") || !strings.Contains(metaRep.Text, "VRN-1407") {
		t.Fatalf("metadata_only /pending must still list public metadata #81/VRN-1407:\n%s", metaRep.Text)
	}
	for _, redacted := range []string{"Какой движок БД выбрать?", "PostgreSQL", "SQLite", "DuckDB", "SecretOpt1", "VRN-1409"} {
		if strings.Contains(metaRep.Text, redacted) {
			t.Fatalf("metadata_only /pending leaked %q:\n%s", redacted, metaRep.Text)
		}
	}
	if len(metaRep.Buttons) != 0 {
		t.Fatalf("metadata_only /pending must not attach A1 option buttons, got %+v", metaRep.Buttons)
	}
}
