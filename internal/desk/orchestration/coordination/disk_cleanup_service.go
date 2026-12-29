package coordination

import (
	"cmp"
	"context"
	"maps"
	"math"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
	"weak"

	"vernier/internal/desk/coord"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/reviewpolicy"
	"vernier/internal/gitcheck"
	"vernier/internal/runtimeconfig"
)

const (
	defaultDiskCleanupCheckInterval = time.Minute
	pendingWorktreeProtectionTTL    = 5 * time.Minute
)

// SupervisorDiskCleanupOptions customizes supervisor disk cleanup behavior and dependencies.
type SupervisorDiskCleanupOptions struct {
	Config        *runtimeconfig.DiskCleanup
	CheckInterval time.Duration
	DiskFreeBytes func(dir string) (int64, bool)
	Now           func() time.Time
	RunnerOptions *coord.DiskCleanupOptions
	TempRoot      string
	GraceWindow   *time.Duration
}

// CoordinatorCleanupRequest configures a manual disk cleanup run via POST /api/coordinator/cleanup.
type CoordinatorCleanupRequest struct {
	DryRun bool `json:"dry_run,omitempty"`
}

// CoordinatorCleanupResponse summarizes manual or automatic disk cleanup results.
type CoordinatorCleanupResponse struct {
	Trigger             string                        `json:"trigger"`
	DryRun              bool                          `json:"dry_run"`
	Triggered           bool                          `json:"triggered"`
	Skipped             bool                          `json:"skipped,omitempty"`
	SkipReason          string                        `json:"skip_reason,omitempty"`
	RepoPath            string                        `json:"repo_path,omitempty"`
	ThresholdMB         int                           `json:"threshold_mb"`
	DiskFreeBeforeMB    int64                         `json:"disk_free_before_mb"`
	DiskFreeAfterMB     int64                         `json:"disk_free_after_mb"`
	ActiveRunsProtected int                           `json:"active_runs_protected"`
	IdleSlotsDrained    int                           `json:"idle_slots_drained"`
	OrphanWorktrees     []string                      `json:"orphan_worktrees,omitempty"`
	WorktreesPruned     bool                          `json:"worktrees_pruned,omitempty"`
	StartedAt           time.Time                     `json:"started_at"`
	DurationMS          int64                         `json:"duration_ms"`
	FreedBytes          int64                         `json:"freed_bytes"`
	FreedMB             float64                       `json:"freed_mb"`
	Items               []coord.DiskCleanupItemResult `json:"items"`
	Errors              []string                      `json:"errors,omitempty"`
}

type pendingWorktreeEntry struct {
	branch string
	at     time.Time
}

type supervisorDiskCleanup struct {
	mu               sync.Mutex
	opts             SupervisorDiskCleanupOptions
	lastAutoRunAt    time.Time
	monitorStarted   bool
	pendingWorktrees map[string]pendingWorktreeEntry
	execSem          chan struct{}
}

var (
	diskCleanupStatesMu sync.Mutex
	diskCleanupStates   = make(map[weak.Pointer[DeskCoordinatorSupervisor]]*supervisorDiskCleanup)
)

// WithSupervisorDiskCleanup overrides disk cleanup thresholds, interval, clock, or runner hooks.
func WithSupervisorDiskCleanup(opts SupervisorDiskCleanupOptions) CoordinatorSupervisorOption {
	return func(s *DeskCoordinatorSupervisor) {
		if st := s.diskCleanupState(); st != nil {
			st.mu.Lock()
			st.opts = opts
			st.mu.Unlock()
		}
	}
}

