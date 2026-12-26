package desk

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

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
	reg.MustRegisterMux("review-artifacts", registerReviewArtifactsMux)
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

func resolveDefaultDeskPort() int {
	raw := strings.TrimSpace(os.Getenv("VRN_PORT"))
	if raw == "" {
		return 8791
	}
	p, err := strconv.Atoi(raw)
	if err != nil || p < 1 || p > 65535 {
		return 8791
	}
	return p
}

// OpenAPISpecJSON renders the complete OpenAPI 3.1 specification (including
// project-scoped work and plan-check routes) directly from the Huma v2 router
// without requiring a database connection.
func OpenAPISpecJSON() ([]byte, error) {
	host := fmt.Sprintf("127.0.0.1:%d", resolveDefaultDeskPort())
	app := &App{project: "project"}
	h := app.Handler(host)
	req := httptest.NewRequest(http.MethodGet, "http://"+host+"/api/openapi.json", nil)
	req.Host = host
	req.Header.Set("X-VRN-Desk", "1")
	req.Header.Set("Authorization", "Bearer "+app.OperatorToken())
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		return nil, fmt.Errorf("openapi export failed with HTTP %d: %s", rec.Code, rec.Body.String())
	}
	return rec.Body.Bytes(), nil
}

func reviewArtifacts(a *App) *artifacts.Service {
	if a == nil {
		return nil
	}
	return &artifacts.Service{DB: a.db}
}

func registerReviewArtifactsMux(mux *http.ServeMux, a *App) {
	service := reviewArtifacts(a)
	mux.HandleFunc("POST /api/review-artifacts", service.Create)
	mux.HandleFunc("GET /api/review-artifacts", service.List)
	mux.HandleFunc("GET /api/review-artifacts/{id}/content", service.Content)
}

func isReviewArtifactContentPath(path string) bool { return artifacts.IsContentPath(path) }

func apiBodyLimitForRequest(r *http.Request) int64 {
	if r != nil && r.Method == http.MethodPost {
		switch r.URL.Path {
		case "/api/review-artifacts":
			return artifacts.MaxRequestBytes
		case "/api/backup/verify", "/api/backup/restore":
			return maxBackupUploadBytes
		}
	}
	return maxAPIBodyBytes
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
		opts.Viewer, txErr = actionabilityViewer(ctx, q)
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
	blockers := make([]projection.ScheduleWaitingBlocker, 0, len(waiting))
	for _, w := range waiting {
		if repoFilter != "" && w.Repo != "" && w.Repo != repoFilter {
			continue
		}
		mapped, best, ok := selectScheduleWaitingReason(w.Reasons)
		if !ok {
			continue
		}
		blocker := projection.ScheduleWaitingBlocker{
			Task:   w.Task,
			Part:   w.Part,
			Reason: mapped,
			Hint:   strings.TrimSpace(w.UnblockHint),
		}
		if blocker.Hint == "" {
			blocker.Hint = strings.TrimSpace(best.Message)
		}
		if blocker.Hint == "" {
			blocker.Hint = strings.TrimSpace(w.Reason)
		}
		if best.Owner != nil {
			blocker.BlockedByTask = best.Owner.Task
			blocker.BlockedByPart = best.Owner.Part
		}
		blockers = append(blockers, blocker)
	}
	return blockers
}

