package schedule

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"go.yaml.in/yaml/v3"

	"vernier/internal/gitcheck"
)

const (
	DerivedSQL                  = "make sqlc"
	DerivedAPI                  = "make generate-api"
	derivedPolicyPath           = ".vernier/policy.yaml"
	builtinGenDBDir             = "internal/desk/dbgen/"
	builtinGenClient            = "web/src/api/generated/"
	builtinOpenAPIPath          = "web/openapi.json"
	derivedRulesCacheMaxEntries = 256
)

// DerivedRule identifies a supported generator and its complete set of outputs.
type DerivedRule struct {
	Paths []string `yaml:"paths"`
	Regen string   `yaml:"regen"`
}

type derivedRulesCacheKey struct {
	repoPath string
	headSHA  string
}

type derivedRulesCache struct {
	mu      sync.RWMutex
	max     int
	entries map[derivedRulesCacheKey][]DerivedRule
	order   []derivedRulesCacheKey
}

var (
	defaultDerivedRulesCache = &derivedRulesCache{max: derivedRulesCacheMaxEntries}
	runDerivedGitFn          = runDerivedGit
)

func cloneDerivedRules(rules []DerivedRule) []DerivedRule {
	if rules == nil {
		return nil
	}
	out := make([]DerivedRule, len(rules))
	for i, r := range rules {
		out[i] = DerivedRule{
			Paths: slices.Clone(r.Paths),
			Regen: r.Regen,
		}
	}
	return out
}

func (c *derivedRulesCache) get(key derivedRulesCacheKey) ([]DerivedRule, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	rules, ok := c.entries[key]
	if !ok {
		return nil, false
	}
	return cloneDerivedRules(rules), true
}

func (c *derivedRulesCache) set(key derivedRulesCacheKey, rules []DerivedRule) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.max <= 0 {
		return
	}
	if c.entries == nil {
		c.entries = make(map[derivedRulesCacheKey][]DerivedRule)
	}
	if _, exists := c.entries[key]; !exists {
		for len(c.entries) >= c.max && len(c.order) > 0 {
			oldest := c.order[0]
			c.order = c.order[1:]
			delete(c.entries, oldest)
		}
		c.order = append(c.order, key)
	}
	c.entries[key] = cloneDerivedRules(rules)
}

func (c *derivedRulesCache) clear() {
	c.mu.Lock()
	c.entries = nil
	c.order = nil
	c.mu.Unlock()
}

