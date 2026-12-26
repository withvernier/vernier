package delivery_test

import (
	"context"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pressly/goose/v3"

	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/desktest"
	"vernier/internal/desk/desktest/harness"
	"vernier/internal/desk/integrations"
	"vernier/internal/desk/orchestration/delivery"
	"vernier/internal/desk/transaction"
	"vernier/internal/gitcheck"
)

type (
	Command  = transaction.Command
	Criteria = transaction.Criteria
)

const (
	testHost                  = desktest.TestHost
	origin                    = desktest.Origin
	operatorSessionCookieName = desktest.OperatorCookieName
)

var (
	mustExec   = desktest.MustExec
	stateQuery string
	prMergeMu  sync.Mutex
	pools      harness.PoolRegistry
)

type App struct {
	db         *pgxpool.Pool
	authRoot   string
	project    string
	repos      map[string]gitcheck.Repository
	jira       deskkit.CommentPublisher
	facts      atomic.Pointer[delivery.CompletionFactsStore]
	prPush     atomic.Pointer[integrations.PushFunc]
	prProvider atomic.Pointer[integrations.ProviderConfig]
	indexMu    sync.Mutex
	h          harness.Base
}

func (a *App) base() *harness.Base {
	a.h.Sync(a.db, a.project, a.repos, a.authRoot, stateQuery, deskkit.NormalizeCommentPublisher(a.jira), nil)
	return &a.h
}

func (a *App) OperatorToken() string  { return a.base().OperatorToken() }
func (a *App) ConnectorToken() string { return a.base().ConnectorToken() }
func (a *App) Close()                 {}

type migrationRunner struct{ db *pgxpool.Pool }

func migrationsFor(a *App) migrationRunner { return migrationRunner{db: a.db} }

func (m migrationRunner) migrateWithTrace(ctx context.Context) ([]*goose.MigrationResult, []string, error) {
	return pools.MigrateTempPool(ctx, m.db)
}

func initTempPGPool(t *testing.T, prefix string) (*pgxpool.Pool, string) {
	t.Helper()
	if stateQuery == "" {
		stateQuery = desktest.ReadDeskSQL(t, "state.sql")
	}
	pool, name := pools.TempPool(t, &pgSuite, desktest.Project)
	if prefix == "ctx-pr-mig033-" {
		mustExec(t, t.Context(), pool, "DROP TABLE IF EXISTS ctx_next.pr_delivery_tasks")
		mustExec(t, t.Context(), pool, "DELETE FROM ctx_next.desk_extra_migrations WHERE version_id = 33")
	}
	return pool, name
}

type branchMirrorHandle struct{ app *App }

func branchesFor(a *App) branchMirrorHandle { return branchMirrorHandle{app: a} }

func (b branchMirrorHandle) SetBranchMirror(base, active string) {
	b.app.base().SetBranchMirror(base, active)
}

func (a *App) baseBranchName() string   { return a.base().BaseBranch() }
func (a *App) activeBranchName() string { return a.base().ActiveBranch() }

func (a *App) transactions() *transaction.Services {
	return a.base().Transactions(harness.TxOptions{DefaultPolicy: true})
}

func deliveryFor(a *App) *delivery.Service {
	return &delivery.Service{
		DB: a.db, Project: a.project, Repos: a.repos, Jira: deskkit.NormalizeCommentPublisher(a.jira), StateQuery: stateQuery,
		Facts: &a.facts, NewWork: a.transactions().NewWork, Publish: a.base().Hub().Publish,
		BaseBranch: a.baseBranchName, ResolveSearchFact: a.resolveSearchFact,
	}
}

func (a *App) change(ctx context.Context, c Command) (transaction.Result, error) {
	return a.base().Change(ctx, a.transactions(), c, harness.ChangeOptions{
		AfterTx: func(ctx context.Context, res *transaction.Result) {
			if res.Delivery == "pending" {
				res.Delivery = deliveryFor(a).PublishComment(ctx, res.Request)
			}
		},
	})
}

func (a *App) Handler(host string) http.Handler {
	b := a.base()
	creds := b.Credentials()
	r, api := harness.NewHumaRouter("Vernier Delivery Test", "", harness.SecurityMiddleware(harness.SecurityOptions{
		Host: host, Creds: creds, Permissive: true,
	}))
	harness.RegisterCoreAPI(api, harness.CoreAPIOptions{
		Base: b, Change: a.change, Idempotent: true,
	})
	harness.RegisterPRAPI(api, b, func(context.Context, string) (func(), error) {
		prMergeMu.Lock()
		return prMergeMu.Unlock, nil
	}, a.prProvider.Load, a.prPush.Load)
	harness.RegisterRootCookie(r, creds, host)
	return r
}

type client struct {
	harness.Client
	handler http.Handler
}

func (c *client) read(t *testing.T) { t.Helper(); c.Handler = c.handler; c.Read(t) }
func (c *client) post(t *testing.T, cmd Command, want int) string {
	t.Helper()
	c.Handler = c.handler
	return c.Post(t, cmd, want)
}
