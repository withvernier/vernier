package plugindesk

import (
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"go.uber.org/goleak"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/desktest"
)

func openTelegramStateTestPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	// LIFO cleanup ensures pool.Close() and suite.Close() complete before goleak runs.
	t.Cleanup(func() { goleak.VerifyNone(t) })
	var suite desktest.Suite
	t.Cleanup(suite.Close)
	_, pool := suite.Database(t, desktest.Project)
	return pool
}

func TestTelegramStateStoreValidation(t *testing.T) {
	defer goleak.VerifyNone(t)

	if _, err := NewPGChatBridgeStateStore(nil, "proj-1", DefaultTelegramPluginID); err == nil {
		t.Fatal("expected error for nil db")
	}
	if _, err := NewPGChatBridgeStateStoreFromQueries(nil, "proj-1", DefaultTelegramPluginID); err == nil {
		t.Fatal("expected error for nil queries")
	}

	var dummyDB *pgxpool.Pool
	if _, err := NewPGChatBridgeStateStore(dummyDB, "", DefaultTelegramPluginID); err == nil {
		t.Fatal("expected error for empty project_id")
	}
	if _, err := NewPGChatBridgeStateStore(dummyDB, "   ", DefaultTelegramPluginID); err == nil {
		t.Fatal("expected error for whitespace project_id")
	}

	for _, badPlugin := range []string{"", "a", "BAD_UPPER", "../escape", "vrn..plugin", "-bad"} {
		if isValidChatBridgePluginID(badPlugin) {
			t.Fatalf("expected plugin_id %q to be rejected", badPlugin)
		}
	}
	for _, goodPlugin := range []string{DefaultTelegramPluginID, "tg-1", "org.telegram_v2"} {
		if !isValidChatBridgePluginID(goodPlugin) {
			t.Fatalf("expected plugin_id %q to be valid", goodPlugin)
		}
	}

	var nilStore *PGChatBridgeStateStore
	ctx := t.Context()
	if _, err := nilStore.Load(ctx); err == nil {
		t.Fatal("expected error on nilStore.Load")
	}
	if _, err := nilStore.Save(ctx, ChatBridgeState{}); err == nil {
		t.Fatal("expected error on nilStore.Save")
	}
	if _, err := nilStore.UpdateCursor(ctx, "1"); err == nil {
		t.Fatal("expected error on nilStore.UpdateCursor")
	}
	if err := nilStore.UpsertCorrelation(ctx, "1", ChatCorrelationEntry{}); err == nil {
		t.Fatal("expected error on nilStore.UpsertCorrelation")
	}
	if err := nilStore.MarkDecisionSeen(ctx, "k", 1); err == nil {
		t.Fatal("expected error on nilStore.MarkDecisionSeen")
	}
	if err := nilStore.Delete(ctx); err == nil {
		t.Fatal("expected error on nilStore.Delete")
	}
}

