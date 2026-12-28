package desk

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"

	"vernier/internal/coordinator"
	"vernier/internal/desk/coord"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/pgops"
	"vernier/internal/desk/plugindesk"
	"vernier/internal/desk/runtime"
	"vernier/internal/plugins"
	"vernier/internal/security"
)

const (
	developerFleetScanLimit   = 40
	developerFailedShownLimit = 6
	developerRetryBatchLimit  = 5
	developerGitCommitLimit   = 5
	developerGitCmdTimeout    = 3 * time.Second
	developerDBPingTimeout    = 2 * time.Second
)

var (
	developerWorktreeStaleAfter                                     = 1 * time.Hour
	_                           plugindesk.TelegramDeveloperActions = appTelegramActions{}
)

type supervisorBreakerController interface {
	IsBreakerOpen() bool
	ResetBreaker()
}

// GetDeveloperFleet returns active, queued, and recent failed dispatches with slot and wave usage.
func (a appTelegramActions) GetDeveloperFleet(ctx context.Context) (plugindesk.TelegramDeveloperFleetReport, error) {
	if a.app == nil || a.app.db == nil {
		return plugindesk.TelegramDeveloperFleetReport{}, errors.New("desk недоступен")
	}
	q := dbgen.New(a.app.db)
	_ = q.CoordinatorEnsureSettings(ctx)
	settings, err := q.CoordinatorGetSettings(ctx)
	if err != nil {
		return plugindesk.TelegramDeveloperFleetReport{}, fmt.Errorf("чтение настроек координатора: %w", err)
	}
	rows, err := q.CoordinatorListDispatches(ctx, developerFleetScanLimit)
	if err != nil {
		return plugindesk.TelegramDeveloperFleetReport{}, fmt.Errorf("чтение запусков координатора: %w", err)
	}
	rep := plugindesk.TelegramDeveloperFleetReport{
		Mode: settings.Mode, MaxParallel: int(settings.MaxParallel),
		WaveBudget: int(settings.WaveBudget), WaveUsed: int(settings.WaveUsed),
		PausedByBreaker: settings.PausedByBreaker, PauseReason: strings.TrimSpace(settings.PauseReason),
	}
	if sup, ok := a.coordinatorBreaker(); ok && sup.IsBreakerOpen() {
		rep.PausedByBreaker = true
	}
	for _, r := range rows {
		item := mapDeveloperDispatch(r)
		switch strings.ToLower(strings.TrimSpace(r.Status)) {
		case coordinator.DispatchRunning, coordinator.DispatchStalled, "starting":
			rep.Active = append(rep.Active, item)
		case coordinator.DispatchPendingConfirm, coordinator.DispatchQueued, "approved":
			rep.Queued = append(rep.Queued, item)
		case coordinator.DispatchFailed, coordinator.DispatchStopped:
			if len(rep.RecentFailed) < developerFailedShownLimit {
				rep.RecentFailed = append(rep.RecentFailed, item)
			}
		}
	}
	rep.RunningCount, rep.QueuedCount = len(rep.Active), len(rep.Queued)
	return rep, nil
}

// GetDeveloperLogs reads and secret-redacts trailing log lines for a dispatch ID, task key, or latest dispatch.
func (a appTelegramActions) GetDeveloperLogs(ctx context.Context, target string, tailLines int) (plugindesk.TelegramDeveloperLogsReport, error) {
	if a.app == nil || a.app.db == nil {
		return plugindesk.TelegramDeveloperLogsReport{}, errors.New("desk недоступен")
	}
	if tailLines <= 0 {
		tailLines = 40
	}
	q := dbgen.New(a.app.db)
	row, err := a.resolveLogDispatch(ctx, q, strings.TrimSpace(target))
	if err != nil {
		return plugindesk.TelegramDeveloperLogsReport{}, err
	}
	var lines string
	if eng := a.app.coordination().CoordinatorEngine(); eng != nil {
		if sup := eng.ResolveSupervisor(); sup != nil {
			if out, lErr := sup.ReadLogTail(row.ID, tailLines); lErr == nil {
				lines = out
			}
		}
	}
	if strings.TrimSpace(lines) == "" && strings.TrimSpace(row.LogPath) != "" {
		if out, fErr := coord.ReadTailFromFile(row.LogPath, tailLines); fErr == nil {
			lines = out
		}
	}
	return plugindesk.TelegramDeveloperLogsReport{
		DispatchID: row.ID, TaskKey: strings.TrimSpace(row.TaskKey), PartKey: strings.TrimSpace(row.PartKey),
		Status: strings.TrimSpace(row.Status), LogPath: filepath.Base(strings.TrimSpace(row.LogPath)),
		Lines: scrubDeveloperLogSecrets(ctx, lines),
	}, nil
}

