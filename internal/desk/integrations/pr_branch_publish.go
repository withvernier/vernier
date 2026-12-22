package integrations

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/gitcheck"
	"vernier/internal/gitcheck/prpublish"
	"vernier/internal/runtimeconfig"
)

type prDeliveryTaskDTO struct {
	TaskKey      string `json:"task_key"`
	Title        string `json:"title,omitempty"`
	SourceBranch string `json:"source_branch,omitempty"`
	ReviewedSHA  string `json:"reviewed_sha,omitempty"`
}

func (a *PRService) resolvePRBranches(repo gitcheck.Repository, rawSource, rawTarget string) (string, string) {
	source := strings.TrimSpace(rawSource)
	target := strings.TrimSpace(rawTarget)
	if source == "" {
		source = a.ActiveBranch()
	}
	if target == "" {
		target = a.BaseBranch()
	}
	if target == "" {
		target = strings.TrimSpace(repo.Branch)
	}
	return source, target
}

func normalizePRPublishMode(rawMode, taskKey string) string {
	mode := strings.ToLower(strings.TrimSpace(rawMode))
	if mode == "" && taskKey == "" {
		return "branch"
	}
	return mode
}

func isPRBranchMode(mode, taskKey string) bool {
	return strings.EqualFold(strings.TrimSpace(mode), "branch") || strings.TrimSpace(taskKey) == ""
}

func (a *PRService) buildPRPreviewForRequest(
	ctx context.Context,
	repo gitcheck.Repository,
	taskKey, source, target, rawMode string,
) (gitcheck.PRPreviewData, []prDeliveryTaskDTO, error) {
	if !isPRBranchMode(rawMode, taskKey) {
		checks := a.loadPRTaskChecks(ctx, taskKey)
		preview, err := gitcheck.BuildPRPreviewData(ctx, repo, prDefaultRemote, source, target, checks)
		if err != nil {
			return gitcheck.PRPreviewData{}, nil, err
		}
		tasks := a.loadSinglePRTaskList(ctx, repo.Key, taskKey, source)
		return preview, tasks, nil
	}

	preview, err := gitcheck.BuildPRPreviewData(ctx, repo, prDefaultRemote, source, target, nil)
	if err != nil {
		return gitcheck.PRPreviewData{}, nil, err
	}
	tasks := a.discoverPRBranchTasks(ctx, repo.Key, source, taskKey, preview.Commits)
	checks := a.loadPRMultiTaskChecks(ctx, TaskKeys(tasks))
	cleanChecks := sanitizeBranchPRChecks(checks)
	title, description := gitcheck.BuildMultiTaskPRMetadata(
		source, target, toGitcheckPRTasks(tasks), preview.Commits, cleanChecks,
	)
	preview.Title = title
	preview.Description = description
	preview.Checks = cleanChecks
	preview.CreatePRURL = gitcheck.BuildCreatePRURL(preview.Remote, source, target, title, description)
	return preview, tasks, nil
}

func (a *PRService) preparePRPublishPackage(
	ctx context.Context,
	repo gitcheck.Repository,
	taskKey, source, target, mode, rawTitle, rawDesc string,
) (title, description string, remoteInfo gitcheck.PRRemoteInfo, tasks []prDeliveryTaskDTO, err error) {
	if !isPRBranchMode(mode, taskKey) {
		title, description, remoteInfo, err = a.preparePRPublishMetadata(ctx, repo, taskKey, source, target, rawTitle, rawDesc)
		if err != nil {
			return "", "", gitcheck.PRRemoteInfo{}, nil, err
		}
		tasks = a.loadSinglePRTaskList(ctx, repo.Key, taskKey, source)
		return title, description, remoteInfo, tasks, nil
	}

	preview, discovered, pErr := a.buildPRPreviewForRequest(ctx, repo, taskKey, source, target, "branch")
	if pErr != nil {
		return "", "", gitcheck.PRRemoteInfo{}, nil, pErr
	}
	title = gitcheck.SanitizeBranchPRText(strings.TrimSpace(rawTitle))
	description = gitcheck.SanitizeBranchPRText(strings.TrimSpace(rawDesc))
	if title == "" {
		title = preview.Title
	}
	if description == "" {
		description = preview.Description
	}
	return title, description, preview.Remote, discovered, nil
}

