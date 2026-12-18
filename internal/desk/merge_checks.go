package desk

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"vernier/internal/eval"
	"vernier/internal/gitcheck"
	"vernier/internal/openspec"
)

type mergeSuite struct {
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

func buildIntegrationSuite(
	ctx context.Context,
	repo gitcheck.Repository,
	targetHead string,
	plans []gitcheck.Integration,
	data json.RawMessage,
	isBatch bool,
) (mergeSuite, error) {
	if len(plans) == 0 {
		return mergeSuite{}, problem("Не указаны ветки для проверки слияния.")
	}
	diffCmd := "git -c core.hooksPath=/dev/null diff --no-ext-diff --no-textconv --check HEAD^1 HEAD --"
	if isBatch {
		if !isValidHexSHA40(targetHead) {
			return mergeSuite{}, problem("Некорректный SHA целевой ветки для пакетной проверки.")
		}
		diffCmd = "git -c core.hooksPath=/dev/null diff --no-ext-diff --no-textconv --check " + targetHead + " HEAD --"
	} else if isValidHexSHA40(targetHead) {
		diffCmd = "git -c core.hooksPath=/dev/null diff --no-ext-diff --no-textconv --check " + targetHead + " HEAD --"
	}
	var snapshot struct {
		Tasks []struct {
			Parts   []mergePart
			History []mergeReview
		}
	}
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return mergeSuite{}, err
	}
	approved, err := approvedMergeChecks(repo)
	if err != nil {
		return mergeSuite{}, err
	}
	commitSet := make(map[string]struct{})
	shas := make([]string, 0, len(plans))
	for _, p := range plans {
		shas = append(shas, p.SHA)
		for _, c := range p.Commits {
			commitSet[c] = struct{}{}
		}
	}
	var names, verified []string
	commitTrees := make(map[string]string)
	for _, task := range snapshot.Tasks {
		for _, part := range task.Parts {
			partSHA := part.Commits[repo.Key]
			if _, ok := commitSet[partSHA]; !ok {
				continue
			}
			for _, name := range part.Required {
				switch matchMergeCheck(approved, name) {
				case mergeCheckExact:
					names = append(names, name)
					continue
				case mergeCheckMissing:
					return mergeSuite{}, newMissingMergeCheckError(name)
				}
				expectedTree := ""
				if repo.Path != "" && partSHA != "" {
					var cached bool
					expectedTree, cached = commitTrees[partSHA]
					if !cached {
						var treeErr error
						expectedTree, treeErr = repo.CommitTreeSHA(ctx, partSHA)
						if treeErr != nil || expectedTree == "" {
							return mergeSuite{}, problem("Не удалось определить tree_sha принятого коммита для сверки проверки.")
						}
						commitTrees[partSHA] = expectedTree
					}
				}
				key, ok := part.verificationKey(task.History, repo.Key, name, expectedTree)
				if !ok {
					return mergeSuite{}, problem(fmt.Sprintf("Нет успешной проверки «%s» на принятом коммите. Сверьте результат и версию.", name))
				}
				verified = append(verified, key)
			}
		}
	}
	slices.Sort(verified)
	if _, ok := approved["*"]; ok {
		names = append(names, "*")
	}
	slices.Sort(names)
	names = slices.Compact(names)
	if len(names) == 0 {
		for _, p := range plans {
			stats, err := repo.DiffStats(ctx, p.TargetHead, p.SHA)
			if err != nil || stats.Unknown {
				return mergeSuite{}, problem("Не удалось определить состав проверки. Настройте VRN_MERGE_CHECKS.")
			}
			for _, path := range stats.Paths {
				if !strings.HasSuffix(path, ".txt") && !strings.HasSuffix(path, ".md") {
					return mergeSuite{}, newMissingMergeCheckError("*")
				}
			}
		}
	}
	commands := []string{diffCmd}
	scenarios := []string{"git diff --check"}
	for _, name := range names {
		commands = append(commands, approved[name].Command)
		scenarios = append(scenarios, name)
	}
	var policy []byte
	if isBatch {
		slices.Sort(shas)
		policy, _ = json.Marshal([]any{"batch", names, commands, targetHead, shas, approved["*"].AcceptVerified, verified})
	} else {
		policy, _ = json.Marshal([]any{names, commands, plans[0].TargetHead, plans[0].SHA, approved["*"].AcceptVerified, verified})
	}
	return mergeSuite{id: fmt.Sprintf("%x", sha256.Sum256(policy)), commands: commands, scenarios: scenarios}, nil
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
			evalCtx, cancel := context.WithTimeout(baseCtx, eval.DefaultTimeout)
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
	report, err := eval.Evaluate(ctx, eval.Request{PolicyCommit: key.policyCommit, RepoDir: repo.Path, Ref: commit, Commands: s.commands, Timeout: eval.DefaultTimeout})
	if diagErr := diagnoseMergeEvalReport(s, commit, tree, report, err, ctx.Err()); diagErr != nil {
		return empty, diagErr
	}
	proof := gitcheck.IntegrationProof{Tree: tree, Checks: s.id, Passed: true}
	storeIntegrationProof(key, proof)
	return proof, nil
}

