package desk

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"go.uber.org/goleak"

	"vernier/internal/desk/plugindesk"
	"vernier/internal/plugins"
	"vernier/pkg/pluginapi"
)

type fakeDeskTelegramRPCInvoker struct {
	mu      sync.Mutex
	methods []string
}

func (f *fakeDeskTelegramRPCInvoker) Call(_ context.Context, method string, _ any, out any) error {
	f.mu.Lock()
	f.methods = append(f.methods, method)
	f.mu.Unlock()
	switch ptr := out.(type) {
	case *plugindesk.TelegramPollOnceResult:
		*ptr = plugindesk.TelegramPollOnceResult{NextOffset: 9}
	case *plugindesk.TelegramReplyResult:
		*ptr = plugindesk.TelegramReplyResult{MessageID: 88, ExternalID: "88"}
	default:
		if p, ok := out.(interface{}); ok {
			_ = p
		}
	}
	return nil
}

func TestTelegramBridgeRegistryAdapterAndAppActionsGuards(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreCurrent())
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	rpc := &fakeDeskTelegramRPCInvoker{}
	adapter := plugindesk.NewRegistryTelegramClient(nil, rpc)
	if res, err := adapter.PollOnce(ctx, plugindesk.DefaultTelegramPluginID, plugindesk.TelegramPollOnceParams{}); err != nil || res.NextOffset != 9 {
		t.Fatalf("adapter.PollOnce = (%+v, %v)", res, err)
	}
	if res, err := adapter.Reply(ctx, plugindesk.DefaultTelegramPluginID, plugindesk.TelegramReplyParams{Text: "Готово"}); err != nil || res.MessageID != 88 {
		t.Fatalf("adapter.Reply = (%+v, %v)", res, err)
	}
	secret := "ghp_" + "9xK2mPqR7vN4wL8sT3bF6hJ1cD5zA0yE2uW4"
	if _, err := adapter.Reply(ctx, plugindesk.DefaultTelegramPluginID, plugindesk.TelegramReplyParams{Text: "leak=" + secret}); !errors.Is(err, plugins.ErrOutboundSecretBlocked) {
		t.Fatalf("adapter.Reply secret = %v, want ErrOutboundSecretBlocked", err)
	}
	if res, err := adapter.SendNotification(ctx, plugindesk.DefaultTelegramPluginID, pluginapi.NotifySendParams{
		Event: pluginapi.NotifyEvent{
			SchemaVersion: pluginapi.NotifySchemaVersion,
			Kind:          pluginapi.NotifyEventDecisionBlocked,
			Priority:      pluginapi.NotifyPriorityP0,
			RedactionMode: pluginapi.NotifyRedactionSummary,
			OccurredAt:    time.Now().UTC(),
			Title:         "Решение",
		},
	}); err != nil || !res.Delivered {
		t.Fatalf("adapter.SendNotification = (%+v, %v)", res, err)
	}
	if !slices.Equal(rpc.methods, []string{"telegram/poll_once", "telegram/reply", pluginapi.MethodNotifySend}) {
		t.Fatalf("rpc methods = %v", rpc.methods)
	}

	// Uninitialized App actions fail closed without panicking.
	appActs := newAppTelegramActions(&App{})
	if _, err := appActs.SendCoordinatorPrompt(ctx, "hi"); err == nil {
		t.Fatal("expected error for uninitialized App.SendCoordinatorPrompt")
	}
	if _, err := appActs.AnswerQuestion(ctx, "VRN-1", "1", "ok"); err == nil {
		t.Fatal("expected error for uninitialized App.AnswerQuestion")
	}
	if _, err := appActs.GetShiftStatus(ctx); err == nil {
		t.Fatal("expected error for uninitialized App.GetShiftStatus")
	}
	if _, err := appActs.StopTaskRun(ctx, "VRN-1"); err == nil {
		t.Fatal("expected error for uninitialized App.StopTaskRun")
	}
	if _, err := appActs.DecideReview(ctx, 1, 1, "approve", ""); err == nil {
		t.Fatal("expected error for uninitialized App.DecideReview")
	}
}
