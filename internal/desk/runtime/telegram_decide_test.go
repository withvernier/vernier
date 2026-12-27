package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"vernier/internal/coordinator"
	"vernier/internal/desk/coord"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
)

type fakeDecideDB struct {
	deskRev        int64
	deskRevErr     error
	hasDecision    bool
	hasDecErr      error
	inboxTaskID    string
	inboxErr       error
	cardStatus     string
	cardErr        error
	critTaskID     string
	critPart       string
	critGateStatus string
	critGateErr    error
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
	case strings.Contains(query, "ResolveCriticalActionRequest"):
		return fakeDecideRow{scanFn: func(dest ...any) error {
			if f.critTaskID == "" {
				return pgx.ErrNoRows
			}
			*(dest[0].(*string)) = f.critTaskID
			*(dest[1].(*int32)) = 1
			*(dest[2].(*string)) = f.critPart
			*(dest[3].(*string)) = "sha"
			return nil
		}}
	case strings.Contains(query, "CriticalGetGateStatus"):
		return fakeDecideRow{scanFn: func(dest ...any) error {
			if f.critGateErr != nil {
				return f.critGateErr
			}
			*(dest[0].(*string)) = f.critGateStatus
			return nil
		}}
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
		if want := "Решение approve для review #42 применено."; reply != want {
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
		if want := "Решение approve для review #42 применено."; reply != want {
			t.Fatalf("reply = %q, want %q", reply, want)
		}
		if len(seenRevs) != 2 || seenRevs[0] != 10 || seenRevs[1] != 15 {
			t.Fatalf("seenRevs = %v, want [10 15]", seenRevs)
		}
	})
}

