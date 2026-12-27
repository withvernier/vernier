package runtimeconfig

import (
	"errors"
	"fmt"
	"io"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Server configures remote-server deployment behavior and container-safe runtime defaults.
type Server struct {
	Mode                  string        `yaml:"mode,omitempty" koanf:"mode" json:"mode,omitempty"`
	Listen                string        `yaml:"listen,omitempty" koanf:"listen" json:"listen,omitempty"`
	Port                  int           `yaml:"port,omitempty" koanf:"port" json:"port,omitempty"`
	PublicHost            string        `yaml:"public_host,omitempty" koanf:"public_host" json:"public_host,omitempty"`
	PublicURL             string        `yaml:"public_url,omitempty" koanf:"public_url" json:"public_url,omitempty"`
	UIDir                 string        `yaml:"ui_dir,omitempty" koanf:"ui_dir" json:"ui_dir,omitempty"`
	TrustedProxies        []string      `yaml:"trusted_proxies,omitempty" koanf:"trusted_proxies" json:"trusted_proxies,omitempty"`
	RAGAllowedRoots       []string      `yaml:"rag_allowed_roots,omitempty" koanf:"rag_allowed_roots" json:"rag_allowed_roots,omitempty"`
	RunnerAllowedBinaries []string      `yaml:"runner_allowed_binaries,omitempty" koanf:"runner_allowed_binaries" json:"runner_allowed_binaries,omitempty"`
	MCPAllowedOrigins     []string      `yaml:"mcp_allowed_origins,omitempty" koanf:"mcp_allowed_origins" json:"mcp_allowed_origins,omitempty"`
	DBMaxConns            int           `yaml:"db_max_conns,omitempty" koanf:"db_max_conns" json:"db_max_conns,omitempty"`
	WorktreeGCAge         time.Duration `yaml:"worktree_gc_age,omitempty" koanf:"worktree_gc_age" json:"worktree_gc_age,omitempty"`
	WorktreeGCInterval    time.Duration `yaml:"worktree_gc_interval,omitempty" koanf:"worktree_gc_interval" json:"worktree_gc_interval,omitempty"`
	ContainerMode         bool          `yaml:"container_mode,omitempty" koanf:"container_mode" json:"container_mode,omitempty"`
}

// Auth configures session and identity-provider boundaries for remote deployments.
type Auth struct {
	SessionTTL          time.Duration `yaml:"session_ttl,omitempty" koanf:"session_ttl" json:"session_ttl,omitempty"`
	AllowLocalCookie    *bool         `yaml:"allow_local_cookie,omitempty" koanf:"allow_local_cookie" json:"allow_local_cookie,omitempty"`
	AllowedOAuthIssuers []string      `yaml:"allowed_oauth_issuers,omitempty" koanf:"allowed_oauth_issuers" json:"allowed_oauth_issuers,omitempty"`
	OAuthDefaultRole    string        `yaml:"oauth_default_role,omitempty" koanf:"oauth_default_role" json:"oauth_default_role,omitempty"`
	AdminLogins         []string      `yaml:"admin_logins,omitempty" koanf:"admin_logins" json:"admin_logins,omitempty"`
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
	return isContainerModeWithLookup(nil, os.LookupEnv)
}

func isContainerModeWithLookup(explicit *bool, lookup func(string) (string, bool)) bool {
	if explicit != nil && *explicit {
		return true
	}
	if mode, ok := lookup("VRN_MODE"); ok && strings.EqualFold(strings.TrimSpace(mode), "remote") {
		return true
	}
	if raw, ok := lookup("VRN_CONTAINER_MODE"); ok {
		v, valid := parseEnvBool(raw)
		return valid && v
	}
	return false
}

func parseEnvBool(raw string) (bool, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "yes", "on":
		return true, true
	case "0", "false", "no", "off":
		return false, true
	default:
		return false, false
	}
}

func resolveConfigPath() (path string, explicit bool, err error) {
	return resolveConfigPathWithOptions("", IsContainerMode(), os.LookupEnv)
}

func resolveConfigPathWithOptions(explicitFlagPath string, containerMode bool, lookup func(string) (string, bool)) (path string, explicit bool, err error) {
	if raw := strings.TrimSpace(explicitFlagPath); raw != "" {
		if !filepath.IsAbs(raw) {
			return "", true, errors.New("--config: ожидается абсолютный путь")
		}
		return filepath.Clean(raw), true, nil
	}
	if raw, ok := lookup("VRN_CONFIG_FILE"); ok && strings.TrimSpace(raw) != "" {
		trimmed := strings.TrimSpace(raw)
		if !filepath.IsAbs(trimmed) {
			return "", true, errors.New("VRN_CONFIG_FILE: ожидается абсолютный путь")
		}
		return filepath.Clean(trimmed), true, nil
	}
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) {
		if containerMode {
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
	if s.Port < 0 || s.Port > 65535 {
		return errors.New("server.port: от 0 до 65535")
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
	for _, origin := range s.MCPAllowedOrigins {
		if !validHTTPSOrigin(origin) {
			return fmt.Errorf("server.mcp_allowed_origins: ожидается HTTPS origin без авторизации, запроса и фрагмента: %q", origin)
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
