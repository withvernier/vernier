package coord

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/riskpath"
	"vernier/internal/gitcheck"
	"vernier/internal/schedule"
)

const (
	RouteProfileFast   = "agy-fast"
	RouteProfileMedium = "agy-medium"
	RouteProfileHigh   = "agy-high"
)

// Supervisor executes and monitors approved dispatches (implemented in VRN-347).
type Supervisor interface {
	StartDispatch(ctx context.Context, d coordinator.Dispatch, profile coordinator.RunnerProfile) error
	StopDispatch(ctx context.Context, dispatchID int64) error
	ReadLogTail(dispatchID int64, maxLines int) (string, error)
}

type preLaunchTelemetryRecorder interface {
	RecordPreLaunchFailure(ctx context.Context, d coordinator.Dispatch, profile coordinator.RunnerProfile, errMsg string)
}

// DispatchRuntime supplies runner lookup, retry cap, auto-resume policy and error reporting to Dispatcher.
type DispatchRuntime interface {
	LookPath(binary string) (string, error)
	RetryCap() int
	TryResume(context.Context, *dbgen.Queries, schedule.Part, dbgen.CoordinatorSetting, coordinator.RunnersConfig, func(string) (string, error), Supervisor, int64, *int32) (bool, int32, error)
	ReportErr(op string, err error, ignored ...error)
}

// Dispatcher schedules compatible parts using one runner configuration snapshot.
type Dispatcher struct {
	Runners            coordinator.RunnersConfig
	Supervisor         Supervisor
	Runtime            DispatchRuntime
	RoutingPolicy      string
	OnPreLaunchFailure func(ctx context.Context, row dbgen.CoordinatorDispatch, profile coordinator.RunnerProfile, errMsg string)
}

func (c Dispatcher) lookPathFn() func(string) (string, error) {
	if c.Runtime == nil {
		return nil
	}
	return c.Runtime.LookPath
}

func (c Dispatcher) reportErr(op string, err error, ignored ...error) {
	if c.Runtime != nil {
		c.Runtime.ReportErr(op, err, ignored...)
	}
}

func (c Dispatcher) projectKey() string {
	if p, ok := c.Runtime.(interface{ ProjectKey() string }); ok && p != nil {
		return strings.TrimSpace(p.ProjectKey())
	}
	return ""
}