func selectScheduleWaitingReason(reasons []schedule.Reason) (string, schedule.Reason, bool) {
	var (
		bestReason schedule.Reason
		bestMapped string
		bestPrio   int
	)
	for _, r := range reasons {
		var mapped string
		var prio int
		switch r.Code {
		case schedule.ReasonPendingResultDeadlock:
			mapped, prio = projection.ReasonScheduleDeadlock, 3
		case "pending_result":
			mapped, prio = projection.ReasonSchedulePendingResult, 2
		case "path_conflict":
			mapped, prio = projection.ReasonSchedulePathConflict, 1
		}
		if prio > bestPrio {
			bestMapped, bestReason, bestPrio = mapped, r, prio
		}
	}
	return bestMapped, bestReason, bestPrio > 0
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

func actionabilityViewer(ctx context.Context, q *dbgen.Queries) (string, error) {
	p := principalFromContext(ctx)
	id := strings.TrimSpace(p.ActorID)
	if p.CanReviewOrMerge() {
		if id == "" {
			return "local", nil
		}
		return id, nil
	}
	if !p.IsAgent() || id == "" {
		return "", nil
	}
	// An agent token can belong to a human. It only acts as a viewer of
	// assigned work when its actor is an active agent.
	actor, err := q.IdentityGetActor(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if actor.Kind == "agent" && actor.DisabledAt == nil {
		return id, nil
	}
	return "", nil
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
func mountPluginsMux(mux *http.ServeMux, a *App) {
	plugindesk.MountMux(mux, func() (*plugindesk.Runtime, error) { return pluginsFor(a) })
}

type appTelegramActions struct{ app *App }

func newAppTelegramActions(a *App) plugindesk.TelegramDeskActions { return &appTelegramActions{app: a} }
func (a *appTelegramActions) queries() (*dbgen.Queries, error) {
	if a == nil || a.app == nil || a.app.db == nil {
		return nil, errors.New("telegram bridge: desk app database unavailable")
	}
	return dbgen.New(a.app.db), nil
}
func (a *appTelegramActions) SendCoordinatorPrompt(ctx context.Context, text string) (string, error) {
	if _, err := a.queries(); err != nil || strings.TrimSpace(text) == "" {
		return "", cmp.Or(err, errors.New("telegram bridge: prompt text is empty"))
	}
	resp, err := a.app.coordination().ChiefEngine().Wake(telegramOperatorCtx(ctx), coordination.CoordinatorChiefWakeRequest{Instruction: strings.TrimSpace(text), IncludeIntake: true, Force: true})
	if err != nil {
		return "", err
	}
	fallback := map[bool]string{true: fmt.Sprintf("Координатор обработал запрос (карточек: %d).", len(resp.Cards)), false: "Сообщение передано Координатору."}[len(resp.Cards) > 0]
	return cmp.Or(strings.TrimSpace(resp.Turn.TurnSummary), fallback), nil
}
func (a *appTelegramActions) AnswerQuestion(ctx context.Context, taskKey, questionID, text string) (string, error) {
	q, err := a.queries()
	letterID, pErr := strconv.ParseInt(strings.TrimSpace(questionID), 10, 64)
	if err := cmp.Or(err, pErr); err != nil || letterID <= 0 {
		return "", cmp.Or(err, errors.New("telegram bridge: invalid question_id"))
	}
	if rev, rErr := q.GetDeskRev(ctx); rErr != nil {
		err = rErr
	} else {
		_, err = applyChange(a.app, telegramOperatorCtx(ctx), Command{Action: "answer", Task: strings.TrimSpace(taskKey), ID: letterID, Answer: strings.TrimSpace(text), Rev: rev})
	}
	return fmt.Sprintf("Ответ на вопрос #%d записан.", letterID), err
}
func (a *appTelegramActions) GetShiftStatus(ctx context.Context) (string, error) {
	q, err := a.queries()
	if err != nil {
		return "", err
	}
	rev, rErr := q.GetDeskRev(ctx)
	runs, aErr := q.DayListActiveRuns(ctx)
	reqs, qErr := q.DayListLifecycleRequests(ctx)
	blockers, bErr := q.DayListCriticalPriorities(ctx)
	if err := cmp.Or(rErr, aErr, qErr, bErr); err != nil {
		return "", err
	}
	pending := 0
	for _, r := range reqs {
		if strings.TrimSpace(r.Verdict) == "" {
			pending++
		}
	}
	lines := []string{fmt.Sprintf("Смена Vernier (rev %d)\nАктивных запусков: %d\nОжидают решения: %d\nКритических блокеров: %d", rev, len(runs), pending, len(blockers))}
	for i := range min(len(runs), 5) {
		lines = append(lines, fmt.Sprintf("- VRN-%d %s (run #%d)", runs[i].Number, runs[i].Part, runs[i].ID))
	}
	return strings.Join(lines, "\n"), nil
}
func (a *appTelegramActions) StopTaskRun(ctx context.Context, taskKey string) (string, error) {
	q, err := a.queries()
	if err != nil {
		return "", err
	}
	svc := runners(a.app)
	taskID, key, err := svc.ResolveRunnerTask(ctx, strings.TrimSpace(taskKey))
	if err != nil {
		return "", err
	}
	runs, err := q.HandoffListActiveRunsByTask(ctx, taskID)
	if err != nil || len(runs) == 0 {
		return fmt.Sprintf("Нет активных запусков для %s.", key), err
	}
	for _, run := range runs {
		rev, err := q.GetDeskRev(ctx)
		if err == nil {
			_, err = applyChange(a.app, telegramOperatorCtx(ctx), Command{Action: "stop", Task: taskID, Run: run.ID, Holder: run.Holder, Rev: rev})
		}
		if err != nil {
			return "", err
		}
		svc.StopRunnerWorkRunBestEffort(taskID, run.ID, run.Holder)
	}
	return fmt.Sprintf("Остановлено запусков для %s: %d.", key, len(runs)), nil
}
func (a *appTelegramActions) DecideReview(ctx context.Context, reviewID, rev int64, action, reason string) (string, error) {
	act := strings.ToLower(strings.TrimSpace(action))
	if _, err := a.queries(); err != nil || reviewID <= 0 || rev <= 0 || (act != pluginapi.IngressDecisionApprove && act != pluginapi.IngressDecisionReturn) {
		return "", cmp.Or(err, errors.New("telegram bridge: invalid decision parameters"))
	}
	_, err := applyChange(a.app, telegramOperatorCtx(ctx), Command{Action: act, ID: reviewID, Rev: rev, Body: strings.TrimSpace(reason), Sender: "human_direct"})
	return fmt.Sprintf("Решение %s для review #%d применено (origin=human_direct).", act, reviewID), err
}
func telegramOperatorCtx(ctx context.Context) context.Context {
	return deskkit.WithPrincipal(cmp.Or(ctx, context.Background()), deskkit.Principal{Role: deskkit.RoleOperator, ID: "operator:telegram"})
}
