package transaction_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"vernier/internal/desk/transaction"
)

func TestCloseTaskRejectsSupersedeCycle(t *testing.T) {
	pool, _ := initTempPGPool(t, "")
	svc := &transaction.Services{DB: pool}
	t.Run("self reference by task number", func(t *testing.T) {
		a := createSupersedeTestTask(t, pool, svc)
		var number int
		if err := pool.QueryRow(t.Context(), `SELECT number FROM item WHERE task_id = $1::uuid`, a).Scan(&number); err != nil {
			t.Fatal(err)
		}
		assertSupersedeProblem(t, trySupersede(t.Context(), pool, svc, a, fmt.Sprintf("VRN-%d", number)), "самой себя")
		assertSupersedeState(t, pool, a, "", "")
	})
	t.Run("two and three task cycles", func(t *testing.T) {
		for _, size := range []int{2, 3} {
			t.Run(fmt.Sprint(size), func(t *testing.T) {
				tasks := make([]string, size)
				for i := range tasks {
					tasks[i] = createSupersedeTestTask(t, pool, svc)
				}
				for i := 1; i < len(tasks); i++ {
					if err := trySupersede(t.Context(), pool, svc, tasks[i-1], tasks[i]); err != nil {
						t.Fatal(err)
					}
				}
				last := tasks[len(tasks)-1]
				assertSupersedeProblem(t, trySupersede(t.Context(), pool, svc, last, tasks[0]), "цикл")
				assertSupersedeState(t, pool, last, "", "")
			})
		}
	})
	t.Run("valid chain ending in an empty or legacy reference", func(t *testing.T) {
		for _, terminal := range []struct{ name, ref string }{
			{"empty", ""},
			{"external", "external-ref"},
			{"missing UUID", "11111111-1111-4111-8111-111111111111"},
		} {
			t.Run(terminal.name, func(t *testing.T) {
				a := createSupersedeTestTask(t, pool, svc)
				b := createSupersedeTestTask(t, pool, svc)
				c := createSupersedeTestTask(t, pool, svc)
				if terminal.ref == "" {
					if err := trySupersede(t.Context(), pool, svc, c, ""); err != nil {
						t.Fatal(err)
					}
				} else if _, err := pool.Exec(t.Context(), `UPDATE task SET closed_status = 'superseded',
					superseded_by_task = $1 WHERE id = $2::uuid`, terminal.ref, c); err != nil {
					t.Fatal(err)
				}
				if err := trySupersede(t.Context(), pool, svc, b, c); err != nil {
					t.Fatal(err)
				}
				if err := trySupersede(t.Context(), pool, svc, a, b); err != nil {
					t.Fatal(err)
				}
				assertSupersedeState(t, pool, a, "superseded", b)
				assertSupersedeState(t, pool, b, "superseded", c)
				assertSupersedeState(t, pool, c, "superseded", terminal.ref)
			})
		}
	})
	t.Run("already cyclic target chain", func(t *testing.T) {
		a := createSupersedeTestTask(t, pool, svc)
		b := createSupersedeTestTask(t, pool, svc)
		c := createSupersedeTestTask(t, pool, svc)
		if err := trySupersede(t.Context(), pool, svc, b, c); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(t.Context(), `UPDATE task SET closed_status = 'superseded', superseded_by_task = $1 WHERE id = $2::uuid`, b, c); err != nil {
			t.Fatal(err)
		}
		assertSupersedeProblem(t, trySupersede(t.Context(), pool, svc, a, b), "цикл")
		assertSupersedeState(t, pool, a, "", "")
	})
	t.Run("concurrent mutual close", func(t *testing.T) {
		testConcurrentSupersedeCycle(t, pool, svc)
	})
}

func createSupersedeTestTask(t *testing.T, pool *pgxpool.Pool, svc *transaction.Services) string {
	t.Helper()
	ctx := t.Context()
	var id string
	if err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		var err error
		id, err = svc.NewWork(ctx, tx).Apply(Command{Action: "create", Title: "Replacement cycle test"}, &transaction.Result{}, nil)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return id
}

func trySupersede(ctx context.Context, pool *pgxpool.Pool, svc *transaction.Services, source, target string) error {
	return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		return applySupersede(ctx, svc, tx, source, target)
	})
}

func applySupersede(ctx context.Context, svc *transaction.Services, tx pgx.Tx, source, target string) error {
	_, err := svc.NewWork(ctx, tx).Apply(Command{
		Action: "close_task", Task: source, Status: "superseded", SupersededBy: target,
	}, &transaction.Result{}, nil)
	return err
}

func assertSupersedeProblem(t *testing.T, err error, detail string) {
	t.Helper()
	var rejected problem
	if !errors.As(err, &rejected) || !strings.Contains(rejected.Error(), detail) {
		t.Fatalf("expected close rejection containing %q, got %v", detail, err)
	}
}

func assertSupersedeState(t *testing.T, pool *pgxpool.Pool, id, wantStatus, wantTarget string) {
	t.Helper()
	var status, target string
	if err := pool.QueryRow(t.Context(), `SELECT COALESCE(closed_status, ''), COALESCE(superseded_by_task, '')
		FROM task WHERE id = $1::uuid`, id).Scan(&status, &target); err != nil {
		t.Fatal(err)
	}
	if status != wantStatus || target != wantTarget {
		t.Fatalf("task %s: got status %q and target %q, want %q and %q", id, status, target, wantStatus, wantTarget)
	}
}

func testConcurrentSupersedeCycle(t *testing.T, pool *pgxpool.Pool, svc *transaction.Services) {
	t.Helper()
	a := createSupersedeTestTask(t, pool, svc)
	b := createSupersedeTestTask(t, pool, svc)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	first, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Rollback(t.Context())
	if err := applySupersede(ctx, svc, first, a, b); err != nil {
		t.Fatal(err)
	}
	second, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	firstPID, secondPID := first.Conn().PgConn().PID(), second.Conn().PgConn().PID()
	result := make(chan error, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer second.Rollback(t.Context())
		err := applySupersede(ctx, svc, second, b, a)
		if err == nil {
			err = second.Commit(ctx)
		}
		result <- err
	}()
	defer func() {
		cancel()
		<-done
	}()

	// Verify the second close is blocked by the first while its replacement is uncommitted.
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		var blocked bool
		if err := first.QueryRow(ctx, `SELECT $1::int = ANY(pg_blocking_pids($2::int))`, firstPID, secondPID).Scan(&blocked); err != nil {
			t.Fatal(err)
		}
		if blocked {
			break
		}
		select {
		case err := <-result:
			t.Fatalf("mutual close returned before the first transaction committed: %v", err)
		case <-ctx.Done():
			t.Fatal("mutual close did not wait for the first transaction")
		case <-ticker.C:
		}
	}
	if err := first.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	assertSupersedeProblem(t, <-result, "цикл")
	assertSupersedeState(t, pool, a, "superseded", b)
	assertSupersedeState(t, pool, b, "", "")
}
