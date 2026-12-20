package coordination_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pressly/goose/v3"

	model "vernier/experiments/data-model"
	"vernier/internal/desk/auth"
	"vernier/internal/desk/commands"
	"vernier/internal/desk/dbgen/crashdb"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/desktest"
	"vernier/internal/desk/mergediag"
	"vernier/internal/desk/observability"
	"vernier/internal/desk/orchestration/coordination"
	"vernier/internal/desk/routes"
	"vernier/internal/gitcheck"
	"vernier/internal/research"
)

const (
	commandStatusReserved     = commands.CommandStatusReserved
	commandStatusUncertain    = commands.CommandStatusUncertain
	operatorSessionCookieName = auth.OperatorSessionCookieName
	operatorTokenFileName     = auth.OperatorTokenFileName

	l4CodeMissingCmd  = mergediag.MissingCmd
	l4CodeCheckFailed = mergediag.CheckFailed
	l4CodeDirtyEval   = mergediag.DirtyEval

	FrictionStatusOpen     = observability.FrictionStatusOpen
	FrictionStatusTriaged  = observability.FrictionStatusTriaged
	FrictionStatusResolved = observability.FrictionStatusResolved
	FrictionStatusWontFix  = observability.FrictionStatusWontFix
	FrictionCorroborated   = observability.FrictionCorroborated
	FrictionUncorroborated = observability.FrictionUncorroborated
	FrictionContradicted   = observability.FrictionContradicted

	RoleOperator  = deskkit.RoleOperator
	RoleAgent     = deskkit.RoleAgent
	RoleConnector = deskkit.RoleConnector
	RoleUnknown   = deskkit.RoleUnknown
)

type (
	PrincipalRole               = deskkit.PrincipalRole
	Principal                   deskkit.Principal
	HarnessEventIngestResponse  = observability.HarnessEventIngestResponse
	AgentFrictionSubmitResponse = observability.AgentFrictionSubmitResponse
	OperatorFrictionReportView  = observability.OperatorFrictionReportView
)

func (p Principal) IsOperator() bool  { return deskkit.Principal(p).IsOperator() }
func (p Principal) IsAgent() bool     { return deskkit.Principal(p).IsAgent() }
func (p Principal) IsConnector() bool { return deskkit.Principal(p).IsConnector() }

func (a *App) SetListenPort(port string) { a.port = port }

func (a *App) ResolvePrincipal(r *http.Request, host string) Principal {
	return Principal(credentials(a).ResolvePrincipal(r, host))
}

func (a *App) SetResearchClient(c *research.Client) { a.researchOverride.Store(c) }

func researchClient(a *App) (*research.Client, error) {
	if cli := a.researchOverride.Load(); cli != nil {
		return cli, nil
	}
	return research.NewClient(research.Config{})
}

func NewDeskCoordinatorSupervisor(app *App, opts ...CoordinatorSupervisorOption) *DeskCoordinatorSupervisor {
	return coordination.NewDeskCoordinatorSupervisor(app.coordination(), opts...)
}

func currentSkillSHA() string { return coordination.CurrentSkillSHA() }

func Open(ctx context.Context, root, repoPath, branch string) (*App, error) {
	if strings.TrimSpace(repoPath) != "" {
		return OpenProject(ctx, root, repoPath, branch)
	}
	pool, _, _, err := openOrReuseDirPool(root)
	if err != nil {
		return nil, err
	}
	a := &App{
		db:       pool,
		authRoot: root,
		repos:    map[string]gitcheck.Repository{},
	}
	a.warmupCtx, a.warmupCancel = context.WithCancel(context.Background())
	credentials(a)
	a.stream.Ensure()
	if err := reconcileReservedCommands(a, ctx); err != nil {
		return nil, err
	}
	return a, nil
}

func reconcileReservedCommands(a *App, ctx context.Context) error {
	if a == nil || a.db == nil {
		return nil
	}
	_, err := crashdb.New(a.db).CrashReconcileAllReservedCommands(ctx, crashdb.CrashReconcileAllReservedCommandsParams{
		NextStatus:     commandStatusUncertain,
		ErrorText:      "Сервер перезапущен до завершения команды. Проверьте состояние перед повтором.",
		ExpectedStatus: commandStatusReserved,
	})
	return err
}

