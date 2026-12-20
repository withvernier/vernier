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

	"vernier/internal/desk/auth"
	"vernier/internal/desk/core/action"
	"vernier/internal/desk/core/revision"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/desktest"
	"vernier/internal/desk/events"
	"vernier/internal/desk/onboarding"
	"vernier/internal/desk/orchestration/coordination"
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
	creds            auth.Credentials
	stream           events.Hub
	onboardingProbes onboarding.Probes

	branchMu     sync.RWMutex
	baseBranch   string
	activeBranch string

	warmupMu     sync.Mutex
	warmupCtx    context.Context
	warmupCancel context.CancelFunc
	warmupWG     sync.WaitGroup

	coordOnce        sync.Once
	coordService     *coordination.Services
	port             string
	workspace        workspace.Service
	researchOverride atomic.Pointer[research.Client]
}

var (
	dirStateMu sync.Mutex
	dirOwners  = map[string]testing.TB{}
	dirDBs     = map[string]*pgxpool.Pool{}
	lastDeskTB testing.TB
)

func requireDeskPostgres(t testing.TB) {
	t.Helper()
	desktest.RequirePG(t)
	dirStateMu.Lock()
	lastDeskTB = t
	dirStateMu.Unlock()
}

func newTempDeskDir(t testing.TB, prefix string) string {
	t.Helper()
	dir := desktest.TempDeskDir(t, prefix)
	dirStateMu.Lock()
	dirOwners[dir] = t
	dirStateMu.Unlock()
	t.Cleanup(func() {
		dirStateMu.Lock()
		delete(dirOwners, dir)
		delete(dirDBs, dir)
		dirStateMu.Unlock()
	})
	return dir
}

func initTestGitRepo(t testing.TB) string {
	t.Helper()
	return desktest.InitGitRepo(t)
}

func cleanupRunnerWorktree(repoPath, wtPath, branch string) {
	deskruntime.CleanupRunnerWorktree(repoPath, wtPath, branch)
}

func runnerGitEnv() []string { return deskruntime.RunnerGitEnv() }

func credentials(a *App) *auth.Credentials {
	a.creds.EnsureAuth(a.authRoot)
	return &a.creds
}

func (a *App) OperatorToken() string  { return credentials(a).OperatorToken() }
func (a *App) ConnectorToken() string { return credentials(a).ConnectorToken() }
func (a *App) ListenPort() string     { return a.port }

func (a *App) Close() {
	if a == nil {
		return
	}
	a.coordination().BeginClose()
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
	pool, fresh, ownerT, err := openOrReuseDirPool(root)
	if err != nil {
		return nil, err
	}
	a := &App{
		db:           pool,
		project:      repo.Key,
		authRoot:     root,
		repos:        map[string]gitcheck.Repository{repo.Key: repo},
		baseBranch:   repo.Branch,
		activeBranch: repo.Branch,
	}
	a.warmupCtx, a.warmupCancel = context.WithCancel(context.Background())
	credentials(a)
	a.stream.Ensure()
	if fresh {
		if err := bindTestProject(ctx, ownerT, pool, repo.Key); err != nil {
			return nil, err
		}
	}
	if err := reconcileReservedCommands(a, ctx); err != nil {
		return nil, err
	}
	return a, nil
}

func openOrReuseDirPool(root string) (*pgxpool.Pool, bool, testing.TB, error) {
	dirStateMu.Lock()
	defer dirStateMu.Unlock()
	if pool, ok := dirDBs[root]; ok {
		return pool, false, dirOwners[root], nil
	}
	ownerT := dirOwners[root]
	if ownerT == nil {
		ownerT = lastDeskTB
	}
	if ownerT == nil {
		return nil, false, nil, fmt.Errorf("no test owner registered for data dir %q", root)
	}
	_, pool := pgSuite.Database(ownerT, desktest.Project)
	dirDBs[root] = pool
	dirOwners[root] = ownerT
	return pool, true, ownerT, nil
}

func bindTestProject(ctx context.Context, t testing.TB, pool *pgxpool.Pool, project string) error {
	return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, desktest.ReadDeskSQL(t, "sql/migrations/013_create_desk_project.sql")); err != nil {
			return err
		}
		if err := dbgen.New(tx).InsertDeskProject(ctx, project); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, desktest.ReadDeskSQL(t, "sql/migrations/014_alter_desk_project_ids.sql")); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, desktest.ReadDeskSQL(t, "sql/migrations/extra/032_project_branches.sql"))
		return err
	})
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

func (a *App) activeBranchName() string {
	a.branchMu.RLock()
	defer a.branchMu.RUnlock()
	if a.activeBranch != "" {
		return a.activeBranch
	}
	if repo, ok := a.repos[a.project]; ok {
		return repo.Branch
	}
	return "main"
}

