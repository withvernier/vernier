package runtimeconfig

import (
	"errors"
	"fmt"
	"io"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Server configures remote-server deployment behavior and container-safe runtime defaults.
type Server struct {
	Mode               string        `yaml:"mode,omitempty"`
	PublicURL          string        `yaml:"public_url,omitempty"`
	TrustedProxies     []string      `yaml:"trusted_proxies,omitempty"`
	DBMaxConns         int           `yaml:"db_max_conns,omitempty"`
	WorktreeGCAge      time.Duration `yaml:"worktree_gc_age,omitempty"`
	WorktreeGCInterval time.Duration `yaml:"worktree_gc_interval,omitempty"`
	ContainerMode      bool          `yaml:"container_mode,omitempty"`
}

// Auth configures session and identity-provider boundaries for remote deployments.
type Auth struct {
	SessionTTL          time.Duration `yaml:"session_ttl,omitempty"`
	AllowLocalCookie    *bool         `yaml:"allow_local_cookie,omitempty"`
	AllowedOAuthIssuers []string      `yaml:"allowed_oauth_issuers,omitempty"`
}

// RemoteMode reports whether the effective server mode is remote.
func (c Config) RemoteMode() bool {
	return strings.EqualFold(strings.TrimSpace(c.Server.Mode), "remote")
}

// IsRemoteMode reports whether VRN_MODE is explicitly set to "remote".
func IsRemoteMode() bool {
	return strings.EqualFold(strings.TrimSpace(os.Getenv("VRN_MODE")), "remote")
}

// IsContainerMode reports whether container-friendly permission checks are enabled
// via VRN_CONTAINER_MODE=1/true/yes or VRN_MODE=remote.
func IsContainerMode() bool {
	if IsRemoteMode() {
		return true
	}
	v, ok := parseEnvBool(os.Getenv("VRN_CONTAINER_MODE"))
	return ok && v
}

func parseEnvBool(raw string) (bool, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "yes":
		return true, true
	case "0", "false", "no":
		return false, true
	default:
		return false, false
	}
}

func resolveConfigPath() (path string, explicit bool, err error) {
	if raw := strings.TrimSpace(os.Getenv("VRN_CONFIG_FILE")); raw != "" {
		if !filepath.IsAbs(raw) {
			return "", true, errors.New("VRN_CONFIG_FILE: ожидается абсолютный путь")
		}
		return filepath.Clean(raw), true, nil
	}
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) {
		if IsContainerMode() {
			return "", false, nil
		}
		return "", false, errors.New("нет абсолютного домашнего каталога для runtime.yaml")
	}
	return filepath.Join(home, ".vernier", "runtime.yaml"), false, nil
}

