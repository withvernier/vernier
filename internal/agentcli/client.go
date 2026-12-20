package agentcli

import (
	"context"
	"fmt"
	"io"
	"net/http"

	"vernier/internal/agentcli/codecheck"
	"vernier/internal/agentcli/contextpack"
	"vernier/internal/agentcli/delivery"
	"vernier/internal/agentcli/deskclient"
	"vernier/internal/agentcli/deskcmd"
	"vernier/internal/agentcli/hooks"
	"vernier/internal/eval"
	"vernier/internal/openspec"
	"vernier/internal/security"
)

type client struct {
	origin   string
	actor    string
	bearer   string
	autoPort bool
	http     *http.Client
	stream   *http.Client
}

func local(port int) client {
	return localWithActor(port, "agent")
}

func localWithActor(port int, actor string) client {
	resolvedPort, pinned := lookupLivePortFn.ResolveLocalClientPort(port)
	return newLocalClient(resolvedPort, actor, pinned)
}

func newLocalClient(resolvedPort int, actor string, pinned bool) client {
	bearer := ""
	if actor == "operator" {
		bearer = deskcmd.LoadOperatorBearerToken()
	}
	origin := fmt.Sprintf("http://127.0.0.1:%d", resolvedPort)
	httpClient, streamClient := deskclient.BuildDeskHTTPClients(origin)
	return client{
		origin:   origin,
		actor:    actor,
		bearer:   bearer,
		autoPort: !pinned,
		http:     httpClient,
		stream:   streamClient,
	}
}

func (c *client) desk() *deskclient.Client {
	return &deskclient.Client{
		Origin:     c.origin,
		Actor:      c.actor,
		Bearer:     c.bearer,
		AutoPort:   c.autoPort,
		HTTP:       c.http,
		Stream:     c.stream,
		LookupPort: lookupLivePortFn,
		OnRebind: func(origin string, httpClient, streamClient *http.Client) {
			c.origin = origin
			c.http = httpClient
			c.stream = streamClient
		},
	}
}

func (c client) deskVal() deskclient.Client {
	return deskclient.Client{
		Origin:     c.origin,
		Actor:      c.actor,
		Bearer:     c.bearer,
		AutoPort:   c.autoPort,
		HTTP:       c.http,
		Stream:     c.stream,
		LookupPort: lookupLivePortFn,
	}
}

var errTemporary = deskclient.ErrTemporary
var stale = deskclient.ErrStale

func (c *client) requestForPart(ctx context.Context, method, path string, data []byte, result any, part string) error {
	return c.desk().RequestForPart(ctx, method, path, data, result, part)
}

func (c *client) exchange(ctx context.Context, data []byte, result any) error {
	return c.desk().Exchange(ctx, data, result)
}

func (c *client) read(ctx context.Context) (state, error) {
	return c.desk().Read(ctx)
}

func (c client) link(kind string, id int64) string { return c.deskVal().Link(kind, id) }

func (c client) checkCmd(ctx context.Context, s state, t task, args []string, in io.Reader) (object, error) {
	return c.deskVal().CheckCmd(ctx, s, t, args, in)
}

func (c client) review(s state, id int64) (object, error) { return c.deskVal().Review(s, id) }
func (c client) thread(s state, id int64) (object, error) { return c.deskVal().Thread(s, id) }

func (c client) acknowledge(s state, consumer, cursor string) (object, error) {
	return delivery.AcknowledgeClient(c.deskVal(), s, consumer, cursor)
}

func (c client) inbox(s state, consumer string) (object, bool, error) {
	return delivery.Inbox(c.deskVal(), s, consumer, c.brief)
}

func (c client) delivery(ctx context.Context, cmd string, args []string) (object, error) {
	return delivery.Deliver(ctx, c.desk(), cmd, args, c.brief)
}

func (c client) hookCmd(ctx context.Context, args []string, in io.Reader, out io.Writer) error {
	return hooks.Cmd(ctx, c.deskVal(), args, in, out)
}

func (c client) resolveHookRunWithTaint(ctx context.Context, workDir, taskFlag, partFlag, holderFlag string, runFlag int64) (*hookRunBinding, state, map[int64]security.TaintState, error, error) {
	return hooks.ResolveRunWithTaint(ctx, c.deskVal(), workDir, taskFlag, partFlag, holderFlag, runFlag)
}

func (c client) taskContext(ctx context.Context, args []string) (object, error) {
	return contextpack.TaskContext(ctx, c.deskVal(), contextpack.ContextDeps{
		ProjectNext: c.projectNext,
		Show:        c.show,
	}, args)
}

func (c client) contextTask(ctx context.Context, s state, key string) (task, object, []object, error) {
	return contextpack.ContextTask(c.deskVal(), ctx, s, key)
}

func (c client) contextPlan(t task) (object, map[string]string) {
	return contextpack.ContextPlan(c.deskVal(), t)
}

func (c client) contextLetters(s state, t task) []object {
	return contextpack.ContextLetters(c.deskVal(), s, t)
}

func (c client) contextDrift(s state, t task, checkout object) (object, string) {
	return contextpack.ContextDrift(c.deskVal(), s, t, checkout)
}

func (c client) contextMaterials(s state, t task, step, git object, gitLib *openspec.Library, gitVersion, catalogWarning string, focus *part, otherParts []string) object {
	return contextpack.ContextMaterials(c.deskVal(), s, t, step, git, gitLib, gitVersion, catalogWarning, focus, otherParts)
}

