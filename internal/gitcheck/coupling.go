package gitcheck

import (
	"context"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
)

const (
	DefaultCouplingMaxCommits        = 200
	DefaultCouplingMinSupport        = 3
	DefaultCouplingMinConfidence     = 0.70
	DefaultCouplingMaxFilesPerCommit = 50
)

// CouplingOptions configures Evolutionary Coupling analysis over git history.
type CouplingOptions struct {
	MaxCommits        int
	MinSupport        int
	MinConfidence     float64
	MaxFilesPerCommit int
}

// CoupledPath describes a historically co-changed path B missing from planned paths when A is planned.
type CoupledPath struct {
	Source        string  `json:"source"`
	Target        string  `json:"target"`
	CoCommits     int     `json:"co_commits"`
	SourceCommits int     `json:"source_commits"`
	Confidence    float64 `json:"confidence"`
}

var (
	couplingCacheMu   sync.RWMutex
	couplingCache     = map[string][][]string{}
	runCouplingGitLog = defaultCouplingGitLog
)

func normalizeCouplingOptions(opts CouplingOptions) CouplingOptions {
	if opts.MaxCommits <= 0 {
		opts.MaxCommits = DefaultCouplingMaxCommits
	}
	if opts.MinSupport <= 0 {
		opts.MinSupport = DefaultCouplingMinSupport
	}
	if opts.MinConfidence <= 0 || opts.MinConfidence > 1 {
		opts.MinConfidence = DefaultCouplingMinConfidence
	}
	if opts.MaxFilesPerCommit <= 0 {
		opts.MaxFilesPerCommit = DefaultCouplingMaxFilesPerCommit
	}
	return opts
}

// DetectGitCoupling mines the last N non-merge commits in repoPath and returns
// files that historically co-change with plannedPaths (confidence >= 70%, support >= 3)
// but are not yet covered by plannedPaths and still exist in the working tree.
func DetectGitCoupling(ctx context.Context, repoPath string, plannedPaths []string, opts CouplingOptions) ([]CoupledPath, error) {
	repoPath = strings.TrimSpace(repoPath)
	if repoPath == "" || len(plannedPaths) == 0 {
		return nil, nil
	}
	opts = normalizeCouplingOptions(opts)
	commits, err := loadRecentCommitsCached(ctx, repoPath, opts.MaxCommits)
	if err != nil || len(commits) == 0 {
		return nil, err
	}
	raw := AnalyzeCommitCoupling(commits, plannedPaths, opts)
	if len(raw) == 0 {
		return nil, nil
	}
	// Filter out targets that no longer exist in the repository.
	out := make([]CoupledPath, 0, len(raw))
	for _, c := range raw {
		full := filepath.Join(repoPath, filepath.FromSlash(c.Target))
		if info, statErr := os.Stat(full); statErr == nil && !info.IsDir() {
			out = append(out, c)
		}
	}
	return out, nil
}

type plannedScope struct {
	files []string
	set   map[string]bool
	dirs  []string
}

// AnalyzeCommitCoupling computes Evolutionary Coupling from parsed per-commit file lists.
func AnalyzeCommitCoupling(commits [][]string, plannedPaths []string, opts CouplingOptions) []CoupledPath {
	if len(commits) == 0 || len(plannedPaths) == 0 {
		return nil
	}
	opts = normalizeCouplingOptions(opts)
	scope := parsePlannedScope(plannedPaths)
	if len(scope.files) == 0 {
		return nil
	}
	sourceCount, coCount := countCommitCoChanges(commits, scope.set, opts.MaxFilesPerCommit)
	out := collectCoupledPaths(scope, sourceCount, coCount, opts)
	slices.SortFunc(out, compareCoupledPaths)
	return out
}

func parsePlannedScope(plannedPaths []string) plannedScope {
	scope := plannedScope{
		files: make([]string, 0, len(plannedPaths)),
		set:   make(map[string]bool, len(plannedPaths)),
	}
	for _, raw := range plannedPaths {
		trimmed := strings.TrimSpace(strings.ReplaceAll(raw, "\\", "/"))
		isDir := strings.HasSuffix(trimmed, "/")
		clean := strings.TrimPrefix(path.Clean(strings.TrimSuffix(trimmed, "/")), "./")
		if clean == "" || clean == "." {
			continue
		}
		if isDir {
			scope.dirs = append(scope.dirs, clean)
			continue
		}
		if !scope.set[clean] {
			scope.set[clean] = true
			scope.files = append(scope.files, clean)
		}
	}
	return scope
}

