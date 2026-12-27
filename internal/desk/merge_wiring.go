package desk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/danielgtaylor/huma/v2"
	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/commands"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/knowledge"
	"vernier/internal/desk/merge"
	"vernier/internal/desk/mergediag"
	"vernier/internal/desk/orchestration/integration"
	runner "vernier/internal/desk/orchestration/runners"
	"vernier/internal/desk/pgops"
	"vernier/internal/desk/plugindesk"
	deskruntime "vernier/internal/desk/runtime"
	"vernier/internal/desk/transaction"
	"vernier/internal/gitcheck"
	"vernier/internal/security"
	"vernier/pkg/pluginapi"
)

type mergeWorker struct{ integration.Worker }

func (w *mergeWorker) close() { w.Close() }

type mergeSearchObserver struct{ app *App }

func (o mergeSearchObserver) ActiveSearchRepo() (gitcheck.Repository, bool) {
	return searchFor(o.app).ActiveRepo()
}
func (o mergeSearchObserver) DefaultFallbackScope() string        { return searchFor(o.app).FallbackScope() }
func (o mergeSearchObserver) HybridIndex() *knowledge.HybridIndex { return searchFor(o.app).Hybrid }
func (o mergeSearchObserver) TriggerHybridWarmup()                { searchFor(o.app).StartWarmup() }
func (o mergeSearchObserver) ReadKnowledge(ctx context.Context) (knowledge.KnowledgeResponse, error) {
	return searchFor(o.app).ReadKnowledge(ctx)
}
func (o mergeSearchObserver) SyncHybridIndex(ctx context.Context, repo gitcheck.Repository, sha, scope string) (bool, []knowledge.SearchIssue, error) {
	return searchFor(o.app).Hybrid.Sync(ctx, repo, sha, scope)
}

type mergeCommandStore struct{ app *App }

func (c mergeCommandStore) ReserveMerge(ctx context.Context, actor, id string, input integration.MergeRequest, running bool) (*integration.MergeResponse, error) {
	existing, err := commandsFor(c.app).ReserveCommand(ctx, actor, "git_merge", id, input)
	if err != nil || existing == nil {
		return nil, err
	}
	if existing.Status == commandStatusReserved && running {
		return &integration.MergeResponse{Pending: true}, nil
	}
	replay, err := commands.ReplayCommand[integration.MergeResponse](existing)
	return &replay, err
}

func (c mergeCommandStore) RunReservedMerge(ctx context.Context, id string, run func() (integration.MergeResponse, bool, error)) {
	_, err := commands.RunReserved(ctx, commandsFor(c.app), id, func() (integration.MergeResponse, bool, error) {
		result, applied, err := run()
		return result, applied, mapAPIError(err)
	})
	pgops.LogNonFatalErrf(err, "merge.run_reserved(id=%s)", id)
}

func (c mergeCommandStore) ReceiveOOB(ctx context.Context, tx pgx.Tx, msg Command, external string, findings []security.AuditFinding) (int64, error) {
	prov := transaction.ProvenanceInput{
		Channel: "git", SenderKind: "human",
		IngressPrincipalID: oobMailAccount, AuthorPrincipalID: msg.Sender,
		Integrity: "untrusted", Confidentiality: "public",
		AuditFindings: findings, SuggestedTaskID: msg.Task,
	}
	_, id, _, err := c.app.transactions().NewWork(ctx, tx).ReceiveWithProvenance(msg, oobMailAccount, external, prov, true)
	return id, err
}

func (c mergeCommandStore) ReceiveConflict(ctx context.Context, tx pgx.Tx, msg Command, account, key string) error {
	_, _, err := c.app.transactions().NewWork(ctx, tx).ReceiveID(msg, account, key)
	return err
}

