package desk

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"vernier/internal/desk/merge"
	"vernier/internal/desk/mergediag"
	"vernier/internal/desk/mergepolicy"
	"vernier/internal/eval"
	"vernier/internal/gitcheck"
	"vernier/internal/openspec"
)

func (s mergeSuite) deadline() time.Duration {
	if s.timeout > 0 {
		return s.timeout
	}
	return eval.DefaultTimeout
}

type mergeSuite struct {
	timeout   time.Duration
	id        string
	commands  []string
	scenarios []string
}

type mergePart struct {
	Key, State string
	Request    int64
	Commits    map[string]string
	Required   []string `json:"required_checks"`
	Due        []string `json:"checks_due"`
	Inputs     []inputSnapshot
	InputCheck struct {
		ID                   int64
		Digest, Status, Part string
		Latest               bool `json:"is_latest"`
		Passed               bool
	} `json:"input_check"`
}

type mergeReview struct {
	ID            int64
	Key, Decision string
	Commits       map[string]string
	Evidence      []openspec.ScenarioEvidence
}

// A request pins immutable evidence. An input check can change independently.
func (p mergePart) verificationKey(history []mergeReview, repo, name, expectedTree string) (string, bool) {
	sha := p.Commits[repo]
	if p.State != "accepted" || p.Request <= 0 || len(p.Due) != 0 || sha == "" {
		return "", false
	}
	for _, r := range history {
		if r.ID != p.Request || r.Key != p.Key || r.Decision != "approve" || r.Commits[repo] != sha {
			continue
		}
		key := fmt.Sprintf("%d:%s:%s", p.Request, sha, name)
		if name == inputCheckKey && len(p.Inputs) > 0 {
			check := p.InputCheck
			if check.ID <= 0 || !check.Latest || check.Part != p.Key || !check.Passed || check.Status != "passed" || check.Digest != inputSetDigest(p.Inputs) {
				return "", false
			}
			for _, input := range p.Inputs {
				if input.RequestID <= 0 {
					return "", false
				}
			}
			return fmt.Sprintf("%s:%d:%s", key, check.ID, check.Digest), true
		}
		for _, e := range r.Evidence {
			if e.Scenario == name && e.Required && e.Status == openspec.EvidencePassed && e.SHA == sha && strings.TrimSpace(e.Test) != "" {
				tree := strings.TrimSpace(e.TreeSHA)
				if expectedTree != "" {
					if tree == "" || tree != expectedTree {
						continue
					}
				} else if isValidHexSHA40(sha) && !isValidHexSHA40(tree) {
					continue
				}
				if tree != "" {
					return fmt.Sprintf("%s:tree:%s", key, tree), true
				}
				return key, true
			}
		}
	}
	return "", false
}

// Resolve before deduplication so each part has to prove its own scenarios.
func integrationSuite(ctx context.Context, repo gitcheck.Repository, plan gitcheck.Integration, data json.RawMessage) (mergeSuite, error) {
	return buildIntegrationSuite(ctx, repo, plan.TargetHead, []gitcheck.Integration{plan}, data, false)
}

// batchIntegrationSuite resolves mandatory merge checks across all branches in a batch
// and runs `git diff --check <targetHead> HEAD --` so every branch in the chain is verified.
func batchIntegrationSuite(ctx context.Context, repo gitcheck.Repository, targetHead string, plans []gitcheck.Integration, data json.RawMessage) (mergeSuite, error) {
	return buildIntegrationSuite(ctx, repo, targetHead, plans, data, true)
}

