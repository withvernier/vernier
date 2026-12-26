// Package pgops manages local PostgreSQL runtimes, crash recovery and backups.
package pgops

import (
	"context"
	"errors"
	"fmt"
	"log"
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
			log.Printf("crash recovery: stale postgres lock cleanup warning: %v", err)
		}
		if err := s.controlContext(ctx, "pg_ctl", "-D", data, "-l", filepath.Join(root, "postgres.log"), "-w", "start"); err != nil {
			return err
		}
	}
	return nil
}

const (
	// DefaultLocalPGMaxConnections is the connection cap configured for managed local PostgreSQL clusters.
	DefaultLocalPGMaxConnections = 40
	// DefaultLocalPGSharedBuffers is the shared buffer pool size configured for managed local PostgreSQL clusters.
	DefaultLocalPGSharedBuffers = "64MB"
	// DefaultLocalPGStatementTimeout is the per-statement timeout configured for managed local PostgreSQL clusters.
	DefaultLocalPGStatementTimeout = "45s"
	// DefaultLocalPGIdleInTxTimeout is the idle-in-transaction session timeout for managed local PostgreSQL clusters.
	DefaultLocalPGIdleInTxTimeout = "60s"
)

// InitExtraConf returns the initial private socket and durability settings.
func InitExtraConf(root, goos string) string {
	walSync := ""
	if goos == "darwin" {
		walSync = "wal_sync_method = 'fsync_writethrough'\n"
	}
	return fmt.Sprintf(
		"\nlisten_addresses = ''\nunix_socket_directories = '%s'\nunix_socket_permissions = 0700\nport = %s\nmax_connections = %d\nmax_locks_per_transaction = 256\nshared_buffers = '%s'\nstatement_timeout = '%s'\nidle_in_transaction_session_timeout = '%s'\nfsync = on\nfull_page_writes = on\n%s",
		strings.ReplaceAll(root, "'", "''"),
		localPGPort,
		DefaultLocalPGMaxConnections,
		DefaultLocalPGSharedBuffers,
		DefaultLocalPGStatementTimeout,
		DefaultLocalPGIdleInTxTimeout,
		walSync,
	)
}

// SyncRuntimeConf keeps unix_socket_directories, connection limits, memory, timeouts, and crash-durability GUC
// directives aligned in postgresql.conf across restarts and directory moves.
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
	upsert("unix_socket_directories", fmt.Sprintf("unix_socket_directories = '%s'", strings.ReplaceAll(root, "'", "''")))
	upsert("max_connections", fmt.Sprintf("max_connections = %d", DefaultLocalPGMaxConnections))
	upsert("max_locks_per_transaction", "max_locks_per_transaction = 256")
	upsert("shared_buffers", fmt.Sprintf("shared_buffers = '%s'", DefaultLocalPGSharedBuffers))
	upsert("statement_timeout", fmt.Sprintf("statement_timeout = '%s'", DefaultLocalPGStatementTimeout))
	upsert("idle_in_transaction_session_timeout", fmt.Sprintf("idle_in_transaction_session_timeout = '%s'", DefaultLocalPGIdleInTxTimeout))
	upsert("fsync", "fsync = on")
	upsert("full_page_writes", "full_page_writes = on")
	if goos == "darwin" {
		upsert("wal_sync_method", "wal_sync_method = 'fsync_writethrough'")
	}
	if !changed {
		return nil
	}
	return writeDurable(confPath, []byte(strings.Join(lines, "\n")), 0600)
}
