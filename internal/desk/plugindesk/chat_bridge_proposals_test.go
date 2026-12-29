package plugindesk

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"

	"go.uber.org/goleak"

	"vernier/internal/plugins"
	"vernier/pkg/pluginapi"
)

type proposalCall struct {
	letterID int64
	rev      int64
	action   string
}

type proposalRecordingFacade struct {
	fakeDeskChatFacade
	propMu sync.Mutex
	calls  []proposalCall
	reply  string
	err    error
}

func (f *proposalRecordingFacade) DecideProposal(_ context.Context, letterID, rev int64, action string) (string, error) {
	f.propMu.Lock()
	defer f.propMu.Unlock()
	f.calls = append(f.calls, proposalCall{letterID: letterID, rev: rev, action: action})
	if f.err != nil {
		return "", f.err
	}
	return f.reply, nil
}

func (f *proposalRecordingFacade) snapshotCalls() []proposalCall {
	f.propMu.Lock()
	defer f.propMu.Unlock()
	return slices.Clone(f.calls)
}

func newTestProposalBridge(t *testing.T, client *fakeChatPluginClient, facade DeskChatFacade, policy plugins.IngressPolicy, store ChatBridgeStateStore) *ChatBridge {
	t.Helper()
	b, err := NewChatBridge(client, facade, ChatBridgeConfig{
		PluginID:   DefaultTelegramPluginID,
		Policy:     policy,
		StateStore: store,
	})
	if err != nil {
		t.Fatalf("NewChatBridge: %v", err)
	}
	return b
}

func TestChatBridgeDecideProposalTakeAndDismiss(t *testing.T) {
	defer goleak.VerifyNone(t)
	ctx := context.Background()

	store := newMemChatStateStore()
	facade := &proposalRecordingFacade{}
	client := &fakeChatPluginClient{
		batches: []fakeChatPollBatch{{res: pluginapi.ChatPollOnceResult{
			NextCursor: "100",
			Events: []pluginapi.ChatInboundEvent{
				{
					Kind:          pluginapi.ChatEventKindAction,
					EventID:       "ev-prop-take",
					MessageID:     "m-1",
					ActionEventID: "cb-take",
					UserID:        "42",
					ChannelID:     "42",
					ChannelScope:  pluginapi.ChatChannelScopePrivate,
					Command:       chatCmdDecideProposal,
					ActionData:    "p:41:105:take",
				},
				{
					Kind:          pluginapi.ChatEventKindAction,
					EventID:       "ev-prop-dismiss",
					MessageID:     "m-2",
					ActionEventID: "cb-dismiss",
					UserID:        "42",
					ChannelID:     "42",
					ChannelScope:  pluginapi.ChatChannelScopePrivate,
					ActionData:    "p:77:106:DISMISS",
				},
				{
					Kind:          pluginapi.ChatEventKindAction,
					EventID:       "ev-prop-replay",
					MessageID:     "m-1",
					ActionEventID: "cb-replay",
					UserID:        "42",
					ChannelID:     "42",
					ChannelScope:  pluginapi.ChatChannelScopePrivate,
					ActionData:    "p:41:105:dismiss",
				},
			},
		}}},
	}
	b := newTestProposalBridge(t, client, facade, plugins.IngressPolicy{
		AllowedUsers:         map[string]bool{"42": true},
		AllowedChannelID:     "42",
		AllowRemoteDecisions: true,
	}, store)

	n, err := b.PollOnce(ctx)
	if err != nil || n != 2 {
		t.Fatalf("PollOnce = (%d, %v), want (2, nil)", n, err)
	}
	wantCalls := []proposalCall{
		{letterID: 41, rev: 105, action: "take"},
		{letterID: 77, rev: 106, action: "dismiss"},
	}
	if got := facade.snapshotCalls(); !slices.Equal(got, wantCalls) {
		t.Fatalf("DecideProposal calls = %+v, want %+v", got, wantCalls)
	}
	if len(client.replies) != 2 {
		t.Fatalf("replies = %d, want 2 (%+v)", len(client.replies), client.replies)
	}
	if !strings.Contains(client.replies[0].Text, "#41") || !strings.Contains(client.replies[0].Text, "принято в работу") {
		t.Fatalf("unexpected take reply: %q", client.replies[0].Text)
	}
	if !strings.Contains(client.replies[1].Text, "#77") || !strings.Contains(client.replies[1].Text, "отклонено") {
		t.Fatalf("unexpected dismiss reply: %q", client.replies[1].Text)
	}
	if len(client.acks) != 3 || !client.acks[0].Accepted || client.acks[0].DecisionKey != "p:41" ||
		!client.acks[1].Accepted || client.acks[1].DecisionKey != "p:77" || client.acks[2].Accepted {
		t.Fatalf("unexpected acks: %+v", client.acks)
	}
}

