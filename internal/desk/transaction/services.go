// Package transaction applies Desk commands using the caller's transaction.
package transaction

import (
	"context"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/reviewpolicy"
	"vernier/internal/desk/runtime"
	"vernier/internal/gitcheck"
	"vernier/internal/jira"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type StreamEvent = deskkit.StreamEvent

const mailAccount = "maildir"
const l4ArtifactGroupKey = "l4-merge-check"

// Services supplies per-project dependencies. Work never opens a replacement
// transaction for an action or publishes events before that action commits.
type Services struct {
	DB                   *pgxpool.Pool
	Project              string
	Repos                map[string]gitcheck.Repository
	Jira                 *jira.Client
	StateQuery           string
	ActiveRepo           func() (gitcheck.Repository, bool)
	ActiveBranch         func() string
	RepoForBranch        func(string, string) (gitcheck.Repository, bool)
	LoadActivePolicy     func() reviewpolicy.RiskPolicy
	SchedulePostCommitA4 func(AutoCandidate)
	PublishEvent         func(deskkit.StreamEvent)
	TriggerMergePrewarm  func(string, string)
	TryPairAutoMerge     func(context.Context, gitcheck.Repository, runtime.PairFinishResponse, string, string) (bool, error)
}

func (s *Services) NewWork(ctx context.Context, tx pgx.Tx) Work {
	return Work{Context: ctx, Tx: tx, Services: s}
}
