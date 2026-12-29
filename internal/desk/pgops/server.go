// Package pgops manages local PostgreSQL runtimes, crash recovery and backups.
package pgops

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// Server is a resolved local cluster. The caller owns the data root lock.
type Server struct {
	PGResolution
	Root string
}

// ResolveServer selects a compatible runtime without starting a process.
func ResolveServer(ctx context.Context, root string, project bool) (Server, error) {
	mode, err := PGModeFromEnv()
	if err != nil {
		return Server{}, err
	}
	res, err := resolvePGBinDir(ctx, pgResolveOptions{
		DataDir:              filepath.Join(root, "postgres"),
		Mode:                 mode,
		AllowManagedDownload: !project || mode == PGModeManaged || pgAutoDownloadFromEnv(),
	})
	if err != nil {
		return Server{}, err
	}
	return Server{PGResolution: res, Root: root}, nil
}

// InitLocal creates a private test cluster. Only disposable templates may skip fsync.
func InitLocal(ctx context.Context, bin, data string, noSync bool) error {
	args := initArgs(data)
	if noSync {
		args = append(args, "--nosync")
	}
	_, err := runPGTool(ctx, bin, "initdb", nil, args...)
	return err
}

func initArgs(data string) []string {
	return []string{"-D", data, "--no-locale", "-E", "UTF8", "-A", "trust", "-U", localPGUser}
}

func (s Server) control(name string, args ...string) error {
	return s.controlContext(context.Background(), name, args...)
}

func (s Server) controlContext(parent context.Context, name string, args ...string) error {
	ctx, stop := context.WithTimeout(parent, 45*time.Second)
	defer stop()
	cmd := exec.CommandContext(ctx, filepath.Join(s.BinDir, name), args...)
	cmd.Env = ToolEnv(s.BinDir)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s: %w\n%s", name, err, out)
	}
	return nil
}

// Stop waits for a fast shutdown before Desk releases its lock.
func (s Server) Stop() error {
	return s.control("pg_ctl", "-D", filepath.Join(s.Root, "postgres"), "-w", "-m", "fast", "stop")
}

// Start initializes or reopens the cluster while preserving Desk's durable writes.
func (s Server) Start(writeDurable func(string, []byte, os.FileMode) error, logNonFatal func(string, error, ...error)) error {
	return s.StartContext(context.Background(), writeDurable, logNonFatal)
}

// StartContext initializes or reopens the cluster using the caller's context for pg_ctl/initdb cancellation.
func (s Server) StartContext(ctx context.Context, writeDurable func(string, []byte, os.FileMode) error, logNonFatal func(string, error, ...error)) error {
	root := s.Root
	data := filepath.Join(root, "postgres")
	if _, err := os.Stat(filepath.Join(data, "PG_VERSION")); errors.Is(err, os.ErrNotExist) {
		if err = s.controlContext(ctx, "initdb", initArgs(data)...); err != nil {
			return err
		}
		confPath := filepath.Join(data, "postgresql.conf")
		rawConf, err := os.ReadFile(confPath)
		if err != nil {
			return err
		}
		extra := InitExtraConf(root, runtime.GOOS)
		if err = writeDurable(confPath, append(rawConf, []byte(extra)...), 0600); err != nil {
			return err
		}
		if err = writeDurable(filepath.Join(root, "desk.v1"), []byte("vernier"), 0600); err != nil {
			return err
		}
	}
	if _, err := os.Stat(filepath.Join(root, "desk.v1")); err != nil {
		return errors.New("неизвестный каталог PostgreSQL")
	}
	if err := SyncRuntimeConf(filepath.Join(data, "postgresql.conf"), root, runtime.GOOS, writeDurable); err != nil {
		return err
	}
	pgRunning := s.controlContext(ctx, "pg_ctl", "-D", data, "status") == nil && isSocketReachable(root, logNonFatal)
	if !pgRunning {
		if _, err := cleanupStalePostgresLocks(data, root); err != nil {
			slog.Warn(fmt.Sprintf("crash recovery: stale postgres lock cleanup warning: %v", err))
		}
		if err := s.controlContext(ctx, "pg_ctl", "-D", data, "-l", filepath.Join(root, "postgres.log"), "-w", "start"); err != nil {
			return err
		}
	}
	return nil
}

