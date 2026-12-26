package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humago"

	"vernier/internal/desk/dbgen"
	"vernier/internal/security"
)

func TestReadHookBindingsPropagatesHoldActiveAndFailClosedLease(t *testing.T) {
	root := t.TempDir()
	num := int32(1223)
	now := time.Unix(1_766_600_000, 0).UTC()
	secret := []byte("hold-binding-secret")

	db := &stubHookBindingDB{
		rev: 300,
		rows: []dbgen.HookListActiveBindingsRow{{
			ID:             2262,
			TaskID:         "task-1223",
			Number:         &num,
			Part:           "R2",
			PlanRev:        7,
			Root:           root,
			Branch:         "coord/vrn-1223-r2",
			BaseSha:        "1b5338de5980cfb197a4405fab6214efc21949a4",
			Holder:         "worker-r2",
			SessionMode:    "standard",
			Verdict:        "approve",
			PartState:      "missing",
			CriticalStatus: "approved",
			HoldActive:     false,
			AllowedPaths:   json.RawMessage(`["internal/desk/transaction/hold.go"]`),
		}},
	}

	openResp, err := ReadHookBindings(context.Background(), dbgen.New(db), "demo", root, HookBindingFilter{RunID: 2262})
	if err != nil {
		t.Fatalf("ReadHookBindings(open): %v", err)
	}
	if openResp.Binding == nil || openResp.Binding.HoldActive {
		t.Fatalf("expected HoldActive=false, got %+v", openResp.Binding)
	}
	AttachPolicyLease(&openResp, HookLeaseConfig{Secret: secret, KeyID: "k1", Now: func() time.Time { return now }})
	if err := security.VerifyPolicyLease(*openResp.PolicyLease, openResp.PolicyLeaseSig, secret, now.Add(time.Second)); err != nil {
		t.Fatalf("open PolicyLease verify failed: %v", err)
	}

	// Flip hold_active=true in DB row -> ReadHookBindings propagates HoldActive, flips fingerprint, fails closed.
	db.rev = 301
	db.rows[0].HoldActive = true
	heldResp, err := ReadHookBindings(context.Background(), dbgen.New(db), "demo", root, HookBindingFilter{RunID: 2262})
	if err != nil {
		t.Fatalf("ReadHookBindings(held): %v", err)
	}
	if heldResp.Binding == nil || !heldResp.Binding.HoldActive {
		t.Fatalf("expected HoldActive=true, got %+v", heldResp.Binding)
	}
	if heldResp.LeaseFingerprint == openResp.LeaseFingerprint {
		t.Fatalf("hold_active=true must change LeaseFingerprint: %q", heldResp.LeaseFingerprint)
	}
	AttachPolicyLease(&heldResp, HookLeaseConfig{Secret: secret, KeyID: "k1", Now: func() time.Time { return now }})
	if err := security.VerifyPolicyLease(*heldResp.PolicyLease, heldResp.PolicyLeaseSig, secret, now); !errors.Is(err, security.ErrPolicyLeaseHeld) {
		t.Fatalf("VerifyPolicyLease(held) err = %v, want ErrPolicyLeaseHeld", err)
	}
}

func TestHookBindingAPIEmitsSSEOnHoldEnterAndRelease(t *testing.T) {
	root := t.TempDir()
	num := int32(1223)
	now := time.Unix(1_766_600_000, 0).UTC()
	db := &stubHookBindingDB{
		rev: 400,
		rows: []dbgen.HookListActiveBindingsRow{{
			ID:             2262,
			TaskID:         "task-1223",
			Number:         &num,
			Part:           "R2",
			PlanRev:        7,
			Root:           root,
			Branch:         "coord/vrn-1223-r2",
			BaseSha:        "1b5338de5980cfb197a4405fab6214efc21949a4",
			Holder:         "worker-r2",
			SessionMode:    "standard",
			Verdict:        "approve",
			PartState:      "missing",
			CriticalStatus: "approved",
			HoldActive:     false,
			AllowedPaths:   json.RawMessage(`["internal/desk/transaction/hold.go"]`),
		}},
	}
	pub := &captureEventPublisher{}
	mux := http.NewServeMux()
	api := humago.New(mux, huma.DefaultConfig("test", "1.0.0"))
	RegisterHookAPI(api, dbgen.New(db), "demo", func() string { return root }, HookAPIOptions{
		Lease:  HookLeaseConfig{Secret: []byte("hold-api-secret"), KeyID: "k1", Now: func() time.Time { return now }},
		Events: pub,
	})

	get := func(fp string) (string, HookBindingResponse) {
		t.Helper()
		url := "/api/hook/binding?run=2262"
		if fp != "" {
			url += "&lease_fingerprint=" + fp
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, url, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s = %d: %s", url, rec.Code, rec.Body.String())
		}
		var out HookBindingResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return rec.Header().Get(HeaderPolicyLeaseFingerprint), out
	}

	fpOpen, outOpen := get("")
	if outOpen.Binding == nil || outOpen.Binding.HoldActive || fpOpen == "" {
		t.Fatalf("unexpected open binding: fp=%q out=%+v", fpOpen, outOpen)
	}

	// Transition to hold_active=true emits hold_active invalidation event.
	db.rev = 401
	db.rows[0].HoldActive = true
	fpHeld, outHeld := get(fpOpen)
	if !outHeld.Binding.HoldActive || fpHeld == fpOpen || outHeld.LeaseUnchanged {
		t.Fatalf("expected hold_active transition: fpHeld=%q out=%+v", fpHeld, outHeld)
	}
	if len(pub.events) != 1 || pub.events[0].Kind != EventKindPolicyLeaseInvalidated || pub.events[0].Reason != LeaseInvalidationReasonHoldActive {
		t.Fatalf("expected hold_active SSE event, got %+v", pub.events)
	}

	// Transition back to hold_active=false emits hold_released invalidation event.
	db.rev = 402
	db.rows[0].HoldActive = false
	fpReleased, outReleased := get(fpHeld)
	if outReleased.Binding.HoldActive || fpReleased != fpOpen || outReleased.LeaseUnchanged {
		t.Fatalf("expected hold_released transition: fpReleased=%q out=%+v", fpReleased, outReleased)
	}
	if len(pub.events) != 2 || pub.events[1].Reason != LeaseInvalidationReasonHoldReleased || pub.events[1].LeaseFingerprint != fpReleased {
		t.Fatalf("expected hold_released SSE event, got %+v", pub.events)
	}
}
