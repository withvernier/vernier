package integration_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"vernier/internal/desk/artifacts"
	"vernier/internal/desk/commands"
	"vernier/internal/desk/completion"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/desktest"
	"vernier/internal/desk/desktest/harness"
	"vernier/internal/desk/events"
	"vernier/internal/desk/knowledge"
	"vernier/internal/desk/merge"
	"vernier/internal/desk/mergediag"
	"vernier/internal/desk/orchestration/integration"
	"vernier/internal/desk/reviewpolicy"
	"vernier/internal/desk/transaction"
	"vernier/internal/gitcheck"
	"vernier/internal/jira"
	"vernier/internal/security"
)

const (
	testHost                = desktest.TestHost
	origin                  = desktest.Origin
	stale                   = deskkit.Stale
	internalAPIErrorMessage = deskkit.InternalAPIErrorMessage
	l4CodeMissingCmd        = mergediag.MissingCmd
	l4CodeCheckFailed       = mergediag.CheckFailed
	l4CodeDirtyEval         = mergediag.DirtyEval
	l4ArtifactGroupKey      = integration.ArtifactGroupKey
	oobMailAccount          = integration.OOBMailAccount
	generatedDBPath         = "internal/desk/dbgen/query.sql.go"
	workApplyInsertFailure  = "forced late write failure"
)

type (
	Command                  = transaction.Command
	Criteria                 = transaction.Criteria
	DiffCommentInput         = transaction.DiffCommentInput
	AgentMergeChecksResponse = merge.AgentMergeChecksResponse
	snapshot                 = desktest.Snapshot
	card                     = desktest.Card
)

type mergeWorker struct{ integration.Worker }

func (w *mergeWorker) close() { w.Close() }

type App struct {
	closeOnce  sync.Once
	db         *pgxpool.Pool
	project    string
	repos      map[string]gitcheck.Repository
	merges     mergeWorker
	stream     events.Hub
	authRoot   string
	stateQuery string
	facts      *completion.Store
	catalog    knowledge.Cache
	jira       deskkit.CommentPublisher
	h          *harness.Base
}

func (a *App) base() *harness.Base {
	if a.h == nil {
		a.h = &harness.Base{}
	}
	a.h.Sync(a.db, a.project, a.repos, a.authRoot, a.stateQuery, deskkit.NormalizeCommentPublisher(a.jira), &a.stream)
	return a.h
}

func (a *App) Close() {
	a.closeOnce.Do(func() {
		a.merges.close()
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = a.stream.Shutdown(ctx)
		cancel()
	})
}

func (a *App) OperatorToken() string  { return a.base().OperatorToken() }
func (a *App) ConnectorToken() string { return a.base().ConnectorToken() }

func (a *App) activeBranchName() string                { return a.base().ActiveBranch() }
func (a *App) baseBranchName() string                  { return a.base().BaseBranch() }
func (a *App) primaryRepo() (gitcheck.Repository, bool) { return a.base().PrimaryRepo() }
func (a *App) activeRepo() (gitcheck.Repository, bool)  { return a.base().ActiveRepo() }
func (a *App) repoForBranch(k, b string) (gitcheck.Repository, bool) {
	return a.base().RepoForBranch(k, b)
}
func (a *App) loadActivePolicy() reviewpolicy.RiskPolicy { return a.base().LoadActivePolicy() }

func (a *App) completionStore() *completion.Store {
	if a.facts == nil {
		a.facts = completion.NewStore()
	}
	return a.facts
}

func reviewArtifacts(a *App) *artifacts.Service {
	if a == nil {
		return nil
	}
	return &artifacts.Service{DB: a.db}
}

func commandsFor(a *App) *commands.Store { return a.base().Commands() }

type testIntegrationDeps struct{ app *App }

