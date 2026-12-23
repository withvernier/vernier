package rag_test

import (
	"fmt"
	"math"
	"reflect"
	"testing"
	"time"

	"vernier/internal/rag"
)

func rankCandidate(uri string, authority rag.AuthorityTier, score float64) rag.StratifiedCandidate {
	return rag.StratifiedCandidate{
		Hit: rag.Hit{URI: uri, Score: score},
		Provenance: rag.Provenance{
			TrustLevel:      rag.TrustTrustedLocal,
			Confidentiality: rag.ConfidentialityPublic,
		},
		Authority: authority,
		Freshness: rag.FreshnessValid,
	}
}

func TestRankStratifiedWorkerIsolation(t *testing.T) {
	public := []rag.StratifiedCandidate{
		rankCandidate("law", rag.T1, 0.8),
		rankCandidate("basis", rag.T2, 0.7),
	}
	private := rankCandidate("private", rag.T0, 100)
	private.Provenance.Confidentiality = rag.ConfidentialityPrivate
	quarantine := rankCandidate("quarantine", rag.T4, 99)
	untrusted := rankCandidate("untrusted", rag.T1, 98)
	untrusted.Provenance.TrustLevel = rag.TrustUntrustedExternal
	unknown := rankCandidate("unlabeled", rag.T0, 97)
	unknown.Provenance.Confidentiality = ""
	hidden := []rag.StratifiedCandidate{private, quarantine, untrusted, unknown}

	for _, limit := range []int{1, 2, 10} {
		opts := rag.RankOptions{Limit: limit}
		want := rag.RankStratified(public, opts)
		if len(want) != min(limit, len(public)) {
			t.Fatalf("public hit count = %d at limit %d", len(want), limit)
		}
		if got := rag.RankStratified(append(hidden, public...), opts); !reflect.DeepEqual(got, want) {
			t.Fatalf("worker results changed at limit %d: got %+v, want %+v", limit, got, want)
		}
		if got := rag.RankStratified(hidden, opts); got != nil {
			t.Fatalf("hidden-only results = %+v, want nil", got)
		}
	}

	operator := rag.RankStratified(append(hidden, public...), rag.RankOptions{Subject: rag.RankOperator, Limit: 10})
	if len(operator) != 5 || operator[0].URI != "private" || operator[1].URI != "untrusted" ||
		operator[4].URI != "quarantine" || operator[4].Explanation.Slot != rag.SlotQuarantine {
		t.Fatalf("operator results = %+v", operator)
	}
}

func TestRankStratifiedFiltersBeforeAllocatingSlots(t *testing.T) {
	candidates := []rag.StratifiedCandidate{
		rankCandidate("law", rag.T1, 1),
		rankCandidate("basis", rag.T2, 1),
	}
	candidates[1].Freshness = rag.FreshnessAging
	for _, state := range []rag.FreshnessState{
		rag.FreshnessStaleInput, rag.FreshnessVersionMismatch, rag.FreshnessSuperseded,
		rag.FreshnessInvalidated, "", "unknown",
	} {
		candidate := rankCandidate(string(state), rag.T1, 100)
		candidate.Freshness = state
		candidates = append(candidates, candidate)
	}
	for _, score := range []float64{math.NaN(), math.Inf(1), math.Inf(-1), -1} {
		candidates = append(candidates, rankCandidate("invalid score", rag.T1, score))
	}
	candidates = append(candidates, rankCandidate("unknown tier", "T9", 100))

	for _, subject := range []rag.RankSubject{rag.RankWorker, rag.RankOperator} {
		got := rag.RankStratified(candidates, rag.RankOptions{Subject: subject, Limit: len(candidates)})
		if len(got) != 2 || got[0].URI != "law" || got[1].URI != "basis" {
			t.Fatalf("subject %d got %+v, want law and basis", subject, got)
		}
		if got[1].Explanation.Freshness != rag.FreshnessAging {
			t.Fatalf("basis explanation = %+v", got[1].Explanation)
		}
	}
	for _, opts := range []rag.RankOptions{{}, {Limit: -1}, {Limit: 2, Subject: rag.RankSubject(99)}} {
		if got := rag.RankStratified(candidates, opts); got != nil {
			t.Fatalf("RankStratified with %+v = %+v, want nil", opts, got)
		}
	}
}

