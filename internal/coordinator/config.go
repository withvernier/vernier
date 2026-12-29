package coordinator

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/fsnotify/fsnotify"
	"github.com/go-viper/mapstructure/v2"
	"github.com/gofrs/flock"
	"github.com/google/renameio/v2"
	"github.com/knadh/koanf/parsers/yaml"
	"github.com/knadh/koanf/providers/env/v2"
	"github.com/knadh/koanf/providers/rawbytes"
	"github.com/knadh/koanf/v2"
	yamlv3 "go.yaml.in/yaml/v3"
)

const (
	CoordinatorConfigFilename = "coordinator.yaml"
	RunnersConfigFilename     = "runners.yaml"
	RoutingPolicyAuto         = "auto"
	RoutingPolicyFixed        = "fixed"

	koanfDelim         = "::"
	maxConfigFileBytes = 256 << 10
	watchDebounce      = 100 * time.Millisecond
)

var (
	// ErrInsecureConfigPath indicates a symlink, wrong owner, hardlink, or insecure permissions.
	ErrInsecureConfigPath = errors.New("небезопасный файл конфигурации координатора")

	defaultContainerMode atomic.Bool
	containerBoolValues  = map[string]bool{
		"1": true, "true": true, "yes": true, "on": true,
		"0": false, "false": false, "no": false, "off": false,
	}
)

// NormalizeRoutingPolicy normalizes routing_policy to "auto" or "fixed" (empty defaults to auto).
func NormalizeRoutingPolicy(raw string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", RoutingPolicyAuto:
		return RoutingPolicyAuto, true
	case RoutingPolicyFixed:
		return RoutingPolicyFixed, true
	default:
		return "", false
	}
}

// ValidRoutingPolicy reports whether policy is a valid routing_policy value.
func ValidRoutingPolicy(policy string) bool { _, ok := NormalizeRoutingPolicy(policy); return ok }

func extractRoutingPolicy(k *koanf.Koanf, key string) (string, bool, error) {
	if !k.Exists(key) {
		return "", false, nil
	}
	raw := strings.TrimSpace(k.String(key))
	norm, ok := NormalizeRoutingPolicy(raw)
	if !ok {
		return "", false, fmt.Errorf("invalid routing_policy %q (allowed: auto, fixed)", raw)
	}
	k.Delete(key)
	return norm, true, nil
}

func extractCoordinatorRoutingPolicies(k *koanf.Koanf) (string, map[string]string, error) {
	top, _, err := extractRoutingPolicy(k, "routing_policy")
	if err != nil {
		return "", nil, err
	}
	prefix, suffix := "projects"+koanfDelim, koanfDelim+"routing_policy"
	byProject := map[string]string{}
	for _, key := range k.Keys() {
		if !strings.HasPrefix(key, prefix) || !strings.HasSuffix(key, suffix) {
			continue
		}
		proj := strings.TrimSuffix(strings.TrimPrefix(key, prefix), suffix)
		if proj == "" || strings.Contains(proj, koanfDelim) {
			continue
		}
		norm, _, err := extractRoutingPolicy(k, key)
		if err != nil {
			return "", nil, fmt.Errorf("project %q: %w", proj, err)
		}
		byProject[proj] = norm
	}
	return top, byProject, nil
}

func applyRoutingPolicyFrom(policy *string, k *koanf.Koanf, errPrefix string) error {
	val, ok, err := extractRoutingPolicy(k, "routing_policy")
	if err != nil {
		return fmt.Errorf("%s: %w", errPrefix, err)
	}
	if ok {
		*policy = val
	}
	return nil
}

// LoadRoutingPolicy resolves the effective routing_policy (auto/fixed) across
// global coordinator.yaml, project overrides, and VRN_COORDINATOR_ROUTING_POLICY.
func LoadRoutingPolicy(opts LoadOptions) (string, error) {
	policy := RoutingPolicyAuto
	dir, err := resolveConfigDir(opts)
	if err != nil {
		return "", err
	}
	if k, loaded, err := loadYAMLKoanf(filepath.Join(dir, CoordinatorConfigFilename), false); err != nil {
		return "", err
	} else if loaded {
		top, byProject, err := extractCoordinatorRoutingPolicies(k)
		if err != nil {
			return "", fmt.Errorf("invalid %s: %w", CoordinatorConfigFilename, err)
		}
		overrideString(&policy, top)
		if opts.ProjectKey != "" {
			overrideString(&policy, byProject[opts.ProjectKey])
		}
	}
	if pk, loaded, err := loadYAMLKoanf(opts.ProjectConfigPath, false); err != nil {
		return "", err
	} else if loaded {
		if err := applyRoutingPolicyFrom(&policy, pk, "invalid project override "+opts.ProjectConfigPath); err != nil {
			return "", err
		}
	}
	ek, err := loadCoordinatorEnvKoanf(opts.Environ, false)
	if err != nil {
		return "", err
	}
	if err := applyRoutingPolicyFrom(&policy, ek, "invalid VRN_COORDINATOR_* env"); err != nil {
		return "", err
	}
	return policy, nil
}

