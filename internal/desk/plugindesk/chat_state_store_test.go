package plugindesk

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"go.uber.org/goleak"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/desktest"
)

const (
	testTelegramPluginID       = "vrn-plugin-telegram"
	testLegacyDeveloperModeKey = "__vrn_meta:developer_mode"
)

func openChatStateTestPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	t.Cleanup(func() { goleak.VerifyNone(t) })
	var suite desktest.Suite
	t.Cleanup(suite.Close)
	_, pool := suite.Database(t, desktest.Project)
	return pool
}

func TestChatBridgeStateStoreValidation(t *testing.T) {
	defer goleak.VerifyNone(t)

	if _, err := NewPGChatBridgeStateStore(nil, "proj-1", "vrn-plugin-slack"); err == nil {
		t.Fatal("expected error for nil db")
	}
	if _, err := NewPGChatBridgeStateStoreFromQueries(nil, "proj-1", "vrn-plugin-slack"); err == nil {
		t.Fatal("expected error for nil queries")
	}
	var dummyDB *pgxpool.Pool
	if _, err := NewPGChatBridgeStateStore(dummyDB, "", "vrn-plugin-slack"); err == nil {
		t.Fatal("expected error for empty project_id")
	}
	if _, err := NewPGChatBridgeStateStore(dummyDB, "   ", "vrn-plugin-slack"); err == nil {
		t.Fatal("expected error for whitespace project_id")
	}

	for _, badPlugin := range []string{"", "a", "BAD_UPPER", "../escape", "vrn..plugin", "-bad", strings.Repeat("a", 65)} {
		if isValidChatBridgePluginID(badPlugin) {
			t.Fatalf("expected plugin_id %q to be rejected", badPlugin)
		}
	}
	for _, goodPlugin := range []string{testTelegramPluginID, "vrn-plugin-slack", "chat.v2_bridge", "tg-1"} {
		if !isValidChatBridgePluginID(goodPlugin) {
			t.Fatalf("expected plugin_id %q to be valid", goodPlugin)
		}
	}

	if _, err := validateChatCursor("", false); err == nil {
		t.Fatal("expected error for empty required cursor")
	}
	if _, err := validateChatCursor("bad\ncursor", true); err == nil {
		t.Fatal("expected error for cursor with newline")
	}
	if _, err := validateChatCursor(strings.Repeat("x", MaxChatCursorLen+1), true); err == nil {
		t.Fatal("expected error for overlong cursor")
	}

	var nilStore *PGChatBridgeStateStore
	ctx := t.Context()
	if nilStore.ProjectID() != "" || nilStore.PluginID() != "" {
		t.Fatal("expected empty scope accessors on nil store")
	}
	if _, err := nilStore.Load(ctx); err == nil {
		t.Fatal("expected error on nilStore.Load")
	}
	if _, err := nilStore.Save(ctx, ChatBridgeState{}); err == nil {
		t.Fatal("expected error on nilStore.Save")
	}
	if _, err := nilStore.UpdateCursor(ctx, "1"); err == nil {
		t.Fatal("expected error on nilStore.UpdateCursor")
	}
	if err := nilStore.UpsertCorrelation(ctx, "m1", ChatCorrelationEntry{}); err == nil {
		t.Fatal("expected error on nilStore.UpsertCorrelation")
	}
	if err := nilStore.MarkDecisionSeen(ctx, "k", 1); err == nil {
		t.Fatal("expected error on nilStore.MarkDecisionSeen")
	}
	if err := nilStore.SetMetadata(ctx, "k", "v"); err == nil {
		t.Fatal("expected error on nilStore.SetMetadata")
	}
	if err := nilStore.SetDeveloperMode(ctx, true); err == nil {
		t.Fatal("expected error on nilStore.SetDeveloperMode")
	}
	if err := nilStore.Delete(ctx); err == nil {
		t.Fatal("expected error on nilStore.Delete")
	}

	var st ChatBridgeState
	if st.DeveloperMode() {
		t.Fatal("expected false DeveloperMode on zero state")
	}
	st.SetDeveloperMode(true)
	if !st.DeveloperMode() {
		t.Fatal("expected true DeveloperMode after SetDeveloperMode(true)")
	}
	st.Metadata[ChatMetaDeveloperMode] = float64(1)
	if !st.DeveloperMode() {
		t.Fatal("expected true DeveloperMode for numeric 1")
	}
}

