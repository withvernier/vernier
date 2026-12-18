package security

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestClassifyActionFailClosed(t *testing.T) {
	readOnly := []string{"next", "show", "context", "search", "spec", "SPEC LIST", "adr show", "arch trace", "brief", "inbox"}
	for _, act := range readOnly {
		if got := ClassifyAction(act); got != ToolClassReadOnly {
			t.Errorf("ClassifyAction(%q) = %q, want %q", act, got, ToolClassReadOnly)
		}
	}

	sideEffects := []string{"", "   ", "check-write", "submit", "publish", "write", "merge", "unknown_tool_xyz", "shell", "rm -rf"}
	for _, act := range sideEffects {
		if got := ClassifyAction(act); got != ToolClassSideEffect {
			t.Errorf("ClassifyAction(%q) = %q, want %q", act, got, ToolClassSideEffect)
		}
	}
}

func TestTrustLevelParsingAndTaints(t *testing.T) {
	if lv, ok := ParseTrustLevel("trusted_local"); !ok || lv != TrustTrustedLocal || lv.Taints() {
		t.Fatalf("trusted_local: got (%q, %v), taints=%v", lv, ok, lv.Taints())
	}
	if lv, ok := ParseTrustLevel("untrusted_external"); !ok || lv != TrustUntrustedExternal || !lv.Taints() {
		t.Fatalf("untrusted_external: got (%q, %v), taints=%v", lv, ok, lv.Taints())
	}
	if lv, ok := ParseTrustLevel("something_else"); ok || !lv.Taints() {
		t.Fatalf("unknown trust level must fail-closed: got (%q, %v), taints=%v", lv, ok, lv.Taints())
	}
	if !TrustLevel("bogus").Taints() || !TrustLevel("").Taints() {
		t.Fatal("non-trusted levels must fail-closed and taint")
	}
}

func TestEvaluateLifecycleAndReTaint(t *testing.T) {
	t0 := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	var st TaintState

	// 1. Clean session permits both read-only and side-effect.
	if dec := Evaluate(st, ActionNext); !dec.Allowed || dec.Class != ToolClassReadOnly || dec.RequiresEndorse {
		t.Fatalf("clean read-only: %+v", dec)
	}
	if dec := Evaluate(st, ActionCheckWrite); !dec.Allowed || dec.Class != ToolClassSideEffect || dec.RequiresEndorse {
		t.Fatalf("clean side-effect: %+v", dec)
	}

	// 2. Trusted local read does not taint.
	st = st.MarkTainted("local/spec.md", TrustTrustedLocal, t0)
	if st.Tainted || st.IsActiveTaint() {
		t.Fatalf("trusted_local must not taint: %+v", st)
	}

	// 3. Untrusted external read taints session.
	st = st.MarkTainted("mail:external-123.eml", TrustUntrustedExternal, t0.Add(time.Minute))
	if !st.Tainted || !st.IsActiveTaint() || st.Source != "mail:external-123.eml" {
		t.Fatalf("expected active taint: %+v", st)
	}

	// Read-only continues to work while tainted.
	for _, act := range []string{ActionNext, ActionShow, ActionContext, ActionSearch, ActionSpec} {
		dec := Evaluate(st, act)
		if !dec.Allowed || dec.Class != ToolClassReadOnly {
			t.Fatalf("tainted read-only %q blocked: %+v", act, dec)
		}
	}

	// Side-effect and unknown tools are blocked fail-closed with Endorsed requirement.
	for _, act := range []string{ActionCheckWrite, ActionSubmit, ActionPublish, "unknown-tool", ""} {
		dec := Evaluate(st, act)
		if dec.Allowed || !dec.RequiresEndorse || !strings.Contains(dec.Reason, "Endorsed") {
			t.Fatalf("tainted side-effect %q should be blocked: %+v", act, dec)
		}
	}

	// 4. Endorse without actor fails.
	if _, err := st.Endorse("   ", t0.Add(2*time.Minute)); !errors.Is(err, ErrMissingEndorser) {
		t.Fatalf("empty actor endorse error = %v, want %v", err, ErrMissingEndorser)
	}

	// 5. Explicit human Endorsed lifts block.
	endorsed, err := st.Endorse("reviewer", t0.Add(2*time.Minute))
	if err != nil {
		t.Fatalf("Endorse failed: %v", err)
	}
	if endorsed.IsActiveTaint() {
		t.Fatalf("expected endorsed state to lift taint: %+v", endorsed)
	}
	if dec := Evaluate(endorsed, ActionCheckWrite); !dec.Allowed || dec.RequiresEndorse {
		t.Fatalf("endorsed check-write should be allowed: %+v", dec)
	}

	// 6. Re-tainting after Endorsed resets prior endorsement and blocks again.
	reTainted := endorsed.MarkTainted("search:external-snippet", TrustUntrustedExternal, t0.Add(3*time.Minute))
	if !reTainted.IsActiveTaint() || reTainted.EndorsedAt != nil || reTainted.EndorsedBy != "" {
		t.Fatalf("re-taint must clear previous endorsement: %+v", reTainted)
	}
	if dec := Evaluate(reTainted, ActionCheckWrite); dec.Allowed || !dec.RequiresEndorse {
		t.Fatalf("re-tainted check-write must be blocked: %+v", dec)
	}
}

func TestEvaluateCorruptedAndStaleEndorsementFailClosed(t *testing.T) {
	t0 := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)

	// Corrupted state blocks side-effect fail-closed while allowing read-only.
	corrupted := TaintState{Corrupted: true}
	if dec := Evaluate(corrupted, ActionNext); !dec.Allowed {
		t.Fatalf("read-only should pass on corrupted state: %+v", dec)
	}
	if dec := Evaluate(corrupted, ActionCheckWrite); dec.Allowed || !dec.RequiresEndorse || !strings.Contains(dec.Reason, "Endorsed") {
		t.Fatalf("corrupted state must block side-effect fail-closed: %+v", dec)
	}

	// Endorsement timestamp older than taint timestamp must fail-closed.
	older := t0
	newer := t0.Add(time.Minute)
	staleEndorse := TaintState{
		Tainted:    true,
		Source:     "eml:late",
		TaintedAt:  &newer,
		EndorsedAt: &older,
		EndorsedBy: "local",
	}
	if !staleEndorse.IsActiveTaint() {
		t.Fatal("endorsement older than taint_at must not lift taint")
	}
	if dec := Evaluate(staleEndorse, ActionSubmit); dec.Allowed {
		t.Fatalf("stale endorsement must block submit: %+v", dec)
	}

	// Endorsement missing actor name must fail-closed.
	noActor := TaintState{
		Tainted:    true,
		Source:     "eml:anon",
		TaintedAt:  &older,
		EndorsedAt: &newer,
		EndorsedBy: "  ",
	}
	if !noActor.IsActiveTaint() {
		t.Fatal("endorsement without actor must fail-closed")
	}
}
