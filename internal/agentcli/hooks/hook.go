package hooks

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"vernier/internal/agentcli/delivery"
	"vernier/internal/agentcli/deskclient"
	"vernier/internal/agentcli/ops"
	"vernier/internal/gitcheck"
	"vernier/internal/hook"
)

const SessionStartSkillDriftNotice = "Внимание: установленный навык vernier устарел относительно бинарника vrn — выполните vrn setup для обновления."

var (
	UserHomeDir         = os.UserHomeDir
	hookSnapshotBackend gitcheck.SnapshotBackend
)

type ExitError struct {
	Code   int
	Stderr string
}

func (e *ExitError) Error() string {
	if e.Stderr != "" {
		return e.Stderr
	}
	return fmt.Sprintf("hook exited with code %d", e.Code)
}

type RunBinding struct {
	Rev              int64
	TaskID           string
	TaskKey          string
	Plan             int
	Part             string
	RunID            int64
	CriticalStatus   string
	HoldActive       bool
	LeaseFingerprint string
	Repo             string
	Root             string
	Branch           string
	HeadSHA          string
	Holder           string
}

type hookCmdArgs struct {
	harness         hook.Harness
	eventKind       hook.EventKind
	dir             string
	task            string
	run             int64
	part            string
	holder          string
	coeditState     string
	trajectoryState string
	consumer        string
}

func parseHookCmdArgs(args []string) (hookCmdArgs, error) {
	f := deskclient.Flags("hook")
	harnessRaw := f.String("harness", "", "")
	eventRaw := f.String("event", "", "")
	dirFlag := f.String("dir", "", "")
	taskFlag := f.String("task", "", "")
	runFlag := f.Int64("run", 0, "")
	partFlag := f.String("part", "", "")
	holderFlag := f.String("holder", "", "")
	coeditStateFlag := f.String("coedit-state", "", "")
	trajectoryStateFlag := f.String("trajectory-state", "", "")
	consumerFlag := f.String("consumer", "default", "")

	if err := f.Parse(args); err != nil || f.NArg() != 0 {
		return hookCmdArgs{}, errors.New(deskclient.UsageText)
	}
	harness, err := hook.ParseHarness(*harnessRaw)
	if err != nil {
		return hookCmdArgs{}, err
	}
	eventKind, err := hook.ParseEventKind(*eventRaw)
	if err != nil {
		return hookCmdArgs{}, err
	}
	if *taskFlag != "" && !deskclient.TaskKey.MatchString(*taskFlag) {
		return hookCmdArgs{}, errors.New("укажите задачу в виде VRN-N")
	}
	if *partFlag != "" && !deskclient.PartKey.MatchString(*partFlag) {
		return hookCmdArgs{}, errors.New("укажите часть в виде R1")
	}
	if *runFlag < 0 {
		return hookCmdArgs{}, errors.New("номер запуска должен быть положительным")
	}
	if !delivery.ValidConsumer.MatchString(*consumerFlag) {
		return hookCmdArgs{}, errors.New("некорректное имя потребителя")
	}
	return hookCmdArgs{
		harness:         harness,
		eventKind:       eventKind,
		dir:             strings.TrimSpace(*dirFlag),
		task:            *taskFlag,
		run:             *runFlag,
		part:            *partFlag,
		holder:          strings.TrimSpace(*holderFlag),
		coeditState:     strings.TrimSpace(*coeditStateFlag),
		trajectoryState: strings.TrimSpace(*trajectoryStateFlag),
		consumer:        *consumerFlag,
	}, nil
}

func resolveHookWorkDir(dirFlag, evWorkDir string) string {
	workDir := dirFlag
	if workDir == "" {
		workDir = strings.TrimSpace(evWorkDir)
	}
	if workDir == "" {
		if cwd, err := os.Getwd(); err == nil {
			workDir = cwd
		}
	}
	if workDir != "" {
		if abs, err := filepath.Abs(workDir); err == nil {
			workDir = abs
		}
		if resolved, err := filepath.EvalSymlinks(workDir); err == nil {
			workDir = resolved
		}
	}
	return workDir
}