func TestChatBridgeDecideProposalCustomReplyAndCommandFallback(t *testing.T) {
	defer goleak.VerifyNone(t)
	ctx := context.Background()

	facade := &proposalRecordingFacade{reply: "Готово: задача VRN-2001 создана из предложения #55."}
	client := &fakeChatPluginClient{}
	b := newTestProposalBridge(t, client, facade, plugins.IngressPolicy{
		AllowedUsers:         map[string]bool{"42": true},
		AllowedChannelID:     "42",
		AllowRemoteDecisions: true,
	}, nil)

	ok := b.processEvent(ctx, pluginapi.ChatInboundEvent{
		Kind:         pluginapi.ChatEventKindCommand,
		EventID:      "ev-prop-cmd",
		MessageID:    "m-cmd",
		UserID:       "42",
		ChannelID:    "42",
		ChannelScope: pluginapi.ChatChannelScopePrivate,
		Command:      chatCmdDecideProposal,
		QuestionID:   "55",
		Rev:          12,
		Text:         "take",
	})
	if !ok {
		t.Fatalf("expected decide_proposal command fallback to succeed")
	}
	want := []proposalCall{{letterID: 55, rev: 12, action: "take"}}
	if got := facade.snapshotCalls(); !slices.Equal(got, want) {
		t.Fatalf("calls = %+v, want %+v", got, want)
	}
	if len(client.replies) != 1 || client.replies[0].Text != facade.reply {
		t.Fatalf("replies = %+v, want custom reply %q", client.replies, facade.reply)
	}
}

func TestChatBridgeDecideProposalInvalidActionAndMalformedCallback(t *testing.T) {
	defer goleak.VerifyNone(t)
	ctx := context.Background()

	cases := []struct {
		name string
		ev   pluginapi.ChatInboundEvent
	}{
		{
			name: "invalid_action_approve",
			ev: pluginapi.ChatInboundEvent{
				Kind: pluginapi.ChatEventKindAction, EventID: "e-1", MessageID: "m-1", ActionEventID: "cb-1",
				UserID: "42", ChannelID: "42", ChannelScope: pluginapi.ChatChannelScopePrivate,
				Command: chatCmdDecideProposal, ActionData: "p:41:105:approve",
			},
		},
		{
			name: "missing_rev_and_action",
			ev: pluginapi.ChatInboundEvent{
				Kind: pluginapi.ChatEventKindAction, EventID: "e-2", MessageID: "m-2", ActionEventID: "cb-2",
				UserID: "42", ChannelID: "42", ChannelScope: pluginapi.ChatChannelScopePrivate,
				ActionData: "p:41",
			},
		},
		{
			name: "extra_segments",
			ev: pluginapi.ChatInboundEvent{
				Kind: pluginapi.ChatEventKindAction, EventID: "e-3", MessageID: "m-3", ActionEventID: "cb-3",
				UserID: "42", ChannelID: "42", ChannelScope: pluginapi.ChatChannelScopePrivate,
				ActionData: "p:41:105:take:extra",
			},
		},
		{
			name: "non_positive_letter_id",
			ev: pluginapi.ChatInboundEvent{
				Kind: pluginapi.ChatEventKindAction, EventID: "e-4", MessageID: "m-4", ActionEventID: "cb-4",
				UserID: "42", ChannelID: "42", ChannelScope: pluginapi.ChatChannelScopePrivate,
				ActionData: "p:0:105:take",
			},
		},
		{
			name: "non_numeric_rev",
			ev: pluginapi.ChatInboundEvent{
				Kind: pluginapi.ChatEventKindAction, EventID: "e-5", MessageID: "m-5", ActionEventID: "cb-5",
				UserID: "42", ChannelID: "42", ChannelScope: pluginapi.ChatChannelScopePrivate,
				ActionData: "p:41:abc:dismiss",
			},
		},
		{
			name: "malformed_p_does_not_fallback_to_fields",
			ev: pluginapi.ChatInboundEvent{
				Kind: pluginapi.ChatEventKindAction, EventID: "e-6", MessageID: "m-6", ActionEventID: "cb-6",
				UserID: "42", ChannelID: "42", ChannelScope: pluginapi.ChatChannelScopePrivate,
				Command: chatCmdDecideProposal, ActionData: "p:41:105:bogus",
				ReviewID: "41", Rev: 105, Text: "take",
			},
		},
		{
			name: "command_with_wrong_prefix_action_data",
			ev: pluginapi.ChatInboundEvent{
				Kind: pluginapi.ChatEventKindAction, EventID: "e-7", MessageID: "m-7", ActionEventID: "cb-7",
				UserID: "42", ChannelID: "42", ChannelScope: pluginapi.ChatChannelScopePrivate,
				Command: chatCmdDecideProposal, ActionData: "x:41:105:take",
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			client := &fakeChatPluginClient{}
			facade := &proposalRecordingFacade{}
			b := newTestProposalBridge(t, client, facade, plugins.IngressPolicy{
				AllowedUsers:         map[string]bool{"42": true},
				AllowedChannelID:     "42",
				AllowRemoteDecisions: true,
			}, nil)

			if b.processEvent(ctx, tc.ev) {
				t.Fatalf("expected malformed callback %s to fail", tc.name)
			}
			if calls := facade.snapshotCalls(); len(calls) != 0 {
				t.Fatalf("%s must not invoke DecideProposal, got %+v", tc.name, calls)
			}
			if len(client.acks) != 1 || client.acks[0].Accepted {
				t.Fatalf("%s expected rejected AckAction, got %+v", tc.name, client.acks)
			}
		})
	}
}

