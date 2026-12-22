package branches

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/danielgtaylor/huma/v2"
	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/project"
	"vernier/internal/gitcheck"
)

type remoteModeCtxKey struct{}

// WithRemoteMode marks ctx as executing under remote server mode, disabling sync_checkout.
func WithRemoteMode(ctx context.Context, remote bool) context.Context {
	return context.WithValue(ctx, remoteModeCtxKey{}, remote)
}

func isRemoteMode(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	remote, _ := ctx.Value(remoteModeCtxKey{}).(bool)
	return remote
}

type ProjectBranchItem = project.ProjectBranchItem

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

func (a *Service) RegisterProjectBranchAPI(api huma.API) {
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
		resp, err := a.GetProjectBranch(ctx)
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
		MaxBodyBytes:     deskkit.MaxAPIBodyBytes,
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
		resp, err := a.PostProjectBranch(ctx, in.RawBody)
		if err != nil {
			return nil, err
		}
		return &projectBranchSwitchOutput{Body: resp}, nil
	})
}

func (a *Service) SetBranchMirror(base, active string) {
	a.BranchMu.Lock()
	a.BaseBranchName = strings.TrimSpace(base)
	a.ActiveBranchName = strings.TrimSpace(active)
	a.BranchMu.Unlock()
}

func (a *Service) PrimaryRepo() (gitcheck.Repository, bool) {
	if a == nil {
		return gitcheck.Repository{}, false
	}
	if a.Project != "" {
		if repo, ok := a.Repos[a.Project]; ok {
			return repo, true
		}
	}
	if len(a.Repos) == 1 {
		for _, repo := range a.Repos {
			return repo, true
		}
	}
	return gitcheck.Repository{}, false
}

func (a *Service) BaseBranch() string {
	if a == nil {
		return ""
	}
	a.BranchMu.RLock()
	base := strings.TrimSpace(a.BaseBranchName)
	a.BranchMu.RUnlock()
	if base != "" {
		return base
	}
	if repo, ok := a.PrimaryRepo(); ok {
		return strings.TrimSpace(repo.Branch)
	}
	return ""
}

func (a *Service) ActiveBranch() string {
	if a == nil {
		return ""
	}
	a.BranchMu.RLock()
	active := strings.TrimSpace(a.ActiveBranchName)
	a.BranchMu.RUnlock()
	if active != "" {
		return active
	}
	return a.BaseBranch()
}

func (a *Service) ActiveRepo() (gitcheck.Repository, bool) {
	repo, ok := a.PrimaryRepo()
	if !ok {
		return gitcheck.Repository{}, false
	}
	if active := a.ActiveBranch(); active != "" {
		repo.Branch = active
	}
	return repo, true
}

func (a *Service) RepoForBranch(repoKey, branch string) (gitcheck.Repository, bool) {
	r, ok := a.Repos[repoKey]
	if !ok {
		return gitcheck.Repository{}, false
	}
	if br := strings.TrimSpace(branch); br != "" {
		r.Branch = br
	}
	return r, true
}

func (a *Service) CheckoutStatus(ctx context.Context) (string, bool) {
	repo, ok := a.PrimaryRepo()
	if !ok || strings.TrimSpace(repo.Path) == "" {
		return "", false
	}
	return project.InspectCheckout(ctx, repo.Path)
}

func (a *Service) GetProjectBranch(ctx context.Context) (ProjectBranchGetResponse, error) {
	repo, ok := a.PrimaryRepo()
	if !ok || strings.TrimSpace(repo.Path) == "" {
		return ProjectBranchGetResponse{}, huma.Error400BadRequest("Локальный Git-репозиторий проекта не подключён.")
	}
	base := a.BaseBranch()
	active := a.ActiveBranch()

	taskCounts, otherRuns, err := a.loadBranchTaskMetadata(ctx, repo.Key, active)
	if err != nil {
		return ProjectBranchGetResponse{}, huma.Error500InternalServerError(deskkit.InternalAPIErrorMessage)
	}
	branches, err := project.ListLocalBranches(ctx, repo.Path, base, active, taskCounts)
	if err != nil {
		return ProjectBranchGetResponse{}, huma.Error500InternalServerError("Не удалось прочитать список локальных веток Git.")
	}
	checkoutBranch, checkoutDirty := project.InspectCheckout(ctx, repo.Path)
	return ProjectBranchGetResponse{
		BaseBranch:              base,
		ActiveBranch:            active,
		CheckoutBranch:          checkoutBranch,
		CheckoutDirty:           checkoutDirty,
		Branches:                branches,
		ActiveRunsOtherBranches: otherRuns,
	}, nil
}

