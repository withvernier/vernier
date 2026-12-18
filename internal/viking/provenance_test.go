package viking_test

import (
	"errors"
	"testing"

	"vernier/internal/viking"
)

func TestCheckWriteProvenanceNoWriteUp(t *testing.T) {
	t.Run("untrusted_external without Endorsed is denied", func(t *testing.T) {
		err := viking.CheckWriteProvenance(viking.Provenance{
			Source:     "https://external.example/article",
			TrustLevel: viking.TrustUntrustedExternal,
			Endorsed:   false,
		})
		if !errors.Is(err, viking.ErrProvenanceDenied) {
			t.Fatalf("got err=%v, want ErrProvenanceDenied", err)
		}
	})

	t.Run("untrusted_external with Endorsed is allowed", func(t *testing.T) {
		err := viking.CheckWriteProvenance(viking.Provenance{
			Source:     "https://external.example/article",
			TrustLevel: viking.TrustUntrustedExternal,
			Endorsed:   true,
			EndorsedBy: "developer",
		})
		if err != nil {
			t.Fatalf("expected endorsed external write to pass, got %v", err)
		}
	})

	t.Run("trusted_local is allowed without Endorsed", func(t *testing.T) {
		err := viking.CheckWriteProvenance(viking.Provenance{
			Source:     "repo:docs/adr/ADR-0004.md",
			TrustLevel: viking.TrustTrustedLocal,
			Endorsed:   false,
		})
		if err != nil {
			t.Fatalf("expected trusted_local write to pass, got %v", err)
		}
	})

	t.Run("endorsed trust level is allowed", func(t *testing.T) {
		err := viking.CheckWriteProvenance(viking.Provenance{
			Source:     "review:123",
			TrustLevel: viking.TrustEndorsed,
			Endorsed:   true,
		})
		if err != nil {
			t.Fatalf("expected endorsed trust level to pass, got %v", err)
		}
	})

	t.Run("empty or unknown trust level fails closed", func(t *testing.T) {
		for _, tl := range []viking.TrustLevel{"", "public", "anonymous"} {
			err := viking.CheckWriteProvenance(viking.Provenance{TrustLevel: tl, Endorsed: true})
			if !errors.Is(err, viking.ErrProvenanceDenied) {
				t.Fatalf("trust level %q: got err=%v, want ErrProvenanceDenied", tl, err)
			}
		}
	})
}

func TestParseTrustLevel(t *testing.T) {
	for raw, want := range map[string]viking.TrustLevel{
		"trusted_local":      viking.TrustTrustedLocal,
		" ENDORSED ":         viking.TrustEndorsed,
		"untrusted_external": viking.TrustUntrustedExternal,
	} {
		got, err := viking.ParseTrustLevel(raw)
		if err != nil || got != want {
			t.Fatalf("ParseTrustLevel(%q) = (%q, %v), want (%q, nil)", raw, got, err, want)
		}
	}
	if _, err := viking.ParseTrustLevel("unknown"); !errors.Is(err, viking.ErrProvenanceDenied) {
		t.Fatalf("expected ErrProvenanceDenied for unknown trust level, got %v", err)
	}
}