func (c Dispatcher) SyncCompatible(
	ctx context.Context, q *dbgen.Queries, settings dbgen.CoordinatorSetting,
	compatible []schedule.Part, taskByKey map[string]schedule.Task, triggerKind string, rev int64,
) (bool, error) {
	if settings.Mode == coordinator.ModePaused {
		return false, nil
	}
	runnersCfg, lookPath, sup := c.Runners, c.lookPathFn(), c.Supervisor
	project := c.projectKey()
	changed, err := supersedeStalePlanDispatches(ctx, q, sup, compatible, project, taskByKey)
	if err != nil {
		return changed, err
	}

	defaultID, defaultProfile, hasDefault := coordinator.ResolveProfile(runnersCfg, settings.DefaultProfile, lookPath)
	runningCount, err := c.countRunningWithManual(ctx, q)
	if err != nil {
		return changed, err
	}
	recommendations := c.dispatchRecommendations(ctx, project, defaultID)
	waveUsed := settings.WaveUsed
	for _, part := range compatible {
		if ctx.Err() != nil {
			break
		}
		partRepo := strings.TrimSpace(part.Repo)
		if partRepo == "" || (project != "" && partRepo != project) {
			continue
		}
		blocked, failedCount, err := c.partBlockAndFailures(ctx, q, part)
		if err != nil {
			return changed, err
		}
		task := taskByKey[part.Task]
		if blocked || c.stackDispatchBlocked(ctx, sup, part, task, taskByKey) {
			continue
		}
		if !coordinator.IsPlanDispatch(part.Part) && settings.Mode == coordinator.ModeArmed &&
			runningCount < settings.MaxParallel && !waveBudgetExhausted(waveUsed, settings.WaveBudget) {
			settings.WaveUsed = waveUsed
			resumed, newWave, resumeErr := c.Runtime.TryResume(ctx, q, part, settings, runnersCfg, lookPath, sup, rev, &runningCount)
			if resumeErr != nil {
				return changed, resumeErr
			}
			if resumed {
				waveUsed, changed = newWave, true
				continue
			}
		}
		profileID, profile, hasProfile := c.selectDispatchProfile(
			settings, runnersCfg, lookPath, defaultID, defaultProfile, hasDefault, recommendations, part, task, failedCount,
		)
		params := c.buildPendingDispatchParams(task, part, profileID, triggerKind, rev)
		if part.StackBase != nil && len(part.StackBase.ExtraParents) > 0 {
			if err := pinPendingStack(ctx, sup, part, &params); err != nil {
				c.reportErr("coordinator.prepare_stack", err)
				continue
			}
		}
		row, err := q.CoordinatorUpsertPendingDispatch(ctx, params)
		if err != nil {
			return changed, err
		}
		changed = true
		if settings.Mode != coordinator.ModeArmed || row.Status != coordinator.DispatchPendingConfirm {
			continue
		}
		if runningCount >= settings.MaxParallel || waveBudgetExhausted(waveUsed, settings.WaveBudget) {
			continue
		}
		if ctx.Err() != nil {
			break
		}
		approved, err := q.CoordinatorApproveDispatch(ctx, dbgen.CoordinatorApproveDispatchParams{
			ID: row.ID, ProfileID: profileID, Holder: Holder(profileID, part.Task, part.Part),
		})
		if err != nil {
			return changed, err
		}
		upd, err := q.CoordinatorIncrementWaveUsed(ctx)
		if err != nil {
			c.finishPreLaunchFailure(ctx, q, sup, approved, profile, err)
			return changed, err
		}
		waveUsed = upd.WaveUsed
		runningCount++
		if !c.launchOrDefer(ctx, q, sup, approved, profile, hasProfile) {
			runningCount--
		}
	}
	return changed, nil
}

func (c Dispatcher) buildPendingDispatchParams(t schedule.Task, part schedule.Part, profileID, triggerKind string, rev int64) dbgen.CoordinatorUpsertPendingDispatchParams {
	var taskID *string
	if deskkit.IsUUID(t.ID) {
		idCopy := t.ID
		taskID = &idCopy
	}
	baseRef, sbPart, sbBranch, sbSHA := t.Branch, "", "", ""
	if part.StackBase != nil {
		sbPart, sbBranch, sbSHA = part.StackBase.Part, part.StackBase.Branch, part.StackBase.SHA
		switch {
		case isCommitSHA(sbSHA):
			baseRef = sbSHA
		case sbBranch != "":
			baseRef = sbBranch
		case sbSHA != "":
			baseRef = sbSHA
		}
	}
	var pathsJSON []byte
	if len(part.Paths) == 0 {
		pathsJSON = []byte("[]")
	} else {
		var err error
		pathsJSON, err = json.Marshal(part.Paths)
		c.reportErr("coordinator.marshal_dispatch_paths", err)
		if len(pathsJSON) == 0 {
			pathsJSON = []byte("[]")
		}
	}
	return dbgen.CoordinatorUpsertPendingDispatchParams{
		TaskID: taskID, TaskKey: part.Task, TaskTitle: part.Title, PartKey: part.Part,
		PlanVersion: part.Plan, Repo: part.Repo, Priority: int32(part.PriorityTier()),
		ProfileID: profileID, BaseRef: baseRef, StackBasePart: sbPart, StackBaseBranch: sbBranch,
		StackBaseSha: sbSHA, TriggerEvent: triggerKind, TriggerRev: rev, Paths: pathsJSON,
	}
}

func (c Dispatcher) StartViaSupervisor(ctx context.Context, q *dbgen.Queries, sup Supervisor, row dbgen.CoordinatorDispatch, profile coordinator.RunnerProfile, hasProfile bool) bool {
	var launchErr error
	switch {
	case sup == nil:
		launchErr = errors.New("супервизор координатора не подключён")
	case !hasProfile:
		launchErr = errors.New("не найден доступный профиль CLI-агента")
	default:
		launchCtx, cancel := newDispatchLaunchContext(ctx)
		launchErr = sup.StartDispatch(launchCtx, MapDispatchRow(row, c.reportErr), profile)
		cancel()
	}
	if launchErr != nil {
		c.finishPreLaunchFailure(ctx, q, sup, row, profile, launchErr)
		return false
	}
	return true
}

func newDispatchLaunchContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), 45*time.Second)
}

func (c Dispatcher) finishPreLaunchFailure(
	ctx context.Context, q *dbgen.Queries, sup Supervisor,
	row dbgen.CoordinatorDispatch, profile coordinator.RunnerProfile, cause error,
) {
	errMsg := cause.Error()
	finishCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	_, err := q.CoordinatorFinishDispatch(finishCtx, dbgen.CoordinatorFinishDispatchParams{ID: row.ID, Status: preLaunchStatus(cause), ErrorMessage: errMsg})
	c.reportErr(fmt.Sprintf("coordinator.finish_dispatch(id=%d)", row.ID), err)
	c.recordPreLaunchFailure(finishCtx, q, sup, row, profile, errMsg)
}

func (c Dispatcher) recordPreLaunchFailure(
	ctx context.Context, q *dbgen.Queries, sup Supervisor,
	row dbgen.CoordinatorDispatch, profile coordinator.RunnerProfile, errMsg string,
) {
	if c.OnPreLaunchFailure != nil {
		c.OnPreLaunchFailure(ctx, row, profile, errMsg)
		return
	}
	if rec, ok := sup.(preLaunchTelemetryRecorder); ok && rec != nil {
		rec.RecordPreLaunchFailure(ctx, MapDispatchRow(row, c.reportErr), profile, errMsg)
		return
	}
	if q == nil || row.ID <= 0 {
		return
	}
	model := strings.TrimSpace(row.ProfileID)
	if model == "" {
		model = strings.TrimSpace(profile.Binary)
	}
	_, _ = q.ZoneInsertTelemetry(ctx, dbgen.ZoneInsertTelemetryParams{
		RunID:           max(row.WorkRunID, 0),
		TaskID:          strings.TrimSpace(row.TaskKey),
		Part:            strings.TrimSpace(row.PartKey),
		Model:           model,
		DispatchID:      row.ID,
		RunnerProfile:   strings.TrimSpace(row.ProfileID),
		Status:          coordinator.DispatchFailed,
		ActorKind:       "worker",
		TelemetryStatus: "pre_launch_failed",
		Ledger:          json.RawMessage(`{}`),
	})
}

func Holder(profileID, taskKey, partKey string) string {
	prefix := strings.TrimSpace(profileID)
	if prefix == "" {
		prefix = "coord"
	}
	return strings.ToLower(fmt.Sprintf("%s-%s-%s", prefix, taskKey, partKey))
}

func MapDispatchRow(r dbgen.CoordinatorDispatch, report func(string, error, ...error)) coordinator.Dispatch {
	var paths []string
	if len(r.Paths) > 0 {
		report(fmt.Sprintf("coordinator.unmarshal_dispatch_paths(id=%d)", r.ID), json.Unmarshal(r.Paths, &paths))
	}
	if paths == nil {
		paths = []string{}
	}
	var taskID string
	if r.TaskID != nil {
		taskID = *r.TaskID
	}
	var exitCode *int
	if r.ExitCode != nil {
		v := int(*r.ExitCode)
		exitCode = &v
	}
	return coordinator.Dispatch{
		ID: r.ID, TaskID: taskID, TaskKey: r.TaskKey, TaskTitle: r.TaskTitle, PartKey: r.PartKey,
		PlanVersion: r.PlanVersion, Repo: r.Repo, Priority: int(r.Priority), ProfileID: r.ProfileID,
		Holder: r.Holder, Status: r.Status, BaseRef: r.BaseRef, StackBasePart: r.StackBasePart,
		StackBaseBranch: r.StackBaseBranch, StackBaseSHA: r.StackBaseSha, WorkRunID: r.WorkRunID,
		Branch: r.Branch, WorktreePath: r.WorktreePath, PID: int(r.Pid), ExitCode: exitCode,
		LogPath: r.LogPath, ErrorMessage: r.ErrorMessage, ProviderSessionID: r.ProviderSessionID,
		InterruptedByRestart: r.InterruptedByRestart, TriggerEvent: r.TriggerEvent,
		TriggerRev: r.TriggerRev, Paths: paths, CreatedAt: r.CreatedAt, StartedAt: r.StartedAt,
		LastActivityAt: r.LastActivityAt, EndedAt: r.EndedAt, UpdatedAt: r.UpdatedAt,
	}
}

