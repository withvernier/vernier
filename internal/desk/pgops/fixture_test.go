package pgops_test

import (
	"context"
	"os"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"vernier/internal/desk/desktest"
	"vernier/internal/desk/pgops"
)

type (
	BackupCreateOptions  = pgops.BackupCreateOptions
	BackupCreateResult   = pgops.BackupCreateResult
	BackupPruneResult    = pgops.BackupPruneResult
	BackupManifest       = pgops.BackupManifest
	BackupScheduleConfig = pgops.BackupScheduleConfig
)

const (
	BackupDumpFile         = pgops.BackupDumpFile
	BackupManifestFile     = pgops.BackupManifestFile
	BackupManifestVersion  = pgops.BackupManifestVersion
	SupportedSchemaVersion = pgops.SupportedSchemaVersion
)

var (
	BackupPrune    = pgops.BackupPrune
	BackupVerify   = pgops.BackupVerify
	InspectBackups = pgops.InspectBackups
	sharedPG       *desktest.Cluster
)

func requireDeskPostgres(t testing.TB) {
	t.Helper()
	desktest.RequirePG(t)
	if _, err := pgops.ResolveLocal(t.Context()); err != nil {
		t.Fatalf("resolve local PostgreSQL 17: %v", err)
	}
}

type App struct {
	pg pgops.Server
	db *pgxpool.Pool
}

func (a *App) Close() {
	if a == nil {
		return
	}
	if a.db != nil {
		a.db.Close()
		a.db = nil
	}
	if a.pg.BinDir != "" && a.pg.Root != "" {
		_ = a.pg.Stop()
	}
}

func Open(ctx context.Context, dataDir, _, _ string) (*App, error) {
	if err := os.MkdirAll(dataDir, 0700); err != nil {
		return nil, err
	}
	srv, err := pgops.ResolveServer(ctx, dataDir, false)
	if err != nil {
		return nil, err
	}
	if err := srv.Start(pgops.WriteFileAtomicDurable, pgops.LogNonFatalErr); err != nil {
		return nil, err
	}
	pool, err := desktest.OpenPool(ctx, dataDir, "postgres")
	if err != nil {
		_ = srv.Stop()
		return nil, err
	}
	for _, stmt := range []string{
		`CREATE SCHEMA IF NOT EXISTS ctx_next`,
		`CREATE TABLE IF NOT EXISTS ctx_next.desk_meta (id int PRIMARY KEY, schema_version int NOT NULL)`,
	} {
		if _, err := pool.Exec(ctx, stmt); err != nil {
			pool.Close()
			_ = srv.Stop()
			return nil, err
		}
	}
	if _, err := pool.Exec(ctx, `INSERT INTO ctx_next.desk_meta(id, schema_version) VALUES (1, $1) ON CONFLICT DO NOTHING`, pgops.SupportedSchemaVersion); err != nil {
		pool.Close()
		_ = srv.Stop()
		return nil, err
	}
	return &App{pg: srv, db: pool}, nil
}
