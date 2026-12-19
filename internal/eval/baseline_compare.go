package eval

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	defaultBaselineCacheTTL        = 24 * time.Hour
	defaultBaselineCacheMaxEntries = 512
)

// BaselineCompareResult captures the stack-neutral comparison of a command
// between base_sha and HEAD without weakening the HEAD evaluation verdict.
type BaselineCompareResult struct {
	BaseSHA                string `json:"base_sha"`
	BaseExitCode           int    `json:"base_exit_code"`
	HeadExitCode           int    `json:"head_exit_code"`
	PreexistingBaseFailure bool   `json:"preexisting_base_failure"`
	Cached                 bool   `json:"cached"`
}

type baselineCacheKey struct {
	RepoID  string
	BaseSHA string
	Command string
}

type baselineCacheEntry struct {
	RepoID       string    `json:"repo_id"`
	BaseSHA      string    `json:"base_sha"`
	Command      string    `json:"command"`
	BaseExitCode int       `json:"base_exit_code"`
	CachedAt     time.Time `json:"cached_at"`
}

// BaselineCache is a thread-safe cache of baseline command exit codes keyed by
// (repo, base_sha, cmd) with TTL expiration, bounded memory size, and optional
// disk persistence across CLI invocations.
type BaselineCache struct {
	mu         sync.Mutex
	entries    map[baselineCacheKey]baselineCacheEntry
	ttl        time.Duration
	maxEntries int
	diskDir    string
	resolveDir func() (string, error)
	now        func() time.Time
}

var defaultBaselineCache = &BaselineCache{
	entries:    make(map[baselineCacheKey]baselineCacheEntry),
	ttl:        defaultBaselineCacheTTL,
	maxEntries: defaultBaselineCacheMaxEntries,
	resolveDir: resolveDefaultBaselineCacheRoot,
	now:        time.Now,
}

func newBaselineCache(diskDir string, ttl time.Duration, maxEntries int) *BaselineCache {
	if ttl <= 0 {
		ttl = defaultBaselineCacheTTL
	}
	if maxEntries <= 0 {
		maxEntries = defaultBaselineCacheMaxEntries
	}
	return &BaselineCache{
		entries:    make(map[baselineCacheKey]baselineCacheEntry),
		ttl:        ttl,
		maxEntries: maxEntries,
		diskDir:    strings.TrimSpace(diskDir),
		now:        time.Now,
	}
}

func (c *BaselineCache) currentTime() time.Time {
	if c != nil && c.now != nil {
		return c.now()
	}
	return time.Now()
}

func (c *BaselineCache) isExpired(entry baselineCacheEntry, now time.Time) bool {
	ttl := c.ttl
	if ttl <= 0 {
		ttl = defaultBaselineCacheTTL
	}
	return now.Sub(entry.CachedAt) > ttl
}

func (c *BaselineCache) effectiveDiskDir() string {
	if c.diskDir != "" {
		return c.diskDir
	}
	if c.resolveDir != nil {
		dir, err := c.resolveDir()
		if err == nil {
			c.diskDir = dir
		}
	}
	return c.diskDir
}

// Get returns a cached base_exit_code for (repoID, baseSHA, cmd) if present and fresh.
func (c *BaselineCache) Get(repoID, baseSHA, cmd string) (int, bool) {
	if c == nil || repoID == "" || baseSHA == "" || cmd == "" {
		return 0, false
	}
	key := baselineCacheKey{RepoID: repoID, BaseSHA: baseSHA, Command: cmd}
	now := c.currentTime()

	c.mu.Lock()
	defer c.mu.Unlock()

	if entry, ok := c.entries[key]; ok {
		if !c.isExpired(entry, now) {
			return entry.BaseExitCode, true
		}
		delete(c.entries, key)
	}

	diskDir := c.effectiveDiskDir()
	if diskDir == "" {
		return 0, false
	}
	entry, ok := readBaselineDiskEntry(diskDir, key)
	if !ok || c.isExpired(entry, now) {
		return 0, false
	}
	c.putLocked(key, entry, now)
	return entry.BaseExitCode, true
}

// Set stores a deterministic base_exit_code for (repoID, baseSHA, cmd).
func (c *BaselineCache) Set(repoID, baseSHA, cmd string, exitCode int) {
	if c == nil || repoID == "" || baseSHA == "" || cmd == "" || exitCode < 0 {
		return
	}
	key := baselineCacheKey{RepoID: repoID, BaseSHA: baseSHA, Command: cmd}
	now := c.currentTime().UTC()
	entry := baselineCacheEntry{
		RepoID:       repoID,
		BaseSHA:      baseSHA,
		Command:      cmd,
		BaseExitCode: exitCode,
		CachedAt:     now,
	}

	c.mu.Lock()
	c.putLocked(key, entry, now)
	diskDir := c.effectiveDiskDir()
	c.mu.Unlock()

	if diskDir != "" {
		writeBaselineDiskEntry(diskDir, key, entry)
	}
}

