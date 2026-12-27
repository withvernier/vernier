package eval

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"
)

// EvalRuntimeConfig injects process-level evaluation paths and isolation flags
// (ADR-0065) so domain evaluation code does not rely on scattered os.Getenv calls.
type EvalRuntimeConfig struct {
	TempDir                       string
	NoSharedNodeModulesSymlink    bool
	RemoteMode                    bool
	allowSharedNodeModulesSymlink bool
}

var defaultEvalRuntimeConfig atomic.Pointer[EvalRuntimeConfig]

// SetDefaultEvalRuntimeConfig configures process-wide eval runtime defaults via DI.
// Passing nil clears the injected override.
func SetDefaultEvalRuntimeConfig(cfg *EvalRuntimeConfig) {
	if cfg == nil {
		defaultEvalRuntimeConfig.Store(nil)
		return
	}
	cp := *cfg
	defaultEvalRuntimeConfig.Store(&cp)
}

// ResetDefaultEvalRuntimeConfig clears any injected eval runtime configuration.
func ResetDefaultEvalRuntimeConfig() {
	defaultEvalRuntimeConfig.Store(nil)
}

func effectiveEvalRuntimeConfig() EvalRuntimeConfig {
	if cfg := defaultEvalRuntimeConfig.Load(); cfg != nil {
		return *cfg
	}
	var out EvalRuntimeConfig
	for _, entry := range os.Environ() {
		k, v, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		switch k {
		case "VRN_TMPDIR":
			out.TempDir = strings.TrimSpace(v)
		case "VRN_MODE":
			out.RemoteMode = strings.EqualFold(strings.TrimSpace(v), "remote")
		case "VRN_NO_SHARED_NODE_MODULES_SYMLINK":
			switch strings.ToLower(strings.TrimSpace(v)) {
			case "1", "true", "yes":
				out.NoSharedNodeModulesSymlink = true
				out.allowSharedNodeModulesSymlink = false
			case "0", "false", "no":
				out.NoSharedNodeModulesSymlink = false
				out.allowSharedNodeModulesSymlink = true
			}
		}
	}
	return out
}

// resolveVRNTmpDir returns the cleaned absolute path from eval.temp_dir / VRN_TMPDIR if configured.
// When unset or blank it returns ("", nil).
func resolveVRNTmpDir() (string, error) {
	raw := strings.TrimSpace(effectiveEvalRuntimeConfig().TempDir)
	if raw == "" {
		return "", nil
	}
	if !filepath.IsAbs(raw) {
		return "", fmt.Errorf("eval: VRN_TMPDIR must be an absolute path, got %q", raw)
	}
	clean := filepath.Clean(raw)
	if err := verifyNotSymlinkIfExists(clean, true); err != nil {
		return "", err
	}
	parent := filepath.Dir(clean)
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return "", fmt.Errorf("eval: create VRN_TMPDIR parent: %w", err)
	}
	if resolvedParent, err := filepath.EvalSymlinks(parent); err == nil {
		clean = filepath.Join(resolvedParent, filepath.Base(clean))
	}
	if err := ensureRealDir(clean, 0o700); err != nil {
		return "", fmt.Errorf("eval: prepare VRN_TMPDIR: %w", err)
	}
	return clean, nil
}

// evalTempRoot returns eval.temp_dir / VRN_TMPDIR when configured as an existing absolute directory,
// respects an explicit non-system TMPDIR override, otherwise uses UserCacheDir/vernier/eval-tmp,
// falling back to os.TempDir().
func evalTempRoot() string {
	if raw := strings.TrimSpace(effectiveEvalRuntimeConfig().TempDir); raw != "" && filepath.IsAbs(raw) {
		if resolved, ok := existingRealDir(raw); ok {
			return resolved
		}
	}
	if _, raw, found := lastEnvEntry(os.Environ(), "TMPDIR"); found && raw != "" && filepath.IsAbs(raw) && !isSystemTempDir(raw) {
		if resolved, ok := existingRealDir(raw); ok {
			return resolved
		}
	}
	if cacheTmp, ok := resolveEvalCacheTempDir(true); ok {
		return cacheTmp
	}
	tmpBase := filepath.Clean(os.TempDir())
	if resolved, evalErr := filepath.EvalSymlinks(tmpBase); evalErr == nil {
		return resolved
	}
	return tmpBase
}

func existingRealDir(raw string) (string, bool) {
	clean := filepath.Clean(raw)
	info, err := os.Lstat(clean)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return "", false
	}
	if resolved, evalErr := filepath.EvalSymlinks(clean); evalErr == nil {
		return resolved, true
	}
	return clean, true
}

