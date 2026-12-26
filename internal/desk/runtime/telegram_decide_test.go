package runtime

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"vernier/internal/desk/coord"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
)

type fakeDecideDB struct {
	deskRev     int64
	deskRevErr  error
	hasDecision bool
	hasDecErr   error
	inboxTaskID string
	inboxErr    error
	cardStatus  string
	cardErr     error
}

type fakeDecideRow struct {
	scanFn func(dest ...any) error
}

func (r fakeDecideRow) Scan(dest ...any) error { return r.scanFn(dest...) }

func (f *fakeDecideDB) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, errors.New("unexpected Exec in fakeDecideDB")
}

func (f *fakeDecideDB) Query(context.Context, string, ...any) (pgx.Rows, error) {
	return nil, errors.New("unexpected Query in fakeDecideDB")
}

func (f *fakeDecideDB) CopyFrom(context.Context, pgx.Identifier, []string, pgx.CopyFromSource) (int64, error) {
	return 0, errors.New("unexpected CopyFrom in fakeDecideDB")
}

func (f *fakeDecideDB) QueryRow(_ context.Context, query string, _ ...any) pgx.Row {
	switch {
	case strings.Contains(query, "GetDeskRev"):
		return fakeDecideRow{scanFn: func(dest ...any) error {
			if f.deskRevErr != nil {
				return f.deskRevErr
			}
			*(dest[0].(*int64)) = f.deskRev
			return nil
		}}
	case strings.Contains(query, "AutonomyHasDecision"):
		return fakeDecideRow{scanFn: func(dest ...any) error {
			if f.hasDecErr != nil {
				return f.hasDecErr
			}
			*(dest[0].(*bool)) = f.hasDecision
			return nil
		}}
	case strings.Contains(query, "SubmitGetInboxTaskID"):
		return fakeDecideRow{scanFn: func(dest ...any) error {
			if f.inboxErr != nil {
				return f.inboxErr
			}
			*(dest[0].(*string)) = f.inboxTaskID
			return nil
		}}
	case strings.Contains(query, "CoordinatorCardGetByID"):
		return fakeDecideRow{scanFn: func(dest ...any) error {
			if f.cardErr != nil {
				return f.cardErr
			}
			*(dest[15].(*string)) = f.cardStatus
			return nil
		}}
	default:
		return fakeDecideRow{scanFn: func(...any) error {
			return fmt.Errorf("unexpected query in fakeDecideDB: %s", query)
		}}
	}
}

func newTestTelegramDecideBridge(db *fakeDecideDB, applyFn func(ctx context.Context, reviewID, rev int64, action, reason string) error, cardFn func(ctx context.Context, cardID int64, decision string) (string, error)) *TelegramDeskBridge {
	return NewTelegramDeskBridge(TelegramDeskDeps{
		Queries:               func() (*dbgen.Queries, error) { return dbgen.New(db), nil },
		ApplyDecision:         applyFn,
		DecideActionCard:      cardFn,
		ApproveDecisionAction: "approve",
		ReturnDecisionAction:  "return",
	})
}

func TestTelegramDecide(t *testing.T) {
	t.Run("review happy path succeeds on first try", func(t *testing.T) {
		db := &fakeDecideDB{deskRev: 10, inboxTaskID: "task-1"}
		var seenRevs []int64
		bridge := newTestTelegramDecideBridge(db, func(_ context.Context, reviewID, rev int64, action, reason string) error {
			seenRevs = append(seenRevs, rev)
			if reviewID != 42 || action != "approve" || reason != "ok" {
				t.Fatalf("unexpected args: review=%d action=%q reason=%q", reviewID, action, reason)
			}
			return nil
		}, nil)

		reply, err := bridge.DecideReview(context.Background(), 42, 10, "approve", "ok")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if want := "Решение approve для review #42 применено (origin=human_direct)."; reply != want {
			t.Fatalf("reply = %q, want %q", reply, want)
		}
		if len(seenRevs) != 1 || seenRevs[0] != 10 {
			t.Fatalf("seenRevs = %v, want [10]", seenRevs)
		}
	})

	t.Run("review stale retries once with fresh rev when still pending", func(t *testing.T) {
		db := &fakeDecideDB{deskRev: 15, hasDecision: false, inboxTaskID: "task-1"}
		var seenRevs []int64
		bridge := newTestTelegramDecideBridge(db, func(_ context.Context, _ int64, rev int64, _, _ string) error {
			seenRevs = append(seenRevs, rev)
			if rev == 10 {
				return deskkit.Stale
			}
			if rev == 15 {
				return nil
			}
			return fmt.Errorf("unexpected rev %d", rev)
		}, nil)

		reply, err := bridge.DecideReview(context.Background(), 42, 10, "approve", "")
		if err != nil {
			t.Fatalf("unexpected error after fresh rev retry: %v", err)
		}
		if want := "Решение approve для review #42 применено (origin=human_direct)."; reply != want {
			t.Fatalf("reply = %q, want %q", reply, want)
		}
		if len(seenRevs) != 2 || seenRevs[0] != 10 || seenRevs[1] != 15 {
			t.Fatalf("seenRevs = %v, want [10 15]", seenRevs)
		}
	})
}

