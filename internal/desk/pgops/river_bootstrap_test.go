package pgops_test

import (
	"context"
	"errors"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"

	"vernier/internal/desk/desktest"
	"vernier/internal/desk/pgops"
)

func TestRiverBootstrap(t *testing.T) {
	requireDeskPostgres(t)
	socket := desktest.TempDeskDir(t, "vrn-river-bootstrap-")
	app, err := Open(t.Context(), socket, "", "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	desktest.AssertRowInt(t, t.Context(), app.db, `SELECT current_setting('server_version_num')::int / 10000`, 17)

	t.Run("concurrent and repeated migrations", func(t *testing.T) {
		testRiverBootstrapMigrations(t, app.db)
	})
	t.Run("graceful stop and restart", func(t *testing.T) {
		testRiverBootstrapLifecycle(t, app.db)
	})
}

func testRiverBootstrapMigrations(t *testing.T, pool *pgxpool.Pool) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	config := pool.Config()
	config.MaxConns = 1
	config.ConnConfig.RuntimeParams["search_path"] = "public,pg_catalog"
	single, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	defer single.Close()

	const attempts = 4
	results := make(chan error, attempts)
	start := make(chan struct{})
	for range attempts {
		go func() {
			<-start
			_, err := pgops.BootstrapRiver(ctx, single, river.Config{})
			results <- err
		}()
	}
	close(start)
	for range attempts {
		if err := <-results; err != nil {
			t.Errorf("concurrent bootstrap: %v", err)
		}
	}
	if t.Failed() {
		return
	}
	versions := riverBootstrapVersions(t, ctx, pool)
	if _, err := pgops.BootstrapRiver(ctx, single, river.Config{}); err != nil {
		t.Fatal(err)
	}
	if got := riverBootstrapVersions(t, ctx, pool); !reflect.DeepEqual(got, versions) {
		t.Fatalf("repeated bootstrap changed migration history: got %v, want %v", got, versions)
	}
	desktest.AssertRowInt(t, ctx, pool, `SELECT count(*) FROM information_schema.tables
		WHERE table_schema = 'ctx_next' AND table_name IN ('river_job', 'river_migration')`, 2)
	desktest.AssertRowInt(t, ctx, pool, `SELECT count(*) FROM information_schema.tables
		WHERE table_schema = 'public' AND left(table_name, 6) = 'river_'`, 0)
	desktest.AssertRowInt(t, ctx, pool, `SELECT schema_version FROM ctx_next.desk_meta WHERE id = 1`, pgops.SupportedSchemaVersion)
}

func riverBootstrapVersions(t *testing.T, ctx context.Context, pool *pgxpool.Pool) []int32 {
	t.Helper()
	var versions []int32
	if err := pool.QueryRow(ctx, `SELECT array_agg(version ORDER BY version) FROM ctx_next.river_migration`).Scan(&versions); err != nil {
		t.Fatal(err)
	}
	if len(versions) == 0 {
		t.Fatal("no River migrations recorded")
	}
	return versions
}

func testRiverBootstrapLifecycle(t *testing.T, pool *pgxpool.Pool) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	entered := make(chan int, 2)
	release := make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	workers := river.NewWorkers()
	river.AddWorker(workers, river.WorkFunc(func(ctx context.Context, job *river.Job[riverTestArgs]) error {
		entered <- job.Args.RecordID
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-release:
			return nil
		}
	}))
	runtime, err := pgops.BootstrapRiver(ctx, pool, river.Config{
		Workers: workers,
		Queues:  map[string]river.QueueConfig{river.QueueDefault: {MaxWorkers: 1}},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		unblock()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := runtime.Stop(ctx); err != nil {
			t.Errorf("cleanup River workers: %v", err)
		}
	})

	if err := runtime.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	insertRiverBootstrapJob(t, ctx, pool, runtime, 1)
	for range 2 {
		if err := runtime.Start(ctx); err != nil {
			t.Fatal(err)
		}
	}
	waitForRiverBootstrapJob(t, ctx, entered, 1)
	stopCtx, cancelStop := context.WithTimeout(ctx, 100*time.Millisecond)
	err = runtime.Stop(stopCtx)
	cancelStop()
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Stop with active work returned %v, want deadline exceeded", err)
	}
	startCtx, cancelStart := context.WithTimeout(ctx, 100*time.Millisecond)
	err = runtime.Start(startCtx)
	cancelStart()
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Start while draining returned %v, want deadline exceeded", err)
	}

	unblock()
	for range 2 {
		if err := runtime.Stop(ctx); err != nil {
			t.Fatal(err)
		}
	}
	desktest.AssertRowInt(t, ctx, pool, `SELECT count(*) FROM ctx_next.river_job WHERE state = 'completed'`, 1)

	runCtx, cancelRun := context.WithCancel(ctx)
	defer cancelRun()
	if err := runtime.Start(runCtx); err != nil {
		t.Fatal(err)
	}
	cancelRun()
	if err := runtime.Start(ctx); err != nil {
		t.Fatal(err)
	}
	insertRiverBootstrapJob(t, ctx, pool, runtime, 2)
	waitForRiverBootstrapJob(t, ctx, entered, 2)
	if err := runtime.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	desktest.AssertRowInt(t, ctx, pool, `SELECT count(*) FROM ctx_next.river_job WHERE state = 'completed' AND attempt = 1`, 2)
}

func insertRiverBootstrapJob(t *testing.T, ctx context.Context, pool *pgxpool.Pool, runtime *pgops.RiverRuntime, id int) {
	t.Helper()
	if err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		_, err := runtime.InsertTx(ctx, tx, riverTestArgs{RecordID: id}, nil)
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func waitForRiverBootstrapJob(t *testing.T, ctx context.Context, entered <-chan int, want int) {
	t.Helper()
	select {
	case got := <-entered:
		if got != want {
			t.Fatalf("worker received record %d, want %d", got, want)
		}
	case <-ctx.Done():
		t.Fatalf("worker did not receive record %d: %v", want, ctx.Err())
	}
}