const (
	// DefaultLocalPGMaxConnections is the connection cap configured for managed local PostgreSQL clusters.
	DefaultLocalPGMaxConnections = 80
	// DefaultLocalPGSharedBuffers is the shared buffer pool size configured for managed local PostgreSQL clusters.
	DefaultLocalPGSharedBuffers = "256MB"
	// DefaultLocalPGEffectiveCacheSize is the planner cache size estimate for managed local PostgreSQL clusters.
	DefaultLocalPGEffectiveCacheSize = "1GB"
	// DefaultLocalPGWorkMem is the per-operation sort/hash memory budget for managed local PostgreSQL clusters.
	DefaultLocalPGWorkMem = "16MB"
	// DefaultLocalPGMaintenanceWorkMem is the maintenance memory budget for managed local PostgreSQL clusters.
	DefaultLocalPGMaintenanceWorkMem = "128MB"
	// DefaultLocalPGRandomPageCost is the SSD-tuned random page fetch cost for managed local PostgreSQL clusters.
	DefaultLocalPGRandomPageCost = "1.1"
	// DefaultLocalPGEffectiveIOConcurrency is the concurrent I/O hint for managed local PostgreSQL clusters.
	DefaultLocalPGEffectiveIOConcurrency = 200
	// DefaultLocalPGAutovacuumVacuumScaleFactor is the dead-tuple scale factor triggering autovacuum.
	DefaultLocalPGAutovacuumVacuumScaleFactor = "0.05"
	// DefaultLocalPGAutovacuumAnalyzeScaleFactor is the modified-tuple scale factor triggering autoanalyze.
	DefaultLocalPGAutovacuumAnalyzeScaleFactor = "0.02"
	// DefaultLocalPGStatementTimeout is the per-statement timeout configured for managed local PostgreSQL clusters.
	DefaultLocalPGStatementTimeout = "45s"
	// DefaultLocalPGIdleInTxTimeout is the idle-in-transaction session timeout for managed local PostgreSQL clusters.
	DefaultLocalPGIdleInTxTimeout = "60s"
)

type confDirective struct {
	key  string
	line string
}

func managedRuntimeDirectives(root, goos string) []confDirective {
	ioConcurrency := DefaultLocalPGEffectiveIOConcurrency
	if goos == "darwin" || goos == "windows" {
		// PostgreSQL rejects non-zero effective_io_concurrency on platforms without posix_fadvise().
		ioConcurrency = 0
	}
	directives := []confDirective{
		{key: "unix_socket_directories", line: fmt.Sprintf("unix_socket_directories = '%s'", strings.ReplaceAll(root, "'", "''"))},
		{key: "max_connections", line: fmt.Sprintf("max_connections = %d", DefaultLocalPGMaxConnections)},
		{key: "max_locks_per_transaction", line: "max_locks_per_transaction = 256"},
		{key: "shared_buffers", line: fmt.Sprintf("shared_buffers = '%s'", DefaultLocalPGSharedBuffers)},
		{key: "effective_cache_size", line: fmt.Sprintf("effective_cache_size = '%s'", DefaultLocalPGEffectiveCacheSize)},
		{key: "work_mem", line: fmt.Sprintf("work_mem = '%s'", DefaultLocalPGWorkMem)},
		{key: "maintenance_work_mem", line: fmt.Sprintf("maintenance_work_mem = '%s'", DefaultLocalPGMaintenanceWorkMem)},
		{key: "random_page_cost", line: fmt.Sprintf("random_page_cost = %s", DefaultLocalPGRandomPageCost)},
		{key: "effective_io_concurrency", line: fmt.Sprintf("effective_io_concurrency = %d", ioConcurrency)},
		{key: "autovacuum_vacuum_scale_factor", line: fmt.Sprintf("autovacuum_vacuum_scale_factor = %s", DefaultLocalPGAutovacuumVacuumScaleFactor)},
		{key: "autovacuum_analyze_scale_factor", line: fmt.Sprintf("autovacuum_analyze_scale_factor = %s", DefaultLocalPGAutovacuumAnalyzeScaleFactor)},
		{key: "statement_timeout", line: fmt.Sprintf("statement_timeout = '%s'", DefaultLocalPGStatementTimeout)},
		{key: "idle_in_transaction_session_timeout", line: fmt.Sprintf("idle_in_transaction_session_timeout = '%s'", DefaultLocalPGIdleInTxTimeout)},
		{key: "fsync", line: "fsync = on"},
		{key: "full_page_writes", line: "full_page_writes = on"},
	}
	if goos == "darwin" {
		directives = append(directives, confDirective{
			key:  "wal_sync_method",
			line: "wal_sync_method = 'fsync_writethrough'",
		})
	}
	return directives
}

// InitExtraConf returns the initial private socket, tuning, and durability settings.
func InitExtraConf(root, goos string) string {
	var b strings.Builder
	b.WriteString("\nlisten_addresses = ''\n")
	b.WriteString("unix_socket_permissions = 0700\n")
	fmt.Fprintf(&b, "port = %s\n", localPGPort)
	for _, d := range managedRuntimeDirectives(root, goos) {
		b.WriteString(d.line)
		b.WriteByte('\n')
	}
	return b.String()
}

// SyncRuntimeConf keeps unix_socket_directories, connection limits, memory, planner/autovacuum tuning, timeouts,
// and crash-durability GUC directives aligned in postgresql.conf across restarts and directory moves.
func SyncRuntimeConf(confPath, root, goos string, writeDurable func(string, []byte, os.FileMode) error) error {
	raw, err := os.ReadFile(confPath)
	if err != nil {
		return err
	}
	lines := strings.Split(string(raw), "\n")
	changed := false
	upsert := func(key, wantLine string) {
		found := false
		for i, line := range lines {
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, key+" =") || strings.HasPrefix(trimmed, key+"=") {
				found = true
				if trimmed != wantLine {
					lines[i] = wantLine
					changed = true
				}
			}
		}
		if !found {
			lines = append(lines, wantLine)
			changed = true
		}
	}
	for _, d := range managedRuntimeDirectives(root, goos) {
		upsert(d.key, d.line)
	}
	if !changed {
		return nil
	}
	return writeDurable(confPath, []byte(strings.Join(lines, "\n")), 0600)
}