func (a *PRService) persistPRDeliveryWithTasks(
	ctx context.Context,
	params dbgen.PRDeliveryUpsertPublishedParams,
	tasks []prDeliveryTaskDTO,
) (prDeliveryDTO, error) {
	var dto prDeliveryDTO
	err := pgx.BeginFunc(ctx, a.DB, func(tx pgx.Tx) error {
		q := dbgen.New(tx)
		row, err := q.PRDeliveryUpsertPublished(ctx, params)
		if err != nil {
			return err
		}
		for _, t := range tasks {
			key := strings.ToUpper(strings.TrimSpace(t.TaskKey))
			if key == "" {
				continue
			}
			if err := q.PRDeliveryTaskUpsert(ctx, dbgen.PRDeliveryTaskUpsertParams{
				DeliveryID:   row.ID,
				TaskKey:      key,
				SourceBranch: strings.TrimSpace(t.SourceBranch),
				ReviewedSha:  strings.TrimSpace(t.ReviewedSHA),
			}); err != nil {
				return err
			}
		}
		dto = prDeliveryDTOFromFields(
			row.ID, row.Status, row.Provider, row.SourceBranch, row.TargetBranch,
			row.HeadSha, row.CreatePrUrl, row.PublishedAt, row.MergedAt,
		)
		a.attachPRDeliveryTasks(ctx, q, &dto, row.TaskKey)
		return nil
	})
	return dto, err
}

func (a *PRService) discoverPRBranchTasks(
	ctx context.Context,
	repoKey, source, explicitTaskKey string,
	commits []gitcheck.PRPreviewCommit,
) []prDeliveryTaskDTO {
	if a == nil || a.DB == nil {
		return []prDeliveryTaskDTO{}
	}
	commitSHAs := make([]string, 0, len(commits))
	for _, c := range commits {
		if sha := strings.TrimSpace(c.SHA); sha != "" {
			commitSHAs = append(commitSHAs, sha)
		}
	}
	rows, err := dbgen.New(a.DB).PRDeliveryDiscoverBranchTasks(ctx, dbgen.PRDeliveryDiscoverBranchTasksParams{
		SourceBranch: source,
		Repo:         repoKey,
		CommitShas:   commitSHAs,
	})
	tasks := make([]prDeliveryTaskDTO, 0, len(rows))
	seen := make(map[string]struct{}, len(rows))
	if err == nil {
		for _, r := range rows {
			key := strings.ToUpper(strings.TrimSpace(r.TaskKey))
			if key == "" {
				continue
			}
			if _, ok := seen[key]; ok {
				continue
			}
			seen[key] = struct{}{}
			tasks = append(tasks, prDeliveryTaskDTO{
				TaskKey:      key,
				Title:        r.Title,
				SourceBranch: r.SourceBranch,
				ReviewedSHA:  r.ReviewedSha,
			})
		}
	}
	if explicitTaskKey != "" {
		if _, ok := seen[explicitTaskKey]; !ok {
			tasks = append(tasks, a.loadSinglePRTaskList(ctx, repoKey, explicitTaskKey, source)...)
		}
	}
	return tasks
}

func (a *PRService) loadSinglePRTaskList(ctx context.Context, repoKey, taskKey, fallbackSource string) []prDeliveryTaskDTO {
	key := strings.ToUpper(strings.TrimSpace(taskKey))
	if key == "" {
		return []prDeliveryTaskDTO{}
	}
	if a == nil || a.DB == nil {
		return []prDeliveryTaskDTO{{TaskKey: key, SourceBranch: fallbackSource}}
	}
	row, err := dbgen.New(a.DB).PRDeliveryGetTaskMeta(ctx, dbgen.PRDeliveryGetTaskMetaParams{
		Repo:    repoKey,
		TaskKey: key,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return []prDeliveryTaskDTO{{TaskKey: key, SourceBranch: fallbackSource}}
		}
		return []prDeliveryTaskDTO{{TaskKey: key, SourceBranch: fallbackSource}}
	}
	src := strings.TrimSpace(row.SourceBranch)
	if src == "" {
		src = fallbackSource
	}
	return []prDeliveryTaskDTO{{
		TaskKey:      strings.ToUpper(strings.TrimSpace(row.TaskKey)),
		Title:        row.Title,
		SourceBranch: src,
		ReviewedSHA:  row.ReviewedSha,
	}}
}

