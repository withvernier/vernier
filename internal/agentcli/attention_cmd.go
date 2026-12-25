package agentcli

import "vernier/internal/agentcli/deskcmd"

type AttentionCmd struct {
	List    AttentionListCmd    `cmd:"" help:"Показать записи task_attention по задаче (опционально с фильтром -run и -status)."`
	Resolve AttentionResolveCmd `cmd:"" help:"Зафиксировать исход обработки task_attention воркером (answered, incorporated, needs_clarification, requires_replan, blocked)."`
}

type AttentionListCmd struct {
	TaskArg string `arg:"" optional:"" name:"task-key" help:"Ключ задачи VRN-N."`
	Task    string `name:"task" help:"Ключ задачи VRN-N."`
	RunID   int64  `name:"run" help:"Фильтр по идентификатору назначенного запуска (assigned_run_id)."`
	Status  string `name:"status" help:"Фильтр по статусу (pending, waiting_worker, waiting_approval, replied, completed, escalated, ...)."`
}

func (c *AttentionListCmd) Run(r *cliContext) error {
	res, err := deskcmd.RunAttentionList(r.client.deskVal(), r.ctx, deskcmd.AttentionListOptions{
		TaskArg: c.TaskArg,
		Task:    c.Task,
		RunID:   c.RunID,
		Status:  c.Status,
	})
	return r.writeJSON(res, err)
}

type AttentionResolveCmd struct {
	TaskArg     string `arg:"" optional:"" name:"task-key" help:"Ключ задачи VRN-N."`
	Task        string `name:"task" help:"Ключ задачи VRN-N."`
	AttentionID int64  `name:"id" aliases:"attention-id" help:"Идентификатор записи task_attention (обязательно)."`
	RunID       int64  `name:"run" help:"Идентификатор активного запуска work_run (обязательно)."`
	Outcome     string `name:"outcome" help:"Исход обработки: answered, incorporated, needs_clarification, requires_replan или blocked."`
	OutcomeRef  string `name:"ref" aliases:"outcome-ref" help:"Проверяемая ссылка на артефакт (vernier://self/this/-/letters/<ID>, commit:<SHA>, review:<ID>)."`
	Body        string `name:"body" help:"Текст ответа или пояснения ('-' для чтения из stdin)."`
	Reason      string `name:"reason" help:"Причина уточнения, перепланирования или блокировки."`
}

func (c *AttentionResolveCmd) Run(r *cliContext) error {
	res, err := deskcmd.RunAttentionResolve(r.client.deskVal(), r.ctx, deskcmd.AttentionResolveOptions{
		TaskArg:     c.TaskArg,
		Task:        c.Task,
		AttentionID: c.AttentionID,
		RunID:       c.RunID,
		Outcome:     c.Outcome,
		OutcomeRef:  c.OutcomeRef,
		Body:        c.Body,
		Reason:      c.Reason,
	}, r.in)
	return r.writeJSON(res, err)
}
