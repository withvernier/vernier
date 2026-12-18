package desk

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"path"
	"strings"

	"github.com/danielgtaylor/huma/v2"
	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/dbgen"
	"vernier/internal/gitcheck"
)

// ProjectBranchItem describes one local branch in the connected repository.
type ProjectBranchItem struct {
	Name      string `json:"name"`
	HeadSHA   string `json:"head_sha" required:"false"`
	IsBase    bool   `json:"is_base"`
	IsActive  bool   `json:"is_active" required:"false"`
	TaskCount int    `json:"task_count" required:"false"`
}

// ProjectBranchActiveRun describes an active work run targeting a branch other than active_branch.
type ProjectBranchActiveRun struct {
	RunID        int64  `json:"run_id" required:"false"`
	Task         string `json:"task"`
	Title        string `json:"title,omitempty"`
	Part         string `json:"part" required:"false"`
	Holder       string `json:"holder" required:"false"`
	RunBranch    string `json:"run_branch" required:"false"`
	TargetBranch string `json:"target_branch"`
	BaseSHA      string `json:"base_sha" required:"false"`
}

// ProjectBranchGetResponse is returned by GET /api/project/branch.
type ProjectBranchGetResponse struct {
	BaseBranch              string                   `json:"base_branch"`
	ActiveBranch            string                   `json:"active_branch"`
	CheckoutBranch          string                   `json:"checkout_branch,omitempty"`
	CheckoutDirty           bool                     `json:"checkout_dirty" required:"false"`
	Branches                []ProjectBranchItem      `json:"branches" nullable:"false"`
	ActiveRunsOtherBranches []ProjectBranchActiveRun `json:"active_runs_other_branches" required:"false" nullable:"false"`
}

// ProjectBranchSwitchRequest is the strict JSON payload for POST /api/project/branch.
type ProjectBranchSwitchRequest struct {
	Branch         string `json:"branch"`
	CreateFromBase bool   `json:"create_from_base" required:"false"`
	SyncCheckout   bool   `json:"sync_checkout" required:"false"`
}

// ProjectBranchSwitchResponse is returned by POST /api/project/branch.
type ProjectBranchSwitchResponse struct {
	BaseBranch         string `json:"base_branch"`
	ActiveBranch       string `json:"active_branch"`
	Created            bool   `json:"created"`
	CheckoutSynced     bool   `json:"checkout_synced" required:"false"`
	CheckoutSkipReason string `json:"checkout_skip_reason,omitempty"`
	CheckoutBranch     string `json:"checkout_branch,omitempty"`
}

type projectBranchGetOutput struct {
	Body ProjectBranchGetResponse
}

type projectBranchSwitchInput struct {
	RawBody []byte
	Body    ProjectBranchSwitchRequest
}

type projectBranchSwitchOutput struct {
	Body ProjectBranchSwitchResponse
}

func init() {
	RegisterRouteACL(RouteACLRule{
		Method:       http.MethodGet,
		Path:         "/api/project/branch",
		AllowedRoles: []PrincipalRole{RoleOperator, RoleAgent},
	})
	RegisterRouteACL(RouteACLRule{
		Method:       http.MethodPost,
		Path:         "/api/project/branch",
		AllowedRoles: []PrincipalRole{RoleOperator},
	})
}

func (a *App) registerProjectBranchAPI(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "get-project-branch",
		Method:      http.MethodGet,
		Path:        "/api/project/branch",
		Summary:     "List local project branches, active/base branch state, and runs on other branches",
		Errors: []int{
			http.StatusBadRequest,
			http.StatusForbidden,
			http.StatusInternalServerError,
		},
	}, func(ctx context.Context, _ *struct{}) (*projectBranchGetOutput, error) {
		resp, err := a.getProjectBranch(ctx)
		if err != nil {
			return nil, err
		}
		return &projectBranchGetOutput{Body: resp}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:      "post-project-branch",
		Method:           http.MethodPost,
		Path:             "/api/project/branch",
		Summary:          "Switch or create the active working branch of the connected project (operator-only)",
		MaxBodyBytes:     maxAPIBodyBytes,
		SkipValidateBody: true,
		Errors: []int{
			http.StatusBadRequest,
			http.StatusForbidden,
			http.StatusNotFound,
			http.StatusConflict,
			http.StatusRequestEntityTooLarge,
			http.StatusInternalServerError,
			http.StatusServiceUnavailable,
		},
	}, func(ctx context.Context, in *projectBranchSwitchInput) (*projectBranchSwitchOutput, error) {
		resp, err := a.postProjectBranch(ctx, in.RawBody)
		if err != nil {
			return nil, err
		}
		return &projectBranchSwitchOutput{Body: resp}, nil
	})
}

