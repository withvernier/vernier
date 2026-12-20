// Package harness provides shared test-only HTTP, transaction, and fixture
// wiring for external tests in internal/desk/transaction and orchestration/*.
package harness

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"vernier/internal/desk/auth"
	"vernier/internal/desk/commands"
	"vernier/internal/desk/coord"
	"vernier/internal/desk/dbgen/crashdb"
	"vernier/internal/desk/events"
	"vernier/internal/desk/reviewpolicy"
	"vernier/internal/desk/transaction"
	"vernier/internal/gitcheck"
	"vernier/internal/jira"
	"vernier/internal/schedule"
)

type Credentials = auth.Credentials

const (
	CommandStatusReserved  = commands.CommandStatusReserved
	CommandStatusUncertain = commands.CommandStatusUncertain
)

// Base holds the shared state for test App adapters.
type Base struct {
	DB         *pgxpool.Pool
	Project    string
	Repos      map[string]gitcheck.Repository
	AuthRoot   string
	StateQuery string
	Jira       *jira.Client
	Stream     *events.Hub
	ownStream  events.Hub
	Auth       auth.Credentials

	branchMu     sync.RWMutex
	baseBranch   string
	activeBranch string
}

// Sync copies adapter fields into Base so tests constructing &App{...} literals work.
func (b *Base) Sync(db *pgxpool.Pool, proj string, repos map[string]gitcheck.Repository, authRoot, stateQuery string, jiraClient *jira.Client, stream *events.Hub) {
	b.DB = db
	b.Project = proj
	b.Repos = repos
	b.AuthRoot = authRoot
	if stateQuery != "" {
		b.StateQuery = stateQuery
	}
	if jiraClient != nil {
		b.Jira = jiraClient
	}
	if stream != nil {
		b.Stream = stream
	}
}

func (b *Base) Hub() *events.Hub {
	if b.Stream != nil {
		return b.Stream
	}
	return &b.ownStream
}

func (b *Base) Credentials() *auth.Credentials {
	b.Auth.EnsureAuth(b.AuthRoot)
	return &b.Auth
}

func (b *Base) OperatorToken() string  { return b.Credentials().OperatorToken() }
func (b *Base) ConnectorToken() string { return b.Credentials().ConnectorToken() }

func (b *Base) ShutdownEvents(ctx context.Context) error { return b.Hub().Shutdown(ctx) }

func (b *Base) Close() {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = b.ShutdownEvents(ctx)
}

func (b *Base) SetBranchMirror(base, active string) {
	b.branchMu.Lock()
	b.baseBranch = strings.TrimSpace(base)
	b.activeBranch = strings.TrimSpace(active)
	b.branchMu.Unlock()
}

func (b *Base) PrimaryRepo() (gitcheck.Repository, bool) {
	if b == nil {
		return gitcheck.Repository{}, false
	}
	if b.Project != "" {
		if repo, ok := b.Repos[b.Project]; ok {
			return repo, true
		}
	}
	if len(b.Repos) == 1 {
		for _, repo := range b.Repos {
			return repo, true
		}
	}
	return gitcheck.Repository{}, false
}

func (b *Base) BaseBranch() string {
	b.branchMu.RLock()
	base := b.baseBranch
	b.branchMu.RUnlock()
	if base != "" {
		return base
	}
	if repo, ok := b.PrimaryRepo(); ok && strings.TrimSpace(repo.Branch) != "" {
		return strings.TrimSpace(repo.Branch)
	}
	return "main"
}

func (b *Base) ActiveBranch() string {
	b.branchMu.RLock()
	active := b.activeBranch
	b.branchMu.RUnlock()
	if active != "" {
		return active
	}
	return b.BaseBranch()
}

func (b *Base) ActiveRepo() (gitcheck.Repository, bool) {
	repo, ok := b.PrimaryRepo()
	if !ok {
		return gitcheck.Repository{}, false
	}
	if active := b.ActiveBranch(); active != "" {
		repo.Branch = active
	}
	return repo, true
}

