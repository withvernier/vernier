package coordinator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	hostWorkerGoEnvTimeout = 5 * time.Second
	workerGoTmpDirPrefix   = "vrn-worker-gotmp-"
	workerGoMaxProcsEnvKey = "VRN_WORKER_GOMAXPROCS"
)

var (
	hostWorkerGoCacheOnce   sync.Once
	hostWorkerGoCacheDir    string
	hostWorkerGoModCacheDir string
)

type preparedProcessEnv struct {
	args             []string
	env              []string
	cleanupContainer func()
	cleanupEnv       func()
}

func runCleanup(fn func()) {
	if fn != nil {
		fn()
	}
}

func combineCleanups(fns ...func()) func() {
	active := make([]func(), 0, len(fns))
	for _, fn := range fns {
		if fn != nil {
			active = append(active, fn)
		}
	}
	if len(active) == 0 {
		return nil
	}
	if len(active) == 1 {
		return active[0]
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			for _, fn := range active {
				fn()
			}
		})
	}
}

func prepareProcessEnv(opts StartProcessOptions, args []string) (preparedProcessEnv, error) {
	if opts.Isolation != nil {
		if !filepath.IsAbs(opts.Binary) || filepath.Base(opts.Binary) != "docker" {
			return preparedProcessEnv{}, errors.New("isolation: Docker CLI required")
		}
		releaseSem, err := acquireHostCLISlotForProcess(opts)
		if err != nil {
			return preparedProcessEnv{}, err
		}
		isoArgs, cleanupContainer, err := isolatedCommand(opts, args)
		if err != nil {
			runCleanup(releaseSem)
			return preparedProcessEnv{}, err
		}
		return preparedProcessEnv{
			args:             isoArgs,
			env:              dockerClientEnv(),
			cleanupContainer: cleanupContainer,
			cleanupEnv:       releaseSem,
		}, nil
	}

	releaseSem, err := acquireHostCLISlotForProcess(opts)
	if err != nil {
		return preparedProcessEnv{}, err
	}
	env := BuildAgentEnv(opts.Profile, opts.ExtraEnv, opts.LookupEnv)
	env, cleanupEnv, err := prepareWorkerGoEnv(env)
	if err != nil {
		runCleanup(releaseSem)
		return preparedProcessEnv{}, err
	}
	return preparedProcessEnv{
		args:       args,
		env:        env,
		cleanupEnv: combineCleanups(cleanupEnv, releaseSem),
	}, nil
}

// prepareWorkerGoEnv enriches a local (non-Docker) worker environment with shared
// host GOCACHE/GOMODCACHE, -trimpath in GOFLAGS (without duplication), a bounded
// GOMAXPROCS default, and a dedicated per-run GOTMPDIR removed by the returned cleanup.
func prepareWorkerGoEnv(env []string) ([]string, func(), error) {
	return prepareWorkerGoEnvWithOptions(env, hostWorkerGoCacheEnv, "", runtime.NumCPU(), os.LookupEnv)
}

func prepareWorkerGoEnvWith(
	env []string,
	resolveCache func() (goCache, goModCache string),
	tmpBaseDir string,
) ([]string, func(), error) {
	return prepareWorkerGoEnvWithOptions(env, resolveCache, tmpBaseDir, runtime.NumCPU(), os.LookupEnv)
}

func prepareWorkerGoEnvWithOptions(
	env []string,
	resolveCache func() (goCache, goModCache string),
	tmpBaseDir string,
	numCPU int,
	lookupEnv func(string) (string, bool),
) ([]string, func(), error) {
	out := ensureWorkerGoCacheEnvWith(env, resolveCache)
	out = ensureWorkerGoFlagsTrimpath(out)
	out = ensureWorkerGoMaxProcsWith(out, numCPU, lookupEnv)
	return ensureWorkerGoTmpDir(out, tmpBaseDir)
}

func defaultWorkerGoMaxProcs(numCPU int) int {
	return max(2, numCPU/2)
}

func resolveWorkerGoMaxProcs(numCPU int, lookupEnv func(string) (string, bool)) int {
	if lookupEnv == nil {
		lookupEnv = os.LookupEnv
	}
	if raw, ok := lookupEnv(workerGoMaxProcsEnvKey); ok {
		if n, err := strconv.Atoi(strings.TrimSpace(raw)); err == nil && n > 0 {
			return n
		}
	}
	return defaultWorkerGoMaxProcs(numCPU)
}

func ensureWorkerGoMaxProcsWith(env []string, numCPU int, lookupEnv func(string) (string, bool)) []string {
	idx, val, found := lastEnvEntry(env, "GOMAXPROCS")
	if found && val != "" {
		return env
	}
	entry := "GOMAXPROCS=" + strconv.Itoa(resolveWorkerGoMaxProcs(numCPU, lookupEnv))
	out := slices.Clone(env)
	if found {
		out[idx] = entry
	} else {
		out = append(out, entry)
	}
	return out
}

func ensureWorkerGoFlagsTrimpath(env []string) []string {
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

func ensureWorkerGoCacheEnvWith(env []string, resolve func() (goCache, goModCache string)) []string {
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

func ensureWorkerGoTmpDir(env []string, baseDir string) ([]string, func(), error) {
	idx, val, found := lastEnvEntry(env, "GOTMPDIR")
	if found && val != "" {
		return env, nil, nil
	}
	dir, err := os.MkdirTemp(baseDir, workerGoTmpDirPrefix)
	if err != nil {
		return nil, nil, fmt.Errorf("create worker GOTMPDIR: %w", err)
	}
	out := slices.Clone(env)
	if found {
		out[idx] = "GOTMPDIR=" + dir
	} else {
		out = append(out, "GOTMPDIR="+dir)
	}
	var once sync.Once
	cleanup := func() {
		once.Do(func() {
			_ = os.RemoveAll(dir)
		})
	}
	return out, cleanup, nil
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

func hostWorkerGoCacheEnv() (goCache, goModCache string) {
	hostWorkerGoCacheOnce.Do(func() {
		hostWorkerGoCacheDir, hostWorkerGoModCacheDir = resolveHostWorkerGoCacheDirs(context.Background())
	})
	return hostWorkerGoCacheDir, hostWorkerGoModCacheDir
}

func resolveHostWorkerGoCacheDirs(ctx context.Context) (goCache, goModCache string) {
	runCtx, cancel := context.WithTimeout(ctx, hostWorkerGoEnvTimeout)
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
