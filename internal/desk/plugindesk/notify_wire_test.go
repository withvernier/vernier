package plugindesk

import (
	"context"
	"encoding/json"
	"slices"
	"testing"

	"go.uber.org/goleak"

	"vernier/internal/plugins"
	"vernier/pkg/pluginapi"
)

type captureNotifyRPCInvoker struct {
	methods  []string
	payloads []any
}

func (c *captureNotifyRPCInvoker) Call(_ context.Context, method string, params, out any) error {
	c.methods = append(c.methods, method)
	c.payloads = append(c.payloads, params)
	if dst, ok := out.(*pluginapi.NotifySendResult); ok {
		*dst = pluginapi.NotifySendResult{Delivered: true, MessageID: "901"}
	}
	return nil
}

func TestNotifyDeskEventMergeCompletedDispatchAndIFC(t *testing.T) {
	defer goleak.VerifyNone(t)
	ctx := context.Background()

	client := &fakeChatPluginClient{}
	rt, bridge, cleanup := newTestChatRuntimeForBridge(t, "proj-merge", client, &fakeDeskChatFacade{}, plugins.IngressPolicy{
		AllowedUsers:     map[string]bool{"86481605": true},
		AllowedChannelID: "86481605",
	}, pluginapi.NotifyRedactionSummary)
	defer cleanup()

	// 1. Public explicit merge_completed + shift.summary dispatches cleanly without review buttons or gate noise.
	if err := rt.NotifyDeskEventSync(ctx, DeskNotifyPayload{
		Kind:      pluginapi.NotifyEventShiftSummary,
		EventType: "merge_completed",
		TaskKey:   "VRN-1301",
		Title:     "VRN-1301 влита в main",
		Body:      "Починен рендеринг карточек и /pending",
		Rev:       13012,
	}); err != nil {
		t.Fatalf("NotifyDeskEventSync(public merge_completed): %v", err)
	}

	// 2. Public inferred merge_completed (without explicit Kind, with Level=MERGE and accidental ReviewID) still maps to shift.summary without gate_level/review_id.
	if err := rt.NotifyDeskEventSync(ctx, DeskNotifyPayload{
		EventType: "merge_completed",
		Level:     "MERGE",
		TaskKey:   "VRN-1304",
		Title:     "Telegram UX обновлён",
		Body:      "Убрано спам-подтверждение",
		ReviewID:  777,
		Rev:       13012,
	}); err != nil {
		t.Fatalf("NotifyDeskEventSync(inferred merge_completed): %v", err)
	}

	// 3. Private merge_completed event MUST be hard-dropped fail-closed by 2D IFC (sync + async).
	sentBeforePrivate := bridge.NotifyStats().Sent
	if err := rt.NotifyDeskEventSync(ctx, DeskNotifyPayload{
		Kind:      pluginapi.NotifyEventShiftSummary,
		EventType: "merge_completed",
		TaskKey:   "VRN-9999",
		Title:     "СЕКРЕТНАЯ ЗАДАЧА влита в main",
		Body:      "Приватные подробности не должны покинуть Desk",
		Rev:       13013,
		Private:   true,
	}); err != nil {
		t.Fatalf("NotifyDeskEventSync(private merge_completed): %v", err)
	}
	rt.NotifyDeskEvent(DeskNotifyPayload{
		Kind:      pluginapi.NotifyEventShiftSummary,
		EventType: "merge_completed",
		TaskKey:   "VRN-9998",
		Title:     "ПРИВАТНЫЙ АСИНХРОННЫЙ ПУШ",
		Private:   true,
	})

	client.mu.Lock()
	notifs := slices.Clone(client.notifications)
	client.mu.Unlock()
	if len(notifs) != 2 {
		t.Fatalf("dispatched %d notifications, want 2 (private must be hard-dropped): %+v", len(notifs), notifs)
	}
	if bridge.NotifyStats().Sent != sentBeforePrivate {
		t.Fatalf("private merge event mutated NotifyStats().Sent: got %d, want %d", bridge.NotifyStats().Sent, sentBeforePrivate)
	}

	first := notifs[0].Event
	if first.Kind != pluginapi.NotifyEventShiftSummary || first.TaskKey != "VRN-1301" ||
		first.Title != "VRN-1301 влита в main" || first.Summary != "Починен рендеринг карточек и /pending" ||
		first.Attributes["event_type"] != "merge_completed" || first.Attributes["gate_level"] != "" || first.Attributes["review_id"] != "" {
		t.Fatalf("unexpected first merge event: %+v", first)
	}
	second := notifs[1].Event
	if second.Kind != pluginapi.NotifyEventShiftSummary || second.TaskKey != "VRN-1304" ||
		second.Attributes["gate_level"] != "" || second.Attributes["review_id"] != "" || second.DedupeKey == first.DedupeKey {
		t.Fatalf("unexpected second merge event: %+v", second)
	}

	// Verify notify/send wire payload carries event fields with zero gate_level/review_id.
	rpc := &captureNotifyRPCInvoker{}
	rpcClient := NewRegistryChatClient(nil, rpc)
	if _, err := rpcClient.SendNotification(ctx, DefaultTelegramPluginID, notifs[0]); err != nil {
		t.Fatalf("registryChatClient.SendNotification: %v", err)
	}
	if len(rpc.payloads) != 1 || rpc.methods[0] != pluginapi.MethodNotifySend {
		t.Fatalf("captured RPC calls = (%v, %d), want ([%s], 1)", rpc.methods, len(rpc.payloads), pluginapi.MethodNotifySend)
	}
	raw, err := json.Marshal(rpc.payloads[0])
	if err != nil {
		t.Fatalf("marshal notify payload: %v", err)
	}
	var wire struct {
		Event pluginapi.NotifyEvent `json:"event"`
	}
	if err := json.Unmarshal(raw, &wire); err != nil {
		t.Fatalf("unmarshal notify payload: %v", err)
	}
	if wire.Event.Kind != pluginapi.NotifyEventShiftSummary || wire.Event.TaskKey != "VRN-1301" ||
		wire.Event.Title != "VRN-1301 влита в main" || wire.Event.Summary != "Починен рендеринг карточек и /pending" {
		t.Fatalf("unexpected notify/send wire payload: %+v", wire.Event)
	}
	if wire.Event.Attributes["gate_level"] != "" {
		t.Fatalf("merge notify/send wire payload must omit gate_level: %v", wire.Event.Attributes)
	}
	if wire.Event.Attributes["review_id"] != "" {
		t.Fatalf("merge notify/send wire payload must omit review_id: %v", wire.Event.Attributes)
	}
}
