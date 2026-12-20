package merge

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/mergediag"
	"vernier/internal/eval"
	"vernier/internal/gitcheck"
)

type CheckError struct {
	Diagnostic mergediag.Diagnostic
}

func (e *CheckError) Error() string {
	if e == nil {
		return ""
	}
	return e.Diagnostic.Format()
}

func (e *CheckError) Unwrap() error {
	if e == nil {
		return nil
	}
	return deskkit.Problem(e.Error())
}

func (s Suite) Deadline() time.Duration {
	if s.Timeout > 0 {
		return s.Timeout
	}
	return eval.DefaultTimeout
}

const (
	integrationProofCacheTTL = 5 * time.Minute
	integrationProofCacheCap = 16
	repoPolicyRelPath        = ".vernier/policy.yaml"
)

type integrationProofKey struct {
	policyBlob string
	repo       gitcheck.Repository
	tree       string
	checks     string
}

type cachedIntegrationProof struct {
	proof gitcheck.IntegrationProof
	until time.Time
}

// Keep recent verified evaluations (bounded, keyed strictly by repo+tree+suite)
// and deduplicate concurrent identical evaluations via singleflight.
var integrationProofCache struct {
	mu      sync.Mutex
	entries map[integrationProofKey]cachedIntegrationProof
	flight  singleflight.Group
}

func lookupIntegrationProof(key integrationProofKey) (gitcheck.IntegrationProof, bool) {
	now := time.Now()
	integrationProofCache.mu.Lock()
	defer integrationProofCache.mu.Unlock()
	if entry, ok := integrationProofCache.entries[key]; ok && now.Before(entry.until) {
		return entry.proof, true
	}
	return gitcheck.IntegrationProof{}, false
}

func storeIntegrationProof(key integrationProofKey, proof gitcheck.IntegrationProof) {
	now := time.Now()
	integrationProofCache.mu.Lock()
	defer integrationProofCache.mu.Unlock()
	if integrationProofCache.entries == nil {
		integrationProofCache.entries = make(map[integrationProofKey]cachedIntegrationProof)
	}
	for k, v := range integrationProofCache.entries {
		if !now.Before(v.until) {
			delete(integrationProofCache.entries, k)
		}
	}
	if len(integrationProofCache.entries) >= integrationProofCacheCap {
		var oldestKey integrationProofKey
		var oldestTime time.Time
		for k, v := range integrationProofCache.entries {
			if oldestTime.IsZero() || v.until.Before(oldestTime) {
				oldestKey, oldestTime = k, v.until
			}
		}
		delete(integrationProofCache.entries, oldestKey)
	}
	integrationProofCache.entries[key] = cachedIntegrationProof{
		proof: proof,
		until: now.Add(integrationProofCacheTTL),
	}
}

func (s Suite) Run(repo gitcheck.Repository) gitcheck.IntegrationCheck {
	return s.runMode(repo, false)
}

func (s Suite) RunCancelable(repo gitcheck.Repository) gitcheck.IntegrationCheck {
	return s.runMode(repo, true)
}

func resolvePolicyBlob(ctx context.Context, repo gitcheck.Repository, policyCommit string) (string, error) {
	if strings.TrimSpace(repo.Path) == "" || strings.TrimSpace(policyCommit) == "" {
		return "", nil
	}
	raw, err := RunReadOnlyGit(ctx, repo.Path, "ls-tree", policyCommit, "--", repoPolicyRelPath)
	if err != nil {
		return "", err
	}
	entry := strings.TrimSpace(raw)
	if entry == "" {
		return "", nil
	}
	meta, _, _ := strings.Cut(entry, "\t")
	fields := strings.Fields(meta)
	if len(fields) == 3 && (fields[0] == "100644" || fields[0] == "100755") && fields[1] == "blob" {
		return fields[2], nil
	}
	return meta, nil
}

