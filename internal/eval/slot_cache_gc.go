package eval

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	minDefaultPoolSlotCount           = 3
	webModulesCacheDirName            = "web-modules-cache"
	slotWebModulesStampFile           = "vrn-web-modules-lock"
	defaultWebModulesCacheMaxAge      = 7 * 24 * time.Hour
	defaultWebModulesCacheMaxEntries  = 8
	defaultWebModulesCacheStageMaxAge = 30 * time.Minute
	defaultWebModulesCacheGCPeriod    = 30 * time.Minute
)

var webModulesCacheLastGC sync.Map

func defaultPoolSlotCountForCPU(numCPU int) int {
	if numCPU >= 12 {
		return defaultEvalSlotCount
	}
	return max(minDefaultPoolSlotCount, defaultEvalSlotCountForCPU(numCPU))
}

// resolvePoolSlotCount returns the slot count for slotPool: explicit
// VRN_EVAL_SLOTS overrides are honored via resolveEvalSlotCount, while the
// default pool size is expanded to 3–4 slots depending on CPU count.
func resolvePoolSlotCount(numCPU int, lookupEnv func(string) (string, bool)) int {
	if lookupEnv != nil {
		if raw, ok := lookupEnv(evalSlotsEnvKey); ok {
			if n, err := strconv.Atoi(strings.TrimSpace(raw)); err == nil && n > 0 {
				return resolveEvalSlotCount(numCPU, lookupEnv)
			}
		}
	}
	return defaultPoolSlotCountForCPU(numCPU)
}

func cleanSlotWorktree(ctx context.Context, slotDir string, preserveWebModules bool) error {
	if preserveWebModules && shouldPreserveSlotWebModules(slotDir) {
		if out, err := gitCombined(ctx, slotDir, "clean", "-ffdx", "-e", "web/node_modules"); err != nil {
			return fmt.Errorf("eval: clean slot: %w (%s)", err, strings.TrimSpace(string(out)))
		}
		return nil
	}
	clearSlotWebModulesStamp(slotDir)
	if out, err := gitCombined(ctx, slotDir, "clean", "-ffdx"); err != nil {
		return fmt.Errorf("eval: clean slot: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func shouldPreserveSlotWebModules(slotDir string) bool {
	stamp, ok := readSlotWebModulesStamp(slotDir)
	if !ok || !stamp.present {
		return false
	}
	webDir := filepath.Join(slotDir, "web")
	if err := verifyNotSymlinkIfExists(webDir, true); err != nil {
		return false
	}
	modulesDir := filepath.Join(webDir, "node_modules")
	info, err := os.Lstat(modulesDir)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return false
	}
	ignoreInfo, err := os.Lstat(filepath.Join(modulesDir, ".gitignore"))
	if err != nil || !ignoreInfo.Mode().IsRegular() {
		return false
	}
	curHash, err := hashWebLock(webDir)
	if err != nil || !curHash.present {
		return false
	}
	return curHash == stamp
}

func slotWebModulesStampPath(slotDir string) string {
	return filepath.Join(slotDir, ".git", slotWebModulesStampFile)
}

func readSlotWebModulesStamp(slotDir string) (webLockHash, bool) {
	path := slotWebModulesStampPath(slotDir)
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return webLockHash{}, false
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return webLockHash{}, false
	}
	hexStr := strings.TrimSpace(string(raw))
	if !isHexSHA256(hexStr) {
		return webLockHash{}, false
	}
	decoded, err := hex.DecodeString(hexStr)
	if err != nil || len(decoded) != len(webLockHash{}.digest) {
		return webLockHash{}, false
	}
	var res webLockHash
	copy(res.digest[:], decoded)
	res.present = true
	return res, true
}

func writeSlotWebModulesStamp(slotDir string, lockHash webLockHash) error {
	if !lockHash.present {
		clearSlotWebModulesStamp(slotDir)
		return nil
	}
	path := slotWebModulesStampPath(slotDir)
	if err := verifyNotSymlinkIfExists(path, false); err != nil {
		return err
	}
	content := fmt.Sprintf("%x\n", lockHash.digest)
	return os.WriteFile(path, []byte(content), 0o600)
}

func clearSlotWebModulesStamp(slotDir string) {
	_ = os.Remove(slotWebModulesStampPath(slotDir))
}