func TestChatBridgeStateStorePG(t *testing.T) {
	pool := openChatStateTestPool(t)
	t.Run("RoundTripAndIsolation", func(t *testing.T) { testChatBridgeStateStoreRoundTripAndIsolation(t, pool) })
	t.Run("CursorSemantics", func(t *testing.T) { testChatBridgeStateStoreCursorSemantics(t, pool) })
	t.Run("CorrelationDecisionsAndMetadata", func(t *testing.T) { testChatBridgeStateStoreCorrelationDecisionsAndMetadata(t, pool) })
	t.Run("PruningAndDelete", func(t *testing.T) { testChatBridgeStateStorePruningAndDelete(t, pool) })
	t.Run("BackfillFromTelegram", func(t *testing.T) { testChatBridgeStateStoreBackfillFromTelegram(t, pool) })
}

func testChatBridgeStateStoreRoundTripAndIsolation(t *testing.T, pool *pgxpool.Pool) {
	ctx := t.Context()

	if _, err := NewPGChatBridgeStateStore(pool, "   ", "vrn-plugin-slack"); err == nil {
		t.Fatal("expected error for blank project_id")
	}
	if _, err := NewPGChatBridgeStateStore(pool, "proj-rt", "bad..plugin"); err == nil {
		t.Fatal("expected error for invalid plugin_id")
	}

	slackStore, err := NewPGChatBridgeStateStore(pool, "proj-rt", "vrn-plugin-slack")
	if err != nil {
		t.Fatalf("NewPGChatBridgeStateStore: %v", err)
	}
	if slackStore.ProjectID() != "proj-rt" || slackStore.PluginID() != "vrn-plugin-slack" {
		t.Fatalf("unexpected scope: (%q, %q)", slackStore.ProjectID(), slackStore.PluginID())
	}

	initial, err := slackStore.Load(ctx)
	if err != nil {
		t.Fatalf("initial Load: %v", err)
	}
	if initial.Cursor != "" || initial.CorrMap == nil || len(initial.CorrMap) != 0 ||
		initial.SeenDecisions == nil || len(initial.SeenDecisions) != 0 ||
		initial.Metadata == nil || len(initial.Metadata) != 0 {
		t.Fatalf("unexpected initial state: %+v", initial)
	}

	want := ChatBridgeState{
		Cursor: "1700000100.000100",
		CorrMap: map[string]ChatCorrelationEntry{
			"1700000100.000100": {
				ChatID:               "C0123456",
				ThreadID:             "1700000090.000010",
				TaskKey:              "VRN-1363",
				QuestionID:           "q-42",
				ReviewID:             "88",
				Rev:                  5,
				AwaitingReturnReason: true,
				RecordedAtUnix:       1700000100,
			},
		},
		SeenDecisions: map[string]int64{
			"88:5":    1700000200,
			"card:19": 1700000250,
		},
		Metadata: map[string]any{
			ChatMetaDeveloperMode: true,
			"workspace_id":        "T99999",
		},
	}
	saved, err := slackStore.Save(ctx, want)
	if err != nil {
		t.Fatalf("Save: %v", err)
	}
	if saved.Cursor != want.Cursor || saved.UpdatedAt.IsZero() || !saved.DeveloperMode() {
		t.Fatalf("unexpected saved state: %+v", saved)
	}

	// Simulate restart using NewPGChatBridgeStateStoreFromQueries against the same pool.
	restarted, err := NewPGChatBridgeStateStoreFromQueries(dbgen.New(pool), "proj-rt", "vrn-plugin-slack")
	if err != nil {
		t.Fatalf("NewPGChatBridgeStateStoreFromQueries: %v", err)
	}
	loaded, err := restarted.Load(ctx)
	if err != nil {
		t.Fatalf("Load after restart: %v", err)
	}
	if loaded.Cursor != want.Cursor {
		t.Fatalf("Cursor = %q, want %q", loaded.Cursor, want.Cursor)
	}
	if got := loaded.CorrMap["1700000100.000100"]; got != want.CorrMap["1700000100.000100"] {
		t.Fatalf("CorrMap entry = %+v, want %+v", got, want.CorrMap["1700000100.000100"])
	}
	if loaded.SeenDecisions["88:5"] != 1700000200 || loaded.SeenDecisions["card:19"] != 1700000250 {
		t.Fatalf("unexpected SeenDecisions: %+v", loaded.SeenDecisions)
	}
	if !loaded.DeveloperMode() || loaded.Metadata["workspace_id"] != "T99999" {
		t.Fatalf("unexpected Metadata: %+v", loaded.Metadata)
	}

	// Multi-plugin isolation within the same project_id.
	tgStore, err := NewPGChatBridgeStateStore(pool, "proj-rt", testTelegramPluginID)
	if err != nil {
		t.Fatalf("NewPGChatBridgeStateStore (telegram): %v", err)
	}
	tgState, err := tgStore.Load(ctx)
	if err != nil {
		t.Fatalf("Load telegram state: %v", err)
	}
	if tgState.Cursor != "" || len(tgState.CorrMap) != 0 || len(tgState.Metadata) != 0 {
		t.Fatalf("expected isolated empty state for sibling plugin, got %+v", tgState)
	}

	// Cross-project isolation for the same plugin_id.
	otherProj, err := NewPGChatBridgeStateStore(pool, "proj-other", "vrn-plugin-slack")
	if err != nil {
		t.Fatalf("NewPGChatBridgeStateStore (other project): %v", err)
	}
	otherState, err := otherProj.Load(ctx)
	if err != nil {
		t.Fatalf("Load other project: %v", err)
	}
	if otherState.Cursor != "" || len(otherState.CorrMap) != 0 || len(otherState.SeenDecisions) != 0 {
		t.Fatalf("expected isolated empty state for other project, got %+v", otherState)
	}
}