func countCommitCoChanges(commits [][]string, plannedSet map[string]bool, maxFilesPerCommit int) (map[string]int, map[string]map[string]int) {
	sourceCount := make(map[string]int, len(plannedSet))
	coCount := make(map[string]map[string]int, len(plannedSet))
	for _, files := range commits {
		if len(files) < 2 || len(files) > maxFilesPerCommit {
			continue
		}
		uniq, touchedSources := normalizeCommitFiles(files, plannedSet)
		if len(touchedSources) == 0 {
			continue
		}
		recordCommitCoChanges(uniq, touchedSources, sourceCount, coCount)
	}
	return sourceCount, coCount
}

func normalizeCommitFiles(files []string, plannedSet map[string]bool) ([]string, []string) {
	uniq := make([]string, 0, len(files))
	seen := make(map[string]bool, len(files))
	var touchedSources []string
	for _, f := range files {
		clean := strings.TrimPrefix(path.Clean(strings.ReplaceAll(strings.TrimSpace(f), "\\", "/")), "./")
		if clean == "" || clean == "." || seen[clean] {
			continue
		}
		seen[clean] = true
		uniq = append(uniq, clean)
		if plannedSet[clean] {
			touchedSources = append(touchedSources, clean)
		}
	}
	return uniq, touchedSources
}

func recordCommitCoChanges(uniq, touchedSources []string, sourceCount map[string]int, coCount map[string]map[string]int) {
	for _, src := range touchedSources {
		sourceCount[src]++
		if coCount[src] == nil {
			coCount[src] = make(map[string]int)
		}
		for _, other := range uniq {
			if other == src {
				continue
			}
			coCount[src][other]++
		}
	}
}

func collectCoupledPaths(
	scope plannedScope,
	sourceCount map[string]int,
	coCount map[string]map[string]int,
	opts CouplingOptions,
) []CoupledPath {
	var out []CoupledPath
	for _, src := range scope.files {
		total := sourceCount[src]
		if total < opts.MinSupport {
			continue
		}
		out = appendSourceCouplings(out, src, total, coCount[src], scope, opts)
	}
	return out
}

func appendSourceCouplings(
	out []CoupledPath,
	src string,
	total int,
	targets map[string]int,
	scope plannedScope,
	opts CouplingOptions,
) []CoupledPath {
	for target, count := range targets {
		if count < opts.MinSupport {
			continue
		}
		if isPathCoveredByPlan(target, scope.set, scope.dirs) {
			continue
		}
		conf := float64(count) / float64(total)
		if conf+1e-9 < opts.MinConfidence {
			continue
		}
		out = append(out, CoupledPath{
			Source:        src,
			Target:        target,
			CoCommits:     count,
			SourceCommits: total,
			Confidence:    conf,
		})
	}
	return out
}

func compareCoupledPaths(a, b CoupledPath) int {
	if a.Source != b.Source {
		return strings.Compare(a.Source, b.Source)
	}
	if a.Confidence != b.Confidence {
		if a.Confidence > b.Confidence {
			return -1
		}
		return 1
	}
	if a.CoCommits != b.CoCommits {
		return b.CoCommits - a.CoCommits
	}
	return strings.Compare(a.Target, b.Target)
}

func isPathCoveredByPlan(candidate string, plannedFiles map[string]bool, plannedDirs []string) bool {
	if plannedFiles[candidate] {
		return true
	}
	for _, dir := range plannedDirs {
		if candidate == dir || strings.HasPrefix(candidate, dir+"/") {
			return true
		}
	}
	return false
}