func (a *PRService) loadPRMultiTaskChecks(ctx context.Context, taskKeys []string) []gitcheck.PRPreviewCheck {
	if len(taskKeys) == 0 || a == nil || a.DB == nil {
		return []gitcheck.PRPreviewCheck{}
	}
	q := dbgen.New(a.DB)
	seen := make(map[string]struct{})
	out := make([]gitcheck.PRPreviewCheck, 0)
	if rows, err := q.PRDeliveryListMultiTaskChecks(ctx, taskKeys); err == nil {
		for _, r := range rows {
			seen[r.Name] = struct{}{}
			out = append(out, gitcheck.PRPreviewCheck{Name: r.Name, Passed: r.Passed})
		}
	}
	if rows, err := q.PRDeliveryListMultiRunChecks(ctx, taskKeys); err == nil {
		for _, r := range rows {
			if _, ok := seen[r.Name]; ok {
				continue
			}
			out = append(out, gitcheck.PRPreviewCheck{Name: r.Name, Passed: r.Passed})
		}
	}
	return out
}

func (a *PRService) attachPRDeliveryTasks(ctx context.Context, q *dbgen.Queries, dto *prDeliveryDTO, legacyTaskKey string) []string {
	if dto == nil {
		return []string{}
	}
	rows, err := q.PRDeliveryTasksListByDelivery(ctx, dto.ID)
	tasks := make([]prDeliveryTaskDTO, 0, len(rows))
	if err == nil {
		for _, r := range rows {
			tasks = append(tasks, prDeliveryTaskDTO{
				TaskKey:      strings.ToUpper(strings.TrimSpace(r.TaskKey)),
				Title:        r.Title,
				SourceBranch: r.SourceBranch,
				ReviewedSHA:  r.ReviewedSha,
			})
		}
	}
	if len(tasks) == 0 {
		if legacy := strings.ToUpper(strings.TrimSpace(legacyTaskKey)); legacy != "" {
			tasks = append(tasks, prDeliveryTaskDTO{
				TaskKey:      legacy,
				SourceBranch: dto.Source,
			})
		}
	}
	dto.Tasks = tasks
	return TaskKeys(tasks)
}

func sanitizeBranchPRChecks(checks []gitcheck.PRPreviewCheck) []gitcheck.PRPreviewCheck {
	out := make([]gitcheck.PRPreviewCheck, 0, len(checks))
	for _, c := range checks {
		if name := gitcheck.SanitizeBranchPRText(c.Name); name != "" {
			out = append(out, gitcheck.PRPreviewCheck{Name: name, Passed: c.Passed})
		}
	}
	return out
}

func toGitcheckPRTasks(tasks []prDeliveryTaskDTO) []gitcheck.PRPreviewTask {
	out := make([]gitcheck.PRPreviewTask, 0, len(tasks))
	for _, t := range tasks {
		out = append(out, gitcheck.PRPreviewTask{
			TaskKey:      t.TaskKey,
			Title:        t.Title,
			SourceBranch: t.SourceBranch,
			ReviewedSHA:  t.ReviewedSHA,
		})
	}
	return out
}

func TaskKeys(tasks []prDeliveryTaskDTO) []string {
	out := make([]string, 0, len(tasks))
	for _, t := range tasks {
		if key := strings.ToUpper(strings.TrimSpace(t.TaskKey)); key != "" && !slices.Contains(out, key) {
			out = append(out, key)
		}
	}
	return out
}

const actorSecretScopePRPublish = "pr_publish"

// ConnectForPrincipal resolves a PR provider client using the authenticated actor's
// AEAD-encrypted scoped token when stored in actor_encrypted_secret and VRN_MASTER_KEY is set,
// falling back to the local operator token mechanism otherwise.
func (a *PRService) ConnectForPrincipal(ctx context.Context, reqRemoteURL, reqProvider string) (*gitcheck.PRProviderClient, gitcheck.PRAPIRemoteInfo, error) {
	scopedToken := a.resolveScopedTokenForRemoteRequest(ctx, reqRemoteURL, reqProvider)
	return a.ConnectWithToken(ctx, reqRemoteURL, reqProvider, scopedToken)
}

