package desk

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/danielgtaylor/huma/v2"
	"github.com/jackc/pgx/v5"
	"github.com/tmaxmax/go-sse"

	"vernier/internal/desk/artifacts"
	"vernier/internal/desk/commands"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/knowledge"
	"vernier/internal/desk/merge"
	"vernier/internal/desk/mergediag"
	"vernier/internal/desk/orchestration/integration"
	runner "vernier/internal/desk/orchestration/runners"
	"vernier/internal/desk/pgops"
	deskruntime "vernier/internal/desk/runtime"
	"vernier/internal/desk/transaction"
	"vernier/internal/gitcheck"
	"vernier/internal/security"
)

type mergeWorker struct{ integration.Worker }

func (w *mergeWorker) close() { w.Close() }

func (a *App) mergeService() *integration.Service {
	if a == nil {
		return nil
	}
	delivery := deliveryFor(a)
	branches := branchesFor(a)
	return &integration.Service{
		DB:         a.db,
		StateQuery: stateQuery,
		Worker:     &a.merges.Worker,
		Repositories: integration.Repositories{
			Project:       a.project,
			Repos:         a.repos,
			ActiveBranch:  branches.ActiveBranch,
			BaseBranch:    branches.BaseBranch,
			PrimaryRepo:   branches.PrimaryRepo,
			RepoForBranch: branches.RepoForBranch,
			ActiveRepo:    branches.ActiveRepo,
			StopBranch:    a.workspace.StopBranch,
		},
		Observation: integration.Observation{
			CompletionStore:      delivery.CompletionStore,
			RefreshKnowledge:     delivery.RefreshKnowledge,
			CheckNoSecrets:       transaction.CheckNoSecrets,
			ActiveSearchRepo:     func() (gitcheck.Repository, bool) { return a.search().ActiveRepo() },
			DefaultFallbackScope: func() string { return a.search().FallbackScope() },
			HybridIndex:          func() *knowledge.HybridIndex { return a.search().Hybrid },
			ReadKnowledge:        func(ctx context.Context) (knowledge.KnowledgeResponse, error) { return a.search().ReadKnowledge(ctx) },
			TriggerHybridWarmup:  func() { a.search().StartWarmup() },
			SyncHybridIndex: func(ctx context.Context, repo gitcheck.Repository, sha, scope string) (bool, []knowledge.SearchIssue, error) {
				return a.search().Hybrid.Sync(ctx, repo, sha, scope)
			},
			ListClaims: func(ctx context.Context, p deskkit.Principal) (knowledge.ClaimsListResponse, error) {
				return claimsFor(a).ListClaims(ctx, p, 0, "", nil, nil)
			},
			PublishEvent:       a.stream.Publish,
			OperatorSubscriber: func() func(context.Context, sse.MessageWriter) error { return mergeSubscriber(a) },
		},
		Commands: integration.Commands{
			ReservedStatus: commandStatusReserved, UncertainStatus: commandStatusUncertain,
			ReserveMerge: func(ctx context.Context, actor, id string, input integration.MergeRequest, running bool) (*integration.MergeResponse, error) {
				existing, err := commandsFor(a).ReserveCommand(ctx, actor, "git_merge", id, input)
				if err != nil || existing == nil {
					return nil, err
				}
				if existing.Status == commandStatusReserved && running {
					return &integration.MergeResponse{Pending: true}, nil
				}
				replay, err := commands.ReplayCommand[integration.MergeResponse](existing)
				return &replay, err
			},
			RunReservedMerge: func(ctx context.Context, id string, run func() (integration.MergeResponse, bool, error)) {
				_, _ = commands.RunReserved(ctx, commandsFor(a), id, func() (integration.MergeResponse, bool, error) {
					result, applied, err := run()
					return result, applied, mapAPIError(err)
				})
			},
			ReceiveOOB: func(ctx context.Context, tx pgx.Tx, msg Command, external string, findings []security.AuditFinding) (int64, error) {
				prov := transaction.ProvenanceInput{
					Channel: "git", SenderKind: "human",
					IngressPrincipalID: oobMailAccount, AuthorPrincipalID: msg.Sender,
					Integrity: "untrusted", Confidentiality: "public",
					AuditFindings: findings, SuggestedTaskID: msg.Task,
				}
				_, id, _, err := a.transactions().NewWork(ctx, tx).ReceiveWithProvenance(msg, oobMailAccount, external, prov, true)
				return id, err
			},
			ReceiveConflict: func(ctx context.Context, tx pgx.Tx, msg Command, account, key string) error {
				_, _, err := a.transactions().NewWork(ctx, tx).ReceiveID(msg, account, key)
				return err
			},
		},
		ReviewArtifacts:          func() *artifacts.Service { return reviewArtifacts(a) },
		ExtractProposalPlanDraft: transaction.ExtractProposalPlanDraft,
		RevertAutoMergeGit:       revertAutoMergeGit,
		LogNonFatalErr:           pgops.LogNonFatalErr,
	}
}

