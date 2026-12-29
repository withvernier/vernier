package desk

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/plugindesk"
	"vernier/internal/desk/runtime"
	"vernier/internal/plugins"
	"vernier/pkg/pluginapi"
)

func mustApplyOperatorCmd(t *testing.T, a *App, ctx context.Context, cmd Command) (string, int64) {
	t.Helper()
	opCtx := runtime.ChatOperatorContext(ctx)
	rev, err := dbgen.New(a.db).GetDeskRev(opCtx)
	if err != nil {
		t.Fatalf("GetDeskRev: %v", err)
	}
	cmd.Rev = rev
	res, err := applyChange(a, opCtx, cmd)
	if err != nil {
		t.Fatalf("applyChange(%s): %v", cmd.Action, err)
	}
	return res.Task, res.Request
}

func chatCloseTaskNumberByID(t *testing.T, a *App, ctx context.Context, taskID string) int {
	t.Helper()
	row, err := dbgen.New(a.db).WorkGetTaskForCloseByID(ctx, taskID)
	if err != nil {
		t.Fatalf("WorkGetTaskForCloseByID(%s): %v", taskID, err)
	}
	if row.Number == nil || *row.Number <= 0 {
		t.Fatalf("task %s has invalid number: %v", taskID, row.Number)
	}
	return int(*row.Number)
}

func TestChatSurfaceCloseTaskAndEmptyGroup(t *testing.T) {
	requireDeskPostgres(t)
	a := openSharedProjectApp(t, filepath.Join(t.TempDir(), "data"), "", "main")
	ctx := t.Context()
	facade := newAppChatSurfaceFacade(a)
	q := dbgen.New(a.db)

	// 1. Закрытие обычной открытой задачи.
	taskID, _ := mustApplyOperatorCmd(t, a, ctx, Command{Action: "create", Title: "Открытая задача для /close"})
	taskKey := fmt.Sprintf("VRN-%d", chatCloseTaskNumberByID(t, a, ctx, taskID))

	reply, err := facade.CloseTask(ctx, taskKey, "устарела")
	if err != nil {
		t.Fatalf("CloseTask(%s): %v", taskKey, err)
	}
	if !strings.Contains(reply, taskKey) || !strings.Contains(reply, "устарела") {
		t.Fatalf("unexpected CloseTask reply: %q", reply)
	}
	row, err := q.WorkGetTaskForCloseByID(ctx, taskID)
	if err != nil || row.ClosedStatus != "cancelled" {
		t.Fatalf("expected closed_status=cancelled, got row=%+v err=%v", row, err)
	}

	// Повторное закрытие уже закрытой задачи возвращает понятную ошибку.
	if _, err := facade.CloseTask(ctx, taskKey, ""); err == nil || !strings.Contains(err.Error(), "Задача уже закрыта") {
		t.Fatalf("expected already-closed error, got %v", err)
	}

	// 2. Группа с открытым ребёнком не закрывается, а после закрытия ребёнка — закрывается.
	groupID, _ := mustApplyOperatorCmd(t, a, ctx, Command{Action: "create", Title: "Группа для /close", Group: true})
	groupKey := fmt.Sprintf("VRN-%d", chatCloseTaskNumberByID(t, a, ctx, groupID))
	childID, _ := mustApplyOperatorCmd(t, a, ctx, Command{Action: "create", Title: "Дочерняя задача", Parent: groupID})
	childKey := fmt.Sprintf("VRN-%d", chatCloseTaskNumberByID(t, a, ctx, childID))

	if _, err := facade.CloseTask(ctx, groupKey, "закрываем группу"); err == nil || !strings.Contains(err.Error(), "Нельзя закрыть группу с открытыми дочерними задачами") {
		t.Fatalf("expected open-children error for group %s, got %v", groupKey, err)
	}
	groupRow, err := q.WorkGetTaskForCloseByID(ctx, groupID)
	if err != nil || groupRow.ClosedStatus != "" {
		t.Fatalf("group with open child must stay open, got %+v err=%v", groupRow, err)
	}

	if _, err := facade.CloseTask(ctx, childKey, "закрыли ребёнка"); err != nil {
		t.Fatalf("CloseTask(child %s): %v", childKey, err)
	}
	groupReply, err := facade.CloseTask(ctx, groupKey, "пустая группа")
	if err != nil {
		t.Fatalf("CloseTask(empty group %s): %v", groupKey, err)
	}
	if !strings.Contains(groupReply, "Группа") || !strings.Contains(groupReply, groupKey) {
		t.Fatalf("unexpected empty group reply: %q", groupReply)
	}
	groupRow, err = q.WorkGetTaskForCloseByID(ctx, groupID)
	if err != nil || groupRow.ClosedStatus != "cancelled" {
		t.Fatalf("expected empty group closed_status=cancelled, got %+v err=%v", groupRow, err)
	}

	// 3. Некорректный ключ и несуществующая задача.
	if _, err := facade.CloseTask(ctx, "bad-key", ""); err == nil || !strings.Contains(err.Error(), "некорректный ключ задачи") {
		t.Fatalf("expected invalid key error, got %v", err)
	}
	if _, err := facade.CloseTask(ctx, "VRN-999999", ""); err == nil || !strings.Contains(err.Error(), "не найдена") {
		t.Fatalf("expected not-found error, got %v", err)
	}
}