func (s Suite) runMode(repo gitcheck.Repository, cancelable bool) gitcheck.IntegrationCheck {
	return func(ctx context.Context, commit string) (gitcheck.IntegrationProof, error) {
		var empty gitcheck.IntegrationProof
		tree, err := repo.CommitTreeSHA(ctx, commit)
		if err != nil {
			return empty, err
		}
		policyCommit, err := repo.Head(ctx, repo.Branch)
		if err != nil {
			return empty, err
		}
		policyBlob, err := resolvePolicyBlob(ctx, repo, policyCommit)
		if err != nil {
			return empty, err
		}
		key := integrationProofKey{policyBlob: policyBlob, repo: repo, tree: tree, checks: s.ID}
		if cached, ok := lookupIntegrationProof(key); ok {
			return cached, nil
		}
		flightKey := fmt.Sprintf("%s\x00%s\x00%s\x00%s\x00%s", repo.Key, repo.Path, repo.Branch, tree, s.ID+"@"+policyBlob)
		resCh := integrationProofCache.flight.DoChan(flightKey, func() (any, error) {
			if cached, ok := lookupIntegrationProof(key); ok {
				return cached, nil
			}
			baseCtx := context.WithoutCancel(ctx)
			if cancelable {
				baseCtx = ctx
			}
			evalCtx, cancel := context.WithTimeout(baseCtx, s.Deadline())
			defer cancel()
			return s.evaluateTree(evalCtx, repo, commit, tree, policyCommit, key)
		})
		select {
		case <-ctx.Done():
			return empty, deskkit.Problem("Проверка слияния прервана. Сверьте состояние Git.")
		case res := <-resCh:
			if res.Err != nil {
				return empty, res.Err
			}
			return res.Val.(gitcheck.IntegrationProof), nil
		}
	}
}

func (s Suite) evaluateTree(ctx context.Context, repo gitcheck.Repository, commit, tree, policyCommit string, key integrationProofKey) (gitcheck.IntegrationProof, error) {
	var empty gitcheck.IntegrationProof
	report, err := eval.Evaluate(ctx, eval.Request{PolicyCommit: policyCommit, RepoDir: repo.Path, Ref: commit, Commands: s.Commands, Timeout: s.Deadline()})
	suite := mergediag.Suite{Commands: s.Commands, Scenarios: s.Scenarios}
	if diag := suite.Diagnose(commit, tree, report, err, ctx.Err()); diag != nil {
		return empty, &CheckError{Diagnostic: *diag}
	}
	proof := gitcheck.IntegrationProof{Tree: tree, Checks: s.ID, Passed: true}
	storeIntegrationProof(key, proof)
	return proof, nil
}

func (s Suite) Confirms(proof gitcheck.IntegrationProof, tree string) bool {
	return proof.Passed && tree != "" && proof.Tree == tree && s.ID != "" && proof.Checks == s.ID
}

// Always resolve the actual tip, even when reusing an earlier proof.
func (s Suite) FastForwardProof(ctx context.Context, repo gitcheck.Repository, p gitcheck.Integration, proof gitcheck.IntegrationProof) (gitcheck.IntegrationProof, error) {
	return s.fastForwardProof(ctx, repo, p, proof, false)
}

// FastForwardProofCancelable verifies a fast-forward tip while respecting caller cancellation.
func (s Suite) FastForwardProofCancelable(ctx context.Context, repo gitcheck.Repository, p gitcheck.Integration) (gitcheck.IntegrationProof, error) {
	return s.fastForwardProof(ctx, repo, p, gitcheck.IntegrationProof{}, true)
}

func (s Suite) fastForwardProof(ctx context.Context, repo gitcheck.Repository, p gitcheck.Integration, proof gitcheck.IntegrationProof, cancelable bool) (gitcheck.IntegrationProof, error) {
	tip := strings.TrimSpace(p.SyncHead)
	if tip == "" {
		tip = strings.TrimSpace(p.SHA)
	}
	tree, err := repo.CommitTreeSHA(ctx, tip)
	if err != nil || tree == "" {
		return gitcheck.IntegrationProof{}, deskkit.Problem("Не удалось определить tree_sha итогового коммита.")
	}
	if !s.Confirms(proof, tree) {
		proof, err = s.runMode(repo, cancelable)(ctx, tip)
		if err != nil {
			return gitcheck.IntegrationProof{}, err
		}
		if !s.Confirms(proof, tree) {
			return gitcheck.IntegrationProof{}, deskkit.Problem("Нет подтверждения обязательных проверок итогового дерева.")
		}
	}
	return proof, nil
}
