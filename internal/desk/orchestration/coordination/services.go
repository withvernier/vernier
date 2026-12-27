// Package coordination runs the coordinator, chief, intake and autonomy workflows.
package coordination

import (
	"context"
	"encoding/json"
	"sync"
	"sync/atomic"
	"time"

	"vernier/internal/coordinator"
	"vernier/internal/desk/core/action"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/reviewpolicy"
	"vernier/internal/desk/transaction"
	"vernier/internal/gitcheck"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/tmaxmax/go-sse"
)

type Command = action.Command
type Criteria = action.Criteria
type ActionResult = transaction.Result
type StreamEvent = deskkit.StreamEvent

type MergeRequest struct {
	Rev                                             int64
	Repo, Source, Target, SHA, TargetHead, SyncHead string
	UpdateCheckout, Confirm, CleanupWorktree        bool
}

type MergeResult struct {
	Mode      string
	Verified  bool
	MergedSHA string
}

// BranchResolver supplies active branch state, per-branch repository lookup and review policy.
type BranchResolver interface {
	ActiveBranch() string
	ActiveRepo() (gitcheck.Repository, bool)
	RepoForBranch(repoKey, branch string) (gitcheck.Repository, bool)
	LoadActivePolicy() reviewpolicy.RiskPolicy
}

// ActionExecutor runs workflow commands, opens transaction work and reconciles reserved commands.
type ActionExecutor interface {
	Change(ctx context.Context, cmd Command) (ActionResult, error)
	NewWork(ctx context.Context, tx pgx.Tx) transaction.Work
	ReconcileReservedCommands(ctx context.Context) error
}

// RunnerControl resolves runner tasks and stops tracked work runs best-effort.
type RunnerControl interface {
	ResolveRunnerTask(ctx context.Context, taskRef string) (string, string, error)
	StopRunnerWorkRunBestEffort(taskID string, runID int64, holder string)
}

// MergeService bridges coordinator and autonomy workflows to Git integration operations.
type MergeService interface {
	MergeFromMail(ctx context.Context, req MergeRequest) (MergeResult, error)
	RevertAutoMerge(ctx context.Context, target, preMerge, merged string) (string, error)
	IntegrationSuite(ctx context.Context, repo gitcheck.Repository, plan gitcheck.Integration, state json.RawMessage) error
	Integrations(ctx context.Context, state json.RawMessage) []gitcheck.Integration
}

// EventStream publishes updates and subscribes background workers to the project SSE broker.
type EventStream interface {
	Publish(StreamEvent)
	Subscribe(ctx context.Context, sub sse.Subscription) error
}

type revProvider interface {
	LastRev() int64
}

// RuntimeHost exposes the live listen port and redaction tokens for dispatch prompts.
type RuntimeHost interface {
	ListenPort() string
	OperatorToken() string
	ConnectorToken() string
}

type Workspace struct {
	DB                *pgxpool.Pool
	StateQuery        string
	StateSummaryQuery string
	Project, AuthRoot string
	Repos             map[string]gitcheck.Repository
	BranchResolver
}

type Actions struct {
	ActionExecutor
	RunnerControl
}

type Host struct {
	WarmupCtx     context.Context
	RunBackground func(func(context.Context))
	EventStream
	RuntimeHost
	OperatorTopic string
}

func (h Host) PublishEvent(ev StreamEvent) {
	if h.EventStream != nil {
		h.EventStream.Publish(ev)
	}
}

type Services struct {
	Workspace
	Actions
	MergeService
	Host
	coordinatorServices coordinatorServices
	openStateCache      openStateCache
	scheduleCache       scheduleCache
	lastObservedRev     atomic.Int64
	autonomy            atomic.Pointer[Autonomy]
	reviewSubthreadMu   sync.RWMutex
	reviewSubthreadExec coordinator.IntakeExecutor
	reviewTwoTierProv   ReviewSubthreadTwoTierProvider
}

// PublishEvent records any positive revision in memory and forwards the event to EventStream.
func (a *Services) PublishEvent(ev StreamEvent) {
	if a == nil {
		return
	}
	a.observeRev(ev.Rev)
	a.Host.PublishEvent(ev)
}

func (a *Services) observeRev(rev int64) {
	if a == nil || rev <= 0 {
		return
	}
	for {
		cur := a.lastObservedRev.Load()
		if rev <= cur {
			return
		}
		if a.lastObservedRev.CompareAndSwap(cur, rev) {
			return
		}
	}
}

// LastObservedRev returns the highest desk revision observed in memory via the
// event broker or prior publishes without querying PostgreSQL.
func (a *Services) LastObservedRev() int64 {
	if a == nil {
		return 0
	}
	var rev int64
	if rp, ok := a.EventStream.(revProvider); ok {
		rev = rp.LastRev()
	}
	if local := a.lastObservedRev.Load(); local > rev {
		rev = local
	}
	return rev
}

// SetReviewSubthreadExecutor overrides the 0-tool advisor executor (primarily for tests).
func (a *Services) SetReviewSubthreadExecutor(exec coordinator.IntakeExecutor) {
	a.reviewSubthreadMu.Lock()
	a.reviewSubthreadExec = exec
	a.reviewSubthreadMu.Unlock()
}

// SetReviewSubthreadTwoTierProvider attaches an optional provider for two-tier snapshots
// (run_write_blob_snapshot / run_live_snapshot) and HunkProvenance grounding.
func (a *Services) SetReviewSubthreadTwoTierProvider(p ReviewSubthreadTwoTierProvider) {
	a.reviewSubthreadMu.Lock()
	a.reviewTwoTierProv = p
	a.reviewSubthreadMu.Unlock()
}

func (a *Services) reviewSubthreadDeps() (coordinator.IntakeExecutor, ReviewSubthreadTwoTierProvider) {
	a.reviewSubthreadMu.RLock()
	defer a.reviewSubthreadMu.RUnlock()
	return a.reviewSubthreadExec, a.reviewTwoTierProv
}

func (a *Services) ListenPort() string {
	if a == nil || a.RuntimeHost == nil {
		return ""
	}
	return a.RuntimeHost.ListenPort()
}

// BeginClose prevents lazy workers from restarting during shutdown.
func (a *Services) BeginClose() {
	a.coordinatorServices.mu.Lock()
	a.coordinatorServices.closing = true
	a.coordinatorServices.mu.Unlock()
}

const longRunningWriteTimeout = 6 * time.Minute
