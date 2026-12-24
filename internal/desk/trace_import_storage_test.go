package desk

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"vernier/internal/desk/coord"
	"vernier/internal/desk/dbgen"
)

const (
	importEpisodeMigration = "046_imported_episodes.sql"
	testCanonicalTrace     = `{"schema_version":1,"coverage":"none","total_steps":0,"test_runs":0,"test_runs_passed":0,"test_runs_failed":0,"edits_after_last_test":0}`
)

func TestImportedEpisodeJournalIsolationPG17(t *testing.T) {
	for _, mode := range []string{"fresh", "upgrade"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			pool := newTraceImportTestDB(t)
			app := &App{db: pool, project: "repo"}
			migrations := migrationsFor(app)
			if mode == "upgrade" {
				if _, _, err := migrations.migrateWithExtraFS(ctx, preImportEpisodeMigrations(t), extraMigrationsDir); err != nil {
					t.Fatal(err)
				}
			}
			var nativeBefore []string
			if mode == "upgrade" {
				bindTraceImportTestProject(t, app)
				nativeBefore = seedNativeTraceJournal(t, pool)
			}
			if _, trace, err := migrations.migrateWithTrace(ctx); err != nil || !slices.Contains(trace, importEpisodeMigration) {
				t.Fatalf("migration 045 was not applied in %s mode: %v, trace %v", mode, err, trace)
			}
			if mode == "fresh" {
				bindTraceImportTestProject(t, app)
				nativeBefore = seedNativeTraceJournal(t, pool)
			}

			queries := dbgen.New(pool)
			args := traceImportParams(app.identity.ProjectID)
			assertTraceImportRows(t, queries, args, 1)
			assertRepeatMigrateNoop(t, ctx, app)
			assertStoredTraceImport(t, pool, args)
			id := assertRowInt(t, ctx, pool, "SELECT id FROM coordinator_journal WHERE kind = 'external_episode'", -1)
			assertExternalEpisodeHidden(t, queries, int64(id))
			assertExternalEpisodeCannotBePinned(t, pool, int64(id))
			nativeAfter := nativeTraceJournalSnapshot(t, pool)
			if !slices.Equal(nativeBefore, nativeAfter) {
				t.Fatalf("native journal changed: before %v, after %v", nativeBefore, nativeAfter)
			}
		})
	}
}

func newTraceImportTestDB(t *testing.T) *pgxpool.Pool {
	t.Helper()
	pool, _ := initTempPGPool(t, "vrn-trace-import-")
	assertRowInt(t, t.Context(), pool, "SELECT current_setting('server_version_num')::integer / 10000", 17)
	return pool
}

func preImportEpisodeMigrations(t *testing.T) fs.FS {
	t.Helper()
	entries, err := fs.ReadDir(extraMigrationFS, extraMigrationsDir)
	if err != nil {
		t.Fatal(err)
	}
	files := fstest.MapFS{}
	for _, entry := range entries {
		if entry.IsDir() || entry.Name() >= importEpisodeMigration {
			continue
		}
		name := path.Join(extraMigrationsDir, entry.Name())
		data, err := fs.ReadFile(extraMigrationFS, name)
		if err != nil {
			t.Fatal(err)
		}
		files[name] = &fstest.MapFile{Data: data}
	}
	return files
}

func seedNativeTraceJournal(t *testing.T, pool *pgxpool.Pool) []string {
	t.Helper()
	mustExec(t, t.Context(), pool, `
		INSERT INTO coordinator_journal (entry_date, kind, title, body_markdown, pinned, task_key)
		VALUES ('2026-07-07', 'operator_note', 'Native note', 'Native journal body', true, ''),
		       ('2026-07-07', 'chronicle_note', 'Native chronicle', 'Native grounding', false, 'VRN-1062')`)
	return nativeTraceJournalSnapshot(t, pool)
}

