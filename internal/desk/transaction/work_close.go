package transaction

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/core/planning"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
)

func (w Work) resolveTaskForClose(ref string, forUpdate bool) (id string, number int, kind, state, closedStatus string, err error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return "", 0, "", "", "", pgx.ErrNoRows
	}
	q := dbgen.New(w.Tx)
	upper := strings.ToUpper(ref)
	if planning.IsTask(upper) {
		num, convErr := strconv.Atoi(strings.TrimPrefix(upper, "VRN-"))
		if convErr != nil {
			return "", 0, "", "", "", pgx.ErrNoRows
		}
		num32 := int32(num)
		if forUpdate {
			row, qErr := q.WorkLockTaskForCloseByNumber(w.Context, &num32)
			if qErr != nil {
				return "", 0, "", "", "", qErr
			}
			var n int
			if row.Number != nil {
				n = int(*row.Number)
			}
			return row.ID, n, row.Kind, row.WorkState, row.ClosedStatus, nil
		}
		row, qErr := q.WorkGetTaskForCloseByNumber(w.Context, &num32)
		if qErr != nil {
			return "", 0, "", "", "", qErr
		}
		var n int
		if row.Number != nil {
			n = int(*row.Number)
		}
		return row.ID, n, row.Kind, row.WorkState, row.ClosedStatus, nil
	}
	if forUpdate {
		row, qErr := q.WorkLockTaskForCloseByID(w.Context, ref)
		if qErr != nil {
			return "", 0, "", "", "", qErr
		}
		var n int
		if row.Number != nil {
			n = int(*row.Number)
		}
		return row.ID, n, row.Kind, row.WorkState, row.ClosedStatus, nil
	}
	row, qErr := q.WorkGetTaskForCloseByID(w.Context, ref)
	if qErr != nil {
		return "", 0, "", "", "", qErr
	}
	var n int
	if row.Number != nil {
		n = int(*row.Number)
	}
	return row.ID, n, row.Kind, row.WorkState, row.ClosedStatus, nil
}

func (w Work) checkSupersedeCycle(taskID, targetID string) error {
	if targetID == taskID {
		return problem("Задача не может быть дубликатом самой себя")
	}
	visited := map[string]struct{}{taskID: {}}
	for deskkit.IsUUID(targetID) {
		targetID = strings.ToLower(targetID)
		if _, seen := visited[targetID]; seen {
			return problem("Замена задачи создаёт цикл")
		}
		visited[targetID] = struct{}{}
		// Only stored task IDs are edges. Empty and legacy external references end the walk.
		err := w.QueryRow(w.Context, `SELECT COALESCE(superseded_by_task, '') FROM task WHERE id = $1::uuid`, targetID).Scan(&targetID)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func (w Work) closeTask(c Command, out *Result) (string, error) {
	taskRef := strings.TrimSpace(c.Task)
	if taskRef == "" {
		return "", problem("Укажите задачу")
	}
	supersededByRef := strings.TrimSpace(c.SupersededBy)
	if supersededByRef != "" {
		// Serialize replacement checks and writes through commit, before locking the source row.
		if _, err := w.Exec(w.Context, `SELECT pg_advisory_xact_lock(hashtext(current_schema()), hashtext('vernier.task.superseded_by'))`); err != nil {
			return "", err
		}
	}
	taskID, _, kind, workState, closedStatus, err := w.resolveTaskForClose(taskRef, true)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", problem("Задача не найдена")
	}
	if err != nil {
		return "", err
	}
	if kind == "group" {
		return "", problem("Группу задач нельзя закрыть")
	}
	if closedStatus != "" {
		return "", problem("Задача уже закрыта")
	}
	if workState == "evidence_complete" {
		return "", problem("Завершённую задачу нельзя закрыть")
	}
	q := dbgen.New(w.Tx)
	activeRuns, err := q.WorkCountActiveRunsForTask(w.Context, taskID)
	if err != nil {
		return "", err
	}
	if activeRuns > 0 {
		return "", problem("Нельзя закрыть задачу с активным запуском. Сначала остановите запуск.")
	}
	status := strings.ToLower(strings.TrimSpace(c.Status))
	if status == "" {
		if supersededByRef != "" {
			status = "superseded"
		} else {
			status = "cancelled"
		}
	}
	if status != "cancelled" && status != "superseded" {
		return "", problem("Укажите статус закрытия: cancelled или superseded")
	}
	var supersededByID, supersededByKey string
	if supersededByRef != "" {
		targetID, targetNum, _, _, _, lookupErr := w.resolveTaskForClose(supersededByRef, false)
		if errors.Is(lookupErr, pgx.ErrNoRows) {
			return "", problem("Основная задача (superseded_by) не найдена")
		}
		if lookupErr != nil {
			return "", lookupErr
		}
		if err := w.checkSupersedeCycle(taskID, targetID); err != nil {
			return "", err
		}
		supersededByID = targetID
		supersededByKey = fmt.Sprintf("VRN-%d", targetNum)
	}
	reason := strings.TrimSpace(c.Reason)
	if reason == "" {
		reason = strings.TrimSpace(c.Body)
	}
	if len([]rune(reason)) > 2000 {
		return "", problem("Причина закрытия не должна превышать 2000 символов")
	}
	if err := CheckNoSecrets(w.Context, reason); err != nil {
		return "", err
	}
	if err := q.WorkCloseTask(w.Context, dbgen.WorkCloseTaskParams{
		ClosedStatus:     status,
		ClosedReason:     reason,
		SupersededByTask: supersededByID,
		TaskID:           taskID,
	}); err != nil {
		return "", err
	}
	title := "Задача отменена"
	body := "Задача закрыта оператором со статусом «отменена»."
	if status == "superseded" {
		title = "Задача закрыта как дубликат"
		if supersededByKey != "" {
			body = fmt.Sprintf("Задача закрыта оператором как дубликат %s.", supersededByKey)
		} else {
			body = "Задача закрыта оператором как дубликат."
		}
	}
	if reason != "" {
		body += "\n\nПричина: " + reason
	}
	_, letterID, err := w.ReceiveID(Command{
		Task:   taskID,
		Sender: "Система",
		Title:  title,
		Body:   body,
	}, "local", "")
	if err != nil {
		return "", err
	}
	out.Letter = letterID
	return taskID, nil
}