func TestChatBridgeDecideProposalRemoteDecisionGate(t *testing.T) {
	defer goleak.VerifyNone(t)
	ctx := context.Background()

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
			name:   "group_chat_blocked",
			policy: plugins.IngressPolicy{AllowedUsers: map[string]bool{"42": true}, AllowedChannelID: "-100777", AllowRemoteDecisions: true},
			chID:   "-100777",
			scope:  pluginapi.ChatChannelScopeGroup,
		},
		{
			name:   "multi_user_policy_blocked",
			policy: plugins.IngressPolicy{AllowedUsers: map[string]bool{"42": true, "43": true}, AllowedChannelID: "42", AllowRemoteDecisions: true},
			chID:   "42",
			scope:  pluginapi.ChatChannelScopePrivate,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			client := &fakeChatPluginClient{}
			facade := &proposalRecordingFacade{}
			b := newTestProposalBridge(t, client, facade, tc.policy, nil)

			ok := b.processEvent(ctx, pluginapi.ChatInboundEvent{
				Kind:          pluginapi.ChatEventKindAction,
				EventID:       "ev-gate-" + tc.name,
				MessageID:     "m-gate",
				ActionEventID: "cb-gate",
				UserID:        "42",
				ChannelID:     tc.chID,
				ChannelScope:  tc.scope,
				Command:       chatCmdDecideProposal,
				ActionData:    "p:88:120:take",
			})
			if ok {
				t.Fatalf("%s must fail closed", tc.name)
			}
			if calls := facade.snapshotCalls(); len(calls) != 0 {
				t.Fatalf("%s must not call DecideProposal, got %+v", tc.name, calls)
			}
			if len(client.replies) != 0 {
				t.Fatalf("%s must not send error reply on forbidden remote gate, got %+v", tc.name, client.replies)
			}
			if len(client.acks) != 1 || client.acks[0].Accepted {
				t.Fatalf("%s expected rejected AckAction, got %+v", tc.name, client.acks)
			}
		})
	}
}

