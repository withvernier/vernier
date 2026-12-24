package pgops

import (
	"context"
	"database/sql"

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

const extraGooseTableName = "ctx_next.desk_extra_migrations"

type ExtraMigration struct {
	Version int64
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

func DiscoverExtraMigrations(fsys fs.FS, dir string) ([]ExtraMigration, error) {
	if fsys == nil {
		return nil, nil
	}
	entries, err := fs.ReadDir(fsys, dir)
	if err != nil {
		return nil, fmt.Errorf("read extra migrations dir %q: %w", dir, err)
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() {
			names = append(names, entry.Name())
		}
	}
	discovered, err := discoverExtraMigrationNames(dir, names)
	if err != nil {
		return nil, err
	}
	for i := range discovered {
		item := &discovered[i]
		raw, err := fs.ReadFile(fsys, path.Join(dir, item.name))
		if err != nil {
			return nil, fmt.Errorf("read extra migration %s: %w", item.name, err)
		}
		item.sql = string(raw)
	}
	sort.Slice(discovered, func(i, j int) bool {
		return discovered[i].Version < discovered[j].Version
	})
	return discovered, nil
}

// CheckExtraMigrationVersions checks the names of non-directory entries in one directory.
func CheckExtraMigrationVersions(dir string, names []string) error {
	_, err := discoverExtraMigrationNames(dir, names)
	return err
}

func discoverExtraMigrationNames(dir string, names []string) ([]ExtraMigration, error) {
	seenVersions := make(map[int64]string)
	var discovered []ExtraMigration
	for _, name := range names {
		if !strings.HasSuffix(name, ".sql") || strings.HasPrefix(name, "probe_") {
			continue
		}
		version, err := parseExtraMigrationVersion(name)
		if err != nil {
			return nil, fmt.Errorf("in %q: %w", dir, err)
		}
		if prev, exists := seenVersions[version]; exists {
			return nil, fmt.Errorf("duplicate extra migration version %d (%q and %q)", version, path.Join(dir, prev), path.Join(dir, name))
		}
		seenVersions[version] = name
		discovered = append(discovered, ExtraMigration{Version: version, name: name})
	}
	return discovered, nil
}

func ApplyExtraMigrationsFromFS(ctx context.Context, db *pgxpool.Pool, fsys fs.FS, dir string) ([]string, error) {
	discovered, err := DiscoverExtraMigrations(fsys, dir)
	if err != nil {
		return nil, err
	}
	if len(discovered) == 0 {
		return nil, nil
	}
	var executed []string
	sqlDB := stdlib.OpenDBFromPool(db)
	defer sqlDB.Close()

	provider, err := NewExtraMigrationProvider(sqlDB, discovered, &executed)
	if err != nil {
		return nil, err
	}
	if _, err := provider.Up(ctx); err != nil {
		return nil, fmt.Errorf("apply extra migrations: %w", err)
	}
	return executed, nil
}

func NewExtraMigrationProvider(sqlDB *sql.DB, discovered []ExtraMigration, executed *[]string) (*goose.Provider, error) {
	goMigrations := make([]*goose.Migration, 0, len(discovered))
	for _, item := range discovered {
		mig := item
		goMigrations = append(goMigrations, goose.NewGoMigration(mig.Version, &goose.GoFunc{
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
