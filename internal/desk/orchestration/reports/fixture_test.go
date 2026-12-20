package reports_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"vernier/internal/desk/desktest"
	"vernier/internal/desk/observability"
	"vernier/internal/desk/orchestration/reports"
	"vernier/skills"
)

const (
	testHost               = desktest.TestHost
	origin                 = desktest.Origin
	FrictionStatusOpen     = observability.FrictionStatusOpen
	FrictionUncorroborated = observability.FrictionUncorroborated
)

var (
	mustExec   = desktest.MustExec
	stateQuery string
)

func currentSkillSHA() string {
	sha, err := skills.SkillSHA256()
	if err != nil {
		return ""
	}
	return sha
}

type App struct {
	db      *pgxpool.Pool
	project string
}

type noopMigrations struct{}

func migrationsFor(*App) noopMigrations               { return noopMigrations{} }
func (noopMigrations) migrate(context.Context) (bool, error) { return true, nil }

func initTempPGPool(t *testing.T, _ string) (*pgxpool.Pool, string) {
	t.Helper()
	if stateQuery == "" {
		stateQuery = desktest.ReadDeskSQL(t, "state.sql")
	}
	name, pool := pgSuite.Database(t, desktest.Project)
	return pool, name
}

func readState(a *App) func(context.Context) (json.RawMessage, error) {
	return func(ctx context.Context) (json.RawMessage, error) {
		var raw json.RawMessage
		err := a.db.QueryRow(ctx, stateQuery).Scan(&raw)
		return raw, err
	}
}

func reportL4Codes() observability.L4Codes {
	return observability.L4Codes{
		MissingCmd: "l4_missing_command", CheckFailed: "l4_check_failed", DirtyEval: "l4_dirty_eval",
	}
}

func reportsFor(a *App) reports.Service {
	if a == nil {
		return reports.New(nil, "", nil, reportL4Codes(), currentSkillSHA)
	}
	return reports.New(a.db, a.project, readState(a), reportL4Codes(), currentSkillSHA)
}

func (a *App) Handler(_ string) http.Handler {
	r := chi.NewRouter()
	r.Get("/metrics", reportsFor(a).Metrics.HandlePrometheus)
	return r
}