// SetDefaultContainerMode enables or disables container-safe config file permissions via DI (ADR-0065).
func SetDefaultContainerMode(enabled bool) { defaultContainerMode.Store(enabled) }

// IsContainerMode reports whether container-safe config file permissions are enabled via DI.
func IsContainerMode() bool { return defaultContainerMode.Load() }

func lookupFromEnviron(environFn func() []string, key string) (string, bool) {
	entries := os.Environ()
	if environFn != nil {
		entries = environFn()
	}
	val, found := "", false
	for _, entry := range entries {
		if k, v, ok := strings.Cut(entry, "="); ok && k == key {
			val, found = v, true
		}
	}
	return val, found
}

func resolveContainerMode(environFn func() []string) (bool, error) {
	if environFn == nil && defaultContainerMode.Load() {
		return true, nil
	}
	modeRaw, hasMode := lookupFromEnviron(environFn, "VRN_MODE")
	modeRemote := hasMode && strings.EqualFold(strings.TrimSpace(modeRaw), "remote")
	if raw, ok := lookupFromEnviron(environFn, "VRN_CONTAINER_MODE"); ok && strings.TrimSpace(raw) != "" {
		enabled, valid := containerBoolValues[strings.ToLower(strings.TrimSpace(raw))]
		if !valid {
			return false, fmt.Errorf("VRN_CONTAINER_MODE: ожидается 1/0 или true/false (получено %q)", raw)
		}
		return enabled || modeRemote, nil
	}
	return modeRemote || (environFn != nil && defaultContainerMode.Load()), nil
}

// DefaultConfigDir returns ~/.vernier for operator-owned coordinator configs.
func DefaultConfigDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) {
		return "", fmt.Errorf("resolve user home dir: %w", err)
	}
	return filepath.Join(home, ".vernier"), nil
}

func resolveConfigDir(opts LoadOptions) (string, error) {
	if strings.TrimSpace(opts.ConfigDir) != "" {
		return opts.ConfigDir, nil
	}
	if envDir, ok := lookupFromEnviron(opts.Environ, "VRN_COORDINATOR_CONFIG_DIR"); ok && strings.TrimSpace(envDir) != "" {
		return strings.TrimSpace(envDir), nil
	}
	return DefaultConfigDir()
}

func resolveLoadContext(opts LoadOptions) (string, bool, error) {
	containerMode, err := resolveContainerMode(opts.Environ)
	if err != nil {
		return "", false, err
	}
	dir, err := resolveConfigDir(opts)
	return dir, containerMode, err
}

func ownedCheckPath(info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && int(stat.Uid) == os.Geteuid() && (info.IsDir() || stat.Nlink == 1)
}

// readSecureConfigFile reads a private operator config file without TOCTOU races.
func readSecureConfigFile(path string) ([]byte, bool, error) { return readConfigFile(path, false) }

func statAndValidate(path string, containerMode bool, check func(string, os.FileInfo, bool) error) (os.FileInfo, bool, error) {
	statFn := os.Lstat
	if containerMode {
		statFn = os.Stat
	}
	info, err := statFn(path)
	if os.IsNotExist(err) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("%w: %w", ErrInsecureConfigPath, err)
	}
	if err := check(path, info, containerMode); err != nil {
		return nil, false, err
	}
	return info, true, nil
}

func validateConfigDir(dir string, info os.FileInfo, containerMode bool) error {
	if containerMode && (!info.IsDir() || info.Mode().Perm()&0o002 != 0) {
		return fmt.Errorf("%w: каталог %s должен быть каталогом без прав записи для other", ErrInsecureConfigPath, dir)
	}
	if !containerMode && (!info.IsDir() || !ownedCheckPath(info) || info.Mode().Perm()&0o022 != 0) {
		return fmt.Errorf("%w: каталог %s должен принадлежать оператору без прав записи для group/other", ErrInsecureConfigPath, dir)
	}
	return nil
}