// LoadDerivedRules reads only the committed target policy, never the active checkout.
func LoadDerivedRules(ctx context.Context, repo Repo, head string) ([]DerivedRule, error) {
	if repo.Path == "" || repo.Branch == "" {
		return nil, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if head == "" {
		var err error
		head, err = (gitcheck.Repository{Path: repo.Path}).Head(ctx, repo.Branch)
		if err != nil {
			return nil, err
		}
	}
	cacheKey := derivedRulesCacheKey{repoPath: filepath.Clean(repo.Path), headSHA: head}
	if head != "" {
		if cached, ok := defaultDerivedRulesCache.get(cacheKey); ok {
			return cached, nil
		}
	}
	data, err := ReadDerivedPolicy(ctx, repo, head)
	if err != nil {
		return nil, err
	}
	if len(data) == 0 {
		if head != "" {
			defaultDerivedRulesCache.set(cacheKey, nil)
		}
		return nil, nil
	}
	rules, err := parseDerivedRules(data)
	if err != nil {
		return nil, err
	}
	if len(rules) == 0 {
		if head != "" {
			defaultDerivedRulesCache.set(cacheKey, nil)
		}
		return nil, nil
	}
	var entries map[string]string
	for i := range rules {
		rule := &rules[i]
		if !IsBuiltinDerivedRule(*rule) {
			continue
		}
		if entries == nil {
			entries, err = derivedTreeEntries(ctx, repo.Path, head)
			if err != nil {
				return nil, err
			}
		}
		if err := resolveBuiltinDerivedRule(ctx, repo.Path, head, rule, entries); err != nil {
			return nil, err
		}
	}
	if head != "" {
		defaultDerivedRulesCache.set(cacheKey, rules)
	}
	return rules, nil
}

func resolveBuiltinDerivedRule(ctx context.Context, repoPath, head string, rule *DerivedRule, entries map[string]string) error {
	prefix, marker, inputs := recipeFiles(rule.Regen)
	if !hasDerivedInputs(ctx, repoPath, head, rule.Regen, inputs, entries) {
		return fmt.Errorf("неполные входы генератора %q", rule.Regen)
	}
	raw, err := runDerivedGitFn(ctx, repoPath, "grep", "-l", "-z", "--no-textconv", "-F", "-e", marker, head, "--", prefix)
	if err != nil {
		return fmt.Errorf("не удалось подтвердить выходы %q: %w", rule.Regen, err)
	}
	verified := make(map[string]struct{})
	var verifiedPaths []string
	for entry := range strings.SplitSeq(string(raw), "\x00") {
		name, ok := strings.CutPrefix(entry, head+":"+prefix)
		if !ok {
			continue
		}
		full := prefix + name
		if !regularDerivedMode(entries[full]) {
			continue
		}
		if _, seen := verified[full]; !seen {
			verified[full] = struct{}{}
			verifiedPaths = append(verifiedPaths, full)
		}
	}
	if len(verifiedPaths) == 0 {
		return fmt.Errorf("неполные выходы генератора %q", rule.Regen)
	}
	allGenerated := true
	for path, mode := range entries {
		if !strings.HasPrefix(path, prefix) || mode == "040000" {
			continue
		}
		if _, ok := verified[path]; !ok {
			allGenerated = false
			break
		}
	}
	rule.Paths = nil
	if rule.Regen == DerivedAPI {
		if entries[builtinOpenAPIPath] != "100644" {
			return fmt.Errorf("не удалось подтвердить выход %s", builtinOpenAPIPath)
		}
		rule.Paths = append(rule.Paths, builtinOpenAPIPath)
	}
	if allGenerated {
		rule.Paths = append(rule.Paths, prefix)
	}
	rule.Paths = append(rule.Paths, verifiedPaths...)
	return nil
}

// ReadDerivedPolicy returns the policy blob for the selected target commit.
func ReadDerivedPolicy(ctx context.Context, repo Repo, head string) ([]byte, error) {
	if repo.Path == "" || repo.Branch == "" {
		return nil, nil
	}
	if head == "" {
		var err error
		head, err = (gitcheck.Repository{Path: repo.Path}).Head(ctx, repo.Branch)
		if err != nil {
			return nil, err
		}
	}
	if err := (gitcheck.Repository{Path: repo.Path}).CheckCommit(ctx, head); err != nil {
		return nil, err
	}
	entry, err := runDerivedGitFn(ctx, repo.Path, "ls-tree", head, "--", derivedPolicyPath)
	if err != nil || len(entry) == 0 {
		return nil, err
	}
	if !strings.HasPrefix(string(entry), "100644 blob ") && !strings.HasPrefix(string(entry), "100755 blob ") {
		return nil, fmt.Errorf("некорректный файл %s", derivedPolicyPath)
	}
	return runDerivedGitFn(ctx, repo.Path, "show", head+":"+derivedPolicyPath)
}

func runDerivedGit(ctx context.Context, dir string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"--no-replace-objects"}, args...)...)
	cmd.Dir = dir
	for _, env := range os.Environ() {
		if !strings.HasPrefix(env, "GIT_") {
			cmd.Env = append(cmd.Env, env)
		}
	}
	cmd.Env = append(cmd.Env, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_NO_LAZY_FETCH=1")
	return cmd.Output()
}

// IsBuiltinDerivedRule identifies policy entries that require built-in validation.
func IsBuiltinDerivedRule(rule DerivedRule) bool {
	builtin := []string{builtinGenDBDir, builtinGenClient, builtinOpenAPIPath}
	return rule.Regen == DerivedSQL || rule.Regen == DerivedAPI || gitcheck.ScopesOverlap(rule.Paths, builtin)
}

func recipeFiles(recipe string) (string, string, []string) {
	switch recipe {
	case DerivedSQL:
		return builtinGenDBDir, "// Code generated by sqlc. DO NOT EDIT.", []string{"sqlc.yaml"}
	case DerivedAPI:
		return builtinGenClient, " * Generated by orval ", []string{
			"go.mod", "go.sum", "scripts/gen_openapi.go", "web/bun.lock", "web/orval.config.ts", "web/package.json",
		}
	default:
		return "", "", nil
	}
}

// GeneratedOutput reports whether a recipe identifies this path and file header as generated.
func GeneratedOutput(recipe, path, header string) bool {
	prefix, marker, _ := recipeFiles(recipe)
	return prefix != "" && strings.HasPrefix(path, prefix) && strings.Contains(header, marker)
}

func hasDerivedInputs(ctx context.Context, repo, head, recipe string, inputs []string, entries map[string]string) bool {
	makefile, err := runDerivedGitFn(ctx, repo, "show", head+":Makefile")
	if err != nil || !hasDerivedTarget(string(makefile), recipe) {
		return false
	}
	for _, path := range inputs {
		if !regularDerivedMode(entries[path]) {
			return false
		}
	}
	return recipe != DerivedSQL || validSQLInputs(ctx, repo, head, entries)
}

