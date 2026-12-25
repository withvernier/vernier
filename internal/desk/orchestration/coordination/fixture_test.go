package coordination_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"

	"vernier/internal/desk/core/action"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/desktest"
	"vernier/internal/desk/desktest/harness"
	"vernier/internal/desk/events"
	"vernier/internal/desk/onboarding"
	"vernier/internal/desk/orchestration/coordination"
	"vernier/internal/desk/pgops"
	"vernier/internal/desk/reviewpolicy"
	deskruntime "vernier/internal/desk/runtime"
	"vernier/internal/desk/transaction"
	"vernier/internal/desk/workspace"
	"vernier/internal/gitcheck"
	"vernier/internal/research"
)

type (
	Command                     = action.Command
	Criteria                    = action.Criteria
	StreamEvent                 = deskkit.StreamEvent
	DeskCoordinatorSupervisor   = coordination.DeskCoordinatorSupervisor
	CoordinatorSupervisorOption = coordination.CoordinatorSupervisorOption
)

const (
	stale                   = deskkit.Stale
	sseTopicOperator        = events.SseTopicOperator
	testHost                = desktest.TestHost
	origin                  = desktest.Origin
	longRunningWriteTimeout = 6 * time.Minute
)

type StateSnapshot struct {
	Data    json.RawMessage                `json:"data"`
	Project string                         `json:"project,omitempty"`
	Repos   map[string]gitcheck.Repository `json:"repos,omitempty"`
}

type App struct {
	db               *pgxpool.Pool
	project          string
	authRoot         string
	repos            map[string]gitcheck.Repository
	stream           events.Hub
	onboardingProbes onboarding.Probes

	warmupMu     sync.Mutex
	warmupCtx    context.Context
	warmupCancel context.CancelFunc
	warmupWG     sync.WaitGroup

	coordOnce        sync.Once
	coordService     *coordination.Services
	riverMu          sync.Mutex
	riverQueue       *pgops.RiverQueue
	riverDisabled    bool
	port             string
	workspace        workspace.Service
	researchOverride atomic.Pointer[research.Client]
	h                harness.Base
}

var pools harness.PoolRegistry

func (a *App) base() *harness.Base {
	a.h.Sync(a.db, a.project, a.repos, a.authRoot, stateQuery, nil, &a.stream)
	return &a.h
}

func requireDeskPostgres(t testing.TB)                   { t.Helper(); pools.Require(t) }
func newTempDeskDir(t testing.TB, prefix string) string  { t.Helper(); return pools.TrackDir(t, prefix) }
func initTestGitRepo(t testing.TB) string                { t.Helper(); return desktest.InitGitRepo(t) }
func cleanupRunnerWorktree(repoPath, wtPath, branch string) {
	deskruntime.CleanupRunnerWorktree(repoPath, wtPath, branch)
}
func runnerGitEnv() []string { return deskruntime.RunnerGitEnv() }

func credentials(a *App) *harness.Credentials { return a.base().Credentials() }

func (a *App) OperatorToken() string  { return a.base().OperatorToken() }
func (a *App) ConnectorToken() string { return a.base().ConnectorToken() }
func (a *App) ListenPort() string     { return a.port }

func (a *App) EnsureRiverWorkers() {
	if a == nil || a.db == nil || a.project == "" {
		return
	}
	a.riverMu.Lock()
	if a.riverDisabled || a.riverQueue != nil {
		a.riverMu.Unlock()
		return
	}
	a.warmupMu.Lock()
	wCtx := a.warmupCtx
	a.warmupMu.Unlock()
	if wCtx == nil || wCtx.Err() != nil {
		a.riverMu.Unlock()
		return
	}
	services := a.coordination()
	workers := river.NewWorkers()
	river.AddWorker(workers, coordination.NewIntakeRiverWorker(services.IntakeEngine()))
	river.AddWorker(workers, coordination.NewA4VetoRiverWorker(services.AutonomyEngine()))
	bootCtx, cancel := context.WithTimeout(wCtx, 15*time.Second)
	var ready bool
	_ = a.db.QueryRow(bootCtx, "SELECT to_regclass('ctx_next.river_job') IS NOT NULL").Scan(&ready)
	if !ready {
		if _, err := pgops.BootstrapRiver(bootCtx, a.db, river.Config{}); err != nil {
			cancel()
			a.riverMu.Unlock()
			return
		}
	}
	cancel()
	q, err := pgops.NewRiverQueue(a.db, river.Config{
		Workers: workers,
		Queues: map[string]river.QueueConfig{
			coordination.IntakeRiverQueue:       {MaxWorkers: 2},
			coordination.AutonomyVetoRiverQueue: {MaxWorkers: 2},
		},
		TestOnly: true,
	})
	if err != nil {
		a.riverMu.Unlock()
		return
	}
	if err := q.Start(wCtx); err != nil {
		a.riverMu.Unlock()
		return
	}
	a.riverQueue = q
	a.riverMu.Unlock()
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline) && wCtx.Err() == nil; time.Sleep(15 * time.Millisecond) {
		var elected bool
		if err := a.db.QueryRow(wCtx, "SELECT EXISTS(SELECT 1 FROM ctx_next.river_leader)").Scan(&elected); err == nil && elected {
			time.Sleep(50 * time.Millisecond)
			break
		}
	}
}

