package agentcli

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"sync"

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

type pendingAgentTarget struct {
	server         string
	serverExplicit bool
	project        string
	token          string
	caCert         string
	portExplicit   bool
}

var (
	pendingAgentTargetMu  sync.Mutex
	pendingAgentTargetVal *pendingAgentTarget
)

func setPendingAgentTarget(t pendingAgentTarget) {
	pendingAgentTargetMu.Lock()
	cp := t
	pendingAgentTargetVal = &cp
	pendingAgentTargetMu.Unlock()
}

func clearPendingAgentTarget() {
	pendingAgentTargetMu.Lock()
	pendingAgentTargetVal = nil
	pendingAgentTargetMu.Unlock()
}

func takePendingAgentTarget() (pendingAgentTarget, bool) {
	pendingAgentTargetMu.Lock()
	defer pendingAgentTargetMu.Unlock()
	if pendingAgentTargetVal == nil {
		return pendingAgentTarget{}, false
	}
	out := *pendingAgentTargetVal
	pendingAgentTargetVal = nil
	return out, true
}

type client struct {
	origin    string
	baseURL   string
	projectID string
	actor     string
	bearer    string
	caCert    string
	remote    bool
	autoPort  bool
	configErr error
	http      *http.Client
	stream    *http.Client
}

func clientFromDesk(dc deskclient.Client) client {
	return client{
		origin:    dc.Origin,
		baseURL:   dc.BaseURL,
		projectID: dc.ProjectID,
		actor:     dc.Actor,
		bearer:    dc.Bearer,
		caCert:    dc.CACert,
		remote:    dc.Remote,
		autoPort:  dc.AutoPort,
		configErr: dc.ConfigErr,
		http:      dc.HTTP,
		stream:    dc.Stream,
	}
}

func local(port int) client {
	return localWithActor(port, "agent")
}

func localWithActor(port int, actor string) client {
	if pending, ok := takePendingAgentTarget(); ok {
		opts := deskclient.TargetOptions{
			Server:         pending.server,
			ServerExplicit: pending.serverExplicit,
			Project:        pending.project,
			Token:          pending.token,
			CACert:         pending.caCert,
			Port:           port,
			PortExplicit:   pending.portExplicit,
			Actor:          actor,
		}
		dc, err := deskclient.ResolveClient(opts)
		if err != nil {
			return clientFromDesk(deskclient.ErrorClient(err, actor))
		}
		if dc.Remote {
			return clientFromDesk(dc)
		}
		if pending.portExplicit {
			return newLocalClient(port, actor, true)
		}
	} else if (port == deskclient.DefaultPort || deskclient.IsEnvVRNPort(port)) && !deskclient.HasExplicitPortFlag(os.Args[1:]) {
		dc, err := deskclient.ResolveClient(deskclient.TargetOptions{Port: port, Actor: actor})
		if err != nil {
			return clientFromDesk(deskclient.ErrorClient(err, actor))
		}
		if dc.Remote {
			return clientFromDesk(dc)
		}
	}
	resolvedPort, pinned := lookupLivePortFn.ResolveLocalClientPort(port)
	return newLocalClient(resolvedPort, actor, pinned)
}

func newLocalClient(resolvedPort int, actor string, pinned bool) client {
	bearer := ""
	if actor == "operator" {
		bearer = deskcmd.LoadOperatorBearerToken()
	}
	origin := deskclient.LocalBaseURL(resolvedPort)
	httpClient, streamClient := deskclient.BuildDeskHTTPClients(origin)
	return client{
		origin:   origin,
		baseURL:  origin,
		actor:    actor,
		bearer:   bearer,
		remote:   false,
		autoPort: !pinned,
		http:     httpClient,
		stream:   streamClient,
	}
}

func (c *client) desk() *deskclient.Client {
	return &deskclient.Client{
		Origin:     c.origin,
		BaseURL:    c.baseURL,
		ProjectID:  c.projectID,
		Actor:      c.actor,
		Bearer:     c.bearer,
		CACert:     c.caCert,
		Remote:     c.remote,
		AutoPort:   c.autoPort,
		ConfigErr:  c.configErr,
		HTTP:       c.http,
		Stream:     c.stream,
		LookupPort: lookupLivePortFn,
		OnRebind: func(origin string, httpClient, streamClient *http.Client) {
			c.origin = origin
			c.baseURL = origin
			c.http = httpClient
			c.stream = streamClient
		},
	}
}

func (c client) deskVal() deskclient.Client {
	return deskclient.Client{
		Origin:     c.origin,
		BaseURL:    c.baseURL,
		ProjectID:  c.projectID,
		Actor:      c.actor,
		Bearer:     c.bearer,
		CACert:     c.caCert,
		Remote:     c.remote,
		AutoPort:   c.autoPort,
		ConfigErr:  c.configErr,
		HTTP:       c.http,
		Stream:     c.stream,
		LookupPort: lookupLivePortFn,
	}
}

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
	var cmd ContextCmd
	if _, err := parseSubcmdKong(&cmd, args); err != nil {
		return nil, err
	}
	return contextpack.RunTaskContext(ctx, c.deskVal(), contextpack.ContextDeps{
		ProjectNext: c.projectNext,
		Show:        c.show,
	}, cmd.toOpts())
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

