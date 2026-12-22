package pgops

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

const (
	SupportedSchemaVersion = 1
	BackupManifestVersion  = 1
	BackupManifestFile     = "manifest.json"
	BackupDumpFile         = "dump.sql"
)

// BackupManifest records verifiable metadata for a PostgreSQL backup directory.
type BackupManifest struct {
	Version       int    `json:"version"`
	CreatedAt     string `json:"created_at"`
	SchemaVersion int    `json:"schema_version"`
	DumpFile      string `json:"dump_file"`
	SHA256        string `json:"sha256"`
	SizeBytes     int64  `json:"size_bytes"`
	SanitizedDSN  string `json:"sanitized_dsn"`
	Project       string `json:"project,omitempty"`
}

// BackupCreateOptions configures BackupCreate.
type BackupCreateOptions struct {
	DataDir     string
	OutDir      string
	BackupDir   string
	ArchiveFile string
	DSN         string
}

// BackupCreateResult describes a created backup.
type BackupCreateResult struct {
	Dir      string         `json:"dir,omitempty"`
	File     string         `json:"file,omitempty"`
	Manifest BackupManifest `json:"manifest"`
}

// BackupRestoreOptions configures BackupRestore.
type BackupRestoreOptions struct {
	BackupDir string
	DataDir   string
	DryRun    bool
}

// BackupRestoreResult describes the outcome of BackupRestore.
type BackupRestoreResult struct {
	BackupDir     string         `json:"backup_dir"`
	DataDir       string         `json:"data_dir,omitempty"`
	DryRun        bool           `json:"dry_run"`
	Verified      bool           `json:"verified"`
	Restored      bool           `json:"restored"`
	SchemaVersion int            `json:"schema_version"`
	Manifest      BackupManifest `json:"manifest"`
}

// BackupPruneResult describes kept and removed backup directories.
type BackupPruneResult struct {
	Root    string   `json:"root"`
	Keep    int      `json:"keep"`
	Kept    []string `json:"kept"`
	Removed []string `json:"removed"`
}

var (
	sensitiveParamKeys = map[string]struct{}{
		"password":     {},
		"pass":         {},
		"passwd":       {},
		"pgpassword":   {},
		"token":        {},
		"access_token": {},
		"secret":       {},
		"apikey":       {},
		"api_key":      {},
		"auth":         {},
	}
	kvSecretPattern  = regexp.MustCompile(`(?i)\b(password|pass|passwd|pgpassword|token|access_token|secret|apikey|api_key|auth)\s*=\s*('(?:\\.|[^'])*'|"(?:\\.|[^"])*"|\S+)`)
	sha256HexPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// SanitizeDSN strips passwords and secret query/keyword values from PostgreSQL
// URI and libpq key=value DSN strings before writing them to manifests, logs, or errors.
func SanitizeDSN(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	lower := strings.ToLower(trimmed)
	if strings.HasPrefix(lower, "postgres://") || strings.HasPrefix(lower, "postgresql://") {
		if sanitized, ok := sanitizeURIDSN(trimmed); ok {
			return sanitized
		}
		trimmed = embeddedURICredPattern.ReplaceAllString(trimmed, "$1:***@")
	}
	return kvSecretPattern.ReplaceAllString(trimmed, "$1=***")
}

func sanitizeURIDSN(raw string) (string, bool) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" {
		return "", false
	}
	var out strings.Builder
	out.WriteString(u.Scheme)
	out.WriteString("://")
	if u.User != nil {
		out.WriteString(u.User.Username())
		if _, hasPass := u.User.Password(); hasPass {
			out.WriteString(":***")
		}
		out.WriteByte('@')
	}
	out.WriteString(u.Host)
	out.WriteString(u.EscapedPath())
	if u.RawQuery != "" {
		parts := strings.Split(u.RawQuery, "&")
		for i, part := range parts {
			k, _, hasEq := strings.Cut(part, "=")
			if hasEq {
				if _, secret := sensitiveParamKeys[strings.ToLower(k)]; secret {
					parts[i] = k + "=***"
				}
			}
		}
		out.WriteByte('?')
		out.WriteString(strings.Join(parts, "&"))
	}
	if u.Fragment != "" {
		out.WriteByte('#')
		out.WriteString(u.Fragment)
	}
	return out.String(), true
}