func TestTelegramStateStoreRoundTripAndRestart(t *testing.T) {
	pool := openTelegramStateTestPool(t)
	ctx := t.Context()

	// Validate constructor guards against real non-nil pool as well.
	if _, err := NewPGChatBridgeStateStore(pool, "   ", DefaultTelegramPluginID); err == nil {
		t.Fatal("expected error for blank project_id")
	}
	if _, err := NewPGChatBridgeStateStore(pool, "proj-rt", "bad..plugin"); err == nil {
		t.Fatal("expected error for invalid plugin_id")
	}

	store1, err := NewPGChatBridgeStateStore(pool, "proj-rt", DefaultTelegramPluginID)
	if err != nil {
		t.Fatalf("NewPGChatBridgeStateStore: %v", err)
	}

	// Empty load returns initialized maps and empty cursor (pgx.ErrNoRows handled safely).
	initial, err := store1.Load(ctx)
	if err != nil {
		t.Fatalf("initial Load: %v", err)
	}
	if initial.Cursor != "" || initial.CorrMap == nil || len(initial.CorrMap) != 0 || initial.SeenDecisions == nil || len(initial.SeenDecisions) != 0 {
		t.Fatalf("unexpected initial state: %+v", initial)
	}

	want := ChatBridgeState{
		Cursor: "4201",
		CorrMap: map[string]ChatCorrelationEntry{
			"1001": {
				TaskKey:              "VRN-1307",
				QuestionID:           "q-12",
				ReviewID:             "77",
				Rev:                  3,
				AwaitingReturnReason: true,
				RecordedAtUnix:       1700000100,
			},
		},
		SeenDecisions: map[string]int64{
			"77:3":    1700000200,
			"card:19": 1700000250,
		},
	}
	saved, err := store1.Save(ctx, want)
	if err != nil {
		t.Fatalf("Save: %v", err)
	}
	if saved.Cursor != "4201" || saved.UpdatedAt.IsZero() {
		t.Fatalf("unexpected saved state: %+v", saved)
	}

	// Simulate Desk/plugin restart by creating a brand-new store instance against the same PG pool.
	store2, err := NewPGChatBridgeStateStoreFromQueries(dbgen.New(pool), "proj-rt", DefaultTelegramPluginID)
	if err != nil {
		t.Fatalf("NewPGChatBridgeStateStoreFromQueries (restart): %v", err)
	}
	loaded, err := store2.Load(ctx)
	if err != nil {
		t.Fatalf("Load after restart: %v", err)
	}
	if loaded.Cursor != want.Cursor {
		t.Fatalf("Cursor = %q, want %q", loaded.Cursor, want.Cursor)
	}
	if got := loaded.CorrMap["1001"]; got != want.CorrMap["1001"] {
		t.Fatalf("CorrMap[1001] = %+v, want %+v", got, want.CorrMap["1001"])
	}
	if loaded.SeenDecisions["77:3"] != 1700000200 || loaded.SeenDecisions["card:19"] != 1700000250 {
		t.Fatalf("unexpected SeenDecisions: %+v", loaded.SeenDecisions)
	}

	// Scope isolation: another project_id must not see proj-rt state.
	otherStore, err := NewPGChatBridgeStateStore(pool, "proj-other", DefaultTelegramPluginID)
	if err != nil {
		t.Fatalf("NewPGChatBridgeStateStore (other): %v", err)
	}
	otherState, err := otherStore.Load(ctx)
	if err != nil {
		t.Fatalf("Load other project: %v", err)
	}
	if otherState.Cursor != "" || len(otherState.CorrMap) != 0 || len(otherState.SeenDecisions) != 0 {
		t.Fatalf("expected isolated empty state for other project, got %+v", otherState)
	}
}

func TestTelegramStateStoreMonotonicOffset(t *testing.T) {
	pool := openTelegramStateTestPool(t)
	ctx := t.Context()

	store, err := NewPGChatBridgeStateStore(pool, "proj-mono", DefaultTelegramPluginID)
	if err != nil {
		t.Fatalf("NewPGChatBridgeStateStore: %v", err)
	}

	if _, err := store.UpdateCursor(ctx, "   "); err == nil {
		t.Fatal("expected error for blank UpdateCursor")
	}
	if _, err := store.Save(ctx, ChatBridgeState{Cursor: "bad\ncursor"}); err == nil {
		t.Fatal("expected error for control-character Save Cursor")
	}

	cur, err := store.UpdateCursor(ctx, "100")
	if err != nil || cur != "100" {
		t.Fatalf("UpdateCursor(100) = (%q, %v), want (100, nil)", cur, err)
	}

	// Regressing numeric cursor via UpdateCursor must keep 100.
	cur, err = store.UpdateCursor(ctx, "50")
	if err != nil || cur != "100" {
		t.Fatalf("UpdateCursor(50) = (%q, %v), want (100, nil)", cur, err)
	}

	// Advancing to 250 updates cursor while preserving corr_map and seen_decisions.
	if err := store.UpsertCorrelation(ctx, "55", ChatCorrelationEntry{TaskKey: "VRN-1307", RecordedAtUnix: 1700001000}); err != nil {
		t.Fatalf("UpsertCorrelation: %v", err)
	}
	if err := store.MarkDecisionSeen(ctx, "card:55", 1700001005); err != nil {
		t.Fatalf("MarkDecisionSeen: %v", err)
	}
	cur, err = store.UpdateCursor(ctx, "250")
	if err != nil || cur != "250" {
		t.Fatalf("UpdateCursor(250) = (%q, %v), want (250, nil)", cur, err)
	}

	// Save with a lower numeric cursor must NOT regress cursor in PostgreSQL.
	saved, err := store.Save(ctx, ChatBridgeState{
		Cursor:        "120",
		CorrMap:       map[string]ChatCorrelationEntry{"55": {TaskKey: "VRN-1307", RecordedAtUnix: 1700001000}},
		SeenDecisions: map[string]int64{"card:55": 1700001005},
	})
	if err != nil {
		t.Fatalf("Save with stale cursor: %v", err)
	}
	if saved.Cursor != "250" {
		t.Fatalf("Save regressed Cursor to %q, want 250", saved.Cursor)
	}
	if saved.CorrMap["55"].TaskKey != "VRN-1307" || saved.SeenDecisions["card:55"] != 1700001005 {
		t.Fatalf("UpdateCursor/Save lost maps: %+v", saved)
	}
}

