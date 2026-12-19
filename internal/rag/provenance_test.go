package rag_test

import (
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
