package agentcli

import (
	"context"
	"io"
	"os"
	"time"

	"vernier/internal/agentcli/codecheck"
	"vernier/internal/agentcli/contextpack"
	"vernier/internal/agentcli/delivery"
	"vernier/internal/agentcli/deskclient"
	"vernier/internal/agentcli/deskcmd"
	"vernier/internal/agentcli/hooks"
	"vernier/internal/agentcli/ops"
	"vernier/internal/agentcli/workflow"
	"vernier/internal/eval"
	"vernier/internal/hook"
	"vernier/internal/i18n"
	"vernier/internal/openspec"
)

const (
	maxUsageErrorBytes           = deskclient.MaxUsageErrorBytes
	artifactMaxTextBytes         = deskclient.ArtifactMaxTextBytes
	skipSkillDriftEnv            = ops.SkipSkillDriftEnv
	sessionStartSkillDriftNotice = hooks.SessionStartSkillDriftNotice
	contextMaterialsLimit        = contextpack.ContextMaterialsLimit
	compactPathsThreshold        = deskcmd.CompactPathsThreshold
)

var (
	subcommandUsage = deskclient.SubcommandUsage
	waitInterval    = 2 * time.Second

	portRetryBackoffs = []time.Duration{
		150 * time.Millisecond,
		350 * time.Millisecond,
	}
	watchReconnectInitial = 200 * time.Millisecond
	watchReconnectMax     = time.Second

	briefDoctorWarningsCollector = defaultCollectBriefDoctorWarnings
	skillDriftHomeDir            = os.UserHomeDir
	hookUserHomeDir              = os.UserHomeDir
	localGitWorkdir              = os.Getwd
)

func init() {
	deskclient.UsageText = usage
	deskclient.PassthroughHelp = func(cmd string) string { return passthroughCommandHelp[cmd] }
	deskclient.WantsHelpFunc = WantsHelp
	deskclient.DefaultLookupPort = func(cwd string) (int, bool) { return lookupLivePortFn(cwd) }
	deskclient.PortRetryBackoffsFunc = func() []time.Duration { return portRetryBackoffs }
	deskclient.WatchReconnectInitialFunc = func() time.Duration { return watchReconnectInitial }
	deskclient.WatchReconnectMaxFunc = func() time.Duration { return watchReconnectMax }
	deskclient.WaitIntervalFunc = func() time.Duration { return waitInterval }
	deskclient.OperatorBearerTokenLoader = deskcmd.LoadOperatorBearerToken
	ops.SkillDriftHomeDir = func() (string, error) { return skillDriftHomeDir() }
	ops.BriefDoctorWarningsCollector = func() []deskclient.Object { return briefDoctorWarningsCollector() }
	hooks.UserHomeDir = func() (string, error) { return hookUserHomeDir() }
	contextpack.LocalGitWorkdir = func() (string, error) { return localGitWorkdir() }
}

