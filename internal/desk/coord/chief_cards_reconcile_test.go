package coord

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
)

func TestDefaultActionCardTTL(t *testing.T) {
	t.Parallel()
	cases := []struct {
		kind string
		want time.Duration
	}{
		{kind: coordinator.CardKindDispatchBatch, want: 30 * time.Minute},
		{kind: coordinator.CardKindRecoveryAction, want: 2 * time.Hour},
		{kind: coordinator.CardKindUnblockConflict, want: 2 * time.Hour},
		{kind: coordinator.CardKindGateDecision, want: 24 * time.Hour},
		{kind: coordinator.CardKindEscalationA3, want: 24 * time.Hour},
		{kind: coordinator.CardKindEscalationL3, want: 24 * time.Hour},
		{kind: coordinator.CardKindPlanProposal, want: 72 * time.Hour},
		{kind: coordinator.CardKindTriageIntake, want: 72 * time.Hour},
		{kind: coordinator.CardKindHarnessImprovement, want: 72 * time.Hour},
		{kind: "unknown_kind", want: 24 * time.Hour},
		{kind: "  DISPATCH_BATCH ", want: 30 * time.Minute},
	}
	for _, tc := range cases {
		if got := DefaultActionCardTTL(tc.kind); got != tc.want {
			t.Errorf("DefaultActionCardTTL(%q) = %s, want %s", tc.kind, got, tc.want)
		}
	}
}

func TestReconcilePendingCards(t *testing.T) {
	t.Parallel()
	t.Run("StaleCardReason covers all 6 rules and keeps valid cards", func(t *testing.T) {
		t.Parallel()
		snap := makeReconcileTestSnapshot()
		closed := map[string]bool{"VRN-100": true}
		for _, tc := range buildStaleCardCases(time.Now(), snap) {
			if got := StaleCardReason(tc.card, tc.snap, closed); got != tc.want {
				t.Errorf("%s: StaleCardReason = %q, want %q", tc.name, got, tc.want)
			}
		}
	})
	t.Run("ReconcilePendingCards expires stale cards with notes", func(t *testing.T) {
		t.Parallel()
		db, snap := newReconcileFullMock(t, time.Now())
		expired := ReconcilePendingCards(t.Context(), dbgen.New(db), snap)
		if !db.expireStaleCalled {
			t.Fatal("expected CoordinatorCardExpireStale to be called")
		}
		if expired != 4 {
			t.Fatalf("ReconcilePendingCards expired = %d, want 4", expired)
		}
		for id, want := range map[int64]string{
			24: staleReasonCoordinatorArmed,
			25: staleReasonTaskClosed,
			26: staleReasonDefaultTTLElapsed,
			28: staleReasonGateAlreadyDecided,
		} {
			if db.decidedNotes[id] != want {
				t.Errorf("card #%d note = %q, want %q", id, db.decidedNotes[id], want)
			}
		}
		if _, wasExpired := db.decidedNotes[27]; wasExpired {
			t.Fatalf("fresh valid card #27 must not be expired, got note %q", db.decidedNotes[27])
		}
	})
	t.Run("ReconcilePendingCardsLightweight expires DB-verifiable cards", func(t *testing.T) {
		t.Parallel()
		db := newReconcileLightweightMock(t, time.Now())
		expired := ReconcilePendingCardsLightweight(t.Context(), dbgen.New(db))
		if expired != 2 {
			t.Fatalf("ReconcilePendingCardsLightweight expired = %d, want 2", expired)
		}
		if db.decidedNotes[31] != staleReasonCoordinatorArmed {
			t.Errorf("card #31 note = %q, want %q", db.decidedNotes[31], staleReasonCoordinatorArmed)
		}
		if db.decidedNotes[33] != staleReasonDefaultTTLElapsed {
			t.Errorf("card #33 note = %q, want %q", db.decidedNotes[33], staleReasonDefaultTTLElapsed)
		}
		if _, wasExpired := db.decidedNotes[32]; wasExpired {
			t.Fatalf("fresh dispatch_batch #32 must not be expired by lightweight reconcile")
		}
	})
}

