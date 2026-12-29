package integrations

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/gitcheck"
)

const prDefaultRemote = "origin"

type PushFunc func(ctx context.Context, repo gitcheck.Repository, remote, source string, opts gitcheck.PushBranchOptions) (string, error)
type PRService struct {
	DB                       *pgxpool.Pool
	Project                  string
	Repos                    map[string]gitcheck.Repository
	ActiveBranch, BaseBranch func() string
	Lock                     func(context.Context, string) (func(), error)
	Push                     PushFunc
	Provider                 *ProviderConfig
}

type prPreviewInput struct {
	Repo   string `query:"repo" required:"false" doc:"Optional repository key"`
	Task   string `query:"task" required:"false" doc:"Optional task key (e.g. VRN-441)"`
	Source string `query:"source" required:"false" doc:"Source branch name"`
	Target string `query:"target" required:"false" doc:"Target branch name"`
	Mode   string `query:"mode" required:"false" doc:"PR mode: task or branch"`
}

type PreviewInput = prPreviewInput
type PreviewResponse = prPreviewResponse
type PublishRequest = prPublishRequest
type PublishResponse = prPublishResponse
type SyncRequest = prSyncRequest
type SyncResponse = prSyncResponse
type prDeliveryDTO struct {
	ID          int64               `json:"id" required:"false"`
	Status      string              `json:"status"`
	Provider    string              `json:"provider" required:"false"`
	Source      string              `json:"source"`
	Target      string              `json:"target"`
	HeadSHA     string              `json:"head_sha" required:"false"`
	CreatePRURL string              `json:"create_pr_url" required:"false"`
	PublishedAt string              `json:"published_at,omitempty"`
	MergedAt    string              `json:"merged_at,omitempty"`
	Tasks       []prDeliveryTaskDTO `json:"tasks" required:"false" nullable:"false"`
}

type prPreviewResponse struct {
	Provider    string                     `json:"provider"`
	RemoteURL   string                     `json:"remote_url" required:"false"`
	Source      string                     `json:"source"`
	Target      string                     `json:"target"`
	Title       string                     `json:"title"`
	Description string                     `json:"description"`
	CreatePRURL string                     `json:"create_pr_url" required:"false"`
	Ahead       int                        `json:"ahead"`
	Behind      int                        `json:"behind"`
	Commits     []gitcheck.PRPreviewCommit `json:"commits" required:"false" nullable:"false"`
	Files       []string                   `json:"files" required:"false" nullable:"false"`
	Checks      []gitcheck.PRPreviewCheck  `json:"checks" required:"false" nullable:"false"`
	Tasks       []prDeliveryTaskDTO        `json:"tasks" required:"false" nullable:"false"`
	Delivery    *prDeliveryDTO             `json:"delivery" required:"false"`
}

type prPublishRequest struct {
	Rev         int64  `json:"rev" required:"false"`
	Task        string `json:"task" required:"false"`
	Repo        string `json:"repo" required:"false"`
	Source      string `json:"source" required:"false"`
	Target      string `json:"target" required:"false"`
	Title       string `json:"title" required:"false"`
	Description string `json:"description" required:"false"`
	ConfirmL4   bool   `json:"confirm_l4"`
	Mode        string `json:"mode" required:"false"`
}

type prPublishResponse struct {
	Published   bool           `json:"published"`
	Provider    string         `json:"provider" required:"false"`
	HeadSHA     string         `json:"head_sha" required:"false"`
	CreatePRURL string         `json:"create_pr_url" required:"false"`
	Delivery    *prDeliveryDTO `json:"delivery" required:"false"`
}

type prSyncRequest struct {
	Task                string `json:"task" required:"false"`
	Repo                string `json:"repo" required:"false"`
	Source              string `json:"source" required:"false"`
	Target              string `json:"target" required:"false"`
	ConfirmSquashMerged bool   `json:"confirm_squash_merged" required:"false"`
}

type prSyncResponse struct {
	Status   string         `json:"status"`
	Merged   bool           `json:"merged"`
	Method   string         `json:"method,omitempty"`
	TaskKeys []string       `json:"task_keys" required:"false" nullable:"false"`
	Delivery *prDeliveryDTO `json:"delivery" required:"false"`
}