func (a appTelegramActions) resolveLogDispatch(ctx context.Context, q *dbgen.Queries, target string) (dbgen.CoordinatorDispatch, error) {
	if target != "" {
		if id, err := strconv.ParseInt(target, 10, 64); err == nil && id > 0 {
			row, qErr := q.CoordinatorGetDispatchByID(ctx, id)
			if errors.Is(qErr, pgx.ErrNoRows) {
				return dbgen.CoordinatorDispatch{}, fmt.Errorf("запуск #%d не найден", id)
			}
			return row, qErr
		}
	}
	rows, err := q.CoordinatorListDispatches(ctx, developerFleetScanLimit)
	if err != nil {
		return dbgen.CoordinatorDispatch{}, err
	}
	if len(rows) == 0 {
		return dbgen.CoordinatorDispatch{}, errors.New("нет запусков (dispatches) для чтения логов")
	}
	filtered := rows
	if target != "" {
		filtered = nil
		for _, r := range rows {
			if strings.EqualFold(strings.TrimSpace(r.TaskKey), target) {
				filtered = append(filtered, r)
			}
		}
		if len(filtered) == 0 {
			return dbgen.CoordinatorDispatch{}, fmt.Errorf("запусков для %s не найдено", target)
		}
	}
	for _, want := range []string{coordinator.DispatchRunning, coordinator.DispatchStalled, coordinator.DispatchFailed} {
		for _, r := range filtered {
			if strings.EqualFold(strings.TrimSpace(r.Status), want) {
				return r, nil
			}
		}
	}
	return filtered[0], nil
}

// GetDeveloperDoctor inspects Desk health, PostgreSQL ping, free disk space, plugins, and coordinator breaker.
func (a appTelegramActions) GetDeveloperDoctor(ctx context.Context) (plugindesk.TelegramDeveloperDoctorReport, error) {
	if a.app == nil || a.app.db == nil {
		return plugindesk.TelegramDeveloperDoctorReport{}, errors.New("desk недоступен")
	}
	proj, repo, repoErr := a.activeProjectRepo()
	rep := plugindesk.TelegramDeveloperDoctorReport{Project: cmp.Or(a.app.project, "desk"), DeskHealthy: true}
	diskPath := cmp.Or(strings.TrimSpace(a.app.authRoot), ".")
	if repoErr == nil {
		rep.Project, diskPath = projectDisplayName(proj, repo), repo.Path
	}
	rep.DiskPath = diskPath
	if freeMB, freePct, ok := statFreeDiskSpace(diskPath); ok {
		rep.DiskFreeMB, rep.DiskFreePct = freeMB, freePct
	}
	pingCtx, cancel := context.WithTimeout(cmp.Or(ctx, context.Background()), developerDBPingTimeout)
	defer cancel()
	if err := a.app.db.Ping(pingCtx); err != nil {
		rep.PostgresDetail = err.Error()
	} else {
		rep.PostgresOK = true
		q := dbgen.New(a.app.db)
		_ = q.CoordinatorEnsureSettings(pingCtx)
		if st, err := q.CoordinatorGetSettings(pingCtx); err == nil {
			rep.CoordinatorMode, rep.PausedByBreaker, rep.BreakerReason = st.Mode, st.PausedByBreaker, strings.TrimSpace(st.PauseReason)
		}
		if runs, err := q.DayListActiveRuns(pingCtx); err == nil {
			rep.ActiveRuns = len(runs)
		}
	}
	if sup, ok := a.coordinatorBreaker(); ok {
		rep.BreakerOpen = sup.IsBreakerOpen()
	}
	if rt := currentPlugins(a.app); rt != nil && rt.Registry() != nil {
		for _, st := range rt.Registry().List() {
			state := "disabled"
			if st.Enabled {
				state = cmp.Or(strings.TrimSpace(string(st.State)), "enabled")
			}
			rep.Plugins = append(rep.Plugins, plugindesk.TelegramDeveloperPluginHealth{ID: st.ID, Enabled: st.Enabled, State: state})
		}
	}
	return rep, nil
}