func hasUnsanitizedDSN(dsn string) bool {
	if strings.TrimSpace(dsn) == "" {
		return false
	}
	return SanitizeDSN(dsn) != strings.TrimSpace(dsn)
}

// BinDir locates an installed runtime compatible with an existing data directory.
func BinDir(ctx context.Context, pgData string) (string, error) {
	mode, err := PGModeFromEnv()
	if err != nil {
		return "", err
	}
	res, err := resolvePGBinDir(ctx, pgResolveOptions{
		DataDir:              pgData,
		Mode:                 mode,
		AllowManagedDownload: false,
	})
	if err != nil {
		return "", err
	}
	return res.BinDir, nil
}

func runPGTool(ctx context.Context, bin, name string, stdin io.Reader, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, filepath.Join(bin, name), args...)
	cmd.Env = ToolEnv(bin)
	if stdin != nil {
		cmd.Stdin = stdin
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		return out, fmt.Errorf("%s: %w: %s", name, err, SanitizeDSN(strings.TrimSpace(string(out))))
	}
	return out, nil
}

func validateLocalPGDataDir(dataDir string) (absRoot, pgData string, err error) {
	if strings.TrimSpace(dataDir) == "" {
		return "", "", errors.New("укажите каталог данных -data")
	}
	absRoot, err = filepath.Abs(dataDir)
	if err != nil {
		return "", "", err
	}
	if _, err = os.Stat(filepath.Join(absRoot, "desk.v1")); err != nil {
		return "", "", fmt.Errorf("неизвестный каталог Vernier (%s): отсутствует desk.v1", absRoot)
	}
	pgData = filepath.Join(absRoot, "postgres")
	if _, err = os.Stat(filepath.Join(pgData, "PG_VERSION")); err != nil {
		return "", "", fmt.Errorf("в каталоге %s не найден кластер PostgreSQL", absRoot)
	}
	return absRoot, pgData, nil
}

// EnsureLocalRunning starts the cluster if needed. Its cleanup only stops a server it started.
func EnsureLocalRunning(ctx context.Context, bin, absRoot, pgData string) (stop func(), err error) {
	if _, err := runPGTool(ctx, bin, "pg_ctl", nil, "-D", pgData, "status"); err == nil {
		return func() {}, nil
	}
	if _, err := runPGTool(ctx, bin, "pg_ctl", nil, "-D", pgData, "-l", filepath.Join(absRoot, "postgres.log"), "-w", "start"); err != nil {
		return nil, err
	}
	return func() {
		stopCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_, _ = runPGTool(stopCtx, bin, "pg_ctl", nil, "-D", pgData, "-w", "-m", "fast", "stop")
	}, nil
}

// ConnectLocal opens a connection confined to the local Unix socket.
func ConnectLocal(ctx context.Context, absRoot string) (*pgx.Conn, error) {
	cfg, err := pgx.ParseConfig(LocalDSN)
	if err != nil {
		return nil, err
	}
	cfg.Host = absRoot
	cfg.Fallbacks = nil
	cfg.RuntimeParams = map[string]string{
		"search_path":       "ctx_next,pg_catalog",
		"statement_timeout": "15000",
		"jit":               "off",
	}
	return pgx.ConnectConfig(ctx, cfg)
}

func hashFileSHA256(path string) (string, int64, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return "", 0, err
	}
	if !info.Mode().IsRegular() {
		return "", 0, fmt.Errorf("файл дампа %q должен быть обычным файлом", filepath.Base(path))
	}
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, perm); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}