func mustLoadExtraMigrationSQL(name string) string {
	raw, err := extraMigrationFS.ReadFile(path.Join(extraMigrationsDir, name))
	if err != nil {
		panic(fmt.Sprintf("read embedded extra migration %s: %v", name, err))
	}
	return string(raw)
}

func (a *App) setBranchMirror(base, active string) {
	a.branchMu.Lock()
	a.baseBranchName = strings.TrimSpace(base)
	a.activeBranchName = strings.TrimSpace(active)
	a.branchMu.Unlock()
}

func (a *App) primaryRepo() (gitcheck.Repository, bool) {
	if a == nil {
		return gitcheck.Repository{}, false
	}
	if a.project != "" {
		if repo, ok := a.repos[a.project]; ok {
			return repo, true
		}
	}
	if len(a.repos) == 1 {
		for _, repo := range a.repos {
			return repo, true
		}
	}
	return gitcheck.Repository{}, false
}

func (a *App) baseBranch() string {
	if a == nil {
		return ""
	}
	a.branchMu.RLock()
	base := strings.TrimSpace(a.baseBranchName)
	a.branchMu.RUnlock()
	if base != "" {
		return base
	}
	if repo, ok := a.primaryRepo(); ok {
		return strings.TrimSpace(repo.Branch)
	}
	return ""
}

func (a *App) activeBranch() string {
	if a == nil {
		return ""
	}
	a.branchMu.RLock()
	active := strings.TrimSpace(a.activeBranchName)
	a.branchMu.RUnlock()
	if active != "" {
		return active
	}
	return a.baseBranch()
}

func (a *App) activeRepo() (gitcheck.Repository, bool) {
	repo, ok := a.primaryRepo()
	if !ok {
		return gitcheck.Repository{}, false
	}
	if active := a.activeBranch(); active != "" {
		repo.Branch = active
	}
	return repo, true
}

func (a *App) repoForBranch(repoKey, branch string) (gitcheck.Repository, bool) {
	r, ok := a.repos[repoKey]
	if !ok {
		return gitcheck.Repository{}, false
	}
	if br := strings.TrimSpace(branch); br != "" {
		r.Branch = br
	}
	return r, true
}

func (a *App) checkoutStatus(ctx context.Context) (string, bool) {
	repo, ok := a.primaryRepo()
	if !ok || strings.TrimSpace(repo.Path) == "" {
		return "", false
	}
	return inspectRepoCheckout(ctx, repo.Path)
}

func (a *App) initProjectBranchesTx(ctx context.Context, q *dbgen.Queries) error {
	defaultBranch := ""
	if repo, ok := a.primaryRepo(); ok {
		defaultBranch = strings.TrimSpace(repo.Branch)
	}
	row, err := q.InitProjectBranches(ctx, dbgen.InitProjectBranchesParams{
		Repo:          a.project,
		DefaultBranch: defaultBranch,
	})
	if err != nil {
		return err
	}
	a.setBranchMirror(row.BaseBranch, row.ActiveBranch)
	return nil
}

func (a *App) getProjectBranch(ctx context.Context) (ProjectBranchGetResponse, error) {
	repo, ok := a.primaryRepo()
	if !ok || strings.TrimSpace(repo.Path) == "" {
		return ProjectBranchGetResponse{}, huma.Error400BadRequest("Локальный Git-репозиторий проекта не подключён.")
	}
	base := a.baseBranch()
	active := a.activeBranch()

	taskCounts, otherRuns, err := a.loadBranchTaskMetadata(ctx, repo.Key, active)
	if err != nil {
		return ProjectBranchGetResponse{}, huma.Error500InternalServerError(internalAPIErrorMessage)
	}
	branches, err := listLocalGitBranches(ctx, repo.Path, base, active, taskCounts)
	if err != nil {
		return ProjectBranchGetResponse{}, huma.Error500InternalServerError("Не удалось прочитать список локальных веток Git.")
	}
	checkoutBranch, checkoutDirty := inspectRepoCheckout(ctx, repo.Path)
	return ProjectBranchGetResponse{
		BaseBranch:              base,
		ActiveBranch:            active,
		CheckoutBranch:          checkoutBranch,
		CheckoutDirty:           checkoutDirty,
		Branches:                branches,
		ActiveRunsOtherBranches: otherRuns,
	}, nil
}

