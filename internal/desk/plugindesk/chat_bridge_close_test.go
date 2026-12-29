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

type closeRecordingFacade struct {
	UnimplementedDeskChatFacade
	mu        sync.Mutex
	calls     []closeCall
	reply     string
	closeErr  error
}

type closeCall struct {
	taskKey string
	reason  string
}

func (f *closeRecordingFacade) CloseTask(_ context.Context, taskKey, reason string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, closeCall{taskKey: taskKey, reason: reason})
	if f.closeErr != nil {
		return "", f.closeErr
	}
	if f.reply != "" {
		return f.reply, nil
	}
	return "✅ Задача `" + taskKey + "` закрыта (cancelled).", nil
}

func (f *closeRecordingFacade) snapshotCalls() []closeCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]closeCall, len(f.calls))
	copy(out, f.calls)
	return out
}

func newTestCloseBridge(t *testing.T, client *fakeChatPluginClient, facade DeskChatFacade, allowRemote bool) *ChatBridge {
	t.Helper()
	t.Cleanup(func() {
		chatPendingCloseReasons.clearPrefix("telegram-close|chat-1|")
	})
	b, err := NewChatBridge(client, facade, ChatBridgeConfig{
		PluginID: "telegram-close",
		Policy: plugins.IngressPolicy{
			AllowedUsers:         map[string]bool{"101": true},
			AllowedChannelID:     "chat-1",
			AllowRemoteDecisions: allowRemote,
		},
		Now: func() time.Time { return time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC) },
	})
	if err != nil {
		t.Fatalf("NewChatBridge: %v", err)
	}
	return b
}

func TestChatBridgeClosePreviewAndConfirmFlow(t *testing.T) {
	client := &fakeChatPluginClient{}
	facade := &closeRecordingFacade{}
	b := newTestCloseBridge(t, client, facade, true)
	ctx := context.Background()

	// 1. /close VRN-1401 с причиной показывает превью и кнопки подтверждения, но не вызывает CloseTask.
	ok := b.processEvent(ctx, pluginapi.ChatInboundEvent{
		EventID:      "ev-close-1",
		MessageID:    "m-10",
		UserID:       "101",
		ChannelID:    "chat-1",
		ChannelScope: pluginapi.ChatChannelScopePrivate,
		Kind:         pluginapi.ChatEventKindCommand,
		Command:      "close",
		TaskKey:      "VRN-1401",
		Text:         "дубликат старой задачи",
	})
	if !ok {
		t.Fatalf("expected /close preview to succeed")
	}
	if calls := facade.snapshotCalls(); len(calls) != 0 {
		t.Fatalf("preview must not invoke CloseTask, got %+v", calls)
	}
	if len(client.replies) != 1 {
		t.Fatalf("replies len = %d, want 1", len(client.replies))
	}
	preview := client.replies[0]
	if !strings.Contains(preview.Text, "VRN-1401") || !strings.Contains(preview.Text, "дубликат старой задачи") {
		t.Fatalf("unexpected preview text: %q", preview.Text)
	}
	if len(preview.Buttons) != 1 || len(preview.Buttons[0]) != 2 ||
		preview.Buttons[0][0].ActionData != "cl:VRN-1401:confirm" ||
		preview.Buttons[0][1].ActionData != "cl:cancel" {
		t.Fatalf("unexpected close confirm buttons: %+v", preview.Buttons)
	}

	// 2. Подтверждение по cl:VRN-1401:confirm вызывает CloseTask с сохранённой причиной.
	ok = b.processEvent(ctx, pluginapi.ChatInboundEvent{
		EventID:       "ev-close-2",
		MessageID:     "m-11",
		ActionEventID: "cb-1",
		UserID:        "101",
		ChannelID:     "chat-1",
		ChannelScope:  pluginapi.ChatChannelScopePrivate,
		Kind:          pluginapi.ChatEventKindAction,
		Command:       "close_action",
		ActionData:    "cl:VRN-1401:confirm",
	})
	if !ok {
		t.Fatalf("expected cl:VRN-1401:confirm to succeed")
	}
	calls := facade.snapshotCalls()
	if len(calls) != 1 || calls[0].taskKey != "VRN-1401" || calls[0].reason != "дубликат старой задачи" {
		t.Fatalf("CloseTask calls = %+v, want [{VRN-1401 дубликат старой задачи}]", calls)
	}
	if len(client.replies) != 2 || !strings.Contains(client.replies[1].Text, "VRN-1401") {
		t.Fatalf("unexpected confirm reply: %+v", client.replies)
	}
	if len(client.acks) != 1 || !client.acks[0].Accepted {
		t.Fatalf("expected accepted AckAction, got %+v", client.acks)
	}

	// 3. /close с ключом и причиной внутри Text (не-VRN префикс проекта).
	ok = b.processEvent(ctx, pluginapi.ChatInboundEvent{
		EventID:      "ev-close-3",
		MessageID:    "m-12",
		UserID:       "101",
		ChannelID:    "chat-1",
		ChannelScope: pluginapi.ChatChannelScopePrivate,
		Kind:         pluginapi.ChatEventKindCommand,
		Command:      "close",
		Text:         "app-77 устарела",
	})
	if !ok {
		t.Fatalf("expected /close with text-only args to succeed")
	}
	if len(client.replies) != 3 || client.replies[2].Buttons[0][0].ActionData != "cl:APP-77:confirm" {
		t.Fatalf("unexpected buttons for APP-77: %+v", client.replies[2].Buttons)
	}
}