func waveBudgetExhausted(waveUsed, waveBudget int32) bool {
	return waveBudget > 0 && waveUsed >= waveBudget
}

func (c Dispatcher) PartBlockedForPlan(ctx context.Context, q *dbgen.Queries, part schedule.Part) (bool, error) {
	blocked, _, err := c.partBlockAndFailures(ctx, q, part)
	return blocked, err
}

func (c Dispatcher) partBlockAndFailures(ctx context.Context, q *dbgen.Queries, part schedule.Part) (bool, int64, error) {
	skipped, err := q.CoordinatorHasSkippedForPlan(ctx, dbgen.CoordinatorHasSkippedForPlanParams{
		TaskKey: part.Task, PartKey: part.Part, PlanVersion: part.Plan,
	})
	if err != nil || skipped {
		return skipped, 0, err
	}
	failed, err := q.CoordinatorCountFailedForPlan(ctx, dbgen.CoordinatorCountFailedForPlanParams{
		TaskKey: part.Task, PartKey: part.Part, PlanVersion: part.Plan,
	})
	if err != nil {
		return false, 0, err
	}
	return int(failed) >= c.Runtime.RetryCap(), failed, nil
}

func (c Dispatcher) configuredRoutingPolicy() string {
	if raw := strings.TrimSpace(c.RoutingPolicy); raw != "" {
		if norm, ok := coordinator.NormalizeRoutingPolicy(raw); ok {
			return norm
		}
	}
	if rp, ok := c.Runtime.(interface{ RoutingPolicy() string }); ok && rp != nil {
		if raw := strings.TrimSpace(rp.RoutingPolicy()); raw != "" {
			if norm, ok := coordinator.NormalizeRoutingPolicy(raw); ok {
				return norm
			}
		}
	}
	return ""
}

func (c Dispatcher) effectiveRoutingPolicy(settings dbgen.CoordinatorSetting, runnersCfg coordinator.RunnersConfig, defaultID string) string {
	if policy := c.configuredRoutingPolicy(); policy != "" {
		return policy
	}
	if settings.Mode == coordinator.ModeSuggest {
		return coordinator.RoutingPolicyAuto
	}
	if strings.TrimSpace(settings.DefaultProfile) == "" && strings.TrimSpace(runnersCfg.DefaultProfile) == "" {
		return coordinator.RoutingPolicyAuto
	}
	if isAgyProfileID(defaultID) {
		return coordinator.RoutingPolicyAuto
	}
	return coordinator.RoutingPolicyFixed
}

func (c Dispatcher) selectDispatchProfile(
	settings dbgen.CoordinatorSetting, runnersCfg coordinator.RunnersConfig, lookPath func(string) (string, error),
	defaultID string, defaultProfile coordinator.RunnerProfile, hasDefault bool,
	recommendations map[ReliabilityWorkload]dispatchRecommendation,
	part schedule.Part, task schedule.Task, failedCount int64,
) (string, coordinator.RunnerProfile, bool) {
	if coordinator.IsPlanDispatch(part.Part) {
		return defaultID, defaultProfile, hasDefault
	}
	if c.effectiveRoutingPolicy(settings, runnersCfg, defaultID) != coordinator.RoutingPolicyAuto {
		return defaultID, defaultProfile, hasDefault
	}
	if isHighComplexityRoute(part, task, failedCount) {
		if id, prof, ok := resolveAvailableProfile(runnersCfg, RouteProfileHigh, lookPath); ok {
			return id, prof, true
		}
	}
	workload := ClassifyReliabilityWorkload(part.Paths, part.Title, nil)
	if len(recommendations) > 0 {
		if rec, ok := recommendations[dispatchReliabilityWorkload(workload)]; ok {
			return rec.id, rec.profile, true
		}
	}
	tier := selectSmartRouteTier(part, task, workload, failedCount)
	if tier == RouteProfileFast && !fastRouteEnabled(os.LookupEnv) {
		tier = RouteProfileMedium
	}
	if id, prof, ok := resolveAvailableProfile(runnersCfg, tier, lookPath); ok {
		return id, prof, true
	}
	return SelectFastDispatchProfile(runnersCfg, defaultID, defaultProfile, hasDefault, part, lookPath, os.LookupEnv)
}