func TestTelegramDecideReviewStaleAndResolved(t *testing.T) {
	t.Run("stale already decided returns clean reply", func(t *testing.T) {
		db := &fakeDecideDB{deskRev: 15, hasDecision: true, inboxErr: pgx.ErrNoRows}
		calls := 0
		bridge := newTestTelegramDecideBridge(db, func(_ context.Context, _, _ int64, _, _ string) error {
			calls++
			return deskkit.Stale
		}, nil)

		reply, err := bridge.DecideReview(context.Background(), 42, 10, "approve", "")
		if err != nil {
			t.Fatalf("expected nil error for already decided review, got: %v", err)
		}
		if want := "✅ Решение по review #42 уже принято ранее."; reply != want {
			t.Fatalf("reply = %q, want %q", reply, want)
		}
		if strings.Contains(reply, "Обновите страницу") || calls != 1 {
			t.Fatalf("unexpected reply=%q calls=%d", reply, calls)
		}
	})

	t.Run("stale persists after retry returns telegram-native pending error", func(t *testing.T) {
		db := &fakeDecideDB{deskRev: 15, hasDecision: false, inboxTaskID: "task-1"}
		var seenRevs []int64
		bridge := newTestTelegramDecideBridge(db, func(_ context.Context, _, rev int64, _, _ string) error {
			seenRevs = append(seenRevs, rev)
			return deskkit.Stale
		}, nil)

		_, err := bridge.DecideReview(context.Background(), 42, 10, "approve", "")
		assertTelegramPendingError(t, err)
		if len(seenRevs) != 2 || seenRevs[0] != 10 || seenRevs[1] != 15 {
			t.Fatalf("seenRevs = %v, want [10 15]", seenRevs)
		}
	})

	t.Run("pgx.ErrNoRows and not-current return clean already-decided reply", func(t *testing.T) {
		cases := []struct {
			name string
			err  error
		}{
			{name: "pgx.ErrNoRows", err: pgx.ErrNoRows},
			{name: "wrapped pgx.ErrNoRows", err: fmt.Errorf("lock inbox: %w", pgx.ErrNoRows)},
			{name: "raw no rows text", err: errors.New("no rows in result set")},
			{name: "not current or not assigned", err: errors.New("ERROR: not current or not assigned (SQLSTATE P0001)")},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				db := &fakeDecideDB{deskRev: 15, hasDecision: true, inboxErr: pgx.ErrNoRows}
				bridge := newTestTelegramDecideBridge(db, func(_ context.Context, _, _ int64, _, _ string) error {
					return tc.err
				}, nil)

				reply, err := bridge.DecideReview(context.Background(), 77, 10, "approve", "")
				if err != nil {
					t.Fatalf("expected nil error for %s, got: %v", tc.name, err)
				}
				if want := "✅ Решение по review #77 уже принято ранее."; reply != want {
					t.Fatalf("reply = %q, want %q", reply, want)
				}
				if strings.Contains(strings.ToLower(reply), "no rows in result set") {
					t.Fatalf("reply leaked raw pgx error: %q", reply)
				}
			})
		}
	})
}

func TestTelegramDecideActionCard(t *testing.T) {
	t.Run("deskkit.Stale", func(t *testing.T) {
		bridge := newTestTelegramDecideBridge(&fakeDecideDB{cardStatus: "expired"}, nil, func(_ context.Context, _ int64, _ string) (string, error) {
			return "", deskkit.Stale
		})
		_, err := bridge.DecideActionCard(context.Background(), 7, "approve")
		assertTelegramPendingError(t, err)
	})

	t.Run("ErrChiefCardConflict expired", func(t *testing.T) {
		bridge := newTestTelegramDecideBridge(&fakeDecideDB{cardStatus: "expired"}, nil, func(_ context.Context, _ int64, _ string) (string, error) {
			return "", coord.ChiefConflictError{Message: "срок актуальности карточки истёк (expired)"}
		})
		_, err := bridge.DecideActionCard(context.Background(), 8, "approve")
		assertTelegramPendingError(t, err)
	})

	t.Run("ErrChiefCardConflict already accepted", func(t *testing.T) {
		bridge := newTestTelegramDecideBridge(&fakeDecideDB{cardStatus: "accepted"}, nil, func(_ context.Context, _ int64, _ string) (string, error) {
			return "", coord.ChiefConflictError{Message: "карточка #9 уже имеет статус accepted"}
		})
		reply, err := bridge.DecideActionCard(context.Background(), 9, "approve")
		if err != nil {
			t.Fatalf("expected nil error for already accepted card, got: %v", err)
		}
		if want := "✅ Карточка #9 уже обработана ранее."; reply != want {
			t.Fatalf("reply = %q, want %q", reply, want)
		}
	})

	t.Run("pgx.ErrNoRows", func(t *testing.T) {
		bridge := newTestTelegramDecideBridge(&fakeDecideDB{cardErr: pgx.ErrNoRows}, nil, func(_ context.Context, _ int64, _ string) (string, error) {
			return "", pgx.ErrNoRows
		})
		reply, err := bridge.DecideActionCard(context.Background(), 10, "dismiss")
		if err != nil {
			t.Fatalf("expected nil error for pgx.ErrNoRows card, got: %v", err)
		}
		if want := "✅ Карточка #10 уже обработана ранее."; reply != want {
			t.Fatalf("reply = %q, want %q", reply, want)
		}
		if strings.Contains(strings.ToLower(reply), "no rows in result set") {
			t.Fatalf("reply leaked raw pgx error: %q", reply)
		}
	})
}

func assertTelegramPendingError(t *testing.T, err error) {
	t.Helper()
	if err == nil {
		t.Fatal("expected telegram-native pending error, got nil")
	}
	if !strings.Contains(err.Error(), "/pending") {
		t.Fatalf("expected /pending hint in error, got: %q", err.Error())
	}
	if strings.Contains(err.Error(), "Обновите страницу") {
		t.Fatalf("error leaked web UI text: %q", err.Error())
	}
}
