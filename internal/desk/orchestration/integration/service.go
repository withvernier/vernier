// Package integration coordinates Git operations, merge checks and project observations.
package integration

import (
	"context"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/tmaxmax/go-sse"

	"vernier/internal/desk/artifacts"
	"vernier/internal/desk/completion"
	"vernier/internal/desk/core/action"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/knowledge"
	"vernier/internal/gitcheck"
	"vernier/internal/security"
)

// Worker is shared by all requests for one application. The other dependencies
// can be assembled per request without copying any locks or goroutine state.
type Service struct {
	DB         *pgxpool.Pool
	StateQuery string
	Worker     *Worker
	Repositories
	Observation
	Commands
	ReviewArtifacts          func() *artifacts.Service
	ExtractProposalPlanDraft func(string) ([]action.Criteria, bool, error)
	RevertAutoMergeGit       func(context.Context, gitcheck.Repository, string, string, string) (string, error)
	LogNonFatalErr           func(string, error, ...error)
}

type Repositories struct {
	Project       string
	Repos         map[string]gitcheck.Repository
	ActiveBranch  func() string
	BaseBranch    func() string
	ActiveRepo    func() (gitcheck.Repository, bool)
	PrimaryRepo   func() (gitcheck.Repository, bool)
	RepoForBranch func(string, string) (gitcheck.Repository, bool)

	StopBranch func(string)
}

type Observation struct {
	CompletionStore      func() *completion.Store
	ActiveSearchRepo     func() (gitcheck.Repository, bool)
	DefaultFallbackScope func() string
	HybridIndex          func() *knowledge.HybridIndex
	ReadKnowledge        func(context.Context) (knowledge.KnowledgeResponse, error)
	RefreshKnowledge     func(context.Context) error
	TriggerHybridWarmup  func()
	SyncHybridIndex      SearchIndexSyncFunc
	CheckNoSecrets       func(context.Context, ...string) error
	ListClaims           func(context.Context, deskkit.Principal) (knowledge.ClaimsListResponse, error)
	PublishEvent         func(deskkit.StreamEvent)
	OperatorSubscriber   func() func(context.Context, sse.MessageWriter) error
}

type Commands struct {
	ReservedStatus, UncertainStatus string
	ReserveMerge                    func(ctx context.Context, actor, id string, input MergeRequest, running bool) (*MergeResponse, error)
	RunReservedMerge                func(ctx context.Context, id string, run func() (MergeResponse, bool, error))
	ReceiveOOB                      func(ctx context.Context, tx pgx.Tx, msg action.Command, external string, findings []security.AuditFinding) (int64, error)
	ReceiveConflict                 func(ctx context.Context, tx pgx.Tx, msg action.Command, account, key string) error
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
