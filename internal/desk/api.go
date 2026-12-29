package desk

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/tmaxmax/go-sse"

	"vernier/internal/desk/artifacts"
	"vernier/internal/desk/completion"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/integrations"
	"vernier/internal/desk/locale"
	"vernier/internal/desk/merge"
	"vernier/internal/desk/onboarding"
	"vernier/internal/desk/orchestration/coordination"
	"vernier/internal/desk/orchestration/delivery"
	"vernier/internal/desk/plugindesk"
	"vernier/internal/desk/projection"
	"vernier/internal/desk/reviewpolicy"
	"vernier/internal/desk/routes"
	"vernier/internal/desk/runtime"
	"vernier/internal/desk/transaction"
	"vernier/internal/desk/workspace"
	"vernier/internal/gitcheck"
	"vernier/internal/plugins"
	"vernier/internal/schedule"
	"vernier/pkg/pluginapi"
)

const (
	maxAPIBodyBytes         = deskkit.MaxAPIBodyBytes
	maxBackupUploadBytes    = 128 << 20
	internalAPIErrorMessage = deskkit.InternalAPIErrorMessage
)

var agentAllowedActions = routes.AgentAllowedActions

func mapAPIError(err error) error {
	return deskkit.MapAPIError(err)
}

func registerAPI(a *App, r chi.Router, host string) huma.API {
	r.Use(locale.Middleware)

	cfg := huma.DefaultConfig("Vernier Desk API", "1.0.0")
	cfg.OpenAPIPath = "/api/openapi"
	cfg.DocsPath = ""
	cfg.SchemasPath = ""
	cfg.CreateHooks = nil

	api := humachi.New(r, cfg)

	registerMailAPI(a, api, host)
	registerGitDiffAPI(a, api)
	if a.project != "" {
		registerWorkAPI(a, api)
		registerPlanCheck(a, api)
		registerHunkNotesAPI(a, api)
	}
	registerZonesAPI(a, api)

	intakeFor(a).RegisterIngestAPI(api)
	registerClaimsAPI(a, api)
	a.coordination().RegisterCoordinatorAPI(api, host)
	a.coordination().RegisterCoordinatorIntakeAPI(api)

	return api
}

func registerPRAPI(a *App, api huma.API) {
	svc := &integrations.PRService{
		DB: a.db, Project: a.project, Repos: a.repos,
		ActiveBranch: branchesFor(a).ActiveBranch, BaseBranch: branchesFor(a).BaseBranch, Lock: lockRepoMerge,
	}
	remote := integrations.PullRequests{Connect: func(ctx context.Context, url, provider string) (*gitcheck.PRProviderClient, gitcheck.PRAPIRemoteInfo, error) {
		client := *svc
		client.Provider = a.prProvider.Load()
		return client.ConnectForPrincipal(ctx, url, provider)
	}}

	integrations.RegisterPRAPI(api, svc, remote, func(ctx context.Context, raw []byte) (integrations.PublishResponse, error) {
		delivery := *svc
		if push := a.prPush.Load(); push != nil {
			delivery.Push = *push
		}
		return delivery.Publish(ctx, raw)
	})
}