func selectSmartRouteTier(part schedule.Part, task schedule.Task, workload ReliabilityWorkload, failedCount int64) string {
	if isHighComplexityRoute(part, task, failedCount) {
		return RouteProfileHigh
	}
	if isSmallOrDocsRoute(part, workload) {
		return RouteProfileFast
	}
	return RouteProfileMedium
}

func isHighComplexityRoute(part schedule.Part, task schedule.Task, failedCount int64) bool {
	if failedCount > 0 {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(part.State)) {
	case "returned", "resubmit":
		return true
	}
	if strings.EqualFold(strings.TrimSpace(task.Kind), "critical") {
		return true
	}
	for _, p := range riskpath.Normalize(part.Paths) {
		if isA2OrA3Path(p) {
			return true
		}
	}
	return false
}

func isA2OrA3Path(p string) bool {
	if riskpath.Protected(p) {
		return true
	}
	lower := strings.ToLower(strings.TrimSpace(p))
	if lower == "openspec" || strings.HasPrefix(lower, "openspec/") {
		return !strings.HasPrefix(lower, "openspec/changes/")
	}
	return false
}

func isSmallOrDocsRoute(part schedule.Part, workload ReliabilityWorkload) bool {
	paths := riskpath.Normalize(part.Paths)
	if len(paths) == 0 {
		return workload.TaskKind == "docs"
	}
	allDocs := true
	allLowRisk := true
	for _, p := range paths {
		if isA2OrA3Path(p) {
			return false
		}
		if !isDocPath(p) {
			allDocs = false
		}
		if !riskpath.LowRisk(p) {
			allLowRisk = false
		}
	}
	if allDocs || workload.TaskKind == "docs" || workload.Subsystem == "docs" {
		return true
	}
	if allLowRisk && len(paths) <= 2 {
		return true
	}
	return IsSmallLowRiskDispatchPart(part)
}

func isDocPath(p string) bool {
	lower := strings.ToLower(strings.TrimSpace(p))
	return lower == "docs" || strings.HasPrefix(lower, "docs/") ||
		lower == "docs-site" || strings.HasPrefix(lower, "docs-site/") ||
		strings.HasPrefix(lower, "openspec/changes/") ||
		strings.HasSuffix(lower, ".md") || strings.HasSuffix(lower, ".mdx")
}

func isAgyProfileID(id string) bool {
	lower := strings.ToLower(strings.TrimSpace(id))
	return lower == "agy" || strings.HasPrefix(lower, "agy-")
}

func resolveAvailableProfile(runnersCfg coordinator.RunnersConfig, candidate string, lookPath func(string) (string, error)) (string, coordinator.RunnerProfile, bool) {
	if lookPath == nil {
		lookPath = exec.LookPath
	}
	id, prof, ok := coordinator.ResolveProfile(runnersCfg, candidate, lookPath)
	if !ok {
		return "", coordinator.RunnerProfile{}, false
	}
	if _, err := lookPath(prof.Binary); err != nil {
		return "", coordinator.RunnerProfile{}, false
	}
	return id, prof, true
}

func (c Dispatcher) PartRetryCapReached(ctx context.Context, q *dbgen.Queries, taskKey, partKey string, planVersion int64) (bool, error) {
	failed, err := q.CoordinatorCountFailedForPlan(ctx, dbgen.CoordinatorCountFailedForPlanParams{
		TaskKey: taskKey, PartKey: partKey, PlanVersion: planVersion,
	})
	return int(failed) >= c.Runtime.RetryCap(), err
}