func makeReconcileTestSnapshot() ChiefStateSnapshot {
	return ChiefStateSnapshot{
		Safety: coordinator.ChiefSafetyState{
			Mode:            coordinator.ModeSuggest,
			PausedByBreaker: false,
		},
		Schedule: coordinator.ChiefScheduleProjection{
			Compatible: []coordinator.ChiefSchedulePart{
				{TaskKey: "VRN-200", PartKey: "R1"},
			},
		},
		Dispatches: []dbgen.CoordinatorDispatch{
			{ID: 101, TaskKey: "VRN-200", PartKey: "R1", Status: coordinator.DispatchPendingConfirm},
			{ID: 102, TaskKey: "VRN-201", PartKey: "R1", Status: coordinator.DispatchCompleted},
		},
		PendingDecisions: []coordinator.ChiefPendingDecision{
			{Gate: "A2", Kind: "submit", TaskKey: "VRN-300", PartKey: "R1", RequestID: 5001},
			{Gate: "A1", Kind: "question", TaskKey: "VRN-301", LetterID: 6001},
			{Gate: "A4", Kind: "merge", TaskKey: "VRN-400", PartKey: "R2", RequestID: 7001},
		},
	}
}

type staleCardCase struct {
	name string
	card dbgen.CoordinatorActionCard
	snap ChiefStateSnapshot
	want string
}