func TestRankStratifiedSlotQuotas(t *testing.T) {
	var candidates []rag.StratifiedCandidate
	for i := range 20 {
		candidates = append(candidates,
			rankCandidate(fmt.Sprintf("law-%02d", i), rag.T0, 1),
			rankCandidate(fmt.Sprintf("basis-%02d", i), rag.T2, 2),
			rankCandidate(fmt.Sprintf("ref-%02d", i), rag.T3, 3),
			rankCandidate(fmt.Sprintf("experience-%02d", i), rag.T5, 100),
		)
	}
	got := rag.RankStratified(candidates, rag.RankOptions{Limit: 20})
	assertSlotCounts(t, got, map[rag.RankSlot]int{
		rag.SlotBindingLaw: 6, rag.SlotLivingBasis: 6, rag.SlotReferenceDocs: 5, rag.SlotExperience: 3,
	})
	if got[0].URI != "law-00" || got[6].URI != "basis-00" || got[12].URI != "ref-00" || got[17].URI != "experience-00" {
		t.Fatalf("unexpected slot ordering or tie-breaks: %+v", got)
	}

	var sparse []rag.StratifiedCandidate
	for i := range 6 {
		sparse = append(sparse, rankCandidate(fmt.Sprintf("law-%02d", i), rag.T1, 1))
	}
	for i := range 20 {
		sparse = append(sparse, rankCandidate(fmt.Sprintf("experience-%02d", i), rag.T5, 100))
	}
	got = rag.RankStratified(sparse, rag.RankOptions{Limit: 20})
	assertSlotCounts(t, got, map[rag.RankSlot]int{rag.SlotBindingLaw: 6, rag.SlotExperience: 1})
	got = rag.RankStratified(sparse, rag.RankOptions{Limit: 6})
	assertSlotCounts(t, got, map[rag.RankSlot]int{rag.SlotBindingLaw: 6})
}

func assertSlotCounts(t *testing.T, hits []rag.StratifiedHit, want map[rag.RankSlot]int) {
	t.Helper()
	got := make(map[rag.RankSlot]int)
	for _, hit := range hits {
		got[hit.Explanation.Slot]++
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("slot counts = %v, want %v", got, want)
	}
}

func TestRankStratifiedTimeWeights(t *testing.T) {
	now := time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC)
	old := now.AddDate(-100, 0, 0)
	tests := []struct {
		name        string
		tier        rag.AuthorityTier
		observed    time.Time
		churn       float64
		lowerWeight float64
		upperWeight float64
	}{
		{"verified is time independent", rag.T0, old, 1, 1, 1},
		{"old law remains binding", rag.T1, old, 1, 0.85, 0.85001},
		{"old living basis decays", rag.T2, old, 0, 0.65, 0.65001},
		{"old reference decays", rag.T3, old, 0, 0.75, 0.75001},
		{"quarantine is time independent", rag.T4, old, 0, 1, 1},
		{"old experience decays", rag.T5, old, 0, 0.30, 0.30001},
		{"recent experience keeps full weight", rag.T5, now, 0, 1, 1},
		{"fractional churn reduces weight", rag.T5, now, 0.5, 0.65 - 1e-12, 0.65 + 1e-12},
		{"full churn reaches floor", rag.T5, now, 2, 0.30, 0.30},
		{"future observations have zero age", rag.T1, now.Add(time.Hour), 0, 1, 1},
		{"missing observations have zero age", rag.T1, time.Time{}, 0, 1, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			candidate := rankCandidate(tt.name, tt.tier, 2)
			candidate.ObservedAt, candidate.FileChurn = tt.observed, tt.churn
			candidates := []rag.StratifiedCandidate{candidate}
			for i := range 6 {
				candidates = append(candidates, rankCandidate(fmt.Sprintf("basis-%d", i), rag.T2, 1))
			}
			got := rag.RankStratified(candidates, rag.RankOptions{Subject: rag.RankOperator, Limit: 10, Now: now})
			for _, hit := range got {
				if hit.URI != candidate.URI {
					continue
				}
				ex := hit.Explanation
				if ex.Authority != tt.tier || ex.Relevance != 2 || ex.Freshness != rag.FreshnessValid ||
					!(ex.TimeWeight >= tt.lowerWeight && ex.TimeWeight <= tt.upperWeight) || hit.Score != 2*ex.TimeWeight {
					t.Fatalf("unexpected explanation or score: %+v", hit)
				}
				return
			}
			t.Fatalf("%q missing from results", candidate.URI)
		})
	}
}

func TestRankStratifiedTimeWeightChangesOrderWithinSlot(t *testing.T) {
	now := time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC)
	older := rankCandidate("older", rag.T1, 1.05)
	older.ObservedAt = now.AddDate(-10, 0, 0)
	recent := rankCandidate("recent", rag.T1, 1)
	recent.ObservedAt = now
	candidates := []rag.StratifiedCandidate{older, recent}

	got := rag.RankStratified(candidates, rag.RankOptions{Limit: 2, Now: now})
	if len(got) != 2 || got[0].URI != "recent" || got[1].URI != "older" || candidates[0] != older {
		t.Fatalf("unexpected ranking or mutated input: %+v, input %+v", got, candidates)
	}
	got = rag.RankStratified(candidates, rag.RankOptions{Limit: 1})
	if len(got) != 1 || got[0].URI != "older" {
		t.Fatalf("ranking without time reference = %+v, want older first", got)
	}
}