func TestChatSurfaceCloseRejectsActiveRun(t *testing.T) {
	requireDeskPostgres(t)
	f := newProjectFixture(t)
	a := f.app
	ctx := t.Context()
	facade := newAppChatSurfaceFacade(a)
	q := dbgen.New(a.db)

	taskID, _ := mustApplyOperatorCmd(t, a, ctx, Command{Action: "create", Repo: a.project, Title: "Задача с активным запуском"})
	taskKey := fmt.Sprintf("VRN-%d", chatCloseTaskNumberByID(t, a, ctx, taskID))
	_, planReq := mustApplyOperatorCmd(t, a, ctx, Command{
		Action: "plan",
		Task:   taskID,
		Rows:   []Criteria{{Text: "Выполнить работу"}},
	})
	mustApplyOperatorCmd(t, a, ctx, Command{Action: "approve", ID: planReq})
	mustApplyOperatorCmd(t, a, ctx, Command{
		Action: "start",
		Task:   taskID,
		Part:   "R1",
		Root:   a.repos[a.project].Path,
		Branch: "feat/one",
		SHA:    f.git("rev-parse", "HEAD"),
		Holder: "test-agent-close",
	})

	_, err := facade.CloseTask(ctx, taskKey, "попытка закрыть во время запуска")
	if err == nil || !strings.Contains(err.Error(), "Нельзя закрыть задачу с активным запуском") {
		t.Fatalf("expected active-run rejection, got %v", err)
	}
	row, rowErr := q.WorkGetTaskForCloseByID(ctx, taskID)
	if rowErr != nil || row.ClosedStatus != "" {
		t.Fatalf("task with active run must remain open, got row=%+v err=%v", row, rowErr)
	}
}