func validateConfigFile(path string, info os.FileInfo, containerMode bool) error {
	if containerMode {
		if !info.Mode().IsRegular() || info.Mode().Perm()&0o002 != 0 {
			return fmt.Errorf("%w: %s не является обычным файлом или доступен на запись всем", ErrInsecureConfigPath, path)
		}
		return nil
	}
	switch {
	case info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular():
		return fmt.Errorf("%w: %s не является обычным файлом (симлинки запрещены)", ErrInsecureConfigPath, path)
	case !ownedCheckPath(info):
		return fmt.Errorf("%w: %s не принадлежит текущему пользователю или имеет жёсткие ссылки", ErrInsecureConfigPath, path)
	case info.Mode().Perm() != 0o600:
		return fmt.Errorf("%w: %s имеет права %04o (требуется строго 0600)", ErrInsecureConfigPath, path, info.Mode().Perm())
	}
	return nil
}

// readConfigFile reads a config file with TOCTOU checks. When containerMode is true,
// Kubernetes ConfigMap/Secret symlinks and fsGroup permissions are allowed while
// rejecting world-writable paths.
func readConfigFile(path string, containerMode bool) ([]byte, bool, error) {
	if strings.TrimSpace(path) == "" {
		return nil, false, nil
	}
	if _, exists, err := statAndValidate(filepath.Dir(path), containerMode, validateConfigDir); err != nil || !exists {
		return nil, false, err
	}
	before, exists, err := statAndValidate(path, containerMode, validateConfigFile)
	if err != nil || !exists {
		return nil, false, err
	}
	openFlags := os.O_RDONLY | syscall.O_NOFOLLOW
	if containerMode {
		openFlags = os.O_RDONLY
	}
	f, err := os.OpenFile(path, openFlags, 0)
	if err != nil {
		return nil, false, fmt.Errorf("%w: open %s: %w", ErrInsecureConfigPath, path, err)
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(opened, before) || validateConfigFile(path, opened, containerMode) != nil {
		return nil, false, fmt.Errorf("%w: файл %s изменился при открытии или нарушает права доступа", ErrInsecureConfigPath, path)
	}
	data, err := io.ReadAll(io.LimitReader(f, maxConfigFileBytes+1))
	if err != nil {
		return nil, false, fmt.Errorf("read %s: %w", path, err)
	}
	if len(data) > maxConfigFileBytes {
		return nil, false, fmt.Errorf("%w: %s превышает лимит %d байт", ErrInsecureConfigPath, path, maxConfigFileBytes)
	}
	return data, true, nil
}

func loadYAMLInto(k *koanf.Koanf, path string, containerMode bool) (bool, error) {
	data, exists, err := readConfigFile(path, containerMode)
	if err != nil || !exists || len(strings.TrimSpace(string(data))) == 0 {
		return false, err
	}
	if err := k.Load(rawbytes.Provider(data), yaml.Parser()); err != nil {
		return false, fmt.Errorf("parse %s: %w", path, err)
	}
	return true, nil
}

func loadYAMLKoanf(path string, containerMode bool) (*koanf.Koanf, bool, error) {
	k := koanf.New(koanfDelim)
	loaded, err := loadYAMLInto(k, path, containerMode)
	return k, loaded, err
}

func loadCoordinatorEnvKoanf(environFn func() []string, skipConfigDir bool) (*koanf.Koanf, error) {
	ek := koanf.New(koanfDelim)
	transform := func(k, v string) (string, any) {
		trimmed := strings.TrimPrefix(k, "VRN_COORDINATOR_")
		if trimmed == "" || (skipConfigDir && trimmed == "CONFIG_DIR") {
			return "", nil
		}
		return strings.ToLower(trimmed), v
	}
	if err := ek.Load(env.Provider(koanfDelim, env.Opt{Prefix: "VRN_COORDINATOR_", EnvironFunc: environFn, TransformFunc: transform}), nil); err != nil {
		return nil, fmt.Errorf("load VRN_COORDINATOR_* env: %w", err)
	}
	return ek, nil
}

func unmarshalStrict(k *koanf.Koanf, dst any) error {
	return k.UnmarshalWithConf("", dst, koanf.UnmarshalConf{
		Tag:           "koanf",
		DecoderConfig: &mapstructure.DecoderConfig{Result: dst, TagName: "koanf", ErrorUnused: true, WeaklyTypedInput: true},
	})
}

// LoadCoordinatorConfig loads defaults, global coordinator.yaml, per-project overrides,
// and VRN_COORDINATOR_* environment variables via koanf/v2 with strict unknown-key rejection.
func LoadCoordinatorConfig(opts LoadOptions) (CoordinatorConfig, error) {
	cfg := DefaultCoordinatorConfig()
	dir, containerMode, err := resolveLoadContext(opts)
	if err != nil {
		return CoordinatorConfig{}, err
	}
	globalPath := filepath.Join(dir, CoordinatorConfigFilename)
	k, _, err := loadYAMLKoanf(globalPath, containerMode)
	if err != nil {
		return CoordinatorConfig{}, err
	}
	if _, _, err := extractCoordinatorRoutingPolicies(k); err != nil {
		return CoordinatorConfig{}, fmt.Errorf("invalid %s: %w", CoordinatorConfigFilename, err)
	}
	if err := unmarshalStrict(k, &cfg); err != nil {
		return CoordinatorConfig{}, fmt.Errorf("invalid %s: %w", CoordinatorConfigFilename, err)
	}
	if ov, ok := cfg.Projects[opts.ProjectKey]; opts.ProjectKey != "" && ok {
		applyProjectOverride(&cfg, ov)
	}
	if err := loadProjectCoordinatorFile(opts.ProjectConfigPath, &cfg, containerMode); err != nil {
		return CoordinatorConfig{}, err
	}
	if err := loadCoordinatorEnv(opts.Environ, &cfg); err != nil {
		return CoordinatorConfig{}, err
	}
	if err := ValidateCoordinatorConfig(cfg); err != nil {
		return CoordinatorConfig{}, fmt.Errorf("effective %s: %w", globalPath, err)
	}
	return cfg, nil
}

func overrideString(dst *string, src string) {
	if src != "" {
		*dst = src
	}
}

func applyProjectOverride(cfg *CoordinatorConfig, ov ProjectOverride) {
	cfg.ExecutionLimits.apply(ov.ExecutionLimits)
	if ov.TaskPriorities != nil {
		cfg.TaskPriorities = ov.TaskPriorities
	}
	overrideString(&cfg.Mode, ov.Mode)
	overrideString(&cfg.DefaultProfile, ov.DefaultProfile)
	overrideString(&cfg.IdleTimeout, ov.IdleTimeout)
	overrideString(&cfg.MaxRuntime, ov.MaxRuntime)
	if ov.MaxParallel != nil {
		cfg.MaxParallel = *ov.MaxParallel
	}
	if ov.WaveBudget != nil {
		cfg.WaveBudget = *ov.WaveBudget
	}
}

func loadProjectCoordinatorFile(path string, cfg *CoordinatorConfig, containerMode bool) error {
	pk, loaded, err := loadYAMLKoanf(path, containerMode)
	if err != nil || !loaded {
		return err
	}
	if _, _, err := extractRoutingPolicy(pk, "routing_policy"); err != nil {
		return fmt.Errorf("invalid project override %s: %w", path, err)
	}
	var ov ProjectOverride
	if err := unmarshalStrict(pk, &ov); err != nil {
		return fmt.Errorf("invalid project override %s: %w", path, err)
	}
	if err := validateProjectOverride(path, ov); err != nil {
		return err
	}
	applyProjectOverride(cfg, ov)
	return nil
}

func loadCoordinatorEnv(environFn func() []string, cfg *CoordinatorConfig) error {
	ek, err := loadCoordinatorEnvKoanf(environFn, true)
	if err != nil || len(ek.Keys()) == 0 {
		return err
	}
	if _, _, err := extractRoutingPolicy(ek, "routing_policy"); err != nil {
		return fmt.Errorf("invalid VRN_COORDINATOR_* env: %w", err)
	}
	if len(ek.Keys()) > 0 {
		if err := unmarshalStrict(ek, cfg); err != nil {
			return fmt.Errorf("invalid VRN_COORDINATOR_* env: %w", err)
		}
	}
	return nil
}

// LoadRunnersConfig loads runners.yaml (+ optional per-project runners override) via koanf/v2,
// strictly rejecting unknown keys and insecure permissions while preserving key casing.
func LoadRunnersConfig(opts LoadOptions) (RunnersConfig, error) {
	cfg := DefaultRunnersConfig()
	dir, containerMode, err := resolveLoadContext(opts)
	if err != nil {
		return RunnersConfig{}, err
	}
	k, _, err := loadYAMLKoanf(filepath.Join(dir, RunnersConfigFilename), containerMode)
	if err != nil {
		return RunnersConfig{}, err
	}
	if _, err := loadYAMLInto(k, opts.ProjectRunnersPath, containerMode); err != nil {
		return RunnersConfig{}, err
	}
	if err := unmarshalStrict(k, &cfg); err != nil {
		return RunnersConfig{}, fmt.Errorf("invalid %s: %w", RunnersConfigFilename, err)
	}
	if cfg.Profiles == nil {
		cfg.Profiles = map[string]RunnerProfile{}
	}
	if err := ValidateRunnersConfig(cfg); err != nil {
		return RunnersConfig{}, err
	}
	return cfg, nil
}

func writeSecureConfigFile(path string, v any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("create config dir %s: %w", filepath.Dir(path), err)
	}
	if info, err := os.Lstat(path); err == nil && (info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular()) {
		return fmt.Errorf("%w: отказ записи в симлинк %s", ErrInsecureConfigPath, path)
	}
	data, err := yamlv3.Marshal(v)
	if err != nil {
		return fmt.Errorf("marshal yaml: %w", err)
	}
	lockPath := path + ".lock"
	fileLock := flock.New(lockPath)
	if err := fileLock.Lock(); err != nil {
		return fmt.Errorf("lock %s: %w", lockPath, err)
	}
	defer func() { _ = fileLock.Unlock(); _ = os.Chmod(lockPath, 0o600) }()
	_ = os.Chmod(lockPath, 0o600)
	if err := renameio.WriteFile(path, data, 0o600); err != nil {
		return fmt.Errorf("atomic write %s: %w", path, err)
	}
	return nil
}

