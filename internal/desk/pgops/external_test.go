package pgops_test

import (
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"vernier/internal/desk/pgops"
)

func TestResolveDatabaseURLAndMaxConns(t *testing.T) {
	t.Setenv("VRN_DATABASE_URL", "")
	t.Setenv("DATABASE_URL", "")
	t.Setenv("VRN_DB_MAX_CONNS", "")

	if got := pgops.ResolveDatabaseURL(""); got != "" {
		t.Fatalf("expected empty DSN, got %q", got)
	}
	t.Setenv("DATABASE_URL", "postgres://u:p@db.internal:5432/vernier?sslmode=require")
	if got := pgops.ResolveDatabaseURL(""); got != "postgres://u:p@db.internal:5432/vernier?sslmode=require" {
		t.Fatalf("expected DATABASE_URL fallback, got %q", got)
	}
	t.Setenv("VRN_DATABASE_URL", "postgres://vrn:secret@db.internal:5432/vrn?sslmode=verify-full")
	if got := pgops.ResolveDatabaseURL(""); got != "postgres://vrn:secret@db.internal:5432/vrn?sslmode=verify-full" {
		t.Fatalf("expected VRN_DATABASE_URL precedence, got %q", got)
	}
	if got := pgops.ResolveDatabaseURL("postgres://explicit:pw@host:5432/app"); got != "postgres://explicit:pw@host:5432/app" {
		t.Fatalf("expected explicit DatabaseURL precedence, got %q", got)
	}

	if pgops.DefaultLocalDBMaxConns != 16 {
		t.Fatalf("DefaultLocalDBMaxConns = %d, want 16", pgops.DefaultLocalDBMaxConns)
	}
	if got := pgops.ResolveDBMaxConns(0, false); got != 16 {
		t.Fatalf("local default max conns = %d, want 16", got)
	}
	if got := pgops.ResolveDBMaxConns(0, true); got != pgops.DefaultExternalDBMaxConns {
		t.Fatalf("external default max conns = %d, want %d", got, pgops.DefaultExternalDBMaxConns)
	}
	t.Setenv("VRN_DB_MAX_CONNS", "36")
	if got := pgops.ResolveDBMaxConns(0, false); got != 36 {
		t.Fatalf("local env max conns = %d, want 36", got)
	}
	if got := pgops.ResolveDBMaxConns(0, true); got != 36 {
		t.Fatalf("env max conns = %d, want 36", got)
	}
	if got := pgops.ResolveDBMaxConns(12, true); got != 12 {
		t.Fatalf("explicit max conns = %d, want 12", got)
	}
}

func TestBuildExternalPoolConfigAndDSNSanitization(t *testing.T) {
	t.Setenv("VRN_DB_MAX_CONNS", "")
	rawDSN := "postgres://vernier:Sup3rS3cret!@pg.corp.internal:5432/vernier_prod?sslmode=verify-full&password=inline_secret"
	sanitized := pgops.SanitizeDSN(rawDSN)
	if strings.Contains(sanitized, "Sup3rS3cret!") || strings.Contains(sanitized, "inline_secret") {
		t.Fatalf("SanitizeDSN leaked secret: %q", sanitized)
	}
	if !strings.Contains(sanitized, "vernier:***@pg.corp.internal:5432/vernier_prod") {
		t.Fatalf("unexpected sanitized URI: %q", sanitized)
	}

	logMsg := pgops.SanitizeLogMessage("dial failed for "+rawDSN+" (secret=Sup3rS3cret!)", rawDSN)
	if strings.Contains(logMsg, "Sup3rS3cret!") || strings.Contains(logMsg, "inline_secret") {
		t.Fatalf("SanitizeLogMessage leaked secret: %q", logMsg)
	}

	cfg, err := pgops.BuildExternalPoolConfig(pgops.ExternalDBOptions{
		DatabaseURL:        "postgres://vernier:s3cret@pg.corp.internal:5432/vernier_prod?sslmode=require",
		MaxConns:           25,
		StatementTimeoutMS: 9000,
	})
	if err != nil {
		t.Fatalf("BuildExternalPoolConfig failed: %v", err)
	}
	if cfg.MaxConns != 25 {
		t.Fatalf("MaxConns = %d, want 25", cfg.MaxConns)
	}
	if cfg.ConnConfig.RuntimeParams["search_path"] != "ctx_next,pg_catalog" ||
		cfg.ConnConfig.RuntimeParams["jit"] != "off" ||
		cfg.ConnConfig.RuntimeParams["statement_timeout"] != "9000" {
		t.Fatalf("unexpected runtime params: %+v", cfg.ConnConfig.RuntimeParams)
	}

	// Malformed URI DSN parse errors must never leak the password.
	badDSN := "postgres://vernier:NeverLogThisPass@:badport/db"
	_, err = pgops.BuildExternalPoolConfig(pgops.ExternalDBOptions{DatabaseURL: badDSN})
	if err == nil {
		t.Fatal("expected parse error for malformed DSN")
	}
	if strings.Contains(err.Error(), "NeverLogThisPass") {
		t.Fatalf("parse error leaked password: %v", err)
	}
}

