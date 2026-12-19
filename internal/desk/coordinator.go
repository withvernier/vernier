package desk

import (
	"context"
	"encoding/json"
	"time"

	"github.com/tmaxmax/go-sse"

	"vernier/internal/desk/onboarding"
	"vernier/internal/desk/orchestration/coordination"
	"vernier/internal/desk/orchestration/integration"
	"vernier/internal/gitcheck"
)

func NewDeskCoordinatorSupervisor(app *App, opts ...CoordinatorSupervisorOption) *DeskCoordinatorSupervisor {
	return coordination.NewDeskCoordinatorSupervisor(app.coordination(), opts...)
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

func (a *App) coordination() *coordination.Services {
	if a == nil {
		return nil
	}
	a.coordOnce.Do(func() {
		runner := runners(a)
		branches := branchesFor(a)
		a.coordService = &coordination.Services{
			Workspace: coordination.Workspace{
				DB: a.db, StateQuery: stateQuery, Project: a.project, AuthRoot: a.authRoot, Repos: a.repos,
				ActiveBranch:     branches.ActiveBranch,
				ActiveRepo:       branches.ActiveRepo,
				RepoForBranch:    branches.RepoForBranch,
				LoadActivePolicy: branches.LoadActivePolicy,
			},
			Actions: coordination.Actions{
				Change:                      a.change,
				NewWork:                     a.transactions().NewWork,
				ReconcileReservedCommands:   func(ctx context.Context) error { return reconcileReservedCommands(a, ctx) },
				ResolveRunnerTask:           runner.ResolveRunnerTask,
				StopRunnerWorkRunBestEffort: runner.StopRunnerWorkRunBestEffort,
			},
			Merges: coordination.Merges{
				Integrations: func(ctx context.Context, state json.RawMessage) []gitcheck.Integration {
					return a.mergeService().Integrations(ctx, state)
				},
				MergeFromMail: func(ctx context.Context, r coordination.MergeRequest) (coordination.MergeResult, error) {
					resp, err := a.mergeService().MergeFromMail(ctx, integration.MergeRequest{
						Rev: r.Rev, Repo: r.Repo, Source: r.Source, Target: r.Target,
						SHA: r.SHA, TargetHead: r.TargetHead, SyncHead: r.SyncHead,
						UpdateCheckout: r.UpdateCheckout, Confirm: r.Confirm, CleanupWorktree: r.CleanupWorktree,
					})
					return coordination.MergeResult{Mode: resp.Mode, Verified: resp.Verified}, err
				},
				RevertAutoMerge: func(ctx context.Context, target, preMerge, merged string) (string, error) {
					return a.mergeService().RevertAutoMerge(ctx, target, preMerge, merged)
				},
				IntegrationSuite: func(ctx context.Context, repo gitcheck.Repository, plan gitcheck.Integration, state json.RawMessage) error {
					_, err := integrationSuite(ctx, repo, plan, state)
					return err
				},
			},
			Host: coordination.Host{
				WarmupCtx: a.warmupCtx, PublishEvent: a.stream.Publish, Port: a.ListenPort,
				OperatorToken:  a.OperatorToken,
				ConnectorToken: a.ConnectorToken,
				OperatorTopic:  sseTopicOperator,
				Subscribe:      func(ctx context.Context, sub sse.Subscription) error { return a.stream.Ensure().Subscribe(ctx, sub) },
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