func (a *App) StopTestRiver() {
	if a == nil {
		return
	}
	a.riverMu.Lock()
	a.riverDisabled = true
	q := a.riverQueue
	a.riverQueue = nil
	a.riverMu.Unlock()
	if q != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_ = q.Stop(ctx)
		cancel()
	}
}

func (a *App) Close() {
	if a == nil {
		return
	}
	a.coordination().BeginClose()
	a.StopTestRiver()
	a.coordination().StopCoordinatorChief()
	a.coordination().StopCoordinatorIntake()
	a.coordination().StopCoordinator()
	a.workspace.Close()
	stopHybridWarmup(a)
	_ = a.stream.Shutdown(context.Background())
}

func stopHybridWarmup(a *App) {
	if a == nil {
		return
	}
	a.warmupMu.Lock()
	cancel := a.warmupCancel
	a.warmupMu.Unlock()
	if cancel != nil {
		cancel()
	}
	a.warmupWG.Wait()
}

func OpenProject(ctx context.Context, root, repoPath, branch string) (*App, error) {
	if strings.TrimSpace(repoPath) == "" {
		return nil, errors.New("repo path is required")
	}
	repo, err := gitcheck.Open(ctx, repoPath, branch)
	if err != nil {
		return nil, err
	}
	pool, reused, ownerT, err := pools.OpenOrReuseDir(&pgSuite, root, desktest.Project)
	if err != nil {
		return nil, err
	}
	a := &App{
		db:       pool,
		project:  repo.Key,
		authRoot: root,
		repos:    map[string]gitcheck.Repository{repo.Key: repo},
	}
	a.warmupCtx, a.warmupCancel = context.WithCancel(context.Background())
	if ownerT != nil {
		ownerT.Cleanup(a.StopTestRiver)
	}
	a.base().SetBranchMirror(repo.Branch, repo.Branch)
	a.base().Credentials()
	a.stream.Ensure()
	if !reused {
		if _, err := harness.BindProject(ctx, ownerT, pool, repo); err != nil {
			return nil, err
		}
	}
	if err := a.base().ReconcileReservedCommands(ctx); err != nil {
		return nil, err
	}
	return a, nil
}

func featureProject(t *testing.T, _ string) *App {
	t.Helper()
	requireDeskPostgres(t)
	root := newTempDeskDir(t, "ctx-features-")
	t.Setenv("HOME", root)
	t.Setenv("VRN_OV_URL", "")
	repo := initTestGitRepo(t)
	app, err := OpenProject(t.Context(), root, repo, "main")
	if err != nil {
		t.Fatalf("OpenProject: %v", err)
	}
	t.Cleanup(app.Close)
	return app
}

func (a *App) activeBranchName() string                { return a.base().ActiveBranch() }
func (a *App) activeRepo() (gitcheck.Repository, bool) { return a.base().ActiveRepo() }
func (a *App) repoForBranch(key, branch string) (gitcheck.Repository, bool) {
	if strings.TrimSpace(branch) == "" {
		branch = a.activeBranchName()
	}
	return a.base().RepoForBranch(key, branch)
}
func (a *App) loadActivePolicy() reviewpolicy.RiskPolicy { return a.base().LoadActivePolicy() }
func branchesFor(a *App) *harness.Base                   { return a.base() }

type runnerActions struct{ app *App }

func runners(a *App) *runnerActions { return &runnerActions{app: a} }

func (r *runnerActions) StopRunnerWorkRunBestEffort(taskID string, runID int64, holder string) {
	r.app.stopRunnerWorkRunBestEffort(taskID, runID, holder)
}

func (a *App) stopRunnerWorkRunBestEffort(taskID string, runID int64, holder string) {
	if a == nil || a.db == nil || taskID == "" || runID <= 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for range 5 {
		rev, err := dbgen.New(a.db).GetDeskRev(ctx)
		if err != nil {
			return
		}
		_, err = a.change(ctx, Command{Action: "stop", Rev: rev, Task: taskID, Run: runID, Holder: holder})
		if err == nil || !errors.Is(err, stale) {
			return
		}
	}
}

