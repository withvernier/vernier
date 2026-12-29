package plugindesk

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"vernier/internal/plugins"
	"vernier/pkg/pluginapi"
)

type showRecordingFacade struct {
	UnimplementedDeskChatFacade
	mu    sync.Mutex
	calls []showCall
	msg   ChatSemanticMessage
	err   error
}

type showCall struct {
	taskKey   string
	redaction pluginapi.NotifyRedactionMode
}

func (f *showRecordingFacade) GetTaskDetails(_ context.Context, taskKey string, redaction pluginapi.NotifyRedactionMode) (ChatSemanticMessage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, showCall{taskKey: taskKey, redaction: redaction})
	if f.err != nil {
		return ChatSemanticMessage{}, f.err
	}
	if f.msg.Text != "" {
		return f.msg, nil
	}
	return ChatSemanticMessage{
		Text:   "**📋 [vernier] " + taskKey + "**\n• Статус: в работе",
		Format: pluginapi.ChatFormatMarkdown,
	}, nil
}

func (f *showRecordingFacade) snapshotCalls() []showCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]showCall, len(f.calls))
	copy(out, f.calls)
	return out
}

func newTestShowBridge(t *testing.T, client *fakeChatPluginClient, facade DeskChatFacade, mode pluginapi.NotifyRedactionMode, allowRemote bool) *ChatBridge {
	t.Helper()
	b, err := NewChatBridge(client, facade, ChatBridgeConfig{
		PluginID: "telegram-show",
		Policy: plugins.IngressPolicy{
			AllowedUsers:         map[string]bool{"101": true},
			AllowedChannelID:     "chat-1",
			AllowRemoteDecisions: allowRemote,
		},
		RedactionMode: mode,
		Now:           func() time.Time { return time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC) },
	})
	if err != nil {
		t.Fatalf("NewChatBridge: %v", err)
	}
	return b
}

func TestChatBridgeShowCommandAndRedaction(t *testing.T) {
	ctx := context.Background()

	t.Run("read-only /show works with AllowRemoteDecisions=false and passes redaction_mode", func(t *testing.T) {
		client := &fakeChatPluginClient{}
		facade := &showRecordingFacade{}
		b := newTestShowBridge(t, client, facade, pluginapi.NotifyRedactionMetadataOnly, false)

		if !b.processEvent(ctx, pluginapi.ChatInboundEvent{
			EventID:      "ev-show-1",
			MessageID:    "m-1",
			UserID:       "101",
			ChannelID:    "chat-1",
			ChannelScope: pluginapi.ChatChannelScopePrivate,
			Kind:         pluginapi.ChatEventKindCommand,
			Command:      "show",
			TaskKey:      "vrn-1402",
		}) {
			t.Fatalf("expected /show to succeed when AllowRemoteDecisions=false")
		}
		calls := facade.snapshotCalls()
		if len(calls) != 1 || calls[0].taskKey != "VRN-1402" || calls[0].redaction != pluginapi.NotifyRedactionMetadataOnly {
			t.Fatalf("GetTaskDetails calls = %+v, want [{VRN-1402 metadata_only}]", calls)
		}
		if len(client.replies) != 1 || !strings.Contains(client.replies[0].Text, "VRN-1402") || client.replies[0].Format != pluginapi.ChatFormatMarkdown {
			t.Fatalf("unexpected /show reply: %+v", client.replies)
		}
	})

	t.Run("parses task key from Text with custom project prefix and /help lists /show", func(t *testing.T) {
		client := &fakeChatPluginClient{}
		facade := &showRecordingFacade{}
		b := newTestShowBridge(t, client, facade, pluginapi.NotifyRedactionSummary, false)

		if !b.processEvent(ctx, pluginapi.ChatInboundEvent{
			EventID:      "ev-show-2",
			MessageID:    "m-2",
			UserID:       "101",
			ChannelID:    "chat-1",
			ChannelScope: pluginapi.ChatChannelScopePrivate,
			Kind:         pluginapi.ChatEventKindCommand,
			Command:      "show",
			Text:         "app-77",
		}) {
			t.Fatalf("expected /show with text-only key to succeed")
		}
		if !b.processEvent(ctx, pluginapi.ChatInboundEvent{
			EventID:      "ev-show-3",
			MessageID:    "m-3",
			UserID:       "101",
			ChannelID:    "chat-1",
			ChannelScope: pluginapi.ChatChannelScopePrivate,
			Kind:         pluginapi.ChatEventKindCommand,
			Command:      "show",
			Text:         "/show proj-9",
		}) {
			t.Fatalf("expected /show with prefixed text to succeed")
		}
		if !b.processEvent(ctx, pluginapi.ChatInboundEvent{
			EventID:      "ev-help-1",
			MessageID:    "m-4",
			UserID:       "101",
			ChannelID:    "chat-1",
			ChannelScope: pluginapi.ChatChannelScopePrivate,
			Kind:         pluginapi.ChatEventKindCommand,
			Command:      "help",
		}) {
			t.Fatalf("expected /help to succeed")
		}
		calls := facade.snapshotCalls()
		if len(calls) != 2 || calls[0].taskKey != "APP-77" || calls[1].taskKey != "PROJ-9" {
			t.Fatalf("unexpected GetTaskDetails calls: %+v", calls)
		}
		if len(client.replies) != 3 || !strings.Contains(client.replies[2].Text, "/show TASK-N") {
			t.Fatalf("expected /help to mention /show TASK-N, got %+v", client.replies)
		}
	})
}

