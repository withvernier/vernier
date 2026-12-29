package pgops

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"

	"vernier/internal/runtimeconfig"
)

const (
	DefaultLocalDBMaxConns    = 16
	DefaultExternalDBMaxConns = 20
	MinDBMaxConns             = 1
	MaxLocalDBMaxConns        = 64
	MaxExternalDBMaxConns     = 256
	MinExternalPGMajor        = defaultPGMajor
)

var embeddedURICredPattern = regexp.MustCompile(`(?i)(postgres(?:ql)?://[^/\s:@]+):([^@\s/]+)@`)

// ExternalDBOptions configures connecting Desk to an externally managed PostgreSQL 17+ server.
type ExternalDBOptions struct {
	DatabaseURL        string
	MaxConns           int
	StatementTimeoutMS int
	AllowInsecureTLS   bool
	RemoteMode         bool
}

// ExternalDBOptionsFromConfig builds ExternalDBOptions from a validated runtimeconfig.Database subconfig.
func ExternalDBOptionsFromConfig(cfg runtimeconfig.Database, remoteMode bool) ExternalDBOptions {
	return ExternalDBOptions{
		DatabaseURL:        strings.TrimSpace(cfg.URL),
		MaxConns:           cfg.MaxConns,
		StatementTimeoutMS: cfg.StatementTimeoutMS,
		AllowInsecureTLS:   cfg.AllowInsecureTLS,
		RemoteMode:         remoteMode,
	}
}

func loadRuntimeConfig() (runtimeconfig.Config, error) {
	if snap := runtimeconfig.CurrentSnapshot(); snap != nil {
		return snap.Config, nil
	}
	return runtimeconfig.Load()
}

func loadDatabaseConfig() runtimeconfig.Database {
	cfg, err := loadRuntimeConfig()
	if err != nil {
		return runtimeconfig.Defaults().Database
	}
	return cfg.Database
}

// ResolveDatabaseURLFromConfig returns explicit DSN or cfg.URL from runtimeconfig.Database.
func ResolveDatabaseURLFromConfig(explicit string, cfg runtimeconfig.Database) string {
	if trimmed := strings.TrimSpace(explicit); trimmed != "" {
		return trimmed
	}
	return strings.TrimSpace(cfg.URL)
}

// ResolveDatabaseURL returns the first non-empty external DSN from explicit options
// or the runtimeconfig Database subconfig (which resolves VRN_DATABASE_URL / DATABASE_URL).
func ResolveDatabaseURL(explicit string) string {
	if trimmed := strings.TrimSpace(explicit); trimmed != "" {
		return trimmed
	}
	return ResolveDatabaseURLFromConfig("", loadDatabaseConfig())
}

// ResolveDBMaxConnsFromConfig resolves and validates the connection pool limit from explicit or runtimeconfig.Database.
func ResolveDBMaxConnsFromConfig(explicit int, cfg runtimeconfig.Database, external bool) (int32, error) {
	def := DefaultLocalDBMaxConns
	maxAllowed := MaxLocalDBMaxConns
	if external {
		def = DefaultExternalDBMaxConns
		maxAllowed = MaxExternalDBMaxConns
	}
	if explicit != 0 {
		if explicit < MinDBMaxConns || explicit > maxAllowed {
			return 0, fmt.Errorf("database.max_conns: ожидается от %d до %d, получено %d", MinDBMaxConns, maxAllowed, explicit)
		}
		return int32(explicit), nil
	}
	if cfg.MaxConns != 0 {
		if cfg.MaxConns < MinDBMaxConns || cfg.MaxConns > maxAllowed {
			return 0, fmt.Errorf("database.max_conns: ожидается от %d до %d, получено %d", MinDBMaxConns, maxAllowed, cfg.MaxConns)
		}
		return int32(cfg.MaxConns), nil
	}
	return int32(def), nil
}