func loadRecentCommitsCached(ctx context.Context, repoPath string, maxCommits int) ([][]string, error) {
	headSHA := fastReadGitHeadSHA(ctx, repoPath)
	cacheKey := ""
	if headSHA != "" {
		cacheKey = repoPath + "\x00" + headSHA + "\x00" + strconv.Itoa(maxCommits)
		couplingCacheMu.RLock()
		cached, ok := couplingCache[cacheKey]
		couplingCacheMu.RUnlock()
		if ok {
			return cached, nil
		}
	}

	couplingCacheMu.RLock()
	logFn := runCouplingGitLog
	couplingCacheMu.RUnlock()

	out, err := logFn(ctx, repoPath, headSHA, maxCommits)
	if err != nil {
		return nil, err
	}
	commits := parseGitLogNameOnly(out)

	if cacheKey != "" {
		couplingCacheMu.Lock()
		if len(couplingCache) > 32 {
			couplingCache = map[string][][]string{}
		}
		couplingCache[cacheKey] = commits
		couplingCacheMu.Unlock()
	}
	return commits, nil
}

func defaultCouplingGitLog(ctx context.Context, repoPath, headSHA string, maxCommits int) (string, error) {
	r := Repository{Path: repoPath}
	args := []string{"log"}
	if headSHA = strings.TrimSpace(headSHA); headSHA != "" {
		args = append(args, headSHA)
	}
	args = append(args, "-n", strconv.Itoa(maxCommits), "--no-merges", "--no-renames", "--name-only", "--pretty=format:---COMMIT---")
	return r.git(ctx, args...)
}

func parseGitLogNameOnly(raw string) [][]string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var commits [][]string
	var cur []string
	inCommit := false
	for line := range strings.SplitSeq(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "---COMMIT---" {
			if inCommit && len(cur) > 0 {
				commits = append(commits, cur)
			}
			cur = nil
			inCommit = true
			continue
		}
		if line == "" || !inCommit {
			continue
		}
		cur = append(cur, line)
	}
	if inCommit && len(cur) > 0 {
		commits = append(commits, cur)
	}
	return commits
}

// fastReadGitHeadSHA resolves HEAD directly from .git files (<0.1ms) with fallback to git rev-parse.
func fastReadGitHeadSHA(ctx context.Context, repoPath string) string {
	gitDir := resolveGitDirFast(repoPath)
	if gitDir != "" {
		if rawHead, err := os.ReadFile(filepath.Join(gitDir, "HEAD")); err == nil {
			head := strings.TrimSpace(string(rawHead))
			if strings.HasPrefix(head, "ref:") {
				refName := strings.TrimSpace(strings.TrimPrefix(head, "ref:"))
				if sha := readRefFileFast(gitDir, refName); sha != "" {
					return sha
				}
			} else if len(head) >= 40 {
				return head
			}
		}
	}
	r := Repository{Path: repoPath}
	sha, err := r.git(ctx, "rev-parse", "HEAD")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(sha)
}

func resolveGitDirFast(repoPath string) string {
	dotGit := filepath.Join(repoPath, ".git")
	info, err := os.Stat(dotGit)
	if err != nil {
		return ""
	}
	if info.IsDir() {
		return dotGit
	}
	raw, err := os.ReadFile(dotGit)
	if err != nil {
		return ""
	}
	line := strings.TrimSpace(string(raw))
	if !strings.HasPrefix(line, "gitdir:") {
		return ""
	}
	target := strings.TrimSpace(strings.TrimPrefix(line, "gitdir:"))
	if !filepath.IsAbs(target) {
		target = filepath.Join(repoPath, target)
	}
	return filepath.Clean(target)
}

func readRefFileFast(gitDir, refName string) string {
	if raw, err := os.ReadFile(filepath.Join(gitDir, filepath.FromSlash(refName))); err == nil {
		if sha := strings.TrimSpace(string(raw)); len(sha) >= 40 {
			return sha
		}
	}
	// Worktree common dir fallback
	if rawCommon, err := os.ReadFile(filepath.Join(gitDir, "commondir")); err == nil {
		common := strings.TrimSpace(string(rawCommon))
		if !filepath.IsAbs(common) {
			common = filepath.Join(gitDir, common)
		}
		if raw, err := os.ReadFile(filepath.Join(common, filepath.FromSlash(refName))); err == nil {
			if sha := strings.TrimSpace(string(raw)); len(sha) >= 40 {
				return sha
			}
		}
	}
	return ""
}
