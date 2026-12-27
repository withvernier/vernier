package eval

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	hostGoEnvTimeout      = 5 * time.Second
	evalGoTmpDirPrefix    = "vrn-eval-gotmp-"
	evalCtxTmpDirPrefix   = "ctx-eval-"
	staleGoTmpMaxAge      = 2 * time.Hour
	staleGoTmpPrunePeriod = 30 * time.Minute
	evalGoMaxProcsEnvKey  = "VRN_EVAL_GOMAXPROCS"
	evalSlotsEnvKey       = "VRN_EVAL_SLOTS"
	minEvalSlotCount      = 1
	maxEvalSlotCount      = 8
)

var (
	hostGoCacheOnce    sync.Once
	hostGoCacheDir     string
	hostGoModCacheDir  string
	lastGoTmpPruneUnix atomic.Int64
)

// ensureEvalGoCacheEnv populates unset or empty GOCACHE and GOMODCACHE entries
// from the host Go environment, ensures GOFLAGS includes -trimpath so detached
// worktree evaluations reuse compiled build and module caches instead of
// cold-recompiling, and bounds GOMAXPROCS unless explicitly configured.
func ensureEvalGoCacheEnv(env []string) []string {
	return ensureEvalGoCacheEnvWithMaxProcs(env, 0)
}

func ensureEvalGoCacheEnvWithMaxProcs(env []string, defaultGoMaxProcs int) []string {
	out := ensureEvalGoCacheEnvWith(env, hostEvalGoCacheEnv)
	out = ensureEvalGoFlagsTrimpath(out)
	return ensureEvalGoMaxProcsWithDefault(out, runtime.NumCPU(), defaultGoMaxProcs, os.LookupEnv)
}

func defaultEvalGoMaxProcs(numCPU int) int {
	return max(2, numCPU/2)
}

func resolveEvalGoMaxProcs(numCPU int, lookupEnv func(string) (string, bool)) int {
	return resolveEvalGoMaxProcsWithDefault(numCPU, 0, lookupEnv)
}

func resolveEvalGoMaxProcsWithDefault(numCPU, defaultMaxProcs int, lookupEnv func(string) (string, bool)) int {
	if lookupEnv == nil {
		lookupEnv = os.LookupEnv
	}
	if raw, ok := lookupEnv(evalGoMaxProcsEnvKey); ok {
		if n, err := strconv.Atoi(strings.TrimSpace(raw)); err == nil && n > 0 {
			return n
		}
	}
	if defaultMaxProcs > 0 {
		return defaultMaxProcs
	}
	return defaultEvalGoMaxProcs(numCPU)
}

func ensureEvalGoMaxProcsWith(env []string, numCPU int, lookupEnv func(string) (string, bool)) []string {
	return ensureEvalGoMaxProcsWithDefault(env, numCPU, 0, lookupEnv)
}

func ensureEvalGoMaxProcsWithDefault(env []string, numCPU, defaultMaxProcs int, lookupEnv func(string) (string, bool)) []string {
	idx, val, found := lastEnvEntry(env, "GOMAXPROCS")
	if found && val != "" {
		return env
	}
	entry := "GOMAXPROCS=" + strconv.Itoa(resolveEvalGoMaxProcsWithDefault(numCPU, defaultMaxProcs, lookupEnv))
	out := slices.Clone(env)
	if found {
		out[idx] = entry
	} else {
		out = append(out, entry)
	}
	return out
}

func defaultEvalSlotCountForCPU(numCPU int) int {
	switch {
	case numCPU >= 16:
		return 4
	case numCPU >= 9:
		return 3
	default:
		return 2
	}
}

func resolveEvalSlotCount(numCPU int, lookupEnv func(string) (string, bool)) int {
	if lookupEnv == nil {
		lookupEnv = os.LookupEnv
	}
	if raw, ok := lookupEnv(evalSlotsEnvKey); ok {
		if n, err := strconv.Atoi(strings.TrimSpace(raw)); err == nil && n > 0 {
			return min(max(n, minEvalSlotCount), maxEvalSlotCount)
		}
	}
	return defaultEvalSlotCountForCPU(numCPU)
}

// prepareEvalCommandEnv builds a sanitized evaluation environment with shared
// host GOCACHE/GOMODCACHE, -trimpath in GOFLAGS, and an isolated per-run
// GOTMPDIR outside the worktree. Callers must defer the returned cleanup func
// so GOTMPDIR is removed on normal completion, cancellation, or timeout.
func prepareEvalCommandEnv(base []string) ([]string, func(), error) {
	return prepareEvalCommandEnvWith(base, 0)
}

func prepareEvalCommandEnvWith(base []string, defaultGoMaxProcs int) ([]string, func(), error) {
	goTmpDir, cleanup, err := createEvalGoTmpDir()
	if err != nil {
		return nil, func() {}, err
	}
	env := setEnvEntry(cleanCommandEnvWith(base, defaultGoMaxProcs), "GOTMPDIR", goTmpDir)
	return env, cleanup, nil
}

func createEvalGoTmpDir() (string, func(), error) {
	root := evalTempRoot()
	if err := os.MkdirAll(root, 0o700); err != nil {
		return "", func() {}, fmt.Errorf("eval: prepare GOTMPDIR root: %w", err)
	}
	maybePruneStaleGoTmp(root, time.Now())
	dir, err := os.MkdirTemp(root, evalGoTmpDirPrefix+"*")
	if err != nil {
		return "", func() {}, fmt.Errorf("eval: create GOTMPDIR: %w", err)
	}
	if resolved, evalErr := filepath.EvalSymlinks(dir); evalErr == nil {
		dir = resolved
	}
	return dir, func() { _ = os.RemoveAll(dir) }, nil
}