// SaveCoordinatorConfig validates and atomically writes coordinator.yaml with mode 0600.
func SaveCoordinatorConfig(path string, cfg CoordinatorConfig) error {
	if err := ValidateCoordinatorConfig(cfg); err != nil {
		return err
	}
	return writeSecureConfigFile(path, cfg)
}

// SaveRunnersConfig validates and atomically writes runners.yaml with mode 0600.
func SaveRunnersConfig(path string, cfg RunnersConfig) error {
	if err := ValidateRunnersConfig(cfg); err != nil {
		return err
	}
	return writeSecureConfigFile(path, cfg)
}

// ConfigWatcher monitors coordinator.yaml and runners.yaml for atomic updates via fsnotify.
type ConfigWatcher struct {
	watcher  *fsnotify.Watcher
	opts     LoadOptions
	onReload func(CoordinatorConfig, RunnersConfig)
	onError  func(error)
	done     chan struct{}
	once     sync.Once
}

// NewConfigWatcher starts watching the config directory and triggers onReload after changes.
func NewConfigWatcher(opts LoadOptions, onReload func(CoordinatorConfig, RunnersConfig), onError func(error)) (*ConfigWatcher, error) {
	dir, containerMode, err := resolveLoadContext(opts)
	if err != nil {
		return nil, err
	}
	if info, statErr := os.Stat(dir); statErr != nil || !info.IsDir() || !containerMode {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, fmt.Errorf("prepare watched config dir: %w", err)
		}
	}
	w, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, err
	}
	if err := w.Add(dir); err != nil {
		_ = w.Close()
		return nil, err
	}
	cw := &ConfigWatcher{watcher: w, opts: opts, onReload: onReload, onError: onError, done: make(chan struct{})}
	go cw.loop()
	return cw, nil
}

