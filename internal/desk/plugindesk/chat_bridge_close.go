package plugindesk

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"vernier/pkg/pluginapi"
)

const (
	chatActionPrefixClose  = "cl:"
	chatCmdClose           = "close"
	chatCmdCloseAction     = "close_action"
	chatMaxCloseReasonRune = 2000
	chatMaxPendingCloses   = 64
	chatPendingCloseTTL    = 15 * time.Minute
)

type chatPendingCloseReason struct {
	reason    string
	expiresAt time.Time
}

type chatCloseReasonCache struct {
	mu      sync.Mutex
	entries map[string]chatPendingCloseReason
}

var chatPendingCloseReasons = &chatCloseReasonCache{
	entries: map[string]chatPendingCloseReason{},
}

// CloseTask is the default unsupported stub on UnimplementedDeskChatFacade.
func (UnimplementedDeskChatFacade) CloseTask(context.Context, string, string) (string, error) {
	return "", ErrChatActionUnsupported
}

// BuildChatCloseConfirmButtons builds inline Confirm/Cancel buttons for /close TASK-N.
func BuildChatCloseConfirmButtons(taskKey string) [][]pluginapi.ChatButton {
	key, ok := chatNormalizeTaskKey(taskKey)
	if !ok {
		return nil
	}
	confirmData := chatActionPrefixClose + key + ":confirm"
	cancelData := chatActionPrefixClose + "cancel"
	if len(confirmData) > pluginapi.DefaultMaxChatActionDataBytes || len(cancelData) > pluginapi.DefaultMaxChatActionDataBytes {
		return nil
	}
	return [][]pluginapi.ChatButton{{
		chatBtn("✅ Закрыть "+key, confirmData, pluginapi.ChatButtonStyleDanger),
		chatBtn("❌ Отмена", cancelData, pluginapi.ChatButtonStyleSecondary),
	}}
}

// FormatChatClosePreviewMarkdown formats the confirmation preview for /close TASK-N [reason].
func FormatChatClosePreviewMarkdown(taskKey, reason string) string {
	lines := []string{
		"**⚠️ Подтверждение закрытия задачи**",
		"• Задача: " + mdCode(taskKey),
		"• Статус: " + mdCode("cancelled") + " (отменена)",
	}
	if clean := chatSanitizeSingleLine(reason, 240); clean != "" {
		lines = append(lines, "• Причина: "+clean)
	}
	lines = append(lines, "", "Подтвердите закрытие кнопкой ниже или нажмите «Отмена».")
	return strings.Join(lines, "\n")
}

func (b *ChatBridge) handleClose(ctx context.Context, cmd pluginapi.IngressCommand, isAction bool) error {
	if err := b.requireRemoteDecisionGate(pluginapi.ChatChannelScope(cmd.ChatType)); err != nil {
		return err
	}
	ev, _ := ctx.Value(chatEventCtxKey{}).(pluginapi.ChatInboundEvent)
	ch := cmp.Or(strings.TrimSpace(ev.ChannelID), strings.TrimSpace(cmd.ChannelID), b.policy.AllowedChannelID)
	if !isAction {
		key, reason, err := chatParseCloseCommand(ev, cmd)
		if err != nil {
			return err
		}
		btns := BuildChatCloseConfirmButtons(key)
		if len(btns) == 0 {
			return errors.New("некорректный ключ задачи для закрытия")
		}
		chatPendingCloseReasons.store(chatCloseReasonKey(b.pluginID, ch, key), reason, b.now())
		chatSetMD(ctx, FormatChatClosePreviewMarkdown(key, reason), btns)
		return nil
	}
	act, key, err := chatParseCloseAction(ev.ActionData, cmp.Or(cmd.TaskKey, ev.TaskKey), cmp.Or(cmd.Text, ev.Text))
	if err != nil {
		return err
	}
	if act == "cancel" {
		if key != "" {
			chatPendingCloseReasons.delete(chatCloseReasonKey(b.pluginID, ch, key))
		} else {
			chatPendingCloseReasons.clearPrefix(b.pluginID + "|" + ch + "|")
		}
		chatSetReply(ctx, ChatSemanticMessage{Text: "Закрытие задачи отменено.", Format: pluginapi.ChatFormatPlain})
		return nil
	}
	reason := chatPendingCloseReasons.take(chatCloseReasonKey(b.pluginID, ch, key), b.now())
	reply, err := b.facade.CloseTask(ctx, key, reason)
	if err != nil {
		return err
	}
	chatSetMD(ctx, cmp.Or(strings.TrimSpace(reply), fmt.Sprintf("✅ Задача %s закрыта.", mdCode(key))), nil)
	return nil
}

