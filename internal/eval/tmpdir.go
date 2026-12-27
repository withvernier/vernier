package eval

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
)

// EvalRuntimeConfig injects process-level evaluation paths and isolation flags
// (ADR-0065) so domain evaluation code does not rely on scattered os.Getenv calls.
type EvalRuntimeConfig struct {
	TempDir                    string
	NoSharedNodeModulesSymlink bool
	RemoteMode                 bool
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
// falling back to os.TempDir().
func evalTempRoot() string {
	if raw := strings.TrimSpace(effectiveEvalRuntimeConfig().TempDir); raw != "" && filepath.IsAbs(raw) {
		clean := filepath.Clean(raw)
		if info, err := os.Lstat(clean); err == nil && info.IsDir() && info.Mode()&os.ModeSymlink == 0 {
			if resolved, evalErr := filepath.EvalSymlinks(clean); evalErr == nil {
				return resolved
			}
			return clean
		}
	}
	tmpBase := filepath.Clean(os.TempDir())
	if resolved, evalErr := filepath.EvalSymlinks(tmpBase); evalErr == nil {
		return resolved
	}
	return tmpBase
}

func noSharedNodeModulesSymlink() bool {
	cfg := effectiveEvalRuntimeConfig()
	return cfg.RemoteMode || cfg.NoSharedNodeModulesSymlink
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
