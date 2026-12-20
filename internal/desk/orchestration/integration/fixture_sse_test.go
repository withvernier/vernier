package integration_test

import (
	"context"
	"errors"
	"net/http"
	"os"

	"vernier/internal/desk/completion"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/desktest"
	"vernier/internal/desk/desktest/harness"
	"vernier/internal/desk/events"
	"vernier/internal/desk/project"
	"vernier/internal/gitcheck"
	"vernier/internal/schedule"
)

type StreamEvent = events.StreamEvent

func (a *App) ShutdownEvents(ctx context.Context) error { return a.stream.Shutdown(ctx) }

func (a *App) handleEvents(w http.ResponseWriter, r *http.Request) {
	harness.HandleEvents(a.db, &a.stream, internalAPIErrorMessage)(w, r)
}

func OpenProject(ctx context.Context, root, repoPath, branch string) (*App, error) {
	if repoPath == "" {
		return nil, errors.New("для проекта нужен -repo")
	}
	pool, reused, tb, err := pools.OpenOrReuseDir(&pgSuite, root, desktest.Project)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return nil, err
	}
	repo, err := gitcheck.Open(ctx, repoPath, branch)
	if err != nil {
		return nil, err
	}
	a := &App{
		db: pool, project: repo.Key, repos: map[string]gitcheck.Repository{repo.Key: repo},
		authRoot: root, stateQuery: pools.StateQuery(), facts: completion.NewStore(),
	}
	a.base().Credentials()
	var binding project.Binding
	if !reused {
		binding, err = harness.BindProject(ctx, tb, pool, repo)
	} else {
		binding, err = project.LoadBinding(ctx, dbgen.New(pool), a.project, repo.Branch)
	}
	if err != nil {
		return nil, err
	}
	a.base().SetBranchMirror(binding.BaseBranch, binding.ActiveBranch)
	if err := a.mergeService().ReconcileMerges(ctx); err != nil {
		return nil, err
	}
	a.stream.Ensure()
	return a, nil
}

type coordinationBridge struct{ app *App }

type scheduleEngine struct{ app *App }

func (a *App) coordination() coordinationBridge         { return coordinationBridge{app: a} }
func (coordinationBridge) StopCoordinatorChief()        {}
func (coordinationBridge) StopCoordinatorIntake()       {}
func (coordinationBridge) StopCoordinator()             {}
func (c coordinationBridge) CoordinatorEngine() scheduleEngine { return scheduleEngine{app: c.app} }

func (e scheduleEngine) BuildScheduleSnapshot(ctx context.Context) (schedule.Snapshot, schedule.Report, error) {
	return e.app.base().BuildScheduleSnapshot(ctx)
}