func TestTelegramStateStoreCorrelationAndDecisions(t *testing.T) {
	pool := openTelegramStateTestPool(t)
	ctx := t.Context()

	store, err := NewPGChatBridgeStateStore(pool, "proj-corr", DefaultTelegramPluginID)
	if err != nil {
		t.Fatalf("NewPGChatBridgeStateStore: %v", err)
	}

	if err := store.UpsertCorrelation(ctx, "   ", ChatCorrelationEntry{TaskKey: "VRN-1"}); err == nil {
		t.Fatal("expected error for blank msgID")
	}
	if err := store.MarkDecisionSeen(ctx, "   ", 1700000000); err == nil {
		t.Fatal("expected error for empty decision key")
	}

	if err := store.UpsertCorrelation(ctx, "9001", ChatCorrelationEntry{
		TaskKey:        " VRN-1307 ",
		QuestionID:     " q-1 ",
		ReviewID:       " 15 ",
		Rev:            2,
		RecordedAtUnix: 1700002000,
	}); err != nil {
		t.Fatalf("UpsertCorrelation(9001): %v", err)
	}
	if err := store.UpsertCorrelation(ctx, "9002", ChatCorrelationEntry{
		TaskKey:              "VRN-1307",
		ReviewID:             "16",
		Rev:                  4,
		AwaitingReturnReason: true,
	}); err != nil {
		t.Fatalf("UpsertCorrelation(9002): %v", err)
	}

	if err := store.MarkDecisionSeen(ctx, " 15:2 ", 1700002100); err != nil {
		t.Fatalf("MarkDecisionSeen(15:2): %v", err)
	}
	// Older timestamp for same key should not overwrite newer timestamp.
	if err := store.MarkDecisionSeen(ctx, "15:2", 1700001900); err != nil {
		t.Fatalf("MarkDecisionSeen(15:2 older): %v", err)
	}
	if err := store.MarkDecisionSeen(ctx, "card:99", 0); err != nil {
		t.Fatalf("MarkDecisionSeen(card:99 default ts): %v", err)
	}

	loaded, err := store.Load(ctx)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	e1 := loaded.CorrMap["9001"]
	if e1.TaskKey != "VRN-1307" || e1.QuestionID != "q-1" || e1.ReviewID != "15" || e1.Rev != 2 || e1.RecordedAtUnix != 1700002000 {
		t.Fatalf("unexpected CorrMap[9001]: %+v", e1)
	}
	e2 := loaded.CorrMap["9002"]
	if !e2.AwaitingReturnReason || e2.RecordedAtUnix <= 0 {
		t.Fatalf("unexpected CorrMap[9002]: %+v", e2)
	}
	if loaded.SeenDecisions["15:2"] != 1700002100 {
		t.Fatalf("SeenDecisions[15:2] = %d, want 1700002100", loaded.SeenDecisions["15:2"])
	}
	if loaded.SeenDecisions["card:99"] <= 0 {
		t.Fatalf("expected defaulted positive timestamp for card:99, got %d", loaded.SeenDecisions["card:99"])
	}
}

