package desk

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"

	"vernier/internal/desk/dbgen"
	"vernier/internal/gitcheck"
)

type oobCommitRef struct {
	SHA         string
	CommittedAt *time.Time
}

type oobCommitTimeCache struct {
	loaded bool
	ts     *time.Time
}

func (a *App) resolveOOBRepo(repoKey string) (gitcheck.Repository, bool) {
	if repoKey != "" {
		if repo, ok := a.repos[repoKey]; ok {
			return repo, true
		}
	}
	if a.project != "" {
		if repo, ok := a.repos[a.project]; ok {
			return repo, true
		}
	}
	return gitcheck.Repository{}, false
}

// loadActiveTaskScopesWithBase loads one scope entry per active run in repoKey,
// keeping each run's base_sha so stale OOB ancestors can be excluded per run.
func loadActiveTaskScopesWithBase(ctx context.Context, db dbgen.DBTX, repoKey string) ([]activeTaskScope, error) {
	q := dbgen.New(db)
	runs, err := q.ListActiveRunsWithTargetBranch(ctx, repoKey)
	if err != nil {
		return nil, err
	}
	if len(runs) == 0 {
		return []activeTaskScope{}, nil
	}
	baseByRunID := make(map[int64]string, len(runs))
	for _, r := range runs {
		baseByRunID[r.ID] = strings.TrimSpace(r.BaseSha)
	}
	bindings, err := q.HookListActiveBindings(ctx, dbgen.HookListActiveBindingsParams{})
	if err != nil {
		return nil, err
	}
	seenRun := make(map[int64]bool, len(runs))
	out := make([]activeTaskScope, 0, len(runs))
	for _, b := range bindings {
		baseSHA, ok := baseByRunID[b.ID]
		if !ok || seenRun[b.ID] {
			continue
		}
		seenRun[b.ID] = true
		if baseSHA == "" {
			baseSHA = strings.TrimSpace(b.BaseSha)
		}
		var paths []string
		_ = json.Unmarshal(b.AllowedPaths, &paths)
		var num int32
		if b.Number != nil {
			num = *b.Number
		}
		out = append(out, activeTaskScope{
			TaskID:  b.TaskID,
			TaskKey: fmt.Sprintf("VRN-%d", num),
			BaseSHA: baseSHA,
			Paths:   paths,
		})
	}
	return out, nil
}

// filterActiveTaskScopesForOOB drops active runs or tasks that already include
// the OOB commit in their base lineage or were created after the OOB commit.
func filterActiveTaskScopesForOOB(ctx context.Context, repo gitcheck.Repository, commit oobCommitRef, scopes []activeTaskScope) []activeTaskScope {
	if len(scopes) == 0 {
		return scopes
	}
	commit.SHA = strings.TrimSpace(commit.SHA)
	if commit.SHA == "" && commit.CommittedAt == nil {
		return scopes
	}
	ancestorCache := make(map[string]bool, len(scopes))
	timeCache := &oobCommitTimeCache{loaded: commit.CommittedAt != nil, ts: commit.CommittedAt}
	filtered := make([]activeTaskScope, 0, len(scopes))
	for _, s := range scopes {
		if isOOBCommitIncludedInScope(ctx, repo, commit, s, ancestorCache, timeCache) {
			continue
		}
		filtered = append(filtered, s)
	}
	return filtered
}

func isOOBCommitIncludedInScope(
	ctx context.Context,
	repo gitcheck.Repository,
	commit oobCommitRef,
	scope activeTaskScope,
	ancestorCache map[string]bool,
	timeCache *oobCommitTimeCache,
) bool {
	baseSHA := strings.TrimSpace(scope.BaseSHA)
	if baseSHA != "" && commit.SHA != "" {
		if commit.SHA == baseSHA {
			return true
		}
		if repo.Path != "" {
			if cached, ok := ancestorCache[baseSHA]; ok {
				return cached
			}
			isAnc := repo.Contains(ctx, commit.SHA, baseSHA)
			ancestorCache[baseSHA] = isAnc
			return isAnc
		}
	}
	if scope.CreatedAt == nil || scope.CreatedAt.IsZero() {
		return false
	}
	committedAt := resolveOOBCommitTime(ctx, repo, commit.SHA, timeCache)
	if committedAt == nil || committedAt.IsZero() {
		return false
	}
	return committedAt.Before(*scope.CreatedAt)
}

func resolveOOBCommitTime(ctx context.Context, repo gitcheck.Repository, sha string, cache *oobCommitTimeCache) *time.Time {
	if cache.loaded {
		return cache.ts
	}
	cache.loaded = true
	if repo.Path == "" || !isOOBHexSHA(sha) {
		return nil
	}
	gitCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	cmd := exec.CommandContext(gitCtx, "git", "-C", repo.Path, "show", "-s", "--format=%cI", sha)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0")
	out, err := cmd.Output()
	if err != nil {
		return nil
	}
	ts, err := time.Parse(time.RFC3339, strings.TrimSpace(string(out)))
	if err != nil {
		return nil
	}
	cache.ts = &ts
	return cache.ts
}

func isOOBHexSHA(sha string) bool {
	if len(sha) != 40 && len(sha) != 64 {
		return false
	}
	for i := 0; i < len(sha); i++ {
		c := sha[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func mergeOOBTaskOverlaps(scopes []activeTaskScope, commitFiles []string) []oobTaskOverlap {
	overlaps := make([]oobTaskOverlap, 0)
	if len(commitFiles) == 0 {
		return overlaps
	}
	byTask := make(map[string]int, len(scopes))
	for _, s := range scopes {
		matched := gitcheck.OverlappingPaths(s.Paths, commitFiles)
		if len(matched) == 0 {
			continue
		}
		idx, ok := byTask[s.TaskID]
		if !ok {
			byTask[s.TaskID] = len(overlaps)
			overlaps = append(overlaps, oobTaskOverlap{
				TaskKey:          s.TaskKey,
				TaskID:           s.TaskID,
				OverlappingPaths: matched,
			})
			continue
		}
		merged := append(overlaps[idx].OverlappingPaths, matched...)
		slices.Sort(merged)
		overlaps[idx].OverlappingPaths = slices.Compact(merged)
	}
	return overlaps
}
