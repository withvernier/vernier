package branches

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"vernier/internal/desk/project"
	"vernier/internal/desk/reviewpolicy"
	"vernier/internal/gitcheck"
)

const activePolicyCacheCap = 32

type activePolicyCacheKey struct {
	repoPath string
	headSHA  string
}

type activePolicyCacheEntry struct {
	policy reviewpolicy.RiskPolicy
	found  bool
}

var activePolicyCache struct {
	mu      sync.RWMutex
	entries map[activePolicyCacheKey]activePolicyCacheEntry
}

func lookupActivePolicyCache(key activePolicyCacheKey) (activePolicyCacheEntry, bool) {
	activePolicyCache.mu.RLock()
	entry, ok := activePolicyCache.entries[key]
	activePolicyCache.mu.RUnlock()
	return entry, ok
}

func storeActivePolicyCache(key activePolicyCacheKey, entry activePolicyCacheEntry) {
	activePolicyCache.mu.Lock()
	if activePolicyCache.entries == nil || len(activePolicyCache.entries) >= activePolicyCacheCap {
		activePolicyCache.entries = make(map[activePolicyCacheKey]activePolicyCacheEntry, activePolicyCacheCap)
	}
	activePolicyCache.entries[key] = entry
	activePolicyCache.mu.Unlock()
}

func isHexSHA40(s string) bool {
	if len(s) != 40 {
		return false
	}
	for i := range s {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func resolveBranchHeadSHA(ctx context.Context, repo gitcheck.Repository) string {
	branch := strings.TrimPrefix(strings.TrimSpace(repo.Branch), "refs/heads/")
	repoPath := strings.TrimSpace(repo.Path)
	if repoPath == "" || branch == "" || strings.HasPrefix(branch, "-") || strings.Contains(branch, "..") {
		return ""
	}
	rel := filepath.Join("refs", "heads", filepath.FromSlash(branch))
	if filepath.IsLocal(rel) {
		if raw, err := os.ReadFile(filepath.Join(repoPath, ".git", rel)); err == nil {
			sha := strings.TrimSpace(string(raw))
			if isHexSHA40(sha) {
				return sha
			}
		}
	}
	head, err := repo.Head(ctx, branch)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(head)
}

func loadPolicyFromGitBranch(ctx context.Context, repoPath, branch string) (reviewpolicy.RiskPolicy, bool, bool) {
	raw, err := project.ReadBranchFile(ctx, repoPath, branch, reviewpolicy.RepoPolicyRelPath)
	if err != nil {
		transient := errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled)
		return reviewpolicy.RiskPolicy{}, false, !transient
	}
	policy, parseErr := reviewpolicy.ParsePolicyYAML(raw)
	if parseErr != nil {
		return reviewpolicy.FailClosedPolicy(parseErr), true, true
	}
	return policy, true, true
}

func (a *Service) LoadActivePolicy() reviewpolicy.RiskPolicy {
	if a == nil || a.Project == "" {
		return reviewpolicy.DefaultRiskPolicy()
	}
	repo, ok := a.ActiveRepo()
	if !ok || strings.TrimSpace(repo.Path) == "" {
		return reviewpolicy.DefaultRiskPolicy()
	}
	ctx := context.Background()
	headSHA := resolveBranchHeadSHA(ctx, repo)
	if headSHA != "" {
		key := activePolicyCacheKey{repoPath: repo.Path, headSHA: headSHA}
		if entry, hit := lookupActivePolicyCache(key); hit {
			if entry.found {
				return entry.policy
			}
			return reviewpolicy.LoadRepoPolicy(repo.Path)
		}
	}
	policy, found, cacheable := loadPolicyFromGitBranch(ctx, repo.Path, repo.Branch)
	if cacheable && headSHA != "" && resolveBranchHeadSHA(ctx, repo) == headSHA {
		storeActivePolicyCache(activePolicyCacheKey{repoPath: repo.Path, headSHA: headSHA}, activePolicyCacheEntry{
			policy: policy,
			found:  found,
		})
	}
	if found {
		return policy
	}
	return reviewpolicy.LoadRepoPolicy(repo.Path)
}
