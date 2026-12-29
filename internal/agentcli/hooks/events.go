package hooks

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"vernier/internal/agentcli/deskclient"
	"vernier/internal/agentcli/workflow"
	"vernier/internal/gitcheck"
	"vernier/internal/hook"
	"vernier/internal/openspec"
	"vernier/internal/security"
)

const (
	hookTelemetryTimeout       = 400 * time.Millisecond
	remoteHookTelemetryTimeout = 3 * time.Second
)

func effectiveHookTelemetryTimeout(origin string) time.Duration {
	if workflow.IsRemoteOrigin(origin) {
		return remoteHookTelemetryTimeout
	}
	return hookTelemetryTimeout
}

func effectiveHookTelemetryTimeoutForClient(c deskclient.Client) time.Duration {
	if c.IsRemote() {
		return remoteHookTelemetryTimeout
	}
	return effectiveHookTelemetryTimeout(c.EffectiveOrigin())
}

type preResolvedHookRun struct {
	resolved   bool
	bound      *RunBinding
	state      deskclient.State
	taintByRun map[int64]security.TaintState
	stateErr   error
	runErr     error
}

func PreToolCheck(ctx context.Context, c deskclient.Client, workDir, taskFlag, partFlag, holderFlag string, runFlag int64, ev hook.HookEvent) (hook.LifecycleResult, error) {
	return preToolCheckWithInitial(ctx, c, workDir, taskFlag, partFlag, holderFlag, runFlag, ev, nil)
}

func resolvePreToolBinding(
	ctx context.Context,
	c deskclient.Client,
	workDir, taskFlag, partFlag, holderFlag string,
	runFlag int64,
	ev hook.HookEvent,
	pre *preResolvedHookRun,
) preToolRunResolution {
	if pre == nil || !pre.resolved {
		return resolveHookRunForPreTool(ctx, c, workDir, taskFlag, partFlag, holderFlag, runFlag, ev)
	}
	if pre.stateErr == nil && pre.runErr == nil && pre.bound != nil {
		return preToolRunResolution{client: c, bound: pre.bound, state: pre.state, taintByRun: pre.taintByRun}
	}
	canReResolve := canReResolveHookClient(c) //nolint:contextcheck // canReResolveHookClient takes no context
	if !canReResolve && (pre.stateErr != nil || taskFlag != "" || runFlag > 0) {
		return preToolRunResolution{client: c, bound: pre.bound, state: pre.state, taintByRun: pre.taintByRun, stateErr: pre.stateErr, runErr: pre.runErr}
	}
	workResolveDir := nearestExistingDir(workDir)
	workRoot, workInGit := canonicalGitRoot(workResolveDir) //nolint:contextcheck // canonicalGitRoot takes no context
	resolvedFiles := workflow.ResolveHookEventFilePaths(workDir, ev.FilePaths)
	cdDirs, hasCd := workflow.ExtractHookCdDirs(workDir, ev.Command)
	candidates := workflow.CollectHookHintDirs(workDir, resolvedFiles, cdDirs)
	return resolveHookRunFromCandidates(
		ctx, c, canReResolve, workRoot, workInGit,
		taskFlag, partFlag, holderFlag, runFlag,
		pre.state, pre.taintByRun, pre.stateErr, pre.runErr,
		candidates, resolvedFiles, strings.TrimSpace(ev.Command) != "", cdDirs, hasCd,
	)
}

func isStrictlyReadOnlyPreToolEvent(ev hook.HookEvent, workDir string) bool {
	for _, p := range ev.FilePaths {
		if _, blocked := hook.CheckSensitivePath(p); blocked {
			return false
		}
	}
	if len(ev.FilePaths) > 0 && !workflow.IsReadOnlyToolName(ev.ToolName) {
		return false
	}
	if strings.TrimSpace(ev.Command) != "" && !workflow.IsShellCommandReadOnlyForTaint(ev.Command, workDir) {
		return false
	}
	return len(ev.FilePaths) > 0 || strings.TrimSpace(ev.Command) != ""
}

