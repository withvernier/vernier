package projection

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"
)

// BuildInfo identifies the compiled vrn-desk binary (typically injected via Makefile -ldflags).
type BuildInfo struct {
	Version   string
	Commit    string
	BuildTime string
	ExePath   string
}

var deskBuildState struct {
	mu   sync.RWMutex
	info BuildInfo
}

// SetBuildInfo configures the running vrn-desk binary metadata used by /api/state freshness checks.
func SetBuildInfo(info BuildInfo) {
	deskBuildState.mu.Lock()
	deskBuildState.info = BuildInfo{
		Version:   strings.TrimSpace(info.Version),
		Commit:    strings.TrimSpace(info.Commit),
		BuildTime: strings.TrimSpace(info.BuildTime),
		ExePath:   strings.TrimSpace(info.ExePath),
	}
	deskBuildState.mu.Unlock()
	resetBinaryFreshnessCache()
}

// GetBuildInfo returns the configured vrn-desk build metadata.
func GetBuildInfo() BuildInfo {
	deskBuildState.mu.RLock()
	info := deskBuildState.info
	deskBuildState.mu.RUnlock()
	return info
}

const (
	binaryFreshnessCacheTTL          = 30 * time.Second
	binaryFreshnessCacheCap          = 8
	binaryFreshnessRevalidateTimeout = 5 * time.Second
)

type binaryFreshnessCacheKey struct {
	repoPath  string
	branch    string
	exePath   string
	commit    string
	buildTime string
}

type binaryFreshnessCacheEntry struct {
	stale  bool
	reason string
	until  time.Time
}

type binaryFreshnessResult struct {
	stale  bool
	reason string
}

var binaryFreshnessCache struct {
	mu         sync.Mutex
	epoch      uint64
	epochCtx   context.Context
	epochStop  context.CancelFunc
	entries    map[binaryFreshnessCacheKey]binaryFreshnessCacheEntry
	refreshing map[binaryFreshnessCacheKey]uint64
	group      singleflight.Group
	bgWG       sync.WaitGroup

	// Optional test hooks; always accessed under mu.
	nowFn    func() time.Time
	ttl      time.Duration
	detectFn func(ctx context.Context, repoPath, branch string, info BuildInfo) (bool, string)
}

func resetBinaryFreshnessCache() {
	binaryFreshnessCache.mu.Lock()
	binaryFreshnessCache.epoch++
	if binaryFreshnessCache.epochStop != nil {
		binaryFreshnessCache.epochStop()
		binaryFreshnessCache.epochStop = nil
		binaryFreshnessCache.epochCtx = nil
	}
	binaryFreshnessCache.entries = nil
	binaryFreshnessCache.refreshing = nil
	binaryFreshnessCache.mu.Unlock()
}

func waitBinaryFreshnessBackground() {
	binaryFreshnessCache.bgWG.Wait()
}

func binaryFreshnessNowLocked() time.Time {
	if binaryFreshnessCache.nowFn != nil {
		return binaryFreshnessCache.nowFn()
	}
	return time.Now()
}

func binaryFreshnessTTLLocked() time.Duration {
	if binaryFreshnessCache.ttl > 0 {
		return binaryFreshnessCache.ttl
	}
	return binaryFreshnessCacheTTL
}

func binaryFreshnessDetectLocked() func(context.Context, string, string, BuildInfo) (bool, string) {
	if binaryFreshnessCache.detectFn != nil {
		return binaryFreshnessCache.detectFn
	}
	return detectBinaryFreshness
}

func binaryFreshnessEpochCtxLocked() context.Context {
	if binaryFreshnessCache.epochCtx == nil {
		binaryFreshnessCache.epochCtx, binaryFreshnessCache.epochStop = context.WithCancel(context.Background())
	}
	return binaryFreshnessCache.epochCtx
}

func binaryFreshnessFlightKey(epoch uint64, key binaryFreshnessCacheKey) string {
	return fmt.Sprintf("%d\x00%s\x00%s\x00%s\x00%s\x00%s",
		epoch, key.repoPath, key.branch, key.exePath, key.commit, key.buildTime)
}