func needsHookResolution(c deskclient.Client, workDir string) bool {
	if workDir == "" || c.ConfigErr != nil || c.IsRemote() || deskclient.HasExplicitPortFlag(os.Args[1:]) {
		return false
	}
	if port, err := strconv.Atoi(strings.TrimSpace(os.Getenv("VRN_PORT"))); err == nil && deskclient.ValidPort(port) {
		return false
	}
	cwd, err := os.Getwd()
	if err == nil && cwd == workDir {
		return false
	}
	if c.AutoPort {
		return true
	}
	// The root CLI can pass a non-default .vernier/port to LocalWithActor,
	// which otherwise looks exactly like an explicitly pinned port.
	if c.BaseURL == "" || c.ProjectID != "" {
		return false
	}
	port := ops.ResolveProjectPort(cwd, deskclient.DefaultPort, false)
	return port != deskclient.DefaultPort && c.EffectiveOrigin() == deskclient.LocalBaseURL(port)
}

// The standard local transport derives its expected hash from os.Getwd().
// Keep the same isolation check scoped to the event, without changing process cwd.
type hookRepoTransport struct {
	*http.Transport
	expectedHash string
}

func (tr hookRepoTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	res, err := tr.Transport.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	hash := strings.TrimSpace(res.Header.Get(deskclient.HeaderRepoHash))
	if hash != "" && !strings.EqualFold(hash, tr.expectedHash) {
		_ = res.Body.Close()
		return nil, fmt.Errorf("%w: %s serves a different repository than the hook working directory", deskclient.ErrProjectIsolationMismatch, req.URL.Host)
	}
	return res, nil
}

func resolveHookClient(workDir, actor string) (deskclient.Client, error) {
	c, err := deskclient.ResolveClient(deskclient.TargetOptions{CWD: workDir, Actor: actor})
	if err != nil || c.IsRemote() {
		return c, err
	}
	// Client retries resolve against the process cwd. Do not let a failed
	// event request fall back to another workspace's Desk.
	c.AutoPort = false
	if root, ok := deskclient.CanonicalGitRepoRoot(workDir); ok {
		tr, err := deskclient.BuildHTTPTransport(c.CACert)
		if err != nil {
			c.Close()
			return deskclient.Client{}, err
		}
		c.HTTP.Transport = hookRepoTransport{tr, deskclient.RepoRootHash(root)}
	}
	return c, nil
}

func initHookTrackers(harness hook.Harness, workDir, sessionKey, coeditState, trajectoryState string) (*hook.CoEditTracker, *hook.TrajectoryTracker) {
	stateFile := coeditState
	if stateFile == "" && workDir != "" {
		if path, err := hook.DefaultCoEditStateFile(workDir, sessionKey); err == nil {
			stateFile = path
		}
	}
	var tracker *hook.CoEditTracker
	if stateFile != "" {
		tracker = hook.NewCoEditTracker(stateFile)
	}

	trajectoryFile := trajectoryState
	if trajectoryFile == "" {
		if coeditState != "" {
			trajectoryFile = filepath.Join(filepath.Dir(coeditState), "trajectory-"+string(harness)+"-"+filepath.Base(coeditState))
		} else if workDir != "" {
			trajSession := string(harness)
			if sessionKey != "" {
				trajSession = trajSession + "-" + sessionKey
			}
			if path, err := hook.DefaultTrajectoryStateFile(workDir, trajSession); err == nil {
				trajectoryFile = path
			}
		}
	}
	var trajectoryTracker *hook.TrajectoryTracker
	if trajectoryFile != "" {
		trajectoryTracker = hook.NewTrajectoryTracker(trajectoryFile)
	}
	return tracker, trajectoryTracker
}