func (cw *ConfigWatcher) reportErr(err error) {
	if cw.onError != nil && err != nil {
		cw.onError(err)
	}
}

func (cw *ConfigWatcher) loop() {
	defer close(cw.done)
	timer := time.NewTimer(watchDebounce)
	timer.Stop()
	defer timer.Stop()
	var timerCh <-chan time.Time
	for {
		select {
		case ev, ok := <-cw.watcher.Events:
			if !ok {
				return
			}
			if base := filepath.Base(ev.Name); base == CoordinatorConfigFilename || base == RunnersConfigFilename {
				timer.Reset(watchDebounce)
				timerCh = timer.C
			}
		case err, ok := <-cw.watcher.Errors:
			if !ok {
				return
			}
			cw.reportErr(err)
		case <-timerCh:
			timerCh = nil
			cw.reload()
		}
	}
}

func (cw *ConfigWatcher) reload() {
	coordCfg, err := LoadCoordinatorConfig(cw.opts)
	if err != nil {
		cw.reportErr(err)
		return
	}
	runnersCfg, err := LoadRunnersConfig(cw.opts)
	if err != nil {
		cw.reportErr(err)
		return
	}
	if cw.onReload != nil {
		cw.onReload(coordCfg, runnersCfg)
	}
}

// Close stops watching config changes and waits for the watcher goroutine to exit.
func (cw *ConfigWatcher) Close() error {
	if cw == nil {
		return nil
	}
	var err error
	cw.once.Do(func() { err = cw.watcher.Close(); <-cw.done })
	return err
}