func DetectBinaryFreshnessCached(ctx context.Context, repoPath, branch string, info BuildInfo) (bool, string) {
	exePath := strings.TrimSpace(info.ExePath)
	if exePath == "" {
		if self, err := os.Executable(); err == nil {
			exePath = self
		}
	}
	key := binaryFreshnessCacheKey{
		repoPath:  repoPath,
		branch:    branch,
		exePath:   exePath,
		commit:    strings.TrimSpace(info.Commit),
		buildTime: strings.TrimSpace(info.BuildTime),
	}
	info.ExePath = exePath

	binaryFreshnessCache.mu.Lock()
	now := binaryFreshnessNowLocked()
	entry, ok := binaryFreshnessCache.entries[key]
	if ok && now.Before(entry.until) {
		binaryFreshnessCache.mu.Unlock()
		return entry.stale, entry.reason
	}
	epoch := binaryFreshnessCache.epoch
	epochCtx := binaryFreshnessEpochCtxLocked()
	detectFn := binaryFreshnessDetectLocked()
	if ok {
		ep, inFlight := binaryFreshnessCache.refreshing[key]
		shouldLaunch := !inFlight || ep != epoch
		if shouldLaunch {
			if binaryFreshnessCache.refreshing == nil {
				binaryFreshnessCache.refreshing = make(map[binaryFreshnessCacheKey]uint64)
			}
			binaryFreshnessCache.refreshing[key] = epoch
			binaryFreshnessCache.bgWG.Add(1)
		}
		binaryFreshnessCache.mu.Unlock()
		if shouldLaunch {
			go runBinaryFreshnessAsync(epoch, epochCtx, key, info, detectFn)
		}
		return entry.stale, entry.reason
	}
	binaryFreshnessCache.mu.Unlock()

	return runBinaryFreshnessSync(ctx, epoch, epochCtx, key, info, detectFn)
}

func runBinaryFreshnessAsync(
	epoch uint64,
	epochCtx context.Context,
	key binaryFreshnessCacheKey,
	info BuildInfo,
	detectFn func(context.Context, string, string, BuildInfo) (bool, string),
) {
	defer binaryFreshnessCache.bgWG.Done()
	defer clearBinaryFreshnessRefreshing(epoch, key)
	flightKey := binaryFreshnessFlightKey(epoch, key)
	_, _, _ = binaryFreshnessCache.group.Do(flightKey, func() (any, error) {
		return executeBinaryFreshnessRefresh(epoch, epochCtx, key, info, detectFn), nil
	})
}

func runBinaryFreshnessSync(
	ctx context.Context,
	epoch uint64,
	epochCtx context.Context,
	key binaryFreshnessCacheKey,
	info BuildInfo,
	detectFn func(context.Context, string, string, BuildInfo) (bool, string),
) (bool, string) {
	if ctx != nil && ctx.Err() != nil {
		return false, ""
	}
	flightKey := binaryFreshnessFlightKey(epoch, key)
	ch := binaryFreshnessCache.group.DoChan(flightKey, func() (any, error) {
		return executeBinaryFreshnessRefresh(epoch, epochCtx, key, info, detectFn), nil
	})
	if ctx == nil {
		res := <-ch
		v, _ := res.Val.(binaryFreshnessResult)
		return v.stale, v.reason
	}
	select {
	case res := <-ch:
		v, _ := res.Val.(binaryFreshnessResult)
		return v.stale, v.reason
	case <-ctx.Done():
		return false, ""
	}
}

func executeBinaryFreshnessRefresh(
	epoch uint64,
	epochCtx context.Context,
	key binaryFreshnessCacheKey,
	info BuildInfo,
	detectFn func(context.Context, string, string, BuildInfo) (bool, string),
) binaryFreshnessResult {
	binaryFreshnessCache.mu.Lock()
	if binaryFreshnessCache.epoch != epoch {
		binaryFreshnessCache.mu.Unlock()
		return binaryFreshnessResult{}
	}
	if entry, ok := binaryFreshnessCache.entries[key]; ok && binaryFreshnessNowLocked().Before(entry.until) {
		binaryFreshnessCache.mu.Unlock()
		return binaryFreshnessResult{stale: entry.stale, reason: entry.reason}
	}
	binaryFreshnessCache.mu.Unlock()

	refreshCtx, cancel := context.WithTimeout(epochCtx, binaryFreshnessRevalidateTimeout)
	defer cancel()
	stale, reason := detectFn(refreshCtx, key.repoPath, key.branch, info)
	res := binaryFreshnessResult{stale: stale, reason: reason}
	storeBinaryFreshnessResult(epoch, key, res)
	return res
}

func storeBinaryFreshnessResult(epoch uint64, key binaryFreshnessCacheKey, res binaryFreshnessResult) {
	binaryFreshnessCache.mu.Lock()
	defer binaryFreshnessCache.mu.Unlock()
	if binaryFreshnessCache.epoch != epoch {
		return
	}
	delete(binaryFreshnessCache.refreshing, key)
	if binaryFreshnessCache.entries == nil {
		binaryFreshnessCache.entries = make(map[binaryFreshnessCacheKey]binaryFreshnessCacheEntry)
	}
	now := binaryFreshnessNowLocked()
	if _, exists := binaryFreshnessCache.entries[key]; !exists && len(binaryFreshnessCache.entries) >= binaryFreshnessCacheCap {
		evictOldestBinaryFreshnessEntryLocked()
	}
	binaryFreshnessCache.entries[key] = binaryFreshnessCacheEntry{
		stale:  res.stale,
		reason: res.reason,
		until:  now.Add(binaryFreshnessTTLLocked()),
	}
}