func TestChatSurfaceCloseEndToEndBridgeCancelAndValidation(t *testing.T) {
	requireDeskPostgres(t)
	a := openSharedProjectApp(t, filepath.Join(t.TempDir(), "data"), "", "main")
	ctx := t.Context()
	facade := newAppChatSurfaceFacade(a)
	q := dbgen.New(a.db)

	taskID, _ := mustApplyOperatorCmd(t, a, ctx, Command{Action: "create", Title: "Задача для отмены через cl:cancel"})
	taskKey := fmt.Sprintf("VRN-%d", chatCloseTaskNumberByID(t, a, ctx, taskID))

	groupID, _ := mustApplyOperatorCmd(t, a, ctx, Command{Action: "create", Title: "Группа с ребёнком", Group: true})
	groupKey := fmt.Sprintf("VRN-%d", chatCloseTaskNumberByID(t, a, ctx, groupID))
	mustApplyOperatorCmd(t, a, ctx, Command{Action: "create", Title: "Открытый ребёнок", Parent: groupID})

	client := &stubClosePollClient{
		events: []pluginapi.ChatInboundEvent{
			{
				EventID:      "e-1",
				MessageID:    "msg-1",
				UserID:       "user-1",
				ChannelID:    "chat-1",
				ChannelScope: pluginapi.ChatChannelScopePrivate,
				Kind:         pluginapi.ChatEventKindCommand,
				Command:      "close",
				TaskKey:      taskKey,
				Text:         "передумал",
			},
			{
				EventID:       "e-2",
				MessageID:     "msg-2",
				ActionEventID: "cb-cancel",
				UserID:        "user-1",
				ChannelID:     "chat-1",
				ChannelScope:  pluginapi.ChatChannelScopePrivate,
				Kind:          pluginapi.ChatEventKindAction,
				Command:       "close_action",
				ActionData:    "cl:cancel",
			},
			{
				EventID:       "e-3",
				MessageID:     "msg-3",
				ActionEventID: "cb-group-confirm",
				UserID:        "user-1",
				ChannelID:     "chat-1",
				ChannelScope:  pluginapi.ChatChannelScopePrivate,
				Kind:          pluginapi.ChatEventKindAction,
				Command:       "close_action",
				ActionData:    "cl:" + groupKey + ":confirm",
			},
		},
	}

	bridge, err := plugindesk.NewChatBridge(client, facade, plugindesk.ChatBridgeConfig{
		PluginID: "telegram-e2e-close",
		Policy: plugins.IngressPolicy{
			AllowedUsers:         map[string]bool{"user-1": true},
			AllowedChannelID:     "chat-1",
			AllowRemoteDecisions: true,
		},
	})
	if err != nil {
		t.Fatalf("NewChatBridge: %v", err)
	}
	if _, err := bridge.PollOnce(ctx); err != nil {
		t.Fatalf("PollOnce: %v", err)
	}

	// После cl:cancel задача должна остаться открытой.
	row, err := q.WorkGetTaskForCloseByID(ctx, taskID)
	if err != nil || row.ClosedStatus != "" {
		t.Fatalf("cl:cancel must not close task %s, got %+v err=%v", taskKey, row, err)
	}
	// Ошибка валидации backend для группы с открытым ребёнком должна вернуться понятным текстом.
	foundValidationErr := false
	for _, r := range client.replies {
		if strings.Contains(r.Text, "Нельзя закрыть группу с открытыми дочерними задачами") {
			foundValidationErr = true
			break
		}
	}
	if !foundValidationErr {
		t.Fatalf("expected backend validation error reply for group %s, got replies: %+v", groupKey, client.replies)
	}
}

type stubClosePollClient struct {
	stubChatPluginClient
	events  []pluginapi.ChatInboundEvent
	polled  bool
	replies []pluginapi.ChatReplyParams
}

func (c *stubClosePollClient) PollOnce(context.Context, string, pluginapi.ChatPollOnceParams) (pluginapi.ChatPollOnceResult, error) {
	if c.polled {
		return pluginapi.ChatPollOnceResult{}, nil
	}
	c.polled = true
	return pluginapi.ChatPollOnceResult{NextCursor: "1", Events: c.events}, nil
}

func (c *stubClosePollClient) Reply(_ context.Context, _ string, p pluginapi.ChatReplyParams) (pluginapi.ChatReplyResult, error) {
	c.replies = append(c.replies, p)
	return pluginapi.ChatReplyResult{MessageID: fmt.Sprintf("reply-%d", len(c.replies)), Delivered: true}, nil
}
