package desk

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"vernier/internal/desk/commands"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/knowledge"
	"vernier/internal/desk/orchestration/mail"
	"vernier/internal/desk/orchestration/search"
	"vernier/internal/desk/projection"
	"vernier/internal/desk/reviewpolicy"
	"vernier/internal/desk/transaction"
	"vernier/internal/gitcheck"
	"vernier/internal/security"
)

//go:embed state.sql
var stateQuery string

//go:embed state_summary.sql
var stateSummaryQuery string

type problem = deskkit.Problem

const stale = deskkit.Stale

type transactionMergeHooks struct{ app *App }

func (h transactionMergeHooks) TriggerMergePrewarm(reason, task string) {
	h.app.mergeService().TriggerMergePrewarm(reason, task)
}

func (h transactionMergeHooks) TryPairAutoMerge(ctx context.Context, repo gitcheck.Repository, finish transaction.PairFinishResponse, branch, sha string) (bool, error) {
	return h.app.mergeService().TryPairAutoMerge(ctx, repo, finish, branch, sha)
}

func (a *App) transactions() *transaction.Services {
	return &transaction.Services{
		DB: a.db, Project: a.project, Repos: a.repos, Jira: a.jira, StateQuery: stateQuery,
		BranchResolver:       branchesFor(a),
		Events:               &a.stream,
		Merges:               transactionMergeHooks{app: a},
		SchedulePostCommitA4: func(c transaction.AutoCandidate) { a.coordination().AutonomyEngine().SchedulePostCommitA4(c) },
	}
}

func (a *App) CheckRunAction(ctx context.Context, runID int64, taskID, action string) (security.Decision, error) {
	return a.transactions().CheckRunAction(ctx, runID, taskID, action)
}

type Command = transaction.Command
type Criteria = transaction.Criteria
type DiffCommentInput = transaction.DiffCommentInput

var ErrTaintBlocked = transaction.ErrTaintBlocked

type HandoffSummary = transaction.HandoffSummary
type InputRef = transaction.InputRef
type PartDecision = transaction.PartDecision
type QuestionImpact = transaction.QuestionImpact
type SyncRequest = transaction.SyncRequest

const missingConfirmation = transaction.MissingConfirmation

const commandStatusReserved = commands.CommandStatusReserved
const commandStatusUncertain = commands.CommandStatusUncertain

func commandsFor(a *App) *commands.Store { return &commands.Store{DB: a.db} }

type StateSnapshot = mail.StateSnapshot
type DecisionUnblocks = mail.DecisionUnblocks
type OptionUnblocks = mail.OptionUnblocks
type UnblockedTask = mail.UnblockedTask

type mailAdapter struct {
	app  *App
	host string
}

func (m mailAdapter) Revision(ctx context.Context) (int64, error) {
	return dbgen.New(m.app.db).GetDeskRev(ctx)
}

func (m mailAdapter) Execute(ctx context.Context, actor, id string, payload, body Command) (transaction.Result, error) {
	return commands.ExecuteIdempotent(ctx, commandsFor(m.app), actor, "action", id, payload, func() (transaction.Result, bool, error) {
		// /api/action is authorized before Execute. Receive always uses the local account here.
		p := deskkit.PrincipalFromContext(ctx)
		writeCtx := ctx
		if body.Action == "receive" && body.Run == 0 && p.IsOperator() &&
			(p.ID == "operator:session" || (p.ActorID != "" && p.ID == "user:"+p.ActorID)) {
			writeCtx = transaction.WithInteractiveTaskMessage(ctx, m.app.identity.ProjectID, "")
		}
		res, err := m.app.change(writeCtx, body)
		return res, false, err
	})
}

func (m mailAdapter) Lookup(ctx context.Context, id string) (commands.CommandRecord, string, error) {
	rec, err := commandsFor(m.app).GetCommandRecord(ctx, id)
	return rec, rec.Actor, err
}

func (m mailAdapter) PlanWarnings() mail.PlanWarnings { return m.app.mergeService() }

func (mailAdapter) HasRequiredChecks(row Criteria) bool { return hasRequiredPlanChecks(row) }

func (m mailAdapter) ReadRawState(ctx context.Context) (json.RawMessage, error) {
	return readState(m.app)(ctx)
}

