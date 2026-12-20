package transaction_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"vernier/internal/desk/auth"
	"vernier/internal/desk/commands"
	"vernier/internal/desk/core/planning"
	"vernier/internal/desk/core/revision"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/desktest"
	"vernier/internal/desk/events"
	"vernier/internal/desk/knowledge"
	"vernier/internal/desk/mail"
	"vernier/internal/desk/reviewpolicy"
	"vernier/internal/desk/runtime"
	"vernier/internal/desk/transaction"
	"vernier/internal/gitcheck"
	"vernier/internal/jira"
	"vernier/internal/security"
)

type (
	Command             = transaction.Command
	Criteria            = transaction.Criteria
	DiffCommentInput    = transaction.DiffCommentInput
	HandoffSummary      = transaction.HandoffSummary
	InputRef            = transaction.InputRef
	PartDecision        = transaction.PartDecision
	QuestionImpact      = transaction.QuestionImpact
	SyncRequest         = transaction.SyncRequest
	hookBindingResponse = runtime.HookBindingResponse
	problem             = deskkit.Problem
	StateSnapshot       = stateEnvelope
)

const (
	stale                  = deskkit.Stale
	mailAccount            = "maildir"
	inputCheckKey          = transaction.InputCheckKey
	missingConfirmation    = transaction.MissingConfirmation
	workApplyInsertFailure = "forced late write failure"
	commandStatusReserved  = commands.CommandStatusReserved
	commandStatusSucceeded = commands.CommandStatusSucceeded
	commandStatusFailed    = commands.CommandStatusFailed
	commandStatusUncertain = commands.CommandStatusUncertain
	testHost               = desktest.TestHost
	origin                 = desktest.Origin
	operatorSessionCookie  = auth.OperatorSessionCookieName
)

var ErrTaintBlocked = transaction.ErrTaintBlocked

func mapAPIError(err error) error { return deskkit.MapAPIError(err) }

type noopCoordination struct{}

func (noopCoordination) StopCoordinatorChief()  {}
func (noopCoordination) StopCoordinatorIntake() {}
func (noopCoordination) StopCoordinator()       {}

type App struct {
	db       *pgxpool.Pool
	project  string
	repos    map[string]gitcheck.Repository
	jira     *jira.Client
	stream   events.Hub
	auth     auth.Credentials
	authRoot string
}

func (a *App) Close() {}

func (a *App) credentials() *auth.Credentials {
	a.auth.EnsureAuth(a.authRoot)
	return &a.auth
}

func (a *App) OperatorToken() string          { return a.credentials().OperatorToken() }
func (a *App) ConnectorToken() string         { return a.credentials().ConnectorToken() }
func (a *App) coordination() noopCoordination { return noopCoordination{} }

func (a *App) activeRepo() (gitcheck.Repository, bool) {
	if a.project == "" {
		return gitcheck.Repository{}, false
	}
	repo, ok := a.repos[a.project]
	return repo, ok
}

func (a *App) activeBranch() string {
	if repo, ok := a.activeRepo(); ok && strings.TrimSpace(repo.Branch) != "" {
		return strings.TrimSpace(repo.Branch)
	}
	return "main"
}

func (a *App) repoForBranch(key, branch string) (gitcheck.Repository, bool) {
	repo, ok := a.repos[key]
	if !ok {
		return gitcheck.Repository{}, false
	}
	if b := strings.TrimSpace(branch); b != "" {
		repo.Branch = b
	}
	return repo, true
}

type testTxDeps struct{ app *App }

func (d testTxDeps) ActiveRepo() (gitcheck.Repository, bool) { return d.app.activeRepo() }
func (d testTxDeps) ActiveBranch() string                    { return d.app.activeBranch() }
func (d testTxDeps) RepoForBranch(key, branch string) (gitcheck.Repository, bool) {
	return d.app.repoForBranch(key, branch)
}
func (d testTxDeps) LoadActivePolicy() reviewpolicy.RiskPolicy {
	if repo, ok := d.app.activeRepo(); ok {
		return reviewpolicy.LoadRepoPolicy(repo.Path)
	}
	return reviewpolicy.DefaultRiskPolicy()
}
func (d testTxDeps) TriggerMergePrewarm(string, string) {}
func (d testTxDeps) TryPairAutoMerge(ctx context.Context, repo gitcheck.Repository, finish runtime.PairFinishResponse, _ string, sha string) (bool, error) {
	if err := dbgen.New(d.app.db).PairInsertMergeLog(ctx, dbgen.PairInsertMergeLogParams{
		Repo: repo.Key, Branch: repo.Branch, AppliedSha: sha, SourceSha: sha,
		TaskID: finish.TaskID, RequestID: finish.RequestID,
	}); err != nil {
		return false, err
	}
	return true, nil
}

func (a *App) transactions() *transaction.Services {
	deps := testTxDeps{app: a}
	return &transaction.Services{
		DB: a.db, Project: a.project, Repos: a.repos, Jira: a.jira, StateQuery: stateQuery,
		BranchResolver: deps,
		Events:         &a.stream,
		Merges:         deps,
	}
}