func Cmd(ctx context.Context, c deskclient.Client, args []string, in io.Reader, out io.Writer) error {
	opts, err := parseHookCmdArgs(args)
	if err != nil {
		return err
	}

	const maxHookInput = 1 << 20
	rawInput, err := io.ReadAll(io.LimitReader(in, maxHookInput+1))
	if err != nil {
		return fmt.Errorf("не удалось прочитать stdin хука: %w", err)
	}
	if len(rawInput) > maxHookInput {
		return errors.New("входные данные хука превышают 1 МиБ")
	}

	var ev hook.HookEvent
	if opts.harness == hook.HarnessGit {
		// Git hooks (e.g. pre-push) pass plain-text ref lines on stdin, not JSON.
		ev, err = hook.ParseInput(opts.harness, opts.eventKind, nil)
		if err != nil {
			return err
		}
		ev.ToolPayload = strings.TrimSpace(string(rawInput))
	} else {
		ev, err = hook.ParseInput(opts.harness, opts.eventKind, rawInput)
		if err != nil {
			return err
		}
	}

	workDir := resolveHookWorkDir(opts.dir, ev.WorkDir)
	ev.WorkDir = workDir
	if needsHookResolution(c, workDir) {
		c, err = resolveHookClient(workDir, c.Actor)
		if err != nil {
			return err
		}
		defer c.Close()
	}

	explicitBinding := opts.task != "" || opts.run > 0 || opts.part != ""
	var initialBinding *RunBinding
	var initialState deskclient.State
	var initialPendingAttention []hook.PendingAttention
	var initialStateErr error
	var preResolved preResolvedHookRun
	if workDir != "" || explicitBinding {
		if opts.eventKind == hook.EventPreTool && c.ConfigErr == nil {
			if cached, ok := LookupCachedPolicyLease(c, workDir, opts.task, opts.part, opts.run); ok {
				initialBinding, initialState = cachedLeaseToBindingAndState(cached, opts.holder)
			}
		}
		if initialBinding == nil {
			bound, st, taintByRun, pendingAtt, stateErr, runErr := resolveRunWithTaintAndAttention(ctx, c, workDir, opts.task, opts.part, opts.holder, opts.run)
			preResolved = preResolvedHookRun{
				resolved:   true,
				bound:      bound,
				state:      st,
				taintByRun: taintByRun,
				stateErr:   stateErr,
				runErr:     runErr,
			}
			if stateErr != nil {
				initialStateErr = stateErr
			} else if runErr == nil {
				initialBinding = bound
				initialState = st
				initialPendingAttention = pendingAtt
				if !c.IsRemote() && bound != nil {
					if taintState, ok := taintByRun[bound.RunID]; ok {
						StoreLocalPolicyLease(ctx, c, workDir, bound, st, taintState)
					}
				}
			}
		}
	}

	sessionKey := ev.SessionID
	if sessionKey == "" && initialBinding != nil && initialBinding.RunID > 0 {
		sessionKey = fmt.Sprintf("run-%d", initialBinding.RunID)
	}
	tracker, trajectoryTracker := initHookTrackers(opts.harness, workDir, sessionKey, opts.coeditState, opts.trajectoryState)

	cfg := buildHookLifecycleConfig(c, opts, workDir, sessionKey, ev.StopHookActive, tracker, trajectoryTracker, explicitBinding, initialBinding, initialState, initialPendingAttention, initialStateErr, &preResolved)

	blindBefore, trackBlind := snapshotBlindEditsCount(opts.eventKind, trajectoryTracker)
	res, err := hook.HandleEvent(ctx, cfg, ev)
	if err != nil {
		return err
	}
	if opts.eventKind == hook.EventPostTool {
		recordPostToolHookSnapshots(ctx, c, initialBinding, workDir, ev, trajectoryTracker, blindBefore, trackBlind)
	}
	emitHookTelemetry(ctx, c, opts, initialBinding, workDir, ev, res, trajectoryTracker)

	formatted, err := hook.FormatOutput(opts.harness, opts.eventKind, res)
	if err != nil {
		return err
	}

	if len(formatted.Stdout) > 0 {
		if _, err := out.Write(append(formatted.Stdout, '\n')); err != nil {
			return err
		}
	}
	if formatted.ExitCode != 0 {
		return &ExitError{Code: formatted.ExitCode, Stderr: formatted.Stderr}
	}
	return nil
}

