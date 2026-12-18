package desk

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
	binaryFreshnessCacheTTL = 5 * time.Second
	binaryFreshnessCacheCap = 8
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

var binaryFreshnessCache struct {
	mu      sync.Mutex
	entries map[binaryFreshnessCacheKey]binaryFreshnessCacheEntry
}

func resetBinaryFreshnessCache() {
	binaryFreshnessCache.mu.Lock()
	binaryFreshnessCache.entries = nil
	binaryFreshnessCache.mu.Unlock()
}

func (a *App) binaryFreshness(ctx context.Context) (bool, string) {
	if a == nil || a.project == "" {
		return false, ""
	}
	repo, ok := a.repos[a.project]
	if !ok || repo.Path == "" || repo.Key == "demo" {
		return false, ""
	}
	return detectBinaryFreshnessCached(ctx, repo.Path, repo.Branch, GetBuildInfo())
}

func detectBinaryFreshnessCached(ctx context.Context, repoPath, branch string, info BuildInfo) (bool, string) {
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
	now := time.Now()
	binaryFreshnessCache.mu.Lock()
	if entry, ok := binaryFreshnessCache.entries[key]; ok && now.Before(entry.until) {
		binaryFreshnessCache.mu.Unlock()
		return entry.stale, entry.reason
	}
	binaryFreshnessCache.mu.Unlock()

	info.ExePath = exePath
	stale, reason := detectBinaryFreshness(ctx, repoPath, branch, info)

	binaryFreshnessCache.mu.Lock()
	if binaryFreshnessCache.entries == nil {
		binaryFreshnessCache.entries = make(map[binaryFreshnessCacheKey]binaryFreshnessCacheEntry)
	}
	for k, v := range binaryFreshnessCache.entries {
		if !now.Before(v.until) {
			delete(binaryFreshnessCache.entries, k)
		}
	}
	if len(binaryFreshnessCache.entries) >= binaryFreshnessCacheCap {
		var oldestKey binaryFreshnessCacheKey
		var oldestUntil time.Time
		for k, v := range binaryFreshnessCache.entries {
			if oldestUntil.IsZero() || v.until.Before(oldestUntil) {
				oldestKey, oldestUntil = k, v.until
			}
		}
		delete(binaryFreshnessCache.entries, oldestKey)
	}
	binaryFreshnessCache.entries[key] = binaryFreshnessCacheEntry{
		stale:  stale,
		reason: reason,
		until:  now.Add(binaryFreshnessCacheTTL),
	}
	binaryFreshnessCache.mu.Unlock()
	return stale, reason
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

	newestFile, newestMtime := findNewestDeskSourceFile(repoPath)
	if !binMtime.IsZero() && !newestMtime.IsZero() && newestMtime.After(binMtime) {
		return true, fmt.Sprintf("бинарник vrn-desk старше исходного файла %s", newestFile)
	}
	if !binMtime.IsZero() && !headTime.IsZero() && headTime.After(binMtime) {
		return true, fmt.Sprintf("бинарник vrn-desk старше коммита %s (%s)", branch, shortCommitSHA(headSHA))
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

func findNewestDeskSourceFile(repoRoot string) (string, time.Time) {
	sourceRoots := []string{"cmd/vrn-desk", "cmd/vrn", "cmd/vrn-agent", "internal", "skills", "web/src"}
	var newestFile string
	var newestMtime time.Time
	for _, sub := range sourceRoots {
		subPath := filepath.Join(repoRoot, filepath.FromSlash(sub))
		info, statErr := os.Stat(subPath)
		if statErr != nil || !info.IsDir() {
			continue
		}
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
			fi, err := d.Info()
			if err != nil {
				return nil
			}
			mt := fi.ModTime().UTC()
			if mt.After(newestMtime) {
				newestMtime = mt
				if rel, rerr := filepath.Rel(repoRoot, p); rerr == nil {
					newestFile = filepath.ToSlash(rel)
				} else {
					newestFile = p
				}
			}
			return nil
		})
	}
	return newestFile, newestMtime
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

func injectBinaryStale(raw []byte, stale bool, reason string) ([]byte, error) {
	if len(raw) == 0 {
		return raw, nil
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	if stale {
		doc["binary_stale"] = json.RawMessage("true")
	} else {
		doc["binary_stale"] = json.RawMessage("false")
	}
	if strings.TrimSpace(reason) != "" {
		encodedReason, err := json.Marshal(reason)
		if err != nil {
			return nil, err
		}
		doc["binary_stale_reason"] = encodedReason
	} else {
		delete(doc, "binary_stale_reason")
	}
	return json.Marshal(doc)
}

// filterStateForAgent projects the Desk state snapshot strictly for non-operator (agent) callers:
// 1. All private letters (private=true or provenance.confidentiality=private) are removed server-side.
// 2. Public untrusted letters (provenance.integrity=untrusted or imported=true) have their raw body masked.
func filterStateForAgent(raw json.RawMessage) (json.RawMessage, error) {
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