type preparedMerge struct {
	rev      int64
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
	tip := p.SHA
	if p.SyncHead != "" {
		tip = p.SyncHead
	}
	tree, err := repo.CommitTreeSHA(ctx, tip)
	if err != nil || tree == "" {
		return mergeSuite{}, emptyProof, problem("Не удалось определить tree_sha итогового коммита.")
	}
	proof, err := suite.run(repo)(ctx, tip)
	if err != nil {
		return mergeSuite{}, emptyProof, mergeProblem(err)
	}
	if !proof.Passed || proof.Tree != tree || proof.Checks != suite.id {
		return mergeSuite{}, emptyProof, problem("Нет подтверждения обязательных проверок итогового дерева.")
	}
	return suite, proof, nil
}

func (a *App) prepareMerge(ctx context.Context, input mergeRequest, repo gitcheck.Repository) (preparedMerge, error) {
	var empty preparedMerge
	var data json.RawMessage
	if err := a.db.QueryRow(ctx, stateQuery).Scan(&data); err != nil {
		return empty, err
	}
	var meta struct{ Rev int64 }
	if json.Unmarshal(data, &meta) != nil || meta.Rev != input.Rev {
		return empty, stale
	}
	for _, p := range a.integrations(ctx, data) {
		if p.Target != input.Target || p.SHA != input.SHA || p.TargetHead != input.TargetHead || p.Source != input.Source || p.SyncHead != input.SyncHead {
			continue
		}
		if p.UpdateCheckout != input.UpdateCheckout {
			return empty, nil
		}
		targetRepo := repo
		if t := strings.TrimSpace(p.Target); t != "" {
			targetRepo.Branch = t
		}
		prep := preparedMerge{rev: meta.Rev, plan: p, hasPlan: true}
		if !p.CanMerge || len(p.Warnings) > 0 || p.MergeBlocked != "" {
			return prep, nil
		}
		if p.MergeMode == gitcheck.MergeModeThreeWay {
			suite, err := integrationSuite(ctx, targetRepo, p, data)
			if err != nil {
				return empty, err
			}
			v, err := targetRepo.CheckIntegration(ctx, p, suite.id, suite.run(targetRepo))
			if err != nil {
				return empty, a.attachMergeFailureArtifact(ctx, targetRepo, p, data, mergeProblem(err))
			}
			prep.suite = suite
			prep.verified = v
			return prep, nil
		}
		suite, proof, err := verifyFastForwardSuite(ctx, targetRepo, p, data)
		if err != nil {
			return empty, a.attachMergeFailureArtifact(ctx, targetRepo, p, data, err)
		}
		prep.suite = suite
		prep.ffProof = proof
		return prep, nil
	}
	return empty, nil
}