func isSystemTempDir(raw string) bool {
	clean := filepath.Clean(raw)
	norm := strings.TrimPrefix(clean, "/private")
	if norm == "/tmp" || norm == "/var/tmp" {
		return true
	}
	if strings.HasPrefix(norm, "/var/folders/") && filepath.Base(norm) == "T" {
		parts := strings.Split(strings.TrimPrefix(norm, "/"), "/")
		return len(parts) == 5 && parts[0] == "var" && parts[1] == "folders" && parts[4] == "T"
	}
	return false
}

func resolveEvalCacheTempDir(create bool) (string, bool) {
	cacheDir, err := os.UserCacheDir()
	if err != nil || strings.TrimSpace(cacheDir) == "" {
		return "", false
	}
	cacheDir = filepath.Clean(cacheDir)
	if create {
		if err := os.MkdirAll(cacheDir, 0o700); err != nil {
			return "", false
		}
	}
	if resolved, evalErr := filepath.EvalSymlinks(cacheDir); evalErr == nil {
		cacheDir = resolved
	}
	vernierDir := filepath.Join(cacheDir, "vernier")
	evalTmpDir := filepath.Join(vernierDir, "eval-tmp")
	if create {
		if err := ensureRealDir(vernierDir, 0o700); err != nil {
			return "", false
		}
		if err := ensureRealDir(evalTmpDir, 0o700); err != nil {
			return "", false
		}
		return evalTmpDir, true
	}
	return existingRealDir(evalTmpDir)
}

func noSharedNodeModulesSymlink() bool {
	cfg := effectiveEvalRuntimeConfig()
	return cfg.RemoteMode || cfg.NoSharedNodeModulesSymlink
}

func allowSharedNodeModulesSymlink() bool {
	cfg := effectiveEvalRuntimeConfig()
	return !cfg.RemoteMode && !cfg.NoSharedNodeModulesSymlink && cfg.allowSharedNodeModulesSymlink
}

func cleanupOrphanedGoTmpDirs(minAge time.Duration) {
	if minAge <= 0 {
		minAge = defaultOrphanEvalWorktreeAge
	}
	seen := make(map[string]struct{}, 3)
	addRoot := func(dir string) {
		if dir == "" {
			return
		}
		if resolved, ok := existingRealDir(dir); ok {
			seen[resolved] = struct{}{}
		}
	}
	addRoot(evalTempRoot())
	addRoot(os.TempDir())
	if cacheTmp, ok := resolveEvalCacheTempDir(false); ok {
		addRoot(cacheTmp)
	}

	now := time.Now()
	for root := range seen {
		entries, err := os.ReadDir(root)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if !strings.HasPrefix(entry.Name(), evalGoTmpDirPrefix) {
				continue
			}
			full := filepath.Join(root, entry.Name())
			info, err := os.Lstat(full)
			if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
				continue
			}
			if now.Sub(info.ModTime()) < minAge {
				continue
			}
			_ = os.RemoveAll(full)
		}
	}
}

func isolateEvalHostCLISemDir(env []string) []string {
	_, goTmpDir, found := lastEnvEntry(env, "GOTMPDIR")
	if !found || goTmpDir == "" {
		return env
	}
	semDir := filepath.Join(goTmpDir, "host-cli-sem")
	if err := os.MkdirAll(semDir, 0o700); err != nil {
		return env
	}
	return setEnvEntry(env, "VRN_HOST_CLI_SEM_DIR", semDir)
}

func resolveEvalSlotsBaseDir() (string, error) {
	if vrnTmp, err := resolveVRNTmpDir(); err != nil {
		return "", err
	} else if vrnTmp != "" {
		return vrnTmp, nil
	}
	cacheDir, err := os.UserCacheDir()
	if err == nil && strings.TrimSpace(cacheDir) != "" {
		cacheDir = filepath.Clean(cacheDir)
		if mkErr := os.MkdirAll(cacheDir, 0o700); mkErr != nil {
			return "", fmt.Errorf("eval: create cache dir: %w", mkErr)
		}
		if resolved, evalErr := filepath.EvalSymlinks(cacheDir); evalErr == nil {
			cacheDir = resolved
		}
		return cacheDir, nil
	}
	tmpBase := evalTempRoot()
	if tmpBase == "" {
		return "", errors.New("eval: empty temp directory")
	}
	fallback := filepath.Join(tmpBase, fmt.Sprintf("vernier-cache-%d", os.Getuid()))
	if err := ensureRealDir(fallback, 0o700); err != nil {
		return "", fmt.Errorf("eval: create fallback cache dir: %w", err)
	}
	return fallback, nil
}