var defaultRouteRegistry = newTestRouteRegistry()

func newTestRouteRegistry() *routes.RouteRegistry[*App] {
	reg := routes.NewRouteRegistry[*App]()
	opOnly := []PrincipalRole{RoleOperator}
	agentRoles := []PrincipalRole{RoleOperator, RoleAgent}
	for _, rule := range []routes.RouteACLRule{
		{Method: http.MethodPost, Path: "/api/telemetry/event", AllowedRoles: agentRoles},
		{Method: http.MethodGet, Path: "/api/metrics/optimization", AllowedRoles: agentRoles},
		{Method: http.MethodGet, Path: "/api/metrics/otel", AllowedRoles: agentRoles},
		{Method: http.MethodPost, Path: "/api/agent/friction", AllowedRoles: agentRoles},
		{Method: http.MethodGet, Path: "/api/agent/friction", AllowedRoles: agentRoles},
		{Method: http.MethodGet, Path: "/api/coordinator/friction", AllowedRoles: opOnly},
		{Method: http.MethodPost, Path: "/api/agent/research/search", AllowedRoles: agentRoles},
		{Method: http.MethodGet, PathPrefix: "/api/agent/research/paper/", AllowedRoles: agentRoles},
		{Method: http.MethodPost, Path: "/api/workspace", AllowedRoles: opOnly},
		{Method: http.MethodGet, PathPrefix: "/api/onboarding/", AllowedRoles: opOnly},
		{Method: http.MethodPost, PathPrefix: "/api/onboarding/", AllowedRoles: opOnly},
	} {
		if err := reg.RegisterACL(rule); err != nil {
			panic(err)
		}
	}
	return reg
}

func (p Principal) canAccessAPI(method, path string) bool {
	if strings.HasPrefix(path, "/api/coordinator") {
		return p.Role == RoleOperator
	}
	if path == "/api/ingest" {
		return p.Role == RoleOperator || p.Role == RoleConnector
	}
	if allowed, matched := defaultRouteRegistry.Authorize(p.Role, method, path); matched {
		return allowed
	}
	if p.Role == RoleOperator {
		return true
	}
	if p.Role != RoleAgent {
		return false
	}
	switch {
	case path == "/api/revision" && method == http.MethodGet:
		return true
	case path == "/api/state" && method == http.MethodGet:
		return true
	case path == "/api/action" && method == http.MethodPost:
		return true
	case method == http.MethodGet && (path == "/api/agent/coordinator/intake" || isSingleSubpath(path, "/api/agent/coordinator/intake/")):
		return true
	case method == http.MethodGet && (path == "/api/agent/coordinator/fleet/status" || isSingleSubpath(path, "/api/agent/coordinator/fleet/logs/")):
		return true
	case method == http.MethodGet && (path == "/api/agent/coordinator/journal" || isSingleSubpath(path, "/api/agent/coordinator/journal/")):
		return true
	default:
		return false
	}
}

func isSingleSubpath(path, prefix string) bool {
	rest, ok := strings.CutPrefix(path, prefix)
	return ok && rest != "" && !strings.Contains(rest, "/")
}

func readState(a *App) func(context.Context) (json.RawMessage, error) {
	return func(ctx context.Context) (json.RawMessage, error) {
		var raw json.RawMessage
		err := a.db.QueryRow(ctx, stateQuery).Scan(&raw)
		return raw, err
	}
}

func reportL4Codes() observability.L4Codes {
	return observability.L4Codes{
		MissingCmd:  l4CodeMissingCmd,
		CheckFailed: l4CodeCheckFailed,
		DirtyEval:   l4CodeDirtyEval,
	}
}

type testReports struct {
	Metrics *observability.Metrics
}

func reportsFor(a *App) testReports {
	if a == nil {
		return testReports{Metrics: &observability.Metrics{SkillSHA: currentSkillSHA}}
	}
	m := &observability.Metrics{DB: a.db, Project: a.project, SkillSHA: currentSkillSHA}
	if a.db != nil {
		m.Reports = observability.NewReports(a.db, readState(a), reportL4Codes())
	}
	return testReports{Metrics: m}
}

func mustLoadMigrationSQL(name string) string {
	return desktest.LoadMigrationSQL(&testing.T{}, name)
}