func hasDerivedTarget(makefile, recipe string) bool {
	target := strings.TrimPrefix(recipe, "make ") + ":"
	_, body, ok := strings.Cut("\n"+makefile, "\n"+target)
	if !ok {
		return false
	}
	lines := strings.Split(body, "\n")
	end := 1
	for end < len(lines) && strings.HasPrefix(lines[end], "\t") {
		end++
	}
	command := strings.Join(lines[1:end], "\n")
	switch recipe {
	case DerivedSQL:
		return strings.Contains(command, "sqlc") && strings.Contains(command, "generate")
	case DerivedAPI:
		return strings.Contains(command, "scripts/gen_openapi.go") && strings.Contains(command, "orval.config.ts")
	default:
		return false
	}
}

func derivedTreeEntries(ctx context.Context, repo, head string) (map[string]string, error) {
	raw, err := runDerivedGitFn(ctx, repo, "ls-tree", "-r", "-t", "-z", head)
	if err != nil {
		return nil, err
	}
	entries := make(map[string]string)
	for entry := range strings.SplitSeq(string(raw), "\x00") {
		meta, path, ok := strings.Cut(entry, "\t")
		mode, _, valid := strings.Cut(meta, " ")
		if ok && valid {
			entries[path] = mode
		}
	}
	return entries, nil
}

func regularDerivedMode(mode string) bool {
	return mode == "100644" || mode == "100755"
}

func validSQLInputs(ctx context.Context, repo, head string, entries map[string]string) bool {
	raw, err := runDerivedGitFn(ctx, repo, "show", head+":sqlc.yaml")
	if err != nil {
		return false
	}
	var config struct {
		SQL []struct {
			Schema  yaml.Node
			Queries yaml.Node
		}
	}
	if yaml.Unmarshal(raw, &config) != nil || len(config.SQL) == 0 {
		return false
	}
	for _, source := range config.SQL {
		for _, node := range []yaml.Node{source.Schema, source.Queries} {
			var paths []string
			if node.Kind == yaml.ScalarNode && node.Tag == "!!str" {
				paths = []string{node.Value}
			} else if err := node.Decode(&paths); err != nil {
				return false
			}
			norm, err := gitcheck.NormalizeScope(paths)
			if err != nil || len(norm) == 0 {
				return false
			}
			for _, path := range norm {
				mode := entries[strings.TrimSuffix(path, "/")]
				if !regularDerivedMode(mode) && mode != "040000" {
					return false
				}
			}
		}
	}
	return true
}

// ValidateDerivedRegenCommand validates a derived_paths regen command against empty, control, injection, and destructive patterns.
func ValidateDerivedRegenCommand(raw string) (string, error) {
	cmd := strings.TrimSpace(raw)
	if cmd == "" || strings.ContainsAny(cmd, "\x00\r\n`") || strings.Contains(cmd, "$(") {
		return "", errors.New("некорректная команда regen в derived_paths")
	}
	lower := strings.ToLower(cmd)
	for _, bad := range []string{"sudo ", "sudo\t", "mkfs", "dd if=", ":(){"} {
		if strings.Contains(lower, bad) {
			return "", errors.New("небезопасная команда regen в derived_paths")
		}
	}
	for rest := lower; ; {
		idx := strings.Index(rest, "rm -rf /")
		if idx < 0 {
			return cmd, nil
		}
		after := rest[idx+len("rm -rf /"):]
		if after == "" || strings.ContainsAny(after[:1], " \t;|&*") {
			return "", errors.New("небезопасная команда regen в derived_paths")
		}
		rest = after
	}
}

func parseDerivedRules(data []byte) ([]DerivedRule, error) {
	var doc struct {
		Derived []map[string]yaml.Node `yaml:"derived_paths"`
	}
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	rules := make([]DerivedRule, 0, len(doc.Derived))
	for _, raw := range doc.Derived {
		paths, regen := raw["paths"], raw["regen"]
		var rule DerivedRule
		if len(raw) != 2 || paths.Decode(&rule.Paths) != nil || regen.Decode(&rule.Regen) != nil {
			return nil, fmt.Errorf("неполное или неподдерживаемое правило derived_paths")
		}
		norm, ok := normalizeDerivedRule(rule)
		if !ok {
			return nil, fmt.Errorf("неполное или неподдерживаемое правило derived_paths")
		}
		if slices.ContainsFunc(rules, func(r DerivedRule) bool { return r.Regen == norm.Regen }) {
			return nil, fmt.Errorf("повторное правило derived_paths для %q", norm.Regen)
		}
		rules = append(rules, norm)
	}
	// The API generator imports Desk, including the generated database package.
	slices.SortFunc(rules, func(a, b DerivedRule) int {
		return strings.Compare(b.Regen, a.Regen)
	})
	return rules, nil
}