func mergeSubscriber(a *App) func(context.Context, sse.MessageWriter) error {
	b := a.stream.Current()
	if b == nil {
		return nil
	}
	return func(ctx context.Context, w sse.MessageWriter) error {
		return b.Subscribe(ctx, sse.Subscription{Client: w, Topics: []string{sseTopicOperator}})
	}
}

const (
	l4CodeMissingCmd   = mergediag.MissingCmd
	l4CodeCheckFailed  = mergediag.CheckFailed
	l4CodeDirtyEval    = mergediag.DirtyEval
	l4ArtifactGroupKey = integration.ArtifactGroupKey
	oobMailAccount     = integration.OOBMailAccount
)

type oobDriftCheckInput struct {
	ID string `path:"id"`
}

type oobDriftCheckOutput struct {
	Body integration.OobDriftCheckResponse
}

func registerOOBAPI(a *App, api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "post-oob-check-drift",
		Method:      http.MethodPost,
		Path:        "/api/oob/{id}/check-drift",
		Summary:     "Run Reflexion drift, stale claim, and active task overlap check for an out-of-band commit",
		Errors: []int{
			http.StatusBadRequest,
			http.StatusForbidden,
			http.StatusNotFound,
			http.StatusConflict,
			http.StatusInternalServerError,
		},
	}, func(ctx context.Context, in *oobDriftCheckInput) (*oobDriftCheckOutput, error) {
		p := principalFromContext(ctx)
		if !p.IsOperator() && !p.IsAgent() {
			return nil, huma.Error403Forbidden("Недостаточно прав для проверки дрейфа.")
		}
		rawID := strings.TrimSpace(in.ID)
		if rawID == "" {
			return nil, huma.Error400BadRequest("Укажите идентификатор или SHA коммита.")
		}
		resp, err := a.mergeService().CheckOOBDrift(ctx, deskkit.Principal(p), rawID)
		if errors.Is(err, integration.ErrOOBNotFound) {
			return nil, huma.Error404NotFound(err.Error())
		}
		if err != nil {
			return nil, mapAPIError(err)
		}
		return &oobDriftCheckOutput{Body: resp}, nil
	})
}

func (a *App) WatchGit(ctx context.Context) {
	a.mergeService().WatchGit(ctx)
}

func lockRepoMerge(ctx context.Context, repoPath string) (func(), error) {
	return integration.LockRepoMerge(ctx, repoPath)
}

func integrationSuite(ctx context.Context, repo gitcheck.Repository, plan gitcheck.Integration, data json.RawMessage) (merge.Suite, error) {
	return integration.IntegrationSuite(ctx, repo, plan, data)
}

func runReadOnlyGit(ctx context.Context, dir string, args ...string) (string, error) {
	return integration.RunReadOnlyGit(ctx, dir, args...)
}

func annotatePlanMergeWarnings(raw json.RawMessage, repos map[string]gitcheck.Repository) (json.RawMessage, error) {
	return integration.AnnotatePlanMergeWarnings(raw, repos)
}

func hasRequiredPlanChecks(row Criteria) bool {
	return integration.HasRequiredPlanChecks(row)
}

type runnerManager = runner.Manager

func runners(a *App) *runner.Service {
	return &runner.Service{
		Manager:        &a.runners,
		DB:             a.db,
		Project:        a.project,
		Repos:          a.repos,
		RepoForBranch:  branchesFor(a).RepoForBranch,
		CheckNoSecrets: transaction.CheckNoSecrets,
		Change: func(ctx context.Context, c Command) (int64, error) {
			result, err := a.change(ctx, c)
			return result.Run, err
		},
		PublishEvent: a.stream.Publish,
		DefaultPort:  defaultListenPort,
	}
}

// RunnerPresetInfo preserves the Desk API for available runner presets.
type RunnerPresetInfo = deskruntime.RunnerPresetInfo

// RunnerSession is the public snapshot of a Desk-launched process.
type RunnerSession = deskruntime.RunnerSession

type RunnersListResponse = deskruntime.RunnersListResponse
type RunnerLaunchRequest = deskruntime.RunnerLaunchRequest