func (a *App) mergeService() *integration.Service {
	if a == nil {
		return nil
	}
	return &integration.Service{
		DB:                a.db,
		StateQuery:        stateQuery,
		StateSummaryQuery: stateSummaryQuery,
		Worker:            &a.merges.Worker,
		Repositories: integration.Repositories{
			Project:        a.project,
			Repos:          a.repos,
			BranchResolver: branchesFor(a),
			StopBranch:     a.workspace.StopBranch,
		},
		Observation: integration.Observation{
			DeliveryObserver: deliveryFor(a),
			SearchObserver:   mergeSearchObserver{app: a},
			Events:           &a.stream,
			CheckNoSecrets:   transaction.CheckNoSecrets,
			ListClaims: func(ctx context.Context, p deskkit.Principal) (knowledge.ClaimsListResponse, error) {
				return claimsFor(a).ListClaims(ctx, p, 0, "", nil, nil)
			},
		},
		Commands: integration.Commands{
			ReservedStatus:    commandStatusReserved,
			UncertainStatus:   commandStatusUncertain,
			MergeCommandStore: mergeCommandStore{app: a},
		},
		ExtractProposalPlanDraft: transaction.ExtractProposalPlanDraft,
		RevertAutoMergeGit:       revertAutoMergeGit,
		OnMergeCompleted:         a.handleMergeCompleted,
	}
}

func (a *App) handleMergeCompleted(ctx context.Context, ev integration.MergeCompletedEvent) {
	if a == nil || ev.Private || len(ev.TaskKeys) == 0 {
		return
	}
	rt := currentPlugins(a)
	if rt == nil || rt.TelegramBridge() == nil || a.db == nil {
		return
	}
	targetBranch := strings.TrimSpace(ev.TargetBranch)
	if targetBranch == "" {
		targetBranch = "main"
	}
	shortSHA := shortMergeSHA(ev.MergeSHA)
	seen := make(map[string]struct{}, len(ev.TaskKeys))
	q := dbgen.New(a.db)
	for _, rawKey := range ev.TaskKeys {
		taskKey, num, ok := normalizeMergeTaskKey(rawKey)
		if !ok {
			continue
		}
		if _, dup := seen[taskKey]; dup {
			continue
		}
		seen[taskKey] = struct{}{}
		// Fail-closed: emit only when task exists and public label lookup succeeds.
		n32 := int32(num)
		taskID, err := q.SubmitGetTaskIDByNumber(ctx, &n32)
		if err != nil || strings.TrimSpace(taskID) == "" {
			continue
		}
		label, err := q.NotifyGetTaskLabel(ctx, taskID)
		if err != nil || label.Number == nil || int(*label.Number) != num {
			continue
		}
		taskTitle := sanitizeNotifyText(label.Title, maxNotifyTitleRunes)
		rt.NotifyDeskEvent(plugindesk.DeskNotifyPayload{
			Kind:      pluginapi.NotifyEventShiftSummary,
			EventType: "merge_completed",
			TaskKey:   taskKey,
			Title:     fmt.Sprintf("Влита в %s", targetBranch),
			Body:      formatMergeCompletedSummary(taskKey, targetBranch, shortSHA, taskTitle),
			Rev:       ev.Rev,
			Private:   false,
		})
	}
}

func normalizeMergeTaskKey(raw string) (string, int, bool) {
	key := strings.ToUpper(strings.TrimSpace(raw))
	rest, ok := strings.CutPrefix(key, "VRN-")
	if !ok || rest == "" {
		return "", 0, false
	}
	num, err := strconv.Atoi(rest)
	if err != nil || num <= 0 {
		return "", 0, false
	}
	return fmt.Sprintf("VRN-%d", num), num, true
}

func shortMergeSHA(raw string) string {
	sha := strings.TrimSpace(raw)
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

func formatMergeCompletedSummary(taskKey, targetBranch, shortSHA, taskTitle string) string {
	base := fmt.Sprintf("Задача %s влита в %s", taskKey, targetBranch)
	if shortSHA != "" {
		base = fmt.Sprintf("Задача %s влита в %s (%s)", taskKey, targetBranch, shortSHA)
	}
	if taskTitle != "" {
		return base + " — " + taskTitle
	}
	return base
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
			result, err := applyChange(a, ctx, c)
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
