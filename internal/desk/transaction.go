package desk

import (
	"context"
	_ "embed"
	"encoding/json"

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

//go:embed tables.sql
var tables string

//go:embed state.sql
var stateQuery string

type problem = deskkit.Problem

const stale = deskkit.Stale

func (a *App) transactions() *transaction.Services {
	branches := branchesFor(a)
	return &transaction.Services{
		DB: a.db, Project: a.project, Repos: a.repos, Jira: a.jira, StateQuery: stateQuery,
		ActiveRepo: branches.ActiveRepo, ActiveBranch: branches.ActiveBranch,
		RepoForBranch: branches.RepoForBranch, LoadActivePolicy: branches.LoadActivePolicy,
		SchedulePostCommitA4: func(c transaction.AutoCandidate) { a.coordination().AutonomyEngine().SchedulePostCommitA4(c) },
		PublishEvent:         a.stream.Publish,
		TriggerMergePrewarm:  func(reason, task string) { a.mergeService().TriggerMergePrewarm(reason, task) },
		TryPairAutoMerge: func(ctx context.Context, repo gitcheck.Repository, finish transaction.PairFinishResponse, branch, sha string) (bool, error) {
			return a.mergeService().TryPairAutoMerge(ctx, repo, finish, branch, sha)
		},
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

//go:embed extensions.sql
var extensions string

const inputCheckKey = transaction.InputCheckKey
const missingConfirmation = transaction.MissingConfirmation
const knowledgeRefreshTitle = transaction.KnowledgeRefreshTitle

const commandStatusReserved = commands.CommandStatusReserved
const commandStatusSucceeded = commands.CommandStatusSucceeded
const commandStatusFailed = commands.CommandStatusFailed
const commandStatusUncertain = commands.CommandStatusUncertain

func commandsFor(a *App) *commands.Store { return &commands.Store{DB: a.db} }

type StateSnapshot = mail.StateSnapshot
type DecisionUnblocks = mail.DecisionUnblocks
type OptionUnblocks = mail.OptionUnblocks
type UnblockedTask = mail.UnblockedTask

func registerMailAPI(a *App, api huma.API, host string) {
	handlers := mail.API[commands.CommandRecord]{
		Revision:          func(ctx context.Context) (int64, error) { return dbgen.New(a.db).GetDeskRev(ctx) },
		AgentActions:      agentAllowedActions,
		HasRequiredChecks: hasRequiredPlanChecks,
		Warnings:          func() mail.PlanWarnings { return a.mergeService() },
		Execute: func(ctx context.Context, actor, id string, payload, body Command) (transaction.Result, error) {
			return commands.ExecuteIdempotent(ctx, commandsFor(a), actor, "action", id, payload, func() (transaction.Result, bool, error) {
				res, err := a.change(ctx, body)
				return res, false, err
			})
		},
		Lookup: func(ctx context.Context, id string) (commands.CommandRecord, string, error) {
			rec, err := commandsFor(a).GetCommandRecord(ctx, id)
			return rec, rec.Actor, err
		},
		State: mail.State{
			Read:        readState(a),
			FilterAgent: projection.FilterStateForAgent,
			Priorities: func(raw json.RawMessage) (json.RawMessage, error) {
				return a.coordination().CoordinatorEngine().AnnotateTaskPriorities(raw)
			},
			MergeWarnings: annotatePlanMergeWarnings,
			Integrations: func(ctx context.Context, state json.RawMessage) []gitcheck.Integration {
				return a.mergeService().Integrations(ctx, state)
			},
			Policy: func() reviewpolicy.RiskPolicy { return branchesFor(a).LoadActivePolicy() },
			Metadata: func(ctx context.Context) StateSnapshot {
				branches := branchesFor(a)
				checkoutBranch, checkoutDirty := branches.CheckoutStatus(ctx)
				snapshot := StateSnapshot{
					Projects:       branches.ProjectDirectory(host),
					ProjectID:      a.identity.ProjectID,
					RepositoryID:   a.identity.RepositoryID,
					BaseBranch:     branches.BaseBranch(),
					ActiveBranch:   branches.ActiveBranch(),
					CheckoutBranch: checkoutBranch,
					CheckoutDirty:  checkoutDirty,
					Project:        a.project,
					Repos:          a.repos,
				}
				if a.project != "" {
					snapshot.MergeOrigin = "http://" + host
				}

				return snapshot
			},
		},
	}
	handlers.Register(api)
	search.RegisterAPI(api, a.search, func() *knowledge.UniversalSearch { return a.search().Universal(readState(a), runReadOnlyGit) })
}