func preToolCheckWithInitial(ctx context.Context, c deskclient.Client, workDir, taskFlag, partFlag, holderFlag string, runFlag int64, ev hook.HookEvent, pre *preResolvedHookRun) (hook.LifecycleResult, error) {
	if ev.Event == hook.EventGitPreCommit || ev.Event == hook.EventGitPrePush {
		return GitCheck(ctx, workDir, ev)
	}
	hasCmd := strings.TrimSpace(ev.Command) != ""
	hasPaths := len(ev.FilePaths) > 0
	if !hasCmd && !hasPaths {
		return hook.LifecycleResult{Allowed: true}, nil
	}

	if c.ConfigErr == nil {
		if cached, ok := LookupCachedPolicyLease(c, workDir, taskFlag, partFlag, runFlag); ok {
			return remotePreToolCheckWithLease(workDir, cached, ev), nil //nolint:contextcheck // EvaluatePreToolPolicy takes no context
		}
	}

	resolved := resolvePreToolBinding(ctx, c, workDir, taskFlag, partFlag, holderFlag, runFlag, ev, pre)
	defer resolved.close()
	c = resolved.client
	remote := c.ConfigErr == nil && c.IsRemote()
	bound, s, taintByRun, resolvedFromHint, stateErr, runErr := resolved.bound, resolved.state, resolved.taintByRun, resolved.resolvedFromHint, resolved.stateErr, resolved.runErr
	if stateErr != nil {
		if !errors.Is(stateErr, deskclient.ErrProjectIsolationMismatch) && isStrictlyReadOnlyPreToolEvent(ev, workDir) { //nolint:contextcheck // EvaluatePreToolPolicy takes no context
			return hook.LifecycleResult{Allowed: true}, nil
		}
		if taskFlag != "" || runFlag > 0 || IsBoundProjectWorktree(workDir) || resolved.failClosed {
			return hook.LifecycleResult{
				Allowed: false,
				Reason:  fmt.Sprintf("fail-closed: не удалось проверить политику и taint активного запуска: %v", stateErr),
			}, nil
		}
		if res, denied := evalUnboundShellPolicy(ev, workDir); denied { //nolint:contextcheck // EvaluatePreToolPolicy takes no context
			return res, nil
		}
		return hook.LifecycleResult{Allowed: true}, nil
	}
	if runErr != nil {
		if taskFlag != "" || runFlag > 0 {
			return hook.LifecycleResult{Allowed: false, Reason: runErr.Error()}, nil
		}
		if res, denied := evalUnboundShellPolicy(ev, workDir); denied { //nolint:contextcheck // EvaluatePreToolPolicy takes no context
			return res, nil
		}
		unboundDir := workDir
		if resolved.unboundDir != "" {
			unboundDir = resolved.unboundDir
		}
		if res, denied := checkUnboundMainBranch(ctx, unboundDir, ev); denied {
			return res, nil
		}
		return hook.LifecycleResult{Allowed: true}, nil
	}

	phase, allowedPaths := ResolveRunPhaseAndPaths(s, bound)
	taintState, hasTaintInfo := taintByRun[bound.RunID]
	if !hasTaintInfo {
		taintState = security.TaintState{Corrupted: true}
	} else if !remote {
		StoreLocalPolicyLease(ctx, c, workDir, bound, s, taintState)
	}

	if hasCmd {
		polDir, boundRoot := resolveBoundShellDirs(workDir, bound.Root)
		dec := hook.EvaluatePreToolPolicy(hook.PolicyInput{ //nolint:contextcheck // EvaluatePreToolPolicy takes no context
			Phase:        phase,
			Command:      ev.Command,
			WorkDir:      polDir,
			BoundRoot:    boundRoot,
			AllowedPaths: allowedPaths,
			HoldActive:   bound.HoldActive,
		})
		if !dec.Allowed {
			return hook.LifecycleResult{Allowed: false, Reason: dec.Reason}, nil
		}
		if taintState.IsActiveTaint() && !workflow.IsShellCommandReadOnlyForTaint(ev.Command, polDir) { //nolint:contextcheck // EvaluatePreToolPolicy takes no context
			tDec := security.Evaluate(taintState, security.ActionWrite)
			return hook.LifecycleResult{Allowed: false, Reason: tDec.Reason}, nil
		}
	}

	if !hasPaths || workflow.IsReadOnlyToolName(ev.ToolName) {
		return hook.LifecycleResult{Allowed: true}, nil
	}
	if bound.HoldActive {
		return hook.LifecycleResult{
			Allowed: false,
			Reason:  "активен hold запуска (hold_active=true): запись файлов запрещена fail-closed до снятия удержания оператором",
		}, nil
	}

	if remote {
		if cached, ok := LookupCachedPolicyLease(c, workDir, taskFlag, partFlag, runFlag); ok {
			return remotePreToolCheckWithLease(workDir, cached, ev), nil //nolint:contextcheck // EvaluatePreToolPolicy takes no context
		}
		relPaths := workflow.NormalizeRelativeWritePaths(workDir, bound.Root, ev.FilePaths)
		if err := gitcheck.CheckWritePaths(bound.Root, allowedPaths, relPaths); err != nil {
			return hook.LifecycleResult{
				Allowed: false,
				Reason:  enrichHookWriteDenialReason(bound.Part+": "+err.Error(), bound.Root, workDir, relPaths),
			}, nil
		}
		return postCheckWriteHook(ctx, c, bound, workDir, relPaths, true)
	}

	checkPaths := ev.FilePaths
	if resolvedFromHint || (workDir != "" && bound.Root != "" && filepath.Clean(workDir) != filepath.Clean(bound.Root)) {
		checkPaths = workflow.PrepareCheckWritePathsForBoundRoot(workDir, bound.Root, ev.FilePaths)
	}
	return postCheckWriteHook(ctx, c, bound, workDir, checkPaths, false)
}