func TestParseServerVersionNum(t *testing.T) {
	cases := map[string]int{
		"170004": 17,
		"180000": 18,
		"160008": 16,
	}
	for raw, want := range cases {
		got, err := pgops.ParseServerVersionNum(raw)
		if err != nil || got != want {
			t.Fatalf("ParseServerVersionNum(%q) = (%d, %v), want (%d, nil)", raw, got, err, want)
		}
	}
	for _, bad := range []string{"", "abc", "90500", "-1"} {
		if _, err := pgops.ParseServerVersionNum(bad); err == nil {
			t.Fatalf("expected error for invalid server_version_num %q", bad)
		}
	}
}

func TestConnectExternalPoolOverTCP(t *testing.T) {
	requireDeskPostgres(t)
	res, err := pgops.ResolveLocal(t.Context())
	if err != nil {
		t.Fatalf("ResolveLocal: %v", err)
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()

	// Use a short directory under /tmp so macOS Unix socket path stays below 104 bytes.
	pgRoot, err := os.MkdirTemp("/tmp", "vrn-extpg-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(pgRoot) })
	pgData := filepath.Join(pgRoot, "pgdata")
	if err := pgops.InitLocal(t.Context(), res.BinDir, pgData, true); err != nil {
		t.Fatalf("InitLocal: %v", err)
	}
	confPath := filepath.Join(pgData, "postgresql.conf")
	extraConf := fmt.Sprintf("\nlisten_addresses = '127.0.0.1'\nport = %d\nunix_socket_directories = '%s'\nmax_connections = 30\n", port, strings.ReplaceAll(pgRoot, "'", "''"))
	f, err := os.OpenFile(confPath, os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(extraConf); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	_ = f.Close()

	pgCtl := filepath.Join(res.BinDir, "pg_ctl")
	startCmd := exec.CommandContext(t.Context(), pgCtl, "-D", pgData, "-l", filepath.Join(pgRoot, "pg.log"), "-w", "start")
	startCmd.Env = pgops.ToolEnv(res.BinDir)
	if out, err := startCmd.CombinedOutput(); err != nil {
		pgLog, _ := os.ReadFile(filepath.Join(pgRoot, "pg.log"))
		t.Fatalf("start external PG17: %v\n%s\nlog:\n%s", err, out, pgLog)
	}
	t.Cleanup(func() {
		stopCmd := exec.Command(pgCtl, "-D", pgData, "-w", "-m", "immediate", "stop")
		stopCmd.Env = pgops.ToolEnv(res.BinDir)
		_ = stopCmd.Run()
	})

	dsn := fmt.Sprintf("postgres://ctx_local@127.0.0.1:%d/postgres?sslmode=disable", port)
	pool, major, err := pgops.ConnectExternalPool(t.Context(), pgops.ExternalDBOptions{
		DatabaseURL:        dsn,
		MaxConns:           15,
		StatementTimeoutMS: 6000,
	})
	if err != nil {
		t.Fatalf("ConnectExternalPool failed: %v", err)
	}
	defer pool.Close()
	if major < pgops.MinExternalPGMajor {
		t.Fatalf("expected PG major >= %d, got %d", pgops.MinExternalPGMajor, major)
	}
	if pool.Config().MaxConns != 15 {
		t.Fatalf("pool MaxConns = %d, want 15", pool.Config().MaxConns)
	}

	var searchPath, jit string
	if err := pool.QueryRow(t.Context(), "SHOW search_path").Scan(&searchPath); err != nil {
		t.Fatalf("SHOW search_path: %v", err)
	}
	if err := pool.QueryRow(t.Context(), "SHOW jit").Scan(&jit); err != nil {
		t.Fatalf("SHOW jit: %v", err)
	}
	if searchPath != "ctx_next, pg_catalog" && searchPath != "ctx_next,pg_catalog" {
		t.Fatalf("unexpected search_path = %q", searchPath)
	}
	if jit != "off" {
		t.Fatalf("unexpected jit = %q", jit)
	}

	// VerifyPGMajorVersion must reject servers older than the required major version.
	if _, err := pgops.VerifyPGMajorVersion(t.Context(), pool, major+1); err == nil {
		t.Fatalf("expected VerifyPGMajorVersion to reject PG %d when %d+ required", major, major+1)
	}
}

func TestBuildExternalPoolConfigRemoteTLSEnforcement(t *testing.T) {
	t.Setenv("VRN_MODE", "remote")
	t.Setenv("VRN_DB_ALLOW_INSECURE_TLS", "")

	// Non-loopback host with sslmode=disable must be rejected in remote mode without leaking password.
	badURI := "postgres://vernier:DontLeakMe123@pg.prod.internal:5432/vernier?sslmode=disable"
	_, err := pgops.BuildExternalPoolConfig(pgops.ExternalDBOptions{DatabaseURL: badURI})
	if err == nil {
		t.Fatal("expected remote mode to reject sslmode=disable for non-loopback PostgreSQL host")
	}
	if strings.Contains(err.Error(), "DontLeakMe123") {
		t.Fatalf("TLS error leaked password: %v", err)
	}

	// Keyword/value DSN with sslmode=disable on non-loopback host is also rejected.
	badKV := "host=pg.prod.internal port=5432 user=vernier password=SecretKV dbname=vernier sslmode=disable"
	if _, err := pgops.BuildExternalPoolConfig(pgops.ExternalDBOptions{DatabaseURL: badKV}); err == nil {
		t.Fatal("expected remote mode to reject keyword/value sslmode=disable for non-loopback host")
	}

	// Non-loopback host with sslmode=require succeeds.
	if _, err := pgops.BuildExternalPoolConfig(pgops.ExternalDBOptions{
		DatabaseURL: "postgres://vernier:s3cret@pg.prod.internal:5432/vernier?sslmode=require",
	}); err != nil {
		t.Fatalf("expected sslmode=require to succeed in remote mode: %v", err)
	}

	// Loopback hosts allow sslmode=disable for tests and local docker-compose.
	for _, dsn := range []string{
		"postgres://vernier:s3cret@127.0.0.1:5432/vernier?sslmode=disable",
		"postgres://vernier:s3cret@localhost:5432/vernier?sslmode=disable",
		"postgres://vernier:s3cret@[::1]:5432/vernier?sslmode=disable",
	} {
		if _, err := pgops.BuildExternalPoolConfig(pgops.ExternalDBOptions{DatabaseURL: dsn}); err != nil {
			t.Fatalf("expected loopback DSN %q to succeed in remote mode: %v", dsn, err)
		}
	}

	// Explicit VRN_DB_ALLOW_INSECURE_TLS=1 allows sslmode=disable on non-loopback hosts.
	t.Setenv("VRN_DB_ALLOW_INSECURE_TLS", "1")
	if _, err := pgops.BuildExternalPoolConfig(pgops.ExternalDBOptions{DatabaseURL: badURI}); err != nil {
		t.Fatalf("expected VRN_DB_ALLOW_INSECURE_TLS=1 override to succeed: %v", err)
	}

	// Local mode permits sslmode=disable regardless of host.
	t.Setenv("VRN_DB_ALLOW_INSECURE_TLS", "")
	t.Setenv("VRN_MODE", "local")
	if _, err := pgops.BuildExternalPoolConfig(pgops.ExternalDBOptions{DatabaseURL: badURI}); err != nil {
		t.Fatalf("expected local mode to allow sslmode=disable: %v", err)
	}

	// Explicit RemoteMode=true enforces TLS even when VRN_MODE=local in env.
	if _, err := pgops.BuildExternalPoolConfig(pgops.ExternalDBOptions{
		DatabaseURL: badURI,
		RemoteMode:  true,
	}); err == nil {
		t.Fatal("expected explicit RemoteMode=true to reject sslmode=disable even when VRN_MODE=local")
	}
}