func normalizeDerivedRule(rule DerivedRule) (DerivedRule, bool) {
	regen, err := ValidateDerivedRegenCommand(rule.Regen)
	if err != nil {
		return DerivedRule{}, false
	}
	paths, err := gitcheck.NormalizeScope(rule.Paths)
	if err != nil || len(paths) == 0 {
		return DerivedRule{}, false
	}
	norm := DerivedRule{Paths: paths, Regen: regen}
	if IsBuiltinDerivedRule(norm) && !supportedBuiltinDerivedRule(norm) {
		return DerivedRule{}, false
	}
	return norm, true
}

func supportedBuiltinDerivedRule(rule DerivedRule) bool {
	switch rule.Regen {
	case DerivedSQL:
		return slices.Equal(rule.Paths, []string{builtinGenDBDir})
	case DerivedAPI:
		return slices.Equal(rule.Paths, []string{builtinOpenAPIPath, builtinGenClient})
	default:
		return false
	}
}

// RepoDerivedPaths resolves all configured outputs, with ordinary conflicts on policy errors.
func RepoDerivedPaths(ctx context.Context, repo Repo) []string {
	rules, err := LoadDerivedRules(ctx, repo, "")
	if err != nil {
		return nil
	}
	var paths []string
	for _, rule := range rules {
		paths = append(paths, rule.Paths...)
	}
	return paths
}

// LoadRepoDerivedPaths populates conflict exceptions per repository and target branch.
func (s *Snapshot) LoadRepoDerivedPaths(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	s.DerivedByRepo = make(map[string][]string, len(s.Repos))
	s.derivedByBranch = make(map[pendingTarget][]string, len(s.Repos))
	s.derivedProbeErr = nil

	activeBranch := strings.TrimSpace(s.ActiveBranch)
	loadFor := func(repoKey, branch string) []string {
		repo, ok := s.Repos[repoKey]
		if !ok || repo.Path == "" {
			return nil
		}
		branch = strings.TrimSpace(branch)
		if branch == "" {
			branch = strings.TrimSpace(repo.Branch)
		}
		if branch == "" {
			return nil
		}
		target := pendingTarget{repo: repoKey, branch: branch}
		if cached, ok := s.derivedByBranch[target]; ok {
			return cached
		}
		paths := RepoDerivedPaths(ctx, Repo{Path: repo.Path, Branch: branch})
		s.derivedByBranch[target] = paths
		return paths
	}

	for key, repo := range s.Repos {
		if ctx.Err() != nil {
			break
		}
		branch := strings.TrimSpace(repo.Branch)
		if activeBranch != "" {
			branch = activeBranch
		}
		s.DerivedByRepo[key] = loadFor(key, branch)
	}
	for _, t := range s.Tasks {
		if ctx.Err() != nil {
			break
		}
		taskBranch := strings.TrimSpace(t.Branch)
		if t.Repo == "" || taskBranch == "" {
			continue
		}
		eligible := t.Verdict == "approve" && t.State == "results_due"
		activeRun := len(t.Runs) > 0 && t.Kind != "group" && t.State != "evidence_complete"
		if !eligible && !activeRun {
			continue
		}
		if activeBranch != "" && taskBranch != activeBranch {
			continue
		}
		loadFor(t.Repo, taskBranch)
	}
	s.derivedProbeErr = ctx.Err()
}

// DerivedPathsFor returns cached derived paths for repo and target branch.
func (s Snapshot) DerivedPathsFor(repo, branch string) []string {
	return s.derivedPathsForBranch(repo, branch, nil)
}

func (s Snapshot) derivedPathsForBranch(repo, branch string, fallback []string) []string {
	if s.DerivedByRepo == nil && s.derivedByBranch == nil {
		return fallback
	}
	branch = strings.TrimSpace(branch)
	if branch == "" {
		branch = strings.TrimSpace(s.ActiveBranch)
	}
	if branch == "" {
		branch = strings.TrimSpace(s.Repos[repo].Branch)
	}
	if branch != "" && s.derivedByBranch != nil {
		if paths, ok := s.derivedByBranch[pendingTarget{repo: repo, branch: branch}]; ok {
			return paths
		}
	}
	if active := strings.TrimSpace(s.ActiveBranch); active != "" && branch != "" && branch != active {
		return nil
	}
	if s.derivedByBranch != nil {
		if repoBranch := strings.TrimSpace(s.Repos[repo].Branch); repoBranch != "" && branch != "" && branch != repoBranch {
			return nil
		}
	}
	if s.DerivedByRepo != nil {
		return s.DerivedByRepo[repo]
	}
	return fallback
}