// GetDeveloperGit inspects active/target branch, working tree status, and the last 5 commits on target branch.
func (a appTelegramActions) GetDeveloperGit(ctx context.Context) (plugindesk.TelegramDeveloperGitReport, error) {
	proj, repo, err := a.activeProjectRepo()
	if err != nil {
		return plugindesk.TelegramDeveloperGitReport{}, err
	}
	targetBranch := cmp.Or(strings.TrimSpace(branchesFor(a.app).ActiveBranch()), strings.TrimSpace(repo.Branch), "main")
	activeBranch, headSHA := readRepoGitHead(ctx, repo.Path, targetBranch)
	gitCtx, cancel := context.WithTimeout(cmp.Or(ctx, context.Background()), developerGitCmdTimeout)
	defer cancel()
	dirtyFiles := 0
	if out, sErr := exec.CommandContext(gitCtx, "git", "-C", repo.Path, "status", "--porcelain").Output(); sErr == nil {
		for _, line := range strings.Split(strings.TrimRight(string(out), "\n"), "\n") {
			if strings.TrimSpace(line) != "" {
				dirtyFiles++
			}
		}
	}
	return plugindesk.TelegramDeveloperGitReport{
		Project: projectDisplayName(proj, repo), ActiveBranch: activeBranch, TargetBranch: targetBranch,
		HeadSHA: headSHA, Clean: dirtyFiles == 0, DirtyFiles: dirtyFiles,
		Commits: readRecentGitCommits(gitCtx, repo.Path, targetBranch, developerGitCommitLimit),
	}, nil
}

// ResetCoordinatorBreaker resets the coordinator fail-fast breaker and unpauses breaker pause state.
func (a appTelegramActions) ResetCoordinatorBreaker(ctx context.Context) (plugindesk.TelegramDeveloperBreakerReport, error) {
	if a.app == nil || a.app.db == nil {
		return plugindesk.TelegramDeveloperBreakerReport{}, errors.New("desk недоступен")
	}
	opCtx := runtime.TelegramOperatorContext(ctx)
	q := dbgen.New(a.app.db)
	if err := q.CoordinatorEnsureSettings(opCtx); err != nil {
		return plugindesk.TelegramDeveloperBreakerReport{}, err
	}
	cur, err := q.CoordinatorGetSettings(opCtx)
	if err != nil {
		return plugindesk.TelegramDeveloperBreakerReport{}, err
	}
	wasOpen := false
	if sup, ok := a.coordinatorBreaker(); ok {
		wasOpen = sup.IsBreakerOpen()
		sup.ResetBreaker()
	}
	mode := cur.Mode
	if mode == coordinator.ModePaused {
		mode = coordinator.ModeSuggest
	}
	updated, err := q.CoordinatorUpdateSettings(opCtx, dbgen.CoordinatorUpdateSettingsParams{
		Mode: mode, MaxParallel: cur.MaxParallel, WaveBudget: cur.WaveBudget,
		DefaultProfile: cur.DefaultProfile, PauseReason: "", PausedByBreaker: false,
	})
	if err != nil {
		return plugindesk.TelegramDeveloperBreakerReport{}, err
	}
	if rev, revErr := q.GetDeskRev(opCtx); revErr == nil {
		a.app.stream.Publish(deskkit.StreamEvent{Rev: rev, Kind: "coordinator", Private: true})
	}
	return plugindesk.TelegramDeveloperBreakerReport{
		Mode: updated.Mode, WasPaused: cur.PausedByBreaker || cur.Mode == coordinator.ModePaused,
		WasBreakerOpen: wasOpen, PreviousReason: strings.TrimSpace(cur.PauseReason),
	}, nil
}

// RetryDeveloperDispatches re-queues one target dispatch (ID or VRN-N) or all latest failed/stalled dispatches.
func (a appTelegramActions) RetryDeveloperDispatches(ctx context.Context, target string) (plugindesk.TelegramDeveloperRetryReport, error) {
	if a.app == nil || a.app.db == nil {
		return plugindesk.TelegramDeveloperRetryReport{}, errors.New("desk недоступен")
	}
	opCtx := runtime.TelegramOperatorContext(ctx)
	q := dbgen.New(a.app.db)
	candidates, err := a.selectRetryCandidates(opCtx, q, strings.TrimSpace(target))
	if err != nil {
		return plugindesk.TelegramDeveloperRetryReport{}, err
	}
	var rep plugindesk.TelegramDeveloperRetryReport
	disp := a.app.coordination().CoordinatorEngine().Dispatcher()
	for _, prev := range candidates {
		created, rErr := a.requeueDispatch(opCtx, q, disp, prev)
		if rErr != nil {
			rep.Skipped = append(rep.Skipped, fmt.Sprintf("#%d (%s): %v", prev.ID, prev.TaskKey, rErr))
			continue
		}
		rep.Retried = append(rep.Retried, mapDeveloperDispatch(created))
	}
	if len(rep.Retried) > 0 {
		if rev, revErr := q.GetDeskRev(opCtx); revErr == nil {
			a.app.stream.Publish(deskkit.StreamEvent{Rev: rev, Kind: "coordinator", Private: true})
		}
	}
	return rep, nil
}