func TestChatBridgeDecideProposalUnsupportedFacade(t *testing.T) {
	defer goleak.VerifyNone(t)
	ctx := context.Background()

	var u UnimplementedDeskChatFacade
	if _, err := u.DecideProposal(ctx, 1, 2, "take"); !errors.Is(err, ErrChatActionUnsupported) {
		t.Fatalf("UnimplementedDeskChatFacade.DecideProposal err = %v, want ErrChatActionUnsupported", err)
	}

	client := &fakeChatPluginClient{}
	store := newMemChatStateStore()
	b := newTestProposalBridge(t, client, UnimplementedDeskChatFacade{}, plugins.IngressPolicy{
		AllowedUsers:         map[string]bool{"42": true},
		AllowedChannelID:     "42",
		AllowRemoteDecisions: true,
	}, store)

	ok := b.processEvent(ctx, pluginapi.ChatInboundEvent{
		Kind:          pluginapi.ChatEventKindAction,
		EventID:       "ev-unsup",
		MessageID:     "m-unsup",
		ActionEventID: "cb-unsup",
		UserID:        "42",
		ChannelID:     "42",
		ChannelScope:  pluginapi.ChatChannelScopePrivate,
		ActionData:    "p:91:10:take",
	})
	if ok {
		t.Fatalf("expected unsupported facade to fail")
	}
	if len(client.acks) != 1 || client.acks[0].Accepted {
		t.Fatalf("expected rejected AckAction for unsupported facade, got %+v", client.acks)
	}
	if len(client.replies) != 1 || !strings.Contains(client.replies[0].Text, "Ошибка") {
		t.Fatalf("expected error reply for unsupported facade, got %+v", client.replies)
	}
	if snap := b.StateSnapshot(); len(snap.SeenDecisions) != 0 {
		t.Fatalf("failed unsupported call must not persist seen decision: %+v", snap.SeenDecisions)
	}
}

func TestChatBridgeDecideProposalControlCaseExistingCommandsUnchanged(t *testing.T) {
	defer goleak.VerifyNone(t)
	ctx := context.Background()

	facade := &proposalRecordingFacade{
		fakeDeskChatFacade: fakeDeskChatFacade{
			questionOpts: map[string][]string{"77": {"Вариант A", "Вариант B"}},
			mergeResult:  ChatMergeResult{Project: "vernier", Target: "main", Mode: "ff", Verified: true},
			reloadTarget: ChatReloadTarget{Project: "vernier", RepoPath: "/repo", Branch: "main", ShortSHA: "abc1234", Configured: true},
		},
	}
	client := &fakeChatPluginClient{
		batches: []fakeChatPollBatch{{res: pluginapi.ChatPollOnceResult{
			NextCursor: "200",
			Events: []pluginapi.ChatInboundEvent{
				{Kind: pluginapi.ChatEventKindAction, EventID: "c-card", MessageID: "m-1", ActionEventID: "cb-card", UserID: "42", ChannelID: "42", ChannelScope: pluginapi.ChatChannelScopePrivate, ActionData: "c:15:approve"},
				{Kind: pluginapi.ChatEventKindAction, EventID: "c-q", MessageID: "m-2", ActionEventID: "cb-q", UserID: "42", ChannelID: "42", ChannelScope: pluginapi.ChatChannelScopePrivate, ActionData: "q:77:1"},
				{Kind: pluginapi.ChatEventKindAction, EventID: "c-merge", MessageID: "m-3", ActionEventID: "cb-merge", UserID: "42", ChannelID: "42", ChannelScope: pluginapi.ChatChannelScopePrivate, ActionData: "m:VRN-42:10"},
				{Kind: pluginapi.ChatEventKindCommand, EventID: "c-reload", MessageID: "m-4", UserID: "42", ChannelID: "42", ChannelScope: pluginapi.ChatChannelScopePrivate, Command: "reload"},
				{Kind: pluginapi.ChatEventKindCommand, EventID: "c-dev", MessageID: "m-5", UserID: "42", ChannelID: "42", ChannelScope: pluginapi.ChatChannelScopePrivate, Command: "developer", Text: "fleet"},
			},
		}}},
	}
	b := newTestProposalBridge(t, client, facade, plugins.IngressPolicy{
		AllowedUsers:         map[string]bool{"42": true},
		AllowedChannelID:     "42",
		AllowRemoteDecisions: true,
	}, nil)

	n, err := b.PollOnce(ctx)
	if err != nil || n != 5 {
		t.Fatalf("PollOnce(control) = (%d, %v), want (5, nil)", n, err)
	}
	if !slices.Equal(facade.cardDecisions, []string{"15:approve"}) {
		t.Fatalf("cardDecisions = %v, want [15:approve]", facade.cardDecisions)
	}
	if !slices.Equal(facade.answers, []string{"#77=Вариант A"}) {
		t.Fatalf("answers = %v, want [#77=Вариант A]", facade.answers)
	}
	if !slices.Equal(facade.devCommands, []string{"fleet:"}) {
		t.Fatalf("devCommands = %v, want [fleet:]", facade.devCommands)
	}
	if len(client.replies) != 5 {
		t.Fatalf("replies = %d, want 5", len(client.replies))
	}
	if calls := facade.snapshotCalls(); len(calls) != 0 {
		t.Fatalf("non-proposal commands must not invoke DecideProposal, got %+v", calls)
	}
}
