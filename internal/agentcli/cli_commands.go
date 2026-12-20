package agentcli

import (
	"context"
	"errors"
	"time"

	"github.com/alecthomas/kong"

	"vernier/internal/agentcli/delivery"
	"vernier/internal/agentcli/deskclient"
	"vernier/internal/agentcli/deskcmd"
	"vernier/internal/agentcli/ops"
)

type ReviewCmd struct {
	Request int64  `arg:"" help:"Номер запроса ревью."`
	Part    string `help:"Часть плана для предварительной сверки, например R1."`
	Base    string `help:"Полный SHA базы для сверки с -sha."`
	SHA     string `name:"sha" help:"Полный SHA проверяемого коммита, вместе с -base."`
}

func (c *ReviewCmd) toDesk() *deskcmd.ReviewCmd {
	return &deskcmd.ReviewCmd{Request: c.Request, Part: c.Part, Base: c.Base, SHA: c.SHA}
}

func (c *ReviewCmd) Run(r *cliContext) error {
	return c.toDesk().Run(r.deskCtx())
}

func (c ReviewCmd) checkPlan(ctx context.Context, s state) (object, error) {
	return c.toDesk().CheckPlan(ctx, s)
}

type MergeSyncCmd struct {
	Continue bool   `name:"continue" help:"Завершить слияние после разрешения конфликтов и проверки маркеров."`
	Abort    bool   `name:"abort" help:"Отменить незавершённое слияние."`
	Target   string `name:"target" help:"Целевая ветка для слияния (по умолчанию из vrn-desk или main)."`
	Dir      string `name:"dir" default:"." help:"Каталог Git worktree."`
}

func (c *MergeSyncCmd) toDesk() *deskcmd.MergeSyncCmd {
	return &deskcmd.MergeSyncCmd{Continue: c.Continue, Abort: c.Abort, Target: c.Target, Dir: c.Dir}
}

func (c *MergeSyncCmd) Run(r *cliContext) error {
	return c.toDesk().Run(r.deskCtx())
}

func (c *MergeSyncCmd) resolveTargetBranch(r *cliContext, workDir, curBranch string) string {
	return c.toDesk().ResolveTargetBranch(r.deskCtx(), workDir, curBranch)
}

type DeliveryFlags struct {
	Consumer   string `name:"consumer" default:"default" help:"Идентификатор потребителя курсора."`
	Project    string `name:"project" help:"Фильтр по проекту."`
	Task       string `name:"task" help:"Фильтр по задаче VRN-N."`
	RunID      int64  `name:"run" help:"Фильтр по запуску (требует -task)."`
	hasProject bool
	hasTask    bool
	hasRun     bool
}

func (f *DeliveryFlags) captureExplicit(kctx *kong.Context) {
	f.hasProject = isKongFlagExplicit(kctx, "project")
	f.hasTask = isKongFlagExplicit(kctx, "task")
	f.hasRun = isKongFlagExplicit(kctx, "run")
}

func (f *DeliveryFlags) toOpts() delivery.DeliverOptions {
	return delivery.DeliverOptions{
		Sub: delivery.Subscription{
			Consumer: f.Consumer,
			Project:  f.Project,
			Task:     f.Task,
			Run:      f.RunID,
		},
		HasProject: f.hasProject,
		HasTask:    f.hasTask,
		HasRun:     f.hasRun,
	}
}

type InboxCmd struct {
	DeliveryFlags
	Summary     bool   `name:"summary" help:"Счётчики, решения и курсор подтверждения для ack."`
	PageSize    int    `name:"page-size" help:"Начать чтение снимка страницами от 1 до 100 событий."`
	Page        string `name:"page" help:"Продолжить чтение по next_page с теми же флагами подписки."`
	hasPageSize bool
	hasPage     bool
}

func (c *InboxCmd) AfterApply(kctx *kong.Context) error {
	c.captureExplicit(kctx)
	c.hasPageSize = isKongFlagExplicit(kctx, "page-size")
	c.hasPage = isKongFlagExplicit(kctx, "page")
	return nil
}

func (c *InboxCmd) toOpts() delivery.DeliverOptions {
	opts := c.DeliveryFlags.toOpts()
	opts.Sub.Summary = c.Summary
	opts.Sub.PageSize = c.PageSize
	opts.Sub.PageToken = c.Page
	opts.HasPageSize = c.hasPageSize
	opts.HasPage = c.hasPage
	return opts
}

func (c *InboxCmd) Run(r *cliContext) error {
	res, err := delivery.DeliverWithOptions(r.ctx, r.client.desk(), "inbox", c.toOpts(), r.client.brief)
	return r.writeJSON(res, err)
}

