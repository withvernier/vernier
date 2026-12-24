package desk

import (
	"context"
	"encoding/json"
	"time"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/onboarding"
	"vernier/internal/desk/orchestration/coordination"
	"vernier/internal/desk/orchestration/integration"
	"vernier/internal/desk/transaction"
	"vernier/internal/gitcheck"
)

func NewDeskCoordinatorSupervisor(app *App, opts ...CoordinatorSupervisorOption) *DeskCoordinatorSupervisor {
	return coordination.NewDeskCoordinatorSupervisor(app.coordination(), opts...)
}

// StartCoordinator starts the engine and the Desk River workers.
// App.Close joins the workers before closing the database.
func (a *App) StartCoordinator() {
	services := a.coordination()
	engine := services.CoordinatorEngine()
	engine.Start()
	if a.db != nil && a.warmupCtx != nil {
		services.RunBackground(func(ctx context.Context) {
			a.runRiverRuntime(ctx, engine)
		})
	}
}

type CoordinatorSupervisorOption = coordination.CoordinatorSupervisorOption
type DeskCoordinatorSupervisor = coordination.DeskCoordinatorSupervisor

func currentSkillSHA() string { return coordination.CurrentSkillSHA() }

func revertAutoMergeGit(ctx context.Context, repo gitcheck.Repository, head, preMergeSHA, mergedSHA string) (string, error) {
	return coordination.RevertAutoMergeGit(ctx, repo, head, preMergeSHA, mergedSHA)
}

func synchronousIntakeJobBudget(timeout time.Duration) time.Duration {
	return coordination.SynchronousIntakeJobBudget(timeout)
}

type coordinationActions struct{ app *App }

func (c coordinationActions) Change(ctx context.Context, cmd Command) (transaction.Result, error) {
	if cmd.Action == "receive" {
		ctx = transaction.WithDelegatedTaskMessage(ctx)
	}
	return c.app.change(ctx, cmd)
}

func (c coordinationActions) NewWork(ctx context.Context, tx pgx.Tx) transaction.Work {
	return c.app.transactions().NewWork(ctx, tx)
}

func (c coordinationActions) ReconcileReservedCommands(ctx context.Context) error {
	return reconcileReservedCommands(c.app, ctx)
}

type coordinationMerges struct{ app *App }

func (m coordinationMerges) Integrations(ctx context.Context, state json.RawMessage) []gitcheck.Integration {
	return m.app.mergeService().Integrations(ctx, state)
}

func (m coordinationMerges) MergeFromMail(ctx context.Context, r coordination.MergeRequest) (coordination.MergeResult, error) {
	resp, err := m.app.mergeService().MergeFromMail(ctx, integration.MergeRequest{
		Rev: r.Rev, Repo: r.Repo, Source: r.Source, Target: r.Target,
		SHA: r.SHA, TargetHead: r.TargetHead, SyncHead: r.SyncHead,
		UpdateCheckout: r.UpdateCheckout, Confirm: r.Confirm, CleanupWorktree: r.CleanupWorktree,
	})
	return coordination.MergeResult{Mode: resp.Mode, Verified: resp.Verified, MergedSHA: resp.MergedSHA}, err
}

func (m coordinationMerges) RevertAutoMerge(ctx context.Context, target, preMerge, merged string) (string, error) {
	return m.app.mergeService().RevertAutoMerge(ctx, target, preMerge, merged)
}

func (m coordinationMerges) IntegrationSuite(ctx context.Context, repo gitcheck.Repository, plan gitcheck.Integration, state json.RawMessage) error {
	_, err := integrationSuite(ctx, repo, plan, state)
	return err
}

func (a *App) coordination() *coordination.Services {
	if a == nil {
		return nil
	}
	a.coordOnce.Do(func() {
		a.coordService = &coordination.Services{
			Workspace: coordination.Workspace{
				DB: a.db, StateQuery: stateQuery, Project: a.project, AuthRoot: a.authRoot, Repos: a.repos,
				BranchResolver: branchesFor(a),
			},
			Actions: coordination.Actions{
				ActionExecutor: coordinationActions{app: a},
				RunnerControl:  runners(a),
			},
			MergeService: coordinationMerges{app: a},
			Host: coordination.Host{
				WarmupCtx:     a.warmupCtx,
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

func onboardingService(a *App) *onboarding.Service {
	return a.coordination().OnboardingService(a.onboardingProbes)
}