func testChatBridgeStateStoreCursorSemantics(t *testing.T, pool *pgxpool.Pool) {
	ctx := t.Context()

	numStore, err := NewPGChatBridgeStateStore(pool, "proj-cur", testTelegramPluginID)
	if err != nil {
		t.Fatalf("NewPGChatBridgeStateStore (numeric): %v", err)
	}
	if _, err := numStore.UpdateCursor(ctx, "   "); err == nil {
		t.Fatal("expected error for blank cursor")
	}

	cur, err := numStore.UpdateCursor(ctx, "100")
	if err != nil || cur != "100" {
		t.Fatalf("UpdateCursor(100) = (%q, %v), want (100, nil)", cur, err)
	}
	// Regressing canonical integer cursor must keep 100.
	cur, err = numStore.UpdateCursor(ctx, "50")
	if err != nil || cur != "100" {
		t.Fatalf("UpdateCursor(50) = (%q, %v), want (100, nil)", cur, err)
	}
	if err := numStore.UpsertCorrelation(ctx, "m-55", ChatCorrelationEntry{TaskKey: "VRN-1363", RecordedAtUnix: 1700001000}); err != nil {
		t.Fatalf("UpsertCorrelation: %v", err)
	}
	if err := numStore.MarkDecisionSeen(ctx, "card:55", 1700001005); err != nil {
		t.Fatalf("MarkDecisionSeen: %v", err)
	}
	if err := numStore.SetDeveloperMode(ctx, true); err != nil {
		t.Fatalf("SetDeveloperMode: %v", err)
	}

	cur, err = numStore.UpdateCursor(ctx, "250")
	if err != nil || cur != "250" {
		t.Fatalf("UpdateCursor(250) = (%q, %v), want (250, nil)", cur, err)
	}
	// Save with stale numeric cursor or empty cursor must NOT regress 250.
	saved, err := numStore.Save(ctx, ChatBridgeState{
		Cursor:        "120",
		CorrMap:       map[string]ChatCorrelationEntry{"m-55": {TaskKey: "VRN-1363", RecordedAtUnix: 1700001000}},
		SeenDecisions: map[string]int64{"card:55": 1700001005},
		Metadata:      map[string]any{ChatMetaDeveloperMode: true},
	})
	if err != nil {
		t.Fatalf("Save with stale numeric cursor: %v", err)
	}
	if saved.Cursor != "250" || saved.CorrMap["m-55"].TaskKey != "VRN-1363" || !saved.DeveloperMode() {
		t.Fatalf("unexpected state after stale Save: %+v", saved)
	}
	savedEmpty, err := numStore.Save(ctx, ChatBridgeState{
		Cursor:   "",
		Metadata: map[string]any{ChatMetaDeveloperMode: true},
	})
	if err != nil {
		t.Fatalf("Save with empty cursor: %v", err)
	}
	if savedEmpty.Cursor != "250" {
		t.Fatalf("empty Save overwrote cursor to %q, want 250", savedEmpty.Cursor)
	}

	// Opaque non-numeric cursors (Slack ts, Matrix sync token) replace directly.
	opaqueStore, err := NewPGChatBridgeStateStore(pool, "proj-cur", "vrn-plugin-matrix")
	if err != nil {
		t.Fatalf("NewPGChatBridgeStateStore (opaque): %v", err)
	}
	if got, err := opaqueStore.UpdateCursor(ctx, "s72595_4483_1934"); err != nil || got != "s72595_4483_1934" {
		t.Fatalf("UpdateCursor(matrix1) = (%q, %v)", got, err)
	}
	if got, err := opaqueStore.UpdateCursor(ctx, "s100_next_token"); err != nil || got != "s100_next_token" {
		t.Fatalf("UpdateCursor(matrix2) = (%q, %v)", got, err)
	}
	savedOpaque, err := opaqueStore.Save(ctx, ChatBridgeState{Cursor: ""})
	if err != nil || savedOpaque.Cursor != "s100_next_token" {
		t.Fatalf("empty Save did not preserve opaque cursor: (%+v, %v)", savedOpaque, err)
	}
}

