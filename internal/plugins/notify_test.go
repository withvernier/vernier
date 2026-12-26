package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"go.uber.org/goleak"

	"vernier/internal/coordinator"
	"vernier/pkg/pluginapi"
)

type fakeNotifyClock struct {
	mu  sync.Mutex
	now time.Time
}

func newFakeNotifyClock(t time.Time) *fakeNotifyClock { return &fakeNotifyClock{now: t.UTC()} }
func (c *fakeNotifyClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}
func (c *fakeNotifyClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

type recordingNotifySender struct {
	mu      sync.Mutex
	sent    []pluginapi.NotifySendParams
	failErr error
}

func (s *recordingNotifySender) SendNotification(_ context.Context, params pluginapi.NotifySendParams) (pluginapi.NotifySendResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failErr != nil {
		return pluginapi.NotifySendResult{}, s.failErr
	}
	s.sent = append(s.sent, params)
	return pluginapi.NotifySendResult{
		Delivered: true,
		MessageID: fmt.Sprintf("msg-%d", len(s.sent)),
		Provider:  "recording",
	}, nil
}

func (s *recordingNotifySender) Sent() []pluginapi.NotifySendParams {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.sent)
}

func testPublicNotifyEvent(kind pluginapi.NotifyEventKind, prio pluginapi.NotifyPriority, taskKey, dedupe string) pluginapi.NotifyEvent {
	return pluginapi.NotifyEvent{
		SchemaVersion: pluginapi.NotifySchemaVersion,
		Kind:          kind,
		Priority:      prio,
		RedactionMode: pluginapi.NotifyRedactionSummary,
		ProjectID:     "proj-1",
		TaskKey:       taskKey,
		DedupeKey:     dedupe,
		StateDigest:   "d1",
		Title:         fmt.Sprintf("Event %s for %s", kind, taskKey),
		Summary:       "Objective agent/code operational summary.",
		DeepLink:      "https://desk.example.internal/tasks/" + taskKey,
	}
}

func TestNotifyDispatcher2DIFCHardDropZeroSideEffects(t *testing.T) {
	clk := newFakeNotifyClock(time.Date(2026, 12, 26, 16, 0, 0, 0, time.UTC))
	sender := &recordingNotifySender{}
	d, err := NewNotifyDispatcher(NotifyDispatcherConfig{
		Sender: sender,
		BudgetConfig: coordinator.BudgetConfig{
			BudgetPct: 15, Window: time.Hour, DedupeCooldown: time.Minute, Now: clk.Now,
		},
		Now: clk.Now,
	})
	if err != nil {
		t.Fatalf("NewNotifyDispatcher: %v", err)
	}
	d.RecordProcessedEvents(10)

	budgetBefore := d.BudgetSnapshot()
	statsBefore := d.Stats()

	privateCases := []struct {
		name string
		env  NotifyEnvelope
	}{
		{
			name: "private bool true",
			env: NotifyEnvelope{
				Event:      testPublicNotifyEvent(pluginapi.NotifyEventDecisionBlocked, pluginapi.NotifyPriorityP0, "VRN-1", "priv:1"),
				Visibility: NotifyVisibilityPublic,
				Private:    true,
			},
		},
		{
			name: "visibility private",
			env: NotifyEnvelope{
				Event:      testPublicNotifyEvent(pluginapi.NotifyEventScheduleDeadlockSCC, pluginapi.NotifyPriorityP0, "VRN-2", "priv:2"),
				Visibility: NotifyVisibilityPrivate,
			},
		},
		{
			name: "unknown visibility fail-closed",
			env: NotifyEnvelope{
				Event:      testPublicNotifyEvent(pluginapi.NotifyEventBudgetAlert, pluginapi.NotifyPriorityP1, "VRN-3", "priv:3"),
				Visibility: NotifyVisibility("team_restricted"),
			},
		},
		{
			name: "attribute visibility private",
			env: NotifyEnvelope{
				Event: func() pluginapi.NotifyEvent {
					ev := testPublicNotifyEvent(pluginapi.NotifyEventShiftSummary, pluginapi.NotifyPriorityP2, "VRN-4", "priv:4")
					ev.Attributes = map[string]string{"visibility": "private"}
					return ev
				}(),
				Visibility: NotifyVisibilityPublic,
			},
		},
		{
			name: "unicode-obfuscated private attribute",
			env: NotifyEnvelope{
				Event: func() pluginapi.NotifyEvent {
					ev := testPublicNotifyEvent(pluginapi.NotifyEventDecisionBlocked, pluginapi.NotifyPriorityP0, "VRN-5", "priv:5")
					ev.Attributes = map[string]string{"pri\u200Bvate": "true"}
					return ev
				}(),
				Visibility: NotifyVisibilityPublic,
			},
		},
	}

	for _, tc := range privateCases {
		res, err := d.Dispatch(context.Background(), tc.env)
		if err != nil || res.Status != NotifyStatusDroppedIFC || res.SendResult != nil {
			t.Fatalf("%s: Dispatch = (%+v, %v), want dropped_ifc with nil error", tc.name, res, err)
		}
	}

	if got := len(sender.Sent()); got != 0 {
		t.Fatalf("private events triggered %d IPC calls, want 0", got)
	}
	if after := d.BudgetSnapshot(); after != budgetBefore {
		t.Fatalf("private events mutated budget snapshot: before=%+v after=%+v", budgetBefore, after)
	}
	if after := d.Stats(); after != statsBefore {
		t.Fatalf("private events mutated dispatcher stats: before=%+v after=%+v", statsBefore, after)
	}
	if pending := d.PendingDigest(); len(pending) != 0 {
		t.Fatalf("private events enqueued %d deferred digest items, want 0", len(pending))
	}
}