func (c client) contextMaterialsWithOptions(ctx context.Context, s state, t task, step, git object, gitLib *openspec.Library, gitVersion, catalogWarning string, focus *part, otherParts []string, opts contextMaterialsOptions) object {
	return contextpack.ContextMaterialsWithOptions(c.deskVal(), ctx, s, t, step, git, gitLib, gitVersion, catalogWarning, focus, otherParts, contextpack.MaterialsOptions{
		Tier:        opts.tier,
		BudgetBytes: opts.budgetBytes,
		Now:         opts.now,
	})
}

func (c client) ragCommand(ctx context.Context, args []string) (object, error) {
	return contextpack.RAGCommand(ctx, c.deskVal(), args)
}

func (c client) researchCommand(ctx context.Context, args []string) (object, error) {
	return contextpack.ResearchCommand(ctx, c.deskVal(), args)
}

func (c client) journalCommand(ctx context.Context, args []string) (object, error) {
	return contextpack.JournalCommand(ctx, c.deskVal(), args)
}

func (c client) evaluateCommand(ctx context.Context, args []string, out io.Writer) error {
	return codecheck.EvaluateCommand(ctx, c.deskVal(), codecheck.EvaluateHooks{
		RecordEvalArtifact:       c.recordEvalReportArtifact,
		RecordRegressionArtifact: c.recordRegressionReportArtifact,
	}, args, out)
}

func (c client) recordEvalReportOutcome(ctx context.Context, dir string, report eval.Report) bool {
	return codecheck.RecordEvalReportOutcome(c.deskVal(), ctx, dir, report)
}

func (c client) recordRegressionReportOutcome(ctx context.Context, dir string, report eval.RegressionReport) bool {
	return codecheck.RecordRegressionReportOutcome(c.deskVal(), ctx, dir, report)
}

func (c client) contextMaterialsWithRequestTrace(
	s state, t task, step, git object, gitLib *openspec.Library,
	gitVersion, catalogWarning string, focus *part, otherParts []string,
	rootDir, entry string, ref *openspec.ReflexionReport,
) (object, error) {
	return codecheck.ContextMaterialsWithRequestTrace(c.deskVal(), s, t, step, git, gitLib, gitVersion, catalogWarning, focus, otherParts, rootDir, entry, ref)
}

func (c client) brief(s state) object { return deskcmd.Brief(c.deskVal(), s) }
func (c client) briefFor(s state, holder string) object {
	return deskcmd.BriefFor(c.deskVal(), s, holder)
}
func (c client) briefReady(s state, holder string) object {
	return deskcmd.BriefReady(c.deskVal(), s, holder)
}
func (c client) show(s state, t task) object { return deskcmd.Show(c.deskVal(), s, t) }
func (c client) next(ctx context.Context, s state, t task) (object, error) {
	return deskcmd.Next(c.deskVal(), ctx, s, t)
}
func (c client) projectNext(s state, t task, checkout object) (object, error) {
	return deskcmd.ProjectNext(c.deskVal(), s, t, checkout)
}
func (c client) projectNextCtx(ctx context.Context, s state, t task, checkout object) (object, error) {
	return deskcmd.ProjectNextCtx(c.deskVal(), ctx, s, t, checkout)
}
func (c client) wait(ctx context.Context, args []string) (object, error) {
	return deskcmd.Wait(c.desk(), ctx, args)
}
func (c client) worktreeCommand(ctx context.Context, args []string, allowPrune bool) (object, error) {
	return deskcmd.WorktreeCommand(c.deskVal(), ctx, args, allowPrune)
}
func (c client) consultCmd(ctx context.Context, args []string, in io.Reader) (object, error) {
	return deskcmd.ConsultCmd(c.deskVal(), ctx, args, in)
}
func (c client) handoffCmd(ctx context.Context, args []string, in io.Reader) (object, error) {
	return deskcmd.HandoffCmd(c.deskVal(), ctx, args, in)
}
func (c client) buildHandoffBrief(s state, t task, u binding, p part, recipient string, work object, changedPaths []string, note string) object {
	return deskcmd.BuildHandoffBrief(c.deskVal(), s, t, u, p, recipient, work, changedPaths, note)
}
func (c client) artifactCommand(ctx context.Context, args []string) (object, error) {
	return deskcmd.ArtifactCommand(c.deskVal(), ctx, args)
}
func (c client) recordEvalReportArtifact(ctx context.Context, dir string, report eval.Report) bool {
	return deskcmd.RecordEvalReportArtifact(c.deskVal(), ctx, dir, report)
}
func (c client) recordRegressionReportArtifact(ctx context.Context, dir string, report eval.RegressionReport) bool {
	return deskcmd.RecordRegressionReportArtifact(c.deskVal(), ctx, dir, report)
}
func (c client) mergeChecksCommand(ctx context.Context, args []string) (object, error) {
	return deskcmd.MergeChecksCommand(c.deskVal(), ctx, args)
}
func (c client) pairFinishCmd(ctx context.Context, tok string, args []string) (object, error) {
	return deskcmd.PairFinishCmd(c.deskVal(), ctx, tok, args)
}
func (c client) waveCmd(ctx context.Context, args []string, in io.Reader) (object, error) {
	return deskcmd.WaveCmd(c.deskVal(), ctx, args, in)
}
func (c client) doctorCmd(ctx context.Context, args []string) (object, error) {
	return deskcmd.DoctorCmd(ctx, c.deskVal(), args)
}
