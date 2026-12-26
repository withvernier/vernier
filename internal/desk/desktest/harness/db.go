package harness

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pressly/goose/v3"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/desktest"
	"vernier/internal/desk/project"
	"vernier/internal/gitcheck"
)

// PrepareFeatureEnv sets isolated HOME/Jira env vars and returns the temp root and empty repo path.
func PrepareFeatureEnv(t *testing.T, prefix, jiraServer string) (root, repoDir string) {
	t.Helper()
	if prefix == "" {
		prefix = "ctx-features-"
	}
	root = desktest.TempDeskDir(t, prefix)
	t.Setenv("HOME", root)
	t.Setenv("VRN_JIRA_URL", jiraServer)
	t.Setenv("VRN_JIRA_TOKEN", "")
	if jiraServer != "" {
		t.Setenv("VRN_JIRA_TOKEN", "test-only")
	}
	return root, filepath.Join(root, "empty")
}

// InitBareMainRepo initializes an empty git repo with branch main under root.
func InitBareMainRepo(root, repoDir string) error {
	cmd := exec.Command("git", "init", "-b", "main", "--template=", repoDir)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + root, "GIT_CONFIG_NOSYSTEM=1"}
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("git init: %w\n%s", err, out)
	}
	return nil
}

// NewBase creates a Base backed by a freshly allocated Project database.
func NewBase(t testing.TB, suite *desktest.Suite, authRoot string, repo gitcheck.Repository, jiraClient deskkit.CommentPublisher) *Base {
	t.Helper()
	_, pool := suite.Database(t, desktest.Project)
	b := &Base{
		DB:         pool,
		Project:    repo.Key,
		Repos:      map[string]gitcheck.Repository{repo.Key: repo},
		AuthRoot:   authRoot,
		StateQuery: desktest.ReadDeskSQL(t, "state.sql"),
		Jira:       deskkit.NormalizeCommentPublisher(jiraClient),
	}
	b.Credentials()
	return b
}

// EnsureSimpleDeskProject creates and populates the public desk_project row used by branch/runner tests.
func EnsureSimpleDeskProject(t testing.TB, pool *pgxpool.Pool, repo gitcheck.Repository) {
	t.Helper()
	desktest.MustExec(t, t.Context(), pool, `
		CREATE TABLE IF NOT EXISTS desk_project (
			repo text PRIMARY KEY,
			project_id uuid NOT NULL DEFAULT gen_random_uuid(),
			repository_id uuid NOT NULL DEFAULT gen_random_uuid(),
			base_branch text NOT NULL DEFAULT '',
			active_branch text NOT NULL DEFAULT ''
		)`)
	desktest.MustExec(t, t.Context(), pool,
		`INSERT INTO desk_project (repo, base_branch, active_branch) VALUES ($1, $2, $3)`,
		repo.Key, repo.Branch, repo.Branch)
}

// BindProject runs migrations 013, 014, 032, inserts desk_project, and loads the binding.
func BindProject(ctx context.Context, t testing.TB, pool *pgxpool.Pool, repo gitcheck.Repository) (project.Binding, error) {
	var binding project.Binding
	err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, desktest.ReadDeskSQL(t, "sql/migrations/013_create_desk_project.sql")); err != nil {
			return err
		}
		q := dbgen.New(tx)
		if err := q.InsertDeskProject(ctx, repo.Key); err != nil {
			return err
		}
		for _, name := range []string{
			"sql/migrations/014_alter_desk_project_ids.sql",
			"sql/migrations/extra/032_project_branches.sql",
		} {
			if _, err := tx.Exec(ctx, desktest.ReadDeskSQL(t, name)); err != nil {
				return err
			}
		}
		var err error
		binding, err = project.LoadBinding(ctx, q, repo.Key, repo.Branch)
		return err
	})
	return binding, err
}

// ApplyBaseTestSchema applies the base Desk SQL schema onto a blank test database.
func ApplyBaseTestSchema(t testing.TB, ctx context.Context, db *pgxpool.Pool) error {
	if _, err := db.Exec(ctx, desktest.LoadMigrationSQL(t, "000_create_schema.sql")); err != nil {
		return err
	}
	baseSchema := strings.Replace(desktest.ReadDeskSQL(t, "sql/schema/schema.sql"), "CREATE SCHEMA ctx_next;", "CREATE SCHEMA IF NOT EXISTS ctx_next;", 1)
	if _, err := db.Exec(ctx, baseSchema+"\n"+desktest.ReadDeskSQL(t, "sql/schema/tables.sql")); err != nil {
		return fmt.Errorf("apply base schema: %w", err)
	}
	if _, err := db.Exec(ctx, desktest.LoadMigrationSQL(t, "001_reply.sql")); err != nil {
		return err
	}
	if _, err := db.Exec(ctx, desktest.ReadDeskSQL(t, "sql/schema/extensions.sql")); err != nil {
		return fmt.Errorf("apply extensions: %w", err)
	}
	for _, name := range []string{
		"002_commands_and_tree_sha.sql", "003_desk_blobs.sql", "004_zones_and_telemetry.sql",
		"005_task_close_columns.sql", "006_provenance_and_claims.sql", "007_result_risk.sql",
		"008_hybrid_search.sql", "009_work_run_modes_and_waves.sql", "010_track3_git_tables.sql",
		"011_trgm_extension.sql", "012_search_trgm_index.sql", "015_rebrand_vrn_task_keys.sql",
	} {
		if _, err := db.Exec(ctx, desktest.LoadMigrationSQL(t, name)); err != nil {
			return fmt.Errorf("apply %s: %w", name, err)
		}
	}
	return nil
}

