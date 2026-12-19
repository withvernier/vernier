package knowledge

import (
	"context"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"vernier/internal/gitcheck"
	"vernier/internal/security"
)

type GitDiffInput struct {
	Repo string `query:"repo" required:"false"`
	Base string `query:"base" required:"false"`
	Head string `query:"head" required:"true"`
}

type GitDiffResponse struct {
	Repo      string               `json:"repo"`
	Base      string               `json:"base,omitempty"`
	Head      string               `json:"head"`
	Files     []gitcheck.PatchFile `json:"files"`
	Truncated bool                 `json:"truncated,omitempty"`
}

type GitDiffOutput struct {
	Body GitDiffResponse
}

func ReadGitDiff(ctx context.Context, repos map[string]gitcheck.Repository, project, repoKey, base, head string) (GitDiffResponse, error) {
	if len(repos) == 0 {
		return GitDiffResponse{}, huma.Error404NotFound("Git-репозиторий не подключён.")
	}
	key := strings.TrimSpace(repoKey)
	if key == "" {
		key = project
	}
	repo, ok := repos[key]
	if !ok {
		// Fall back to the single attached repository when repo key is omitted or stale.
		if strings.TrimSpace(repoKey) == "" && len(repos) == 1 {
			for k, r := range repos {
				key, repo, ok = k, r, true
			}
		}
		if !ok {
			return GitDiffResponse{}, huma.Error404NotFound("Репозиторий не найден.")
		}
	}

	diff, err := repo.DiffPatch(ctx, base, head, 0, 0)
	if err != nil {
		return GitDiffResponse{}, huma.Error404NotFound(err.Error())
	}
	files := make([]gitcheck.PatchFile, len(diff.Files))
	for i, f := range diff.Files {
		if f.Patch != "" {
			if redacted, _, rerr := security.Redact(ctx, f.Patch); rerr == nil {
				f.Patch = redacted
			}
		}
		files[i] = f
	}
	return GitDiffResponse{
		Repo:      key,
		Base:      diff.Base,
		Head:      diff.Head,
		Files:     files,
		Truncated: diff.Truncated,
	}, nil
}