type testMigrations struct {
	db *pgxpool.Pool
}

func migrationsFor(a *App) *testMigrations {
	return &testMigrations{db: a.db}
}

func (m *testMigrations) migrate(ctx context.Context) ([]*goose.MigrationResult, error) {
	res, _, err := m.migrateWithTrace(ctx)
	return res, err
}

func (m *testMigrations) migrateWithTrace(ctx context.Context) ([]*goose.MigrationResult, []string, error) {
	t := &testing.T{}
	var hasBase bool
	if err := m.db.QueryRow(ctx, "SELECT to_regclass('ctx_next.desk_meta') IS NOT NULL").Scan(&hasBase); err != nil {
		return nil, nil, err
	}
	if !hasBase {
		if err := applyBaseTestSchema(t, ctx, m.db); err != nil {
			return nil, nil, err
		}
	}
	return desktest.MigrateWithTrace(t, ctx, m.db)
}

func applyBaseTestSchema(t testing.TB, ctx context.Context, db *pgxpool.Pool) error {
	if _, err := db.Exec(ctx, desktest.LoadMigrationSQL(t, "000_create_schema.sql")); err != nil {
		return err
	}
	baseSchema := strings.Replace(model.Schema, "CREATE SCHEMA ctx_next;", "CREATE SCHEMA IF NOT EXISTS ctx_next;", 1)
	if _, err := db.Exec(ctx, baseSchema+"\n"+desktest.ReadDeskSQL(t, "tables.sql")); err != nil {
		return fmt.Errorf("apply base schema: %w", err)
	}
	if _, err := db.Exec(ctx, desktest.LoadMigrationSQL(t, "001_reply.sql")); err != nil {
		return err
	}
	if _, err := db.Exec(ctx, desktest.ReadDeskSQL(t, "extensions.sql")); err != nil {
		return fmt.Errorf("apply extensions: %w", err)
	}
	for _, name := range []string{
		"002_commands_and_tree_sha.sql",
		"003_desk_blobs.sql",
		"004_zones_and_telemetry.sql",
		"005_task_close_columns.sql",
		"006_provenance_and_claims.sql",
		"007_result_risk.sql",
		"008_hybrid_search.sql",
		"009_work_run_modes_and_waves.sql",
		"010_track3_git_tables.sql",
		"011_trgm_extension.sql",
		"012_search_trgm_index.sql",
		"015_rebrand_vrn_task_keys.sql",
	} {
		if _, err := db.Exec(ctx, desktest.LoadMigrationSQL(t, name)); err != nil {
			return fmt.Errorf("apply %s: %w", name, err)
		}
	}
	return nil
}

func initTempPGPool(t *testing.T, _ string) (*pgxpool.Pool, string) {
	t.Helper()
	requireDeskPostgres(t)
	name, pool := pgSuite.Database(t, "")
	return pool, name
}

func mustExec(t testing.TB, ctx context.Context, pool *pgxpool.Pool, query string, args ...any) {
	t.Helper()
	desktest.MustExec(t, ctx, pool, query, args...)
}

func assertTablesExist(t *testing.T, ctx context.Context, pool *pgxpool.Pool, tables ...string) {
	t.Helper()
	for _, tbl := range tables {
		var exists bool
		if err := pool.QueryRow(ctx, "SELECT to_regclass($1) IS NOT NULL", tbl).Scan(&exists); err != nil {
			t.Fatalf("check table %s: %v", tbl, err)
		}
		if !exists {
			t.Fatalf("expected %s to exist", tbl)
		}
	}
}

func assertRepeatMigrateNoop(t *testing.T, ctx context.Context, app *App) {
	t.Helper()
	results, trace, err := migrationsFor(app).migrateWithTrace(ctx)
	if err != nil {
		t.Fatalf("repeat migrateWithTrace failed: %v", err)
	}
	if len(results) != 0 {
		t.Fatalf("expected 0 goose migrations on repeat run, got %d", len(results))
	}
	allowed := map[string]bool{"000_create_schema.sql": true, "011_trgm_extension.sql": true, "012_search_trgm_index.sql": true}
	for _, name := range trace {
		if !allowed[name] {
			t.Fatalf("unexpected schema migration %s re-applied on already-migrated DB: %v", name, trace)
		}
	}
}
