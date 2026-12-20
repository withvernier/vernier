package integration_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"vernier/internal/desk/artifacts"
	"vernier/internal/desk/auth"
	"vernier/internal/desk/commands"
	"vernier/internal/desk/completion"
	"vernier/internal/desk/core/revision"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/desktest"
	"vernier/internal/desk/events"
	"vernier/internal/desk/knowledge"
	"vernier/internal/desk/merge"
	"vernier/internal/desk/mergediag"
	"vernier/internal/desk/orchestration/integration"
	"vernier/internal/desk/project"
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
	closeOnce    sync.Once
	db           *pgxpool.Pool
	project      string
	repos        map[string]gitcheck.Repository
	merges       mergeWorker
	stream       events.Hub
	auth         auth.Credentials
	authRoot     string
	stateQuery   string
	baseBranch   string
	activeBranch string
	facts        *completion.Store
	catalog      knowledge.Cache
	jira         *jira.Client
}

func (a *App) Close() {
	a.closeOnce.Do(func() {
		a.merges.close()
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = a.stream.Shutdown(ctx)
		cancel()
	})
}

func (a *App) OperatorToken() string {
	a.auth.EnsureAuth(a.authRoot)
	return a.auth.OperatorToken()
}

func (a *App) ConnectorToken() string {
	a.auth.EnsureAuth(a.authRoot)
	return a.auth.ConnectorToken()
}

func (a *App) activeBranchName() string {
	if strings.TrimSpace(a.activeBranch) != "" {
		return a.activeBranch
	}
	if repo, ok := a.repos[a.project]; ok {
		return repo.Branch
	}
	return ""
}

func (a *App) baseBranchName() string {
	if strings.TrimSpace(a.baseBranch) != "" {
		return a.baseBranch
	}
	if repo, ok := a.repos[a.project]; ok {
		return repo.Branch
	}
	return ""
}

func (a *App) primaryRepo() (gitcheck.Repository, bool) {
	if a == nil || a.project == "" {
		return gitcheck.Repository{}, false
	}
	r, ok := a.repos[a.project]
	return r, ok
}

func (a *App) activeRepo() (gitcheck.Repository, bool) {
	r, ok := a.primaryRepo()
	if !ok {
		return gitcheck.Repository{}, false
	}
	if b := a.activeBranchName(); b != "" {
		r.Branch = b
	}
	return r, true
}

func (a *App) repoForBranch(repoKey, branch string) (gitcheck.Repository, bool) {
	if a == nil {
		return gitcheck.Repository{}, false
	}
	r, ok := a.repos[repoKey]
	if !ok {
		return gitcheck.Repository{}, false
	}
	if b := strings.TrimSpace(branch); b != "" {
		r.Branch = b
	}
	return r, true
}

func (a *App) loadActivePolicy() reviewpolicy.RiskPolicy {
	repo, ok := a.activeRepo()
	if !ok {
		return reviewpolicy.DefaultRiskPolicy()
	}
	return reviewpolicy.LoadRepoPolicy(repo.Path)
}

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

func commandsFor(a *App) *commands.Store { return &commands.Store{DB: a.db} }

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
		DB:         a.db,
		StateQuery: a.stateQuery,
		Worker:     &a.merges.Worker,
		Repositories: integration.Repositories{
			Project:        a.project,
			Repos:          a.repos,
			BranchResolver: deps,
			StopBranch:     func(string) {},
		},
		Observation: integration.Observation{
			DeliveryObserver: deps,
			SearchObserver:   deps,
			Events:           &a.stream,
			CheckNoSecrets:   transaction.CheckNoSecrets,
			ListClaims:       a.listClaims,
		},
		Commands: integration.Commands{
			ReservedStatus:    commands.CommandStatusReserved,
			UncertainStatus:   commands.CommandStatusUncertain,
			MergeCommandStore: deps,
		},
		ExtractProposalPlanDraft: transaction.ExtractProposalPlanDraft,
	}
}

func (a *App) transactions() *transaction.Services {
	deps := testIntegrationDeps{app: a}
	return &transaction.Services{
		DB:             a.db,
		Project:        a.project,
		Repos:          a.repos,
		StateQuery:     a.stateQuery,
		Jira:           a.jira,
		BranchResolver: deps,
		Events:         &a.stream,
		Merges:         deps,
	}
}

func (a *App) WatchGit(ctx context.Context) { a.mergeService().WatchGit(ctx) }

func integrationSuite(ctx context.Context, repo gitcheck.Repository, plan gitcheck.Integration, data json.RawMessage) (merge.Suite, error) {
	return integration.IntegrationSuite(ctx, repo, plan, data)
}

func isolateMergeHome(t *testing.T) string {
	t.Helper()
	return desktest.IsolateMergeHome(t)
}

func validEvalScenarioReport(sha, tree string) string {
	return desktest.ValidEvalScenarioReport(sha, tree)
}