func testChatBridgeStateStoreCorrelationDecisionsAndMetadata(t *testing.T, pool *pgxpool.Pool) {
	ctx := t.Context()

	store, err := NewPGChatBridgeStateStore(pool, "proj-ops", "vrn-plugin-slack")
	if err != nil {
		t.Fatalf("NewPGChatBridgeStateStore: %v", err)
	}
	store.now = func() time.Time { return time.Unix(1700005000, 0).UTC() }

	if err := store.UpsertCorrelation(ctx, "   ", ChatCorrelationEntry{TaskKey: "VRN-1"}); err == nil {
		t.Fatal("expected error for blank msgID")
	}
	if err := store.MarkDecisionSeen(ctx, "   ", 1700000000); err == nil {
		t.Fatal("expected error for blank decision key")
	}
	if err := store.SetMetadata(ctx, "   ", "v"); err == nil {
		t.Fatal("expected error for blank metadata key")
	}
	if err := store.SetMetadata(ctx, "bad", make(chan int)); err == nil {
		t.Fatal("expected error for unmarshalable metadata value")
	}

	if err := store.UpsertCorrelation(ctx, " 1700001.0001 ", ChatCorrelationEntry{
		ChatID: " C1 ", ThreadID: " T1 ", TaskKey: " VRN-1363 ", QuestionID: " q-1 ",
		ReviewID: " 15 ", Rev: -3, AwaitingReturnReason: true,
	}); err != nil {
		t.Fatalf("UpsertCorrelation: %v", err)
	}
	if err := store.MarkDecisionSeen(ctx, " 15:2 ", 1700002100); err != nil {
		t.Fatalf("MarkDecisionSeen: %v", err)
	}
	if err := store.MarkDecisionSeen(ctx, "15:2", 1700001900); err != nil {
		t.Fatalf("MarkDecisionSeen older: %v", err)
	}
	if err := store.MarkDecisionSeen(ctx, "card:99", 0); err != nil {
		t.Fatalf("MarkDecisionSeen default ts: %v", err)
	}
	if err := store.SetMetadata(ctx, "channel", "C1"); err != nil {
		t.Fatalf("SetMetadata(channel): %v", err)
	}
	if err := store.SetDeveloperMode(ctx, true); err != nil {
		t.Fatalf("SetDeveloperMode(true): %v", err)
	}

	loaded, err := store.Load(ctx)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	gotCorr := loaded.CorrMap["1700001.0001"]
	if gotCorr.ChatID != "C1" || gotCorr.ThreadID != "T1" || gotCorr.TaskKey != "VRN-1363" ||
		gotCorr.QuestionID != "q-1" || gotCorr.ReviewID != "15" || gotCorr.Rev != 0 ||
		!gotCorr.AwaitingReturnReason || gotCorr.RecordedAtUnix != 1700005000 {
		t.Fatalf("unexpected CorrMap entry: %+v", gotCorr)
	}
	if loaded.SeenDecisions["15:2"] != 1700002100 || loaded.SeenDecisions["card:99"] != 1700005000 {
		t.Fatalf("unexpected SeenDecisions: %+v", loaded.SeenDecisions)
	}
	if !loaded.DeveloperMode() || loaded.Metadata["channel"] != "C1" {
		t.Fatalf("unexpected Metadata: %+v", loaded.Metadata)
	}

	// Nil metadata value deletes only that key; toggling developer_mode preserves remaining keys.
	if err := store.SetMetadata(ctx, "channel", nil); err != nil {
		t.Fatalf("SetMetadata(channel=nil): %v", err)
	}
	if err := store.SetDeveloperMode(ctx, false); err != nil {
		t.Fatalf("SetDeveloperMode(false): %v", err)
	}
	after, err := store.Load(ctx)
	if err != nil {
		t.Fatalf("Load after metadata update: %v", err)
	}
	if _, exists := after.Metadata["channel"]; exists {
		t.Fatal("expected channel metadata key to be deleted")
	}
	if after.DeveloperMode() {
		t.Fatal("expected DeveloperMode to be false")
	}
	if after.CorrMap["1700001.0001"].TaskKey != "VRN-1363" || after.SeenDecisions["15:2"] != 1700002100 {
		t.Fatalf("metadata update lost correlation or decisions: %+v", after)
	}

	// Metadata bounds check.
	tooManyMeta := make(map[string]any, MaxChatMetadataKeys+1)
	for i := range MaxChatMetadataKeys + 1 {
		tooManyMeta[fmt.Sprintf("k-%03d", i)] = i
	}
	if _, err := store.Save(ctx, ChatBridgeState{Metadata: tooManyMeta}); err == nil {
		t.Fatal("expected error when metadata exceeds MaxChatMetadataKeys")
	}
	if _, err := store.Save(ctx, ChatBridgeState{
		Metadata: map[string]any{"blob": strings.Repeat("a", MaxChatMetadataBytes)},
	}); err == nil {
		t.Fatal("expected error when metadata exceeds MaxChatMetadataBytes")
	}
}

