package desk

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/plugindesk"
	"vernier/internal/desk/runtime"
)

// CloseTask closes an open task or empty group as cancelled on behalf of the interactive operator.
func (f appChatSurfaceFacade) CloseTask(ctx context.Context, taskKey, reason string) (string, error) {
	q, err := chatDeskQueries(f.app)
	if err != nil {
		return "", err
	}
	key, ok := plugindesk.NormalizeWatchTaskKey(taskKey)
	if !ok {
		return "", errors.New("некорректный ключ задачи: ожидается формат TASK-N")
	}
	num, ok := parseChatCloseTaskNumber(key)
	if !ok {
		return "", errors.New("некорректный номер задачи")
	}
	opCtx := runtime.ChatOperatorContext(ctx)
	num32 := int32(num)
	row, err := q.WorkGetTaskForCloseByNumber(opCtx, &num32)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", fmt.Errorf("задача %s не найдена", key)
	}
	if err != nil {
		return "", err
	}
	rev, err := q.GetDeskRev(opCtx)
	if err != nil {
		return "", err
	}
	cleanReason := strings.TrimSpace(reason)
	if err := chatApplyCmd(f.app, opCtx, Command{
		Action: "close_task",
		Task:   row.ID,
		Status: "cancelled",
		Reason: cleanReason,
		Rev:    rev,
	}); err != nil {
		return "", err
	}
	entity := "Задача"
	if row.Kind == "group" {
		entity = "Группа"
	}
	msg := fmt.Sprintf("✅ %s `%s` закрыта (cancelled).", entity, key)
	if cleanReason != "" {
		msg += "\n• Причина: " + cleanReason
	}
	return msg, nil
}

func parseChatCloseTaskNumber(normalizedKey string) (int, bool) {
	idx := strings.LastIndexByte(normalizedKey, '-')
	if idx < 0 || idx+1 >= len(normalizedKey) {
		return 0, false
	}
	num, err := strconv.Atoi(normalizedKey[idx+1:])
	if err != nil || num <= 0 {
		return 0, false
	}
	return num, true
}