func (a *App) CheckRunAction(ctx context.Context, runID int64, taskID, action string) (security.Decision, error) {
	return a.transactions().CheckRunAction(ctx, runID, taskID, action)
}

func (a *App) ImportMail(ctx context.Context, dir string) (int, error) {
	batch, err := mail.Load(ctx, dir, knowledge.MaxBlobBytes)
	if err != nil {
		return 0, err
	}
	skipped, count := batch.Skipped, 0
	if len(batch.Order) > 0 {
		ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
		defer cancel()
		err = pgx.BeginFunc(ctx, a.db, func(tx pgx.Tx) error {
			q := dbgen.New(tx)
			if _, e := q.LockDeskRevForUpdate(ctx); e != nil {
				return e
			}
			added, bad, e := a.transactions().NewWork(ctx, tx).ImportBatch(batch.Order, batch.Messages)
			if e != nil {
				return e
			}
			count, skipped = added, skipped+bad
			if count == 0 {
				return nil
			}
			_, e = q.BumpDeskRev(ctx)
			return e
		})
		if err != nil {
			return 0, err
		}
	}
	if skipped > 0 {
		return count, fmt.Errorf("пропущено писем .eml: %d", skipped)
	}
	return count, nil
}

func (a *App) change(ctx context.Context, c Command) (transaction.Result, error) {
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	perTask := revision.PerTask(c)
	var preflight *transaction.ActionPreflight
	if perTask && (c.Action == "start" || c.Action == "submit") {
		var err error
		preflight, err = a.preflightActionWithRevFloor(ctx, c)
		if err != nil {
			return transaction.Result{}, err
		}
		ctx = transaction.WithActionPreflight(ctx, preflight)
	}
	var preLockTasks []string
	if !perTask {
		preLockTasks = a.resolvePreLockTaskIDs(ctx, c)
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
	}
	return result, err
}

func (a *App) preflightActionWithRevFloor(ctx context.Context, c Command) (*transaction.ActionPreflight, error) {
	pf, err := a.transactions().PreflightAction(ctx, c)
	if err == nil || !errors.Is(err, stale) || c.Rev < 1 {
		return pf, err
	}
	q := dbgen.New(a.db)
	if err := revision.CheckSnapshot(ctx, q, c); err != nil {
		return nil, err
	}
	switch c.Action {
	case "start":
		return a.transactions().PreflightStart(ctx, q, c)
	case "submit":
		return a.transactions().PreflightSubmit(ctx, q, c)
	default:
		return nil, nil
	}
}

func (a *App) resolvePreLockTaskIDs(ctx context.Context, c Command) []string {
	seen := make(map[string]struct{})
	var ids []string
	add := func(id string) {
		id = strings.TrimSpace(id)
		if !deskkit.IsUUID(id) {
			return
		}
		if _, dup := seen[id]; !dup {
			seen[id] = struct{}{}
			ids = append(ids, id)
		}
	}
	q := dbgen.New(a.db)
	addRef := func(ref string) {
		ref = strings.TrimSpace(ref)
		if deskkit.IsUUID(ref) {
			add(ref)
			return
		}
		upper := strings.ToUpper(ref)
		if planning.IsTask(upper) {
			if num, err := strconv.Atoi(strings.TrimPrefix(upper, "VRN-")); err == nil && num > 0 {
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
	case "answer":
		if c.ID > 0 {
			if id, err := q.GetMessageTaskID(ctx, c.ID); err == nil {
				add(id)
			}
		}
	case "close_task":
		addRef(c.Task)
	case "decide":
		for _, id := range a.transactions().ResolveBatchDecisionTaskIDs(ctx, c.Decisions) {
			add(id)
		}
	case "request_sync":
		addRef(c.Task)
		for _, ref := range c.Tasks {
			addRef(ref)
		}
		for _, item := range c.SyncItems {
			for _, ref := range item.Tasks {
				addRef(ref)
			}
		}
	case "receive":
		if c.ID > 0 {
			if parent, err := q.SubmitGetReplyParent(ctx, c.ID); err == nil {
				add(parent.TaskID)
			}
		} else if len(ids) == 0 && !transaction.DiscoveredFromLine.MatchString(c.Body) {
			if id := lookupSingleTicketTaskID(ctx, q, c.Title, c.Body); id != "" {
				add(id)
			}
		}
	}
	slices.Sort(ids)
	return ids
}

func lookupSingleTicketTaskID(ctx context.Context, q *dbgen.Queries, title, body string) string {
	text := body
	if start := transaction.QuoteStart.FindStringIndex(text); start != nil {
		text = text[:start[0]]
	}
	found := transaction.Ticket.FindAllStringSubmatch(title+" "+text, -1)
	if len(found) == 0 {
		return ""
	}
	num, _ := strconv.Atoi(found[0][1])
	for _, f := range found {
		if f[1] != found[0][1] {
			return ""
		}
	}
	if num <= 0 {
		return ""
	}
	n32 := int32(num)
	id, err := q.SubmitGetTaskIDByNumber(ctx, &n32)
	if err != nil {
		return ""
	}
	return id
}
