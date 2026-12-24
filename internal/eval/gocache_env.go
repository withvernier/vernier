package eval

import (
	"context"
	"encoding/json"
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
	hostGoEnvTimeout   = 5 * time.Second
	evalGoTmpDirPrefix = "vrn-eval-gotmp-"
)

var (
	hostGoCacheOnce   sync.Once
	hostGoCacheDir    string
	hostGoModCacheDir string
)

// ensureEvalGoCacheEnv populates unset or empty GOCACHE and GOMODCACHE entries
// from the host Go environment and ensures GOFLAGS includes -trimpath so
// detached worktree evaluations reuse compiled build and module caches instead
// of cold-recompiling.
func ensureEvalGoCacheEnv(env []string) []string {
	return ensureEvalGoFlagsTrimpath(ensureEvalGoCacheEnvWith(env, hostEvalGoCacheEnv))
}

// prepareEvalCommandEnv builds a sanitized evaluation environment with shared
// host GOCACHE/GOMODCACHE, -trimpath in GOFLAGS, and an isolated per-run
// GOTMPDIR outside the worktree. Callers must defer the returned cleanup func
// so GOTMPDIR is removed on normal completion, cancellation, or timeout.
func prepareEvalCommandEnv(base []string) ([]string, func(), error) {
	goTmpDir, cleanup, err := createEvalGoTmpDir()
	if err != nil {
		return nil, func() {}, err
	}
	env := setEnvEntry(cleanCommandEnv(base), "GOTMPDIR", goTmpDir)
	return env, cleanup, nil
}

func createEvalGoTmpDir() (string, func(), error) {
	root := evalTempRoot()
	if err := os.MkdirAll(root, 0o700); err != nil {
		return "", func() {}, fmt.Errorf("eval: prepare GOTMPDIR root: %w", err)
	}
	dir, err := os.MkdirTemp(root, evalGoTmpDirPrefix+"*")
	if err != nil {
		return "", func() {}, fmt.Errorf("eval: create GOTMPDIR: %w", err)
	}
	if resolved, evalErr := filepath.EvalSymlinks(dir); evalErr == nil {
		dir = resolved
	}
	return dir, func() { _ = os.RemoveAll(dir) }, nil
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