// readContainerConfig allows Kubernetes ConfigMap/Secret symlinks and fsGroup permissions
// (such as 0770/2770 dirs and 0440/0640/0644 files) while still rejecting world-writable paths.
func readContainerConfig(path string, required bool) ([]byte, error) {
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		if required {
			return nil, err
		}
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	dirInfo, err := os.Stat(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || !dirInfo.IsDir() {
		return nil, errors.New("ожидается обычный файл конфигурации в каталоге")
	}
	if info.Mode().Perm()&0002 != 0 || dirInfo.Mode().Perm()&0002 != 0 {
		return nil, errors.New("файл конфигурации и его каталог не должны быть доступны на запись всем")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	const limit = 256 << 10
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if len(data) > limit {
		return nil, errors.New("размер превышает 256 КиБ")
	}
	return data, err
}

func envServerOverrides(c *Config) error {
	if raw, ok := os.LookupEnv("VRN_MODE"); ok {
		c.Server.Mode = strings.ToLower(strings.TrimSpace(raw))
		c.Sources["server.mode"] = "VRN_MODE"
	}
	if raw, ok := os.LookupEnv("VRN_PUBLIC_URL"); ok {
		c.Server.PublicURL = strings.TrimSpace(raw)
		c.Sources["server.public_url"] = "VRN_PUBLIC_URL"
	}
	if raw, ok := os.LookupEnv("VRN_CONTAINER_MODE"); ok {
		v, valid := parseEnvBool(raw)
		if !valid {
			return errors.New("VRN_CONTAINER_MODE: ожидается 1/0 или true/false")
		}
		c.Server.ContainerMode = v
		c.Sources["server.container_mode"] = "VRN_CONTAINER_MODE"
	}
	if raw, ok := os.LookupEnv("VRN_TRUSTED_PROXIES"); ok {
		c.Server.TrustedProxies = splitCSV(raw)
		c.Sources["server.trusted_proxies"] = "VRN_TRUSTED_PROXIES"
	}
	if raw, ok := os.LookupEnv("VRN_DB_MAX_CONNS"); ok && strings.TrimSpace(raw) != "" {
		n, err := strconv.Atoi(strings.TrimSpace(raw))
		if err != nil {
			return errors.New("VRN_DB_MAX_CONNS: ожидается целое число")
		}
		c.Server.DBMaxConns = n
		c.Sources["server.db_max_conns"] = "VRN_DB_MAX_CONNS"
	}
	if raw, ok := os.LookupEnv("VRN_AUTH_SESSION_TTL"); ok && strings.TrimSpace(raw) != "" {
		d, err := time.ParseDuration(strings.TrimSpace(raw))
		if err != nil {
			return errors.New("VRN_AUTH_SESSION_TTL: ожидается длительность с единицей времени")
		}
		c.Auth.SessionTTL = d
		c.Sources["auth.session_ttl"] = "VRN_AUTH_SESSION_TTL"
	}
	return nil
}

func splitCSV(raw string) []string {
	var out []string
	for part := range strings.SplitSeq(raw, ",") {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func checkServer(s Server) error {
	mode := strings.ToLower(strings.TrimSpace(s.Mode))
	if mode != "" && mode != "local" && mode != "remote" {
		return errors.New("server.mode: ожидается local или remote")
	}
	if s.PublicURL != "" {
		if err := validatePublicURL(s.PublicURL, mode == "remote"); err != nil {
			return err
		}
	}
	for _, entry := range s.TrustedProxies {
		if !validProxyEntry(entry) {
			return fmt.Errorf("server.trusted_proxies: некорректный IP или CIDR %q", entry)
		}
	}
	if s.DBMaxConns != 0 && (s.DBMaxConns < 1 || s.DBMaxConns > 256) {
		return errors.New("server.db_max_conns: от 1 до 256")
	}
	if s.WorktreeGCAge != 0 && (s.WorktreeGCAge < time.Minute || s.WorktreeGCAge > 365*24*time.Hour) {
		return errors.New("server.worktree_gc_age: от 1m до 8760h")
	}
	if s.WorktreeGCInterval != 0 && (s.WorktreeGCInterval < time.Minute || s.WorktreeGCInterval > 7*24*time.Hour) {
		return errors.New("server.worktree_gc_interval: от 1m до 168h")
	}
	return nil
}

func checkAuth(a Auth) error {
	if a.SessionTTL != 0 && (a.SessionTTL < 5*time.Minute || a.SessionTTL > 90*24*time.Hour) {
		return errors.New("auth.session_ttl: от 5m до 2160h")
	}
	for _, issuer := range a.AllowedOAuthIssuers {
		if !validHTTPSOrigin(issuer) {
			return fmt.Errorf("auth.allowed_oauth_issuers: ожидается HTTPS URL без авторизации, запроса и фрагмента: %q", issuer)
		}
	}
	return nil
}

func validatePublicURL(raw string, remote bool) error {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || u.ForceQuery || u.RawQuery != "" || u.Fragment != "" || strings.Contains(raw, "#") {
		return errors.New("server.public_url: ожидается корректный URL без авторизации, запроса и фрагмента")
	}
	if u.Scheme != "https" && u.Scheme != "http" {
		return errors.New("server.public_url: поддерживаются только схемы http и https")
	}
	if remote && u.Scheme != "https" {
		return errors.New("server.public_url: в режиме remote требуется схема https")
	}
	return nil
}

func validHTTPSOrigin(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.ForceQuery || u.RawQuery != "" || u.Fragment != "" || strings.Contains(raw, "#") {
		return false
	}
	return true
}

func validProxyEntry(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return false
	}
	if _, err := netip.ParsePrefix(trimmed); err == nil {
		return true
	}
	_, err := netip.ParseAddr(trimmed)
	return err == nil
}
