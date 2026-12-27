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
	yamlv3 "gopkg.in/yaml.v3"
)

const (
	CoordinatorConfigFilename = "coordinator.yaml"
	RunnersConfigFilename     = "runners.yaml"

	RoutingPolicyAuto  = "auto"
	RoutingPolicyFixed = "fixed"

	koanfDelim         = "::"
	maxConfigFileBytes = 256 << 10
	watchDebounce      = 100 * time.Millisecond
)

// NormalizeRoutingPolicy normalizes routing_policy to "auto" or "fixed".
// Empty value defaults to RoutingPolicyAuto.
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
func ValidRoutingPolicy(policy string) bool {
	_, ok := NormalizeRoutingPolicy(policy)
	return ok
}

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
	prefix := "projects" + koanfDelim
	suffix := koanfDelim + "routing_policy"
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

// LoadRoutingPolicy resolves the effective routing_policy (auto/fixed) across
// global coordinator.yaml, project overrides, and VRN_COORDINATOR_ROUTING_POLICY.
func LoadRoutingPolicy(opts LoadOptions) (string, error) {
	policy := RoutingPolicyAuto
	dir, err := resolveConfigDir(opts)
	if err != nil {
		return "", err
	}
	globalPath := filepath.Join(dir, CoordinatorConfigFilename)
	if data, exists, err := readSecureConfigFile(globalPath); err != nil {
		return "", err
	} else if exists && len(strings.TrimSpace(string(data))) > 0 {
		k := koanf.New(koanfDelim)
		if err := k.Load(rawbytes.Provider(data), yaml.Parser()); err != nil {
			return "", fmt.Errorf("parse %s: %w", globalPath, err)
		}
		top, byProject, err := extractCoordinatorRoutingPolicies(k)
		if err != nil {
			return "", fmt.Errorf("invalid %s: %w", CoordinatorConfigFilename, err)
		}
		if top != "" {
			policy = top
		}
		if opts.ProjectKey != "" {
			if projPolicy, ok := byProject[opts.ProjectKey]; ok && projPolicy != "" {
				policy = projPolicy
			}
		}
	}
	if strings.TrimSpace(opts.ProjectConfigPath) != "" {
		if data, exists, err := readSecureConfigFile(opts.ProjectConfigPath); err != nil {
			return "", err
		} else if exists && len(strings.TrimSpace(string(data))) > 0 {
			pk := koanf.New(koanfDelim)
			if err := pk.Load(rawbytes.Provider(data), yaml.Parser()); err != nil {
				return "", fmt.Errorf("parse %s: %w", opts.ProjectConfigPath, err)
			}
			if ov, ok, err := extractRoutingPolicy(pk, "routing_policy"); err != nil {
				return "", fmt.Errorf("invalid project override %s: %w", opts.ProjectConfigPath, err)
			} else if ok {
				policy = ov
			}
		}
	}
	ek := koanf.New(koanfDelim)
	if err := ek.Load(env.Provider(koanfDelim, env.Opt{
		Prefix:      "VRN_COORDINATOR_",
		EnvironFunc: opts.Environ,
		TransformFunc: func(k, v string) (string, any) {
			trimmed := strings.TrimPrefix(k, "VRN_COORDINATOR_")
			if trimmed == "" {
				return "", nil
			}
			return strings.ToLower(trimmed), v
		},
	}), nil); err != nil {
		return "", fmt.Errorf("load VRN_COORDINATOR_* env: %w", err)
	}
	if envPolicy, ok, err := extractRoutingPolicy(ek, "routing_policy"); err != nil {
		return "", fmt.Errorf("invalid VRN_COORDINATOR_* env: %w", err)
	} else if ok {
		policy = envPolicy
	}
	return policy, nil
}

var (
	// ErrInsecureConfigPath indicates a symlink, wrong owner, hardlink, or permission != 0600
	// (or world-writable file/directory in container_mode).
	ErrInsecureConfigPath = errors.New("небезопасный файл конфигурации координатора")

	defaultContainerMode atomic.Bool
)

// SetDefaultContainerMode enables or disables container-safe config file permissions
// via DI (allowing ConfigMap/Secret symlinks and group-readable modes while still
// rejecting world-writable paths) without mutating process env (ADR-0065).
func SetDefaultContainerMode(enabled bool) {
	defaultContainerMode.Store(enabled)
}

// IsContainerMode reports whether container-safe config file permissions are enabled via DI.
func IsContainerMode() bool {
	return defaultContainerMode.Load()
}

func parseContainerBool(raw string) (bool, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "yes", "on":
		return true, true
	case "0", "false", "no", "off":
		return false, true
	default:
		return false, false
	}
}