func (c client) evaluateCommand(ctx context.Context, args []string, out io.Writer) error {
	var cmd EvaluateCmd
	if _, err := parseSubcmdKong(&cmd, args); err != nil {
		return err
	}
	return codecheck.RunEvaluate(ctx, c.deskVal(), codecheck.EvaluateHooks{
		RecordEvalArtifact:       c.recordEvalReportArtifact,
		RecordRegressionArtifact: c.recordRegressionReportArtifact,
	}, cmd.toOpts(), out)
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
	var cmd WaitCmd
	if _, err := parseSubcmdKong(&cmd, args); err != nil {
		return nil, err
	}
	return deskcmd.WaitWithOptions(c.desk(), ctx, cmd.toOpts())
}
func (c client) worktreeCommand(ctx context.Context, args []string, allowPrune bool) (object, error) {
	return deskcmd.WorktreeCommand(c.deskVal(), ctx, args, allowPrune)
}
func (c client) handoffCmd(ctx context.Context, args []string, in io.Reader) (object, error) {
	var cmd HandoffCmd
	kctx, err := parseSubcmdKong(&cmd, args)
	if err != nil {
		return nil, err
	}
	switch kctx.Command() {
	case "watch", "watch <task>":
		return deskcmd.RunHandoffWatch(c.deskVal(), ctx, deskcmd.HandoffWatchOptions{
			Task: cmd.Watch.Task, RunID: cmd.Watch.RunID, Part: cmd.Watch.Part, Idle: cmd.Watch.Idle,
			Offer: cmd.Watch.Offer, Accept: cmd.Watch.Accept, Holder: cmd.Watch.Holder,
			From: cmd.Watch.From, To: cmd.Watch.To, Timeout: cmd.Watch.Timeout,
		})
	case "show", "show <task>":
		return deskcmd.RunHandoffPrepare(c.deskVal(), ctx, deskcmd.HandoffPrepareOptions{
			Sub: "show", Task: cmd.Show.Task, RunID: cmd.Show.RunID, Part: cmd.Show.Part, To: cmd.Show.To, Holder: cmd.Show.Holder,
		}, in)
	case "offer", "offer <task>":
		return deskcmd.RunHandoffPrepare(c.deskVal(), ctx, deskcmd.HandoffPrepareOptions{
			Sub: "offer", Task: cmd.Offer.Task, Rev: cmd.Offer.Rev, RunID: cmd.Offer.RunID, Part: cmd.Offer.Part,
			To: cmd.Offer.To, Holder: cmd.Offer.Holder, Body: cmd.Offer.Body,
		}, in)
	case "accept", "accept <task>":
		return deskcmd.RunHandoffAccept(c.deskVal(), ctx, deskcmd.HandoffAcceptOptions{
			Task: cmd.Accept.Task, Rev: cmd.Accept.Rev, HandoffID: cmd.Accept.HandoffID,
			Holder: cmd.Accept.Holder, Accept: cmd.Accept.Accept, Body: cmd.Accept.Body,
		}, in)
	case "decline", "decline <task>":
		return deskcmd.RunHandoffResolve(c.deskVal(), ctx, deskcmd.HandoffResolveOptions{
			Sub: "decline", Task: cmd.Decline.Task, Rev: cmd.Decline.Rev, HandoffID: cmd.Decline.HandoffID,
			Holder: cmd.Decline.Holder, Body: cmd.Decline.Body,
		}, in)
	case "cancel", "cancel <task>":
		return deskcmd.RunHandoffResolve(c.deskVal(), ctx, deskcmd.HandoffResolveOptions{
			Sub: "cancel", Task: cmd.Cancel.Task, Rev: cmd.Cancel.Rev, HandoffID: cmd.Cancel.HandoffID,
			Holder: cmd.Cancel.Holder, Body: cmd.Cancel.Body,
		}, in)
	default:
		return nil, fmt.Errorf("%s", usage)
	}
}
func (c client) buildHandoffBrief(s state, t task, u binding, p part, recipient string, work object, changedPaths []string, note string) object {
	return deskcmd.BuildHandoffBrief(c.deskVal(), s, t, u, p, recipient, work, changedPaths, note)
}
func (c client) recordEvalReportArtifact(ctx context.Context, dir string, report eval.Report) bool {
	return deskcmd.RecordEvalReportArtifact(c.deskVal(), ctx, dir, report)
}
func (c client) recordRegressionReportArtifact(ctx context.Context, dir string, report eval.RegressionReport) bool {
	return deskcmd.RecordRegressionReportArtifact(c.deskVal(), ctx, dir, report)
}
func (c client) pairFinishCmd(ctx context.Context, tok string, args []string) (object, error) {
	return deskcmd.PairFinishCmd(c.deskVal(), ctx, tok, args)
}