func registerCoreFeatureRoutes(reg *RouteRegistry) {
	reg.MustRegisterAPI("capabilities", func(api huma.API, a *App) {
		huma.Register(api, huma.Operation{
			OperationID: "get-capabilities",
			Method:      http.MethodGet,
			Path:        "/api/capabilities",
			Summary:     "Read server operating mode and thin-client UI capabilities",
		}, func(ctx context.Context, _ *struct{}) (*struct{ Body routes.CapabilitiesResponse }, error) {
			policy := routes.ServerPolicyFromContext(ctx)
			if a != nil {
				if policy.ProjectPrefix == "" && strings.TrimSpace(a.identity.ProjectID) != "" {
					policy.ProjectPrefix = "/p/" + strings.TrimSpace(a.identity.ProjectID)
				}
				if len(policy.AuthProviders) == 0 {
					policy.AuthProviders = credentials(a).OAuthProviderNames()
				}
			}
			resp := routes.BuildCapabilities(policy, deskkit.PrincipalFromContext(ctx))
			return &struct{ Body routes.CapabilitiesResponse }{Body: resp}, nil
		})
	})
	reg.MustRegisterAPI("onboarding", func(api huma.API, a *App) {
		onboarding.RegisterAPI(api, onboardingService(a))
	})
	reg.MustRegisterAPI("workspace", func(api huma.API, a *App) {
		workspace.RegisterAPI(api, func(ctx context.Context, in workspace.Action) (workspace.Response, error) {
			repo, ok := branchesFor(a).ActiveRepo()
			if !ok || a.db == nil {
				return workspace.Response{}, deskkit.Conflict("Нет активного проекта")
			}
			project := workspace.ProjectContext{Queries: dbgen.New(a.db), Project: a.project, ConfigDir: a.coordination().CoordinatorEngine().ResolvedConfigDir()}
			return a.workspace.Execute(ctx, project, repo, in)
		})
	})
	reg.MustRegisterAPI("review-artifacts", registerReviewArtifactsAPI)
	reg.MustRegisterMux("review-artifacts-content", registerReviewArtifactsMux)
	reg.MustRegisterMux("backup", registerBackupMux)
}

type AgentMergeChecksResponse = merge.AgentMergeChecksResponse

func registerProjectRoutes(a *App, api huma.API, host string) {
	runtime.RegisterHookAPI(api, dbgen.New(a.db), a.project, func() string {
		if a.project == "" {
			return ""
		}
		return a.repos[a.project].Path
	})
	tx := a.transactions()
	runtime.RegisterPairAPI(api, tx)
	runtime.RegisterWaveAPI(api, tx)
	registerOOBAPI(a, api)
	runtime.RegisterRunnerAPI(api, runners(a), host)
	a.coordination().RegisterCoordinatorJournalAPI(api)
	branchesFor(a).RegisterProjectBranchAPI(api)
	registerPRAPI(a, api)
	merge.RegisterChecksAPI(api, branchesFor(a).PrimaryRepo, a.repos)
}

// OpenAPISpecJSON renders the complete OpenAPI 3.1 specification (including
// project-scoped work and plan-check routes) directly from the Huma v2 router
// without requiring a database connection.
func OpenAPISpecJSON() ([]byte, error) {
	host := runtime.DefaultDeskHost()
	app := &App{project: "project"}
	return runtime.FetchOpenAPISpecJSON(app.Handler(host), host, app.OperatorToken())
}

func reviewArtifacts(a *App) *artifacts.Service {
	if a == nil {
		return nil
	}
	return &artifacts.Service{DB: a.db}
}

func registerReviewArtifactsAPI(api huma.API, a *App) {
	artifacts.RegisterAPI(api, func() *artifacts.Service { return reviewArtifacts(a) })
}

func registerReviewArtifactsMux(mux *http.ServeMux, a *App) {
	mux.HandleFunc("GET /api/review-artifacts/{id}/content", reviewArtifacts(a).Content)
}

func isReviewArtifactContentPath(path string) bool { return artifacts.IsContentPath(path) }

func apiBodyLimitForRequest(r *http.Request) int64 {
	return runtime.APIBodyLimitForRequest(r, artifacts.MaxRequestBytes, maxBackupUploadBytes)
}

func resolveReviewArtifactImgPrincipal(a *App, r *http.Request, host string, p Principal) Principal {
	if p.Role == RoleUnknown && r.Method == http.MethodGet && isReviewArtifactContentPath(r.URL.Path) &&
		r.Header.Get("Sec-Fetch-Site") == "same-origin" && !credentials(a).IsRemote() &&
		credentials(a).HasValidOperatorSessionCookie(r, host) {
		return Principal{Role: RoleOperator, ID: "operator:session"}
	}
	return p
}

func binaryFreshness(a *App, ctx context.Context) (bool, string) {
	if a == nil || a.project == "" {
		return false, ""
	}
	repo, ok := a.repos[a.project]
	if !ok || repo.Path == "" || repo.Key == "demo" {
		return false, ""
	}
	return projection.DetectBinaryFreshnessCached(ctx, repo.Path, repo.Branch, GetBuildInfo())
}

type BuildInfo = projection.BuildInfo