func (b *Base) RepoForBranch(key, branch string) (gitcheck.Repository, bool) {
	if b == nil {
		return gitcheck.Repository{}, false
	}
	repo, ok := b.Repos[key]
	if !ok {
		return gitcheck.Repository{}, false
	}
	if br := strings.TrimSpace(branch); br != "" {
		repo.Branch = br
	}
	return repo, true
}

func (b *Base) LoadActivePolicy() reviewpolicy.RiskPolicy {
	if repo, ok := b.ActiveRepo(); ok && strings.TrimSpace(repo.Path) != "" {
		return reviewpolicy.LoadRepoPolicy(repo.Path)
	}
	return reviewpolicy.DefaultRiskPolicy()
}

func (b *Base) ReadRawState(ctx context.Context) (json.RawMessage, error) {
	var raw json.RawMessage
	err := b.DB.QueryRow(ctx, b.StateQuery).Scan(&raw)
	return raw, err
}

func (b *Base) Commands() *commands.Store { return &commands.Store{DB: b.DB} }

// ExecuteIdempotentAction runs a Desk action command with idempotency tracking.
func (b *Base) ExecuteIdempotentAction(ctx context.Context, actor, id string, payload any, apply func() (transaction.Result, bool, error)) (transaction.Result, error) {
	return commands.ExecuteIdempotent(ctx, b.Commands(), actor, "action", id, payload, apply)
}

func (b *Base) ReconcileReservedCommands(ctx context.Context) error {
	if b == nil || b.DB == nil {
		return nil
	}
	_, err := crashdb.New(b.DB).CrashReconcileAllReservedCommands(ctx, crashdb.CrashReconcileAllReservedCommandsParams{
		NextStatus:     commands.CommandStatusUncertain,
		ErrorText:      "Сервер перезапущен до завершения команды. Проверьте состояние перед повтором.",
		ExpectedStatus: commands.CommandStatusReserved,
	})
	return err
}

type defaultPolicyBranches struct{ *Base }

func (defaultPolicyBranches) LoadActivePolicy() reviewpolicy.RiskPolicy {
	return reviewpolicy.DefaultRiskPolicy()
}

// TxOptions customizes transaction.Services creation.
type TxOptions struct {
	Merges               transaction.MergeHooks
	SchedulePostCommitA4 func(transaction.AutoCandidate)
	DefaultPolicy        bool
	BranchResolver       transaction.BranchResolver
}

func (b *Base) Transactions(opts TxOptions) *transaction.Services {
	resolver := opts.BranchResolver
	if resolver == nil {
		if opts.DefaultPolicy {
			resolver = defaultPolicyBranches{b}
		} else {
			resolver = b
		}
	}
	return &transaction.Services{
		DB:                   b.DB,
		Project:              b.Project,
		Repos:                b.Repos,
		Jira:                 b.Jira,
		StateQuery:           b.StateQuery,
		BranchResolver:       resolver,
		Events:               b.Hub(),
		Merges:               opts.Merges,
		SchedulePostCommitA4: opts.SchedulePostCommitA4,
	}
}

// BuildScheduleSnapshot constructs a schedule snapshot and report from Desk state.
func (b *Base) BuildScheduleSnapshot(ctx context.Context) (schedule.Snapshot, schedule.Report, error) {
	rawState, err := b.ReadRawState(ctx)
	if err != nil {
		return schedule.Snapshot{}, schedule.Report{}, fmt.Errorf("read desk state: %w", err)
	}
	repos := make(map[string]schedule.Repo, len(b.Repos))
	for k, r := range b.Repos {
		repos[k] = schedule.Repo{Path: r.Path, Branch: r.Branch}
	}
	snap, err := schedule.DecodeSnapshot(rawState, repos)
	if err != nil {
		return schedule.Snapshot{}, schedule.Report{}, err
	}
	if active := b.ActiveBranch(); active != "" {
		snap.ActiveBranch = active
	}
	coord.ApplyPriorities(&snap, nil)
	snap.LoadRepoDerivedPaths(ctx)
	report := schedule.Build(ctx, snap, "", schedule.Options{})
	if report.Failure != nil {
		return snap, report, report.Failure
	}
	return snap, report, nil
}