type WatchCmd struct {
	DeliveryFlags
	Timeout time.Duration `name:"timeout" help:"Максимальное время ожидания (например 2m, 30s)."`
}

func (c *WatchCmd) AfterApply(kctx *kong.Context) error {
	c.captureExplicit(kctx)
	return nil
}

func (c *WatchCmd) toOpts() delivery.DeliverOptions {
	opts := c.DeliveryFlags.toOpts()
	opts.Limit = c.Timeout
	return opts
}

func (c *WatchCmd) Run(r *cliContext) error {
	res, err := delivery.DeliverWithOptions(r.ctx, r.client.desk(), "watch", c.toOpts(), r.client.brief)
	return r.writeJSON(res, err)
}

type AckCmd struct {
	DeliveryFlags
	Cursor string `name:"cursor" help:"Токен курсора из inbox/watch (обязательно)."`
}

func (c *AckCmd) AfterApply(kctx *kong.Context) error {
	c.captureExplicit(kctx)
	return nil
}

func (c *AckCmd) toOpts() delivery.DeliverOptions {
	opts := c.DeliveryFlags.toOpts()
	opts.Cursor = c.Cursor
	return opts
}

func (c *AckCmd) Run(r *cliContext) error {
	res, err := delivery.DeliverWithOptions(r.ctx, r.client.desk(), "ack", c.toOpts(), r.client.brief)
	return r.writeJSON(res, err)
}

type DoctorCmd struct {
	Brownfield bool `name:"brownfield" help:"Проверить готовность репозитория к brownfield-переходу."`
	Garden     bool `name:"garden" help:"Включить садовый аудит структуры репозитория."`
}

func (c *DoctorCmd) Run(r *cliContext) error {
	res := deskcmd.RunDoctor(r.ctx, r.client.deskVal(), ops.DoctorOptions{
		Brownfield: c.Brownfield,
		Garden:     c.Garden,
	})
	return r.writeJSON(res, nil)
}

type WorktreeCmd struct {
	Audit WorktreeAuditCmd `cmd:"" help:"Read-only аудит Git worktree без удаления рабочих копий."`
	Prune WorktreePruneCmd `cmd:"" hidden:""`
}

type WorktreeAuditCmd struct {
	StaleAfter time.Duration `name:"stale-after" default:"1h" help:"Порог устаревания worktree (по умолчанию 1h)."`
	Branch     string        `name:"branch" help:"Целевая ветка для проверки слияния."`
	Prune      bool          `name:"prune" hidden:""`
}

func (c *WorktreeAuditCmd) Run(r *cliContext) error {
	res, err := deskcmd.WorktreeAudit(r.client.deskVal(), r.ctx, c.StaleAfter, c.Branch, c.Prune, false)
	return r.writeJSON(res, err)
}

type WorktreePruneCmd struct {
	Args []string `arg:"" optional:""`
}

func (c *WorktreePruneCmd) Run(r *cliContext) error {
	return deskcmd.WorktreePruneDeniedError()
}

type CheckCmd struct {
	Task   string `arg:"" optional:"" help:"Ключ задачи VRN-N."`
	Rev    int64  `name:"rev" help:"Актуальная ревизия снимка (обязательно)."`
	Check  int64  `name:"check" help:"Идентификатор входной проверки (обязательно)."`
	Pass   bool   `name:"pass" help:"Отметить проверку как пройденную."`
	Fail   bool   `name:"fail" help:"Отметить проверку как непройденную."`
	Body   string `name:"body" help:"Пояснение результата ('-' для чтения из stdin)."`
	Digest string `name:"digest" help:"Контрольная сумма проверяемого артефакта SHA-256."`
}

func (c *CheckCmd) Run(r *cliContext) error {
	if !taskKey.MatchString(c.Task) {
		return errors.New(usage)
	}
	s, t, err := r.readTask(c.Task)
	if err != nil {
		return err
	}
	res, err := r.client.deskVal().RunCheck(r.ctx, s, t, deskclient.CheckOptions{
		Rev:     c.Rev,
		CheckID: c.Check,
		Pass:    c.Pass,
		Fail:    c.Fail,
		Body:    c.Body,
		Digest:  c.Digest,
	}, r.in)
	return r.writeJSON(res, err)
}