func GetBuildInfo() BuildInfo     { return projection.GetBuildInfo() }
func SetBuildInfo(info BuildInfo) { projection.SetBuildInfo(info) }

const (
	CodeFactPending       = completion.CodeFactPending
	CodeFactIncluded      = completion.CodeFactIncluded
	SpecFactNotApplicable = completion.SpecFactNotApplicable
	SpecFactPending       = completion.SpecFactPending
	SpecFactPublished     = completion.SpecFactPublished
	SpecFactNeedsUpdate   = completion.SpecFactNeedsUpdate
	SpecFactUnknown       = completion.SpecFactUnknown
	SearchFactPending     = completion.SearchFactPending
	SearchFactFresh       = completion.SearchFactFresh
	SearchFactLagging     = completion.SearchFactLagging
	SearchFactFailed      = completion.SearchFactFailed
)

// ErrPublicationOutcomeUnknown is returned when automatic retry is blocked
// because the previous publication outcome is unknown.
var ErrPublicationOutcomeUnknown = delivery.ErrPublicationOutcomeUnknown

type CodeCompletionFact = completion.CodeCompletionFact
type SpecPublicationFact = completion.SpecPublicationFact
type SearchIndexFact = completion.SearchIndexFact
type TaskCompletionFacts = completion.TaskCompletionFacts

func BuildCodeCompletionFact(reviewedSHA, targetBranch, observedHead string, ancestor bool, verifiedAt *time.Time) CodeCompletionFact {
	return completion.BuildCodeCompletionFact(reviewedSHA, targetBranch, observedHead, ancestor, verifiedAt)
}

func NormalizeSpecPublicationFact(fact SpecPublicationFact) SpecPublicationFact {
	return completion.NormalizeSpecPublicationFact(fact)
}

func ComputeSearchIndexFact(repo, branch, targetSHA, indexedSHA string, lastErr error, checkedAt *time.Time) SearchIndexFact {
	return completion.ComputeSearchIndexFact(repo, branch, targetSHA, indexedSHA, lastErr, checkedAt)
}

func BuildTaskCompletionFacts(taskID, taskKey, acceptanceVerdict string, code CodeCompletionFact, spec SpecPublicationFact, search SearchIndexFact) TaskCompletionFacts {
	return completion.BuildTaskCompletionFacts(taskID, taskKey, acceptanceVerdict, code, spec, search)
}

type SpecPublicationTarget = delivery.SpecPublicationTarget
type SpecPublisher = delivery.SpecPublisher

func deliveryFor(a *App) *delivery.Service {
	if a == nil {
		return nil
	}
	return &delivery.Service{DB: a.db, Project: a.project, Repos: a.repos, Jira: deskkit.NormalizeCommentPublisher(a.jira), StateQuery: stateQuery, Facts: &a.facts, NewWork: a.transactions().NewWork, Publish: a.stream.Publish, BaseBranch: branchesFor(a).BaseBranch,
		ResolveSearchFact: func(ctx context.Context, repo, branch string) SearchIndexFact {
			return a.mergeService().ResolveSearchFactForRepo(ctx, repo, branch)
		}}
}

func (a *App) CompletionFacts(ctx context.Context) (map[string]TaskCompletionFacts, error) {
	return deliveryFor(a).CompletionFacts(ctx)
}

func (a *App) TaskCompletionFacts(ctx context.Context, taskIDOrKey string) (TaskCompletionFacts, bool, error) {
	return deliveryFor(a).TaskCompletionFacts(ctx, taskIDOrKey)
}

func (a *App) PublishSpecRevision(ctx context.Context, target SpecPublicationTarget, publish SpecPublisher) (SpecPublicationFact, error) {
	return deliveryFor(a).PublishSpecRevision(ctx, target, publish)
}

func (a *App) ResolveUnknownPublication(taskKey string, requestID int64, reviewedSHA, change, revision, publishedSHA string) SpecPublicationFact {
	return deliveryFor(a).ResolveUnknownPublication(taskKey, requestID, reviewedSHA, change, revision, publishedSHA)
}

