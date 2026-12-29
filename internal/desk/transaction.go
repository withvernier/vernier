package desk

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/commands"
	"vernier/internal/desk/core/planning"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/knowledge"
	"vernier/internal/desk/onboarding"
	"vernier/internal/desk/orchestration/coordination"
	"vernier/internal/desk/orchestration/integration"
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
		EnqueueTaskAttentionTx: func(ctx context.Context, tx pgx.Tx, projectID string, attentionID int64) error {
			return a.coordination().CoordinatorEngine().EnqueueTaskAttentionTx(ctx, tx, projectID, attentionID)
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
		res, err := applyChange(m.app, writeCtx, body)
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
	if m.app == nil || m.app.db == nil {
		return nil, errors.New("database unavailable")
	}
	return dbgen.New(m.app.db).GetDeskStateJSON(ctx)
}

func (m mailAdapter) ReadSummaryRawState(ctx context.Context, opts mail.StateOptions) (json.RawMessage, error) {
	if m.app == nil || m.app.db == nil {
		return nil, errors.New("database unavailable")
	}
	return dbgen.New(m.app.db).GetDeskStateSummaryJSON(ctx, dbgen.GetDeskStateSummaryJSONParams{
		Column1: int32(opts.ClosedLimit),
		Column2: opts.IncludeSources,
	})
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
	search.RegisterAPI(api, func() *search.Service { return searchFor(a) }, func() *knowledge.UniversalSearch { return searchFor(a).Universal(adapter.ReadRawState, runReadOnlyGit) })
}

type taskIntentDriftAdvisory struct {
	TaskID  string `json:"task_id"`
	PlanRev int    `json:"plan_rev"`
	planning.IntentDriftAdvisory
}

func (m mailAdapter) addIntentDriftAdvisories(ctx context.Context, raw json.RawMessage) json.RawMessage {
	if !deskkit.PrincipalFromContext(ctx).CanReviewOrMerge() {
		return raw
	}
	var task struct {
		ID, Kind, Repo, State, Verdict string
		Plan                           int
		ClosedStatus                   string `json:"closed_status"`
		Parts                          []struct {
			Key, State     string
			Paths          []string
			RequiredChecks []string `json:"required_checks"`
		}
	}
	if json.Unmarshal(raw, &task) != nil || !deskkit.IsUUID(task.ID) || task.Repo == "" ||
		task.Kind != "work" || task.ClosedStatus != "" || task.State != "results_due" ||
		task.Plan <= 0 || task.Verdict != "approve" {
		return raw
	}

	var rows []Criteria
	parts := make(map[string]string)
	seen := make(map[string]bool)
	for _, part := range task.Parts {
		switch part.State {
		case "missing", "returned", "resubmit":
		default:
			continue
		}
		if part.Key == "" || len(part.Paths) == 0 || seen[part.Key] {
			continue
		}
		seen[part.Key] = true
		rows = append(rows, Criteria{Paths: part.Paths, RequiredChecks: part.RequiredChecks})
		// The shared evaluator numbers its input rows from R1.
		parts["R"+strconv.Itoa(len(rows))] = part.Key
	}
	if len(rows) == 0 {
		return raw
	}

	evaluation := m.app.transactions().EvaluateIntentDrift(ctx, task.Repo, task.ID, rows, nil)
	if evaluation.Degraded || len(evaluation.Advisories) == 0 {
		return raw
	}
	advisories := make([]taskIntentDriftAdvisory, 0, len(evaluation.Advisories))
	for _, advisory := range evaluation.Advisories {
		part, ok := parts[advisory.Part]
		if !ok {
			continue
		}
		advisory.Part = part
		advisories = append(advisories, taskIntentDriftAdvisory{
			TaskID: task.ID, PlanRev: task.Plan, IntentDriftAdvisory: advisory,
		})
	}
	if len(advisories) == 0 {
		return raw
	}

	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return raw
	}
	encoded, err := json.Marshal(advisories)
	if err != nil {
		return raw
	}
	fields["intent_drift_advisories"] = encoded
	enriched, err := json.Marshal(fields)
	if err != nil {
		return raw
	}
	return enriched
}

func NewDeskCoordinatorSupervisor(app *App, opts ...CoordinatorSupervisorOption) *DeskCoordinatorSupervisor {
	return coordination.NewDeskCoordinatorSupervisor(app.coordination(), opts...)
}