func (s *DeskCoordinatorSupervisor) diskCleanupState() *supervisorDiskCleanup {
	if s == nil {
		return nil
	}
	wp := weak.Make(s)
	diskCleanupStatesMu.Lock()
	defer diskCleanupStatesMu.Unlock()
	if st, ok := diskCleanupStates[wp]; ok {
		return st
	}
	st := &supervisorDiskCleanup{execSem: make(chan struct{}, 1), pendingWorktrees: make(map[string]pendingWorktreeEntry)}
	diskCleanupStates[wp] = st
	runtime.AddCleanup(s, func(key weak.Pointer[DeskCoordinatorSupervisor]) {
		diskCleanupStatesMu.Lock()
		delete(diskCleanupStates, key)
		diskCleanupStatesMu.Unlock()
	}, wp)
	return st
}

func (s *DeskCoordinatorSupervisor) diskCleanupOpts() SupervisorDiskCleanupOptions {
	if st := s.diskCleanupState(); st != nil {
		st.mu.Lock()
		defer st.mu.Unlock()
		return st.opts
	}
	return SupervisorDiskCleanupOptions{}
}

func effectiveDiskCleanupConfig() runtimeconfig.DiskCleanup {
	if snap := runtimeconfig.CurrentSnapshot(); snap != nil {
		return normalizeDiskCleanupConfig(snap.Config.DiskCleanup)
	}
	if rc, err := runtimeconfig.Load(); err == nil {
		return normalizeDiskCleanupConfig(rc.DiskCleanup)
	}
	return runtimeconfig.Defaults().DiskCleanup
}

func normalizeDiskCleanupConfig(cfg runtimeconfig.DiskCleanup) runtimeconfig.DiskCleanup {
	cfg.ThresholdMB = cmp.Or(cfg.ThresholdMB, runtimeconfig.DiskCleanupThresholdMB)
	if cfg.ThresholdMB <= 0 {
		cfg.ThresholdMB = runtimeconfig.DiskCleanupThresholdMB
	}
	if cfg.Cooldown <= 0 {
		cfg.Cooldown = runtimeconfig.DiskCleanupCooldown
	}
	return cfg
}

func (s *DeskCoordinatorSupervisor) effectiveDiskCleanupConfig() runtimeconfig.DiskCleanup {
	if opts := s.diskCleanupOpts(); opts.Config != nil {
		return normalizeDiskCleanupConfig(*opts.Config)
	}
	return effectiveDiskCleanupConfig()
}

func (s *DeskCoordinatorSupervisor) diskCleanupNowFunc() func() time.Time {
	if fn := s.diskCleanupOpts().Now; fn != nil {
		return fn
	}
	return time.Now
}

func (s *DeskCoordinatorSupervisor) diskFreeBytesFunc() func(string) (int64, bool) {
	if fn := s.diskCleanupOpts().DiskFreeBytes; fn != nil {
		return fn
	}
	return diskFreeBytes
}

func (s *DeskCoordinatorSupervisor) markWorktreePending(wtPath, branch string) {
	if st, key := s.diskCleanupState(), canonicalWorktreePath(wtPath); st != nil && key != "" {
		now := s.diskCleanupNowFunc()()
		st.mu.Lock()
		st.pendingWorktrees[key] = pendingWorktreeEntry{branch: strings.TrimPrefix(strings.TrimSpace(branch), "refs/heads/"), at: now}
		st.mu.Unlock()
	}
}

func (s *DeskCoordinatorSupervisor) clearPendingWorktree(wtPath string) {
	if st, key := s.diskCleanupState(), canonicalWorktreePath(wtPath); st != nil && key != "" {
		st.mu.Lock()
		delete(st.pendingWorktrees, key)
		st.mu.Unlock()
	}
}

func (s *DeskCoordinatorSupervisor) pendingWorktreeProtections() (map[string]struct{}, map[string]struct{}) {
	paths, branches := make(map[string]struct{}), make(map[string]struct{})
	st := s.diskCleanupState()
	if st == nil {
		return paths, branches
	}
	now := s.diskCleanupNowFunc()()
	st.mu.Lock()
	defer st.mu.Unlock()
	for wtKey, entry := range st.pendingWorktrees {
		if now.Sub(entry.at) > pendingWorktreeProtectionTTL {
			delete(st.pendingWorktrees, wtKey)
			continue
		}
		paths[wtKey] = struct{}{}
		if entry.branch != "" {
			branches[entry.branch] = struct{}{}
		}
	}
	return paths, branches
}

