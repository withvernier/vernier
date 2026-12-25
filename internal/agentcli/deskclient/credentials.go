package deskclient

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"gopkg.in/yaml.v3"
)

// ProfileConfig describes a named remote Vernier server profile stored in config.yaml.
type ProfileConfig struct {
	URL     string `yaml:"url" json:"url"`
	Project string `yaml:"project,omitempty" json:"project,omitempty"`
	CACert  string `yaml:"ca_cert,omitempty" json:"ca_cert,omitempty"`
}

// CLIConfig is the persisted CLI configuration stored in ~/.config/vernier/config.yaml.
type CLIConfig struct {
	CurrentProfile string                   `yaml:"current_profile,omitempty" json:"current_profile,omitempty"`
	Profiles       map[string]ProfileConfig `yaml:"profiles,omitempty" json:"profiles,omitempty"`
}

// HostCredential stores the bearer token for a single remote host in credentials.json.
type HostCredential struct {
	Token     string `json:"token"`
	Actor     string `json:"actor,omitempty"`
	UpdatedAt string `json:"updated_at,omitempty"`
}

// CredentialsFile is the persisted credential map stored in ~/.config/vernier/credentials.json (0600).
type CredentialsFile struct {
	Hosts map[string]HostCredential `json:"hosts"`
}

// ConfigDir returns the directory for CLI configuration and credentials.
// Precedence: VRN_CONFIG_DIR -> $XDG_CONFIG_HOME/vernier -> ~/.config/vernier.
func ConfigDir() string {
	if override := strings.TrimSpace(os.Getenv("VRN_CONFIG_DIR")); override != "" {
		return filepath.Clean(override)
	}
	if xdg := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")); xdg != "" {
		return filepath.Join(filepath.Clean(xdg), "vernier")
	}
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return ""
	}
	return filepath.Join(home, ".config", "vernier")
}

// ConfigPath returns the path to config.yaml.
func ConfigPath() string {
	dir := ConfigDir()
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, "config.yaml")
}

// CredentialsPath returns the path to credentials.json.
func CredentialsPath() string {
	dir := ConfigDir()
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, "credentials.json")
}

// NormalizeCredentialHost extracts a canonical lowercase host[:port] key for credentials.json,
// stripping default ports (:443 for https, :80 for http).
func NormalizeCredentialHost(rawURL string) (string, error) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return "", errors.New("пустой адрес сервера")
	}
	if !strings.Contains(trimmed, "://") {
		trimmed = "https://" + trimmed
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return "", fmt.Errorf("некорректный URL сервера %q: %w", rawURL, err)
	}
	scheme := strings.ToLower(strings.TrimSpace(u.Scheme))
	if scheme != "http" && scheme != "https" {
		return "", fmt.Errorf("поддерживаются только схемы http и https: %q", rawURL)
	}
	hostname := strings.ToLower(strings.TrimSpace(u.Hostname()))
	if hostname == "" {
		return "", fmt.Errorf("в URL отсутствует хост: %q", rawURL)
	}
	port := strings.TrimSpace(u.Port())
	if (scheme == "https" && port == "443") || (scheme == "http" && port == "80") {
		port = ""
	}
	if port != "" {
		return net.JoinHostPort(hostname, port), nil
	}
	if strings.Contains(hostname, ":") {
		return "[" + hostname + "]", nil
	}
	return hostname, nil
}

// LoadCLIConfig reads ~/.config/vernier/config.yaml; a missing file returns an empty config.
func LoadCLIConfig() (CLIConfig, error) {
	path := ConfigPath()
	if path == "" {
		return CLIConfig{}, nil
	}
	return LoadCLIConfigFrom(path)
}

// LoadCLIConfigFrom reads a CLI config file from path.
func LoadCLIConfigFrom(path string) (CLIConfig, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return CLIConfig{}, nil
	}
	if err != nil {
		return CLIConfig{}, err
	}
	var cfg CLIConfig
	if len(strings.TrimSpace(string(raw))) == 0 {
		return cfg, nil
	}
	if err := yaml.Unmarshal(raw, &cfg); err != nil {
		return CLIConfig{}, fmt.Errorf("разбор %s: %w", path, err)
	}
	return cfg, nil
}

// SaveCLIConfig persists config.yaml with directory mode 0700 and file mode 0600.
func SaveCLIConfig(cfg CLIConfig) error {
	path := ConfigPath()
	if path == "" {
		return errors.New("не удалось определить каталог конфигурации Vernier")
	}
	return SaveCLIConfigTo(path, cfg)
}

// SaveCLIConfigTo writes config.yaml atomically to path.
func SaveCLIConfigTo(path string, cfg CLIConfig) error {
	raw, err := yaml.Marshal(&cfg)
	if err != nil {
		return err
	}
	return writePrivateConfigFile(path, raw)
}

