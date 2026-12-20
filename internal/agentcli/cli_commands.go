package agentcli

import (
	"context"
	"errors"
	"io"

	"vernier/internal/agentcli/deskcmd"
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

type InboxCmd struct {
	Args []string `arg:"" optional:""`
}

func (c *InboxCmd) Run(r *cliContext) error {
	res, err := r.client.delivery(r.ctx, "inbox", c.Args)
	return r.writeJSON(res, err)
}

type WatchCmd struct {
	Args []string `arg:"" optional:""`
}

func (c *WatchCmd) Run(r *cliContext) error {
	res, err := r.client.delivery(r.ctx, "watch", c.Args)
	return r.writeJSON(res, err)
}

type AckCmd struct {
	Args []string `arg:"" optional:""`
}

func (c *AckCmd) Run(r *cliContext) error {
	res, err := r.client.delivery(r.ctx, "ack", c.Args)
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

type DoctorCmd struct {
	Args []string `arg:"" optional:""`
}

func (c *DoctorCmd) Run(r *cliContext) error {
	res, err := r.client.doctorCmd(r.ctx, c.Args)
	return r.writeJSON(res, err)
}

type WorktreeCmd struct {
	Args []string `arg:"" optional:""`
}

func (c *WorktreeCmd) Run(r *cliContext) error {
	res, err := r.client.worktreeCommand(r.ctx, c.Args, false)
	return r.writeJSON(res, err)
}

type SpecCmd struct {
	Args []string `arg:"" optional:""`
}

func (c *SpecCmd) Run(r *cliContext) error {
	if len(c.Args) > 0 && c.Args[0] == "validate" {
		return runSpecValidateCLI(c.Args[1:], r.out, r.pretty)
	}
	res, err := catalogCommand("spec", c.Args)
	return r.writeJSON(res, err)
}

type ADRCmd struct {
	Args []string `arg:"" optional:""`
}

func (c *ADRCmd) Run(r *cliContext) error {
	res, err := catalogCommand("adr", c.Args)
	return r.writeJSON(res, err)
}

type ArchCmd struct {
	Args []string `arg:"" optional:""`
}

func (c *ArchCmd) Run(r *cliContext) error {
	res, err := catalogCommand("arch", c.Args)
	return r.writeJSON(res, err)
}

type ContextCmd struct {
	Args []string `arg:"" optional:""`
}

func (c *ContextCmd) Run(r *cliContext) error {
	res, err := r.client.taskContext(r.ctx, c.Args)
	return r.writeJSON(res, err)
}

type CheckCmd struct {
	Args []string `arg:"" optional:""`
}

func (c *CheckCmd) Run(r *cliContext) error {
	if len(c.Args) == 0 || !taskKey.MatchString(c.Args[0]) {
		return errors.New(usage)
	}
	s, t, err := r.readTask(c.Args[0])
	if err != nil {
		return err
	}
	res, err := r.client.checkCmd(r.ctx, s, t, c.Args[1:], r.in)
	return r.writeJSON(res, err)
}

type TestGuardCmd struct {
	Args []string `arg:"" optional:""`
}

func (c *TestGuardCmd) Run(r *cliContext) error {
	return r.runJSONWriter(func(out io.Writer) error {
		return testGuardCommand(r.ctx, c.Args, out)
	})
}

type EvaluateCmd struct {
	Args []string `arg:"" optional:""`
}

func (c *EvaluateCmd) Run(r *cliContext) error {
	return r.runJSONWriter(func(out io.Writer) error {
		return r.client.evaluateCommand(r.ctx, c.Args, out)
	})
}

type ArtifactCmd struct {
	Args []string `arg:"" optional:""`
}

func (c *ArtifactCmd) Run(r *cliContext) error {
	res, err := r.client.artifactCommand(r.ctx, c.Args)
	return r.writeJSON(res, err)
}

type AuditCmd struct {
	Args []string `arg:"" optional:""`
}

func (c *AuditCmd) Run(r *cliContext) error {
	return r.runJSONWriter(func(out io.Writer) error {
		return auditCommand(r.ctx, c.Args, out)
	})
}

type ConsultCmd struct {
	Args []string `arg:"" optional:""`
}

func (c *ConsultCmd) Run(r *cliContext) error {
	res, err := r.client.consultCmd(r.ctx, c.Args, r.in)
	return r.writeJSON(res, err)
}

type HandoffCmd struct {
	Args []string `arg:"" optional:""`
}

func (c *HandoffCmd) Run(r *cliContext) error {
	res, err := r.client.handoffCmd(r.ctx, c.Args, r.in)
	return r.writeJSON(res, err)
}

type WaitCmd struct {
	Args []string `arg:"" optional:""`
}

func (c *WaitCmd) Run(r *cliContext) error {
	res, err := r.client.wait(r.ctx, c.Args)
	return r.writeJSON(res, err)
}

type WaveCmd struct {
	Args []string `arg:"" optional:""`
}

func (c *WaveCmd) Run(r *cliContext) error {
	res, err := r.client.waveCmd(r.ctx, c.Args, r.in)
	return r.writeJSON(res, err)
}

type JournalCmd struct {
	Args []string `arg:"" optional:""`
}

func (c *JournalCmd) Run(r *cliContext) error {
	res, err := r.client.journalCommand(r.ctx, c.Args)
	return r.writeJSON(res, err)
}

type RAGCmd struct {
	Args []string `arg:"" optional:""`
}

func (c *RAGCmd) Run(r *cliContext) error {
	res, err := r.client.ragCommand(r.ctx, c.Args)
	return r.writeJSON(res, err)
}

type ResearchCmd struct {
	Args []string `arg:"" optional:""`
}

func (c *ResearchCmd) Run(r *cliContext) error {
	res, err := r.client.researchCommand(r.ctx, c.Args)
	return r.writeJSON(res, err)
}

type MergeChecksCmd struct {
	Args []string `arg:"" optional:""`
}

func (c *MergeChecksCmd) Run(r *cliContext) error {
	res, err := r.client.mergeChecksCommand(r.ctx, c.Args)
	return r.writeJSON(res, err)
}

type HookCmd struct {
	Args []string `arg:"" optional:""`
}

func (c *HookCmd) Run(r *cliContext) error {
	return r.client.hookCmd(r.ctx, c.Args, r.in, r.out)
}