// ResolveDBMaxConns resolves the connection pool limit for local or external PostgreSQL.
func ResolveDBMaxConns(explicit int, external bool) int32 {
	def := DefaultLocalDBMaxConns
	maxAllowed := MaxLocalDBMaxConns
	if external {
		def = DefaultExternalDBMaxConns
		maxAllowed = MaxExternalDBMaxConns
	}
	if explicit >= MinDBMaxConns && explicit <= maxAllowed {
		return int32(explicit)
	}
	if v := loadDatabaseConfig().MaxConns; v >= MinDBMaxConns && v <= maxAllowed {
		return int32(v)
	}
	return int32(def)
}

// SanitizeLogMessage scrubs DSN credentials and secret key=value tokens from arbitrary log or error text.
func SanitizeLogMessage(msg, rawDSN string) string {
	out := embeddedURICredPattern.ReplaceAllString(msg, "$1:***@")
	out = kvSecretPattern.ReplaceAllString(out, "$1=***")
	if raw := strings.TrimSpace(rawDSN); raw != "" {
		if sanitized := SanitizeDSN(raw); sanitized != raw {
			out = strings.ReplaceAll(out, raw, sanitized)
		}
		if pass := extractDSNPassword(raw); pass != "" {
			out = strings.ReplaceAll(out, pass, "***")
		}
	}
	return out
}

func extractDSNPassword(raw string) string {
	lower := strings.ToLower(raw)
	if strings.HasPrefix(lower, "postgres://") || strings.HasPrefix(lower, "postgresql://") {
		if u, err := url.Parse(raw); err == nil {
			if u.User != nil {
				if pass, ok := u.User.Password(); ok && pass != "" {
					return pass
				}
			}
			for k, vals := range u.Query() {
				if _, secret := sensitiveParamKeys[strings.ToLower(k)]; secret && len(vals) > 0 && vals[0] != "" {
					return vals[0]
				}
			}
		}
	}
	return ""
}

// BuildExternalPoolConfig parses an external PostgreSQL DSN and applies Vernier's runtime parameters and pool sizing.
func BuildExternalPoolConfig(opts ExternalDBOptions) (*pgxpool.Config, error) {
	dsn := strings.TrimSpace(opts.DatabaseURL)
	if dsn == "" {
		return nil, errors.New("external PostgreSQL DSN is empty")
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, fmt.Errorf("некорректный DATABASE_URL (%s): %s", SanitizeDSN(dsn), SanitizeLogMessage(err.Error(), dsn))
	}
	if err := validateExternalPGTLS(dsn, cfg, opts); err != nil {
		return nil, err
	}
	if cfg.ConnConfig.RuntimeParams == nil {
		cfg.ConnConfig.RuntimeParams = map[string]string{}
	}
	cfg.ConnConfig.RuntimeParams["search_path"] = "ctx_next,pg_catalog"
	cfg.ConnConfig.RuntimeParams["jit"] = "off"
	if opts.StatementTimeoutMS > 0 {
		if _, exists := cfg.ConnConfig.RuntimeParams["statement_timeout"]; !exists {
			cfg.ConnConfig.RuntimeParams["statement_timeout"] = strconv.Itoa(opts.StatementTimeoutMS)
		}
	}
	maxConns, err := ResolveDBMaxConnsFromConfig(opts.MaxConns, loadDatabaseConfig(), true)
	if err != nil {
		return nil, err
	}
	cfg.MaxConns = maxConns
	return cfg, nil
}

func validateExternalPGTLS(dsn string, cfg *pgxpool.Config, opts ExternalDBOptions) error {
	if !opts.RemoteMode && !runtimeconfig.IsRemoteMode() {
		return nil
	}
	if cfg == nil || cfg.ConnConfig == nil || !hasNonLoopbackPGTarget(cfg) {
		return nil
	}
	if cfg.ConnConfig.TLSConfig != nil && !hasSSLModeDisable(dsn) {
		return nil
	}
	if opts.AllowInsecureTLS || loadDatabaseConfig().AllowInsecureTLS {
		return nil
	}
	return fmt.Errorf("в режиме remote запрещён sslmode=disable для внешнего PostgreSQL (%s); используйте sslmode=require/verify-full или database.allow_insecure_tls", SanitizeDSN(dsn))
}