func buildHookLifecycleConfig(
	c deskclient.Client,
	opts hookCmdArgs,
	workDir, sessionKey string,
	stopHookActive bool,
	tracker *hook.CoEditTracker,
	trajectoryTracker *hook.TrajectoryTracker,
	explicitBinding bool,
	initialBinding *RunBinding,
	initialState deskclient.State,
	initialPendingAttention []hook.PendingAttention,
	initialStateErr error,
	preResolved *preResolvedHookRun,
) hook.LifecycleConfig {
	cfg := hook.LifecycleConfig{
		WorkDir:    workDir,
		CoEdit:     tracker,
		Trajectory: trajectoryTracker,
		SessionStartFunc: func(ctx context.Context) ([]string, error) {
			PreserveOpenAttentionOnSessionStart(c, workDir, initialBinding, sessionKey, initialPendingAttention)
			signals, err := inboxSignals(ctx, c, workDir, opts.task, opts.part, opts.run, opts.consumer, sessionKey, true, initialPendingAttention)
			if err != nil {
				signals = nil
			}
			if notice := CheckInstalledSkillDriftNotice(opts.harness, ""); notice != "" {
				signals = append(signals, notice)
			}
			if len(signals) == 0 && err != nil {
				return nil, err
			}
			return signals, nil
		},
		InboxSignalFunc: func(ctx context.Context) ([]string, error) {
			return inboxSignals(ctx, c, workDir, opts.task, opts.part, opts.run, opts.consumer, sessionKey, false, initialPendingAttention)
		},
		PendingAttentionFunc: func(ctx context.Context, newOnly bool) ([]hook.PendingAttention, error) {
			if !newOnly {
				if stopHookActive {
					return nil, nil
				}
				return ResolveStopPendingAttention(ctx, c, workDir, opts.task, opts.part, opts.holder, opts.run, initialPendingAttention)
			}
			return ConsumeNewPendingAttention(c, workDir, initialBinding, sessionKey, initialPendingAttention), nil
		},
		PreToolFunc: func(ctx context.Context, ev hook.HookEvent) (hook.LifecycleResult, error) {
			return preToolCheckWithInitial(ctx, c, workDir, opts.task, opts.part, opts.holder, opts.run, ev, preResolved)
		},
		DeferShellPolicy: true,
		StopGate: hook.StopGateConfig{
			WorkRoot:         workDir,
			ArchCheck:        hook.DefaultArchCheck,
			StopHookActive:   stopHookActive,
			SkipCleanSession: shouldSkipCleanStopGate(initialBinding, initialState, explicitBinding, trajectoryTracker),
			SkipReadOnly:     shouldSkipReadOnlyStopGate(initialBinding, initialState, explicitBinding, initialStateErr, workDir, trajectoryTracker),
		},
		ReportCheckOutcomeFunc: func(ctx context.Context, report hook.StopGateReport) error {
			if len(report.Checks) == 0 {
				return nil
			}
			required := explicitBinding || initialBinding != nil || (initialStateErr != nil && IsBoundProjectWorktree(workDir))
			bound, err := reportCheckOutcomeWithBinding(ctx, c, workDir, opts.task, opts.part, opts.holder, opts.run, required, report, initialBinding)
			if bound != nil && !bound.HoldActive {
				_ = newHookSnapshotClient(c).CaptureStopGateCheckpoint(ctx, bound, workDir, report, trajectoryTracker)
			}
			return err
		},
	}
	if initialBinding != nil {
		cfg.Task = initialBinding.TaskID
		cfg.TaskKey = initialBinding.TaskKey
		cfg.RunID = initialBinding.RunID
		cfg.Part = initialBinding.Part
		cfg.Plan = initialBinding.Plan
		cfg.Repo = initialBinding.Repo
		cfg.Branch = initialBinding.Branch
		cfg.HeadSHA = initialBinding.HeadSHA
		cfg.HoldActive = initialBinding.HoldActive
		cfg.Phase, cfg.AllowedPaths = ResolveRunPhaseAndPaths(initialState, initialBinding)
	}
	return cfg
}

func shouldSkipCleanStopGate(binding *RunBinding, st deskclient.State, explicitBinding bool, tracker *hook.TrajectoryTracker) bool {
	if binding == nil && !explicitBinding {
		return true
	}
	if binding != nil {
		phase, _ := ResolveRunPhaseAndPaths(st, binding)
		if phase == hook.PhaseSpec || phase == hook.PhaseReview {
			return true
		}
	}
	if tracker != nil {
		if snap := tracker.Snapshot(); snap.WriteOps > 0 || snap.FilesWritten > 0 {
			return false
		}
	}
	return true
}