func lookupFromEnviron(environFn func() []string, key string) (string, bool) {
	entries := os.Environ()
	if environFn != nil {
		entries = environFn()
	}
	var (
		val   string
		found bool
	)
	for _, entry := range entries {
		k, v, ok := strings.Cut(entry, "=")
		if ok && k == key {
			val = v
			found = true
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
		enabled, valid := parseContainerBool(raw)
		if !valid {
			return false, fmt.Errorf("VRN_CONTAINER_MODE: ожидается 1/0 или true/false (получено %q)", raw)
		}
		return enabled || modeRemote, nil
	}
	if modeRemote {
		return true, nil
	}
	if environFn != nil {
		return defaultContainerMode.Load(), nil
	}
	return false, nil
}

// DefaultConfigDir returns ~/.vernier for operator-owned coordinator configs.
func DefaultConfigDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) {
		return "", fmt.Errorf("resolve user home dir: %w", err)
	}
	return filepath.Join(home, ".vernier"), nil
}

// ownedCheckPath checks that info belongs to the current effective UID and (for files) has a single link.
func ownedCheckPath(info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && int(stat.Uid) == os.Geteuid() && (info.IsDir() || stat.Nlink == 1)
}

// readSecureConfigFile reads a private operator config file without TOCTOU races.
// It rejects symlinks, non-regular files, wrong ownership, extra hardlinks, and mode != 0600.
func readSecureConfigFile(path string) ([]byte, bool, error) {
	if strings.TrimSpace(path) == "" {
		return nil, false, nil
	}
	dir := filepath.Dir(path)
	dirInfo, err := os.Lstat(dir)
	if os.IsNotExist(err) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("%w: %w", ErrInsecureConfigPath, err)
	}
	if !dirInfo.IsDir() || !ownedCheckPath(dirInfo) || dirInfo.Mode().Perm()&0o022 != 0 {
		return nil, false, fmt.Errorf("%w: каталог %s должен принадлежать оператору без прав записи для group/other", ErrInsecureConfigPath, dir)
	}

	before, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("%w: %w", ErrInsecureConfigPath, err)
	}
	if before.Mode()&os.ModeSymlink != 0 || !before.Mode().IsRegular() {
		return nil, false, fmt.Errorf("%w: %s не является обычным файлом (симлинки запрещены)", ErrInsecureConfigPath, path)
	}
	if !ownedCheckPath(before) {
		return nil, false, fmt.Errorf("%w: %s не принадлежит текущему пользователю или имеет жёсткие ссылки", ErrInsecureConfigPath, path)
	}
	if before.Mode().Perm() != 0o600 {
		return nil, false, fmt.Errorf("%w: %s имеет права %04o (требуется строго 0600)", ErrInsecureConfigPath, path, before.Mode().Perm())
	}

	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, false, fmt.Errorf("%w: open %s: %w", ErrInsecureConfigPath, path, err)
	}
	defer f.Close()

	opened, err := f.Stat()
	if err != nil || !os.SameFile(opened, before) || !opened.Mode().IsRegular() || !ownedCheckPath(opened) || opened.Mode().Perm() != 0o600 {
		return nil, false, fmt.Errorf("%w: файл %s изменился при открытии или нарушает права 0600", ErrInsecureConfigPath, path)
	}

	return readBoundedConfigBytes(f, path)
}

func readBoundedConfigBytes(f *os.File, path string) ([]byte, bool, error) {
	data, err := io.ReadAll(io.LimitReader(f, maxConfigFileBytes+1))
	if err != nil {
		return nil, false, fmt.Errorf("read %s: %w", path, err)
	}
	if len(data) > maxConfigFileBytes {
		return nil, false, fmt.Errorf("%w: %s превышает лимит %d байт", ErrInsecureConfigPath, path, maxConfigFileBytes)
	}
	return data, true, nil
}

func readConfigFile(path string, containerMode bool) ([]byte, bool, error) {
	if containerMode {
		return readContainerConfigFile(path)
	}
	return readSecureConfigFile(path)
}