func testChatBridgeStateStorePruningAndDelete(t *testing.T, pool *pgxpool.Pool) {
	ctx := t.Context()

	store, err := NewPGChatBridgeStateStore(pool, "proj-prune", "vrn-plugin-discord")
	if err != nil {
		t.Fatalf("NewPGChatBridgeStateStore: %v", err)
	}

	corr := make(map[string]ChatCorrelationEntry, MaxChatCorrEntries+25)
	for i := range MaxChatCorrEntries + 25 {
		corr[fmt.Sprintf("m-%04d", i)] = ChatCorrelationEntry{
			TaskKey:        "VRN-1363",
			RecordedAtUnix: int64(1000 + i),
		}
	}
	seen := make(map[string]int64, MaxChatSeenDecisions+30)
	for i := range MaxChatSeenDecisions + 30 {
		seen[fmt.Sprintf("d-%04d", i)] = int64(2000 + i)
	}

	saved, err := store.Save(ctx, ChatBridgeState{
		Cursor:        "cur-777",
		CorrMap:       corr,
		SeenDecisions: seen,
		Metadata:      map[string]any{"guild": "G1"},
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
	if _, exists := saved.CorrMap["m-0024"]; exists {
		t.Fatal("expected m-0024 to be evicted")
	}
	if _, exists := saved.CorrMap["m-0025"]; !exists {
		t.Fatal("expected boundary m-0025 to be retained")
	}
	if _, exists := saved.SeenDecisions["d-0029"]; exists {
		t.Fatal("expected d-0029 to be evicted")
	}
	if _, exists := saved.SeenDecisions["d-0030"]; !exists {
		t.Fatal("expected boundary d-0030 to be retained")
	}
	if saved.Cursor != "cur-777" || saved.Metadata["guild"] != "G1" {
		t.Fatalf("pruning lost cursor or metadata: %+v", saved)
	}

	if err := store.Delete(ctx); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	afterDelete, err := store.Load(ctx)
	if err != nil {
		t.Fatalf("Load after Delete: %v", err)
	}
	if afterDelete.Cursor != "" || len(afterDelete.CorrMap) != 0 ||
		len(afterDelete.SeenDecisions) != 0 || len(afterDelete.Metadata) != 0 {
		t.Fatalf("expected empty state after Delete, got %+v", afterDelete)
	}
	if err := store.Delete(ctx); err != nil {
		t.Fatalf("second Delete should be idempotent, got: %v", err)
	}
}

func testChatBridgeStateStoreBackfillFromTelegram(t *testing.T, pool *pgxpool.Pool) {
	ctx := t.Context()
	q := dbgen.New(pool)

	corr1, err := json.Marshal(map[string]ChatCorrelationEntry{
		"1001": {
			TaskKey:              "VRN-1307",
			QuestionID:           "q-9",
			ReviewID:             "77",
			Rev:                  3,
			AwaitingReturnReason: true,
			RecordedAtUnix:       1700000100,
		},
	})
	if err != nil {
		t.Fatalf("marshal corr1: %v", err)
	}
	seen1, err := json.Marshal(map[string]int64{
		"77:3":                     1700000200,
		testLegacyDeveloperModeKey: 1,
	})
	if err != nil {
		t.Fatalf("marshal seen1: %v", err)
	}
	if _, err := q.TelegramStateUpsert(ctx, dbgen.TelegramStateUpsertParams{
		ProjectID:     "proj-bf",
		PluginID:      testTelegramPluginID,
		PollOffset:    4201,
		CorrMap:       corr1,
		SeenDecisions: seen1,
	}); err != nil {
		t.Fatalf("seed telegram state 1: %v", err)
	}

	seen2, err := json.Marshal(map[string]int64{"card:1": 1700000300})
	if err != nil {
		t.Fatalf("marshal seen2: %v", err)
	}
	if _, err := q.TelegramStateUpsert(ctx, dbgen.TelegramStateUpsertParams{
		ProjectID:     "proj-bf-zero",
		PluginID:      testTelegramPluginID,
		PollOffset:    0,
		CorrMap:       json.RawMessage(`{}`),
		SeenDecisions: seen2,
	}); err != nil {
		t.Fatalf("seed telegram state 2: %v", err)
	}

	migSQL, err := os.ReadFile("../sql/migrations/extra/071_plugin_bridge_state.sql")
	if err != nil {
		t.Fatalf("read migration 071: %v", err)
	}
	if _, err := pool.Exec(ctx, string(migSQL)); err != nil {
		t.Fatalf("execute migration 071 backfill: %v", err)
	}

	chatStore1, err := NewPGChatBridgeStateStore(pool, "proj-bf", testTelegramPluginID)
	if err != nil {
		t.Fatalf("NewPGChatBridgeStateStore(1): %v", err)
	}
	got1, err := chatStore1.Load(ctx)
	if err != nil {
		t.Fatalf("Load backfilled row 1: %v", err)
	}
	if got1.Cursor != "4201" {
		t.Fatalf("backfilled Cursor = %q, want 4201", got1.Cursor)
	}
	if got1.CorrMap["1001"].TaskKey != "VRN-1307" || got1.CorrMap["1001"].Rev != 3 || !got1.CorrMap["1001"].AwaitingReturnReason {
		t.Fatalf("unexpected backfilled CorrMap: %+v", got1.CorrMap)
	}
	if got1.SeenDecisions["77:3"] != 1700000200 {
		t.Fatalf("unexpected backfilled SeenDecisions: %+v", got1.SeenDecisions)
	}
	if _, leaked := got1.SeenDecisions[testLegacyDeveloperModeKey]; leaked {
		t.Fatalf("developer mode sentinel leaked into SeenDecisions: %+v", got1.SeenDecisions)
	}
	if !got1.DeveloperMode() {
		t.Fatalf("expected DeveloperMode=true in backfilled Metadata, got %+v", got1.Metadata)
	}

	chatStore2, err := NewPGChatBridgeStateStore(pool, "proj-bf-zero", testTelegramPluginID)
	if err != nil {
		t.Fatalf("NewPGChatBridgeStateStore(2): %v", err)
	}
	got2, err := chatStore2.Load(ctx)
	if err != nil {
		t.Fatalf("Load backfilled row 2: %v", err)
	}
	if got2.Cursor != "" || got2.DeveloperMode() || len(got2.Metadata) != 0 || got2.SeenDecisions["card:1"] != 1700000300 {
		t.Fatalf("unexpected backfilled row 2: %+v", got2)
	}

	// Re-running migration 071 must be idempotent and never overwrite newer plugin_bridge_state rows.
	if _, err := chatStore1.UpdateCursor(ctx, "5000"); err != nil {
		t.Fatalf("UpdateCursor(5000): %v", err)
	}
	if err := chatStore1.SetMetadata(ctx, "extra", "keep"); err != nil {
		t.Fatalf("SetMetadata(extra): %v", err)
	}
	if _, err := pool.Exec(ctx, string(migSQL)); err != nil {
		t.Fatalf("re-execute migration 071: %v", err)
	}
	afterRerun, err := chatStore1.Load(ctx)
	if err != nil {
		t.Fatalf("Load after migration rerun: %v", err)
	}
	if afterRerun.Cursor != "5000" || afterRerun.Metadata["extra"] != "keep" {
		t.Fatalf("migration rerun clobbered newer state: %+v", afterRerun)
	}
}