func TestNotifyDispatcherSecretsUnicodeSurveillanceAndRedaction(t *testing.T) {
	clk := newFakeNotifyClock(time.Date(2026, 12, 26, 16, 0, 0, 0, time.UTC))
	tok := testSyntheticGitHubPAT()
	sender := &recordingNotifySender{}
	d, err := NewNotifyDispatcher(NotifyDispatcherConfig{Sender: sender, Now: clk.Now})
	if err != nil {
		t.Fatalf("NewNotifyDispatcher: %v", err)
	}

	// Invisible Unicode is stripped cleanly before IPC.
	uniEv := testPublicNotifyEvent(pluginapi.NotifyEventDecisionBlocked, pluginapi.NotifyPriorityP1, "VRN-10", "uni:1")
	uniEv.Title = "Gate\u202E blocked\u200B"
	uniEv.Summary = "Clean\U000E0041 summary"
	res, err := d.Dispatch(context.Background(), NotifyEnvelope{Event: uniEv, Visibility: NotifyVisibilityPublic})
	if err != nil || res.Status != NotifyStatusSent || res.StrippedRunes < 3 {
		t.Fatalf("unicode strip dispatch = (%+v, %v)", res, err)
	}
	sent := sender.Sent()
	if len(sent) != 1 || sent[0].Event.Title != "Gate blocked" || sent[0].Event.Summary != "Clean summary" {
		t.Fatalf("outbound event was not stripped: %+v", sent)
	}

	// Plain secret in summary is blocked fail-closed without leaking token.
	secEv := testPublicNotifyEvent(pluginapi.NotifyEventBudgetAlert, pluginapi.NotifyPriorityP1, "VRN-11", "sec:1")
	secEv.Summary = "leak token=" + tok
	res, err = d.Dispatch(context.Background(), NotifyEnvelope{Event: secEv, Visibility: NotifyVisibilityPublic})
	if !errors.Is(err, ErrOutboundSecretBlocked) || res.Status != NotifyStatusBlockedSecret || strings.Contains(err.Error(), tok) {
		t.Fatalf("secret dispatch = (%+v, %v), want ErrOutboundSecretBlocked without raw token", res, err)
	}

	// Zero-width obfuscated secret is stripped first and still caught by CheckNoSecrets!
	obfTok := tok[:4] + "\u200B" + tok[4:]
	obfEv := testPublicNotifyEvent(pluginapi.NotifyEventBudgetAlert, pluginapi.NotifyPriorityP1, "VRN-12", "sec:2")
	obfEv.Title = "token=" + obfTok
	res, err = d.Dispatch(context.Background(), NotifyEnvelope{Event: obfEv, Visibility: NotifyVisibilityPublic})
	if !errors.Is(err, ErrOutboundSecretBlocked) || res.Status != NotifyStatusBlockedSecret {
		t.Fatalf("obfuscated secret dispatch = (%+v, %v), want ErrOutboundSecretBlocked", res, err)
	}

	// ADR-0048 surveillance attribute rejected even with Unicode obfuscation and even in metadata_only mode.
	metaDispatcher, err := NewNotifyDispatcher(NotifyDispatcherConfig{
		Sender: sender, RedactionMode: pluginapi.NotifyRedactionMetadataOnly, Now: clk.Now,
	})
	if err != nil {
		t.Fatalf("NewNotifyDispatcher metadata_only: %v", err)
	}
	survEv := testPublicNotifyEvent(pluginapi.NotifyEventShiftSummary, pluginapi.NotifyPriorityP1, "VRN-13", "surv:1")
	survEv.Attributes = map[string]string{"operator\u200B_id": "op-42"}
	res, err = metaDispatcher.Dispatch(context.Background(), NotifyEnvelope{Event: survEv, Visibility: NotifyVisibilityPublic})
	if !errors.Is(err, pluginapi.ErrSurveillanceFieldForbidden) || res.Status != NotifyStatusRejectedInvalid {
		t.Fatalf("surveillance dispatch = (%+v, %v), want ErrSurveillanceFieldForbidden", res, err)
	}

	// Monotonic narrowing: server metadata_only forces metadata_only even when caller asks for summary.
	cleanEv := testPublicNotifyEvent(pluginapi.NotifyEventScheduleDeadlockSCC, pluginapi.NotifyPriorityP1, "VRN-14", "meta:1")
	cleanEv.Attributes = map[string]string{"scc_size": "3"}
	res, err = metaDispatcher.Dispatch(context.Background(), NotifyEnvelope{Event: cleanEv, Visibility: NotifyVisibilityPublic})
	if err != nil || res.Status != NotifyStatusSent {
		t.Fatalf("metadata_only dispatch = (%+v, %v)", res, err)
	}
	allSent := sender.Sent()
	last := allSent[len(allSent)-1].Event
	if last.RedactionMode != pluginapi.NotifyRedactionMetadataOnly || last.Title != "" || last.Summary != "" || len(last.Attributes) != 0 {
		t.Fatalf("metadata_only did not strip outbound fields: %+v", last)
	}
}

