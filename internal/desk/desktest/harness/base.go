// Package harness provides shared test-only HTTP, transaction, and fixture
// wiring for external tests in internal/desk/transaction and orchestration/*.
package harness

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"vernier/internal/desk/auth"
	"vernier/internal/desk/commands"
	"vernier/internal/desk/coord"
	"vernier/internal/desk/dbgen/crashdb"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/events"
	"vernier/internal/desk/reviewpolicy"
	"vernier/internal/desk/transaction"
	"vernier/internal/gitcheck"
	"vernier/internal/schedule"
)

type Credentials = auth.Credentials

const (
	CommandStatusReserved  = commands.CommandStatusReserved
	CommandStatusUncertain = commands.CommandStatusUncertain
)

// Base holds the shared state for test App adapters.
type Base struct {
	mu         sync.RWMutex
	DB         *pgxpool.Pool
	Project    string
	Repos      map[string]gitcheck.Repository
	AuthRoot   string
	StateQuery string
	Jira       deskkit.CommentPublisher
	Stream     *events.Hub
	ownStream  events.Hub
	Auth       auth.Credentials

	branchMu     sync.RWMutex
	baseBranch   string
	activeBranch string
}

type baseSnapshot struct {
	db         *pgxpool.Pool
	project    string
	repos      map[string]gitcheck.Repository
	authRoot   string
	stateQuery string
	jira       deskkit.CommentPublisher
	stream     *events.Hub
}

func (b *Base) snapshot() baseSnapshot {
	if b == nil {
		return baseSnapshot{}
	}
	b.mu.RLock()
	defer b.mu.RUnlock()
	return baseSnapshot{
		db:         b.DB,
		project:    b.Project,
		repos:      b.Repos,
		authRoot:   b.AuthRoot,
		stateQuery: b.StateQuery,
		jira:       deskkit.NormalizeCommentPublisher(b.Jira),
		stream:     b.Stream,
	}
}

func (b *Base) db() *pgxpool.Pool { return b.snapshot().db }

func sameRepoMap(a, b map[string]gitcheck.Repository) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return reflect.ValueOf(a).Pointer() == reflect.ValueOf(b).Pointer()
}

func sameCommentPublisher(a, b deskkit.CommentPublisher) bool {
	a = deskkit.NormalizeCommentPublisher(a)
	b = deskkit.NormalizeCommentPublisher(b)
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	ta, tb := reflect.TypeOf(a), reflect.TypeOf(b)
	if ta != tb {
		return false
	}
	if ta.Comparable() {
		return a == b
	}
	return false
}

func (b *Base) unchanged(db *pgxpool.Pool, proj string, repos map[string]gitcheck.Repository, authRoot, stateQuery string, jiraClient deskkit.CommentPublisher, stream *events.Hub) bool {
	if b.DB != db || b.Project != proj || b.AuthRoot != authRoot || !sameRepoMap(b.Repos, repos) {
		return false
	}
	if stateQuery != "" && b.StateQuery != stateQuery {
		return false
	}
	jiraClient = deskkit.NormalizeCommentPublisher(jiraClient)
	if jiraClient != nil && !sameCommentPublisher(b.Jira, jiraClient) {
		return false
	}
	if stream != nil && b.Stream != stream {
		return false
	}
	return true
}

// Sync copies adapter fields into Base so tests constructing &App{...} literals work.
func (b *Base) Sync(db *pgxpool.Pool, proj string, repos map[string]gitcheck.Repository, authRoot, stateQuery string, jiraClient deskkit.CommentPublisher, stream *events.Hub) {
	jiraClient = deskkit.NormalizeCommentPublisher(jiraClient)
	b.mu.RLock()
	same := b.unchanged(db, proj, repos, authRoot, stateQuery, jiraClient, stream)
	b.mu.RUnlock()
	if same {
		return
	}

	b.mu.Lock()
	defer b.mu.Unlock()
	if b.unchanged(db, proj, repos, authRoot, stateQuery, jiraClient, stream) {
		return
	}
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
	if s := b.snapshot().stream; s != nil {
		return s
	}
	return &b.ownStream
}

func (b *Base) Credentials() *auth.Credentials {
	b.Auth.EnsureAuth(b.snapshot().authRoot)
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
	snap := b.snapshot()
	if snap.project != "" {
		if repo, ok := snap.repos[snap.project]; ok {
			return repo, true
		}
	}
	if len(snap.repos) == 1 {
		for _, repo := range snap.repos {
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
	snap := b.snapshot()
	repo, ok := snap.repos[key]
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
	snap := b.snapshot()
	var raw json.RawMessage
	err := snap.db.QueryRow(ctx, snap.stateQuery).Scan(&raw)
	return raw, err
}

func (b *Base) Commands() *commands.Store { return &commands.Store{DB: b.db()} }

// ExecuteIdempotentAction runs a Desk action command with idempotency tracking.
func (b *Base) ExecuteIdempotentAction(ctx context.Context, actor, id string, payload any, apply func() (transaction.Result, bool, error)) (transaction.Result, error) {
	return commands.ExecuteIdempotent(ctx, b.Commands(), actor, "action", id, payload, apply)
}

func (b *Base) ReconcileReservedCommands(ctx context.Context) error {
	db := b.db()
	if db == nil {
		return nil
	}
	_, err := crashdb.New(db).CrashReconcileAllReservedCommands(ctx, crashdb.CrashReconcileAllReservedCommandsParams{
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
	snap := b.snapshot()
	resolver := opts.BranchResolver
	if resolver == nil {
		if opts.DefaultPolicy {
			resolver = defaultPolicyBranches{b}
		} else {
			resolver = b
		}
	}
	return &transaction.Services{
		DB:                   snap.db,
		Project:              snap.project,
		Repos:                snap.repos,
		Jira:                 deskkit.NormalizeCommentPublisher(snap.jira),
		StateQuery:           snap.stateQuery,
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
	snapRepos := b.snapshot().repos
	repos := make(map[string]schedule.Repo, len(snapRepos))
	for k, r := range snapRepos {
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
