package transaction

import (
	"vernier/internal/desk/dbgen"
)

func (w Work) Apply(c Command, out *Result, changedTasks *[]string) (string, error) {
	if err := c.Prepare(); err != nil {
		return "", err
	}
	switch c.Action {
	case "create":
		return w.create(c.Title, c.Parent, "", c.Repo, c.Group)
	case "receive":
		if !c.Private && c.ID == 0 {
			if err := w.validateProposalPlanDraft(c); err != nil {
				return "", err
			}
		}
		if len(c.Rows) > 0 {
			var err error
			c.Body, err = AppendProposalPlanDraft(c.Body, c.Rows)
			if err != nil {
				return "", err
			}
		}
		warnings, err := w.evaluateProposalPreflight(c)
		if err != nil {
			return "", err
		}
		task, id, err := w.ReceiveID(c, "local", "")
		out.Letter = id
		out.Warnings = warnings
		if err == nil && id > 0 {
			if priv, qErr := dbgen.New(w.Tx).WorkGetLetterPrivate(w.Context, id); qErr == nil {
				out.Private = priv
			}
			if task == "" && c.ID == 0 && !c.Private && !out.Private {
				task, err = w.maybeAutoAcceptProposal(id, c, out)
			}
		}
		return task, err
	case "critical":
		task, err := w.requestCritical(c, out)
		if err == nil {
			w.maybeAutoApproveCritical(task, c, out)
		}
		return task, err
	case "decide_critical":
		return w.decideCritical(c)
	case "ask", "plan", "submit":
		return w.applyCommunication(c, out)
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
	case "hold_enter":
		return w.holdEnter(c, out)
	case "hold_release":
		return w.holdRelease(c, out)
	case "consult":
		return w.consult(c, out)
	case "handoff_offer":
		return w.handoffOffer(c, out)
	case "handoff_accept":
		return w.handoffAccept(c, out)
	case "handoff_decline", "handoff_cancel":
		return w.handoffCloseOffer(c, out)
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

func (w Work) applyCommunication(c Command, out *Result) (string, error) {
	warnings, err := w.checkCommunicationLanguage(c)
	if err != nil {
		return c.Task, err
	}
	var task string
	switch c.Action {
	case "ask":
		task, err = w.ask(c, out)
	case "plan":
		task, err = w.applyPlan(c, out)
		if err == nil {
			w.maybeAutoAcceptPlan(task, c, out)
		}
	case "submit":
		task, err = w.applySubmit(c, out)
		if err == nil {
			w.maybeAutoAcceptSubmit(task, c, out)
		}
	}
	if err == nil && len(warnings) > 0 {
		// Добавляем языковые предупреждения после проверки условий автоодобрения.
		out.Warnings = append(out.Warnings, warnings...)
	}
	return task, err
}