// StartDiskCleanupMonitor starts the periodic background disk space monitor for this supervisor.
func (s *DeskCoordinatorSupervisor) StartDiskCleanupMonitor(ctx context.Context) {
	if s == nil {
		return
	}
	st := s.diskCleanupState()
	st.mu.Lock()
	if st.monitorStarted {
		st.mu.Unlock()
		return
	}
	interval := cmp.Or(st.opts.CheckInterval, defaultDiskCleanupCheckInterval)
	st.monitorStarted = true
	st.mu.Unlock()

	runLoop := func(runCtx context.Context) {
		if runCtx.Err() != nil {
			return
		}
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-runCtx.Done():
				return
			case <-ticker.C:
				_, _ = s.MaybeAutoCleanup(runCtx)
			}
		}
	}
	if s.app != nil && s.app.RunBackground != nil && (ctx == nil || ctx == s.app.WarmupCtx) {
		s.app.RunBackground(runLoop)
		return
	}
	if ctx == nil && s.app != nil && s.app.WarmupCtx != nil {
		ctx = s.app.WarmupCtx
	}
	go runLoop(cmp.Or(ctx, context.Background()))
}

// TriggerAutoDiskCleanupAsync schedules a non-blocking auto-cleanup run when disk space is low.
func (s *DeskCoordinatorSupervisor) TriggerAutoDiskCleanupAsync() {
	if s == nil || s.app == nil {
		return
	}
	cfg := s.effectiveDiskCleanupConfig()
	_, _, diskPath := s.resolveDiskCleanupTarget()
	if !cfg.Enabled || s.inAutoCleanupCooldown(cfg.Cooldown) {
		return
	}
	if freeB, ok := s.diskFreeBytesFunc()(diskPath); !ok || freeB/(1024*1024) >= int64(cfg.ThresholdMB) {
		return
	}
	if s.app.RunBackground != nil {
		s.app.RunBackground(func(ctx context.Context) { _, _ = s.MaybeAutoCleanup(ctx) })
		return
	}
	if bgCtx := cmp.Or(s.app.WarmupCtx, context.Background()); bgCtx.Err() == nil {
		go func() { _, _ = s.MaybeAutoCleanup(bgCtx) }()
	}
}

func (s *DeskCoordinatorSupervisor) inAutoCleanupCooldown(cooldown time.Duration) bool {
	st, now := s.diskCleanupState(), s.diskCleanupNowFunc()()
	st.mu.Lock()
	defer st.mu.Unlock()
	return !st.lastAutoRunAt.IsZero() && now.Sub(st.lastAutoRunAt) < cooldown
}

// MaybeAutoCleanup checks free disk space against threshold_mb and cooldown, running cleanup when needed.
func (s *DeskCoordinatorSupervisor) MaybeAutoCleanup(ctx context.Context) (CoordinatorCleanupResponse, error) {
	ctx, cfg := cmp.Or(ctx, context.Background()), s.effectiveDiskCleanupConfig()
	resp := CoordinatorCleanupResponse{Trigger: "auto", ThresholdMB: cfg.ThresholdMB, StartedAt: s.diskCleanupNowFunc()(), Items: []coord.DiskCleanupItemResult{}}
	skip := func(reason string) (CoordinatorCleanupResponse, error) {
		resp.Skipped, resp.SkipReason = true, reason
		return resp, nil
	}
	if s == nil {
		return skip("supervisor_unavailable")
	}
	_, repoPath, diskPath := s.resolveDiskCleanupTarget()
	resp.RepoPath = repoPath
	if !cfg.Enabled {
		return skip("disabled")
	}
	freeB, ok := s.diskFreeBytesFunc()(diskPath)
	if !ok {
		return skip("disk_stat_unavailable")
	}
	freeMB := freeB / (1024 * 1024)
	resp.DiskFreeBeforeMB, resp.DiskFreeAfterMB = freeMB, freeMB
	if freeMB >= int64(cfg.ThresholdMB) {
		return skip("above_threshold")
	}
	st := s.diskCleanupState()
	select {
	case st.execSem <- struct{}{}:
		defer func() { <-st.execSem }()
	default:
		return skip("in_flight")
	}
	if s.inAutoCleanupCooldown(cfg.Cooldown) {
		return skip("cooldown")
	}
	out, err := s.executeDiskCleanup(ctx, "auto", false, cfg, freeMB)
	finishedAt := s.diskCleanupNowFunc()()
	st.mu.Lock()
	st.lastAutoRunAt = finishedAt
	st.mu.Unlock()
	return out, err
}