// Exported CLI entrypoints delegated to subpackages.
func ResolveCLILocale(explicit string) i18n.Locale { return deskclient.ResolveCLILocale(explicit) }
func ExtractLangFlag(args []string) string         { return deskclient.ExtractLangFlag(args) }
func LocalizeUsageHeader(loc i18n.Locale, text string) string {
	return deskclient.LocalizeUsageHeader(loc, text)
}
func ContextChanges(out Object, scope, since string, rev int64, work Object, letters []Object, git Object, snap FileSnapshot, materials Object) {
	contextpack.ContextChanges(out, scope, since, rev, work, letters, git, snap, materials)
}
func BuildImplementationMaterialsWithTrace(lib openspec.Library, rootDir string, paths []string, version string, query openspec.RequestTraceQuery) (object, error) {
	return codecheck.BuildImplementationMaterialsWithTrace(lib, rootDir, paths, version, query)
}
func RunOperatorSetup(args []string, out io.Writer) error {
	return deskcmd.RunOperatorSetup(args, out)
}
func RunOperatorInit(ctx context.Context, args []string, out io.Writer) error {
	return deskcmd.RunOperatorInit(ctx, args, out)
}
func RunOperatorDoctor(ctx context.Context, port int, args []string, out io.Writer) error {
	return deskcmd.RunOperatorDoctor(ctx, port, args, out)
}
func RunOperatorWorktree(ctx context.Context, args []string, out io.Writer, ports ...int) error {
	return deskcmd.RunOperatorWorktree(ctx, args, out, ports...)
}
func RunOperatorHook(ctx context.Context, port int, args []string, in io.Reader, out io.Writer) error {
	return deskcmd.RunOperatorHook(ctx, port, args, in, out)
}
func RunOperatorStatus(ctx context.Context, port int, asJSON bool, out io.Writer) error {
	return deskcmd.RunOperatorStatus(ctx, port, asJSON, out)
}
func RunOperatorClose(ctx context.Context, port int, args []string, out io.Writer) error {
	return deskcmd.RunOperatorClose(ctx, port, args, out)
}
func RunOperatorPair(ctx context.Context, port int, args []string, out io.Writer) error {
	return deskcmd.RunOperatorPair(ctx, port, args, out)
}
func RunOperatorJournalExport(ctx context.Context, port int, args []string, out io.Writer) error {
	return contextpack.RunOperatorJournalExport(ctx, port, args, out)
}

// Thin internal wrappers preserved for root tests and compat_exports.
func checkTaskRev(s state, t task, rev int64) error { return deskclient.CheckTaskRev(s, t, rev) }
func effectiveWriteRev(s state, rev int64) int64    { return deskclient.EffectiveWriteRev(s, rev) }
func unblocksLabel(count int) string                { return deskclient.UnblocksLabel(count) }
func readEvidence(src string, in io.Reader) ([]openspec.ScenarioEvidence, error) {
	return deskclient.ReadEvidence(src, in)
}
func checkCommonFlagMistakes(subcmd string, args []string) error {
	return deskclient.CheckCommonFlagMistakes(subcmd, args)
}
func subcommandUsageError(subcmd, reason string) error {
	return deskclient.SubcommandUsageError(subcmd, reason)
}
func decorateStartResult(out object, tk, part string, runID int64) {
	deskclient.DecorateStartResult(out, tk, part, runID)
}
func runLocalGit(ctx context.Context, dir string, args ...string) (string, error) {
	return deskclient.RunLocalGit(ctx, dir, args...)
}
func trimTailUTF8(raw string, maxBytes int) string { return deskclient.TrimTailUTF8(raw, maxBytes) }
func parseDeliveryFlags(cmd string, args []string) (subscription, string, time.Duration, error) {
	return delivery.ParseDeliveryFlags(cmd, args)
}
func workingCopy(ctx context.Context, s state, t task) (object, error) {
	return workflow.WorkingCopy(ctx, s, t)
}
func workingCopyChanges(ctx context.Context, s state, t task) (object, []string, error) {
	return workflow.WorkingCopyChanges(ctx, s, t)
}
func buildSchedule(s state, requestedHolder string) scheduleReport {
	return workflow.BuildSchedule(s, requestedHolder)
}
func buildScheduleContext(ctx context.Context, s state, requestedHolder string) scheduleReport {
	return workflow.BuildScheduleContext(ctx, s, requestedHolder)
}
func schedulePriority(title string) int { return workflow.SchedulePriority(title) }
func collectBriefDoctorWarnings() []object {
	return ops.CollectBriefDoctorWarnings()
}
func defaultCollectBriefDoctorWarnings() []object {
	return ops.DefaultCollectBriefDoctorWarnings()
}
func collectSkillDriftWarningsForHome(home string) []object {
	return ops.CollectSkillDriftWarningsForHome(home)
}
func resolveRunPhaseAndPaths(s state, bound *hookRunBinding) (hook.Phase, []string) {
	return hooks.ResolveRunPhaseAndPaths(s, bound)
}

type contextMaterialsOptions struct {
	tier        string
	budgetBytes int
	now         time.Time
}