func TestChatBridgeCloseCancelDoesNotCallBackend(t *testing.T) {
	client := &fakeChatPluginClient{}
	facade := &closeRecordingFacade{}
	b := newTestCloseBridge(t, client, facade, true)
	ctx := context.Background()

	// Показываем превью с причиной, затем отменяем через cl:cancel.
	if !b.processEvent(ctx, pluginapi.ChatInboundEvent{
		EventID:      "ev-cancel-1",
		MessageID:    "m-20",
		UserID:       "101",
		ChannelID:    "chat-1",
		ChannelScope: pluginapi.ChatChannelScopePrivate,
		Kind:         pluginapi.ChatEventKindCommand,
		Command:      "close",
		TaskKey:      "VRN-42",
		Text:         "не нужна",
	}) {
		t.Fatalf("expected /close preview to succeed")
	}

	if !b.processEvent(ctx, pluginapi.ChatInboundEvent{
		EventID:       "ev-cancel-2",
		MessageID:     "m-21",
		ActionEventID: "cb-cancel-1",
		UserID:        "101",
		ChannelID:     "chat-1",
		ChannelScope:  pluginapi.ChatChannelScopePrivate,
		Kind:          pluginapi.ChatEventKindAction,
		Command:       "close_action",
		ActionData:    "cl:cancel",
	}) {
		t.Fatalf("expected cl:cancel to succeed")
	}

	if !b.processEvent(ctx, pluginapi.ChatInboundEvent{
		EventID:       "ev-cancel-3",
		MessageID:     "m-22",
		ActionEventID: "cb-cancel-2",
		UserID:        "101",
		ChannelID:     "chat-1",
		ChannelScope:  pluginapi.ChatChannelScopePrivate,
		Kind:          pluginapi.ChatEventKindAction,
		Command:       "close_action",
		ActionData:    "cl:VRN-42:cancel",
	}) {
		t.Fatalf("expected cl:VRN-42:cancel to succeed")
	}

	if calls := facade.snapshotCalls(); len(calls) != 0 {
		t.Fatalf("cancel must never call CloseTask, got %+v", calls)
	}
	if len(client.replies) != 3 || !strings.Contains(client.replies[1].Text, "отменено") {
		t.Fatalf("unexpected cancel reply: %+v", client.replies)
	}
}