func isCommitSHA(raw string) bool {
	s := strings.TrimSpace(raw)
	if len(s) != 40 && len(s) != 64 {
		return false
	}
	for i := range len(s) {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

func UnsubmittedPartState(state string) bool {
	switch strings.TrimSpace(state) {
	case "missing", "returned", "stale", "resubmit":
		return true
	default:
		return false
	}
}

// Pin the join before persisting a pending row, including manual approval
// and crash recovery. A single SHA makes the whole parent set immutable.
func pinPendingStack(ctx context.Context, sup Supervisor, p schedule.Part, params *dbgen.CoordinatorUpsertPendingDispatchParams) error {
	resolver, ok := sup.(interface {
		ResolveDispatchRepo(string) (gitcheck.Repository, error)
	})
	if !ok {
		return errors.New("не удалось определить репозиторий общей базы")
	}
	repo, err := resolver.ResolveDispatchRepo(p.Repo)
	if err != nil {
		return err
	}
	sha, err := MaterializeStack(ctx, repo, p.StackBase)
	if err != nil {
		return err
	}
	params.BaseRef, params.StackBaseSha, params.StackBaseBranch = sha, sha, ""
	return nil
}

// An exhausted host resource before launch is not a failed agent attempt.
// The existing launch breaker still limits attempts on an unhealthy host.
func preLaunchStatus(cause error) string {
	if errors.Is(cause, syscall.ENOSPC) || strings.Contains(strings.ToLower(cause.Error()), "no space left on device") {
		return coordinator.DispatchStopped
	}
	return coordinator.DispatchFailed
}

// PendingDispatchLaunch holds an approved queued dispatch awaiting launch outside Engine.refreshMu.
type PendingDispatchLaunch struct {
	Row        dbgen.CoordinatorDispatch
	Profile    coordinator.RunnerProfile
	HasProfile bool
}

type dispatchSyncStateKey struct{}
type dispatchSyncState struct {
	manualActiveCount int32
	deferLaunches     *[]PendingDispatchLaunch
}

// SyncCompatibleDeferred reserves dispatches under refreshMu and returns launches to start outside the lock.
func (c Dispatcher) SyncCompatibleDeferred(
	ctx context.Context, q *dbgen.Queries, settings dbgen.CoordinatorSetting,
	compatible []schedule.Part, taskByKey map[string]schedule.Task, triggerKind string, rev int64, manualActiveCount int32,
) (bool, []PendingDispatchLaunch, error) {
	var launches []PendingDispatchLaunch
	syncCtx := context.WithValue(ctx, dispatchSyncStateKey{}, &dispatchSyncState{manualActiveCount: max(manualActiveCount, 0), deferLaunches: &launches})
	changed, err := c.SyncCompatible(syncCtx, q, settings, compatible, taskByKey, triggerKind, rev)
	return changed, launches, err
}

func (c Dispatcher) countRunningWithManual(ctx context.Context, q *dbgen.Queries) (int32, error) {
	running, err := q.CoordinatorCountRunningDispatches(ctx)
	if err != nil {
		return 0, err
	}
	if state, ok := ctx.Value(dispatchSyncStateKey{}).(*dispatchSyncState); ok && state != nil && state.manualActiveCount > 0 {
		running += state.manualActiveCount
	}
	return running, nil
}

func (c Dispatcher) launchOrDefer(ctx context.Context, q *dbgen.Queries, sup Supervisor, row dbgen.CoordinatorDispatch, profile coordinator.RunnerProfile, hasProfile bool) bool {
	if state, ok := ctx.Value(dispatchSyncStateKey{}).(*dispatchSyncState); ok && state != nil && state.deferLaunches != nil {
		*state.deferLaunches = append(*state.deferLaunches, PendingDispatchLaunch{Row: row, Profile: profile, HasProfile: hasProfile})
		return true
	}
	return c.StartViaSupervisor(ctx, q, sup, row, profile, hasProfile)
}