func (a appTelegramActions) selectRetryCandidates(ctx context.Context, q *dbgen.Queries, target string) ([]dbgen.CoordinatorDispatch, error) {
	if target != "" {
		if id, err := strconv.ParseInt(target, 10, 64); err == nil && id > 0 {
			row, qErr := q.CoordinatorGetDispatchByID(ctx, id)
			if errors.Is(qErr, pgx.ErrNoRows) {
				return nil, fmt.Errorf("запуск #%d не найден", id)
			}
			if qErr != nil {
				return nil, qErr
			}
			if !isRetryableDispatchStatus(row.Status) {
				return nil, fmt.Errorf("повторить можно только failed/stopped/stalled/skipped запуск (текущий: %s)", row.Status)
			}
			return []dbgen.CoordinatorDispatch{row}, nil
		}
	}
	rows, err := q.CoordinatorListDispatches(ctx, developerFleetScanLimit)
	if err != nil {
		return nil, err
	}
	seenPart, out := map[string]struct{}{}, []dbgen.CoordinatorDispatch(nil)
	for _, r := range rows {
		if target != "" && !strings.EqualFold(strings.TrimSpace(r.TaskKey), target) {
			continue
		}
		partSig := strings.ToUpper(strings.TrimSpace(r.TaskKey)) + ":" + strings.ToUpper(strings.TrimSpace(r.PartKey))
		if _, seen := seenPart[partSig]; seen {
			continue
		}
		seenPart[partSig] = struct{}{}
		if r.Status != coordinator.DispatchFailed && r.Status != coordinator.DispatchStalled && (target == "" || !isRetryableDispatchStatus(r.Status)) {
			continue
		}
		out = append(out, r)
		if len(out) >= developerRetryBatchLimit {
			break
		}
	}
	return out, nil
}

func (a appTelegramActions) requeueDispatch(ctx context.Context, q *dbgen.Queries, disp coord.Dispatcher, prev dbgen.CoordinatorDispatch) (dbgen.CoordinatorDispatch, error) {
	if prev.Status == coordinator.DispatchStalled {
		if disp.Supervisor != nil {
			pgops.LogNonFatalErrf(disp.Supervisor.StopDispatch(ctx, prev.ID), "telegram.dev.retry.stop_stalled(id=%d)", prev.ID)
		}
		if _, err := q.CoordinatorFinishDispatch(ctx, dbgen.CoordinatorFinishDispatchParams{
			ID: prev.ID, Status: coordinator.DispatchStopped, ErrorMessage: "Повторный запуск зависшей сессии из Telegram /developer retry",
		}); err != nil {
			return dbgen.CoordinatorDispatch{}, err
		}
	}
	repoKey := cmp.Or(strings.TrimSpace(prev.Repo), strings.TrimSpace(a.app.project))
	if repoKey == "" || (a.app.project != "" && repoKey != a.app.project) {
		return dbgen.CoordinatorDispatch{}, errors.New("задача не привязана к активному проекту")
	}
	resolvedID, resolvedProfile, hasProfile := strings.TrimSpace(prev.ProfileID), coordinator.RunnerProfile{}, false
	if disp.Runtime != nil {
		if id, prof, ok := coordinator.ResolveProfile(disp.Runners, resolvedID, disp.Runtime.LookPath); ok {
			resolvedID, resolvedProfile, hasProfile = id, prof, true
		}
	}
	effProfile := cmp.Or(resolvedID, "default")
	retryParams := dbgen.CoordinatorInsertQueuedRetryParams{
		TaskID: prev.TaskID, TaskKey: prev.TaskKey, TaskTitle: prev.TaskTitle, PartKey: prev.PartKey,
		PlanVersion: prev.PlanVersion, Repo: repoKey, Priority: prev.Priority, ProfileID: effProfile,
		Holder: coord.Holder(effProfile, prev.TaskKey, prev.PartKey), BaseRef: prev.BaseRef,
		StackBasePart: prev.StackBasePart, StackBaseBranch: prev.StackBaseBranch, StackBaseSha: prev.StackBaseSha,
		TriggerEvent: "telegram_dev_retry", TriggerRev: prev.TriggerRev, Paths: prev.Paths,
	}
	var created dbgen.CoordinatorDispatch
	err := pgx.BeginFunc(ctx, a.app.db, func(tx pgx.Tx) error {
		txq := dbgen.New(tx)
		if err := coord.CheckParallelCapacity(ctx, txq); err != nil {
			return err
		}
		if err := txq.CoordinatorDeletePendingForTaskPart(ctx, dbgen.CoordinatorDeletePendingForTaskPartParams{TaskKey: prev.TaskKey, PartKey: prev.PartKey}); err != nil {
			return err
		}
		var insErr error
		created, insErr = txq.CoordinatorInsertQueuedRetry(ctx, retryParams)
		return insErr
	})
	if err != nil {
		return dbgen.CoordinatorDispatch{}, err
	}
	if hasProfile && disp.Supervisor != nil && !disp.StartViaSupervisor(ctx, q, disp.Supervisor, created, resolvedProfile, true) {
		if refreshed, gErr := q.CoordinatorGetDispatchByID(ctx, created.ID); gErr == nil {
			created = refreshed
		}
	}
	return created, nil
}

