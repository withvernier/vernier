// Package integration coordinates Git operations, merge checks and project observations.
package integration

import (
	"context"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/tmaxmax/go-sse"

	"vernier/internal/desk/completion"
	"vernier/internal/desk/core/action"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/knowledge"
	"vernier/internal/gitcheck"
	"vernier/internal/security"
)

// BranchResolver reads active/base branch state and resolves repositories by branch.
type BranchResolver interface {
	ActiveBranch() string
	BaseBranch() string
	ActiveRepo() (gitcheck.Repository, bool)
	PrimaryRepo() (gitcheck.Repository, bool)
	RepoForBranch(repoKey, branch string) (gitcheck.Repository, bool)
}

// DeliveryObserver supplies completion facts and post-merge knowledge refresh.
type DeliveryObserver interface {
	CompletionStore() *completion.Store
	RefreshKnowledge(context.Context) error
}

// SearchObserver reads knowledge and manages hybrid search index freshness.
type SearchObserver interface {
	ActiveSearchRepo() (gitcheck.Repository, bool)
	DefaultFallbackScope() string
	HybridIndex() *knowledge.HybridIndex
	ReadKnowledge(context.Context) (knowledge.KnowledgeResponse, error)
	TriggerHybridWarmup()
	SyncHybridIndex(ctx context.Context, repo gitcheck.Repository, sha, scope string) (bool, []knowledge.SearchIssue, error)
}

// EventStream publishes updates and exposes operator SSE subscriptions when active.
type EventStream interface {
	Publish(deskkit.StreamEvent)
	OperatorSubscriber() func(context.Context, sse.MessageWriter) error
}

// MergeCommandStore coordinates idempotent merge command records and mail ingestion.
type MergeCommandStore interface {
	ReserveMerge(ctx context.Context, actor, id string, input MergeRequest, running bool) (*MergeResponse, error)
	RunReservedMerge(ctx context.Context, id string, run func() (MergeResponse, bool, error))
	ReceiveOOB(ctx context.Context, tx pgx.Tx, msg action.Command, external string, findings []security.AuditFinding) (int64, error)
	ReceiveConflict(ctx context.Context, tx pgx.Tx, msg action.Command, account, key string) error
}

// MergeCompletedEvent describes a successfully integrated and finalized merge
// onto TargetBranch for best-effort post-merge notification callbacks.
type MergeCompletedEvent struct {
	TaskKeys     []string
	TargetBranch string
	SourceBranch string
	MergeSHA     string
	Rev          int64
	Verified     bool
	Private      bool
}

// Worker is shared by all requests for one application. The other dependencies
// can be assembled per request without copying any locks or goroutine state.
type Service struct {
	DB                *pgxpool.Pool
	StateQuery        string
	StateSummaryQuery string
	Worker            *Worker
	Repositories
	Observation
	Commands
	ExtractProposalPlanDraft func(string) ([]action.Criteria, bool, error)
	RevertAutoMergeGit       func(context.Context, gitcheck.Repository, string, string, string) (string, error)
	OnMergeCompleted         func(context.Context, MergeCompletedEvent)
}

type Repositories struct {
	Project string
	Repos   map[string]gitcheck.Repository
	BranchResolver
	StopBranch func(string)
}

type Observation struct {
	DeliveryObserver
	SearchObserver
	Events         EventStream
	CheckNoSecrets func(context.Context, ...string) error
	ListClaims     func(context.Context, deskkit.Principal) (knowledge.ClaimsListResponse, error)
}

func (o Observation) PublishEvent(ev deskkit.StreamEvent) {
	if o.Events != nil {
		o.Events.Publish(ev)
	}
}

func (o Observation) OperatorSubscriber() func(context.Context, sse.MessageWriter) error {
	if o.Events == nil {
		return nil
	}
	return o.Events.OperatorSubscriber()
}

type Commands struct {
	ReservedStatus, UncertainStatus string
	MergeCommandStore
}

type problem = deskkit.Problem

const stale = deskkit.Stale

func (w *Worker) Closed() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.closed
}

func firstNonEmptyTrimmed(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}
