package agentcli

import "vernier/internal/agentcli/deskcmd"

type FrictionCmd struct {
	Submit FrictionSubmitCmd `cmd:"" default:"withargs" help:"Отправить отчёт о трении (-category skill_unclear|cli_ergonomics|hook_false_positive|path_conflict|missing_context|slow_tests|env_tooling|spec_ambiguity|spec_test_conflict|none)."`
	List   FrictionListCmd   `cmd:"" help:"Просмотреть открытые отчёты о трении."`
}

type FrictionSubmitCmd struct {
	TaskArg    string `arg:"" optional:"" name:"task-key" help:"Необязательный ключ задачи VRN-N."`
	Task       string `name:"task" help:"Ключ задачи VRN-N."`
	Part       string `name:"part" help:"Ключ части плана (например R1)."`
	RunID      int64  `name:"run" help:"Идентификатор запуска."`
	Profile    string `name:"profile" help:"Профиль воркера."`
	SkillSHA   string `name:"skill-sha" help:"Хеш версии скилла."`
	Category   string `name:"category" help:"Категория трения (hook_false_positive, cli_ergonomics, ..., или -category none)."`
	Severity   string `name:"severity" help:"Важность: low, med или high."`
	Summary    string `name:"summary" help:"Краткое безоценочное описание трения."`
	Suggestion string `name:"suggestion" help:"Предложение по улучшению."`
	Cmd        string `name:"cmd" help:"Связанная команда CLI."`
}

func (c *FrictionSubmitCmd) Run(r *cliContext) error {
	res, err := deskcmd.RunFrictionSubmit(r.client.deskVal(), r.ctx, deskcmd.FrictionSubmitOptions{
		TaskArg:    c.TaskArg,
		Task:       c.Task,
		Part:       c.Part,
		RunID:      c.RunID,
		Profile:    c.Profile,
		SkillSHA:   c.SkillSHA,
		Category:   c.Category,
		Severity:   c.Severity,
		Summary:    c.Summary,
		Suggestion: c.Suggestion,
		Cmd:        c.Cmd,
	})
	return r.writeJSON(res, err)
}

type FrictionListCmd struct {
	Status   string `name:"status" help:"Фильтр по статусу (open, triaged, resolved, wontfix)."`
	Category string `name:"category" help:"Фильтр по категории трения."`
	Severity string `name:"severity" help:"Фильтр по важности (low, med, high)."`
	Task     string `name:"task" help:"Фильтр по задаче VRN-N."`
	Limit    int    `name:"limit" default:"20" help:"Максимальное число записей (1..200)."`
}

func (c *FrictionListCmd) Run(r *cliContext) error {
	res, err := deskcmd.RunFrictionList(r.client.deskVal(), r.ctx, deskcmd.FrictionListOptions{
		Status:   c.Status,
		Category: c.Category,
		Severity: c.Severity,
		Task:     c.Task,
		Limit:    c.Limit,
	})
	return r.writeJSON(res, err)
}