func TestNotifyDispatcherBudgetP0BypassCooldownAndDeferredDigest(t *testing.T) {
	clk := newFakeNotifyClock(time.Date(2026, 12, 26, 16, 0, 0, 0, time.UTC))
	sender := &recordingNotifySender{}
	d, err := NewNotifyDispatcher(NotifyDispatcherConfig{
		Sender: sender,
		BudgetConfig: coordinator.BudgetConfig{
			BudgetPct: 15, Window: 10 * time.Minute, DedupeCooldown: 60 * time.Second, Now: clk.Now,
		},
		Now: clk.Now,
	})
	if err != nil {
		t.Fatalf("NewNotifyDispatcher: %v", err)
	}

	// 10 processed events, send 2 P1 alerts => 20% > 15% budget exceeded.
	d.RecordProcessedEvents(10)
	for _, key := range []string{"k1", "k2"} {
		ev := testPublicNotifyEvent(pluginapi.NotifyEventBudgetAlert, pluginapi.NotifyPriorityP1, "VRN-20", key)
		if res, err := d.Dispatch(context.Background(), NotifyEnvelope{Event: ev, Visibility: NotifyVisibilityPublic}); err != nil || res.Status != NotifyStatusSent {
			t.Fatalf("seed alert %s = (%+v, %v)", key, res, err)
		}
	}
	if !d.BudgetSnapshot().Exceeded {
		t.Fatalf("expected budget exceeded, snap=%+v", d.BudgetSnapshot())
	}

	// Same dedupe key within cooldown is suppressed for non-P0.
	dupEv := testPublicNotifyEvent(pluginapi.NotifyEventBudgetAlert, pluginapi.NotifyPriorityP1, "VRN-20", "k1")
	if res, err := d.Dispatch(context.Background(), NotifyEnvelope{Event: dupEv, Visibility: NotifyVisibilityPublic}); err != nil || res.Status != NotifyStatusSuppressedCooldown {
		t.Fatalf("cooldown duplicate = (%+v, %v), want suppressed_cooldown", res, err)
	}

	// Low-risk P2 event while budget exceeded is deferred into digest.
	defEv := testPublicNotifyEvent(pluginapi.NotifyEventShiftSummary, pluginapi.NotifyPriorityP2, "VRN-21", "digest:1")
	defEv.RiskLevel = pluginapi.NotifyRiskLow
	if res, err := d.Dispatch(context.Background(), NotifyEnvelope{Event: defEv, Visibility: NotifyVisibilityPublic}); err != nil || res.Status != NotifyStatusDeferredDigest {
		t.Fatalf("over-budget P2 = (%+v, %v), want deferred_digest", res, err)
	}
	if len(d.PendingDigest()) != 1 {
		t.Fatalf("PendingDigest len = %d, want 1", len(d.PendingDigest()))
	}

	// Failed P0 send preserves deferred items (no silent loss).
	sender.failErr = errors.New("webhook 503")
	p0Ev := testPublicNotifyEvent(pluginapi.NotifyEventDecisionBlocked, pluginapi.NotifyPriorityP0, "VRN-20", "k1")
	if res, err := d.Dispatch(context.Background(), NotifyEnvelope{Event: p0Ev, Visibility: NotifyVisibilityPublic}); err == nil || res.Status != NotifyStatusFailed {
		t.Fatalf("failing P0 = (%+v, %v), want failed", res, err)
	}
	if len(d.PendingDigest()) != 1 {
		t.Fatalf("failed P0 lost deferred items: %+v", d.PendingDigest())
	}

	// Recovered P0 bypasses cooldown and budget, attaches and drains deferred digest.
	sender.failErr = nil
	res, err := d.Dispatch(context.Background(), NotifyEnvelope{Event: p0Ev, Visibility: NotifyVisibilityPublic})
	if err != nil || res.Status != NotifyStatusSent || res.BudgetDecision.Reason != "p0_bypass" || res.DigestAttached != 1 {
		t.Fatalf("P0 bypass = (%+v, %v), want sent + p0_bypass + digest_attached=1", res, err)
	}
	if len(d.PendingDigest()) != 0 || d.BudgetSnapshot().DeferredCount != 0 {
		t.Fatalf("deferred digest not drained: pending=%d budget=%+v", len(d.PendingDigest()), d.BudgetSnapshot())
	}
	lastSent := sender.Sent()[len(sender.Sent())-1].Event
	if len(lastSent.DigestItems) != 1 || lastSent.DigestItems[0].DedupeKey != "digest:1" {
		t.Fatalf("attached digest items mismatch: %+v", lastSent.DigestItems)
	}

	// Defer another P2 and flush explicitly via FlushDigest.
	defEv2 := testPublicNotifyEvent(pluginapi.NotifyEventBudgetAlert, pluginapi.NotifyPriorityP3, "VRN-22", "digest:2")
	if res, err := d.Dispatch(context.Background(), NotifyEnvelope{Event: defEv2, Visibility: NotifyVisibilityPublic}); err != nil || res.Status != NotifyStatusDeferredDigest {
		t.Fatalf("second defer = (%+v, %v)", res, err)
	}
	flushRes, flushed, err := d.FlushDigest(context.Background(), "proj-1", "ops")
	if err != nil || !flushed || flushRes.Status != NotifyStatusSent || flushRes.DigestAttached != 1 {
		t.Fatalf("FlushDigest = (%+v, %v, %v)", flushRes, flushed, err)
	}
	if _, flushedAgain, err := d.FlushDigest(context.Background(), "proj-1", "ops"); err != nil || flushedAgain {
		t.Fatalf("second FlushDigest = (%v, %v), want flushed=false", flushedAgain, err)
	}
}

