package rag_test

import (
	"encoding/json"
	"errors"
	"testing"

	"vernier/internal/rag"
)

func TestCheckWriteProvenanceNoWriteUp(t *testing.T) {
	t.Run("untrusted_external without Endorsed is denied", func(t *testing.T) {
		err := rag.CheckWriteProvenance(rag.Provenance{
			Source:     "https://external.example/article",
			TrustLevel: rag.TrustUntrustedExternal,
			Endorsed:   false,
		})
		if !errors.Is(err, rag.ErrProvenanceDenied) {
			t.Fatalf("got err=%v, want ErrProvenanceDenied", err)
		}
	})

	t.Run("untrusted_external with Endorsed is allowed", func(t *testing.T) {
		err := rag.CheckWriteProvenance(rag.Provenance{
			Source:     "https://external.example/article",
			TrustLevel: rag.TrustUntrustedExternal,
			Endorsed:   true,
			EndorsedBy: "developer",
		})
		if err != nil {
			t.Fatalf("expected endorsed external write to pass, got %v", err)
		}
	})

	t.Run("trusted_local is allowed without Endorsed", func(t *testing.T) {
		err := rag.CheckWriteProvenance(rag.Provenance{
			Source:     "repo:docs/adr/ADR-0004.md",
			TrustLevel: rag.TrustTrustedLocal,
			Endorsed:   false,
		})
		if err != nil {
			t.Fatalf("expected trusted_local write to pass, got %v", err)
		}
	})

	t.Run("endorsed trust level is allowed", func(t *testing.T) {
		err := rag.CheckWriteProvenance(rag.Provenance{
			Source:     "review:123",
			TrustLevel: rag.TrustEndorsed,
			Endorsed:   true,
		})
		if err != nil {
			t.Fatalf("expected endorsed trust level to pass, got %v", err)
		}
	})

	t.Run("empty or unknown trust level fails closed", func(t *testing.T) {
		for _, tl := range []rag.TrustLevel{"", "public", "anonymous"} {
			err := rag.CheckWriteProvenance(rag.Provenance{TrustLevel: tl, Endorsed: true})
			if !errors.Is(err, rag.ErrProvenanceDenied) {
				t.Fatalf("trust level %q: got err=%v, want ErrProvenanceDenied", tl, err)
			}
		}
	})
}

func TestProvenanceReadClearance(t *testing.T) {
	tests := []struct {
		name          string
		trust         rag.TrustLevel
		conf          rag.Confidentiality
		endorsed      bool
		wantBySubject [4]bool
	}{
		{"public trusted", rag.TrustTrustedLocal, rag.ConfidentialityPublic, false, [4]bool{true, true, true, true}},
		{"private trusted", rag.TrustTrustedLocal, rag.ConfidentialityPrivate, false, [4]bool{false, true, false, true}},
		{"public untrusted", rag.TrustUntrustedExternal, rag.ConfidentialityPublic, false, [4]bool{false, false, true, true}},
		{"private untrusted", rag.TrustUntrustedExternal, rag.ConfidentialityPrivate, false, [4]bool{false, false, false, true}},
		{"private endorsed", rag.TrustUntrustedExternal, rag.ConfidentialityPrivate, true, [4]bool{false, true, false, true}},
		{"public endorsed", rag.TrustEndorsed, rag.ConfidentialityPublic, false, [4]bool{true, true, true, true}},
		{"unknown confidentiality", rag.TrustTrustedLocal, "unknown", true, [4]bool{}},
		{"missing confidentiality", rag.TrustTrustedLocal, "", false, [4]bool{}},
		{"unknown integrity", "unknown", rag.ConfidentialityPublic, true, [4]bool{}},
		{"missing integrity", "", rag.ConfidentialityPublic, true, [4]bool{}},
	}
	choices := []rag.ReadClearance{
		{},
		{AllowPrivate: true},
		{AllowUntrusted: true},
		{AllowPrivate: true, AllowUntrusted: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := rag.Provenance{
				TrustLevel:      tt.trust,
				Confidentiality: tt.conf,
				Endorsed:        tt.endorsed,
				Origin:          rag.OriginHumanDirect,
				DeliveredBy:     "operator",
			}
			for i, clearance := range choices {
				if got := p.CanRead(clearance); got != tt.wantBySubject[i] {
					t.Errorf("CanRead(%+v) = %t, want %t", clearance, got, tt.wantBySubject[i])
				}
			}
		})
	}
}

func TestProvenanceJSONCompatibility(t *testing.T) {
	const legacy = `{"source":"repo:README.md","trust_level":"trusted_local","endorsed":false}`
	var p rag.Provenance
	if err := json.Unmarshal([]byte(legacy), &p); err != nil {
		t.Fatal(err)
	}
	if err := rag.CheckWriteProvenance(p); err != nil {
		t.Fatalf("legacy write was denied: %v", err)
	}
	if got, err := json.Marshal(p); err != nil || string(got) != legacy {
		t.Fatalf("legacy encoding = %s, %v", got, err)
	}

	const labeled = `{"source":"repo:README.md","trust_level":"trusted_local","endorsed":false,"confidentiality":"private","origin":"human_direct","delivered_by":"assistant"}`
	if err := json.Unmarshal([]byte(labeled), &p); err != nil {
		t.Fatal(err)
	}
	if p.Confidentiality != rag.ConfidentialityPrivate || p.Origin != rag.OriginHumanDirect || p.DeliveredBy != "assistant" {
		t.Fatalf("labeled provenance = %+v", p)
	}
	if got, err := json.Marshal(p); err != nil || string(got) != labeled {
		t.Fatalf("labeled encoding = %s, %v", got, err)
	}
}

func TestParseTrustLevel(t *testing.T) {
	for raw, want := range map[string]rag.TrustLevel{
		"trusted_local":      rag.TrustTrustedLocal,
		" ENDORSED ":         rag.TrustEndorsed,
		"untrusted_external": rag.TrustUntrustedExternal,
	} {
		got, err := rag.ParseTrustLevel(raw)
		if err != nil || got != want {
			t.Fatalf("ParseTrustLevel(%q) = (%q, %v), want (%q, nil)", raw, got, err, want)
		}
	}
	if _, err := rag.ParseTrustLevel("unknown"); !errors.Is(err, rag.ErrProvenanceDenied) {
		t.Fatalf("expected ErrProvenanceDenied for unknown trust level, got %v", err)
	}
}