func resolvePreLockTaskIDs(a *App, ctx context.Context, c Command) []string {
	seen := make(map[string]struct{})
	var ids []string
	add := func(id string) {
		id = strings.TrimSpace(id)
		if !deskkit.IsUUID(id) {
			return
		}
		if _, dup := seen[id]; dup {
			return
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	q := dbgen.New(a.db)
	addRef := func(ref string) {
		ref = strings.TrimSpace(ref)
		if deskkit.IsUUID(ref) {
			add(ref)
			return
		}
		upper := strings.ToUpper(ref)
		if numStr, ok := strings.CutPrefix(upper, "VRN-"); ok {
			if num, err := strconv.Atoi(numStr); err == nil && num > 0 {
				n32 := int32(num)
				if id, err := q.SubmitGetTaskIDByNumber(ctx, &n32); err == nil {
					add(id)
				}
			}
		}
	}
	if task := strings.TrimSpace(c.Task); deskkit.IsUUID(task) {
		add(task)
	}
	switch c.Action {
	case "approve", "return":
		if c.ID > 0 {
			if id, err := q.SubmitGetInboxTaskID(ctx, c.ID); err == nil {
				add(id)
			}
		}
	case "return_merge":
		addRef(c.Task)
		if c.ID > 0 {
			if rows, err := q.RecheckListApprovedReviewRequests(ctx, []int64{c.ID}); err == nil {
				for _, row := range rows {
					add(row.TaskID)
				}
			}
		}
		if len(ids) == 0 && strings.TrimSpace(c.SHA) != "" {
			for _, taskID := range a.mergeService().ResolveReturnMergeSHATaskIDs(ctx, q, c.Repo, c.SHA) {
				add(taskID)
			}
		}
	}
	slices.Sort(ids)
	return ids
}

func (a *App) change(ctx context.Context, c Command) (transaction.Result, error) {
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	if c.Action == "return_merge" {
		unlock, err := a.mergeService().GuardMergeReturn(ctx)
		if err != nil {
			return transaction.Result{}, err
		}
		defer unlock()
	}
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
		kind := "revision"
		switch c.Action {
		case "receive", "ask", "critical", "note", "request_sync":
			kind = "mail"
		case "answer", "take", "link", "dismiss", "decide_critical", "decide", "approve", "return", "return_merge", "plan", "submit":
			kind = "decision"
		case "verify":
			kind = "git"
		}
		a.stream.Publish(events.StreamEvent{Rev: nextRev, Kind: kind, Task: result.Task, Letter: result.Letter, Request: result.Request, Private: result.Private})
	}
	return result, err
}

func featureProject(t *testing.T, server string) *App {
	t.Helper()
	root := desktest.TempDeskDir(t, "ctx-int-")
	t.Setenv("HOME", root)
	t.Setenv("VRN_OV_URL", "")
	t.Setenv("VRN_JIRA_URL", server)
	t.Setenv("VRN_JIRA_TOKEN", "")
	var jiraClient *jira.Client
	if server != "" {
		t.Setenv("VRN_JIRA_TOKEN", "test-only")
		var err error
		jiraClient, err = jira.FromEnv()
		if err != nil {
			t.Fatal(err)
		}
	}
	repoPath := filepath.Join(root, "empty")
	cmd := exec.Command("git", "init", "-b", "main", "--template=", repoPath)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + root, "GIT_CONFIG_NOSYSTEM=1"}
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	repo, err := gitcheck.Open(t.Context(), repoPath, "main")
	if err != nil {
		t.Fatal(err)
	}
	_, pool := pgSuite.Database(t, desktest.Project)
	a := &App{
		db:         pool,
		project:    repo.Key,
		repos:      map[string]gitcheck.Repository{repo.Key: repo},
		authRoot:   filepath.Join(root, "desk"),
		stateQuery: desktest.ReadDeskSQL(t, "state.sql"),
		facts:      completion.NewStore(),
		jira:       jiraClient,
	}
	if err := os.MkdirAll(a.authRoot, 0700); err != nil {
		t.Fatal(err)
	}
	a.auth.EnsureAuth(a.authRoot)
	ctx := t.Context()
	if err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		for _, sqlName := range []string{
			"sql/migrations/013_create_desk_project.sql",
			"sql/migrations/014_alter_desk_project_ids.sql",
			"sql/migrations/extra/032_project_branches.sql",
		} {
			if _, err := tx.Exec(ctx, desktest.ReadDeskSQL(t, sqlName)); err != nil {
				return err
			}
		}
		q := dbgen.New(tx)
		if err := q.InsertDeskProject(ctx, a.project); err != nil {
			return err
		}
		binding, err := project.LoadBinding(ctx, q, a.project, repo.Branch)
		if err != nil {
			return err
		}
		a.baseBranch = binding.BaseBranch
		a.activeBranch = binding.ActiveBranch
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := a.mergeService().ReconcileMerges(ctx); err != nil {
		t.Fatal(err)
	}
	a.stream.Ensure()
	t.Cleanup(func() { a.Close() })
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
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		git("add", "--", name)
	}
	git("commit", "-m", "configure SQL generation")
}