func TestChatBridgeShowInvalidKeyErrorsAndSecretBlock(t *testing.T) {
	ctx := context.Background()

	t.Run("invalid or missing task key returns usage hint without calling facade", func(t *testing.T) {
		client := &fakeChatPluginClient{}
		facade := &showRecordingFacade{}
		b := newTestShowBridge(t, client, facade, pluginapi.NotifyRedactionSummary, false)

		if b.processEvent(ctx, pluginapi.ChatInboundEvent{
			EventID:      "ev-bad-1",
			MessageID:    "m-10",
			UserID:       "101",
			ChannelID:    "chat-1",
			ChannelScope: pluginapi.ChatChannelScopePrivate,
			Kind:         pluginapi.ChatEventKindCommand,
			Command:      "show",
			Text:         "not-a-key",
		}) {
			t.Fatalf("expected invalid /show key to fail")
		}
		if len(facade.snapshotCalls()) != 0 {
			t.Fatalf("invalid key must not invoke GetTaskDetails")
		}
		if len(client.replies) != 1 || !strings.Contains(client.replies[0].Text, "/show VRN-123") {
			t.Fatalf("expected helpful usage hint, got %+v", client.replies)
		}
	})

	t.Run("backend error is returned clearly", func(t *testing.T) {
		client := &fakeChatPluginClient{}
		facade := &showRecordingFacade{err: errors.New("задача VRN-999 не найдена")}
		b := newTestShowBridge(t, client, facade, pluginapi.NotifyRedactionSummary, false)

		if b.processEvent(ctx, pluginapi.ChatInboundEvent{
			EventID:      "ev-notfound-1",
			MessageID:    "m-11",
			UserID:       "101",
			ChannelID:    "chat-1",
			ChannelScope: pluginapi.ChatChannelScopePrivate,
			Kind:         pluginapi.ChatEventKindCommand,
			Command:      "show",
			TaskKey:      "VRN-999",
		}) {
			t.Fatalf("expected backend error to fail event")
		}
		if len(client.replies) != 1 || !strings.Contains(client.replies[0].Text, "задача VRN-999 не найдена") {
			t.Fatalf("expected clear error text, got %+v", client.replies)
		}
	})

	t.Run("egress secret filter blocks leaked secret in facade output", func(t *testing.T) {
		client := &fakeChatPluginClient{}
		secret := "ghp_" + "1234567890abcdefghijklmnopqrstuvwxyzABCD"
		facade := &showRecordingFacade{
			msg: ChatSemanticMessage{
				Text:   "**📋 [vernier] VRN-10**\n• Токен: " + secret,
				Format: pluginapi.ChatFormatMarkdown,
			},
		}
		b := newTestShowBridge(t, client, facade, pluginapi.NotifyRedactionSummary, false)

		if !b.processEvent(ctx, pluginapi.ChatInboundEvent{
			EventID:      "ev-sec-1",
			MessageID:    "m-12",
			UserID:       "101",
			ChannelID:    "chat-1",
			ChannelScope: pluginapi.ChatChannelScopePrivate,
			Kind:         pluginapi.ChatEventKindCommand,
			Command:      "show",
			TaskKey:      "VRN-10",
		}) {
			t.Fatalf("expected /show event to complete with blocked reply")
		}
		if len(client.replies) != 1 {
			t.Fatalf("replies len = %d, want 1", len(client.replies))
		}
		if strings.Contains(client.replies[0].Text, secret) {
			t.Fatalf("secret leaked into reply: %q", client.replies[0].Text)
		}
		if client.replies[0].Text != chatSecretBlockedMsg {
			t.Fatalf("expected chatSecretBlockedMsg, got %q", client.replies[0].Text)
		}
	})
}