// RunDiskCleanup executes a manual (operator-triggered) disk cleanup or dry-run preview.
func (s *DeskCoordinatorSupervisor) RunDiskCleanup(ctx context.Context, req CoordinatorCleanupRequest) (CoordinatorCleanupResponse, error) {
	ctx, cfg := cmp.Or(ctx, context.Background()), s.effectiveDiskCleanupConfig()
	if s == nil {
		return CoordinatorCleanupResponse{
			Trigger: "manual", DryRun: req.DryRun, Skipped: true, SkipReason: "supervisor_unavailable",
			ThresholdMB: cfg.ThresholdMB, StartedAt: time.Now(), Items: []coord.DiskCleanupItemResult{},
		}, nil
	}
	st := s.diskCleanupState()
	select {
	case st.execSem <- struct{}{}:
		defer func() { <-st.execSem }()
	case <-ctx.Done():
		return CoordinatorCleanupResponse{}, ctx.Err()
	}
	_, _, diskPath := s.resolveDiskCleanupTarget()
	freeB, _ := s.diskFreeBytesFunc()(diskPath)
	return s.executeDiskCleanup(ctx, "manual", req.DryRun, cfg, freeB/(1024*1024))
}

func (s *DeskCoordinatorSupervisor) executeDiskCleanup(
	ctx context.Context, trigger string, dryRun bool, cfg runtimeconfig.DiskCleanup, freeBeforeMB int64,
) (CoordinatorCleanupResponse, error) {
	nowFn := s.diskCleanupNowFunc()
	started := nowFn()
	repo, repoPath, diskPath := s.resolveDiskCleanupTarget()
	resp := CoordinatorCleanupResponse{
		Trigger: trigger, DryRun: dryRun, Triggered: true, RepoPath: repoPath,
		ThresholdMB: cfg.ThresholdMB, DiskFreeBeforeMB: freeBeforeMB, DiskFreeAfterMB: freeBeforeMB,
		StartedAt: started, Items: []coord.DiskCleanupItemResult{},
	}
	var q *dbgen.Queries
	if s.app != nil && s.app.DB != nil {
		q = dbgen.New(s.app.DB)
	}
	protectedPaths, protectedBranches, preserveUnmerged, protErr := s.collectWorktreeProtections(ctx, q)
	if protErr != nil {
		resp.Errors = append(resp.Errors, "worktree-protections: "+protErr.Error())
	}
	resp.ActiveRunsProtected = len(protectedPaths)
	if repoPath != "" {
		s.cleanupIdleWorktreePool(repoPath, dryRun, nowFn, &resp)
		if protErr == nil {
			s.cleanupOrphanWorktrees(ctx, q, repo, protectedPaths, protectedBranches, preserveUnmerged, dryRun, nowFn, &resp)
		}
	}
	runErr := s.runUniversalDiskCleaners(ctx, repoPath, protectedPaths, dryRun, started, &resp)
	resp.FreedMB, resp.DurationMS = cleanupBytesToMB(resp.FreedBytes), max(nowFn().Sub(started).Milliseconds(), 0)
	if afterB, ok := s.diskFreeBytesFunc()(diskPath); ok {
		resp.DiskFreeAfterMB = afterB / (1024 * 1024)
	}
	if !dryRun && resp.FreedBytes > 0 {
		s.publishCoordinatorEvent("disk_cleanup", 0)
	}
	return resp, runErr
}