// StartCoordinator starts the engine and the Desk River workers.
// App.Close joins the workers before closing the database.
func (a *App) StartCoordinator() {
	services := a.coordination()
	engine := services.CoordinatorEngine()
	engine.Start()
	if a.db != nil && a.warmupCtx != nil {
		services.RunBackground(func(ctx context.Context) {
			runRiverRuntime(ctx, a, engine)
		})
	}
}

type CoordinatorSupervisorOption = coordination.CoordinatorSupervisorOption
type DeskCoordinatorSupervisor = coordination.DeskCoordinatorSupervisor

func currentSkillSHA() string { return coordination.CurrentSkillSHA() }

func revertAutoMergeGit(ctx context.Context, repo gitcheck.Repository, head, preMergeSHA, mergedSHA string) (string, error) {
	return coordination.RevertAutoMergeGit(ctx, repo, head, preMergeSHA, mergedSHA)
}

func synchronousIntakeJobBudget(timeout time.Duration) time.Duration {
	return coordination.SynchronousIntakeJobBudget(timeout)
}

type coordinationActions struct{ app *App }

func (c coordinationActions) Change(ctx context.Context, cmd Command) (transaction.Result, error) {
	if cmd.Action == "receive" {
		ctx = transaction.WithDelegatedTaskMessage(ctx)
	}
	return applyChange(c.app, ctx, cmd)
}

func (c coordinationActions) NewWork(ctx context.Context, tx pgx.Tx) transaction.Work {
	return c.app.transactions().NewWork(ctx, tx)
}

func (c coordinationActions) ReconcileReservedCommands(ctx context.Context) error {
	return reconcileReservedCommands(c.app, ctx)
}

type coordinationMerges struct{ app *App }

func (m coordinationMerges) Integrations(ctx context.Context, state json.RawMessage) []gitcheck.Integration {
	return m.app.mergeService().Integrations(ctx, state)
}

func (m coordinationMerges) MergeFromMail(ctx context.Context, r coordination.MergeRequest) (coordination.MergeResult, error) {
	resp, err := m.app.mergeService().MergeFromMail(ctx, integration.MergeRequest{
		Rev: r.Rev, Repo: r.Repo, Source: r.Source, Target: r.Target,
		SHA: r.SHA, TargetHead: r.TargetHead, SyncHead: r.SyncHead,
		UpdateCheckout: r.UpdateCheckout, Confirm: r.Confirm, CleanupWorktree: r.CleanupWorktree,
	})
	return coordination.MergeResult{Mode: resp.Mode, Verified: resp.Verified, MergedSHA: resp.MergedSHA}, err
}

func (m coordinationMerges) RevertAutoMerge(ctx context.Context, target, preMerge, merged string) (string, error) {
	return m.app.mergeService().RevertAutoMerge(ctx, target, preMerge, merged)
}

func (m coordinationMerges) IntegrationSuite(ctx context.Context, repo gitcheck.Repository, plan gitcheck.Integration, state json.RawMessage) error {
	_, err := integrationSuite(ctx, repo, plan, state)
	return err
}

func (a *App) coordination() *coordination.Services {
	if a == nil {
		return nil
	}
	a.coordOnce.Do(func() {
		a.coordService = &coordination.Services{
			Workspace: coordination.Workspace{
				DB: a.db, StateQuery: stateQuery, StateSummaryQuery: stateSummaryQuery, Project: a.project, AuthRoot: a.authRoot, Repos: a.repos,
				BranchResolver: branchesFor(a),
			},
			Actions: coordination.Actions{
				ActionExecutor: coordinationActions{app: a},
				RunnerControl:  runners(a),
			},
			MergeService: coordinationMerges{app: a},
			Host: coordination.Host{
				WarmupCtx:     a.warmupCtx,
				EventStream:   &a.stream,
				RuntimeHost:   a,
				OperatorTopic: sseTopicOperator,
				RunBackground: func(run func(context.Context)) {
					a.warmupMu.Lock()
					if a.warmupCtx == nil || a.warmupCtx.Err() != nil {
						a.warmupMu.Unlock()
						return
					}
					a.warmupWG.Add(1)
					a.warmupMu.Unlock()
					go func() {
						defer a.warmupWG.Done()
						run(a.warmupCtx)
					}()
				},
			},
		}
	})
	return a.coordService
}

func onboardingService(a *App) *onboarding.Service {
	return a.coordination().OnboardingService(a.onboardingProbes)
}