func buildStaleCardCases(now time.Time, snap ChiefStateSnapshot) []staleCardCase {
	future := now.Add(time.Hour)
	pausedSnap := ChiefStateSnapshot{
		Safety: coordinator.ChiefSafetyState{Mode: coordinator.ModePaused, PausedByBreaker: true},
	}
	return []staleCardCase{
		{
			name: "closed task expires card",
			card: dbgen.CoordinatorActionCard{ID: 1, Kind: coordinator.CardKindPlanProposal, TaskKey: "VRN-100", CreatedAt: now.Add(-5 * time.Minute)},
			snap: snap, want: staleReasonTaskClosed,
		},
		{
			name: "reset_breaker expires when armed",
			card: dbgen.CoordinatorActionCard{ID: 2, Kind: coordinator.CardKindRecoveryAction, ProposedAction: json.RawMessage(`{"action":"reset_breaker"}`), CreatedAt: now.Add(-5 * time.Minute)},
			snap: snap, want: staleReasonCoordinatorArmed,
		},
		{
			name: "reset_breaker stays valid when paused by breaker",
			card: dbgen.CoordinatorActionCard{ID: 3, Kind: coordinator.CardKindRecoveryAction, ProposedAction: json.RawMessage(`{"action":"reset_breaker"}`), CreatedAt: now.Add(-5 * time.Minute)},
			snap: pausedSnap, want: "",
		},
		{
			name: "dispatch_batch expires when no parts compatible",
			card: dbgen.CoordinatorActionCard{ID: 4, Kind: coordinator.CardKindDispatchBatch, ProposedAction: json.RawMessage(`{"parts":[{"task_key":"VRN-999","part_key":"R1"}]}`), CreatedAt: now.Add(-5 * time.Minute)},
			snap: snap, want: staleReasonBatchIncompatible,
		},
		{
			name: "dispatch_batch expires when dispatch not pending_confirm",
			card: dbgen.CoordinatorActionCard{ID: 5, Kind: coordinator.CardKindDispatchBatch, ProposedAction: json.RawMessage(`{"dispatch_ids":[102]}`), CreatedAt: now.Add(-5 * time.Minute)},
			snap: snap, want: staleReasonBatchIncompatible,
		},
		{
			name: "fresh compatible dispatch_batch stays valid",
			card: dbgen.CoordinatorActionCard{ID: 6, Kind: coordinator.CardKindDispatchBatch, ProposedAction: json.RawMessage(`{"parts":[{"task_key":"VRN-200","part_key":"R1"}],"dispatch_ids":[101]}`), CreatedAt: now.Add(-5 * time.Minute)},
			snap: snap, want: "",
		},
		{
			name: "unblock_conflict expires when resolved",
			card: dbgen.CoordinatorActionCard{ID: 7, Kind: coordinator.CardKindUnblockConflict, TaskKey: "VRN-404", PartKey: "R1", ProposedAction: json.RawMessage(`{"action":"merge_result","task_key":"VRN-404","part_key":"R1"}`), CreatedAt: now.Add(-5 * time.Minute)},
			snap: snap, want: staleReasonConflictResolved,
		},
		{
			name: "active unblock_conflict stays valid",
			card: dbgen.CoordinatorActionCard{ID: 8, Kind: coordinator.CardKindUnblockConflict, TaskKey: "VRN-400", PartKey: "R2", ProposedAction: json.RawMessage(`{"action":"merge_result","task_key":"VRN-400","part_key":"R2","request_id":7001}`), CreatedAt: now.Add(-5 * time.Minute)},
			snap: snap, want: "",
		},
		{
			name: "gate_decision expires when request_id decided",
			card: dbgen.CoordinatorActionCard{ID: 9, Kind: coordinator.CardKindGateDecision, TaskKey: "VRN-300", ProposedAction: json.RawMessage(`{"gate":"A2","action":"approve_submit","request_id":9999}`), CreatedAt: now.Add(-5 * time.Minute)},
			snap: snap, want: staleReasonGateAlreadyDecided,
		},
		{
			name: "gate_decision expires when letter_id decided",
			card: dbgen.CoordinatorActionCard{ID: 10, Kind: coordinator.CardKindGateDecision, TaskKey: "VRN-301", ProposedAction: json.RawMessage(`{"gate":"A1","action":"answer_question","letter_id":8888,"answer":"ok"}`), CreatedAt: now.Add(-5 * time.Minute)},
			snap: snap, want: staleReasonGateAlreadyDecided,
		},
		{
			name: "pending gate_decision stays valid",
			card: dbgen.CoordinatorActionCard{ID: 11, Kind: coordinator.CardKindGateDecision, TaskKey: "VRN-300", ProposedAction: json.RawMessage(`{"gate":"A2","action":"approve_submit","request_id":5001}`), CreatedAt: now.Add(-5 * time.Minute)},
			snap: snap, want: "",
		},
		{
			name: "NULL expires_at past default TTL expires",
			card: dbgen.CoordinatorActionCard{ID: 12, Kind: coordinator.CardKindPlanProposal, TaskKey: "VRN-500", CreatedAt: now.Add(-73 * time.Hour)},
			snap: snap, want: staleReasonDefaultTTLElapsed,
		},
		{
			name: "NULL expires_at within default TTL stays valid",
			card: dbgen.CoordinatorActionCard{ID: 13, Kind: coordinator.CardKindPlanProposal, TaskKey: "VRN-500", CreatedAt: now.Add(-1 * time.Hour)},
			snap: snap, want: "",
		},
		{
			name: "explicit future expires_at stays valid",
			card: dbgen.CoordinatorActionCard{ID: 14, Kind: coordinator.CardKindTriageIntake, ExpiresAt: &future, CreatedAt: now.Add(-90 * time.Hour)},
			snap: snap, want: "",
		},
	}
}