func inspectLocalGit(dir string) object    { return contextpack.InspectLocalGit(dir) }
func shortRef(s string) string             { return contextpack.ShortRef(s) }
func stripVRNPlanBlock(body string) string { return contextpack.StripVRNPlanBlock(body) }
func catalogCommand(cmd string, args []string) (object, error) {
	return codecheck.CatalogCommand(cmd, args)
}
func archCheckCommand(args []string) (object, error) { return codecheck.ArchCheckCommand(args) }
func includeInErosionTree(rel string) bool           { return codecheck.IncludeInErosionTree(rel) }
func formatReflexionOutput(arch openspec.Architecture, report openspec.ReflexionReport, strict, full bool) object {
	return codecheck.FormatReflexionOutput(arch, report, strict, full)
}
func specValidateCommand(root, key string) (object, error) {
	return codecheck.SpecValidateCommand(root, key)
}
func runSpecValidateCLI(args []string, out io.Writer, pretty bool) error {
	return codecheck.RunSpecValidateCLI(args, out, pretty)
}
func testGuardCommand(ctx context.Context, args []string, out io.Writer) error {
	return codecheck.TestGuardCommand(ctx, args, out)
}
func auditCommand(ctx context.Context, args []string, out io.Writer) error {
	return codecheck.AuditCommand(ctx, args, out)
}
func buildEvalScenarioEvidence(scenario string, report eval.Report) (*openspec.ScenarioEvidence, error) {
	return codecheck.BuildEvalScenarioEvidence(scenario, report)
}
func buildRegressionScenarioEvidence(scenario string, report eval.RegressionReport) (*openspec.ScenarioEvidence, error) {
	return codecheck.BuildRegressionScenarioEvidence(scenario, report)
}
func validateCodeScenarioEvidence(ev openspec.ScenarioEvidence, expectedCommitSHA, expectedTreeSHA string) error {
	return codecheck.ValidateCodeScenarioEvidence(ev, expectedCommitSHA, expectedTreeSHA)
}
func catalogToLibrary(cat openspec.Catalog) openspec.Library { return codecheck.CatalogToLibrary(cat) }

func compactBriefSchedule(sched scheduleReport) object { return deskcmd.CompactBriefSchedule(sched) }
func compactBriefOutput(full object) object            { return deskcmd.CompactBriefOutput(full) }
func compactNextOutput(full object) object             { return deskcmd.CompactNextOutput(full) }
func hasMergeHead(ctx context.Context, dir string) bool {
	return deskcmd.HasMergeHead(ctx, dir)
}
func fileConflictMarkerLines(fullPath string) ([]int, error) {
	return deskcmd.FileConflictMarkerLines(fullPath)
}
func projectMergeWait(s state, t task) *mergeWait {
	return deskcmd.ProjectMergeWait(s, t)
}
func setupCmd(args []string) (object, error) { return deskcmd.SetupCmd(args) }
func initCmd(ctx context.Context, args []string) (object, error) {
	return deskcmd.InitCmd(ctx, args)
}

type discoveryDraft struct {
	Version  int                `json:"version"`
	Head     string             `json:"head"`
	Findings []discoveryFinding `json:"findings"`
}

type discoveryFinding struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Status   string `json:"status"`
	Evidence string `json:"evidence"`
}

type handoffWatch struct {
	task, part, from, to string
	run                  int64
	idle                 time.Duration
	offer, accept        bool
	pending              int64
	inner                deskcmd.HandoffWatch
}

func (w *handoffWatch) sync() *deskcmd.HandoffWatch {
	w.inner.Configure(w.task, w.part, w.from, w.to, w.run, w.idle, w.offer, w.accept, w.pending)
	return &w.inner
}

func (w *handoffWatch) idleAt(now time.Time, digest string) bool {
	return w.sync().IdleAt(now, digest)
}

func (w *handoffWatch) poll(ctx context.Context, c client, now time.Time) (object, error) {
	out, err := w.sync().Poll(ctx, c.deskVal(), now)
	w.pending = w.inner.Pending()
	return out, err
}