func (c *BaselineCache) putLocked(key baselineCacheKey, entry baselineCacheEntry, now time.Time) {
	if c.entries == nil {
		c.entries = make(map[baselineCacheKey]baselineCacheEntry)
	}
	maxEntries := c.maxEntries
	if maxEntries <= 0 {
		maxEntries = defaultBaselineCacheMaxEntries
	}
	if _, exists := c.entries[key]; !exists && len(c.entries) >= maxEntries {
		for k, v := range c.entries {
			if c.isExpired(v, now) {
				delete(c.entries, k)
			}
		}
		for len(c.entries) >= maxEntries {
			var oldestKey baselineCacheKey
			var oldestTime time.Time
			first := true
			for k, v := range c.entries {
				if first || v.CachedAt.Before(oldestTime) {
					oldestKey = k
					oldestTime = v.CachedAt
					first = false
				}
			}
			delete(c.entries, oldestKey)
		}
	}
	c.entries[key] = entry
}

func baselineDiskEntryPath(diskDir string, key baselineCacheKey) (repoDir, filePath string) {
	repoHash := repoSlotHash(key.RepoID)
	sum := sha256.Sum256([]byte(key.BaseSHA + "\x00" + key.Command))
	repoDir = filepath.Join(diskDir, repoHash)
	filePath = filepath.Join(repoDir, fmt.Sprintf("%x.json", sum))
	return repoDir, filePath
}

func readBaselineDiskEntry(diskDir string, key baselineCacheKey) (baselineCacheEntry, bool) {
	repoDir, filePath := baselineDiskEntryPath(diskDir, key)
	if err := verifyNotSymlinkIfExists(diskDir, true); err != nil {
		return baselineCacheEntry{}, false
	}
	if err := verifyNotSymlinkIfExists(repoDir, true); err != nil {
		return baselineCacheEntry{}, false
	}
	if err := verifyNotSymlinkIfExists(filePath, false); err != nil {
		return baselineCacheEntry{}, false
	}
	raw, err := os.ReadFile(filePath)
	if err != nil {
		return baselineCacheEntry{}, false
	}
	var entry baselineCacheEntry
	if err := json.Unmarshal(raw, &entry); err != nil {
		return baselineCacheEntry{}, false
	}
	if entry.RepoID != key.RepoID || entry.BaseSHA != key.BaseSHA || entry.Command != key.Command || entry.BaseExitCode < 0 {
		return baselineCacheEntry{}, false
	}
	return entry, true
}

func writeBaselineDiskEntry(diskDir string, key baselineCacheKey, entry baselineCacheEntry) {
	if err := ensureRealDir(diskDir, 0o700); err != nil {
		return
	}
	repoDir, filePath := baselineDiskEntryPath(diskDir, key)
	if err := ensureRealDir(repoDir, 0o700); err != nil {
		return
	}
	if err := verifyNotSymlinkIfExists(filePath, false); err != nil {
		return
	}
	raw, err := json.Marshal(entry)
	if err != nil {
		return
	}
	tmp, err := os.CreateTemp(repoDir, ".baseline-*.tmp")
	if err != nil {
		return
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return
	}
	if err := os.Rename(tmpName, filePath); err != nil {
		_ = os.Remove(tmpName)
	}
}

func resolveDefaultBaselineCacheRoot() (string, error) {
	slotsRoot, err := resolveDefaultEvalSlotsRoot()
	if err != nil {
		return "", err
	}
	cacheRoot := filepath.Join(filepath.Dir(slotsRoot), "eval-baseline-cache")
	if err := ensureRealDir(cacheRoot, 0o700); err != nil {
		return "", err
	}
	return cacheRoot, nil
}

func resolveBaselineBaseSHA(ctx context.Context, repoRoot, baseRef, headCommitSHA string) (string, error) {
	trimmed := strings.TrimSpace(baseRef)
	if trimmed != "" {
		if strings.HasPrefix(trimmed, "-") || strings.ContainsAny(trimmed, "\x00\r\n") {
			return "", fmt.Errorf("eval: invalid base git ref %q", trimmed)
		}
		sha, err := gitOutput(ctx, repoRoot, "rev-parse", "--verify", trimmed+"^{commit}")
		if err != nil {
			return "", fmt.Errorf("eval: resolve base commit for %q: %w", trimmed, err)
		}
		return sha, nil
	}

	var fallbackTarget string
	for _, candidate := range []string{"main", "master"} {
		targetSHA, err := gitOutput(ctx, repoRoot, "rev-parse", "--verify", candidate+"^{commit}")
		if err != nil {
			continue
		}
		if fallbackTarget == "" {
			fallbackTarget = targetSHA
		}
		if mb, mbErr := gitOutput(ctx, repoRoot, "merge-base", targetSHA, headCommitSHA); mbErr == nil && mb != "" && mb != headCommitSHA {
			return mb, nil
		}
	}
	if parentSHA, err := gitOutput(ctx, repoRoot, "rev-parse", "--verify", headCommitSHA+"~1^{commit}"); err == nil && parentSHA != "" {
		return parentSHA, nil
	}
	if fallbackTarget != "" {
		return fallbackTarget, nil
	}
	return "", errors.New("eval: cannot infer base commit for -compare-base; specify -base explicitly")
}