func newReconcileFullMock(t *testing.T, now time.Time) (*reconcileCardMockDB, ChiefStateSnapshot) {
	t.Helper()
	db := &reconcileCardMockDB{
		t: t,
		cards: []dbgen.CoordinatorActionCard{
			{ID: 24, Kind: coordinator.CardKindRecoveryAction, Status: coordinator.CardStatusPending, ProposedAction: json.RawMessage(`{"action":"reset_breaker"}`), CreatedAt: now.Add(-10 * time.Minute)},
			{ID: 25, Kind: coordinator.CardKindPlanProposal, TaskKey: "VRN-100", Status: coordinator.CardStatusPending, CreatedAt: now.Add(-10 * time.Minute)},
			{ID: 26, Kind: coordinator.CardKindTriageIntake, Status: coordinator.CardStatusPending, CreatedAt: now.Add(-80 * time.Hour)},
			{ID: 27, Kind: coordinator.CardKindDispatchBatch, TaskKey: "VRN-200", PartKey: "R1", Status: coordinator.CardStatusPending, ProposedAction: json.RawMessage(`{"parts":[{"task_key":"VRN-200","part_key":"R1"}]}`), CreatedAt: now.Add(-5 * time.Minute)},
			{ID: 28, Kind: coordinator.CardKindGateDecision, TaskKey: "VRN-300", Status: coordinator.CardStatusPending, ProposedAction: json.RawMessage(`{"gate":"A2","action":"approve_submit","request_id":9999}`), CreatedAt: now.Add(-5 * time.Minute)},
		},
		tasks: map[int32]dbgen.WorkGetTaskForCloseByNumberRow{
			100: {ID: "t-100", WorkState: "evidence_complete"},
			200: {ID: "t-200", WorkState: "results_due"},
			300: {ID: "t-300", WorkState: "results_due"},
		},
		settings: dbgen.CoordinatorSetting{Mode: coordinator.ModeSuggest, PausedByBreaker: false},
	}
	snap := ChiefStateSnapshot{
		Safety: coordinator.ChiefSafetyState{Mode: coordinator.ModeSuggest, PausedByBreaker: false},
		Schedule: coordinator.ChiefScheduleProjection{
			Compatible: []coordinator.ChiefSchedulePart{{TaskKey: "VRN-200", PartKey: "R1"}},
		},
	}
	return db, snap
}

func newReconcileLightweightMock(t *testing.T, now time.Time) *reconcileCardMockDB {
	t.Helper()
	return &reconcileCardMockDB{
		t: t,
		cards: []dbgen.CoordinatorActionCard{
			{ID: 31, Kind: coordinator.CardKindRecoveryAction, Status: coordinator.CardStatusPending, ProposedAction: json.RawMessage(`{"action":"reset_breaker"}`), CreatedAt: now.Add(-5 * time.Minute)},
			{ID: 32, Kind: coordinator.CardKindDispatchBatch, TaskKey: "VRN-200", PartKey: "R1", Status: coordinator.CardStatusPending, ProposedAction: json.RawMessage(`{"parts":[{"task_key":"VRN-200","part_key":"R1"}]}`), CreatedAt: now.Add(-5 * time.Minute)},
			{ID: 33, Kind: coordinator.CardKindDispatchBatch, TaskKey: "VRN-200", PartKey: "R2", Status: coordinator.CardStatusPending, CreatedAt: now.Add(-45 * time.Minute)},
		},
		tasks: map[int32]dbgen.WorkGetTaskForCloseByNumberRow{
			200: {ID: "t-200", WorkState: "results_due"},
		},
		settings: dbgen.CoordinatorSetting{Mode: coordinator.ModeSuggest, PausedByBreaker: false},
	}
}

type reconcileCardMockDB struct {
	dbgen.DBTX
	t                 *testing.T
	cards             []dbgen.CoordinatorActionCard
	tasks             map[int32]dbgen.WorkGetTaskForCloseByNumberRow
	settings          dbgen.CoordinatorSetting
	expireStaleCalled bool
	decidedNotes      map[int64]string
}

func (db *reconcileCardMockDB) Exec(_ context.Context, sql string, _ ...any) (pgconn.CommandTag, error) {
	if strings.HasPrefix(sql, "-- name: CoordinatorCardExpireStale ") {
		db.expireStaleCalled = true
		return pgconn.NewCommandTag("UPDATE 0"), nil
	}
	db.t.Fatalf("unexpected Exec query: %s", sql)
	return pgconn.CommandTag{}, nil
}

func (db *reconcileCardMockDB) Query(_ context.Context, sql string, _ ...any) (pgx.Rows, error) {
	if strings.HasPrefix(sql, "-- name: CoordinatorCardList ") {
		var pending []dbgen.CoordinatorActionCard
		for _, c := range db.cards {
			if c.Status == coordinator.CardStatusPending {
				pending = append(pending, c)
			}
		}
		return &reconcileCardRows{cards: pending}, nil
	}
	db.t.Fatalf("unexpected Query: %s", sql)
	return nil, nil
}

