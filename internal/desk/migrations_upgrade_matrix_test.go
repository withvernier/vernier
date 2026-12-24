package desk

import (
	"io/fs"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/jackc/pgx/v5/pgxpool"

	"vernier/internal/desk/pgops"
)

func TestMigrationsUpgradeMatrix(t *testing.T) {
	ctx := t.Context()
	fresh, _ := initTempPGPool(t, "ctx-mig-fresh-")
	if _, _, err := migrationsFor(&App{db: fresh}).migrateWithTrace(ctx); err != nil {
		t.Fatalf("migrate fresh database: %v", err)
	}
	pg, err := pgops.ResolveLocal(ctx)
	if err != nil {
		t.Fatal(err)
	}
	dumpBin, err := (pgops.Server{PGResolution: pg}).DumpClient(ctx)
	if err != nil {
		t.Fatal(err)
	}
	wantSchema := dumpMigrationSchema(t, fresh, dumpBin)

	for _, tc := range []struct {
		name    string
		through int
		omit    []int
	}{
		{name: "through_046", through: 46},
		{name: "through_048_without_047", through: 48, omit: []int{47}},
		{name: "through_051_without_047_and_050", through: 51, omit: []int{47, 50}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			app := migrateHistoricalDesk(t, tc.through, tc.omit...)
			const rev = 54321
			mustExec(t, ctx, app.db, "UPDATE ctx_next.desk_meta SET rev = $1", rev)

			results, trace, err := migrationsFor(app).migrateWithTrace(ctx)
			if err != nil || len(results) != 0 {
				t.Fatalf("upgrade extras: base migrations=%d, err=%v", len(results), err)
			}
			assertNoDuplicateMigrations(t, trace)
			assertRowInt(t, ctx, app.db, "SELECT rev FROM ctx_next.desk_meta", rev)
			gotSchema := dumpMigrationSchema(t, app.db, dumpBin)
			for i := 0; i < min(len(gotSchema), len(wantSchema)); i++ {
				if gotSchema[i] != wantSchema[i] {
					t.Fatalf("schema differs from fresh install at dump line %d\n got: %s\nwant: %s", i+1, gotSchema[i], wantSchema[i])
				}
			}
			if len(gotSchema) != len(wantSchema) {
				t.Fatalf("schema dump contains %d lines, fresh install has %d", len(gotSchema), len(wantSchema))
			}
			assertRepeatMigrateNoop(t, ctx, app)
		})
	}
}

func migrateHistoricalDesk(t *testing.T, through int, omit ...int) *App {
	t.Helper()
	entries, err := fs.ReadDir(extraMigrationFS, extraMigrationsDir)
	if err != nil {
		t.Fatal(err)
	}
	historical := fstest.MapFS{}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".sql") || strings.HasPrefix(name, "probe_") {
			continue
		}
		prefix, _, _ := strings.Cut(name, "_")
		version, err := strconv.Atoi(prefix)
		if err != nil {
			t.Fatalf("invalid extra migration filename %q: %v", name, err)
		}
		if version <= through && !slices.Contains(omit, version) {
			historical[path.Join(extraMigrationsDir, name)] = &fstest.MapFile{Data: []byte(mustLoadExtraMigrationSQL(name))}
		}
	}
	pool, _ := initTempPGPool(t, "ctx-mig-history-")
	app := &App{db: pool}
	if _, _, err := migrationsFor(app).migrateWithExtraFS(t.Context(), historical, extraMigrationsDir); err != nil {
		t.Fatalf("migrate through %03d with omissions %v: %v", through, omit, err)
	}
	return app
}

func dumpMigrationSchema(t *testing.T, pool *pgxpool.Pool, bin string) []string {
	t.Helper()
	conn := pool.Config().ConnConfig
	cmd := exec.CommandContext(t.Context(), filepath.Join(bin, "pg_dump"),
		"--schema-only", "--schema=ctx_next", "--no-owner", "--no-privileges", "--no-password",
		"--host", conn.Host, "--port", strconv.Itoa(int(conn.Port)), "--username", conn.User, "--dbname", conn.Database)
	cmd.Env = pgops.ToolEnv(bin)
	dump, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("dump migration schema: %v\n%s", err, dump)
	}
	// PostgreSQL generates a different psql restrict key for each dump.
	return slices.DeleteFunc(strings.Split(string(dump), "\n"), func(line string) bool {
		return strings.HasPrefix(line, `\restrict `) || strings.HasPrefix(line, `\unrestrict `)
	})
}
