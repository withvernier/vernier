package desk

import (
	"context"
	"database/sql"
	"embed"
	"fmt"
	"io/fs"
	"path"
	"sort"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
)

const (
	extraMigrationsDir  = "sql/migrations/extra"
	extraGooseTableName = "ctx_next.desk_extra_migrations"
)

//go:embed all:sql/migrations/extra
var extraMigrationFS embed.FS

type discoveredExtraMigration struct {
	version int64
	name    string
	sql     string
}

func parseExtraMigrationVersion(name string) (int64, error) {
	i := 0
	for i < len(name) && name[i] >= '0' && name[i] <= '9' {
		i++
	}
	if i == 0 || i == len(name) || (name[i] != '_' && name[i] != '.') {
		return 0, fmt.Errorf("extra migration %q must start with a positive numeric prefix (e.g. 027_name.sql)", name)
	}
	v, err := strconv.ParseInt(name[:i], 10, 64)
	if err != nil || v <= 0 {
		return 0, fmt.Errorf("extra migration %q has invalid numeric version prefix %q", name, name[:i])
	}
	return v, nil
}

func discoverExtraMigrations(fsys fs.FS, dir string) ([]discoveredExtraMigration, error) {
	if fsys == nil {
		return nil, nil
	}
	entries, err := fs.ReadDir(fsys, dir)
	if err != nil {
		return nil, fmt.Errorf("read extra migrations dir %q: %w", dir, err)
	}
	seenVersions := make(map[int64]string)
	var discovered []discoveredExtraMigration
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !strings.HasSuffix(name, ".sql") || strings.HasPrefix(name, "probe_") {
			continue
		}
		version, err := parseExtraMigrationVersion(name)
		if err != nil {
			return nil, err
		}
		if prev, exists := seenVersions[version]; exists {
			return nil, fmt.Errorf("duplicate extra migration version %d (%s and %s)", version, prev, name)
		}
		seenVersions[version] = name
		raw, err := fs.ReadFile(fsys, path.Join(dir, name))
		if err != nil {
			return nil, fmt.Errorf("read extra migration %s: %w", name, err)
		}
		discovered = append(discovered, discoveredExtraMigration{
			version: version,
			name:    name,
			sql:     string(raw),
		})
	}
	sort.Slice(discovered, func(i, j int) bool {
		if discovered[i].version != discovered[j].version {
			return discovered[i].version < discovered[j].version
		}
		return discovered[i].name < discovered[j].name
	})
	return discovered, nil
}

func applyExtraMigrationsFromFS(ctx context.Context, db *pgxpool.Pool, fsys fs.FS, dir string) ([]string, error) {
	discovered, err := discoverExtraMigrations(fsys, dir)
	if err != nil {
		return nil, err
	}
	if len(discovered) == 0 {
		return nil, nil
	}
	var executed []string
	sqlDB := stdlib.OpenDBFromPool(db)
	defer sqlDB.Close()

	provider, err := newExtraMigrationProvider(sqlDB, discovered, &executed)
	if err != nil {
		return nil, err
	}
	if _, err := provider.Up(ctx); err != nil {
		return nil, fmt.Errorf("apply extra migrations: %w", err)
	}
	return executed, nil
}

func newExtraMigrationProvider(sqlDB *sql.DB, discovered []discoveredExtraMigration, executed *[]string) (*goose.Provider, error) {
	goMigrations := make([]*goose.Migration, 0, len(discovered))
	for _, item := range discovered {
		mig := item
		goMigrations = append(goMigrations, goose.NewGoMigration(mig.version, &goose.GoFunc{
			RunTx: func(ctx context.Context, tx *sql.Tx) error {
				if _, err := tx.ExecContext(ctx, "SET LOCAL search_path = ctx_next, pg_catalog"); err != nil {
					return err
				}
				if strings.TrimSpace(mig.sql) != "" {
					if _, err := tx.ExecContext(ctx, mig.sql); err != nil {
						return fmt.Errorf("exec extra migration %s: %w", mig.name, err)
					}
				}
				*executed = append(*executed, mig.name)
				return nil
			},
		}, nil))
	}
	provider, err := goose.NewProvider(
		goose.DialectPostgres,
		sqlDB,
		nil,
		goose.WithTableName(extraGooseTableName),
		goose.WithDisableGlobalRegistry(true),
		goose.WithAllowOutofOrder(true),
		goose.WithGoMigrations(goMigrations...),
	)
	if err != nil {
		return nil, fmt.Errorf("init extra migrations provider: %w", err)
	}
	return provider, nil
}