func shouldSkipReadOnlyStopGate(
	binding *RunBinding,
	st deskclient.State,
	explicitBinding bool,
	stateErr error,
	workDir string,
	tracker *hook.TrajectoryTracker,
) bool {
	if binding != nil {
		phase, _ := ResolveRunPhaseAndPaths(st, binding)
		return phase == hook.PhaseSpec || phase == hook.PhaseReview
	}
	if explicitBinding {
		return false
	}
	if stateErr != nil && IsBoundProjectWorktree(workDir) {
		return false
	}
	if tracker != nil {
		if snap := tracker.Snapshot(); snap.WriteOps > 0 || snap.FilesWritten > 0 {
			return false
		}
	}
	return true
}

func emitHookTelemetry(
	ctx context.Context,
	c deskclient.Client,
	opts hookCmdArgs,
	binding *RunBinding,
	workDir string,
	ev hook.HookEvent,
	res hook.LifecycleResult,
	tracker *hook.TrajectoryTracker,
) {
	if opts.eventKind == hook.EventPreTool && !res.Allowed && !res.Ask {
		ReportHookBlockTelemetry(ctx, c, opts.harness, binding, opts.task, opts.part, opts.run, workDir, ev, res)
	}
	if opts.eventKind == hook.EventStop {
		ReportManualStopTelemetry(ctx, c, opts.harness, binding, opts.task, opts.part, opts.run, tracker)
	}
}

func newHookSnapshotClient(c deskclient.Client) *SnapshotClient {
	sc := NewSnapshotClient(c, hookSnapshotBackend)
	if _, ok := parsePositiveDispatchID(os.Getenv("VRN_DISPATCH_ID")); ok {
		sc.ActorKind = SnapshotActorWorker
	}
	return sc
}

func snapshotBlindEditsCount(kind hook.EventKind, tracker *hook.TrajectoryTracker) (int, bool) {
	if kind != hook.EventPostTool || tracker == nil {
		return 0, false
	}
	if snap := tracker.Snapshot(); snap.BlindEdits != nil {
		return *snap.BlindEdits, true
	}
	return 0, false
}

func recordPostToolHookSnapshots(
	ctx context.Context,
	c deskclient.Client,
	binding *RunBinding,
	workDir string,
	ev hook.HookEvent,
	tracker *hook.TrajectoryTracker,
	blindBefore int,
	trackBlind bool,
) {
	if binding == nil || binding.RunID <= 0 || binding.HoldActive {
		return
	}
	var blindPaths map[string]bool
	if trackBlind && tracker != nil && ev.ToolSucceeded {
		if snap := tracker.Snapshot(); snap.BlindEdits != nil && *snap.BlindEdits > blindBefore {
			blindPaths = resolvePostToolBlindPaths(workDir, binding, ev, *snap.BlindEdits-blindBefore)
		}
	}
	client := newHookSnapshotClient(c)
	rep := client.RecordPostToolWriteBlobs(ctx, binding, workDir, ev, tracker, PostToolSnapshotOptions{
		BlindPaths: blindPaths,
	})
	if rep.CheckpointTrigger != "" {
		_ = client.CaptureLiveCheckpoint(ctx, binding, workDir, rep.CheckpointTrigger, tracker)
	}
}

func resolvePostToolBlindPaths(workDir string, binding *RunBinding, ev hook.HookEvent, delta int) map[string]bool {
	if delta <= 0 {
		return nil
	}
	root, rawRoot := resolveSnapshotWorktreeRoot(workDir, binding)
	if root == "" {
		return nil
	}
	seen := map[string]bool{}
	for _, raw := range extractPostToolWriteTargets(ev) {
		if rel, ok := normalizeHookSnapshotRelPath(workDir, root, rawRoot, raw); ok {
			seen[rel] = true
		}
	}
	if len(seen) == 0 || delta < len(seen) {
		return nil
	}
	return seen
}