func TestTelegramDecideA3AndWakeStream(t *testing.T) {
	t.Run("A3 critical_request stale retries when critical_gate is still pending", func(t *testing.T) {
		db := &fakeDecideDB{
			deskRev:        22,
			hasDecision:    false,
			inboxErr:       pgx.ErrNoRows,
			critTaskID:     "task-a3",
			critPart:       "R1",
			critGateStatus: "pending",
		}
		var seenRevs []int64
		bridge := newTestTelegramDecideBridge(db, func(_ context.Context, _ int64, rev int64, _, _ string) error {
			seenRevs = append(seenRevs, rev)
			if rev == 10 {
				return deskkit.Stale
			}
			if rev == 22 {
				return nil
			}
			return fmt.Errorf("unexpected rev %d", rev)
		}, nil)
		reply, err := bridge.DecideReview(context.Background(), 700, 10, "approve", "")
		if err != nil {
			t.Fatalf("unexpected error for pending A3 retry: %v", err)
		}
		if want := "Решение approve для review #700 применено."; reply != want {
			t.Fatalf("reply = %q, want %q", reply, want)
		}
		if len(seenRevs) != 2 || seenRevs[0] != 10 || seenRevs[1] != 22 {
			t.Fatalf("seenRevs = %v, want [10 22]", seenRevs)
		}
	})

	t.Run("A3 critical_request already approved returns already decided reply", func(t *testing.T) {
		db := &fakeDecideDB{
			deskRev:        22,
			hasDecision:    false,
			inboxErr:       pgx.ErrNoRows,
			critTaskID:     "task-a3",
			critPart:       "R1",
			critGateStatus: "approved",
		}
		bridge := newTestTelegramDecideBridge(db, func(_ context.Context, _ int64, _ int64, _, _ string) error {
			return deskkit.Stale
		}, nil)
		reply, err := bridge.DecideReview(context.Background(), 700, 10, "approve", "")
		if err != nil {
			t.Fatalf("unexpected error for already decided A3: %v", err)
		}
		if want := "✅ Решение по review #700 уже принято ранее."; reply != want {
			t.Fatalf("reply = %q, want %q", reply, want)
		}
	})

	t.Run("RunChiefWakeStream forwards live deltas cleanly", func(t *testing.T) {
		hub := coord.NewChiefTurnStreamHub()
		var deltas []string
		summary, cards, err := RunChiefWakeStream(context.Background(), hub, func(context.Context) (string, int, error) {
			hub.BeginTurn(501, 1, "fast", func() {})
			hub.ObserveEvent(501, coordinator.ParsedEvent{Kind: coordinator.EventDelta, Stream: coordinator.StreamStdout, Delta: "Привет, "})
			hub.ObserveEvent(501, coordinator.ParsedEvent{Kind: coordinator.EventDelta, Stream: coordinator.StreamStdout, Delta: "оператор!"})
			hub.FinishTurn(501, "ok", "Привет, оператор!", "")
			time.Sleep(15 * time.Millisecond)
			return "Привет, оператор!", 1, nil
		}, func(d string) { deltas = append(deltas, d) })
		if err != nil || summary != "Привет, оператор!" || cards != 1 {
			t.Fatalf("RunChiefWakeStream = (%q, %d, %v)", summary, cards, err)
		}
		if got := strings.Join(deltas, ""); got != "Привет, оператор!" {
			t.Fatalf("streamed deltas = %q, want %q", got, "Привет, оператор!")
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

type fakeRows[T any] struct {
	pgx.Rows
	items []T
	idx   int
	scan  func(item T, dest ...any) error
}

func newFakeRows[T any](items []T, scan func(item T, dest ...any) error) pgx.Rows {
	return &fakeRows[T]{items: items, idx: -1, scan: scan}
}

func (r *fakeRows[T]) Close()                 {}
func (r *fakeRows[T]) Err() error             { return nil }
func (r *fakeRows[T]) Next() bool             { r.idx++; return r.idx < len(r.items) }
func (r *fakeRows[T]) Scan(dest ...any) error { return r.scan(r.items[r.idx], dest...) }

type fakeShiftStatusDB struct {
	rev        int64
	activeRuns []dbgen.DayListActiveRunsRow
	lifecycle  []dbgen.DayListLifecycleRequestsRow
	criticals  []dbgen.DayListCriticalPrioritiesRow
	reviews    []dbgen.DayListReviewPrioritiesRow
	questions  []dbgen.DayListQuestionPrioritiesRow
	merges     []dbgen.DayListMergePrioritiesRow
	reviewsErr error
}

func (f *fakeShiftStatusDB) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, errors.New("unexpected Exec in fakeShiftStatusDB")
}

func (f *fakeShiftStatusDB) CopyFrom(context.Context, pgx.Identifier, []string, pgx.CopyFromSource) (int64, error) {
	return 0, errors.New("unexpected CopyFrom in fakeShiftStatusDB")
}

func (f *fakeShiftStatusDB) QueryRow(_ context.Context, query string, _ ...any) pgx.Row {
	switch {
	case strings.Contains(query, "GetDeskRev"):
		return fakeDecideRow{scanFn: func(dest ...any) error {
			*(dest[0].(*int64)) = f.rev
			return nil
		}}
	case strings.Contains(query, "NotifyGetLetterStatusPrivate"):
		return fakeDecideRow{scanFn: func(dest ...any) error {
			*(dest[0].(*string)) = "open"
			*(dest[1].(*bool)) = false
			return nil
		}}
	default:
		return fakeDecideRow{scanFn: func(...any) error {
			return fmt.Errorf("unexpected QueryRow in fakeShiftStatusDB: %s", query)
		}}
	}
}

func (f *fakeShiftStatusDB) Query(_ context.Context, query string, _ ...any) (pgx.Rows, error) {
	switch {
	case strings.Contains(query, "DayListActiveRuns"):
		return newFakeRows(f.activeRuns, func(row dbgen.DayListActiveRunsRow, d ...any) error {
			*(d[0].(*int64)), *(d[1].(*int32)), *(d[2].(*string)) = row.ID, row.Number, row.Part
			*(d[3].(*string)), *(d[4].(*string)) = row.Branch, row.Holder
			*(d[5].(*int64)), *(d[6].(*int64)), *(d[7].(*int64)), *(d[8].(*float64)) = row.TokensIn, row.TokensOut, row.DurationMs, row.CostUsd
			return nil
		}), nil
	case strings.Contains(query, "DayListLifecycleRequests"):
		return newFakeRows(f.lifecycle, func(row dbgen.DayListLifecycleRequestsRow, d ...any) error {
			*(d[0].(*int32)), *(d[1].(*int64)), *(d[2].(*int32)), *(d[3].(*string)) = row.Number, row.ID, row.PlanRev, row.Part
			*(d[4].(*time.Time)), *(d[5].(*json.RawMessage)) = row.RequestedAt, row.Commits
			*(d[6].(*string)), *(d[7].(*string)), *(d[8].(**time.Time)) = row.Verdict, row.Reason, row.DecidedAt
			return nil
		}), nil
	case strings.Contains(query, "DayListCriticalPriorities"):
		return newFakeRows(f.criticals, func(row dbgen.DayListCriticalPrioritiesRow, d ...any) error {
			*(d[0].(*int64)), *(d[1].(*int32)), *(d[2].(*string)), *(d[3].(*string)) = row.LetterID, row.Number, row.Part, row.ChangeText
			return nil
		}), nil
	case strings.Contains(query, "DayListReviewPriorities"):
		if f.reviewsErr != nil {
			return nil, f.reviewsErr
		}
		return newFakeRows(f.reviews, func(row dbgen.DayListReviewPrioritiesRow, d ...any) error {
			*(d[0].(*int64)), *(d[1].(*string)), *(d[2].(*string)), *(d[3].(*int32)), *(d[4].(*string)) = row.ID, row.Kind, row.Part, row.Number, row.Title
			return nil
		}), nil
	case strings.Contains(query, "DayListQuestionPriorities"):
		return newFakeRows(f.questions, func(row dbgen.DayListQuestionPrioritiesRow, d ...any) error {
			*(d[0].(*int64)), *(d[1].(*int32)), *(d[2].(*string)) = row.LetterID, row.Number, row.Title
			return nil
		}), nil
	case strings.Contains(query, "DayListMergePriorities"):
		return newFakeRows(f.merges, func(row dbgen.DayListMergePrioritiesRow, d ...any) error {
			*(d[0].(*int32)), *(d[1].(*string)), *(d[2].(*int32)) = row.Number, row.Title, row.PartsDue
			return nil
		}), nil
	default:
		return nil, fmt.Errorf("unexpected Query in fakeShiftStatusDB: %s", query)
	}
}

func TestTelegramDeskBridgeGetShiftStatusPendingCount(t *testing.T) {
	staleLifecycle := []dbgen.DayListLifecycleRequestsRow{
		{Number: 1200, ID: 10, PlanRev: 1, Part: "R1", Verdict: ""},
		{Number: 1201, ID: 11, PlanRev: 1, Part: "", Verdict: ""},
	}
	sixRuns := []dbgen.DayListActiveRunsRow{
		{ID: 101, Number: 1301, Part: "R1"},
		{ID: 102, Number: 1302, Part: "R1"},
		{ID: 103, Number: 1303, Part: "R2"},
		{ID: 104, Number: 1304, Part: "R1"},
		{ID: 105, Number: 1305, Part: "R1"},
		{ID: 106, Number: 1306, Part: "R1"},
	}

	newBridge := func(db *fakeShiftStatusDB, mode string) *TelegramDeskBridge {
		return NewTelegramDeskBridge(TelegramDeskDeps{
			Queries:            func() (*dbgen.Queries, error) { return dbgen.New(db), nil },
			GetCoordinatorMode: func(context.Context) (string, error) { return mode, nil },
		})
	}

	t.Run("stale closed or superseded review_requests without verdict do not inflate pending count", func(t *testing.T) {
		db := &fakeShiftStatusDB{rev: 14100, activeRuns: sixRuns, lifecycle: staleLifecycle}
		bridge := newBridge(db, "suggest")

		pending, err := bridge.ListPending(context.Background())
		if err != nil {
			t.Fatalf("ListPending error: %v", err)
		}
		if len(pending) != 0 {
			t.Fatalf("ListPending len = %d, want 0", len(pending))
		}
		status, err := bridge.GetShiftStatus(context.Background())
		if err != nil {
			t.Fatalf("GetShiftStatus error: %v", err)
		}
		for _, want := range []string{
			"Смена Vernier (rev 14100)",
			"Активных запусков: 6",
			"Ожидают решения: 0",
			"Критических блокеров: 0",
			"Режим Координатора: suggest",
			"- VRN-1301 R1 (run #101)",
			"- VRN-1305 R1 (run #105)",
		} {
			if !strings.Contains(status, want) {
				t.Fatalf("status missing %q:\n%s", want, status)
			}
		}
		if strings.Contains(status, "VRN-1306") {
			t.Fatalf("status should show at most 5 active runs:\n%s", status)
		}
	})

	t.Run("active inbox review and A1 question increment pending count matching ListPending", func(t *testing.T) {
		db := &fakeShiftStatusDB{
			rev:       14101,
			lifecycle: staleLifecycle,
			reviews:   []dbgen.DayListReviewPrioritiesRow{{ID: 501, Kind: "result", Part: "R1", Number: 1358, Title: "Sync /status"}},
			questions: []dbgen.DayListQuestionPrioritiesRow{{LetterID: 901, Number: 1358, Title: "Вопрос A1"}},
		}
		bridge := newBridge(db, "armed")

		pending, err := bridge.ListPending(context.Background())
		if err != nil {
			t.Fatalf("ListPending error: %v", err)
		}
		status, err := bridge.GetShiftStatus(context.Background())
		if err != nil {
			t.Fatalf("GetShiftStatus error: %v", err)
		}
		wantPending := fmt.Sprintf("Ожидают решения: %d", len(pending))
		if len(pending) != 2 || !strings.Contains(status, wantPending) || !strings.Contains(status, "Критических блокеров: 0") {
			t.Fatalf("mismatch status vs ListPending (len=%d):\n%s", len(pending), status)
		}
	})

	t.Run("critical A3 blocker and A4 merge match ListPending and critical count", func(t *testing.T) {
		db := &fakeShiftStatusDB{
			rev:       14102,
			lifecycle: staleLifecycle,
			criticals: []dbgen.DayListCriticalPrioritiesRow{{LetterID: 701, Number: 1358, Part: "R1", ChangeText: "A3 halt"}},
			merges:    []dbgen.DayListMergePrioritiesRow{{Number: 1350, Title: "Merge ready", PartsDue: 1}},
			reviews:   []dbgen.DayListReviewPrioritiesRow{{ID: 502, Kind: "plan", Number: 1359, Title: "Plan review"}},
			questions: []dbgen.DayListQuestionPrioritiesRow{{LetterID: 902, Number: 1359, Title: "Вопрос A1"}},
		}
		bridge := newBridge(db, "paused")

		pending, err := bridge.ListPending(context.Background())
		if err != nil {
			t.Fatalf("ListPending error: %v", err)
		}
		status, err := bridge.GetShiftStatus(context.Background())
		if err != nil {
			t.Fatalf("GetShiftStatus error: %v", err)
		}
		wantPending := fmt.Sprintf("Ожидают решения: %d", len(pending))
		if len(pending) != 4 || !strings.Contains(status, wantPending) || !strings.Contains(status, "Критических блокеров: 1") {
			t.Fatalf("mismatch status vs ListPending (len=%d):\n%s", len(pending), status)
		}
	})

	t.Run("ListPending error propagates from GetShiftStatus", func(t *testing.T) {
		db := &fakeShiftStatusDB{rev: 14103, reviewsErr: errors.New("reviews query failed")}
		bridge := newBridge(db, "armed")
		if _, err := bridge.GetShiftStatus(context.Background()); err == nil || !strings.Contains(err.Error(), "reviews query failed") {
			t.Fatalf("expected reviews query error, got: %v", err)
		}
	})
}