func postCheckWriteHook(ctx context.Context, c deskclient.Client, bound *RunBinding, workDir string, checkPaths []string, remote bool) (hook.LifecycleResult, error) {
	payload := deskclient.Object{
		"rev":    bound.Rev,
		"task":   bound.TaskID,
		"plan":   bound.Plan,
		"part":   bound.Part,
		"run":    bound.RunID,
		"repo":   bound.Repo,
		"root":   bound.Root,
		"branch": bound.Branch,
		"sha":    bound.HeadSHA,
		"paths":  checkPaths,
	}
	if bound.Holder != "" {
		payload["holder"] = bound.Holder
	}
	if remote {
		payload["remote_client"] = true
	}
	raw, err := json.Marshal(payload)
	if err != nil || len(raw) > 128<<10 {
		return hook.LifecycleResult{Allowed: false, Reason: "запрос check-write превышает 128 КиБ"}, nil
	}

	var reply struct {
		Allowed   bool                `json:"allowed"`
		Rev       int64               `json:"rev"`
		Run       int64               `json:"run"`
		Part      string              `json:"part"`
		PathHints []openspec.PathHint `json:"path_hints,omitempty"`
	}
	if err := c.RequestForPart(ctx, "POST", "/api/check-write", raw, &reply, bound.Part); err != nil {
		return hook.LifecycleResult{
			Allowed: false,
			Reason:  enrichHookWriteDenialReason(err.Error(), bound.Root, workDir, checkPaths),
		}, nil
	}
	if !reply.Allowed {
		reason := fmt.Sprintf("запись для %s отклонена vrn-desk", bound.Part)
		return hook.LifecycleResult{
			Allowed: false,
			Reason:  enrichHookWriteDenialReason(reason, bound.Root, workDir, checkPaths),
		}, nil
	}
	return hook.LifecycleResult{Allowed: true}, nil
}