func (a *PRService) resolveScopedTokenForRemoteRequest(ctx context.Context, reqRemoteURL, reqProvider string) string {
	if a == nil || a.DB == nil {
		return ""
	}
	remoteURL := strings.TrimSpace(reqRemoteURL)
	provider := strings.TrimSpace(reqProvider)
	if remoteURL == "" && a.Provider != nil {
		remoteURL = strings.TrimSpace(a.Provider.RemoteURL)
	}
	if provider == "" && a.Provider != nil {
		provider = strings.TrimSpace(a.Provider.Provider)
	}
	if remoteURL == "" && a.Project != "" {
		if repo, ok := a.Repos[a.Project]; ok {
			remoteURL, _ = repo.RemoteURL(ctx, prDefaultRemote)
		}
	}
	if remoteURL == "" {
		return ""
	}
	profile, err := runtimeconfig.Load()
	if err != nil {
		return ""
	}
	remote, err := gitcheck.ParsePRRemoteWithProfile(remoteURL, provider, profile.Integrations)
	if err != nil {
		return ""
	}
	tok, _ := a.resolveActorScopedPRToken(ctx, string(remote.Provider), remote.Host)
	return tok
}

func (a *PRService) resolveActorScopedPRToken(ctx context.Context, provider, host string) (string, error) {
	if a == nil || a.DB == nil {
		return "", nil
	}
	p := deskkit.PrincipalFromContext(ctx)
	actorID := strings.TrimSpace(p.ActorID)
	provider = strings.ToLower(strings.TrimSpace(provider))
	host = strings.ToLower(strings.TrimSpace(host))
	if actorID == "" || provider == "" || host == "" {
		return "", nil
	}
	rawMasterKey := strings.TrimSpace(os.Getenv("VRN_MASTER_KEY"))
	if rawMasterKey == "" {
		return "", nil
	}
	sec, err := dbgen.New(a.DB).IdentityGetActorSecret(ctx, dbgen.IdentityGetActorSecretParams{
		ActorID:   actorID,
		Provider:  provider,
		Host:      host,
		ScopeKind: actorSecretScopePRPublish,
	})
	if errors.Is(err, pgx.ErrNoRows) || err != nil {
		return "", nil
	}
	if sec.ExpiresAt != nil && !sec.ExpiresAt.After(time.Now().UTC()) {
		return "", nil
	}
	key, ok := resolveMasterSecretKey(rawMasterKey, sec.KeyID)
	if !ok {
		return "", nil
	}
	plain, err := prpublish.DecryptSecret(key, prpublish.EncryptedSecret{
		KeyID:      sec.KeyID,
		Nonce:      sec.Nonce,
		Ciphertext: sec.Ciphertext,
	}, prpublish.SecretAAD{
		ActorID:  actorID,
		Provider: provider,
		Host:     host,
	})
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(plain)), nil
}

func resolveMasterSecretKey(rawEnv, targetKeyID string) (prpublish.SecretKey, bool) {
	targetID := strings.TrimSpace(targetKeyID)
	if targetID == "" {
		return prpublish.SecretKey{}, false
	}
	for _, entry := range strings.Split(rawEnv, ",") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		if id, encoded, hasID := strings.Cut(entry, ":"); hasID {
			if strings.TrimSpace(id) != targetID {
				continue
			}
			if rawKey, ok := decodeAES256Key(encoded); ok {
				return prpublish.SecretKey{ID: targetID, Key: rawKey}, true
			}
			continue
		}
		if rawKey, ok := decodeAES256Key(entry); ok {
			return prpublish.SecretKey{ID: targetID, Key: rawKey}, true
		}
	}
	return prpublish.SecretKey{}, false
}

func decodeAES256Key(raw string) ([]byte, bool) {
	s := strings.TrimSpace(raw)
	if len(s) == prpublish.SecretKeySize*2 {
		if b, err := hex.DecodeString(s); err == nil && len(b) == prpublish.SecretKeySize {
			return b, true
		}
	}
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		if b, err := enc.DecodeString(s); err == nil && len(b) == prpublish.SecretKeySize {
			return b, true
		}
	}
	return nil, false
}