func clearBinaryFreshnessRefreshing(epoch uint64, key binaryFreshnessCacheKey) {
	binaryFreshnessCache.mu.Lock()
	if binaryFreshnessCache.epoch == epoch {
		delete(binaryFreshnessCache.refreshing, key)
	}
	binaryFreshnessCache.mu.Unlock()
}

func evictOldestBinaryFreshnessEntryLocked() {
	var oldestKey binaryFreshnessCacheKey
	var oldestUntil time.Time
	first := true
	for k, v := range binaryFreshnessCache.entries {
		if first || v.until.Before(oldestUntil) {
			oldestKey, oldestUntil = k, v.until
			first = false
		}
	}
	if !first {
		delete(binaryFreshnessCache.entries, oldestKey)
	}
}

func detectBinaryFreshness(ctx context.Context, repoPath, branch string, info BuildInfo) (bool, string) {
	deskSrcDir := filepath.Join(repoPath, "cmd", "vrn-desk")
	if st, err := os.Stat(deskSrcDir); err != nil || !st.IsDir() {
		return false, ""
	}
	var binMtime time.Time
	if exePath := strings.TrimSpace(info.ExePath); exePath != "" {
		resolved := exePath
		if eval, err := filepath.EvalSymlinks(exePath); err == nil {
			resolved = eval
		}
		if st, err := os.Stat(resolved); err == nil {
			binMtime = st.ModTime().UTC()
		}
	}
	if binMtime.IsZero() && info.BuildTime != "" {
		if parsed, err := time.Parse(time.RFC3339, info.BuildTime); err == nil {
			binMtime = parsed.UTC()
		}
	}

	headSHA, headTime := gitBranchHeadTimestamp(ctx, repoPath, branch)
	cleanCommit := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(info.Commit)), "-dirty")
	if isHexCommitPrefix(cleanCommit) && headSHA != "" {
		if !strings.HasPrefix(strings.ToLower(headSHA), cleanCommit) {
			return true, fmt.Sprintf("бинарник vrn-desk собран из коммита %s, а ветка %s на %s", strings.TrimSpace(info.Commit), branch, shortCommitSHA(headSHA))
		}
	}

	if !binMtime.IsZero() {
		newestFile, newestMtime := findNewestDeskSourceFile(repoPath, binMtime)
		if !newestMtime.IsZero() && newestMtime.After(binMtime) {
			return true, fmt.Sprintf("бинарник vrn-desk старше исходного файла %s", newestFile)
		}
		if !headTime.IsZero() && headTime.After(binMtime) {
			return true, fmt.Sprintf("бинарник vrn-desk старше коммита %s (%s)", branch, shortCommitSHA(headSHA))
		}
	}
	return false, ""
}

func gitBranchHeadTimestamp(ctx context.Context, repoPath, branch string) (string, time.Time) {
	if ctx == nil {
		ctx = context.Background()
	}
	gitCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	ref := "HEAD"
	if b := strings.TrimSpace(branch); b != "" {
		ref = "refs/heads/" + b
	}
	cmd := exec.CommandContext(gitCtx, "git",
		"-c", "core.hooksPath=/dev/null",
		"-c", "core.fsmonitor=false",
		"log", "-1", "--format=%H%x00%ct", ref,
	)
	cmd.Dir = repoPath
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"LC_ALL=C",
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_TERMINAL_PROMPT=0",
		"GIT_OPTIONAL_LOCKS=0",
	}
	out, err := cmd.Output()
	if err != nil {
		return "", time.Time{}
	}
	sha, tsStr, ok := strings.Cut(strings.TrimSpace(string(out)), "\x00")
	if !ok || sha == "" {
		return "", time.Time{}
	}
	sec, err := strconv.ParseInt(strings.TrimSpace(tsStr), 10, 64)
	if err != nil {
		return sha, time.Time{}
	}
	return sha, time.Unix(sec, 0).UTC()
}

func findNewestDeskSourceFile(repoRoot string, binMtime time.Time) (string, time.Time) {
	return findNewestDeskSourceFileWithHook(repoRoot, binMtime, nil)
}

