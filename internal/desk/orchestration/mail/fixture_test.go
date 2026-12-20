package mail_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"vernier/internal/desk/core/action"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/desktest"
	"vernier/internal/desk/desktest/harness"
	"vernier/internal/desk/orchestration/mail"
	"vernier/internal/desk/reviewpolicy"
	"vernier/internal/desk/transaction"
	"vernier/internal/gitcheck"
	"vernier/internal/openspec"
)

type (
	Command          = action.Command
	Criteria         = action.Criteria
	QuestionImpact   = action.QuestionImpact
	DecisionUnblocks = mail.DecisionUnblocks
	OptionUnblocks   = mail.OptionUnblocks
	UnblockedTask    = mail.UnblockedTask
	StateSnapshot    = mail.StateSnapshot
)

const (
	testHost = desktest.TestHost
	origin   = desktest.Origin
)

var stateQuery string

type noopPlanWarnings struct{}

func (noopPlanWarnings) ProposalPlanMergeWarnings(action.Command) []openspec.PlanPreflightWarning {
	return nil
}
func (noopPlanWarnings) ApprovedPlanMergeWarnings(context.Context, string, int64) []openspec.PlanPreflightWarning {
	return nil
}
func (noopPlanWarnings) CurrentPlanMergeWarnings(context.Context, string, int64) []openspec.PlanPreflightWarning {
	return nil
}

type App struct {
	db      *pgxpool.Pool
	project string
	repos   map[string]gitcheck.Repository
	h       *harness.Base
}

func (a *App) base() *harness.Base {
	if a.h == nil {
		a.h = &harness.Base{}
	}
	a.h.Sync(a.db, a.project, a.repos, "", stateQuery, nil, nil)
	return a.h
}

func (a *App) transactions() *transaction.Services {
	return a.base().Transactions(harness.TxOptions{DefaultPolicy: true})
}

func (a *App) change(ctx context.Context, c Command) (transaction.Result, error) {
	return a.base().Change(ctx, a.transactions(), c, harness.ChangeOptions{})
}

type testMailAdapter struct {
	app *App
	b   *harness.Base
}

func (m testMailAdapter) Revision(ctx context.Context) (int64, error) {
	return dbgen.New(m.app.db).GetDeskRev(ctx)
}
func (m testMailAdapter) Execute(ctx context.Context, actor, id string, payload, body Command) (transaction.Result, error) {
	return m.b.ExecuteIdempotentAction(ctx, actor, id, payload, func() (transaction.Result, bool, error) {
		res, err := m.app.change(ctx, body)
		return res, false, err
	})
}
func (m testMailAdapter) Lookup(ctx context.Context, id string) (any, string, error) {
	rec, err := m.b.Commands().GetCommandRecord(ctx, id)
	return rec, rec.Actor, err
}
func (testMailAdapter) PlanWarnings() mail.PlanWarnings        { return noopPlanWarnings{} }
func (testMailAdapter) HasRequiredChecks(action.Criteria) bool { return false }
func (m testMailAdapter) ReadRawState(ctx context.Context) (json.RawMessage, error) {
	return m.b.ReadRawState(ctx)
}
func (m testMailAdapter) Metadata(context.Context) StateSnapshot {
	return StateSnapshot{Project: m.app.project, Repos: m.app.repos, BaseBranch: "main", ActiveBranch: "main"}
}
func (testMailAdapter) Integrations(context.Context, json.RawMessage) []gitcheck.Integration {
	return nil
}
func (testMailAdapter) RiskPolicy() reviewpolicy.RiskPolicy { return reviewpolicy.DefaultRiskPolicy() }
func (testMailAdapter) FilterAgent(raw json.RawMessage) (json.RawMessage, error) {
	return harness.FilterStateForAgent(raw)
}
func (testMailAdapter) AnnotatePriorities(raw json.RawMessage) (json.RawMessage, error) {
	return raw, nil
}
func (testMailAdapter) AnnotateMergeWarnings(raw json.RawMessage, _ map[string]gitcheck.Repository) (json.RawMessage, error) {
	return raw, nil
}

func (a *App) Handler(host string) http.Handler {
	b := a.base()
	creds := b.Credentials()
	r, api := harness.NewHumaRouter("Vernier Mail Test", "", harness.SecurityMiddleware(harness.SecurityOptions{
		Host: host, Creds: creds, Permissive: true,
	}))
	adapter := testMailAdapter{app: a, b: b}
	handlers := mail.API[any]{
		AgentActions: map[string]bool{"receive": true, "ask": true, "critical": true, "plan": true, "start": true, "submit": true},
		Commands:     adapter,
		State:        mail.State{Source: adapter, Enricher: adapter},
	}
	handlers.Register(api)
	harness.RegisterRootCookie(r, creds, host)
	return r
}

func attachOperatorSession(req *http.Request, h http.Handler, host string) {
	harness.AttachOperatorSession(req, h, host)
}

func postFeature(h http.Handler, cmd Command) *httptest.ResponseRecorder {
	return harness.PostFeature(h, cmd)
}

func acceptedAction(t *testing.T, rec *httptest.ResponseRecorder) transaction.Result {
	t.Helper()
	res, err := harness.DecodeActionResult(rec)
	if err != nil {
		t.Fatal(err)
	}
	return res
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

type projectFixture struct {
	client
	app *App
	git func(...string) string
}

func newProjectFixture(t *testing.T) *projectFixture {
	t.Helper()
	repoDir := desktest.InitGitRepo(t)
	desktest.RunGit(t, repoDir, "commit", "--allow-empty", "-m", "test: baseline")
	desktest.RunGit(t, repoDir, "switch", "-c", "feat/one")
	repo, err := gitcheck.Open(t.Context(), repoDir, "main")
	if err != nil {
		t.Fatal(err)
	}
	b := harness.NewBase(t, &pgSuite, "", repo, nil)
	stateQuery = b.StateQuery
	if _, err := b.DB.Exec(t.Context(), `INSERT INTO ctx_next.desk_project(id, repo, branch) VALUES (1, $1, 'main') ON CONFLICT (id) DO UPDATE SET repo=$1, branch='main'`, repo.Key); err != nil {
		if !strings.Contains(err.Error(), "desk_project") {
			t.Fatal(err)
		}
	}
	a := &App{db: b.DB, project: b.Project, repos: b.Repos, h: b}
	h := a.Handler(testHost)
	f := &projectFixture{
		client: client{Client: harness.Client{Handler: h, StrictDiff: true}, handler: h},
		app:    a,
		git: func(args ...string) string {
			t.Helper()
			return desktest.RunGit(t, repoDir, args...)
		},
	}
	f.read(t)
	return f
}