func (db *reconcileCardMockDB) QueryRow(_ context.Context, sql string, args ...any) pgx.Row {
	return dispatchTimeoutRow(func(dest ...any) error {
		name, _, _ := strings.Cut(strings.TrimPrefix(sql, "-- name: "), " :")
		switch name {
		case "WorkGetTaskForCloseByNumber":
			numPtr := args[0].(*int32)
			row, ok := db.tasks[*numPtr]
			if !ok {
				return pgx.ErrNoRows
			}
			*dest[0].(*string) = row.ID
			*dest[1].(**int32) = row.Number
			*dest[2].(*string) = row.Kind
			*dest[3].(*string) = row.WorkState
			*dest[4].(*string) = row.ClosedStatus
			return nil
		case "CoordinatorGetSettings":
			*dest[0].(*int32) = db.settings.ID
			*dest[1].(*string) = db.settings.Mode
			*dest[2].(*int32) = db.settings.MaxParallel
			*dest[3].(*int32) = db.settings.WaveBudget
			*dest[4].(*int32) = db.settings.WaveUsed
			*dest[5].(*string) = db.settings.DefaultProfile
			*dest[6].(*string) = db.settings.PauseReason
			*dest[7].(*bool) = db.settings.PausedByBreaker
			*dest[8].(*time.Time) = db.settings.UpdatedAt
			return nil
		case "CoordinatorCardDecide":
			status := args[0].(string)
			decidedBy := args[1].(string)
			note := args[2].(string)
			id := args[5].(int64)
			if db.decidedNotes == nil {
				db.decidedNotes = map[int64]string{}
			}
			for i := range db.cards {
				if db.cards[i].ID == id && db.cards[i].Status == coordinator.CardStatusPending {
					db.cards[i].Status = status
					db.cards[i].DecidedBy = decidedBy
					db.cards[i].DecisionNote = note
					db.decidedNotes[id] = note
					scanActionCard(dest, db.cards[i])
					return nil
				}
			}
			return pgx.ErrNoRows
		default:
			db.t.Fatalf("unexpected QueryRow %q", name)
			return nil
		}
	})
}

type reconcileCardRows struct {
	pgx.Rows
	cards []dbgen.CoordinatorActionCard
	idx   int
}

func (r *reconcileCardRows) Close()     {}
func (r *reconcileCardRows) Err() error { return nil }
func (r *reconcileCardRows) Next() bool { r.idx++; return r.idx <= len(r.cards) }
func (r *reconcileCardRows) Scan(dest ...any) error {
	scanActionCard(dest, r.cards[r.idx-1])
	return nil
}

func scanActionCard(dest []any, c dbgen.CoordinatorActionCard) {
	*dest[0].(*int64) = c.ID
	*dest[1].(*int64) = c.TurnID
	*dest[2].(*string) = c.Kind
	*dest[3].(*int32) = c.Priority
	*dest[4].(*string) = c.RiskLevel
	*dest[5].(*string) = c.Confidentiality
	*dest[6].(*string) = c.DedupeKey
	*dest[7].(*string) = c.StateDigest
	*dest[8].(*string) = c.TaskKey
	*dest[9].(*string) = c.PartKey
	*dest[10].(*string) = c.Title
	*dest[11].(*string) = c.Summary
	*dest[12].(*json.RawMessage) = c.Rationale
	*dest[13].(*json.RawMessage) = c.ProposedAction
	*dest[14].(*string) = c.Foil
	*dest[15].(*string) = c.Status
	*dest[16].(*string) = c.DecidedBy
	*dest[17].(**time.Time) = c.DecidedAt
	*dest[18].(*string) = c.DecisionNote
	*dest[19].(**time.Time) = c.ExpiresAt
	*dest[20].(*time.Time) = c.CreatedAt
	*dest[21].(*time.Time) = c.UpdatedAt
}