func (a *App) loadBranchTaskMetadata(ctx context.Context, repoKey, active string) (map[string]int, []ProjectBranchActiveRun, error) {
	taskCounts := map[string]int{}
	otherRuns := make([]ProjectBranchActiveRun, 0)
	if a.db == nil {
		return taskCounts, otherRuns, nil
	}
	q := dbgen.New(a.db)
	counts, err := q.CountOpenTasksByBranch(ctx, repoKey)
	if err != nil {
		return nil, nil, err
	}
	for _, c := range counts {
		taskCounts[c.Branch] = int(c.TaskCount)
	}
	runs, err := q.ListActiveRunsWithTargetBranch(ctx, repoKey)
	if err != nil {
		return nil, nil, err
	}
	for _, run := range runs {
		if run.TargetBranch == "" || run.TargetBranch == active {
			continue
		}
		taskKey := ""
		if run.Number != nil {
			taskKey = fmt.Sprintf("VRN-%d", *run.Number)
		}
		otherRuns = append(otherRuns, ProjectBranchActiveRun{
			RunID:        run.ID,
			Task:         taskKey,
			Title:        run.Title,
			Part:         run.Part,
			Holder:       run.Holder,
			RunBranch:    run.RunBranch,
			TargetBranch: run.TargetBranch,
			BaseSHA:      run.BaseSha,
		})
	}
	return taskCounts, otherRuns, nil
}

func (a *App) postProjectBranch(ctx context.Context, rawBody []byte) (ProjectBranchSwitchResponse, error) {
	if !principalFromContext(ctx).IsOperator() {
		return ProjectBranchSwitchResponse{}, huma.Error403Forbidden("Переключение активной ветки доступно только оператору.")
	}
	if a == nil || a.db == nil {
		return ProjectBranchSwitchResponse{}, huma.Error503ServiceUnavailable("База данных недоступна.")
	}
	if a.project == "" {
		return ProjectBranchSwitchResponse{}, huma.Error400BadRequest("Переключение рабочей ветки доступно только в режиме проекта.")
	}
	repo, ok := a.primaryRepo()
	if !ok || strings.TrimSpace(repo.Path) == "" {
		return ProjectBranchSwitchResponse{}, huma.Error400BadRequest("Локальный Git-репозиторий проекта не подключён.")
	}

	req, status, msg := decodeStrictBranchSwitchRequest(bytes.NewReader(rawBody))
	if status != 0 {
		return ProjectBranchSwitchResponse{}, huma.NewError(status, msg)
	}
	if err := validateProjectBranchName(ctx, repo.Path, req.Branch); err != nil {
		return ProjectBranchSwitchResponse{}, huma.Error400BadRequest(err.Error())
	}

	a.branchSwitchMu.Lock()
	defer a.branchSwitchMu.Unlock()

	created, status, msg := ensureTargetBranch(ctx, repo.Path, req.Branch, a.baseBranch(), req.CreateFromBase)
	if status != 0 {
		return ProjectBranchSwitchResponse{}, huma.NewError(status, msg)
	}

	var updated dbgen.SetProjectActiveBranchRow
	var nextRev int64
	err := pgx.BeginFunc(ctx, a.db, func(tx pgx.Tx) error {
		q := dbgen.New(tx)
		var txErr error
		updated, txErr = q.SetProjectActiveBranch(ctx, dbgen.SetProjectActiveBranchParams{
			Repo:         a.project,
			ActiveBranch: req.Branch,
		})
		if txErr != nil {
			return txErr
		}
		nextRev, txErr = q.BumpDeskRev(ctx)
		return txErr
	})
	if err != nil {
		return ProjectBranchSwitchResponse{}, huma.Error500InternalServerError(internalAPIErrorMessage)
	}

	a.setBranchMirror(updated.BaseBranch, updated.ActiveBranch)

	var synced bool
	var skipReason, checkoutBranch string
	if req.SyncCheckout {
		synced, skipReason, checkoutBranch = trySyncMainCheckout(ctx, repo.Path, req.Branch)
	} else {
		checkoutBranch, _ = inspectRepoCheckout(ctx, repo.Path)
	}

	a.publishEvent(StreamEvent{Rev: nextRev, Kind: "git"})

	return ProjectBranchSwitchResponse{
		BaseBranch:         updated.BaseBranch,
		ActiveBranch:       updated.ActiveBranch,
		Created:            created,
		CheckoutSynced:     synced,
		CheckoutSkipReason: skipReason,
		CheckoutBranch:     checkoutBranch,
	}, nil
}

func decodeStrictBranchSwitchRequest(body io.Reader) (ProjectBranchSwitchRequest, int, string) {
	raw, err := io.ReadAll(io.LimitReader(body, maxAPIBodyBytes+1))
	if err != nil {
		return ProjectBranchSwitchRequest{}, http.StatusBadRequest, "Не удалось прочитать тело запроса."
	}
	if int64(len(raw)) > maxAPIBodyBytes {
		return ProjectBranchSwitchRequest{}, http.StatusRequestEntityTooLarge, "Размер тела запроса превышает допустимый лимит."
	}
	var req ProjectBranchSwitchRequest
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		return ProjectBranchSwitchRequest{}, http.StatusBadRequest, "Некорректный JSON-запрос: допустимы только поля branch, create_from_base и sync_checkout."
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return ProjectBranchSwitchRequest{}, http.StatusBadRequest, "Тело запроса должно содержать один JSON-объект."
	}
	return req, 0, ""
}