// AuditDeveloperWorktrees inspects stale/unused worktrees while protecting all active work_runs and dispatches.
func (a appTelegramActions) AuditDeveloperWorktrees(ctx context.Context) (plugindesk.TelegramDeveloperPruneAudit, error) {
	proj, repo, err := a.activeProjectRepo()
	if err != nil {
		return plugindesk.TelegramDeveloperPruneAudit{}, err
	}
	protected, activeCount := a.collectProtectedWorktreePaths(ctx, proj, repo.Path)
	audit, err := repo.ClassifyStaleWorktrees(ctx, developerWorktreeStaleAfter, protected)
	if err != nil {
		return plugindesk.TelegramDeveloperPruneAudit{}, err
	}
	out := plugindesk.TelegramDeveloperPruneAudit{
		Project: projectDisplayName(proj, repo), TargetBranch: audit.TargetBranch, ActiveCount: max(activeCount, len(audit.Active)),
	}
	for _, wt := range audit.SafeToPrune {
		out.SafeToPrune = append(out.SafeToPrune, plugindesk.TelegramDeveloperWorktreeItem{Path: filepath.Base(wt.Path), Branch: wt.Branch, Reason: wt.Reason, Age: wt.Age})
	}
	for _, wt := range audit.NeedsAttention {
		out.NeedsAttention = append(out.NeedsAttention, plugindesk.TelegramDeveloperWorktreeItem{Path: filepath.Base(wt.Path), Branch: wt.Branch, Reason: wt.Reason, Age: wt.Age})
	}
	return out, nil
}

// PruneDeveloperWorktrees safely removes ONLY stale/unused worktrees, never touching active runs' worktrees.
func (a appTelegramActions) PruneDeveloperWorktrees(ctx context.Context) (plugindesk.TelegramDeveloperPruneResult, error) {
	proj, repo, err := a.activeProjectRepo()
	if err != nil {
		return plugindesk.TelegramDeveloperPruneResult{}, err
	}
	protected, activeCount := a.collectProtectedWorktreePaths(ctx, proj, repo.Path)
	res, err := repo.PruneSafeWorktrees(ctx, developerWorktreeStaleAfter, protected)
	if err != nil {
		return plugindesk.TelegramDeveloperPruneResult{}, err
	}
	out := plugindesk.TelegramDeveloperPruneResult{
		Project: projectDisplayName(proj, repo), NeedsAttention: len(res.NeedsAttention), ActiveCount: max(activeCount, len(res.Active)),
	}
	for _, wt := range res.Pruned {
		out.Pruned = append(out.Pruned, plugindesk.TelegramDeveloperWorktreeItem{Path: filepath.Base(wt.Path), Branch: wt.Branch, Reason: wt.Reason, Age: wt.Age})
	}
	for _, e := range res.Errors {
		out.Errors = append(out.Errors, filepath.Base(e.Path)+": "+e.Error)
	}
	return out, nil
}

