package desk

import (
	"context"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"vernier/internal/desk/knowledge"
	"vernier/internal/gitcheck"
	"vernier/internal/rag"
	"vernier/internal/security"
)

// Pin both ranking and validation to the branch used for Git file previews.
// Global search mixes other sources and can push every file below its limit.
func (a *App) searchCodeFiles(ctx context.Context, raw string, limit int, preferred []string) (UniversalSearchResponse, int) {
	ctx, cancel := context.WithTimeout(ctx, 2*universalCodeTimeout)
	defer cancel()
	resp := UniversalSearchResponse{Query: raw, Status: rag.StatusIndexUnavailable, Hits: []UniversalSearchHit{}}
	repo, ok := a.activeSearchRepo()
	if !ok {
		return resp, http.StatusInternalServerError
	}
	sha, err := repo.Head(ctx, repo.Branch)
	if err != nil {
		return resp, http.StatusInternalServerError
	}
	var hits []UniversalSearchHit
	if raw == "" {
		hits, err = recentCodeFiles(ctx, repo, sha, preferred)
		if err != nil {
			return resp, http.StatusInternalServerError
		}
	} else {
		search := knowledge.NewOperatorSearch(raw)
		search.AddGitCode(ctx, repo.Path, sha, runReadOnlyGit)
		hits, _ = search.Hits(ctx, codeCandidateLimit, time.Now().UTC())
	}
	files, err := previewableCodeFiles(ctx, repo, sha, hits)
	if err != nil || ctx.Err() != nil {
		return resp, http.StatusInternalServerError
	}
	resp.Status = rag.StatusNoMatches
	for _, hit := range hits {
		text, exists := files[hit.Path]
		if !exists || !utf8.ValidString(text) || strings.ContainsRune(text, 0) {
			continue
		}
		resp.Status = rag.StatusOK
		resp.Total++
		if len(resp.Hits) < limit {
			resp.Hits = append(resp.Hits, hit)
		}
	}
	return resp, http.StatusOK
}

// Allow some invalidated paths without unbounded Git arguments or blob reads.
const codeCandidateLimit = 2 * universalMaxLimit

func recentCodeFiles(ctx context.Context, repo gitcheck.Repository, sha string, preferred []string) ([]UniversalSearchHit, error) {
	// First-parent history treats a merge as the change landing on this branch.
	log, err := runReadOnlyGit(ctx, repo.Path, "log", "--first-parent", "--diff-merges=first-parent",
		"--max-count=40", "--no-renames", "--diff-filter=AMT", "--format=", "--name-only", "-z", sha)
	if err != nil {
		return nil, err
	}
	seen := make(map[string]bool)
	var hits []UniversalSearchHit
	add := func(rel string) {
		if seen[rel] || !knowledge.IsUniversalCodePath(rel) || knowledge.IsUniversalNoisePath(rel) || !validGitPreviewPath(rel) {
			return
		}
		seen[rel] = true
		base := path.Base(rel)
		hits = append(hits, UniversalSearchHit{
			ID: "code:" + rel, Kind: "code", Code: base, Title: base, Path: rel,
			TargetKind: "code", TargetID: rel,
		})
	}
	for _, rel := range preferred {
		add(rel)
	}
	for rel := range strings.SplitSeq(log, "\x00") {
		add(rel)
		if len(hits) == codeCandidateLimit {
			break
		}
	}
	return hits, nil
}

func previewableCodeFiles(ctx context.Context, repo gitcheck.Repository, sha string, hits []UniversalSearchHit) (map[string]string, error) {
	var names []string
	for _, hit := range hits {
		name := hit.Path
		if len(name) > 1024 || !validGitPreviewPath(name) || strings.ContainsAny(name, "%?#") {
			continue
		}
		if _, stripped := security.StripDangerousUnicode(name); stripped != 0 {
			continue
		}
		if secret, _, err := security.HasSecrets(ctx, name); err != nil {
			return nil, err
		} else if !secret {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		return nil, nil
	}
	// Deleted paths, symlinks and oversize blobs must not abort the whole batch.
	args := []string{"--literal-pathspecs", "ls-tree", "-lz", sha, "--"}
	list, err := runReadOnlyGit(ctx, repo.Path, append(args, names...)...)
	if err != nil {
		return nil, err
	}
	allowed := make(map[string]bool)
	for line := range strings.SplitSeq(list, "\x00") {
		meta, name, ok := strings.Cut(line, "\t")
		fields := strings.Fields(meta)
		if !ok || len(fields) != 4 || (fields[0] != "100644" && fields[0] != "100755") {
			continue
		}
		if n, err := strconv.Atoi(fields[3]); err == nil && n <= maxGitFilePreviewBytes {
			allowed[name] = true
		}
	}
	if len(allowed) == 0 {
		return nil, nil
	}
	return repo.DocumentsWithLimit(ctx, sha, len(names), len(names)*maxGitFilePreviewBytes,
		func(name string) bool { return allowed[name] }, names...)
}