func touchWebModulesCacheEntry(entryDir string, now time.Time) {
	if strings.TrimSpace(entryDir) == "" {
		return
	}
	if now.IsZero() {
		now = time.Now()
	}
	_ = os.Chtimes(entryDir, now, now)
}

func maybeGCWebModulesCache(slotsRoot string, now time.Time) {
	cleanRoot := filepath.Clean(strings.TrimSpace(slotsRoot))
	if cleanRoot == "" || cleanRoot == "." {
		return
	}
	if now.IsZero() {
		now = time.Now()
	}
	nowUnix := now.Unix()
	if prev, ok := webModulesCacheLastGC.Load(cleanRoot); ok {
		if lastUnix, valid := prev.(int64); valid && nowUnix-lastUnix < int64(defaultWebModulesCacheGCPeriod/time.Second) {
			return
		}
	}
	webModulesCacheLastGC.Store(cleanRoot, nowUnix)
	cacheRoot := filepath.Join(cleanRoot, webModulesCacheDirName)
	_ = pruneWebModulesCache(
		cacheRoot,
		now,
		defaultWebModulesCacheMaxAge,
		defaultWebModulesCacheMaxEntries,
		defaultWebModulesCacheStageMaxAge,
		"",
	)
}

type cachedWebModulesItem struct {
	name    string
	path    string
	modTime time.Time
}

// pruneWebModulesCache removes expired or excess hashed entries and stale
// stage-* directories from web-modules-cache, preserving symlinks fail-closed
// and keeping keepKey (if specified).
func pruneWebModulesCache(
	cacheRoot string,
	now time.Time,
	maxAge time.Duration,
	maxEntries int,
	stageMaxAge time.Duration,
	keepKey string,
) int {
	if strings.TrimSpace(cacheRoot) == "" {
		return 0
	}
	if err := verifyNotSymlinkIfExists(cacheRoot, true); err != nil {
		return 0
	}
	entries, err := os.ReadDir(cacheRoot)
	if err != nil {
		return 0
	}
	if now.IsZero() {
		now = time.Now()
	}
	if maxAge <= 0 {
		maxAge = defaultWebModulesCacheMaxAge
	}
	if stageMaxAge <= 0 {
		stageMaxAge = defaultWebModulesCacheStageMaxAge
	}

	pruned := 0
	var retained []cachedWebModulesItem
	for _, entry := range entries {
		name := entry.Name()
		fullPath := filepath.Join(cacheRoot, name)
		info, lstatErr := os.Lstat(fullPath)
		if lstatErr != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			continue
		}
		if strings.HasPrefix(name, "stage-") {
			if now.Sub(info.ModTime()) > stageMaxAge {
				if os.RemoveAll(fullPath) == nil {
					pruned++
				}
			}
			continue
		}
		if !isHexSHA256(name) {
			continue
		}
		if keepKey != "" && name == keepKey {
			retained = append(retained, cachedWebModulesItem{name: name, path: fullPath, modTime: info.ModTime()})
			continue
		}
		if now.Sub(info.ModTime()) > maxAge {
			if os.RemoveAll(fullPath) == nil {
				pruned++
			}
			continue
		}
		retained = append(retained, cachedWebModulesItem{name: name, path: fullPath, modTime: info.ModTime()})
	}

	if maxEntries <= 0 || len(retained) <= maxEntries {
		return pruned
	}
	sort.Slice(retained, func(i, j int) bool {
		if !retained[i].modTime.Equal(retained[j].modTime) {
			return retained[i].modTime.After(retained[j].modTime)
		}
		return retained[i].name < retained[j].name
	})
	kept := 0
	if keepKey != "" {
		for _, item := range retained {
			if item.name == keepKey {
				kept = 1
				break
			}
		}
	}
	for _, item := range retained {
		if keepKey != "" && item.name == keepKey {
			continue
		}
		if kept < maxEntries {
			kept++
			continue
		}
		if os.RemoveAll(item.path) == nil {
			pruned++
		}
	}
	return pruned
}

func isHexSHA256(s string) bool {
	if len(s) != 64 {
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

func removeSlotWebModules(slotDir, modulesDir string) error {
	clearSlotWebModulesStamp(slotDir)
	if _, err := os.Lstat(modulesDir); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return os.RemoveAll(modulesDir)
}