type actionabilityInput struct {
	Repo          string `query:"repo" doc:"Repository key. Omit to include all repositories in this Desk"`
	Group         string `query:"group" enum:"mine,other,past" doc:"Filter items by group"`
	IncludeClosed bool   `query:"include_closed" doc:"Include history when no group is selected"`
	Offset        int    `query:"offset" minimum:"0" doc:"Number of matching items to skip"`
	Limit         int    `query:"limit" minimum:"0" doc:"Page size. Omit or use zero for 50"`
}

type actionabilityResponse struct {
	Items  []projection.TaskActionability `json:"items"`
	Counts projection.ActionabilityCounts `json:"counts" doc:"Totals across all groups in the repository scope before filtering the page"`
	Rev    int64                          `json:"rev"`
}

type actionabilityOutput struct {
	Body actionabilityResponse
}

func registerActionabilityAPI(api huma.API, a *App) {
	huma.Register(api, huma.Operation{
		OperationID: "get-actionability",
		Method:      http.MethodGet,
		Path:        "/api/actionability",
		Summary:     "List task actionability and exact group totals at one Desk revision",
		Errors:      []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusInternalServerError},
	}, func(ctx context.Context, in *actionabilityInput) (*actionabilityOutput, error) {
		if a.db == nil {
			return nil, huma.Error500InternalServerError(internalAPIErrorMessage)
		}
		result, err := readActionability(a, ctx, projection.ActionabilityListOptions{
			Repo: in.Repo, Group: projection.ActionabilityGroup(in.Group),
			IncludeClosed: in.IncludeClosed, Offset: in.Offset, Limit: in.Limit,
		})
		if err != nil {
			return nil, mapAPIError(err)
		}
		return &actionabilityOutput{Body: result}, nil
	})
}

func readActionability(a *App, ctx context.Context, opts projection.ActionabilityListOptions) (actionabilityResponse, error) {
	var page projection.TaskActionabilityPage
	var rev int64
	opts.TaskPrefixForRepo = func(repoKey string) string {
		return actionabilityTaskPrefix(a, repoKey)
	}
	// The revision read and loader must share the same MVCC snapshot.
	err := pgx.BeginTxFunc(ctx, a.db, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		q := dbgen.New(tx)
		var txErr error
		rev, txErr = q.GetDeskRev(ctx)
		if txErr != nil {
			return txErr
		}
		opts.Viewer, txErr = runtime.ResolveActionabilityViewer(ctx, q)
		if txErr != nil {
			return txErr
		}
		page, txErr = projection.LoadTaskActionability(ctx, tx, opts)
		return txErr
	})
	if err != nil {
		return actionabilityResponse{}, err
	}
	if a != nil {
		if coord := a.coordination(); coord != nil {
			if waiting := coord.CoordinatorEngine().CachedScheduleWaiting(); len(waiting) > 0 {
				page = projection.ApplyScheduleWaitingOverlay(page, scheduleWaitingBlockers(waiting, opts.Repo))
			}
		}
	}
	return actionabilityResponse{Items: page.Tasks, Counts: page.Counts, Rev: rev}, nil
}

func scheduleWaitingBlockers(waiting []schedule.Waiting, repoFilter string) []projection.ScheduleWaitingBlocker {
	raw := runtime.BuildScheduleWaitingBlockers(waiting, repoFilter, runtime.ScheduleWaitingReasonMap{
		Deadlock:      projection.ReasonScheduleDeadlock,
		PendingResult: projection.ReasonSchedulePendingResult,
		PathConflict:  projection.ReasonSchedulePathConflict,
	})
	blockers := make([]projection.ScheduleWaitingBlocker, len(raw))
	for i, b := range raw {
		blockers[i] = projection.ScheduleWaitingBlocker{
			Task: b.Task, Part: b.Part, Reason: b.Reason, Hint: b.Hint,
			BlockedByTask: b.BlockedByTask, BlockedByPart: b.BlockedByPart,
		}
	}
	return blockers
}

func actionabilityTaskPrefix(a *App, repoKey string) string {
	if repoKey == "" {
		repoKey = a.project
	}
	repo, ok := a.repos[repoKey]
	if !ok || repo.Path == "" {
		return ""
	}
	return reviewpolicy.LoadRepoPolicyForBranch(repo.Path, repo.Branch).EffectiveTaskPrefix()
}

