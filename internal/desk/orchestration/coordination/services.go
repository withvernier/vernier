// Package coordination runs the coordinator, chief, intake and autonomy workflows.
package coordination

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"time"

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
	Mode     string
	Verified bool
}

type Workspace struct {
	DB                *pgxpool.Pool
	StateQuery        string
	Project, AuthRoot string
	Repos             map[string]gitcheck.Repository
	ActiveBranch      func() string
	ActiveRepo        func() (gitcheck.Repository, bool)
	RepoForBranch     func(string, string) (gitcheck.Repository, bool)
	LoadActivePolicy  func() reviewpolicy.RiskPolicy
}

type Actions struct {
	Change                      func(context.Context, Command) (ActionResult, error)
	NewWork                     func(context.Context, pgx.Tx) transaction.Work
	ReconcileReservedCommands   func(context.Context) error
	ResolveRunnerTask           func(context.Context, string) (string, string, error)
	StopRunnerWorkRunBestEffort func(string, int64, string)
}

type Merges struct {
	MergeFromMail    func(context.Context, MergeRequest) (MergeResult, error)
	RevertAutoMerge  func(context.Context, string, string, string) (string, error)
	IntegrationSuite func(context.Context, gitcheck.Repository, gitcheck.Integration, json.RawMessage) error
	Integrations     func(context.Context, json.RawMessage) []gitcheck.Integration
}

type Host struct {
	WarmupCtx                     context.Context
	RunBackground                 func(func(context.Context))
	PublishEvent                  func(StreamEvent)
	Subscribe                     func(context.Context, sse.Subscription) error
	Port                          func() string
	OperatorToken, ConnectorToken func() string
	OperatorTopic                 string
}

type Services struct {
	Workspace
	Actions
	Merges
	Host
	coordinatorServices coordinatorServices
	autonomy            atomic.Pointer[Autonomy]
}

func (a *Services) ListenPort() string { return a.Port() }

// BeginClose prevents lazy workers from restarting during shutdown.
func (a *Services) BeginClose() {
	a.coordinatorServices.mu.Lock()
	a.coordinatorServices.closing = true
	a.coordinatorServices.mu.Unlock()
}

const longRunningWriteTimeout = 6 * time.Minute