func (s *DeskCoordinatorSupervisor) cleanupIdleWorktreePool(repoPath string, dryRun bool, nowFn func() time.Time, resp *CoordinatorCleanupResponse) {
	if s.worktreePool == nil || s.worktreePool.Len(repoPath) <= 0 {
		return
	}
	stepStart, idleCount := nowFn(), s.worktreePool.Len(repoPath)
	targets, sizes := scanCoordWorktreeDirs(repoPath, s.worktreePool.Contains)
	resp.IdleSlotsDrained = idleCount
	var freed int64
	reported := targets
	if dryRun {
		for _, wt := range targets {
			freed += sizes[wt]
		}
	} else {
		s.worktreePool.Drain(repoPath)
		reported = nil
		for _, wt := range targets {
			if _, err := os.Stat(wt); os.IsNotExist(err) {
				freed, reported = freed+sizes[wt], append(reported, wt)
			}
		}
	}
	resp.FreedBytes += freed
	resp.Items = append(resp.Items, coord.DiskCleanupItemResult{
		Name: "worktree-pool-idle", Kind: "worktree_pool", DryRun: dryRun,
		FreedBytes: freed, FreedMB: cleanupBytesToMB(freed), Targets: reported,
		DurationMS: max(nowFn().Sub(stepStart).Milliseconds(), 0),
	})
}

func (s *DeskCoordinatorSupervisor) cleanupOrphanWorktrees(
	ctx context.Context, q *dbgen.Queries, repo gitcheck.Repository,
	protectedPaths, protectedBranches, preserveUnmerged map[string]struct{},
	dryRun bool, nowFn func() time.Time, resp *CoordinatorCleanupResponse,
) {
	stepStart := nowFn()
	candidates, candSizes := scanCoordWorktreeDirs(repo.Path, func(wtKey string) bool {
		_, protected := protectedPaths[wtKey]
		return !protected && (s.worktreePool == nil || !s.worktreePool.Contains(wtKey))
	})
	var targets []string
	if dryRun {
		targets = filterDryRunOrphanCandidates(ctx, repo, candidates, protectedBranches, preserveUnmerged)
		resp.OrphanWorktrees = targets
	} else {
		var grace time.Duration
		if gw := s.diskCleanupOpts().GraceWindow; gw != nil {
			grace = *gw
		}
		var pruneRes coord.PruneOrphansResult
		if q != nil {
			pruneRes = s.PruneOrphanWorktrees(ctx, q, repo, grace)
		} else {
			pool := cmp.Or(s.worktreePool, coord.NewWorktreePool(runnerWorktreeRuntime{}, 0))
			pruneRes = pool.PruneOrphans(ctx, repo.Path, coord.OrphanPruneOptions{
				ProtectedPaths: protectedPaths, ProtectedBranches: protectedBranches,
				PreserveUnmergedBranches: preserveUnmerged, TargetBranch: repo.Branch, GraceWindow: grace, Now: nowFn,
			})
		}
		targets, resp.OrphanWorktrees, resp.WorktreesPruned = pruneRes.Removed, pruneRes.Removed, pruneRes.Pruned
	}
	if len(targets) == 0 && !resp.WorktreesPruned {
		return
	}
	var freed int64
	for _, wt := range targets {
		freed += candSizes[wt]
	}
	resp.FreedBytes += freed
	resp.Items = append(resp.Items, coord.DiskCleanupItemResult{
		Name: "orphan-worktrees", Kind: "worktree", DryRun: dryRun,
		FreedBytes: freed, FreedMB: cleanupBytesToMB(freed), Targets: targets,
		DurationMS: max(nowFn().Sub(stepStart).Milliseconds(), 0),
	})
}