func TestTelegramStateStorePruningAndDelete(t *testing.T) {
	pool := openTelegramStateTestPool(t)
	ctx := t.Context()

	store, err := NewPGChatBridgeStateStore(pool, "proj-prune", DefaultTelegramPluginID)
	if err != nil {
		t.Fatalf("NewPGChatBridgeStateStore: %v", err)
	}

	corr := make(map[string]ChatCorrelationEntry, MaxChatCorrEntries+25)
	for i := range MaxChatCorrEntries + 25 {
		corr[fmt.Sprintf("m-%04d", i)] = ChatCorrelationEntry{
			TaskKey:        "VRN-1307",
			RecordedAtUnix: int64(1000 + i),
		}
	}
	seen := make(map[string]int64, MaxChatSeenDecisions+30)
	for i := range MaxChatSeenDecisions + 30 {
		seen[fmt.Sprintf("d-%04d", i)] = int64(2000 + i)
	}

	saved, err := store.Save(ctx, ChatBridgeState{
		Cursor:        "777",
		CorrMap:       corr,
		SeenDecisions: seen,
	})
	if err != nil {
		t.Fatalf("Save oversized maps: %v", err)
	}
	if len(saved.CorrMap) != MaxChatCorrEntries {
		t.Fatalf("len(CorrMap) = %d, want %d", len(saved.CorrMap), MaxChatCorrEntries)
	}
	if len(saved.SeenDecisions) != MaxChatSeenDecisions {
		t.Fatalf("len(SeenDecisions) = %d, want %d", len(saved.SeenDecisions), MaxChatSeenDecisions)
	}
	// Oldest entries must be evicted; newest entries must remain.
	if _, exists := saved.CorrMap["m-0000"]; exists {
		t.Fatal("expected oldest corr entry m-0000 to be pruned")
	}
	if _, exists := saved.CorrMap["m-0024"]; exists {
		t.Fatal("expected corr entry m-0024 to be pruned")
	}
	if _, exists := saved.CorrMap["m-0025"]; !exists {
		t.Fatal("expected boundary corr entry m-0025 to be kept")
	}
	if _, exists := saved.CorrMap[fmt.Sprintf("m-%04d", MaxChatCorrEntries+24)]; !exists {
		t.Fatal("expected newest corr entry to be kept")
	}
	if _, exists := saved.SeenDecisions["d-0000"]; exists {
		t.Fatal("expected oldest decision d-0000 to be pruned")
	}
	if _, exists := saved.SeenDecisions["d-0029"]; exists {
		t.Fatal("expected decision d-0029 to be pruned")
	}
	if _, exists := saved.SeenDecisions["d-0030"]; !exists {
		t.Fatal("expected boundary decision d-0030 to be kept")
	}
	if _, exists := saved.SeenDecisions[fmt.Sprintf("d-%04d", MaxChatSeenDecisions+29)]; !exists {
		t.Fatal("expected newest decision to be kept")
	}

	// Delete removes the row; subsequent Load returns empty state, and repeated Delete is idempotent.
	if err := store.Delete(ctx); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	afterDelete, err := store.Load(ctx)
	if err != nil {
		t.Fatalf("Load after Delete: %v", err)
	}
	if afterDelete.Cursor != "" || len(afterDelete.CorrMap) != 0 || len(afterDelete.SeenDecisions) != 0 {
		t.Fatalf("expected empty state after Delete, got %+v", afterDelete)
	}
	if err := store.Delete(ctx); err != nil {
		t.Fatalf("second Delete should be idempotent, got: %v", err)
	}
}
