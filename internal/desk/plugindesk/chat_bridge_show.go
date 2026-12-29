package plugindesk

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"

	"vernier/pkg/pluginapi"
)

const chatCmdShow = "show"

// GetTaskDetails is the default unsupported stub on UnimplementedDeskChatFacade.
func (UnimplementedDeskChatFacade) GetTaskDetails(context.Context, string, pluginapi.NotifyRedactionMode) (ChatSemanticMessage, error) {
	return ChatSemanticMessage{}, ErrChatActionUnsupported
}

func (b *ChatBridge) handleShow(ctx context.Context, cmd pluginapi.IngressCommand) error {
	ev, _ := ctx.Value(chatEventCtxKey{}).(pluginapi.ChatInboundEvent)
	key, err := chatParseShowCommand(ev, cmd)
	if err != nil {
		return err
	}
	msg, err := b.facade.GetTaskDetails(ctx, key, b.redactionMode)
	if err != nil {
		return err
	}
	if strings.TrimSpace(msg.Text) == "" {
		msg = ChatSemanticMessage{
			Text:   fmt.Sprintf("Задача %s не найдена.", mdCode(key)),
			Format: pluginapi.ChatFormatMarkdown,
		}
	}
	if msg.Format == "" {
		msg.Format = pluginapi.ChatFormatMarkdown
	}
	chatSetReply(ctx, msg)
	return nil
}

func chatParseShowCommand(ev pluginapi.ChatInboundEvent, cmd pluginapi.IngressCommand) (string, error) {
	rawKey := strings.TrimSpace(cmp.Or(cmd.TaskKey, ev.TaskKey))
	if rawKey == "" {
		text := strings.TrimSpace(cmp.Or(cmd.Text, ev.Text))
		first, rest := chatSplitFirstToken(text)
		if strings.EqualFold(first, "/show") || strings.EqualFold(first, "show") {
			rawKey, _ = chatSplitFirstToken(rest)
		} else {
			rawKey = first
		}
	}
	key, ok := chatNormalizeTaskKey(rawKey)
	if !ok {
		return "", errors.New("укажите ключ задачи, например /show VRN-123")
	}
	return key, nil
}
