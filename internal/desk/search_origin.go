package desk

import (
	"context"
	"crypto/sha256"
	"fmt"
	"strings"

	"vernier/internal/gitcheck"
	"vernier/internal/viking"
)

// Only a local index built from one Git snapshot supplies trusted document digests.
// A remote URI, title or revision string alone cannot bind a hit to this checkout.
func (a *App) verifySearchOrigins(ctx context.Context, resp *SearchResponse) {
	if len(resp.Hits) == 0 {
		return
	}
	snap := &gitcheck.RefSnapshot{Status: gitcheck.RefStatusUnverified, Refs: make([]gitcheck.ResolvedRef, len(resp.Hits))}
	resp.GitRef = snap
	for i, h := range resp.Hits {
		resp.Hits[i].Verification = gitcheck.RefStatusUnverified
		snap.Refs[i] = gitcheck.ResolvedRef{URI: h.URI, Status: gitcheck.RefStatusUnverified, Reason: "Версия не подтверждена"}
	}
	repo, ok := a.searchRepo()
	if !ok || repo.Key == "" || resp.Backend != viking.BackendLocalBM25 || resp.Scope != a.defaultFallbackScope() {
		return
	}
	sha := resp.Hits[0].Version
	if sha == "" {
		return
	}
	paths := make([]string, 0, len(resp.Hits))
	wanted := map[string]bool{}
	for _, h := range resp.Hits {
		if h.Version != sha {
			return
		}
		path, ok := strings.CutPrefix(h.URI, resp.Scope)
		if !ok || !isLocalSearchDocument(path) || viking.ValidateResourceURI(h.URI, resp.Scope) != nil {
			continue
		}
		wanted[path] = true
		paths = append(paths, path)
	}
	if len(paths) == 0 {
		return
	}
	files, err := repo.Documents(ctx, sha, func(p string) bool { return wanted[p] }, paths...)
	if err != nil {
		return
	}
	snap.Branch, snap.SHA, snap.Status = repo.Branch, sha, gitcheck.RefStatusVerified
	for i, h := range resp.Hits {
		path, matched := strings.CutPrefix(h.URI, resp.Scope)
		body, ok := files[path]
		if !matched || !ok || fmt.Sprintf("%x", sha256.Sum256([]byte(body))) != h.Digest {
			snap.Status = gitcheck.RefStatusUnverified
			continue
		}
		resp.Hits[i].Verification = gitcheck.RefStatusVerified
		ref := gitcheck.ResolvedRef{URI: h.URI, Path: path, Branch: repo.Branch, SHA: sha, Verified: true, Status: gitcheck.RefStatusVerified}
		ref.ADR = gitcheck.ADRFromRepoPath(path)
		snap.Refs[i] = ref
	}
}
