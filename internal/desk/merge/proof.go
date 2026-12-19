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
)

type integrationProofKey struct {
	policyCommit string
	repo         gitcheck.Repository
	tree         string
	checks       string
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
		key := integrationProofKey{policyCommit: policyCommit, repo: repo, tree: tree, checks: s.ID}
		if cached, ok := lookupIntegrationProof(key); ok {
			return cached, nil
		}
		flightKey := fmt.Sprintf("%s\x00%s\x00%s\x00%s\x00%s", repo.Key, repo.Path, repo.Branch, tree, s.ID+"@"+policyCommit)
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
			return s.evaluateTree(evalCtx, repo, commit, tree, key)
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

func (s Suite) evaluateTree(ctx context.Context, repo gitcheck.Repository, commit, tree string, key integrationProofKey) (gitcheck.IntegrationProof, error) {
	var empty gitcheck.IntegrationProof
	report, err := eval.Evaluate(ctx, eval.Request{PolicyCommit: key.policyCommit, RepoDir: repo.Path, Ref: commit, Commands: s.Commands, Timeout: s.Deadline()})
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
	tip := strings.TrimSpace(p.SyncHead)
	if tip == "" {
		tip = strings.TrimSpace(p.SHA)
	}
	tree, err := repo.CommitTreeSHA(ctx, tip)
	if err != nil || tree == "" {
		return gitcheck.IntegrationProof{}, deskkit.Problem("Не удалось определить tree_sha итогового коммита.")
	}
	if !s.Confirms(proof, tree) {
		proof, err = s.Run(repo)(ctx, tip)
		if err != nil {
			return gitcheck.IntegrationProof{}, err
		}
		if !s.Confirms(proof, tree) {
			return gitcheck.IntegrationProof{}, deskkit.Problem("Нет подтверждения обязательных проверок итогового дерева.")
		}
	}
	return proof, nil
}
