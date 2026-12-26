// Package transaction applies Desk commands using the caller's transaction.
package transaction

import (
	"context"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/reviewpolicy"
	"vernier/internal/desk/runtime"
	"vernier/internal/gitcheck"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type StreamEvent = deskkit.StreamEvent
type RiskPolicy = reviewpolicy.RiskPolicy

func DefaultRiskPolicy() RiskPolicy { return reviewpolicy.DefaultRiskPolicy() }

const mailAccount = "maildir"
const l4ArtifactGroupKey = "l4-merge-check"

// BranchResolver supplies active branch state, per-branch repository lookup and review policy.
type BranchResolver interface {
	ActiveRepo() (gitcheck.Repository, bool)
	ActiveBranch() string
	RepoForBranch(repoKey, branch string) (gitcheck.Repository, bool)
	LoadActivePolicy() reviewpolicy.RiskPolicy
}

// MergeHooks triggers post-commit merge pre-warming and pair auto-merge.
type MergeHooks interface {
	TriggerMergePrewarm(reason, task string)
	TryPairAutoMerge(ctx context.Context, repo gitcheck.Repository, finish runtime.PairFinishResponse, branch, sha string) (bool, error)
}

// Services supplies per-project dependencies. Work never opens a replacement
// transaction for an action or publishes events before that action commits.
type Services struct {
	DB         *pgxpool.Pool
	Project    string
	Repos      map[string]gitcheck.Repository
	Jira       deskkit.CommentPublisher
	StateQuery string
	BranchResolver
	Events                 deskkit.EventPublisher
	Merges                 MergeHooks
	SchedulePostCommitA4   func(AutoCandidate)
	EnqueueTaskAttentionTx func(ctx context.Context, tx pgx.Tx, projectID string, attentionID int64) error
}

func (s *Services) PublishEvent(ev deskkit.StreamEvent) {
	if s != nil && s.Events != nil {
		s.Events.Publish(ev)
	}
}

func (s *Services) TriggerMergePrewarm(reason, task string) {
	if s != nil && s.Merges != nil {
		s.Merges.TriggerMergePrewarm(reason, task)
	}
}

func (s *Services) TryPairAutoMerge(ctx context.Context, repo gitcheck.Repository, finish runtime.PairFinishResponse, branch, sha string) (bool, error) {
	if s == nil || s.Merges == nil {
		return false, nil
	}
	return s.Merges.TryPairAutoMerge(ctx, repo, finish, branch, sha)
}

func (s *Services) NewWork(ctx context.Context, tx pgx.Tx) Work {
	return Work{Context: ctx, Tx: tx, Services: s}
}