func resolveBoundShellDirs(workDir, boundRoot string) (string, string) {
	cmdWorkDir := workDir
	if cmdWorkDir == "" {
		cmdWorkDir = boundRoot
	}
	if boundRoot == "" {
		boundRoot = cmdWorkDir
	}
	if cmdWorkDir != "" && boundRoot != "" && cmdWorkDir != boundRoot {
		cmdWorkDir = workflow.NormalizeHookHintPath(cmdWorkDir)
		boundRoot = workflow.NormalizeHookHintPath(boundRoot)
	}
	return cmdWorkDir, boundRoot
}

func ReportCheckOutcome(ctx context.Context, c deskclient.Client, workDir, taskFlag, partFlag, holderFlag string, runFlag int64, required bool, report hook.StopGateReport) error {
	_, err := reportCheckOutcomeWithBinding(ctx, c, workDir, taskFlag, partFlag, holderFlag, runFlag, required, report, nil)
	return err
}

func reportCheckOutcomeWithBinding(ctx context.Context, c deskclient.Client, workDir, taskFlag, partFlag, holderFlag string, runFlag int64, required bool, report hook.StopGateReport, initialBinding *RunBinding) (*RunBinding, error) {
	bound := initialBinding
	if bound == nil {
		var stateErr, runErr error
		bound, _, _, stateErr, runErr = ResolveRunWithTaint(ctx, c, workDir, taskFlag, partFlag, holderFlag, runFlag)
		if stateErr != nil {
			if required || IsBoundProjectWorktree(workDir) {
				return nil, fmt.Errorf("fail-closed: vrn-desk недоступен при проверке Stop-gate в привязанном worktree: %w", stateErr)
			}
			return nil, nil
		}
		if runErr != nil {
			if required {
				return nil, runErr
			}
			return nil, nil
		}
	}

	type wireCheck struct {
		CheckKey      string `json:"check_key"`
		Passed        bool   `json:"passed"`
		ExitCode      int    `json:"exit_code"`
		DurationMS    int64  `json:"duration_ms"`
		EvidenceRef   string `json:"evidence_ref"`
		OutputExcerpt string `json:"output_excerpt,omitempty"`
	}
	checks := make([]wireCheck, 0, len(report.Checks))
	for _, item := range report.Checks {
		checks = append(checks, wireCheck{
			CheckKey:      item.ID,
			Passed:        item.Passed,
			ExitCode:      item.ExitCode,
			DurationMS:    item.DurationMS,
			EvidenceRef:   item.EvidenceRef,
			OutputExcerpt: item.OutputExcerpt,
		})
	}

	treeDir := workDir
	if treeDir == "" {
		treeDir = bound.Root
	}
	var treeSHA string
	if treeDir != "" {
		if sha, err := gitcheck.WorktreeTreeSHA(ctx, treeDir); err == nil {
			treeSHA = sha
		}
	}

	payload := deskclient.Object{
		"rev":    bound.Rev,
		"task":   bound.TaskID,
		"plan":   bound.Plan,
		"part":   bound.Part,
		"run":    bound.RunID,
		"repo":   bound.Repo,
		"root":   bound.Root,
		"branch": bound.Branch,
		"sha":    bound.HeadSHA,
		"source": "stop_gate",
		"checks": checks,
	}
	if treeSHA != "" {
		payload["tree_sha"] = treeSHA
	}
	if bound.Holder != "" {
		payload["holder"] = bound.Holder
	}
	if c.IsRemote() {
		payload["remote_client"] = true
	}

	raw, err := json.Marshal(payload)
	if err != nil || len(raw) > 128<<10 {
		return nil, errors.New("результат Stop-gate превышает 128 КиБ")
	}

	var reply struct {
		Recorded int    `json:"recorded"`
		Passed   bool   `json:"passed"`
		Rev      int64  `json:"rev"`
		Run      int64  `json:"run"`
		Part     string `json:"part"`
	}
	if err := c.RequestForPart(ctx, "POST", "/api/check-outcome", raw, &reply, bound.Part); err != nil {
		return nil, err
	}
	if reply.Recorded != len(checks) || reply.Run != bound.RunID || reply.Part != bound.Part {
		return nil, errors.New("vrn-desk не подтвердил запись результатов Stop-gate")
	}
	return bound, nil
}