func findNewestDeskSourceFileWithHook(repoRoot string, binMtime time.Time, onStat func(path string)) (string, time.Time) {
	sourceRoots := []string{"cmd/vrn-desk", "cmd/vrn", "cmd/vrn-agent", "internal", "skills", "web/src"}
	var newestFile string
	var newestMtime time.Time
	hasThreshold := !binMtime.IsZero()
	for _, sub := range sourceRoots {
		file, mt, hitThreshold := walkDeskSourceRoot(repoRoot, sub, binMtime, hasThreshold, onStat)
		if hitThreshold {
			return file, mt
		}
		if mt.After(newestMtime) {
			newestMtime = mt
			newestFile = file
		}
	}
	return newestFile, newestMtime
}

func walkDeskSourceRoot(
	repoRoot, sub string,
	binMtime time.Time,
	hasThreshold bool,
	onStat func(path string),
) (string, time.Time, bool) {
	subPath := filepath.Join(repoRoot, filepath.FromSlash(sub))
	info, statErr := os.Stat(subPath)
	if statErr != nil || !info.IsDir() {
		return "", time.Time{}, false
	}
	var newestFile string
	var newestMtime time.Time
	hitThreshold := false
	_ = filepath.WalkDir(subPath, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if d.IsDir() {
			if strings.HasPrefix(d.Name(), ".") || d.Name() == "node_modules" {
				return filepath.SkipDir
			}
			return nil
		}
		if !isDeskFreshnessSourceFile(sub, d.Name()) {
			return nil
		}
		if onStat != nil {
			onStat(p)
		}
		fi, err := d.Info()
		if err != nil {
			return nil
		}
		mt := fi.ModTime().UTC()
		if hasThreshold && mt.After(binMtime) {
			newestMtime = mt
			newestFile = relDeskSourcePath(repoRoot, p)
			hitThreshold = true
			return fs.SkipAll
		}
		if mt.After(newestMtime) {
			newestMtime = mt
			newestFile = relDeskSourcePath(repoRoot, p)
		}
		return nil
	})
	return newestFile, newestMtime, hitThreshold
}

func relDeskSourcePath(repoRoot, p string) string {
	if rel, err := filepath.Rel(repoRoot, p); err == nil {
		return filepath.ToSlash(rel)
	}
	return p
}

func isDeskFreshnessSourceFile(sub, name string) bool {
	switch sub {
	case "skills":
		return strings.HasSuffix(name, ".md") || name == "openai.yaml"
	case "web/src":
		switch strings.ToLower(filepath.Ext(name)) {
		case ".ts", ".tsx", ".js", ".jsx", ".mjs", ".cjs", ".css", ".html", ".json", ".svg":
			return true
		default:
			return false
		}
	default:
		return strings.HasSuffix(name, ".go")
	}
}

func isHexCommitPrefix(s string) bool {
	if len(s) < 7 || len(s) > 40 {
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

func shortCommitSHA(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

// filterStateForAgent projects the Desk state snapshot strictly for non-operator (agent) callers:
// 1. All private letters (private=true or provenance.confidentiality=private) are removed server-side.
// 2. Public untrusted letters (provenance.integrity=untrusted or imported=true) have their raw body masked.
func FilterStateForAgent(raw json.RawMessage) (json.RawMessage, error) {
	if len(raw) == 0 {
		return raw, nil
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	rawLetters, ok := doc["letters"]
	if !ok || len(rawLetters) == 0 || string(rawLetters) == "null" {
		return raw, nil
	}
	var letters []map[string]any
	if err := json.Unmarshal(rawLetters, &letters); err != nil {
		return nil, err
	}
	filtered := make([]map[string]any, 0, len(letters))
	for _, l := range letters {
		if isPrivateLetterMap(l) {
			continue
		}
		if isUntrustedLetterMap(l) {
			l["body"] = ""
			l["body_redacted"] = true
			if prov, ok := l["provenance"].(map[string]any); ok {
				delete(prov, "sanitized_blob_sha256")
				delete(prov, "original_sha256")
			}
		}
		filtered = append(filtered, l)
	}
	encodedLetters, err := json.Marshal(filtered)
	if err != nil {
		return nil, err
	}
	doc["letters"] = encodedLetters
	out, err := json.Marshal(doc)
	if err != nil {
		return nil, err
	}
	return out, nil
}

func isPrivateLetterMap(l map[string]any) bool {
	if priv, ok := l["private"].(bool); ok && priv {
		return true
	}
	if prov, ok := l["provenance"].(map[string]any); ok {
		if conf, ok := prov["confidentiality"].(string); ok && conf == "private" {
			return true
		}
	}
	return false
}

func isUntrustedLetterMap(l map[string]any) bool {
	if imp, ok := l["imported"].(bool); ok && imp {
		return true
	}
	if prov, ok := l["provenance"].(map[string]any); ok {
		if integ, ok := prov["integrity"].(string); ok && integ == "untrusted" {
			return true
		}
	}
	return false
}