func nativeTraceJournalSnapshot(t *testing.T, pool *pgxpool.Pool) []string {
	t.Helper()
	rows, err := pool.Query(t.Context(), `
		SELECT (to_jsonb(j) - ARRAY['import_project_id', 'import_source', 'import_provenance',
			'import_observed_at', 'import_dedup_key', 'import_trace'])::text
		FROM coordinator_journal j WHERE kind <> 'external_episode' ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	return snapshot
}

func bindTraceImportTestProject(t *testing.T, app *App) {
	t.Helper()
	ctx := t.Context()
	if err := pgx.BeginFunc(ctx, app.db, func(tx pgx.Tx) error { return bindProject(app, ctx, tx, true) }); err != nil {
		t.Fatal(err)
	}
}

func traceImportParams(projectID string) dbgen.InsertImportedEpisodeParams {
	return dbgen.InsertImportedEpisodeParams{
		DeskProjectID:  projectID,
		Source:         "codex",
		ObservedAt:     time.Date(2026, 7, 8, 0, 15, 0, 0, time.FixedZone("east", 3600)),
		CanonicalTrace: testCanonicalTrace,
	}
}

func assertStoredTraceImport(t *testing.T, pool *pgxpool.Pool, args dbgen.InsertImportedEpisodeParams) {
	t.Helper()
	assertTraceImportCount(t, pool, `
		SELECT count(*) FROM coordinator_journal
		WHERE kind = 'external_episode' AND import_project_id = $1 AND import_source = $2
			AND import_provenance = 'untrusted' AND import_observed_at = $3
			AND import_trace::text = $4 AND import_dedup_key = $5
			AND entry_date = DATE '2026-07-07' AND NOT pinned`,
		args.DeskProjectID, args.Source, args.ObservedAt, args.CanonicalTrace,
		fmt.Sprintf("trace:%x", sha256.Sum256([]byte(args.CanonicalTrace))))
}

func assertExternalEpisodeHidden(t *testing.T, queries *dbgen.Queries, id int64) {
	t.Helper()
	ctx := t.Context()
	for _, tc := range []struct {
		kind  string
		total int
	}{{"", 2}, {"external_episode", 0}} {
		rows, err := queries.CoordinatorJournalList(ctx, dbgen.CoordinatorJournalListParams{
			KindFilter: tc.kind, RowLimit: 10,
		})
		total, countErr := queries.CoordinatorJournalCount(ctx, dbgen.CoordinatorJournalCountParams{KindFilter: tc.kind})
		if err != nil || countErr != nil || len(rows) != tc.total || total != int64(tc.total) {
			t.Fatalf("kind %q: listed %d, counted %d, errors %v / %v", tc.kind, len(rows), total, err, countErr)
		}
	}
	if _, err := queries.CoordinatorJournalGetByID(ctx, id); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("general journal lookup returned %v", err)
	}
	if _, err := queries.CoordinatorJournalGetChronicleMeta(ctx, id); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("chronicle metadata lookup returned %v", err)
	}
	if rows, err := queries.CoordinatorJournalListByDate(ctx, "2026-07-07"); err != nil || len(rows) != 2 {
		t.Fatalf("journal mirror read returned %d rows, error %v", len(rows), err)
	}
	grounding, err := queries.CoordinatorJournalListChronicleForContext(ctx, dbgen.CoordinatorJournalListChronicleForContextParams{RowLimit: 10})
	if err != nil || len(grounding) != 1 || grounding[0].Title != "Native chronicle" {
		t.Fatalf("grounding read returned %v, error %v", grounding, err)
	}
	pinned, err := queries.CoordinatorJournalListPinned(ctx, 10)
	if err != nil || len(pinned) != 1 || pinned[0].Title != "Native note" {
		t.Fatalf("pinned journal read returned %v, error %v", pinned, err)
	}
	recent, err := queries.CoordinatorJournalListRecent(ctx, 10)
	if err != nil || len(recent) != 2 {
		t.Fatalf("recent journal read returned %v, error %v", recent, err)
	}
	prompt := coord.JournalContext(ctx, queries)
	if len(prompt) != 1 || prompt[0].Title != "Native note" {
		t.Fatalf("prompt journal context returned %v", prompt)
	}
	if _, err := queries.CoordinatorJournalSetPinned(ctx, dbgen.CoordinatorJournalSetPinnedParams{ID: id, Pinned: true}); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("journal pin returned %v", err)
	}
}

func assertExternalEpisodeCannotBePinned(t *testing.T, pool *pgxpool.Pool, id int64) {
	t.Helper()
	_, err := pool.Exec(t.Context(), "UPDATE coordinator_journal SET pinned = true WHERE id = $1", id)
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.ConstraintName != "coordinator_journal_external_episode_check" {
		t.Fatalf("database pin returned %v", err)
	}
}

func TestImportedEpisodeDeduplicationPG17(t *testing.T) {
	pool := newTraceImportTestDB(t)
	app := &App{db: pool, project: "first"}
	if _, err := migrationsFor(app).migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	bindTraceImportTestProject(t, app)
	queries := dbgen.New(pool)
	args := traceImportParams(app.identity.ProjectID)
	const otherTrace = `{"schema_version":1,"coverage":"partial_no_reads","total_steps":1,"test_runs":0,"test_runs_passed":0,"test_runs_failed":0,"edits_after_last_test":0}`

	t.Run("canonical digest", func(t *testing.T) {
		raceTraceImports(t, queries, args)
		assertStoredTraceImport(t, pool, args)
		distinct := args
		distinct.CanonicalTrace = otherTrace
		assertTraceImportRows(t, queries, distinct, 1)
	})
	t.Run("session hash", func(t *testing.T) {
		args := args
		// Equal digest bytes still fall into distinct session and trace key domains.
		args.SessionIDHash = fmt.Sprintf("%x", sha256.Sum256([]byte(args.CanonicalTrace)))
		raceTraceImports(t, queries, args)
		retry := args
		retry.CanonicalTrace = otherTrace
		retry.ObservedAt = args.ObservedAt.Add(time.Hour)
		assertTraceImportRows(t, queries, retry, 0)
		assertTraceImportCount(t, pool, `
			SELECT count(*) FROM coordinator_journal WHERE import_dedup_key = $1
				AND import_trace::text = $2 AND import_observed_at = $3`,
			"session:"+args.SessionIDHash, args.CanonicalTrace, args.ObservedAt)

		otherSource := args
		otherSource.Source = "claude"
		assertTraceImportRows(t, queries, otherSource, 1)
		assertTraceImportRows(t, queries, otherSource, 0)

		var otherProjectID string
		if err := pool.QueryRow(t.Context(), "INSERT INTO desk_project (repo) VALUES ('second') RETURNING project_id").Scan(&otherProjectID); err != nil {
			t.Fatal(err)
		}
		otherProject := args
		otherProject.DeskProjectID = otherProjectID
		assertTraceImportRows(t, queries, otherProject, 1)
		assertTraceImportRows(t, queries, otherProject, 0)
	})
	assertRowInt(t, t.Context(), pool, "SELECT count(*) FROM coordinator_journal WHERE kind = 'external_episode'", 5)
}

func assertTraceImportCount(t *testing.T, pool *pgxpool.Pool, query string, args ...any) {
	t.Helper()
	var count int
	if err := pool.QueryRow(t.Context(), query, args...).Scan(&count); err != nil || count != 1 {
		t.Fatalf("matching import rows = %d, error %v, want one row", count, err)
	}
}

func raceTraceImports(t *testing.T, queries *dbgen.Queries, args dbgen.InsertImportedEpisodeParams) {
	t.Helper()
	const workers = 12
	type result struct {
		rows int64
		err  error
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	start := make(chan struct{})
	results := make(chan result, workers)
	for range workers {
		go func() {
			<-start
			rows, err := queries.InsertImportedEpisode(ctx, args)
			results <- result{rows, err}
		}()
	}
	close(start)
	var inserted int64
	for range workers {
		res := <-results
		if res.err != nil || (res.rows != 0 && res.rows != 1) {
			t.Errorf("concurrent insert returned %d rows, error %v", res.rows, res.err)
		}
		inserted += res.rows
	}
	if inserted != 1 {
		t.Fatalf("concurrent inserts created %d rows, want 1", inserted)
	}
	assertTraceImportRows(t, queries, args, 0)
}

func assertTraceImportRows(t *testing.T, queries *dbgen.Queries, args dbgen.InsertImportedEpisodeParams, want int64) {
	t.Helper()
	if rows, err := queries.InsertImportedEpisode(t.Context(), args); err != nil || rows != want {
		t.Fatalf("insert returned %d rows, error %v, want %d rows", rows, err, want)
	}
}
