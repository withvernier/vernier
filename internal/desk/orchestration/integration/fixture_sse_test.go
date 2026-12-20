package integration_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"time"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/completion"
	"vernier/internal/desk/coord"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/desktest"
	"vernier/internal/desk/events"
	"vernier/internal/desk/project"
	"vernier/internal/gitcheck"
	"vernier/internal/schedule"
)

type StreamEvent = events.StreamEvent

func (a *App) ShutdownEvents(ctx context.Context) error {
	return a.stream.Shutdown(ctx)
}

func (a *App) handleEvents(w http.ResponseWriter, r *http.Request) {
	p := deskkit.PrincipalFromContext(r.Context())
	topic := ""
	switch p.Role {
	case deskkit.RoleOperator:
		topic = events.SseTopicOperator
	case deskkit.RoleAgent:
		topic = events.SseTopicAgent
	default:
		deskkit.WriteSecurityError(w, r, http.StatusForbidden, "Недостаточно прав для подключения к потоку событий.")
		return
	}
	broker := a.stream.Ensure()
	if a.db != nil {
		qCtx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		rev, err := dbgen.New(a.db).GetDeskRev(qCtx)
		cancel()
		if err != nil {
			deskkit.WriteSecurityError(w, r, http.StatusInternalServerError, internalAPIErrorMessage)
			return
		}
		broker.ObserveRev(rev)
	}
	broker.ServeTopic(w, r, topic)
}

func OpenProject(ctx context.Context, root, repoPath, branch string) (*App, error) {
	if repoPath == "" {
		return nil, errors.New("для проекта нужен -repo")
	}
	pool, tb, sq, reused, err := acquireOpenPool(root, desktest.Project)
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
		db:         pool,
		project:    repo.Key,
		repos:      map[string]gitcheck.Repository{repo.Key: repo},
		authRoot:   root,
		stateQuery: sq,
		facts:      completion.NewStore(),
	}
	a.auth.EnsureAuth(a.authRoot)
	if err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if !reused {
			for _, sqlName := range []string{
				"sql/migrations/013_create_desk_project.sql",
				"sql/migrations/014_alter_desk_project_ids.sql",
				"sql/migrations/extra/032_project_branches.sql",
			} {
				if _, err := tx.Exec(ctx, desktest.ReadDeskSQL(tb, sqlName)); err != nil {
					return err
				}
			}
			if err := dbgen.New(tx).InsertDeskProject(ctx, a.project); err != nil {
				return err
			}
		}
		binding, err := project.LoadBinding(ctx, dbgen.New(tx), a.project, repo.Branch)
		if err != nil {
			return err
		}
		a.baseBranch = binding.BaseBranch
		a.activeBranch = binding.ActiveBranch
		return nil
	}); err != nil {
		return nil, err
	}
	if err := a.mergeService().ReconcileMerges(ctx); err != nil {
		return nil, err
	}
	a.stream.Ensure()
	return a, nil
}

type coordinationBridge struct{ app *App }

type scheduleEngine struct{ app *App }

func (a *App) coordination() coordinationBridge { return coordinationBridge{app: a} }

func (coordinationBridge) StopCoordinatorChief()  {}
func (coordinationBridge) StopCoordinatorIntake() {}
func (coordinationBridge) StopCoordinator()       {}

func (c coordinationBridge) CoordinatorEngine() scheduleEngine { return scheduleEngine{app: c.app} }

func (e scheduleEngine) BuildScheduleSnapshot(ctx context.Context) (schedule.Snapshot, schedule.Report, error) {
	var rawState json.RawMessage
	if err := e.app.db.QueryRow(ctx, e.app.stateQuery).Scan(&rawState); err != nil {
		return schedule.Snapshot{}, schedule.Report{}, fmt.Errorf("read desk state: %w", err)
	}
	repos := make(map[string]schedule.Repo, len(e.app.repos))
	for k, r := range e.app.repos {
		repos[k] = schedule.Repo{Path: r.Path, Branch: r.Branch}
	}
	snap, err := schedule.DecodeSnapshot(rawState, repos)
	if err != nil {
		return schedule.Snapshot{}, schedule.Report{}, err
	}
	if activeBranch := e.app.activeBranchName(); activeBranch != "" {
		snap.ActiveBranch = activeBranch
	}
	coord.ApplyPriorities(&snap, nil)
	snap.LoadRepoDerivedPaths(ctx)
	report := schedule.Build(ctx, snap, "", schedule.Options{})
	if report.Failure != nil {
		return snap, report, report.Failure
	}
	return snap, report, nil
}