func runBaselineCompare(
	ctx context.Context,
	repoRoot, baseSHA string,
	timeout time.Duration,
	cmdEnv []string,
	checks []CheckResult,
	cache *BaselineCache,
) (*BaselineCompareResult, error) {
	if cache == nil {
		cache = defaultBaselineCache
	}
	repoID, err := resolveRepoCommonGitDir(ctx, repoRoot)
	if err != nil {
		return nil, err
	}

	var (
		baseWT      string
		cleanupBase func()
		boot        bootstrap
		baseCtx     context.Context
		baseCancel  context.CancelFunc
	)
	defer func() {
		if boot.clean != nil {
			boot.clean()
		}
		if cleanupBase != nil {
			cleanupBase()
		}
		if baseCancel != nil {
			baseCancel()
		}
	}()

	ensureBaseWorktree := func() error {
		if baseWT != "" {
			return nil
		}
		plan, err := resolveBootstrap(ctx, repoRoot, baseSHA)
		if err != nil {
			return err
		}
		baseCtx, baseCancel = context.WithTimeout(ctx, timeout)
		var wtErr error
		baseWT, cleanupBase, wtErr = createDetachedWorktree(baseCtx, repoRoot, baseSHA, "ctx-eval-base-cmp-*")
		if wtErr != nil {
			return wtErr
		}
		var bootErr error
		boot, bootErr = plan.prepare(baseCtx, "", baseWT)
		if bootErr != nil {
			return bootErr
		}
		return nil
	}

	for i := range checks {
		cmdStr := checks[i].Command
		baseExit, cached := cache.Get(repoID, baseSHA, cmdStr)
		if !cached {
			if err := ensureBaseWorktree(); err != nil {
				return nil, err
			}
			baseRes := runSingleCommand(baseCtx, baseWT, cmdEnv, cmdStr)
			baseExit = baseRes.ExitCode
			if baseRes.ExitCode >= 0 && baseRes.FailureKind != FailureTimeout {
				cache.Set(repoID, baseSHA, cmdStr, baseExit)
			}
		}
		headExit := checks[i].ExitCode
		cmp := BaselineCompareResult{
			BaseSHA:                baseSHA,
			BaseExitCode:           baseExit,
			HeadExitCode:           headExit,
			PreexistingBaseFailure: headExit != 0 && baseExit != 0,
			Cached:                 cached,
		}
		checks[i].BaselineCompare = &cmp
	}

	return summarizeBaselineCompare(checks), nil
}

func (r *Report) attachBaselineCompare(summary *BaselineCompareResult) {
	if summary == nil {
		return
	}
	r.BaselineCompare = summary
	baseExit := summary.BaseExitCode
	headExit := summary.HeadExitCode
	preexisting := summary.PreexistingBaseFailure
	r.BaseExitCode = &baseExit
	r.HeadExitCode = &headExit
	r.PreexistingBaseFailure = &preexisting
}

func summarizeBaselineCompare(checks []CheckResult) *BaselineCompareResult {
	var first *BaselineCompareResult
	var firstHeadFail *BaselineCompareResult
	var firstNewRegression *BaselineCompareResult
	var firstBaseFail *BaselineCompareResult
	allCached := true

	for i := range checks {
		cmp := checks[i].BaselineCompare
		if cmp == nil {
			continue
		}
		if first == nil {
			first = cmp
		}
		if !cmp.Cached {
			allCached = false
		}
		if cmp.HeadExitCode != 0 {
			if firstHeadFail == nil {
				firstHeadFail = cmp
			}
			if !cmp.PreexistingBaseFailure && firstNewRegression == nil {
				firstNewRegression = cmp
			}
		}
		if cmp.BaseExitCode != 0 && firstBaseFail == nil {
			firstBaseFail = cmp
		}
	}
	if first == nil {
		return nil
	}

	var chosen *BaselineCompareResult
	switch {
	case firstNewRegression != nil:
		chosen = firstNewRegression
	case firstHeadFail != nil:
		chosen = firstHeadFail
	case firstBaseFail != nil:
		chosen = firstBaseFail
	default:
		chosen = first
	}
	summary := *chosen
	summary.Cached = allCached
	summary.PreexistingBaseFailure = firstHeadFail != nil && firstNewRegression == nil
	return &summary
}
