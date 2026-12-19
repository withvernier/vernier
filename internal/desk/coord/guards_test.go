package coord

import (
	"slices"
	"testing"
)

func TestGuardsFailClosedWithoutQueries(t *testing.T) {
	if !HasActiveTaintFailClosed(t.Context(), nil) || !HasActiveTaskTaintFailClosed(t.Context(), nil, "task") {
		t.Fatal("missing queries bypassed taint guard")
	}
	if got := ActiveTaintsFailClosed(t.Context(), nil); !slices.Equal(got, []string{"taint_check_error"}) {
		t.Fatalf("taints = %v", got)
	}
}

func TestSplitVerifiableRef(t *testing.T) {
	for _, ref := range []string{"Claim: abc", " claim =abc", "CLAIM#abc"} {
		if k, v, ok := SplitVerifiableRef(ref); !ok || k != "claim" || v != "abc" {
			t.Errorf("%q => %q, %q, %v", ref, k, v, ok)
		}
	}
	for _, ref := range []string{"abc", "#123", "claim:  "} {
		if _, _, ok := SplitVerifiableRef(ref); ok {
			t.Errorf("accepted %q", ref)
		}
	}
}
