package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"go.uber.org/goleak"

	"vernier/pkg/pluginapi"
)

type recordingEventDeliverer struct {
	mu       sync.Mutex
	received map[string][]pluginapi.EventEnvelope
	delayFor map[string]time.Duration
}

func newRecordingEventDeliverer() *recordingEventDeliverer {
	return &recordingEventDeliverer{
		received: make(map[string][]pluginapi.EventEnvelope),
		delayFor: make(map[string]time.Duration),
	}
}

func (d *recordingEventDeliverer) DeliverEvent(ctx context.Context, pluginID string, ev pluginapi.EventEnvelope) error {
	d.mu.Lock()
	delay := d.delayFor[pluginID]
	d.mu.Unlock()
	if delay > 0 {
		select {
		case <-time.After(delay):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	d.mu.Lock()
	d.received[pluginID] = append(d.received[pluginID], ev)
	d.mu.Unlock()
	return nil
}

func (d *recordingEventDeliverer) EventsFor(pluginID string) []pluginapi.EventEnvelope {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.received[pluginID])
}

func testPublicBusEvent(id, typ, summary string) pluginapi.EventEnvelope {
	return pluginapi.EventEnvelope{
		SchemaVersion: pluginapi.EventsSchemaVersion,
		EventID:       id,
		Type:          typ,
		ProjectID:     "proj-vernier",
		TaskKey:       "VRN-1272",
		Part:          "R1",
		GateLevel:     "A0",
		Summary:       summary,
		DeepLinkURI:   "vernier://tasks/VRN-1272",
		Timestamp:     "2026-12-26T16:52:34Z",
		Attributes:    map[string]string{"stage": "impl"},
	}
}

func TestEventBusPrivateHardDropRedactionGlobRoutingAndTimeout(t *testing.T) {
	defer goleak.VerifyNone(t)

	deliv := newRecordingEventDeliverer()
	deliv.delayFor["slow-plugin"] = 500 * time.Millisecond
	bus := NewEventBus(deliv, 60*time.Millisecond)
	bus.Subscribe("task-plugin", []string{"task.*"})
	bus.Subscribe("merge-plugin", []string{"merge.*"})
	bus.Subscribe("slow-plugin", []string{"*"})

	// 1. 2D IFC private hard-drop: zero plugins notified, DroppedPrivate=true.
	privReport := bus.Publish(context.Background(), testPublicBusEvent("e-priv", "task.created", "secret context"), "private")
	if !privReport.DroppedPrivate || privReport.Matched != 0 || privReport.Delivered != 0 {
		t.Fatalf("private publish report = %+v, want DroppedPrivate=true and 0 deliveries", privReport)
	}
	if len(deliv.EventsFor("task-plugin")) != 0 || len(deliv.EventsFor("slow-plugin")) != 0 {
		t.Fatalf("private event leaked to subscribers: %+v", deliv.received)
	}

	// 2. Secret redaction in Summary and Attributes + glob routing (task.* vs merge.*).
	tok := testSyntheticGitHubPAT()
	ev := testPublicBusEvent("e-task-1", "task.created", "Leak\u202E token="+tok)
	ev.Attributes = map[string]string{"note": "api=" + tok}
	rep := bus.Publish(context.Background(), ev, "public")
	if rep.DroppedPrivate || rep.Matched != 2 || rep.Delivered != 1 || rep.Failed != 1 {
		t.Fatalf("task.created report = %+v, want matched=2 delivered=1 failed=1 (slow timeout)", rep)
	}
	if len(deliv.EventsFor("merge-plugin")) != 0 {
		t.Fatalf("merge-plugin unexpectedly received task.created")
	}
	gotTask := deliv.EventsFor("task-plugin")
	if len(gotTask) != 1 {
		t.Fatalf("task-plugin received %d events, want 1", len(gotTask))
	}
	if strings.Contains(gotTask[0].Summary, tok) || strings.Contains(gotTask[0].Summary, "\u202E") {
		t.Fatalf("Summary was not redacted/stripped: %q", gotTask[0].Summary)
	}
	if strings.Contains(gotTask[0].Attributes["note"], tok) {
		t.Fatalf("Attributes value was not redacted: %q", gotTask[0].Attributes["note"])
	}
	var slowTimedOut bool
	for _, r := range rep.Results {
		if r.PluginID == "slow-plugin" && r.TimedOut {
			slowTimedOut = true
		}
	}
	if !slowTimedOut {
		t.Fatalf("expected slow-plugin to time out without stalling task-plugin: %+v", rep.Results)
	}

	// 3. Unsubscribe slow-plugin and route merge.* only to merge-plugin.
	bus.Unsubscribe("slow-plugin")
	mergeRep := bus.Publish(context.Background(), testPublicBusEvent("e-merge-1", "merge.ready", "PR ready"), "public")
	if mergeRep.Matched != 1 || mergeRep.Delivered != 1 || len(deliv.EventsFor("merge-plugin")) != 1 {
		t.Fatalf("merge.ready report = %+v, merge-plugin len=%d", mergeRep, len(deliv.EventsFor("merge-plugin")))
	}
	if len(deliv.EventsFor("task-plugin")) != 1 {
		t.Fatalf("task-plugin should not receive merge.ready")
	}
}

func TestEventBusLiveSubprocessDeliverRoundTrip(t *testing.T) {
	defer goleak.VerifyNone(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	root := t.TempDir()
	pluginDir := filepath.Join(root, "plugins", "events")
	if err := os.MkdirAll(pluginDir, 0o700); err != nil {
		t.Fatalf("mkdir pluginDir: %v", err)
	}
	manifest := testEventBusPluginManifest()
	mRaw, _ := json.Marshal(manifest)
	if err := os.WriteFile(filepath.Join(pluginDir, "manifest.json"), mRaw, 0o644); err != nil {
		t.Fatalf("write manifest: %v", err)
	}
	binPath := filepath.Join(pluginDir, "vrn-plugin-events")
	copyTestBinary(t, os.Args[0], binPath)

	reg, err := NewRegistry(RegistryOptions{
		Discover: DiscoverOptions{PluginsDir: filepath.Join(root, "plugins"), DisableSystemDir: true, DisableUserDir: true},
		PinStore: NewPinStore(filepath.Join(root, "pins.json")), ProjectID: "proj-events",
		DefaultPoolMode: PoolModePooled, IdleTTL: 5 * time.Second, ShutdownGrace: 300 * time.Millisecond,
		ExtraArgsForPlugin: func(DiscoveredPlugin) []string {
			return []string{"-test.run=^TestEventBusHelperProcess$", "--", "--vrn-eventbus-helper"}
		},
	})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	defer func() { _ = reg.Shutdown(ctx) }()

	binSum, _ := ComputeFileSHA256(binPath)
	schemaSum, _ := ComputeToolSchemaSHA256(manifest)
	if err := reg.Trust(manifest.ID, TrustPin{PluginID: manifest.ID, Version: manifest.Version, BinarySHA256: binSum, ToolSchemaSHA256: schemaSum}); err != nil {
		t.Fatalf("Trust: %v", err)
	}
	if err := reg.Enable(manifest.ID); err != nil {
		t.Fatalf("Enable: %v", err)
	}

	bus := NewEventBus(reg, 5*time.Second)
	bus.Subscribe(manifest.ID, []string{"task.*"})

	rep := bus.Publish(ctx, testPublicBusEvent("e-live-1", "task.completed", "Live roundtrip"), "public")
	if rep.Matched != 1 || rep.Delivered != 1 || rep.Failed != 0 {
		t.Fatalf("live events/deliver report = %+v, want matched=1 delivered=1 failed=0", rep)
	}

	// Non-matching event is not delivered.
	skipRep := bus.Publish(ctx, testPublicBusEvent("e-live-2", "merge.ready", "Ignored"), "public")
	if skipRep.Matched != 0 || skipRep.Delivered != 0 {
		t.Fatalf("non-matching live report = %+v, want matched=0", skipRep)
	}
}

type recordingIngressHandlers struct {
	mu        sync.Mutex
	signals   []pluginapi.IngressCommand
	prompts   []pluginapi.IngressCommand
	replies   []pluginapi.IngressCommand
	commands  []pluginapi.IngressCommand
	decisions []pluginapi.IngressCommand
}

func newRecordingIngressHandlers() (*recordingIngressHandlers, IngressHandler) {
	rec := &recordingIngressHandlers{}
	h := IngressHandler{
		OnSignal: func(_ context.Context, cmd pluginapi.IngressCommand) error {
			rec.mu.Lock()
			rec.signals = append(rec.signals, cmd)
			rec.mu.Unlock()
			return nil
		},
		OnPrompt: func(_ context.Context, cmd pluginapi.IngressCommand) error {
			rec.mu.Lock()
			rec.prompts = append(rec.prompts, cmd)
			rec.mu.Unlock()
			return nil
		},
		OnReply: func(_ context.Context, cmd pluginapi.IngressCommand) error {
			rec.mu.Lock()
			rec.replies = append(rec.replies, cmd)
			rec.mu.Unlock()
			return nil
		},
		OnCommand: func(_ context.Context, cmd pluginapi.IngressCommand) error {
			rec.mu.Lock()
			rec.commands = append(rec.commands, cmd)
			rec.mu.Unlock()
			return nil
		},
		OnDecision: func(_ context.Context, cmd pluginapi.IngressCommand) error {
			rec.mu.Lock()
			rec.decisions = append(rec.decisions, cmd)
			rec.mu.Unlock()
			return nil
		},
	}
	return rec, h
}

func TestIngressGateAllowlistSecretsAndHandlerRouting(t *testing.T) {
	defer goleak.VerifyNone(t)

	rec, handler := newRecordingIngressHandlers()
	gate := NewIngressGate(IngressPolicy{
		AllowedUsers:                   map[string]bool{"op-1": true},
		AllowedChannelID:               "chat-100",
		AllowRemoteDecisions:           true,
		RequirePrivateChatForDecisions: true,
	}, handler, 16)

	// Unauthorized user dropped.
	err := gate.Handle(context.Background(), pluginapi.IngressCommand{
		Kind: pluginapi.IngressKindPrompt, SourcePlugin: "tg", UpdateID: "u-unauth",
		ExternalUserID: "intruder", ChannelID: "chat-100", ChatType: "private", Text: "hello",
	})
	if !errors.Is(err, ErrIngressUnauthorizedUser) {
		t.Fatalf("unauthorized user: got %v, want ErrIngressUnauthorizedUser", err)
	}

	// Wrong channel dropped.
	err = gate.Handle(context.Background(), pluginapi.IngressCommand{
		Kind: pluginapi.IngressKindPrompt, SourcePlugin: "tg", UpdateID: "u-badchan",
		ExternalUserID: "op-1", ChannelID: "chat-999", ChatType: "private", Text: "hello",
	})
	if !errors.Is(err, ErrIngressUnauthorizedChannel) {
		t.Fatalf("wrong channel: got %v, want ErrIngressUnauthorizedChannel", err)
	}

	// Secret in inbound text blocked (including zero-width obfuscated secret).
	tok := testSyntheticGitHubPAT()
	obfTok := tok[:4] + "\u200B" + tok[4:]
	err = gate.Handle(context.Background(), pluginapi.IngressCommand{
		Kind: pluginapi.IngressKindPrompt, SourcePlugin: "tg", UpdateID: "u-sec",
		ExternalUserID: "op-1", ChannelID: "chat-100", ChatType: "private", Text: "use token=" + obfTok,
	})
	if !errors.Is(err, ErrIngressSecretBlocked) || strings.Contains(err.Error(), tok) {
		t.Fatalf("inbound secret: got %v, want ErrIngressSecretBlocked without raw token", err)
	}

	// Valid signal, prompt, reply, command routed to exact handlers with invisible Unicode stripped.
	validNonDecisions := []pluginapi.IngressCommand{
		{
			Kind: pluginapi.IngressKindSignal, SourcePlugin: "tg", UpdateID: "u-sig",
			ExternalUserID: "op-1", ChannelID: "chat-100", ChatType: "private", Text: "ci\u202E alert",
		},
		{
			Kind: pluginapi.IngressKindPrompt, SourcePlugin: "tg", UpdateID: "u-prm",
			ExternalUserID: "op-1", ChannelID: "chat-100", ChatType: "private", TaskKey: "VRN-1272", Text: "check\u200B progress",
		},
		{
			Kind: pluginapi.IngressKindReply, SourcePlugin: "tg", UpdateID: "u-rep",
			ExternalUserID: "op-1", ChannelID: "chat-100", ChatType: "private", QuestionID: "ask-7", Text: "option A",
		},
		{
			Kind: pluginapi.IngressKindCommand, SourcePlugin: "tg", UpdateID: "u-cmd",
			ExternalUserID: "op-1", ChannelID: "chat-100", ChatType: "private", Action: "brief",
		},
	}
	for _, cmd := range validNonDecisions {
		if err := gate.Handle(context.Background(), cmd); err != nil {
			t.Fatalf("valid %s failed: %v", cmd.Kind, err)
		}
	}
	if len(rec.signals) != 1 || rec.signals[0].Text != "ci alert" ||
		len(rec.prompts) != 1 || rec.prompts[0].Text != "check progress" ||
		len(rec.replies) != 1 || rec.replies[0].QuestionID != "ask-7" ||
		len(rec.commands) != 1 || rec.commands[0].Action != "brief" {
		t.Fatalf("handler routing mismatch: signals=%+v prompts=%+v replies=%+v commands=%+v",
			rec.signals, rec.prompts, rec.replies, rec.commands)
	}

	// Duplicate UpdateID rejected.
	if err := gate.Handle(context.Background(), validNonDecisions[0]); !errors.Is(err, ErrIngressReplay) {
		t.Fatalf("duplicate UpdateID: got %v, want ErrIngressReplay", err)
	}
}

func TestIngressGateDecisionGuardAndReplayProtection(t *testing.T) {
	defer goleak.VerifyNone(t)

	rec, handler := newRecordingIngressHandlers()
	gate := NewIngressGate(IngressPolicy{
		AllowedUsers:                   map[string]bool{"op-1": true},
		AllowedChannelID:               "chat-100",
		AllowRemoteDecisions:           true,
		RequirePrivateChatForDecisions: true,
	}, handler, 16)

	// Decision blocked in group chat.
	err := gate.Handle(context.Background(), pluginapi.IngressCommand{
		Kind: pluginapi.IngressKindDecision, SourcePlugin: "tg", UpdateID: "u-dec-grp",
		ExternalUserID: "op-1", ChannelID: "chat-100", ChatType: "group",
		Action: pluginapi.IngressDecisionApprove, ReviewID: 50, Rev: 10,
	})
	if !errors.Is(err, ErrIngressDecisionForbidden) {
		t.Fatalf("group chat decision: got %v, want ErrIngressDecisionForbidden", err)
	}

	// Decision allowed in single-user private chat, duplicate (ReviewID, Rev) rejected.
	if err := gate.Handle(context.Background(), pluginapi.IngressCommand{
		Kind: pluginapi.IngressKindDecision, SourcePlugin: "tg", UpdateID: "u-dec-1",
		ExternalUserID: "op-1", ChannelID: "chat-100", ChatType: "private",
		Action: pluginapi.IngressDecisionApprove, ReviewID: 50, Rev: 10,
	}); err != nil {
		t.Fatalf("valid single-user private decision failed: %v", err)
	}
	if len(rec.decisions) != 1 {
		t.Fatalf("decisions len=%d, want 1", len(rec.decisions))
	}
	err = gate.Handle(context.Background(), pluginapi.IngressCommand{
		Kind: pluginapi.IngressKindDecision, SourcePlugin: "tg", UpdateID: "u-dec-2",
		ExternalUserID: "op-1", ChannelID: "chat-100", ChatType: "private",
		Action: pluginapi.IngressDecisionReturn, ReviewID: 50, Rev: 10,
	})
	if !errors.Is(err, ErrIngressReplay) {
		t.Fatalf("duplicate (ReviewID, Rev): got %v, want ErrIngressReplay", err)
	}

	// Decision blocked when AllowRemoteDecisions == false.
	noDecGate := NewIngressGate(IngressPolicy{
		AllowedUsers:         map[string]bool{"op-1": true},
		AllowedChannelID:     "chat-100",
		AllowRemoteDecisions: false,
	}, handler, 16)
	err = noDecGate.Handle(context.Background(), pluginapi.IngressCommand{
		Kind: pluginapi.IngressKindDecision, SourcePlugin: "tg", UpdateID: "u-nodec",
		ExternalUserID: "op-1", ChannelID: "chat-100", ChatType: "private",
		Action: pluginapi.IngressDecisionApprove, ReviewID: 51, Rev: 11,
	})
	if !errors.Is(err, ErrIngressDecisionForbidden) {
		t.Fatalf("AllowRemoteDecisions=false: got %v, want ErrIngressDecisionForbidden", err)
	}

	// Decision blocked when len(AllowedUsers) > 1.
	multiUserGate := NewIngressGate(IngressPolicy{
		AllowedUsers:         map[string]bool{"op-1": true, "op-2": true},
		AllowedChannelID:     "chat-100",
		AllowRemoteDecisions: true,
	}, handler, 16)
	err = multiUserGate.Handle(context.Background(), pluginapi.IngressCommand{
		Kind: pluginapi.IngressKindDecision, SourcePlugin: "tg", UpdateID: "u-multi",
		ExternalUserID: "op-1", ChannelID: "chat-100", ChatType: "private",
		Action: pluginapi.IngressDecisionApprove, ReviewID: 52, Rev: 12,
	})
	if !errors.Is(err, ErrIngressDecisionForbidden) {
		t.Fatalf("multi-user decision: got %v, want ErrIngressDecisionForbidden", err)
	}
}

func testEventBusPluginManifest() pluginapi.Manifest {
	return pluginapi.Manifest{
		ManifestVersion: pluginapi.ManifestVersionV1,
		ID:              "vernier.events.test",
		Name:            "Events Test Plugin",
		Version:         "1.0.0",
		Capabilities:    []pluginapi.Capability{pluginapi.CapabilityEventsSubscribe},
	}
}

// TestEventBusHelperProcess runs an out-of-process events.subscribe pluginapi.Server
// when invoked with --vrn-eventbus-helper. During normal `go test` runs it returns immediately.
func TestEventBusHelperProcess(t *testing.T) {
	if !slices.Contains(os.Args, "--vrn-eventbus-helper") {
		if len(os.Args) == 0 || os.Args[0] == "" {
			t.Fatal("expected non-empty test binary path")
		}
		return
	}
	defer os.Exit(0)

	srv, err := pluginapi.NewServer(testEventBusPluginManifest())
	if err != nil {
		os.Exit(2)
	}
	_ = srv.Handle(pluginapi.MethodEventsDeliver, func(_ context.Context, raw json.RawMessage) (any, error) {
		params, err := pluginapi.ParseEventDeliverParams(raw)
		if err != nil {
			return nil, err
		}
		if err := pluginapi.ValidateEventEnvelope(params.Event); err != nil {
			return nil, err
		}
		return pluginapi.EventDeliverResult{Accepted: true}, nil
	})
	_ = pluginapi.ServeStdio(context.Background(), srv)
}