func TestNotifyDispatcherEndToEndRegistryRPCAndConcurrentRace(t *testing.T) {
	defer goleak.VerifyNone(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	root := t.TempDir()
	pluginDir := filepath.Join(root, "plugins", "notify")
	if err := os.MkdirAll(pluginDir, 0o700); err != nil {
		t.Fatalf("mkdir pluginDir: %v", err)
	}
	manifest := testNotifyPluginManifest()
	mRaw, _ := json.Marshal(manifest)
	if err := os.WriteFile(filepath.Join(pluginDir, "manifest.json"), mRaw, 0o644); err != nil {
		t.Fatalf("write manifest: %v", err)
	}
	binPath := filepath.Join(pluginDir, "vrn-plugin-notify")
	copyTestBinary(t, os.Args[0], binPath)

	reg, err := NewRegistry(RegistryOptions{
		Discover: DiscoverOptions{PluginsDir: filepath.Join(root, "plugins"), DisableSystemDir: true, DisableUserDir: true},
		PinStore: NewPinStore(filepath.Join(root, "pins.json")), ProjectID: "proj-notify",
		DefaultPoolMode: PoolModePooled, IdleTTL: 5 * time.Second, ShutdownGrace: 300 * time.Millisecond,
		ExtraArgsForPlugin: func(DiscoveredPlugin) []string {
			return []string{"-test.run=^TestNotifyHelperProcess$", "--", "--vrn-notify-helper"}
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

	d, err := NewNotifyDispatcher(NotifyDispatcherConfig{
		Sender:        reg,
		RedactionMode: pluginapi.NotifyRedactionSummary,
		BudgetConfig:  coordinator.BudgetConfig{BudgetPct: 50, Window: time.Hour, DedupeCooldown: time.Second},
	})
	if err != nil {
		t.Fatalf("NewNotifyDispatcher: %v", err)
	}
	d.RecordProcessedEvents(100)

	// Send all 4 notify.v1 event kinds concurrently alongside private hard-drops to verify -race safety.
	kinds := []pluginapi.NotifyEventKind{
		pluginapi.NotifyEventDecisionBlocked,
		pluginapi.NotifyEventScheduleDeadlockSCC,
		pluginapi.NotifyEventBudgetAlert,
		pluginapi.NotifyEventShiftSummary,
	}
	var wg sync.WaitGroup
	var sentCount atomic.Int32
	for i, kind := range kinds {
		wg.Add(2)
		go func(idx int, k pluginapi.NotifyEventKind) {
			defer wg.Done()
			ev := testPublicNotifyEvent(k, pluginapi.NotifyPriorityP1, fmt.Sprintf("VRN-%d", 100+idx), fmt.Sprintf("e2e:%d", idx))
			res, err := d.Dispatch(ctx, NotifyEnvelope{Event: ev, Visibility: NotifyVisibilityPublic, Channel: "ops"})
			if err != nil || res.Status != NotifyStatusSent || res.SendResult == nil || !res.SendResult.Delivered {
				t.Errorf("kind %s dispatch = (%+v, %v)", k, res, err)
				return
			}
			// Verify egress sanitization stripped invisible BiDi rune from helper response.
			if strings.Contains(res.SendResult.MessageID, "\u202E") || strings.Contains(res.SendResult.Provider, "\u200B") {
				t.Errorf("egress response not sanitized: %+v", res.SendResult)
			}
			sentCount.Add(1)
		}(i, kind)
		go func(idx int, k pluginapi.NotifyEventKind) {
			defer wg.Done()
			ev := testPublicNotifyEvent(k, pluginapi.NotifyPriorityP0, fmt.Sprintf("VRN-PRIV-%d", idx), fmt.Sprintf("priv:%d", idx))
			res, err := d.Dispatch(ctx, NotifyEnvelope{Event: ev, Visibility: NotifyVisibilityPrivate})
			if err != nil || res.Status != NotifyStatusDroppedIFC {
				t.Errorf("private dispatch = (%+v, %v), want dropped_ifc", res, err)
			}
		}(i, kind)
	}
	wg.Wait()

	if sentCount.Load() != 4 || d.Stats().Sent != 4 {
		t.Fatalf("sentCount=%d stats=%+v, want 4", sentCount.Load(), d.Stats())
	}
}

func testNotifyPluginManifest() pluginapi.Manifest {
	return pluginapi.Manifest{
		ManifestVersion: pluginapi.ManifestVersionV1,
		ID:              "vernier.notify.test",
		Name:            "Notify Test Plugin",
		Version:         "1.0.0",
		Capabilities:    []pluginapi.Capability{pluginapi.CapabilityNotifySend},
	}
}

// TestNotifyHelperProcess runs an out-of-process notify.v1 pluginapi.Server when invoked
// with --vrn-notify-helper. During normal `go test` runs it returns immediately.
func TestNotifyHelperProcess(t *testing.T) {
	if !slices.Contains(os.Args, "--vrn-notify-helper") {
		if len(os.Args) == 0 || os.Args[0] == "" {
			t.Fatal("expected non-empty test binary path")
		}
		return
	}
	defer os.Exit(0)

	srv, err := pluginapi.NewServer(testNotifyPluginManifest())
	if err != nil {
		os.Exit(2)
	}
	_ = srv.Handle(pluginapi.MethodNotifySend, func(_ context.Context, raw json.RawMessage) (any, error) {
		params, err := pluginapi.ParseNotifySendParams(raw)
		if err != nil {
			return nil, err
		}
		return pluginapi.NotifySendResult{
			Delivered: true,
			MessageID: "delivered-" + params.Event.TaskKey + "\u202E",
			Provider:  "mock\u200B-webhook",
		}, nil
	})
	_ = pluginapi.ServeStdio(context.Background(), srv)
}