func chatParseCloseCommand(ev pluginapi.ChatInboundEvent, cmd pluginapi.IngressCommand) (string, string, error) {
	rawKey := strings.TrimSpace(cmp.Or(cmd.TaskKey, ev.TaskKey))
	reason := strings.TrimSpace(cmp.Or(cmd.Text, ev.Text))
	if rawKey == "" {
		rawKey, reason = chatSplitFirstToken(reason)
	}
	key, ok := chatNormalizeTaskKey(rawKey)
	if !ok {
		return "", "", errors.New("укажите ключ задачи, например /close VRN-123 [причина]")
	}
	if utf8.RuneCountInString(reason) > chatMaxCloseReasonRune {
		return "", "", errors.New("причина закрытия не должна превышать 2000 символов")
	}
	return key, reason, nil
}

func chatSplitFirstToken(s string) (string, string) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", ""
	}
	idx := strings.IndexAny(s, " \t\r\n")
	if idx < 0 {
		return s, ""
	}
	return strings.TrimSpace(s[:idx]), strings.TrimSpace(s[idx+1:])
}

func chatParseCloseAction(actionData, fallbackTaskKey, fallbackText string) (string, string, error) {
	if rest, ok := strings.CutPrefix(strings.TrimSpace(actionData), chatActionPrefixClose); ok {
		if rest == "cancel" {
			return "cancel", "", nil
		}
		parts := strings.Split(rest, ":")
		if len(parts) == 2 {
			key, keyOK := chatNormalizeTaskKey(parts[0])
			act := strings.ToLower(strings.TrimSpace(parts[1]))
			if keyOK && (act == "confirm" || act == "cancel") {
				return act, key, nil
			}
		}
		return "", "", errors.New("некорректное действие закрытия задачи")
	}
	if strings.TrimSpace(actionData) != "" {
		return "", "", errors.New("некорректное действие закрытия задачи")
	}
	fields := strings.Fields(strings.ToLower(strings.TrimSpace(fallbackText)))
	act := ""
	if len(fields) > 0 {
		act = fields[len(fields)-1]
	}
	if act == "cancel" {
		key, _ := chatNormalizeTaskKey(fallbackTaskKey)
		return "cancel", key, nil
	}
	if act == "confirm" {
		if key, ok := chatNormalizeTaskKey(fallbackTaskKey); ok {
			return "confirm", key, nil
		}
	}
	return "", "", errors.New("некорректное действие закрытия задачи")
}

func chatCloseReasonKey(pluginID, channelID, taskKey string) string {
	return strings.TrimSpace(pluginID) + "|" + strings.TrimSpace(channelID) + "|" + strings.ToUpper(strings.TrimSpace(taskKey))
}

func (c *chatCloseReasonCache) store(key, reason string, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if reason == "" {
		delete(c.entries, key)
		return
	}
	c.pruneLocked(now)
	if len(c.entries) >= chatMaxPendingCloses {
		var oldestKey string
		var oldestExp time.Time
		for k, v := range c.entries {
			if oldestKey == "" || v.expiresAt.Before(oldestExp) {
				oldestKey, oldestExp = k, v.expiresAt
			}
		}
		if oldestKey != "" {
			delete(c.entries, oldestKey)
		}
	}
	c.entries[key] = chatPendingCloseReason{
		reason:    reason,
		expiresAt: now.Add(chatPendingCloseTTL),
	}
}

func (c *chatCloseReasonCache) take(key string, now time.Time) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.entries[key]
	delete(c.entries, key)
	if !ok || now.After(entry.expiresAt) {
		return ""
	}
	return entry.reason
}

func (c *chatCloseReasonCache) delete(key string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.entries, key)
}

func (c *chatCloseReasonCache) clearPrefix(prefix string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for k := range c.entries {
		if strings.HasPrefix(k, prefix) {
			delete(c.entries, k)
		}
	}
}

func (c *chatCloseReasonCache) pruneLocked(now time.Time) {
	for k, v := range c.entries {
		if now.After(v.expiresAt) {
			delete(c.entries, k)
		}
	}
}
