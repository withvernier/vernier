package transaction_test

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"vernier/internal/desk/commands"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/desktest"
	"vernier/internal/desk/desktest/harness"
	"vernier/internal/desk/knowledge"
	"vernier/internal/desk/mail"
	"vernier/internal/desk/runtime"
	"vernier/internal/desk/transaction"
	"vernier/internal/gitcheck"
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
	operatorSessionCookie  = desktest.OperatorCookieName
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
	jira     deskkit.CommentPublisher
	authRoot string
	h        *harness.Base
}

func (a *App) base() *harness.Base {
	if a.h == nil {
		a.h = &harness.Base{}
	}
	a.h.Sync(a.db, a.project, a.repos, a.authRoot, stateQuery, deskkit.NormalizeCommentPublisher(a.jira), nil)
	return a.h
}

func (a *App) Close()                       {}
func (a *App) OperatorToken() string        { return a.base().OperatorToken() }
func (a *App) ConnectorToken() string       { return a.base().ConnectorToken() }
func (a *App) coordination() noopCoordination { return noopCoordination{} }

type testTxMerges struct{ db *pgxpool.Pool }

func (testTxMerges) TriggerMergePrewarm(string, string) {}
func (m testTxMerges) TryPairAutoMerge(ctx context.Context, repo gitcheck.Repository, finish runtime.PairFinishResponse, _, sha string) (bool, error) {
	if err := dbgen.New(m.db).PairInsertMergeLog(ctx, dbgen.PairInsertMergeLogParams{
		Repo: repo.Key, Branch: repo.Branch, AppliedSha: sha, SourceSha: sha,
		TaskID: finish.TaskID, RequestID: finish.RequestID,
	}); err != nil {
		return false, err
	}
	return true, nil
}

func (a *App) transactions() *transaction.Services {
	return a.base().Transactions(harness.TxOptions{Merges: testTxMerges{db: a.db}})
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
	return a.base().Change(ctx, a.transactions(), c, harness.ChangeOptions{})
}