// PruneStaleGoTmp removes vrn-eval-gotmp-* and ctx-eval-* directories under
// tmpRoot whose modification time is older than maxAge relative to now.
func PruneStaleGoTmp(tmpRoot string, maxAge time.Duration, now time.Time) int {
	if tmpRoot == "" {
		return 0
	}
	if maxAge <= 0 {
		maxAge = staleGoTmpMaxAge
	}
	if now.IsZero() {
		now = time.Now()
	}
	entries, err := os.ReadDir(tmpRoot)
	if err != nil {
		return 0
	}
	pruned := 0
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasPrefix(name, evalGoTmpDirPrefix) && !strings.HasPrefix(name, evalCtxTmpDirPrefix) {
			continue
		}
		if entry.Type()&os.ModeSymlink != 0 || !entry.IsDir() {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		if now.Sub(info.ModTime()) <= maxAge {
			continue
		}
		if os.RemoveAll(filepath.Join(tmpRoot, name)) == nil {
			pruned++
		}
	}
	return pruned
}

func maybePruneStaleGoTmp(root string, now time.Time) {
	nowUnix := now.Unix()
	last := lastGoTmpPruneUnix.Load()
	if last > 0 && nowUnix-last < int64(staleGoTmpPrunePeriod/time.Second) {
		return
	}
	if !lastGoTmpPruneUnix.CompareAndSwap(last, nowUnix) {
		return
	}
	osTmp := filepath.Clean(os.TempDir())
	PruneStaleGoTmp(osTmp, staleGoTmpMaxAge, now)
	if root != "" && filepath.Clean(root) != osTmp {
		if resolvedOsTmp, err := filepath.EvalSymlinks(osTmp); err != nil || filepath.Clean(root) != resolvedOsTmp {
			PruneStaleGoTmp(root, staleGoTmpMaxAge, now)
		}
	}
}

func setEnvEntry(env []string, key, value string) []string {
	prefix := key + "="
	out := make([]string, 0, len(env)+1)
	for _, entry := range env {
		if strings.HasPrefix(entry, prefix) {
			continue
		}
		out = append(out, entry)
	}
	return append(out, prefix+value)
}

func ensureEvalGoFlagsTrimpath(env []string) []string {
	idx, val, found := lastEnvEntry(env, "GOFLAGS")
	if found && hasTrimpathFlag(val) {
		return env
	}
	out := slices.Clone(env)
	nextVal := "-trimpath"
	if val != "" {
		nextVal = val + " -trimpath"
	}
	if found {
		out[idx] = "GOFLAGS=" + nextVal
	} else {
		out = append(out, "GOFLAGS="+nextVal)
	}
	return out
}

func hasTrimpathFlag(goflags string) bool {
	for field := range strings.FieldsSeq(goflags) {
		trimmed := strings.Trim(field, `"'`)
		if trimmed == "-trimpath" || trimmed == "--trimpath" ||
			strings.HasPrefix(trimmed, "-trimpath=") || strings.HasPrefix(trimmed, "--trimpath=") {
			return true
		}
	}
	return false
}

func ensureEvalGoCacheEnvWith(env []string, resolve func() (goCache, goModCache string)) []string {
	gcIdx, gcVal, gcFound := lastEnvEntry(env, "GOCACHE")
	gmIdx, gmVal, gmFound := lastEnvEntry(env, "GOMODCACHE")
	needGC := !gcFound || gcVal == ""
	needGM := !gmFound || gmVal == ""
	if (!needGC && !needGM) || resolve == nil {
		return env
	}

	goCache, goModCache := resolve()
	goCache = strings.TrimSpace(goCache)
	goModCache = strings.TrimSpace(goModCache)
	if (!needGC || goCache == "") && (!needGM || goModCache == "") {
		return env
	}

	out := slices.Clone(env)
	if needGC && goCache != "" {
		if gcFound {
			out[gcIdx] = "GOCACHE=" + goCache
		} else {
			out = append(out, "GOCACHE="+goCache)
		}
	}
	if needGM && goModCache != "" {
		if gmFound {
			out[gmIdx] = "GOMODCACHE=" + goModCache
		} else {
			out = append(out, "GOMODCACHE="+goModCache)
		}
	}
	return out
}

func lastEnvEntry(env []string, key string) (idx int, val string, found bool) {
	prefix := key + "="
	idx = -1
	for i, entry := range env {
		if strings.HasPrefix(entry, prefix) {
			idx = i
			val = strings.TrimSpace(entry[len(prefix):])
			found = true
		}
	}
	return idx, val, found
}

func hostEvalGoCacheEnv() (goCache, goModCache string) {
	hostGoCacheOnce.Do(func() {
		hostGoCacheDir, hostGoModCacheDir = resolveHostGoCacheDirs(context.Background())
	})
	return hostGoCacheDir, hostGoModCacheDir
}

func resolveHostGoCacheDirs(ctx context.Context) (goCache, goModCache string) {
	runCtx, cancel := context.WithTimeout(ctx, hostGoEnvTimeout)
	defer cancel()

	raw, err := exec.CommandContext(runCtx, "go", "env", "-json", "GOCACHE", "GOMODCACHE").Output()
	if err != nil {
		return "", ""
	}
	var parsed struct {
		GoCache    string `json:"GOCACHE"`
		GoModCache string `json:"GOMODCACHE"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return "", ""
	}
	goCache = strings.TrimSpace(parsed.GoCache)
	if strings.EqualFold(goCache, "off") {
		goCache = ""
	}
	goModCache = strings.TrimSpace(parsed.GoModCache)
	return goCache, goModCache
}