func (m mailAdapter) ReadSummaryRawState(ctx context.Context, opts mail.StateOptions) (json.RawMessage, error) {
	return readSummaryState(m.app)(ctx, opts.ClosedLimit, opts.IncludeSources)
}

func (mailAdapter) FilterAgent(raw json.RawMessage) (json.RawMessage, error) {
	return projection.FilterStateForAgent(raw)
}

func (m mailAdapter) AnnotatePriorities(raw json.RawMessage) (json.RawMessage, error) {
	return m.app.coordination().CoordinatorEngine().AnnotateTaskPriorities(raw)
}

func (mailAdapter) AnnotateMergeWarnings(raw json.RawMessage, repos map[string]gitcheck.Repository) (json.RawMessage, error) {
	return annotatePlanMergeWarnings(raw, repos)
}

func (m mailAdapter) Integrations(ctx context.Context, state json.RawMessage) []gitcheck.Integration {
	return m.app.mergeService().Integrations(ctx, state)
}

func (m mailAdapter) RiskPolicy() reviewpolicy.RiskPolicy {
	return branchesFor(m.app).LoadActivePolicy()
}

func (m mailAdapter) Metadata(ctx context.Context) StateSnapshot {
	branches := branchesFor(m.app)
	checkoutBranch, checkoutDirty := branches.CheckoutStatus(ctx)
	stale, staleReason := binaryFreshness(m.app, ctx)
	snapshot := StateSnapshot{
		Projects:          branches.ProjectDirectory(m.host),
		ProjectID:         m.app.identity.ProjectID,
		RepositoryID:      m.app.identity.RepositoryID,
		BaseBranch:        branches.BaseBranch(),
		ActiveBranch:      branches.ActiveBranch(),
		CheckoutBranch:    checkoutBranch,
		CheckoutDirty:     checkoutDirty,
		BinaryStale:       stale,
		BinaryStaleReason: strings.TrimSpace(staleReason),
		Project:           m.app.project,
		Repos:             m.app.repos,
	}
	if m.app.project != "" {
		snapshot.MergeOrigin = "http://" + m.host
	}
	return snapshot
}

func (m mailAdapter) ReadTaskDetail(ctx context.Context, taskID string, taskNumber int32) (int64, json.RawMessage, error) {
	if m.app == nil || m.app.db == nil {
		return 0, nil, errors.New("database unavailable")
	}
	row, err := dbgen.New(m.app.db).MailGetTaskDetailJSON(ctx, dbgen.MailGetTaskDetailJSONParams{
		TaskID:     taskID,
		TaskNumber: taskNumber,
	})
	if err != nil {
		return 0, nil, err
	}
	return row.Rev, m.addIntentDriftAdvisories(ctx, row.Task), nil
}

func (m mailAdapter) ReadLetterDetail(ctx context.Context, letterID int64) (int64, json.RawMessage, error) {
	if m.app == nil || m.app.db == nil {
		return 0, nil, errors.New("database unavailable")
	}
	row, err := dbgen.New(m.app.db).MailGetLetterDetailJSON(ctx, letterID)
	if err != nil {
		return 0, nil, err
	}
	return row.Rev, row.Letter, nil
}

func (m mailAdapter) ReadReviewDetail(ctx context.Context, reviewID int64) (int64, string, int32, json.RawMessage, error) {
	if m.app == nil || m.app.db == nil {
		return 0, "", 0, nil, errors.New("database unavailable")
	}
	row, err := dbgen.New(m.app.db).MailGetReviewDetailJSON(ctx, reviewID)
	if err != nil {
		return 0, "", 0, nil, err
	}
	var num int32
	if row.TaskNumber != nil {
		num = *row.TaskNumber
	}
	return row.Rev, row.TaskID, num, row.Review, nil
}

func registerMailAPI(a *App, api huma.API, host string) {
	adapter := mailAdapter{app: a, host: host}
	handlers := mail.API[commands.CommandRecord]{
		AgentActions: agentAllowedActions,
		Commands:     adapter,
		State:        mail.State{Source: adapter, Enricher: adapter, Cache: mail.NewStateCache()},
		Detail:       adapter,
	}
	handlers.Register(api)
	search.RegisterAPI(api, a.search, func() *knowledge.UniversalSearch { return a.search().Universal(readState(a), runReadOnlyGit) })
}
