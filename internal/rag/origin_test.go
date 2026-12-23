package rag_test

import (
	"testing"

	"vernier/internal/rag"
)

func TestAuthorityCeiling(t *testing.T) {
	tests := []struct {
		name   string
		inputs []rag.AuthorityTier
		want   rag.AuthorityTier
	}{
		{"verified inputs", []rag.AuthorityTier{rag.T0, rag.T0}, rag.T0},
		{"weakest input first", []rag.AuthorityTier{rag.T3, rag.T1, rag.T0}, rag.T3},
		{"weakest input last", []rag.AuthorityTier{rag.T0, rag.T1, rag.T3}, rag.T3},
		{"experience limits authority", []rag.AuthorityTier{rag.T0, rag.T5}, rag.T5},
		{"quarantine survives experience", []rag.AuthorityTier{rag.T5, rag.T4, rag.T1}, rag.T4},
		{"unknown input", []rag.AuthorityTier{rag.T0, "T9"}, rag.T4},
		{"missing input label", []rag.AuthorityTier{rag.T0, ""}, rag.T4},
		{"no inputs", nil, rag.T4},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tier, origin := rag.AuthorityCeiling(tt.inputs...)
			if tier != tt.want || origin != rag.OriginAgentDerived {
				t.Fatalf("AuthorityCeiling(%v) = (%q, %q), want (%q, %q)", tt.inputs, tier, origin, tt.want, rag.OriginAgentDerived)
			}
		})
	}
}