func (a appTelegramActions) collectProtectedWorktreePaths(ctx context.Context, proj, mainRoot string) (map[string]bool, int) {
	protected := map[string]bool{}
	addPath := func(p string) {
		if p = strings.TrimSpace(p); p == "" {
			return
		}
		protected[filepath.Clean(p)] = true
		if realPath, err := filepath.EvalSymlinks(p); err == nil && realPath != "" {
			protected[filepath.Clean(realPath)] = true
		}
	}
	addPath(mainRoot)
	activeCount := 0
	if a.app == nil || a.app.db == nil {
		return protected, activeCount
	}
	q := dbgen.New(a.app.db)
	if runIDs, err := q.RunSnapshotListActiveRunIDsByRepo(ctx, proj); err == nil {
		for _, id := range runIDs {
			if meta, mErr := q.RunSnapshotGetRunMeta(ctx, id); mErr == nil {
				addPath(meta.Root)
				activeCount++
			}
		}
	}
	if dispatches, err := q.CoordinatorListActiveDispatches(ctx); err == nil {
		for _, d := range dispatches {
			if strings.TrimSpace(d.WorktreePath) != "" {
				addPath(d.WorktreePath)
				activeCount++
			}
		}
	}
	return protected, activeCount
}

func (a appTelegramActions) coordinatorBreaker() (supervisorBreakerController, bool) {
	if a.app == nil {
		return nil, false
	}
	eng := a.app.coordination().CoordinatorEngine()
	if eng == nil {
		return nil, false
	}
	ctrl, ok := eng.ResolveSupervisor().(supervisorBreakerController)
	return ctrl, ok && ctrl != nil
}

func mapDeveloperDispatch(r dbgen.CoordinatorDispatch) plugindesk.TelegramDeveloperDispatchItem {
	return plugindesk.TelegramDeveloperDispatchItem{
		ID: r.ID, TaskKey: strings.TrimSpace(r.TaskKey), PartKey: strings.TrimSpace(r.PartKey),
		Status: strings.TrimSpace(r.Status), ProfileID: strings.TrimSpace(r.ProfileID),
		Branch: strings.TrimSpace(r.Branch), ErrorMessage: strings.TrimSpace(r.ErrorMessage),
	}
}

func isRetryableDispatchStatus(status string) bool {
	return slices.Contains([]string{
		coordinator.DispatchFailed, coordinator.DispatchStopped, coordinator.DispatchStalled, coordinator.DispatchSkipped,
	}, strings.ToLower(strings.TrimSpace(status)))
}

func scrubDeveloperLogSecrets(ctx context.Context, raw string) string {
	clean, _ := plugins.SanitizeEgressText(raw)
	if strings.TrimSpace(clean) == "" {
		return ""
	}
	lines := strings.Split(strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(clean), "\n")
	for i, line := range lines {
		if strings.TrimSpace(line) == "" {
			continue
		}
		if hasSecret, _, err := security.HasSecrets(ctx, line); err != nil || hasSecret {
			lines[i] = "[REDACTED: secret filtered]"
		}
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

func statFreeDiskSpace(path string) (freeMB int64, freePct float64, ok bool) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil || st.Bsize <= 0 {
		return 0, 0, false
	}
	freeBytes, totalBytes := st.Bavail*uint64(st.Bsize), st.Blocks*uint64(st.Bsize)
	if totalBytes > 0 {
		freePct = (float64(freeBytes) * 100.0) / float64(totalBytes)
	}
	return int64(freeBytes / (1024 * 1024)), freePct, true
}

func readRecentGitCommits(ctx context.Context, repoPath, targetBranch string, limit int) []plugindesk.TelegramDeveloperCommit {
	out, err := exec.CommandContext(ctx, "git", "-C", repoPath, "log", "-n", strconv.Itoa(limit), "--format=%h%x1f%s%x1f%cr", strings.TrimSpace(targetBranch)).Output()
	if err != nil {
		out, err = exec.CommandContext(ctx, "git", "-C", repoPath, "log", "-n", strconv.Itoa(limit), "--format=%h%x1f%s%x1f%cr", "HEAD").Output()
		if err != nil {
			return nil
		}
	}
	var commits []plugindesk.TelegramDeveloperCommit
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		parts := strings.Split(line, "\x1f")
		if len(parts) < 2 || strings.TrimSpace(parts[0]) == "" {
			continue
		}
		c := plugindesk.TelegramDeveloperCommit{ShortSHA: strings.TrimSpace(parts[0]), Subject: strings.TrimSpace(parts[1])}
		if len(parts) >= 3 {
			c.Age = strings.TrimSpace(parts[2])
		}
		commits = append(commits, c)
	}
	return commits
}