func (a *App) resolveRunnerTask(ctx context.Context, rawTask string) (string, string, error) {
	q := dbgen.New(a.db)
	trimmed := strings.TrimSpace(rawTask)
	if trimmed == "" {
		return "", "", deskkit.Problem("Укажите задачу (task)")
	}
	if deskkit.IsUUID(trimmed) {
		numPtr, err := q.PairGetTaskNumber(ctx, trimmed)
		if errors.Is(err, pgx.ErrNoRows) {
			return "", "", deskkit.Problem("Задача не найдена")
		}
		if err != nil {
			return "", "", err
		}
		return trimmed, fmt.Sprintf("VRN-%d", deskkit.RunTaskNumber(numPtr)), nil
	}
	upper := strings.ToUpper(trimmed)
	num, err := strconv.Atoi(strings.TrimPrefix(upper, "VRN-"))
	if !strings.HasPrefix(upper, "VRN-") || err != nil || num <= 0 {
		return "", "", deskkit.Problem("Некорректный идентификатор задачи")
	}
	n32 := int32(num)
	row, err := q.WorkGetTaskForCloseByNumber(ctx, &n32)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", deskkit.Problem("Задача не найдена")
	}
	if err != nil {
		return "", "", err
	}
	return row.ID, fmt.Sprintf("VRN-%d", num), nil
}

type testCoordDeps struct{ app *App }

func (d testCoordDeps) ActiveBranch() string                    { return d.app.activeBranchName() }
func (d testCoordDeps) ActiveRepo() (gitcheck.Repository, bool) { return d.app.activeRepo() }
func (d testCoordDeps) RepoForBranch(k, b string) (gitcheck.Repository, bool) {
	return d.app.repoForBranch(k, b)
}
func (d testCoordDeps) LoadActivePolicy() reviewpolicy.RiskPolicy { return d.app.loadActivePolicy() }
func (d testCoordDeps) Change(ctx context.Context, cmd Command) (transaction.Result, error) {
	return d.app.change(ctx, cmd)
}
func (d testCoordDeps) NewWork(ctx context.Context, tx pgx.Tx) transaction.Work {
	return d.app.transactions().NewWork(ctx, tx)
}
func (d testCoordDeps) ReconcileReservedCommands(ctx context.Context) error {
	return d.app.base().ReconcileReservedCommands(ctx)
}
func (d testCoordDeps) ResolveRunnerTask(ctx context.Context, ref string) (string, string, error) {
	return d.app.resolveRunnerTask(ctx, ref)
}
func (d testCoordDeps) StopRunnerWorkRunBestEffort(taskID string, runID int64, holder string) {
	d.app.stopRunnerWorkRunBestEffort(taskID, runID, holder)
}
func (d testCoordDeps) Integrations(ctx context.Context, state json.RawMessage) []gitcheck.Integration {
	return d.app.integrationsFromState(ctx, state)
}
func (d testCoordDeps) MergeFromMail(ctx context.Context, req coordination.MergeRequest) (coordination.MergeResult, error) {
	return d.app.mergeFromMail(ctx, req)
}
func (d testCoordDeps) RevertAutoMerge(ctx context.Context, target, preMerge, merged string) (string, error) {
	return d.app.revertAutoMerge(ctx, target, preMerge, merged)
}
func (d testCoordDeps) IntegrationSuite(context.Context, gitcheck.Repository, gitcheck.Integration, json.RawMessage) error {
	return nil
}

func (a *App) transactions() *transaction.Services {
	return a.base().Transactions(harness.TxOptions{
		BranchResolver:       testCoordDeps{app: a},
		SchedulePostCommitA4: func(c transaction.AutoCandidate) { a.coordination().AutonomyEngine().SchedulePostCommitA4(c) },
	})
}

func (a *App) coordination() *coordination.Services {
	if a == nil {
		return nil
	}
	a.coordOnce.Do(func() {
		a.warmupMu.Lock()
		if a.warmupCtx == nil {
			a.warmupCtx, a.warmupCancel = context.WithCancel(context.Background())
		}
		wCtx := a.warmupCtx
		a.warmupMu.Unlock()
		deps := testCoordDeps{app: a}
		a.coordService = &coordination.Services{
			Workspace: coordination.Workspace{
				DB: a.db, StateQuery: stateQuery, Project: a.project, AuthRoot: a.authRoot, Repos: a.repos,
				BranchResolver: deps,
			},
			Actions:      coordination.Actions{ActionExecutor: deps, RunnerControl: deps},
			MergeService: deps,
			Host: coordination.Host{
				WarmupCtx: wCtx, EventStream: &a.stream, RuntimeHost: a, OperatorTopic: sseTopicOperator,
				RunBackground: func(run func(context.Context)) {
					a.warmupMu.Lock()
					if a.warmupCtx.Err() != nil {
						a.warmupMu.Unlock()
						return
					}
					a.warmupWG.Add(1)
					a.warmupMu.Unlock()
					go func() {
						defer a.warmupWG.Done()
						run(a.warmupCtx)
					}()
				},
			},
		}
	})
	return a.coordService
}

func (a *App) change(ctx context.Context, c Command) (transaction.Result, error) {
	return a.base().Change(ctx, a.transactions(), c, harness.ChangeOptions{PublishEvent: true})
}
