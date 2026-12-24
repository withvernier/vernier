package coordinator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	hostWorkerGoEnvTimeout = 5 * time.Second
	workerGoTmpDirPrefix   = "vrn-worker-gotmp-"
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

func prepareProcessEnv(opts StartProcessOptions, args []string) (preparedProcessEnv, error) {
	if opts.Isolation != nil {
		if !filepath.IsAbs(opts.Binary) || filepath.Base(opts.Binary) != "docker" {
			return preparedProcessEnv{}, errors.New("isolation: Docker CLI required")
		}
		isoArgs, cleanupContainer, err := isolatedCommand(opts, args)
		if err != nil {
			return preparedProcessEnv{}, err
		}
		return preparedProcessEnv{
			args:             isoArgs,
			env:              dockerClientEnv(),
			cleanupContainer: cleanupContainer,
		}, nil
	}

	env := BuildAgentEnv(opts.Profile, opts.ExtraEnv, opts.LookupEnv)
	env, cleanupEnv, err := prepareWorkerGoEnv(env)
	if err != nil {
		return preparedProcessEnv{}, err
	}
	return preparedProcessEnv{
		args:       args,
		env:        env,
		cleanupEnv: cleanupEnv,
	}, nil
}

// prepareWorkerGoEnv enriches a local (non-Docker) worker environment with shared
// host GOCACHE/GOMODCACHE, -trimpath in GOFLAGS (without duplication), and a
// dedicated per-run GOTMPDIR removed by the returned cleanup function.
func prepareWorkerGoEnv(env []string) ([]string, func(), error) {
	return prepareWorkerGoEnvWith(env, hostWorkerGoCacheEnv, "")
}

func prepareWorkerGoEnvWith(
	env []string,
	resolveCache func() (goCache, goModCache string),
	tmpBaseDir string,
) ([]string, func(), error) {
	out := ensureWorkerGoCacheEnvWith(env, resolveCache)
	out = ensureWorkerGoFlagsTrimpath(out)
	return ensureWorkerGoTmpDir(out, tmpBaseDir)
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