func (a *PRService) resolvePRRepo(repoKey string) (gitcheck.Repository, bool) {
	if a == nil {
		return gitcheck.Repository{}, false
	}
	repoKey = strings.TrimSpace(repoKey)
	if repoKey != "" {
		if repo, ok := a.Repos[repoKey]; ok {
			return repo, true
		}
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

func (a *PRService) Preview(ctx context.Context, in *prPreviewInput) (prPreviewResponse, error) {
	if !deskkit.PrincipalFromContext(ctx).IsOperator() {
		return prPreviewResponse{}, deskkit.Forbidden("PR preview is restricted to operator.")
	}
	if a == nil || a.DB == nil {
		return prPreviewResponse{}, deskkit.ServiceUnavailable("Database unavailable.")
	}
	repo, ok := a.resolvePRRepo(in.Repo)
	if !ok {
		return prPreviewResponse{}, deskkit.NotFound("Project repository is not connected.")
	}
	taskKey := strings.ToUpper(strings.TrimSpace(in.Task))
	source, target := a.resolvePRBranches(repo, in.Source, in.Target)
	if source == "" || target == "" {
		return prPreviewResponse{}, deskkit.BadRequest("Both source and target branches are required.")
	}

	preview, tasks, err := a.buildPRPreviewForRequest(ctx, repo, taskKey, source, target, in.Mode)
	if err != nil {
		return prPreviewResponse{}, deskkit.BadRequest(err.Error(), err)
	}

	delivery, err := a.lookupPRDelivery(ctx, repo.Key, source, target)
	if err != nil {
		return prPreviewResponse{}, deskkit.Internal(deskkit.InternalAPIErrorMessage, err)
	}

	commits := preview.Commits
	if commits == nil {
		commits = []gitcheck.PRPreviewCommit{}
	}
	files := preview.Files
	if files == nil {
		files = []string{}
	}
	outChecks := preview.Checks
	if outChecks == nil {
		outChecks = []gitcheck.PRPreviewCheck{}
	}
	if tasks == nil {
		tasks = []prDeliveryTaskDTO{}
	}
	return prPreviewResponse{
		Provider:    string(preview.Remote.Provider),
		RemoteURL:   preview.Remote.RemoteURL,
		Source:      preview.Source,
		Target:      preview.Target,
		Title:       preview.Title,
		Description: preview.Description,
		CreatePRURL: preview.CreatePRURL,
		Ahead:       preview.Ahead,
		Behind:      preview.Behind,
		Commits:     commits,
		Files:       files,
		Checks:      outChecks,
		Tasks:       tasks,
		Delivery:    delivery,
	}, nil
}

func (a *PRService) Publish(ctx context.Context, rawBody []byte) (prPublishResponse, error) {
	if !deskkit.PrincipalFromContext(ctx).CanReviewOrMerge() {
		return prPublishResponse{}, deskkit.Forbidden("PR publish is restricted to maintainer or admin.")
	}
	if a == nil || a.DB == nil {
		return prPublishResponse{}, deskkit.ServiceUnavailable("Database unavailable.")
	}
	var req prPublishRequest
	if err := decodeStrictJSON(bytes.NewReader(rawBody), &req); err != nil {
		return prPublishResponse{}, deskkit.BadRequest("Invalid JSON request body.", err)
	}
	if !req.ConfirmL4 {
		return prPublishResponse{}, deskkit.BadRequest("Explicit A4 confirmation (confirm_l4: true) is required.")
	}
	repo, ok := a.resolvePRRepo(req.Repo)
	if !ok {
		return prPublishResponse{}, deskkit.NotFound("Project repository is not connected.")
	}
	taskKey := strings.ToUpper(strings.TrimSpace(req.Task))
	mode := normalizePRPublishMode(req.Mode, taskKey)
	source, target := a.resolvePRBranches(repo, req.Source, req.Target)
	if errMsg := validatePRPublishParams(repo, source, target, mode); errMsg != "" {
		return prPublishResponse{}, deskkit.BadRequest(errMsg)
	}

	title, description, remoteInfo, tasks, err := a.preparePRPublishPackage(ctx, repo, taskKey, source, target, mode, req.Title, req.Description)
	if err != nil {
		return prPublishResponse{}, deskkit.BadRequest(err.Error(), err)
	}
	createURL := gitcheck.BuildCreatePRURL(remoteInfo, source, target, title, description)

	headSHA, pushErr := a.executePRPush(ctx, repo, source, target, mode, remoteInfo)
	if pushErr != nil {
		return prPublishResponse{}, deskkit.BadGateway(pushErr.Error(), pushErr)
	}

	provider := string(remoteInfo.Provider)
	if provider == "" {
		provider = string(gitcheck.PRProviderUnknown)
	}
	dto, dbErr := a.persistPRDeliveryWithTasks(ctx, dbgen.PRDeliveryUpsertPublishedParams{
		Repo:         repo.Key,
		TaskKey:      taskKey,
		SourceBranch: source,
		TargetBranch: target,
		Provider:     provider,
		RemoteUrl:    remoteInfo.RemoteURL,
		CreatePrUrl:  createURL,
		Title:        title,
		Description:  description,
		HeadSha:      headSHA,
	}, tasks)
	if dbErr != nil {
		return prPublishResponse{}, deskkit.Internal(deskkit.InternalAPIErrorMessage, dbErr)
	}
	return prPublishResponse{
		Published:   true,
		Provider:    dto.Provider,
		HeadSHA:     dto.HeadSHA,
		CreatePRURL: dto.CreatePRURL,
		Delivery:    &dto,
	}, nil
}

func (a *PRService) Sync(ctx context.Context, rawBody []byte) (prSyncResponse, error) {
	if !deskkit.PrincipalFromContext(ctx).CanReviewOrMerge() {
		return prSyncResponse{}, deskkit.Forbidden("PR sync is restricted to maintainer or admin.")
	}
	if a == nil || a.DB == nil {
		return prSyncResponse{}, deskkit.ServiceUnavailable("Database unavailable.")
	}
	var req prSyncRequest
	if err := decodeStrictJSON(bytes.NewReader(rawBody), &req); err != nil {
		return prSyncResponse{}, deskkit.BadRequest("Invalid JSON request body.", err)
	}
	repo, ok := a.resolvePRRepo(req.Repo)
	if !ok {
		return prSyncResponse{}, deskkit.NotFound("Project repository is not connected.")
	}
	source, target := a.resolvePRBranches(repo, req.Source, req.Target)
	if source == "" || target == "" {
		return prSyncResponse{}, deskkit.BadRequest("Both source and target branches are required.")
	}

	q := dbgen.New(a.DB)
	row, err := q.PRDeliveryGetByBranches(ctx, dbgen.PRDeliveryGetByBranchesParams{
		Repo:         repo.Key,
		SourceBranch: source,
		TargetBranch: target,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return prSyncResponse{Status: "not_found", Merged: false, TaskKeys: []string{}, Delivery: nil}, nil
	}
	if err != nil {
		return prSyncResponse{}, deskkit.Internal(deskkit.InternalAPIErrorMessage, err)
	}
	if row.Status == "merged" {
		dto := prDeliveryDTOFromFields(row.ID, row.Status, row.Provider, row.SourceBranch, row.TargetBranch, row.HeadSha, row.CreatePrUrl, row.PublishedAt, row.MergedAt)
		taskKeys := a.attachPRDeliveryTasks(ctx, q, &dto, row.TaskKey)
		return prSyncResponse{Status: "merged", Merged: true, TaskKeys: taskKeys, Delivery: &dto}, nil
	}

	mergeStatus, syncErr := a.executePRSyncCheck(ctx, repo, source, target, row.HeadSha)
	if syncErr != nil {
		return prSyncResponse{}, deskkit.BadGateway(syncErr.Error(), syncErr)
	}
	merged := mergeStatus.Merged || req.ConfirmSquashMerged
	method := mergeStatus.Method
	if !mergeStatus.Merged && req.ConfirmSquashMerged {
		method = "manual_squash"
	}
	if merged {
		updated, mErr := q.PRDeliveryMarkMerged(ctx, dbgen.PRDeliveryMarkMergedParams{
			Repo:         repo.Key,
			SourceBranch: source,
			TargetBranch: target,
		})
		if mErr != nil {
			return prSyncResponse{}, deskkit.Internal(deskkit.InternalAPIErrorMessage, mErr)
		}
		dto := prDeliveryDTOFromFields(updated.ID, updated.Status, updated.Provider, updated.SourceBranch, updated.TargetBranch, updated.HeadSha, updated.CreatePrUrl, updated.PublishedAt, updated.MergedAt)
		taskKeys := a.attachPRDeliveryTasks(ctx, q, &dto, updated.TaskKey)
		return prSyncResponse{Status: "merged", Merged: true, Method: method, TaskKeys: taskKeys, Delivery: &dto}, nil
	}
	dto := prDeliveryDTOFromFields(row.ID, row.Status, row.Provider, row.SourceBranch, row.TargetBranch, row.HeadSha, row.CreatePrUrl, row.PublishedAt, row.MergedAt)
	taskKeys := a.attachPRDeliveryTasks(ctx, q, &dto, row.TaskKey)
	return prSyncResponse{Status: "published", Merged: false, TaskKeys: taskKeys, Delivery: &dto}, nil
}

func validatePRPublishParams(repo gitcheck.Repository, source, target, mode string) string {
	if source == "" || target == "" {
		return "Both source and target branches are required."
	}
	if source == target {
		return "Source and target branches must differ."
	}
	if gitcheck.IsProtectedBranch(source) {
		return "Refusing to publish protected branch (main, master, develop)."
	}
	if mode != "" && mode != "task" && mode != "branch" {
		return "Invalid mode; expected task or branch."
	}
	if repo.Branch != "" && source == repo.Branch && mode != "branch" {
		return "Refusing to publish repository target branch without branch mode."
	}
	return ""
}

func (a *PRService) preparePRPublishMetadata(
	ctx context.Context,
	repo gitcheck.Repository,
	taskKey, source, target, rawTitle, rawDesc string,
) (title, description string, remoteInfo gitcheck.PRRemoteInfo, err error) {
	if _, err := repo.Head(ctx, source); err != nil {
		return "", "", gitcheck.PRRemoteInfo{}, err
	}
	remoteInfo, _ = gitcheck.DetectPRRemote(ctx, repo, prDefaultRemote)
	title = gitcheck.SanitizePRText(strings.TrimSpace(rawTitle))
	description = gitcheck.SanitizePRText(strings.TrimSpace(rawDesc))
	if title == "" || description == "" {
		checks := a.loadPRTaskChecks(ctx, taskKey)
		preview, pErr := gitcheck.BuildPRPreviewData(ctx, repo, prDefaultRemote, source, target, checks)
		if pErr != nil {
			return "", "", gitcheck.PRRemoteInfo{}, pErr
		}
		if title == "" {
			title = preview.Title
		}
		if description == "" {
			description = preview.Description
		}
		remoteInfo = preview.Remote
	}
	return title, description, remoteInfo, nil
}

func (a *PRService) executePRPush(ctx context.Context, repo gitcheck.Repository, source, target, mode string, remoteInfo gitcheck.PRRemoteInfo) (string, error) {
	unlock, err := a.Lock(ctx, repo.Path)
	if err != nil {
		return "", err
	}
	defer unlock()
	push := a.Push
	if push == nil {
		push = gitcheck.PushBranch
	}
	scopedToken, tokErr := a.resolveActorScopedPRToken(ctx, string(remoteInfo.Provider), remoteInfo.Host)
	if tokErr != nil {
		slog.Warn(fmt.Sprintf("prpublish: failed to resolve scoped actor secret for %s/%s: %v", remoteInfo.Provider, remoteInfo.Host, tokErr))
	}
	return push(ctx, repo, prDefaultRemote, source, gitcheck.PushBranchOptions{
		Mode:         mode,
		TargetBranch: target,
		ScopedToken:  scopedToken,
	})
}

func (a *PRService) executePRSyncCheck(ctx context.Context, repo gitcheck.Repository, source, target, savedSHA string) (gitcheck.RemoteMergeStatus, error) {
	unlock, err := a.Lock(ctx, repo.Path)
	if err != nil {
		return gitcheck.RemoteMergeStatus{}, err
	}
	defer unlock()

	var fetchErr error
	if remoteInfo, err := gitcheck.DetectPRRemote(ctx, repo, prDefaultRemote); err == nil {
		tok, tokErr := a.resolveActorScopedPRToken(ctx, string(remoteInfo.Provider), remoteInfo.Host)
		if tokErr != nil {
			slog.Warn(fmt.Sprintf("prpublish: failed to resolve scoped actor secret for %s/%s: %v", remoteInfo.Provider, remoteInfo.Host, tokErr))
		}
		if tok != "" {
			fetchErr = gitcheck.FetchOriginWithOptions(ctx, repo, prDefaultRemote, gitcheck.FetchOriginOptions{
				ScopedToken: tok,
			})
		} else {
			fetchErr = gitcheck.FetchOrigin(ctx, repo, prDefaultRemote)
		}
	} else {
		fetchErr = gitcheck.FetchOrigin(ctx, repo, prDefaultRemote)
	}
	if fetchErr != nil {
		return gitcheck.RemoteMergeStatus{}, fetchErr
	}
	sha := strings.TrimSpace(savedSHA)
	if sha == "" {
		head, err := repo.Head(ctx, source)
		if err != nil {
			return gitcheck.RemoteMergeStatus{}, err
		}
		sha = head
	}
	return gitcheck.CheckRemoteMerged(ctx, repo, prDefaultRemote, target, sha)
}

func (a *PRService) loadPRTaskChecks(ctx context.Context, taskKey string) []gitcheck.PRPreviewCheck {
	if taskKey == "" || a == nil || a.DB == nil {
		return []gitcheck.PRPreviewCheck{}
	}
	q := dbgen.New(a.DB)
	seen := make(map[string]struct{})
	out := make([]gitcheck.PRPreviewCheck, 0)
	if rows, err := q.PRDeliveryListTaskChecks(ctx, taskKey); err == nil {
		for _, r := range rows {
			seen[r.Name] = struct{}{}
			out = append(out, gitcheck.PRPreviewCheck{Name: r.Name, Passed: r.Passed})
		}
	}
	if rows, err := q.PRDeliveryListRunChecks(ctx, taskKey); err == nil {
		for _, r := range rows {
			if _, ok := seen[r.Name]; ok {
				continue
			}
			out = append(out, gitcheck.PRPreviewCheck{Name: r.Name, Passed: r.Passed})
		}
	}
	return out
}

func (a *PRService) lookupPRDelivery(ctx context.Context, repoKey, source, target string) (*prDeliveryDTO, error) {
	q := dbgen.New(a.DB)
	row, err := q.PRDeliveryGetByBranches(ctx, dbgen.PRDeliveryGetByBranchesParams{
		Repo:         repoKey,
		SourceBranch: source,
		TargetBranch: target,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	dto := prDeliveryDTOFromFields(row.ID, row.Status, row.Provider, row.SourceBranch, row.TargetBranch, row.HeadSha, row.CreatePrUrl, row.PublishedAt, row.MergedAt)
	a.attachPRDeliveryTasks(ctx, q, &dto, row.TaskKey)
	return &dto, nil
}

func prDeliveryDTOFromFields(
	id int64,
	status, provider, source, target, headSHA, createPRURL string,
	publishedAt, mergedAt *time.Time,
) prDeliveryDTO {
	dto := prDeliveryDTO{
		ID:          id,
		Status:      status,
		Provider:    provider,
		Source:      source,
		Target:      target,
		HeadSHA:     headSHA,
		CreatePRURL: createPRURL,
		Tasks:       []prDeliveryTaskDTO{},
	}
	if publishedAt != nil {
		dto.PublishedAt = publishedAt.UTC().Format(time.RFC3339)
	}
	if mergedAt != nil {
		dto.MergedAt = mergedAt.UTC().Format(time.RFC3339)
	}
	return dto
}

func decodeStrictJSON(r io.Reader, dst any) error {
	dec := json.NewDecoder(r)
	if err := dec.Decode(dst); err != nil {
		return err
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return errors.New("trailing JSON data")
	}
	return nil
}