func registerHunkNotesAPI(a *App, api huma.API) {
	tx := a.transactions()
	runtime.RegisterHunkNotesAPI(api, runtime.HunkNotesHandlers[transaction.OperatorHunkNotesListResponse, transaction.CreateOperatorHunkNoteInput, transaction.OperatorHunkNote, transaction.UpdateOperatorHunkNoteInput, transaction.DeleteOperatorHunkNoteResponse, transaction.PromoteOperatorHunkNoteInput, transaction.PromoteOperatorHunkNoteResponse]{
		List: func(ctx context.Context, q runtime.HunkNotesListQuery) (transaction.OperatorHunkNotesListResponse, error) {
			return tx.ListOperatorHunkNotes(ctx, transaction.ListOperatorHunkNotesInput{TaskRef: q.TaskRef, Part: q.Part, RequestID: q.RequestID, Status: q.Status})
		},
		Create: func(ctx context.Context, id string, req transaction.CreateOperatorHunkNoteInput) (transaction.OperatorHunkNote, error) {
			req.TaskRef = id
			return tx.CreateOperatorHunkNote(ctx, req)
		},
		Update: func(ctx context.Context, id string, nid int64, req transaction.UpdateOperatorHunkNoteInput) (transaction.OperatorHunkNote, error) {
			req.TaskRef, req.NoteID = id, nid
			return tx.UpdateOperatorHunkNote(ctx, req)
		},
		Delete: tx.DeleteOperatorHunkNote,
		Promote: func(ctx context.Context, id string, nid int64, req transaction.PromoteOperatorHunkNoteInput) (transaction.PromoteOperatorHunkNoteResponse, error) {
			req.TaskRef, req.NoteID = id, nid
			return tx.PromoteOperatorHunkNote(ctx, req)
		},
	})
}
func mountPluginsAPI(api huma.API, a *App) {
	plugindesk.RegisterAPI(api, func() (*plugindesk.Runtime, error) { return pluginsFor(a) })
}

type appTelegramActions struct {
	*runtime.TelegramDeskBridge
	app *App
}
var (
	_ plugindesk.TelegramExtendedDeskActions  = appTelegramActions{}
	_ plugindesk.TelegramCardDeskActions      = appTelegramActions{}
	_ plugindesk.TelegramQuestionDeskActions  = appTelegramActions{}
	_ plugindesk.TelegramStreamingDeskActions = appTelegramActions{}
)

func (a appTelegramActions) ListPendingCards(ctx context.Context) ([]plugindesk.TelegramActionCard, error) {
	cards, err := a.TelegramDeskBridge.ListPendingCards(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]plugindesk.TelegramActionCard, len(cards))
	for i, c := range cards {
		out[i] = plugindesk.TelegramActionCard{
			ID: c.ID, Kind: c.Kind, RiskLevel: c.RiskLevel, TaskKey: c.TaskKey,
			Part: c.Part, Title: c.Title, Summary: c.Summary, Confidentiality: c.Confidentiality,
		}
	}
	return out, nil
}