// UpsertProfile saves or updates a named profile in config.yaml and optionally marks it current.
func UpsertProfile(name string, p ProfileConfig, setCurrent bool) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return errors.New("имя профиля не может быть пустым")
	}
	cfg, err := LoadCLIConfig()
	if err != nil {
		return err
	}
	if cfg.Profiles == nil {
		cfg.Profiles = map[string]ProfileConfig{}
	}
	cfg.Profiles[name] = p
	if setCurrent {
		cfg.CurrentProfile = name
	}
	return SaveCLIConfig(cfg)
}

// ClearCurrentProfileIfMatches clears current_profile in config.yaml when it points to hostURL.
func ClearCurrentProfileIfMatches(hostURL string) error {
	targetHost, err := NormalizeCredentialHost(hostURL)
	if err != nil {
		return nil
	}
	cfg, err := LoadCLIConfig()
	if err != nil || cfg.CurrentProfile == "" {
		return err
	}
	prof, ok := cfg.Profiles[cfg.CurrentProfile]
	if !ok {
		return nil
	}
	profHost, err := NormalizeCredentialHost(prof.URL)
	if err != nil || !strings.EqualFold(profHost, targetHost) {
		return nil
	}
	cfg.CurrentProfile = ""
	return SaveCLIConfig(cfg)
}

// LoadCredentials reads ~/.config/vernier/credentials.json; missing file returns an empty store.
func LoadCredentials() (CredentialsFile, error) {
	path := CredentialsPath()
	if path == "" {
		return CredentialsFile{Hosts: map[string]HostCredential{}}, nil
	}
	return LoadCredentialsFrom(path)
}

// LoadCredentialsFrom reads a credentials.json store from path.
func LoadCredentialsFrom(path string) (CredentialsFile, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return CredentialsFile{Hosts: map[string]HostCredential{}}, nil
	}
	if err != nil {
		return CredentialsFile{}, err
	}
	var store CredentialsFile
	if len(strings.TrimSpace(string(raw))) > 0 {
		if err := json.Unmarshal(raw, &store); err != nil {
			return CredentialsFile{}, fmt.Errorf("разбор %s: %w", path, err)
		}
	}
	if store.Hosts == nil {
		store.Hosts = map[string]HostCredential{}
	}
	return store, nil
}

// SaveCredentials persists credentials.json with strict 0700 directory and 0600 file permissions.
func SaveCredentials(store CredentialsFile) error {
	path := CredentialsPath()
	if path == "" {
		return errors.New("не удалось определить каталог конфигурации Vernier")
	}
	return SaveCredentialsTo(path, store)
}