func (s *DeskCoordinatorSupervisor) runUniversalDiskCleaners(
	ctx context.Context, repoPath string, protectedPaths map[string]struct{},
	dryRun bool, now time.Time, resp *CoordinatorCleanupResponse,
) error {
	optsCopy := s.diskCleanupOpts()
	var runnerOpts coord.DiskCleanupOptions
	if optsCopy.RunnerOptions != nil {
		runnerOpts = *optsCopy.RunnerOptions
	}
	if runnerOpts.Policy == nil {
		pol := s.loadRepoDiskCleanupPolicy(repoPath)
		runnerOpts.Policy = &pol
	}
	if runnerOpts.DiskFreeBytes == nil {
		runnerOpts.DiskFreeBytes = s.diskFreeBytesFunc()
	}
	if runnerOpts.Now == nil {
		runnerOpts.Now = s.diskCleanupNowFunc()
	}
	req := coord.DiskCleanupRequest{
		RepoPath: repoPath, TempRoot: optsCopy.TempRoot, ProtectedPaths: protectedPaths,
		DryRun: dryRun, Timeout: coord.DefaultDiskCleanupTimeout, Now: now,
	}
	if optsCopy.GraceWindow != nil {
		req.GraceWindow = *optsCopy.GraceWindow
	}
	report, err := coord.NewDiskCleanupRunner(runnerOpts).Run(ctx, req)
	resp.Items, resp.FreedBytes, resp.Errors = append(resp.Items, report.Items...), resp.FreedBytes+max(report.FreedBytes, 0), append(resp.Errors, report.Errors...)
	if err != nil {
		resp.Errors = append(resp.Errors, err.Error())
	}
	return err
}

func (s *DeskCoordinatorSupervisor) loadRepoDiskCleanupPolicy(repoPath string) coord.DiskCleanupPolicy {
	var cfg reviewpolicy.DiskCleanupConfig
	switch {
	case strings.TrimSpace(repoPath) != "":
		cfg = reviewpolicy.LoadRepoPolicy(repoPath).DiskCleanup
	case s.app != nil && s.app.BranchResolver != nil:
		cfg = s.app.LoadActivePolicy().DiskCleanup
	default:
		cfg = reviewpolicy.DefaultDiskCleanupConfig()
	}
	cmds := make([]coord.DiskCleanupCommand, 0, len(cfg.Commands))
	for _, c := range cfg.Commands {
		cmds = append(cmds, coord.DiskCleanupCommand{Name: c.Name, Command: c.Command, Timeout: c.Timeout})
	}
	return coord.DiskCleanupPolicy{
		Enabled: cfg.Enabled, AutoDetect: cfg.AutoDetect,
		DisableProviders: slices.Clone(cfg.DisableProviders), Paths: slices.Clone(cfg.Paths), Commands: cmds,
	}
}

func (s *DeskCoordinatorSupervisor) resolveDiskCleanupTarget() (gitcheck.Repository, string, string) {
	if s == nil || s.app == nil {
		return gitcheck.Repository{}, "", "."
	}
	var repo gitcheck.Repository
	if s.app.BranchResolver != nil {
		if active, ok := s.app.ActiveRepo(); ok && strings.TrimSpace(active.Path) != "" {
			repo = active
		}
	}
	if strings.TrimSpace(repo.Path) == "" {
		if r, ok := s.app.Repos[s.app.Project]; ok && strings.TrimSpace(r.Path) != "" {
			repo = r
		} else {
			for _, k := range slices.Sorted(maps.Keys(s.app.Repos)) {
				if strings.TrimSpace(s.app.Repos[k].Path) != "" {
					repo = s.app.Repos[k]
					break
				}
			}
		}
	}
	repoPath := strings.TrimSpace(repo.Path)
	return repo, repoPath, cmp.Or(repoPath, strings.TrimSpace(s.app.AuthRoot), ".")
}

func cleanupBytesToMB(b int64) float64 { return math.Round(float64(max(b, 0))/(1024*1024)*100) / 100 }