func enrichHookWriteDenialReason(reason, boundRoot, workDir string, paths []string) string {
	dir := strings.TrimSpace(boundRoot)
	if dir == "" {
		dir = strings.TrimSpace(workDir)
	}
	out := strings.TrimSpace(reason)
	if !strings.Contains(out, "path_hints:") {
		if hints := openspec.ResolvePathHintsFromDir(dir, paths); len(hints) > 0 {
			if out != "" && !strings.HasSuffix(out, ".") {
				out += "."
			}
			out += " " + openspec.FormatPathHintsSummary(hints)
		}
	}
	if !strings.Contains(out, "vrn agent discover") {
		if out != "" && !strings.HasSuffix(out, ".") {
			out += "."
		}
		out += " Для находки вне write-scope используйте vrn agent discover."
	}
	return out
}

// ReportHookBlockTelemetry sends a best-effort hook_block event to POST /api/telemetry/event
// with a short timeout (<= 500ms) and fail-open error handling so PreToolUse never stalls or fails.
func ReportHookBlockTelemetry(
	ctx context.Context,
	c deskclient.Client,
	harness hook.Harness,
	binding *RunBinding,
	taskFlag, partFlag string,
	runFlag int64,
	workDir string,
	ev hook.HookEvent,
	res hook.LifecycleResult,
) {
	if c.EffectiveBaseURL() == "" || c.HTTP == nil || c.ConfigErr != nil {
		return
	}
	payload := deskclient.Object{
		"kind":           "hook_block",
		"code":           hook.ClassifyDenyCode(res.Reason),
		"target":         hookBlockTelemetryTarget(ev, workDir),
		"runner_profile": string(harness),
	}
	taskKey := strings.TrimSpace(taskFlag)
	partKey := strings.TrimSpace(partFlag)
	runID := runFlag
	if binding != nil {
		if binding.TaskKey != "" {
			taskKey = binding.TaskKey
		} else if taskKey == "" && binding.TaskID != "" {
			taskKey = binding.TaskID
		}
		if binding.Part != "" {
			partKey = binding.Part
		}
		if binding.RunID > 0 {
			runID = binding.RunID
		}
		if binding.Repo != "" {
			payload["project_key"] = binding.Repo
		}
	}
	if taskKey != "" {
		payload["task_key"] = taskKey
	}
	if partKey != "" {
		payload["part_key"] = partKey
	}
	if runID > 0 {
		payload["run_id"] = runID
	}
	if dispatchID, ok := parsePositiveDispatchID(os.Getenv("VRN_DISPATCH_ID")); ok {
		payload["dispatch_id"] = dispatchID
	}
	postTelemetryBestEffort(ctx, c, "/api/telemetry/event", payload)
}