// readContainerConfigFile allows Kubernetes ConfigMap/Secret symlinks and fsGroup
// permissions (0770/2770 dirs, 0440/0640/0644 files) while rejecting world-writable paths.
func readContainerConfigFile(path string) ([]byte, bool, error) {
	if strings.TrimSpace(path) == "" {
		return nil, false, nil
	}
	dir := filepath.Dir(path)
	dirInfo, err := os.Stat(dir)
	if os.IsNotExist(err) {
		return nil, false, nil
	}
	if err != nil || !dirInfo.IsDir() || dirInfo.Mode().Perm()&0o002 != 0 {
		return nil, false, fmt.Errorf("%w: каталог %s должен быть каталогом без прав записи для other", ErrInsecureConfigPath, dir)
	}
	before, err := os.Stat(path)
	if os.IsNotExist(err) {
		return nil, false, nil
	}
	if err != nil || !before.Mode().IsRegular() || before.Mode().Perm()&0o002 != 0 {
		return nil, false, fmt.Errorf("%w: %s не является обычным файлом или доступен на запись всем", ErrInsecureConfigPath, path)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, false, fmt.Errorf("%w: open %s: %w", ErrInsecureConfigPath, path, err)
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(opened, before) || !opened.Mode().IsRegular() || opened.Mode().Perm()&0o002 != 0 {
		return nil, false, fmt.Errorf("%w: файл %s изменился при открытии или доступен на запись всем", ErrInsecureConfigPath, path)
	}
	return readBoundedConfigBytes(f, path)
}

func unmarshalStrict(k *koanf.Koanf, dst any) error {
	return k.UnmarshalWithConf("", dst, koanf.UnmarshalConf{
		Tag: "koanf",
		DecoderConfig: &mapstructure.DecoderConfig{
			Result:           dst,
			TagName:          "koanf",
			ErrorUnused:      true,
			WeaklyTypedInput: true,
		},
	})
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

// LoadCoordinatorConfig loads defaults, global coordinator.yaml, per-project overrides,
// and VRN_COORDINATOR_* environment variables via koanf/v2 with strict unknown-key rejection.
func LoadCoordinatorConfig(opts LoadOptions) (CoordinatorConfig, error) {
	cfg := DefaultCoordinatorConfig()
	containerMode, err := resolveContainerMode(opts.Environ)
	if err != nil {
		return CoordinatorConfig{}, err
	}
	dir, err := resolveConfigDir(opts)
	if err != nil {
		return CoordinatorConfig{}, err
	}

	k := koanf.New(koanfDelim)
	globalPath := filepath.Join(dir, CoordinatorConfigFilename)
	if data, exists, err := readConfigFile(globalPath, containerMode); err != nil {
		return CoordinatorConfig{}, err
	} else if exists && len(strings.TrimSpace(string(data))) > 0 {
		if err := k.Load(rawbytes.Provider(data), yaml.Parser()); err != nil {
			return CoordinatorConfig{}, fmt.Errorf("parse %s: %w", globalPath, err)
		}
	}

	if _, _, err := extractCoordinatorRoutingPolicies(k); err != nil {
		return CoordinatorConfig{}, fmt.Errorf("invalid %s: %w", CoordinatorConfigFilename, err)
	}

	if err := unmarshalStrict(k, &cfg); err != nil {
		return CoordinatorConfig{}, fmt.Errorf("invalid %s: %w", CoordinatorConfigFilename, err)
	}

	if opts.ProjectKey != "" {
		if ov, ok := cfg.Projects[opts.ProjectKey]; ok {
			applyProjectOverride(&cfg, ov)
		}
	}

	if strings.TrimSpace(opts.ProjectConfigPath) != "" {
		if err := loadProjectCoordinatorFile(opts.ProjectConfigPath, &cfg, containerMode); err != nil {
			return CoordinatorConfig{}, err
		}
	}

	if err := loadCoordinatorEnv(opts.Environ, &cfg); err != nil {
		return CoordinatorConfig{}, err
	}

	if err := ValidateCoordinatorConfig(cfg); err != nil {
		return CoordinatorConfig{}, fmt.Errorf("effective %s: %w", globalPath, err)
	}
	return cfg, nil
}

func applyProjectOverride(cfg *CoordinatorConfig, ov ProjectOverride) {
	cfg.ExecutionLimits.apply(ov.ExecutionLimits)
	if ov.TaskPriorities != nil {
		cfg.TaskPriorities = ov.TaskPriorities
	}
	if ov.Mode != "" {
		cfg.Mode = ov.Mode
	}
	if ov.MaxParallel != nil {
		cfg.MaxParallel = *ov.MaxParallel
	}
	if ov.WaveBudget != nil {
		cfg.WaveBudget = *ov.WaveBudget
	}
	if ov.DefaultProfile != "" {
		cfg.DefaultProfile = ov.DefaultProfile
	}
	if ov.IdleTimeout != "" {
		cfg.IdleTimeout = ov.IdleTimeout
	}
	if ov.MaxRuntime != "" {
		cfg.MaxRuntime = ov.MaxRuntime
	}
}

func loadProjectCoordinatorFile(path string, cfg *CoordinatorConfig, containerMode bool) error {
	data, exists, err := readConfigFile(path, containerMode)
	if err != nil {
		return err
	}
	if !exists || len(strings.TrimSpace(string(data))) == 0 {
		return nil
	}
	pk := koanf.New(koanfDelim)
	if err := pk.Load(rawbytes.Provider(data), yaml.Parser()); err != nil {
		return fmt.Errorf("parse %s: %w", path, err)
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
	ek := koanf.New(koanfDelim)
	err := ek.Load(env.Provider(koanfDelim, env.Opt{
		Prefix:      "VRN_COORDINATOR_",
		EnvironFunc: environFn,
		TransformFunc: func(k, v string) (string, any) {
			trimmed := strings.TrimPrefix(k, "VRN_COORDINATOR_")
			if trimmed == "" || trimmed == "CONFIG_DIR" {
				return "", nil
			}
			return strings.ToLower(trimmed), v
		},
	}), nil)
	if err != nil {
		return fmt.Errorf("load VRN_COORDINATOR_* env: %w", err)
	}
	if len(ek.Keys()) == 0 {
		return nil
	}
	if _, _, err := extractRoutingPolicy(ek, "routing_policy"); err != nil {
		return fmt.Errorf("invalid VRN_COORDINATOR_* env: %w", err)
	}
	if len(ek.Keys()) == 0 {
		return nil
	}
	if err := unmarshalStrict(ek, cfg); err != nil {
		return fmt.Errorf("invalid VRN_COORDINATOR_* env: %w", err)
	}
	return nil
}

// LoadRunnersConfig loads runners.yaml (+ optional per-project runners override) via koanf/v2,
// strictly rejecting unknown keys and insecure permissions while preserving key casing.
func LoadRunnersConfig(opts LoadOptions) (RunnersConfig, error) {
	cfg := DefaultRunnersConfig()
	containerMode, err := resolveContainerMode(opts.Environ)
	if err != nil {
		return RunnersConfig{}, err
	}
	dir, err := resolveConfigDir(opts)
	if err != nil {
		return RunnersConfig{}, err
	}

	k := koanf.New(koanfDelim)
	globalPath := filepath.Join(dir, RunnersConfigFilename)
	if data, exists, err := readConfigFile(globalPath, containerMode); err != nil {
		return RunnersConfig{}, err
	} else if exists && len(strings.TrimSpace(string(data))) > 0 {
		if err := k.Load(rawbytes.Provider(data), yaml.Parser()); err != nil {
			return RunnersConfig{}, fmt.Errorf("parse %s: %w", globalPath, err)
		}
	}

	if strings.TrimSpace(opts.ProjectRunnersPath) != "" {
		if data, exists, err := readConfigFile(opts.ProjectRunnersPath, containerMode); err != nil {
			return RunnersConfig{}, err
		} else if exists && len(strings.TrimSpace(string(data))) > 0 {
			if err := k.Load(rawbytes.Provider(data), yaml.Parser()); err != nil {
				return RunnersConfig{}, fmt.Errorf("parse %s: %w", opts.ProjectRunnersPath, err)
			}
		}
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
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create config dir %s: %w", dir, err)
	}
	if info, err := os.Lstat(path); err == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return fmt.Errorf("%w: отказ записи в симлинк %s", ErrInsecureConfigPath, path)
		}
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
	defer func() {
		_ = fileLock.Unlock()
		_ = os.Chmod(lockPath, 0o600)
	}()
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
	containerMode, err := resolveContainerMode(opts.Environ)
	if err != nil {
		return nil, err
	}
	dir, err := resolveConfigDir(opts)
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
	cw := &ConfigWatcher{
		watcher:  w,
		opts:     opts,
		onReload: onReload,
		onError:  onError,
		done:     make(chan struct{}),
	}
	go cw.loop()
	return cw, nil
}

func (cw *ConfigWatcher) loop() {
	defer close(cw.done)
	var timer *time.Timer
	var timerCh <-chan time.Time
	resetDebounce := func() {
		if timer == nil {
			timer = time.NewTimer(watchDebounce)
			timerCh = timer.C
			return
		}
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		timer.Reset(watchDebounce)
	}
	defer func() {
		if timer != nil {
			timer.Stop()
		}
	}()

	for {
		select {
		case ev, ok := <-cw.watcher.Events:
			if !ok {
				return
			}
			base := filepath.Base(ev.Name)
			if base == CoordinatorConfigFilename || base == RunnersConfigFilename {
				resetDebounce()
			}
		case err, ok := <-cw.watcher.Errors:
			if !ok {
				return
			}
			if cw.onError != nil && err != nil {
				cw.onError(err)
			}
		case <-timerCh:
			timerCh = nil
			cw.reload()
		}
	}
}

func (cw *ConfigWatcher) reload() {
	coordCfg, err := LoadCoordinatorConfig(cw.opts)
	if err != nil {
		if cw.onError != nil {
			cw.onError(err)
		}
		return
	}
	runnersCfg, err := LoadRunnersConfig(cw.opts)
	if err != nil {
		if cw.onError != nil {
			cw.onError(err)
		}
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
	cw.once.Do(func() {
		err = cw.watcher.Close()
		<-cw.done
	})
	return err
}