// MigrateWithBase applies base schema when missing and runs MigrateWithTrace.
func MigrateWithBase(t testing.TB, ctx context.Context, db *pgxpool.Pool) ([]*goose.MigrationResult, []string, error) {
	var hasBase bool
	if err := db.QueryRow(ctx, "SELECT to_regclass('ctx_next.desk_meta') IS NOT NULL").Scan(&hasBase); err != nil {
		return nil, nil, err
	}
	if !hasBase {
		if err := ApplyBaseTestSchema(t, ctx, db); err != nil {
			return nil, nil, err
		}
	}
	return desktest.MigrateWithTrace(t, ctx, db)
}

// PoolRegistry tracks per-test PG pools and active testing.TB handles for Open/OpenProject helpers.
type PoolRegistry struct {
	mu         sync.Mutex
	activeTB   testing.TB
	stateQuery string
	queued     []*pgxpool.Pool
	dirOwners  map[string]testing.TB
	dirPools   map[string]*pgxpool.Pool
	tempPools  sync.Map
}

func (r *PoolRegistry) Require(t testing.TB) string {
	t.Helper()
	desktest.RequirePG(t)
	q := desktest.ReadDeskSQL(t, "state.sql")
	r.mu.Lock()
	r.activeTB = t
	r.stateQuery = q
	r.mu.Unlock()
	t.Cleanup(func() {
		r.mu.Lock()
		if r.activeTB == t {
			r.activeTB = nil
		}
		r.mu.Unlock()
	})
	return q
}

func (r *PoolRegistry) CurrentTB() testing.TB {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.activeTB
}

func (r *PoolRegistry) StateQuery() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.stateQuery
}

func (r *PoolRegistry) Queue(t testing.TB, suite *desktest.Suite, template string) {
	t.Helper()
	_, pool := suite.Database(t, template)
	r.mu.Lock()
	r.queued = append(r.queued, pool)
	r.mu.Unlock()
}

func (r *PoolRegistry) PopQueued() (*pgxpool.Pool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.queued) == 0 {
		return nil, errors.New("no test database queued by requireDeskPostgres")
	}
	pool := r.queued[len(r.queued)-1]
	r.queued = r.queued[:len(r.queued)-1]
	return pool, nil
}

func (r *PoolRegistry) TrackDir(t testing.TB, prefix string) string {
	t.Helper()
	dir := desktest.TempDeskDir(t, prefix)
	r.mu.Lock()
	if r.dirOwners == nil {
		r.dirOwners = map[string]testing.TB{}
		r.dirPools = map[string]*pgxpool.Pool{}
	}
	r.dirOwners[dir] = t
	r.mu.Unlock()
	t.Cleanup(func() {
		r.mu.Lock()
		delete(r.dirOwners, dir)
		delete(r.dirPools, dir)
		r.mu.Unlock()
	})
	return dir
}

func (r *PoolRegistry) OpenOrReuseDir(suite *desktest.Suite, root, template string) (pool *pgxpool.Pool, reused bool, tb testing.TB, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.dirPools == nil {
		r.dirOwners = map[string]testing.TB{}
		r.dirPools = map[string]*pgxpool.Pool{}
	}
	if p, ok := r.dirPools[root]; ok {
		return p, true, r.dirOwners[root], nil
	}
	owner := r.dirOwners[root]
	if owner == nil {
		owner = r.activeTB
	}
	if owner == nil {
		return nil, false, nil, fmt.Errorf("no test database queued for data dir %q", root)
	}
	_, p := suite.Database(owner, template)
	r.dirPools[root] = p
	r.dirOwners[root] = owner
	owner.Cleanup(func() {
		r.mu.Lock()
		if r.dirPools[root] == p {
			delete(r.dirPools, root)
		}
		r.mu.Unlock()
	})
	return p, false, owner, nil
}

func (r *PoolRegistry) TempPool(t *testing.T, suite *desktest.Suite, template string) (*pgxpool.Pool, string) {
	t.Helper()
	name, pool := suite.Database(t, template)
	r.tempPools.Store(pool, t)
	t.Cleanup(func() { r.tempPools.Delete(pool) })
	return pool, name
}

func (r *PoolRegistry) MigrateTempPool(ctx context.Context, db *pgxpool.Pool) ([]*goose.MigrationResult, []string, error) {
	var tb testing.TB
	if v, ok := r.tempPools.Load(db); ok {
		tb = v.(testing.TB)
	} else {
		tb = r.CurrentTB()
	}
	if tb == nil {
		return nil, nil, errors.New("test pool not registered")
	}
	return desktest.MigrateWithTrace(tb, ctx, db)
}