type WaitCmd struct {
	Letter     int64         `name:"letter" help:"Номер письма (предложение, вопрос, критичный запрос)."`
	Request    int64         `name:"request" help:"Номер запроса ревью плана или результата."`
	ReplyTo    int64         `name:"reply-to" help:"Номер письма, на которое ожидается ответ."`
	Timeout    time.Duration `name:"timeout" default:"2m" help:"Максимальное время ожидания (например 2m, 30m)."`
	hasLetter  bool
	hasRequest bool
	hasReplyTo bool
}

func (c *WaitCmd) AfterApply(kctx *kong.Context) error {
	c.hasLetter = isKongFlagExplicit(kctx, "letter")
	c.hasRequest = isKongFlagExplicit(kctx, "request")
	c.hasReplyTo = isKongFlagExplicit(kctx, "reply-to")
	return nil
}

func (c *WaitCmd) toOpts() deskcmd.WaitOptions {
	return deskcmd.WaitOptions{
		LetterID:   c.Letter,
		RequestID:  c.Request,
		ReplyToID:  c.ReplyTo,
		HasLetter:  c.hasLetter,
		HasRequest: c.hasRequest,
		HasReplyTo: c.hasReplyTo,
		Timeout:    c.Timeout,
	}
}

func (c *WaitCmd) Run(r *cliContext) error {
	res, err := deskcmd.WaitWithOptions(r.client.desk(), r.ctx, c.toOpts())
	return r.writeJSON(res, err)
}

type MergeChecksCmd struct {
	List MergeChecksListCmd `cmd:"" help:"Список зарегистрированных имён проверок A4 (vrn agent merge-checks list)."`
}

type MergeChecksListCmd struct {
	Repo string `name:"repo" help:"Необязательный ключ репозитория (по умолчанию активный проект)."`
}

func (c *MergeChecksListCmd) Run(r *cliContext) error {
	res, err := deskcmd.RunMergeChecksList(r.client.deskVal(), r.ctx, c.Repo)
	return r.writeJSON(res, err)
}

type IntakeCmd struct {
	List IntakeListCmd `cmd:"" help:"Список публичных заданий intake."`
	Show IntakeShowCmd `cmd:"" help:"Показать одно публичное задание intake и его IntakeBrief."`
}

type IntakeListCmd struct {
	Status string `name:"status" help:"Фильтр по статусу задания intake."`
	Limit  int    `name:"limit" help:"Максимальное число записей."`
}

func (c *IntakeListCmd) Run(r *cliContext) error {
	res, err := deskcmd.RunIntakeList(r.client.deskVal(), r.ctx, c.Status, c.Limit)
	return r.writeJSON(res, err)
}

type IntakeShowCmd struct {
	ID    int64  `name:"id" help:"Идентификатор задания intake."`
	IDArg string `arg:"" optional:"" name:"intake-id" help:"Идентификатор задания intake."`
}

func (c *IntakeShowCmd) Run(r *cliContext) error {
	res, err := deskcmd.RunIntakeShow(r.client.deskVal(), r.ctx, c.ID, c.IDArg)
	return r.writeJSON(res, err)
}

type FleetCmd struct {
	Status FleetStatusCmd `cmd:"" help:"Показать статус флота воркеров, очередь диспатчей и waiting."`
	Logs   FleetLogsCmd   `cmd:"" help:"Показать хвост логов диспатча ID."`
}

type FleetStatusCmd struct{}

func (c *FleetStatusCmd) Run(r *cliContext) error {
	res, err := deskcmd.RunFleetStatus(r.client.deskVal(), r.ctx)
	return r.writeJSON(res, err)
}

type FleetLogsCmd struct {
	ID    int64  `name:"id" help:"Идентификатор диспатча."`
	IDArg string `arg:"" optional:"" name:"dispatch-id" help:"Идентификатор диспатча."`
	Tail  int    `name:"tail" help:"Количество последних строк лога."`
}

func (c *FleetLogsCmd) Run(r *cliContext) error {
	res, err := deskcmd.RunFleetLogs(r.client.deskVal(), r.ctx, c.ID, c.IDArg, c.Tail)
	return r.writeJSON(res, err)
}

type InitCmd struct {
	Args []string `arg:"" optional:""`
}

func (c *InitCmd) Run(r *cliContext) error {
	res, err := initCmd(r.ctx, c.Args)
	return r.writeJSON(res, err)
}

type SetupCmd struct {
	Args []string `arg:"" optional:""`
}

func (c *SetupCmd) Run(r *cliContext) error {
	res, err := setupCmd(c.Args)
	return r.writeJSON(res, err)
}

type HookCmd struct {
	Args []string `arg:"" optional:""`
}

func (c *HookCmd) Run(r *cliContext) error {
	return r.client.hookCmd(r.ctx, c.Args, r.in, r.out)
}