func (d testIntegrationDeps) ActiveBranch() string                    { return d.app.activeBranchName() }
func (d testIntegrationDeps) BaseBranch() string                      { return d.app.baseBranchName() }
func (d testIntegrationDeps) ActiveRepo() (gitcheck.Repository, bool) { return d.app.activeRepo() }
func (d testIntegrationDeps) PrimaryRepo() (gitcheck.Repository, bool) {
	return d.app.primaryRepo()
}
func (d testIntegrationDeps) RepoForBranch(k, b string) (gitcheck.Repository, bool) {
	return d.app.repoForBranch(k, b)
}
func (d testIntegrationDeps) LoadActivePolicy() reviewpolicy.RiskPolicy { return d.app.loadActivePolicy() }
func (d testIntegrationDeps) CompletionStore() *completion.Store        { return d.app.completionStore() }
func (d testIntegrationDeps) RefreshKnowledge(context.Context) error    { return nil }
func (d testIntegrationDeps) ActiveSearchRepo() (gitcheck.Repository, bool) {
	return gitcheck.Repository{}, false
}
func (d testIntegrationDeps) DefaultFallbackScope() string         { return "" }
func (d testIntegrationDeps) HybridIndex() *knowledge.HybridIndex  { return nil }
func (d testIntegrationDeps) TriggerHybridWarmup()                 {}
func (d testIntegrationDeps) ReadKnowledge(ctx context.Context) (knowledge.KnowledgeResponse, error) {
	return d.app.readKnowledge(ctx)
}
func (d testIntegrationDeps) SyncHybridIndex(context.Context, gitcheck.Repository, string, string) (bool, []knowledge.SearchIssue, error) {
	return false, nil, nil
}
func (d testIntegrationDeps) ReserveMerge(ctx context.Context, actor, id string, input integration.MergeRequest, running bool) (*integration.MergeResponse, error) {
	existing, err := commandsFor(d.app).ReserveCommand(ctx, actor, "git_merge", id, input)
	if err != nil || existing == nil {
		return nil, err
	}
	if existing.Status == commands.CommandStatusReserved && running {
		return &integration.MergeResponse{Pending: true}, nil
	}
	replay, err := commands.ReplayCommand[integration.MergeResponse](existing)
	return &replay, err
}
func (d testIntegrationDeps) RunReservedMerge(ctx context.Context, id string, run func() (integration.MergeResponse, bool, error)) {
	_, _ = commands.RunReserved(ctx, commandsFor(d.app), id, func() (integration.MergeResponse, bool, error) {
		result, applied, err := run()
		return result, applied, deskkit.MapAPIError(err)
	})
}
func (d testIntegrationDeps) ReceiveOOB(ctx context.Context, tx pgx.Tx, msg Command, external string, findings []security.AuditFinding) (int64, error) {
	prov := transaction.ProvenanceInput{
		Channel: "git", SenderKind: "human",
		IngressPrincipalID: oobMailAccount, AuthorPrincipalID: msg.Sender,
		Integrity: "untrusted", Confidentiality: "public",
		AuditFindings: findings, SuggestedTaskID: msg.Task,
	}
	_, id, _, err := d.app.transactions().NewWork(ctx, tx).ReceiveWithProvenance(msg, oobMailAccount, external, prov, true)
	return id, err
}
func (d testIntegrationDeps) ReceiveConflict(ctx context.Context, tx pgx.Tx, msg Command, account, key string) error {
	_, _, err := d.app.transactions().NewWork(ctx, tx).ReceiveID(msg, account, key)
	return err
}
func (d testIntegrationDeps) TriggerMergePrewarm(reason, task string) {
	d.app.mergeService().TriggerMergePrewarm(reason, task)
}
func (d testIntegrationDeps) TryPairAutoMerge(ctx context.Context, repo gitcheck.Repository, finish transaction.PairFinishResponse, branch, sha string) (bool, error) {
	return d.app.mergeService().TryPairAutoMerge(ctx, repo, finish, branch, sha)
}

func (a *App) mergeService() *integration.Service {
	if a == nil {
		return nil
	}
	deps := testIntegrationDeps{app: a}
	return &integration.Service{
		DB: a.db, StateQuery: a.stateQuery, Worker: &a.merges.Worker,
		Repositories: integration.Repositories{
			Project: a.project, Repos: a.repos, BranchResolver: deps, StopBranch: func(string) {},
		},
		Observation: integration.Observation{
			DeliveryObserver: deps, SearchObserver: deps, Events: &a.stream,
			CheckNoSecrets: transaction.CheckNoSecrets, ListClaims: a.listClaims,
		},
		Commands: integration.Commands{
			ReservedStatus: commands.CommandStatusReserved, UncertainStatus: commands.CommandStatusUncertain,
			MergeCommandStore: deps,
		},
		ExtractProposalPlanDraft: transaction.ExtractProposalPlanDraft,
	}
}

func (a *App) transactions() *transaction.Services {
	deps := testIntegrationDeps{app: a}
	return a.base().Transactions(harness.TxOptions{BranchResolver: deps, Merges: deps})
}

func (a *App) WatchGit(ctx context.Context) { a.mergeService().WatchGit(ctx) }

func integrationSuite(ctx context.Context, repo gitcheck.Repository, plan gitcheck.Integration, data json.RawMessage) (merge.Suite, error) {
	return integration.IntegrationSuite(ctx, repo, plan, data)
}

func isolateMergeHome(t *testing.T) string             { t.Helper(); return desktest.IsolateMergeHome(t) }
func validEvalScenarioReport(sha, tree string) string  { return desktest.ValidEvalScenarioReport(sha, tree) }

func (a *App) change(ctx context.Context, c Command) (transaction.Result, error) {
	return a.base().Change(ctx, a.transactions(), c, harness.ChangeOptions{
		PublishEvent: true,
		BeforeTx: func(ctx context.Context, c Command) (func(), error) {
			if c.Action == "return_merge" {
				return a.mergeService().GuardMergeReturn(ctx)
			}
			return nil, nil
		},
		ReturnMergeExtra: func(ctx context.Context, q *dbgen.Queries, repo, sha string) []string {
			return a.mergeService().ResolveReturnMergeSHATaskIDs(ctx, q, repo, sha)
		},
	})
}