func hasNonLoopbackPGTarget(cfg *pgxpool.Config) bool {
	if !isLoopbackOrLocalPGHost(cfg.ConnConfig.Host) {
		return true
	}
	for _, fb := range cfg.ConnConfig.Fallbacks {
		if fb != nil && !isLoopbackOrLocalPGHost(fb.Host) {
			return true
		}
	}
	return false
}

func isLoopbackOrLocalPGHost(host string) bool {
	h := strings.ToLower(strings.Trim(strings.TrimSpace(host), "[]"))
	if h == "" || h == "localhost" || strings.HasPrefix(h, "/") {
		return true
	}
	addr, err := netip.ParseAddr(h)
	return err == nil && addr.Unmap().IsLoopback()
}

func hasSSLModeDisable(dsn string) bool {
	lower := strings.ToLower(strings.TrimSpace(dsn))
	if strings.HasPrefix(lower, "postgres://") || strings.HasPrefix(lower, "postgresql://") {
		if u, err := url.Parse(dsn); err == nil {
			for k, vals := range u.Query() {
				if strings.EqualFold(k, "sslmode") && len(vals) > 0 && strings.EqualFold(strings.TrimSpace(vals[0]), "disable") {
					return true
				}
			}
		}
		return false
	}
	for _, field := range strings.Fields(dsn) {
		k, v, ok := strings.Cut(field, "=")
		if ok && strings.EqualFold(strings.TrimSpace(k), "sslmode") {
			v = strings.Trim(strings.TrimSpace(v), `"'`)
			if strings.EqualFold(v, "disable") {
				return true
			}
		}
	}
	return false
}

// ParseServerVersionNum converts PostgreSQL server_version_num (e.g. "170004") to its major version (17).
func ParseServerVersionNum(raw string) (int, error) {
	trimmed := strings.TrimSpace(raw)
	num, err := strconv.Atoi(trimmed)
	if err != nil || num < 100000 {
		return 0, fmt.Errorf("некорректный server_version_num PostgreSQL: %q", trimmed)
	}
	return num / 10000, nil
}

// VerifyPGMajorVersion queries the connected PostgreSQL server and enforces major >= minMajor.
func VerifyPGMajorVersion(ctx context.Context, pool *pgxpool.Pool, minMajor int) (int, error) {
	if pool == nil {
		return 0, errors.New("пул подключений PostgreSQL не инициализирован")
	}
	var raw string
	if err := pool.QueryRow(ctx, "SHOW server_version_num").Scan(&raw); err != nil {
		return 0, err
	}
	major, err := ParseServerVersionNum(raw)
	if err != nil {
		return 0, err
	}
	if major < minMajor {
		return major, fmt.Errorf("внешний PostgreSQL имеет версию %d, требуется PostgreSQL %d+", major, minMajor)
	}
	return major, nil
}

// ConnectExternalPool opens a pgxpool against an external PostgreSQL 17+ server and verifies its version.
func ConnectExternalPool(ctx context.Context, opts ExternalDBOptions) (*pgxpool.Pool, int, error) {
	cfg, err := BuildExternalPoolConfig(opts)
	if err != nil {
		return nil, 0, err
	}
	sanitized := SanitizeDSN(opts.DatabaseURL)
	slog.Info(fmt.Sprintf("PostgreSQL runtime: external (%s, max_conns=%d)", sanitized, cfg.MaxConns))
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, 0, fmt.Errorf("подключение к внешнему PostgreSQL (%s): %s", sanitized, SanitizeLogMessage(err.Error(), opts.DatabaseURL))
	}
	major, err := VerifyPGMajorVersion(ctx, pool, MinExternalPGMajor)
	if err != nil {
		pool.Close()
		return nil, 0, fmt.Errorf("проверка внешнего PostgreSQL (%s): %s", sanitized, SanitizeLogMessage(err.Error(), opts.DatabaseURL))
	}
	return pool, major, nil
}
