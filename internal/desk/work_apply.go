package desk

import (
	"strings"

	"vernier/internal/desk/dbgen"
)

func (w work) apply(c Command, out *actionResult, changedTasks *[]string) (string, error) {
	if c.OpenSpec != nil && c.Action != "plan" {
		return "", problem("Укажите OpenSpec только при подаче плана")
	}
	if len(c.Evidence) > 0 && c.Action != "submit" {
		return "", problem("Укажите доказательства сценариев только при подаче результата")
	}
	if len(c.DiffComments) > 0 && c.Action != "return" && c.Action != "return_merge" {
		return "", problem("Построчные комментарии к diff указываются только при возврате результата")
	}
	if len(c.Impacts) > 0 && c.Action != "ask" {
		return "", problem("Связи ожидания указываются только для уточнения")
	}
	if (strings.TrimSpace(c.RecommendedOption) != "" || strings.TrimSpace(c.RecommendReason) != "") && c.Action != "ask" {
		return "", problem("Рекомендуемый вариант указывается только для уточнения")
	}
	c.Body = strings.TrimSpace(c.Body)
	c.Title = strings.TrimSpace(c.Title)
	c.SHA = strings.TrimSpace(c.SHA)
	switch c.Action {
	case "create":
		return w.create(c.Title, c.Parent, "", c.Repo, c.Group)
	case "receive":
		if len(c.Rows) > 0 {
			var err error
			c.Body, err = appendProposalPlanDraft(c.Body, c.Rows)
			if err != nil {
				return "", err
			}
		}
		warnings, err := w.evaluateProposalPreflight(c)
		if err != nil {
			return "", err
		}
		task, id, err := w.receiveID(c, "local", "")
		out.Letter = id
		out.Warnings = warnings
		if err == nil && id > 0 {
			if priv, qErr := dbgen.New(w.Tx).WorkGetLetterPrivate(w.Context, id); qErr == nil {
				out.private = priv
			}
		}
		return task, err
	case "critical":
		return w.requestCritical(c, out)
	case "decide_critical":
		return c.Task, w.decideCritical(c)
	case "ask":
		return w.ask(c, out)
	case "answer":
		return w.answer(c)
	case "take", "link", "dismiss":
		return w.resolve(c, out)
	case "start":
		id, err := w.startRun(c)
		out.Run = id
		return c.Task, err
	case "stop":
		out.Run = c.Run
		return c.Task, w.endRun(c, 0)
	case "taint_run":
		return w.taintRun(c, out)
	case "endorse_run":
		return w.endorseRun(c, out)
	case "consult":
		return w.consult(c, out)
	case "handoff_offer":
		return w.handoffOffer(c, out)
	case "handoff_accept":
		return w.handoffAccept(c, out)
	case "handoff_decline":
		return w.handoffDecline(c, out)
	case "handoff_cancel":
		return w.handoffCancel(c, out)
	case "plan":
		task, err := w.applyPlan(c, out)
		if err == nil {
			w.maybeAutoAcceptPlan(task, c, out)
		}
		return task, err
	case "submit":
		task, err := w.applySubmit(c, out)
		if err == nil {
			w.maybeAutoAcceptSubmit(task, c, out)
		}
		return task, err
	case "decide":
		tasks, err := w.decideParts(c)
		if changedTasks != nil {
			*changedTasks = tasks
		}
		return c.Task, err
	case "approve", "return":
		return w.applyVerdict(c, out)
	case "return_merge":
		return w.applyReturnMerge(c, out)
	case "record_input_check":
		return w.recordInputCheck(c, out)
	case "sync_input_checks":
		return w.syncInputChecksCmd(c, out)
	case "verify":
		return c.Task, w.verify(c.Task)
	case "request_sync":
		return w.requestSync(c, out)
	case "close_task":
		return w.closeTask(c, out)
	case "note":
		if c.Title == "" || c.Body == "" {
			return "", problem("Заполните заголовок и текст")
		}
		_, err := w.note(c.Title, c.Body)
		return "", err
	}
	return "", problem("Неизвестная команда")
}