func isValidHexSHA40(s string) bool {
	if len(s) != 40 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func buildIntegrationSuite(ctx context.Context, repo gitcheck.Repository, targetHead string, plans []gitcheck.Integration, data json.RawMessage, isBatch bool) (mergeSuite, error) {
	suite, err := merge.BuildIntegrationSuite(ctx, repo, func() (mergepolicy.Policy, error) { return loadMergePolicy(repo) },
		func(p mergePart, repo string) (string, []string) { return p.Commits[repo], p.Required },
		func(p mergePart, history []mergeReview, repo, name, tree string) (string, bool) {
			return p.verificationKey(history, repo, name, tree)
		},
		func(checks map[string]mergepolicy.Check, name string) int { return int(matchMergeCheck(checks, name)) },
		newMissingMergeCheckError, targetHead, plans, data, isBatch)
	if err != nil {
		return mergeSuite{}, err
	}
	return mergeSuite{timeout: suite.Timeout, id: suite.ID, commands: suite.Commands, scenarios: suite.Scenarios}, nil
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

func (s mergeSuite) run(repo gitcheck.Repository) gitcheck.IntegrationCheck {
	return s.runMode(repo, false)
}

func (s mergeSuite) runCancelable(repo gitcheck.Repository) gitcheck.IntegrationCheck {
	return s.runMode(repo, true)
}

func (s mergeSuite) runMode(repo gitcheck.Repository, cancelable bool) gitcheck.IntegrationCheck {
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
		key := integrationProofKey{policyCommit: policyCommit, repo: repo, tree: tree, checks: s.id}
		if cached, ok := lookupIntegrationProof(key); ok {
			return cached, nil
		}
		flightKey := fmt.Sprintf("%s\x00%s\x00%s\x00%s\x00%s", repo.Key, repo.Path, repo.Branch, tree, s.id+"@"+policyCommit)
		resCh := integrationProofCache.flight.DoChan(flightKey, func() (any, error) {
			if cached, ok := lookupIntegrationProof(key); ok {
				return cached, nil
			}
			baseCtx := context.WithoutCancel(ctx)
			if cancelable {
				baseCtx = ctx
			}
			evalCtx, cancel := context.WithTimeout(baseCtx, s.deadline())
			defer cancel()
			return s.evaluateTree(evalCtx, repo, commit, tree, key)
		})
		select {
		case <-ctx.Done():
			return empty, problem("Проверка слияния прервана. Сверьте состояние Git.")
		case res := <-resCh:
			if res.Err != nil {
				return empty, res.Err
			}
			return res.Val.(gitcheck.IntegrationProof), nil
		}
	}
}

func (s mergeSuite) evaluateTree(ctx context.Context, repo gitcheck.Repository, commit, tree string, key integrationProofKey) (gitcheck.IntegrationProof, error) {
	var empty gitcheck.IntegrationProof
	report, err := eval.Evaluate(ctx, eval.Request{PolicyCommit: key.policyCommit, RepoDir: repo.Path, Ref: commit, Commands: s.commands, Timeout: s.deadline()})
	suite := mergediag.Suite{Commands: s.commands, Scenarios: s.scenarios}
	if diag := suite.Diagnose(commit, tree, report, err, ctx.Err()); diag != nil {
		return empty, &mergeCheckError{Diagnostic: *diag}
	}
	proof := gitcheck.IntegrationProof{Tree: tree, Checks: s.id, Passed: true}
	storeIntegrationProof(key, proof)
	return proof, nil
}

type preparedMerge struct {
	plan     gitcheck.Integration
	suite    mergeSuite
	verified gitcheck.VerifiedIntegration
	ffProof  gitcheck.IntegrationProof
	hasPlan  bool
}

func verifyFastForwardSuite(ctx context.Context, repo gitcheck.Repository, p gitcheck.Integration, data json.RawMessage) (mergeSuite, gitcheck.IntegrationProof, error) {
	var emptyProof gitcheck.IntegrationProof
	suite, err := integrationSuite(ctx, repo, p, data)
	if err != nil {
		return mergeSuite{}, emptyProof, err
	}
	proof, err := suite.fastForwardProof(ctx, repo, p, emptyProof)
	if err != nil {
		return mergeSuite{}, emptyProof, mergeProblem(err)
	}
	return suite, proof, nil
}

func (s mergeSuite) confirms(proof gitcheck.IntegrationProof, tree string) bool {
	return proof.Passed && tree != "" && proof.Tree == tree && s.id != "" && proof.Checks == s.id
}

// Always resolve the actual tip, even when reusing an earlier proof.
func (s mergeSuite) fastForwardProof(ctx context.Context, repo gitcheck.Repository, p gitcheck.Integration, proof gitcheck.IntegrationProof) (gitcheck.IntegrationProof, error) {
	tip := firstNonEmptyTrimmed(p.SyncHead, p.SHA)
	tree, err := repo.CommitTreeSHA(ctx, tip)
	if err != nil || tree == "" {
		return gitcheck.IntegrationProof{}, problem("Не удалось определить tree_sha итогового коммита.")
	}
	if !s.confirms(proof, tree) {
		proof, err = s.run(repo)(ctx, tip)
		if err != nil {
			return gitcheck.IntegrationProof{}, err
		}
		if !s.confirms(proof, tree) {
			return gitcheck.IntegrationProof{}, problem("Нет подтверждения обязательных проверок итогового дерева.")
		}
	}
	return proof, nil
}