// ReportManualStopTelemetry sends the session ledger snapshot to POST /api/telemetry/event on Stop
// for interactive/manual runs (when VRN_DISPATCH_ID is unset), strictly best-effort and fail-open.
func ReportManualStopTelemetry(
	ctx context.Context,
	c deskclient.Client,
	harness hook.Harness,
	binding *RunBinding,
	taskFlag, partFlag string,
	runFlag int64,
	tracker *hook.TrajectoryTracker,
) {
	if c.EffectiveBaseURL() == "" || c.HTTP == nil || c.ConfigErr != nil || tracker == nil {
		return
	}
	if strings.TrimSpace(os.Getenv("VRN_DISPATCH_ID")) != "" {
		return
	}
	taskKey := strings.TrimSpace(taskFlag)
	partKey := strings.TrimSpace(partFlag)
	runID := runFlag
	var projectKey string
	if binding != nil {
		if binding.TaskKey != "" {
			taskKey = binding.TaskKey
		} else if taskKey == "" && binding.TaskID != "" {
			taskKey = binding.TaskID
		}
		if binding.Part != "" {
			partKey = binding.Part
		}
		if binding.RunID > 0 {
			runID = binding.RunID
		}
		projectKey = binding.Repo
	}
	if runID <= 0 && taskKey == "" {
		return
	}
	snap := tracker.Snapshot()
	meta := compactManualLedgerMeta(snap)
	payload := deskclient.Object{
		"kind":           "manual_session_ledger",
		"code":           snap.Coverage,
		"target":         "stop",
		"runner_profile": string(harness),
		"meta":           meta,
	}
	if projectKey != "" {
		payload["project_key"] = projectKey
	}
	if taskKey != "" {
		payload["task_key"] = taskKey
	}
	if partKey != "" {
		payload["part_key"] = partKey
	}
	if runID > 0 {
		payload["run_id"] = runID
	}
	postTelemetryBestEffort(ctx, c, "/api/telemetry/event", payload)
}

func compactManualLedgerMeta(snap hook.SessionLedgerSnapshot) deskclient.Object {
	meta := deskclient.Object{
		"actor_kind": "manual",
		"ledger":     snap,
	}
	if raw, err := json.Marshal(meta); err == nil && len(raw) <= hook.MaxSessionLedgerBytes {
		return meta
	}
	snap.DenyReasons = nil
	snap.Rot.Advice = ""
	return deskclient.Object{
		"actor_kind": "manual",
		"ledger":     snap,
	}
}

func postTelemetryBestEffort(ctx context.Context, c deskclient.Client, path string, payload any) {
	if c.ConfigErr != nil {
		return
	}
	raw, err := json.Marshal(payload)
	if err != nil || len(raw) == 0 {
		return
	}
	tCtx, cancel := context.WithTimeout(ctx, effectiveHookTelemetryTimeoutForClient(c))
	defer cancel()

	req, err := http.NewRequestWithContext(tCtx, http.MethodPost, c.EffectiveBaseURL()+path, bytes.NewReader(raw))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	c.ApplyHeaders(req)

	res, err := c.HTTP.Do(req)
	if err != nil {
		return
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 4096))
		_ = res.Body.Close()
	}()
}

func hookBlockTelemetryTarget(ev hook.HookEvent, workDir string) string {
	for _, raw := range ev.FilePaths {
		p := strings.TrimSpace(raw)
		if p == "" {
			continue
		}
		if workDir != "" && filepath.IsAbs(p) {
			if rel, err := filepath.Rel(workDir, p); err == nil && rel != "." && !strings.HasPrefix(rel, "..") {
				p = rel
			}
		}
		p = filepath.ToSlash(filepath.Clean(p))
		p = strings.TrimPrefix(p, "./")
		if p != "" && p != "." {
			return clampTelemetryTarget(p)
		}
	}
	if name := strings.TrimSpace(ev.ToolName); name != "" {
		return clampTelemetryTarget(name)
	}
	if fields := strings.Fields(strings.TrimSpace(ev.Command)); len(fields) > 0 {
		return clampTelemetryTarget(filepath.Base(fields[0]))
	}
	return "unknown"
}

func clampTelemetryTarget(s string) string {
	if len(s) <= 256 {
		return s
	}
	return s[:256]
}

func parsePositiveDispatchID(raw string) (int64, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0, false
	}
	id, err := strconv.ParseInt(trimmed, 10, 64)
	return id, err == nil && id > 0
}