// SaveCredentialsTo writes credentials.json atomically to path with 0700/0600 permissions.
func SaveCredentialsTo(path string, store CredentialsFile) error {
	if store.Hosts == nil {
		store.Hosts = map[string]HostCredential{}
	}
	raw, err := json.MarshalIndent(&store, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	return writePrivateConfigFile(path, raw)
}

// SaveHostToken stores a bearer token for rawURL's normalized host in credentials.json.
func SaveHostToken(rawURL, token, actor string) error {
	host, err := NormalizeCredentialHost(rawURL)
	if err != nil {
		return err
	}
	tok := strings.TrimSpace(token)
	if tok == "" {
		return errors.New("токен не может быть пустым")
	}
	store, err := LoadCredentials()
	if err != nil {
		return err
	}
	store.Hosts[host] = HostCredential{
		Token:     tok,
		Actor:     strings.TrimSpace(actor),
		UpdatedAt: time.Now().UTC().Format(time.RFC3339),
	}
	return SaveCredentials(store)
}

// DeleteHostToken removes the stored bearer token for rawURL's normalized host.
func DeleteHostToken(rawURL string) (bool, error) {
	host, err := NormalizeCredentialHost(rawURL)
	if err != nil {
		return false, err
	}
	store, err := LoadCredentials()
	if err != nil {
		return false, err
	}
	if _, exists := store.Hosts[host]; !exists {
		return false, nil
	}
	delete(store.Hosts, host)
	if err := SaveCredentials(store); err != nil {
		return false, err
	}
	return true, nil
}

// LookupHostToken looks up a stored token for rawURL in credentials.json.
func LookupHostToken(rawURL string) string {
	host, err := NormalizeCredentialHost(rawURL)
	if err != nil {
		return ""
	}
	store, err := LoadCredentials()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(store.Hosts[host].Token)
}

// ResolveBearerToken resolves the bearer token using the strict priority:
// explicit flag -> VRN_TOKEN -> credentials.json (by host) -> local operator.token (local operator only).
func ResolveBearerToken(explicitToken, rawURL, actor string, remote bool) string {
	return resolveBearerToken(explicitToken, rawURL, actor, remote, OperatorBearerTokenLoader)
}

// A resolved target must never trigger a second lookup by cwd. That could
// supply another project's token for an explicitly selected port.
func localBearerToken(explicitToken, rawURL, actor, dataDir string) string {
	return resolveBearerToken(explicitToken, rawURL, actor, false, func() string {
		return operatorTokenForDir(dataDir)
	})
}

func resolveBearerToken(explicitToken, rawURL, actor string, remote bool, loadOperator func() string) string {
	if tok := strings.TrimSpace(explicitToken); tok != "" {
		return tok
	}
	if envTok := strings.TrimSpace(os.Getenv("VRN_TOKEN")); envTok != "" {
		return envTok
	}
	if rawURL != "" {
		if tok := LookupHostToken(rawURL); tok != "" {
			return tok
		}
	}
	if remote || actor != "operator" {
		return ""
	}
	if tok := strings.TrimSpace(os.Getenv("VRN_OPERATOR_TOKEN")); len(tok) >= 16 {
		return tok
	}
	if loadOperator != nil {
		return strings.TrimSpace(loadOperator())
	}
	return ""
}

// LocalOperatorToken supports callers without a Client. A project record with
// a missing or invalid token must never borrow another project's credentials.
func LocalOperatorToken() string {
	if tok := strings.TrimSpace(os.Getenv("VRN_OPERATOR_TOKEN")); len(tok) >= 16 {
		return tok
	}
	active, _ := currentActiveTarget()
	active.Actor = "operator"
	rec, _, err := resolveLocalAddress(active.options(), nil)
	if err != nil && !errors.Is(err, ErrNoLiveDesk) {
		return ""
	}
	return operatorTokenForDir(rec.DataDir)
}

func operatorTokenForDir(dataDir string) string {
	if dataDir != "" {
		return projectOperatorToken(dataDir)
	}
	if dir := strings.TrimSpace(os.Getenv("VRN_DATA_DIR")); dir != "" {
		return operatorTokenFile(dir)
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		for _, name := range []string{".vernier", ".vernier-demo"} {
			if tok := operatorTokenFile(filepath.Join(home, name)); tok != "" {
				return tok
			}
		}
	}
	return ""
}

func projectOperatorToken(dir string) string {
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) || filepath.Clean(dir) != dir {
		return ""
	}
	base := filepath.Join(home, ".vernier")
	rel, err := filepath.Rel(base, dir)
	if err != nil || !filepath.IsLocal(rel) || !privateDir(dir) {
		return ""
	}
	for cur := dir; cur != filepath.Clean(home); cur = filepath.Dir(cur) {
		if info, err := os.Lstat(cur); err != nil || !info.IsDir() || !owned(info) || info.Mode().Perm()&0022 != 0 {
			return ""
		}
	}
	return operatorTokenFile(dir)
}

func operatorTokenFile(dir string) string {
	// Legacy VRN_DATA_DIR may be readable by others. Only the owner may
	// write the directory, and the token file itself must still be private.
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || !owned(info) || info.Mode().Perm()&0022 != 0 {
		return ""
	}
	tok := strings.TrimSpace(string(readPrivateFile(filepath.Join(dir, "operator.token"))))
	if len(tok) < 32 || strings.ContainsAny(tok, "\r\n") {
		return ""
	}
	return tok
}

func owned(info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && int(stat.Uid) == os.Geteuid() && (info.IsDir() || stat.Nlink == 1)
}

// Runtime addresses and project credentials must be private and outside any
// checkout. Walk real ancestors too, including linked worktree .git files.
func privateDir(dir string) bool {
	if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir {
		return false
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || !owned(info) || info.Mode().Perm() != 0700 {
		return false
	}
	cur, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return false
	}
	for {
		if _, err := os.Lstat(filepath.Join(cur, ".git")); !errors.Is(err, os.ErrNotExist) {
			return false
		}
		if filepath.Dir(cur) == cur {
			return true
		}
		cur = filepath.Dir(cur)
	}
}

func readPrivateFile(path string) []byte {
	const limit = 64 << 10
	valid := func(info os.FileInfo) bool {
		return info.Mode().IsRegular() && info.Mode().Perm() == 0600 && owned(info) && info.Size() <= limit
	}
	before, err := os.Lstat(path)
	if err != nil || !valid(before) {
		return nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !os.SameFile(info, before) || !valid(info) {
		return nil
	}
	raw, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || len(raw) > limit {
		return nil
	}
	return raw
}

func writePrivateConfigFile(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".vrn-cfg-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		return err
	}
	cleanup = false
	return nil
}