func (a appTelegramActions) ListPending(ctx context.Context) ([]plugindesk.TelegramPendingItem, error) {
	items, err := a.TelegramDeskBridge.ListPending(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]plugindesk.TelegramPendingItem, len(items))
	for i, it := range items {
		out[i] = plugindesk.TelegramPendingItem{
			GateLevel: it.GateLevel, Kind: it.Kind, TaskKey: it.TaskKey, Part: it.Part,
			Title: it.Title, Summary: it.Summary, QuestionID: it.QuestionID,
			ReviewID: it.ReviewID, Rev: it.Rev, Confidentiality: it.Confidentiality,
		}
	}
	return out, nil
}
func newAppTelegramActions(a *App) plugindesk.TelegramDeskActions {
	startTelegramActionCardPusher(a)
	startTelegramWatchPusher(a)
	return appTelegramActions{app: a, TelegramDeskBridge: runtime.NewTelegramDeskBridge(runtime.TelegramDeskDeps{
		Queries: func() (*dbgen.Queries, error) {
			if a == nil || a.db == nil {
				return nil, errors.New("telegram bridge: desk app database unavailable")
			}
			return dbgen.New(a.db), nil
		},
		WakeCoordinator: func(ctx context.Context, instruction string) (string, int, error) {
			resp, err := a.coordination().ChiefEngine().Wake(ctx, coordination.CoordinatorChiefWakeRequest{Instruction: instruction, IncludeIntake: false, Force: true})
			return resp.Turn.TurnSummary, len(resp.Cards), err
		},
		WakeCoordinatorStream: func(ctx context.Context, instruction string, onDelta func(delta string)) (string, int, error) {
			eng := a.coordination().ChiefEngine()
			return runtime.RunChiefWakeStream(ctx, eng.StreamHub(), func(runCtx context.Context) (string, int, error) {
				resp, err := eng.Wake(runCtx, coordination.CoordinatorChiefWakeRequest{Instruction: instruction, IncludeIntake: false, Force: true})
				return resp.Turn.TurnSummary, len(resp.Cards), err
			}, onDelta)
		},
		ApplyAnswer:          func(ctx context.Context, taskKey string, letterID int64, answer string, rev int64) error { _, err := applyChange(a, ctx, Command{Action: "answer", Task: taskKey, ID: letterID, Answer: answer, Rev: rev}); return err },
		ResolveRunnerTask:    func(ctx context.Context, taskKey string) (string, string, error) { return runners(a).ResolveRunnerTask(ctx, taskKey) },
		ApplyStopRun:         func(ctx context.Context, taskID string, runID int64, holder string, rev int64) error { _, err := applyChange(a, ctx, Command{Action: "stop", Task: taskID, Run: runID, Holder: holder, Rev: rev}); return err },
		StopRunnerBestEffort: func(taskID string, runID int64, holder string) { runners(a).StopRunnerWorkRunBestEffort(taskID, runID, holder) },
		ApplyDecision:        func(ctx context.Context, reviewID, rev int64, action, reason string) error { return applyTelegramDecision(a, ctx, reviewID, rev, action, reason) },
		DecideActionCard: func(ctx context.Context, cardID int64, decision string) (string, error) {
			if a == nil || a.db == nil {
				return "", errors.New("telegram bridge: desk app database unavailable")
			}
			chiefDecision := map[string]string{"approve": "accept", "dismiss": "reject"}[strings.ToLower(strings.TrimSpace(decision))]
			if chiefDecision == "" {
				return "", errors.New("telegram bridge: invalid action card decision")
			}
			card, err := dbgen.New(a.db).CoordinatorCardGetByID(ctx, cardID)
			if errors.Is(err, pgx.ErrNoRows) {
				return "", errors.New("карточка не найдена")
			}
			if err != nil {
				return "", err
			}
			if strings.EqualFold(strings.TrimSpace(card.Confidentiality), "private") {
				return "", errors.New("telegram bridge: private action card cannot be decided remotely")
			}
			res, err := a.coordination().ChiefEngine().DecideCard(ctx, cardID, coordination.CoordinatorCardDecideRequest{Decision: chiefDecision, ExpectedStateDigest: card.StateDigest, Note: "decided via Telegram"})
			if err != nil {
				return "", err
			}
			if note := strings.TrimSpace(res.ExecutionNote); note != "" {
				if chiefDecision == "reject" {
					return fmt.Sprintf("❌ Карточка #%d отклонена: %s", cardID, note), nil
				}
				return fmt.Sprintf("✅ Карточка #%d принята: %s", cardID, note), nil
			}
			return "", nil
		},
		SetCoordinatorPaused: func(ctx context.Context, paused bool) (string, error) {
			if a == nil || a.db == nil {
				return "", errors.New("telegram bridge: desk app database unavailable")
			}
			mode, reason := "armed", ""
			if paused {
				mode, reason = "paused", "paused via Telegram"
			}
			res, err := a.coordination().CoordinatorEngine().UpdateMode(ctx, coordination.CoordinatorModeRequest{Mode: mode, PauseReason: reason})
			return res.Mode, err
		},
		GetCoordinatorMode: func(ctx context.Context) (string, error) {
			if a == nil || a.db == nil {
				return "", errors.New("telegram bridge: desk app database unavailable")
			}
			st, err := dbgen.New(a.db).CoordinatorGetSettings(ctx)
			return st.Mode, err
		},
		ApproveDecisionAction: pluginapi.IngressDecisionApprove,
		ReturnDecisionAction:  pluginapi.IngressDecisionReturn,
	})}
}