func featureProject(t *testing.T, server string) *App {
	t.Helper()
	root, repoPath := harness.PrepareFeatureEnv(t, "ctx-int-", server)
	var jiraClient *jira.Client
	if server != "" {
		var err error
		jiraClient, err = jira.FromEnv()
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := harness.InitBareMainRepo(root, repoPath); err != nil {
		t.Fatal(err)
	}
	repo, err := gitcheck.Open(t.Context(), repoPath, "main")
	if err != nil {
		t.Fatal(err)
	}
	authRoot := filepath.Join(root, "desk")
	if err := os.MkdirAll(authRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	b := harness.NewBase(t, &pgSuite, authRoot, repo, deskkit.NormalizeCommentPublisher(jiraClient))
	binding, err := harness.BindProject(t.Context(), t, b.DB, repo)
	if err != nil {
		t.Fatal(err)
	}
	b.SetBranchMirror(binding.BaseBranch, binding.ActiveBranch)
	a := &App{
		db: b.DB, project: b.Project, repos: b.Repos,
		authRoot: b.AuthRoot, stateQuery: b.StateQuery,
		facts: completion.NewStore(), jira: b.Jira, h: b,
	}
	if err := a.mergeService().ReconcileMerges(t.Context()); err != nil {
		t.Fatal(err)
	}
	a.stream.Ensure()
	t.Cleanup(a.Close)
	return a
}

func rejectWorkApplyInsert(t *testing.T, app *App, table string) func() {
	t.Helper()
	ctx := t.Context()
	name := pgx.Identifier{table}.Sanitize()
	if _, err := app.db.Exec(ctx, `
CREATE FUNCTION test_work_apply_reject_insert() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
	RAISE EXCEPTION 'forced late write failure';
END
$$;
CREATE TRIGGER test_work_apply_reject_insert BEFORE INSERT ON `+name+`
FOR EACH ROW EXECUTE FUNCTION test_work_apply_reject_insert();
`); err != nil {
		t.Fatal(err)
	}
	return func() {
		t.Helper()
		if _, err := app.db.Exec(ctx, "DROP TRIGGER test_work_apply_reject_insert ON "+name); err != nil {
			t.Fatal(err)
		}
	}
}

func requireWorkApplyInsertFailure(t *testing.T, err error) {
	t.Helper()
	var sqlErr *pgconn.PgError
	if !errors.As(err, &sqlErr) || sqlErr.Message != workApplyInsertFailure {
		t.Fatalf("expected injected database failure, got %v", err)
	}
}

func addTestWorktree(t *testing.T, repoPath, branch string) (wtPath, head string) {
	t.Helper()
	wtPath = filepath.Join(t.TempDir(), strings.ReplaceAll(branch, "/", "-"))
	runTestGit(t, repoPath, "worktree", "add", "-b", branch, wtPath, "main")
	if resolved, err := filepath.EvalSymlinks(wtPath); err == nil {
		wtPath = resolved
	}
	return wtPath, runTestGit(t, wtPath, "rev-parse", "HEAD")
}

func commitFileInWorktree(t *testing.T, dir, rel, content, msg string) string {
	t.Helper()
	full := filepath.Join(dir, rel)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	runTestGit(t, dir, "add", "--", rel)
	runTestGit(t, dir, "commit", "-m", msg)
	return runTestGit(t, dir, "rev-parse", "HEAD")
}

func seedDerivedSQLPolicy(t *testing.T, root string, git func(...string) string) {
	t.Helper()
	files := map[string]string{
		".vernier/policy.yaml":          "version: 1\nderived_paths:\n  - paths: [internal/desk/dbgen/]\n    regen: make sqlc\n",
		"Makefile":                      "sqlc:\n\tgo run github.com/sqlc-dev/sqlc/cmd/sqlc@v1.29.0 generate\n",
		"sqlc.yaml":                     "version: '2'\nsql:\n  - engine: postgresql\n    schema: schema.sql\n    queries: query.sql\n    gen:\n      go:\n        package: dbgen\n        out: internal/desk/dbgen\n",
		"schema.sql":                    "CREATE TABLE widgets (id integer PRIMARY KEY);\n",
		"query.sql":                     "-- name: GetWidget :one\nSELECT id FROM widgets WHERE id = $1;\n",
		generatedDBPath:                 "// Code generated by sqlc. DO NOT EDIT.\npackage dbgen\n",
		"internal/desk/dbgen/compat.go": "package dbgen\n",
	}
	for name, content := range files {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		git("add", "--", name)
	}
	git("commit", "-m", "configure SQL generation")
}