func (a *App) activeRepo() (gitcheck.Repository, bool) {
	repo, ok := a.repos[a.project]
	if !ok {
		return gitcheck.Repository{}, false
	}
	if b := a.activeBranchName(); b != "" {
		repo.Branch = b
	}
	return repo, true
}

func (a *App) repoForBranch(key, branch string) (gitcheck.Repository, bool) {
	repo, ok := a.repos[key]
	if !ok {
		return gitcheck.Repository{}, false
	}
	if strings.TrimSpace(branch) != "" {
		repo.Branch = strings.TrimSpace(branch)
	} else if b := a.activeBranchName(); b != "" {
		repo.Branch = b
	}
	return repo, true
}

func (a *App) loadActivePolicy() reviewpolicy.RiskPolicy {
	if a == nil || a.project == "" {
		return reviewpolicy.DefaultRiskPolicy()
	}
	repo, ok := a.activeRepo()
	if !ok || strings.TrimSpace(repo.Path) == "" {
		return reviewpolicy.DefaultRiskPolicy()
	}
	return reviewpolicy.LoadRepoPolicy(repo.Path)
}

type branchMirror struct{ app *App }

func branchesFor(a *App) *branchMirror { return &branchMirror{app: a} }

func (b *branchMirror) BaseBranch() string {
	b.app.branchMu.RLock()
	defer b.app.branchMu.RUnlock()
	if b.app.baseBranch != "" {
		return b.app.baseBranch
	}
	if repo, ok := b.app.repos[b.app.project]; ok {
		return repo.Branch
	}
	return "main"
}

func (b *branchMirror) SetBranchMirror(base, active string) {
	b.app.branchMu.Lock()
	b.app.baseBranch = strings.TrimSpace(base)
	b.app.activeBranch = strings.TrimSpace(active)
	b.app.branchMu.Unlock()
}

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
	return reconcileReservedCommands(d.app, ctx)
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
	return &transaction.Services{
		DB: a.db, Project: a.project, Repos: a.repos, StateQuery: stateQuery,
		BranchResolver:       testCoordDeps{app: a},
		Events:               &a.stream,
		SchedulePostCommitA4: func(c transaction.AutoCandidate) { a.coordination().AutonomyEngine().SchedulePostCommitA4(c) },
	}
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
			Actions: coordination.Actions{
				ActionExecutor: deps,
				RunnerControl:  deps,
			},
			MergeService: deps,
			Host: coordination.Host{
				WarmupCtx:     wCtx,
				EventStream:   &a.stream,
				RuntimeHost:   a,
				OperatorTopic: sseTopicOperator,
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
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	perTask := revision.PerTask(c)
	var preflight *transaction.ActionPreflight
	if perTask && (c.Action == "start" || c.Action == "submit") {
		pf, err := a.transactions().PreflightAction(ctx, c)
		if err != nil && errors.Is(err, stale) && c.Rev >= 1 {
			q := dbgen.New(a.db)
			if err = revision.CheckSnapshot(ctx, q, c); err == nil {
				if c.Action == "start" {
					pf, err = a.transactions().PreflightStart(ctx, q, c)
				} else {
					pf, err = a.transactions().PreflightSubmit(ctx, q, c)
				}
			}
		}
		if err != nil {
			return transaction.Result{}, err
		}
		preflight = pf
		ctx = transaction.WithActionPreflight(ctx, preflight)
	}
	var preLockTasks []string
	if !perTask {
		preLockTasks = resolvePreLockTaskIDs(a, ctx, c)
	}
	var result transaction.Result
	var nextRev int64
	err := pgx.BeginFunc(ctx, a.db, func(tx pgx.Tx) error {
		repo := a.project
		if repo == "" && preflight != nil {
			repo = preflight.Repository()
		}
		locked, err := revision.Acquire(ctx, tx, c, preLockTasks, repo)
		if err != nil {
			return err
		}
		var changedTasks []string
		result.Task, err = a.transactions().NewWork(ctx, tx).Apply(c, &result, &changedTasks)
		if err != nil {
			return err
		}
		nextRev, err = locked.Advance(ctx, result.Task, changedTasks)
		return err
	})
	if err == nil {
		result.Rev = nextRev
		a.stream.Publish(StreamEvent{
			Rev: nextRev, Kind: eventKindForAction(c.Action),
			Task: result.Task, Letter: result.Letter, Request: result.Request, Private: result.Private,
		})
	}
	return result, err
}

func eventKindForAction(act string) string {
	switch act {
	case "receive", "ask", "critical", "note", "request_sync":
		return "mail"
	case "answer", "take", "link", "dismiss", "decide_critical", "decide", "approve", "return", "plan", "submit":
		return "decision"
	case "verify":
		return "git"
	default:
		return "revision"
	}
}