func TestChatBridgeCloseRemoteDecisionGate(t *testing.T) {
	ctx := context.Background()

	t.Run("disabled remote decisions blocks slash and callback", func(t *testing.T) {
		client := &fakeChatPluginClient{}
		facade := &closeRecordingFacade{}
		b := newTestCloseBridge(t, client, facade, false)

		if b.processEvent(ctx, pluginapi.ChatInboundEvent{
			EventID:      "ev-gate-1",
			MessageID:    "m-30",
			UserID:       "101",
			ChannelID:    "chat-1",
			ChannelScope: pluginapi.ChatChannelScopePrivate,
			Kind:         pluginapi.ChatEventKindCommand,
			Command:      "close",
			TaskKey:      "VRN-1401",
		}) {
			t.Fatalf("expected /close to be blocked when AllowRemoteDecisions=false")
		}
		if b.processEvent(ctx, pluginapi.ChatInboundEvent{
			EventID:       "ev-gate-2",
			MessageID:     "m-31",
			ActionEventID: "cb-gate-1",
			UserID:        "101",
			ChannelID:     "chat-1",
			ChannelScope:  pluginapi.ChatChannelScopePrivate,
			Kind:          pluginapi.ChatEventKindAction,
			Command:       "close_action",
			ActionData:    "cl:VRN-1401:confirm",
		}) {
			t.Fatalf("expected cl:confirm to be blocked when AllowRemoteDecisions=false")
		}
		if len(facade.snapshotCalls()) != 0 {
			t.Fatalf("blocked requests must not call CloseTask")
		}
		if len(client.acks) != 1 || client.acks[0].Accepted {
			t.Fatalf("expected rejected AckAction, got %+v", client.acks)
		}
	})

	t.Run("group chat blocks slash and callback even when remote enabled", func(t *testing.T) {
		client := &fakeChatPluginClient{}
		facade := &closeRecordingFacade{}
		b := newTestCloseBridge(t, client, facade, true)

		if b.processEvent(ctx, pluginapi.ChatInboundEvent{
			EventID:      "ev-gate-3",
			MessageID:    "m-32",
			UserID:       "101",
			ChannelID:    "chat-1",
			ChannelScope: pluginapi.ChatChannelScopeGroup,
			Kind:         pluginapi.ChatEventKindCommand,
			Command:      "close",
			TaskKey:      "VRN-1401",
		}) {
			t.Fatalf("expected group /close to be blocked")
		}
		if b.processEvent(ctx, pluginapi.ChatInboundEvent{
			EventID:       "ev-gate-4",
			MessageID:     "m-33",
			ActionEventID: "cb-gate-2",
			UserID:        "101",
			ChannelID:     "chat-1",
			ChannelScope:  pluginapi.ChatChannelScopeGroup,
			Kind:          pluginapi.ChatEventKindAction,
			Command:       "close_action",
			ActionData:    "cl:VRN-1401:confirm",
		}) {
			t.Fatalf("expected group cl:confirm to be blocked")
		}
		if len(facade.snapshotCalls()) != 0 {
			t.Fatalf("group requests must not call CloseTask")
		}
	})
}

func TestChatBridgeCloseBackendValidationErrorReturnsClearText(t *testing.T) {
	client := &fakeChatPluginClient{}
	facade := &closeRecordingFacade{
		closeErr: errors.New("Нельзя закрыть задачу с активным запуском. Сначала остановите запуск."),
	}
	b := newTestCloseBridge(t, client, facade, true)
	ctx := context.Background()

	// 1. Невалидный ключ в /close возвращает понятную подсказку.
	if b.processEvent(ctx, pluginapi.ChatInboundEvent{
		EventID:      "ev-err-1",
		MessageID:    "m-40",
		UserID:       "101",
		ChannelID:    "chat-1",
		ChannelScope: pluginapi.ChatChannelScopePrivate,
		Kind:         pluginapi.ChatEventKindCommand,
		Command:      "close",
		Text:         "invalid-key",
	}) {
		t.Fatalf("expected invalid /close key to fail")
	}
	if len(client.replies) != 1 || !strings.Contains(client.replies[0].Text, "/close VRN-123") {
		t.Fatalf("expected helpful usage hint, got %+v", client.replies)
	}

	// 2. Ошибка валидации backend при подтверждении возвращается понятным текстом.
	if b.processEvent(ctx, pluginapi.ChatInboundEvent{
		EventID:       "ev-err-2",
		MessageID:     "m-41",
		ActionEventID: "cb-err-1",
		UserID:        "101",
		ChannelID:     "chat-1",
		ChannelScope:  pluginapi.ChatChannelScopePrivate,
		Kind:          pluginapi.ChatEventKindAction,
		Command:       "close_action",
		ActionData:    "cl:VRN-99:confirm",
	}) {
		t.Fatalf("expected backend validation error to fail event")
	}
	if len(facade.snapshotCalls()) != 1 {
		t.Fatalf("expected 1 CloseTask call, got %+v", facade.snapshotCalls())
	}
	if len(client.replies) != 2 || !strings.Contains(client.replies[1].Text, "Нельзя закрыть задачу с активным запуском") {
		t.Fatalf("expected clear backend validation error in reply, got %+v", client.replies)
	}
	if len(client.acks) != 1 || client.acks[0].Accepted || !strings.Contains(client.acks[0].AckText, "Нельзя закрыть задачу с активным запуском") {
		t.Fatalf("expected clear backend validation error in AckAction, got %+v", client.acks)
	}
}