func (a *Service) loadBranchTaskMetadata(ctx context.Context, repoKey, active string) (map[string]int, []ProjectBranchActiveRun, error) {
	taskCounts := map[string]int{}
	otherRuns := make([]ProjectBranchActiveRun, 0)
	if a.DB == nil {
		return taskCounts, otherRuns, nil
	}
	q := dbgen.New(a.DB)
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

func (a *Service) PostProjectBranch(ctx context.Context, rawBody []byte) (ProjectBranchSwitchResponse, error) {
	if a == nil || a.DB == nil {
		return ProjectBranchSwitchResponse{}, huma.Error503ServiceUnavailable("База данных недоступна.")
	}
	if a.Project == "" {
		return ProjectBranchSwitchResponse{}, huma.Error400BadRequest("Переключение рабочей ветки доступно только в режиме проекта.")
	}
	repo, ok := a.PrimaryRepo()
	if !ok || strings.TrimSpace(repo.Path) == "" {
		return ProjectBranchSwitchResponse{}, huma.Error400BadRequest("Локальный Git-репозиторий проекта не подключён.")
	}

	req, status, msg := decodeStrictBranchSwitchRequest(bytes.NewReader(rawBody))
	if status != 0 {
		return ProjectBranchSwitchResponse{}, huma.NewError(status, msg)
	}
	if err := project.ValidateBranchName(ctx, repo.Path, req.Branch); err != nil {
		return ProjectBranchSwitchResponse{}, huma.Error400BadRequest(err.Error())
	}

	a.BranchSwitchMu.Lock()
	defer a.BranchSwitchMu.Unlock()

	created, status, msg := project.EnsureTargetBranch(ctx, repo.Path, req.Branch, a.BaseBranch(), req.CreateFromBase)
	if status != 0 {
		return ProjectBranchSwitchResponse{}, huma.NewError(status, msg)
	}

	var updated dbgen.SetProjectActiveBranchRow
	var nextRev int64
	err := pgx.BeginFunc(ctx, a.DB, func(tx pgx.Tx) error {
		q := dbgen.New(tx)
		var txErr error
		updated, txErr = q.SetProjectActiveBranch(ctx, dbgen.SetProjectActiveBranchParams{
			Repo:         a.Project,
			ActiveBranch: req.Branch,
		})
		if txErr != nil {
			return txErr
		}
		nextRev, txErr = q.BumpDeskRev(ctx)
		return txErr
	})
	if err != nil {
		return ProjectBranchSwitchResponse{}, huma.Error500InternalServerError(deskkit.InternalAPIErrorMessage)
	}

	a.SetBranchMirror(updated.BaseBranch, updated.ActiveBranch)

	var synced bool
	var skipReason, checkoutBranch string
	if req.SyncCheckout {
		if isRemoteMode(ctx) {
			skipReason = "remote_mode_disabled"
			checkoutBranch, _ = project.InspectCheckout(ctx, repo.Path)
		} else {
			synced, skipReason, checkoutBranch = project.TrySyncMainCheckout(ctx, repo.Path, req.Branch)
		}
	} else {
		checkoutBranch, _ = project.InspectCheckout(ctx, repo.Path)
	}

	a.Publish(deskkit.StreamEvent{Rev: nextRev, Kind: "git"})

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
	raw, err := io.ReadAll(io.LimitReader(body, deskkit.MaxAPIBodyBytes+1))
	if err != nil {
		return ProjectBranchSwitchRequest{}, http.StatusBadRequest, "Не удалось прочитать тело запроса."
	}
	if int64(len(raw)) > deskkit.MaxAPIBodyBytes {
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