func startTelegramActionCardPusher(a *App) {
	if a == nil || a.db == nil {
		return
	}
	a.warmupMu.Lock()
	ctx := a.warmupCtx
	if ctx == nil || ctx.Err() != nil {
		a.warmupMu.Unlock()
		return
	}
	a.warmupWG.Add(2)
	a.warmupMu.Unlock()
	evCh := make(chan coordination.StreamEvent, 32)
	go func() {
		defer a.warmupWG.Done()
		defer close(evCh)
		_ = a.stream.Subscribe(ctx, sse.Subscription{Client: &coordination.CoordinatorSSEAdapter{Events: evCh}, Topics: []string{sseTopicOperator}})
	}()
	go func() {
		defer a.warmupWG.Done()
		for ev := range evCh {
			if !ev.Private {
				if rt := currentPlugins(a); rt != nil && rt.TelegramBridge() != nil {
					rt.TelegramBridge().RecordProcessedEventKind(ev.Kind, 1)
				}
				if ev.Kind == "coordinator_card" && ev.Request > 0 {
					pushTelegramActionCardByID(ctx, a, ev.Request)
				}
			}
		}
	}()
}

func pushTelegramActionCardByID(ctx context.Context, a *App, cardID int64) {
	qCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if r, err := dbgen.New(a.db).CoordinatorCardGetByID(qCtx, cardID); err == nil {
		pushTelegramActionCards(qCtx, a, []coordination.CoordinatorActionCardView{{ID: r.ID, Kind: r.Kind, RiskLevel: r.RiskLevel, TaskKey: r.TaskKey, PartKey: r.PartKey, Title: r.Title, Summary: r.Summary, Confidentiality: r.Confidentiality, Status: r.Status}})
	}
}

func pushTelegramActionCards(ctx context.Context, a *App, cards []coordination.CoordinatorActionCardView) {
	rt := currentPlugins(a)
	if rt == nil || rt.TelegramBridge() == nil {
		return
	}
	for _, c := range cards {
		if c.ID > 0 && c.Status == "pending" && !strings.EqualFold(strings.TrimSpace(c.Confidentiality), "private") {
			if err := rt.TelegramBridge().NotifyActionCard(ctx, plugindesk.TelegramActionCard{ID: c.ID, Kind: c.Kind, RiskLevel: c.RiskLevel, TaskKey: c.TaskKey, Part: c.PartKey, Title: c.Title, Summary: c.Summary, Confidentiality: c.Confidentiality}, "live"); err != nil && !errors.Is(ctx.Err(), context.Canceled) {
				safeErr, _ := plugins.SanitizeEgressText(err.Error())
				slog.Warn(fmt.Sprintf("desk: telegram notify action card failed (card=%d kind=%s task=%s part=%s): %s", c.ID, c.Kind, c.TaskKey, c.PartKey, safeErr))
			}
		}
	}
}

func applyTelegramDecision(a *App, ctx context.Context, reviewID, rev int64, action, reason string) error {
	if a != nil && a.db != nil {
		q := dbgen.New(a.db)
		if crit, err := q.ResolveCriticalActionRequest(ctx, reviewID); err == nil {
			if st, sErr := q.CriticalGetGateStatus(ctx, dbgen.CriticalGetGateStatusParams{TaskID: crit.TaskID, Part: crit.Part}); sErr == nil && st == "pending" {
				_, err = applyChange(a, ctx, Command{Action: "decide_critical", Task: crit.TaskID, Plan: int(crit.PlanRev), Part: crit.Part, ID: reviewID, Verdict: action, ConfirmL3: true, PageSHA256: crit.PageSha256, Body: reason, Rev: rev, Sender: "human_direct"})
				return err
			}
		}
	}
	_, err := applyChange(a, ctx, Command{Action: action, ID: reviewID, Rev: rev, Body: reason, Sender: "human_direct"})
	return err
}
