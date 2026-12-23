package rag

import (
	"cmp"
	"math"
	"slices"
	"time"
)

// RankSubject identifies the clearance under which ranking occurs.
type RankSubject uint8

const (
	RankWorker RankSubject = iota
	RankOperator
)

// RankSlot identifies the quota a hit occupies.
type RankSlot string

const (
	SlotBindingLaw    RankSlot = "binding_law"
	SlotLivingBasis   RankSlot = "living_basis"
	SlotReferenceDocs RankSlot = "reference_docs"
	SlotExperience    RankSlot = "experience"
	SlotQuarantine    RankSlot = "quarantine"
)

// StratifiedCandidate pairs a retrieval hit with the metadata used to rank it.
// Hit.Score must be finite, nonnegative, and independent of inaccessible records.
type StratifiedCandidate struct {
	Hit
	Provenance Provenance
	Authority  AuthorityTier
	Freshness  FreshnessState
	ObservedAt time.Time
	FileChurn  float64 // Fraction of relevant files changed since ObservedAt, from 0 to 1.
}

// RankOptions sets the subject, total result limit, and time reference.
// A zero Now disables the age component of the time weight.
type RankOptions struct {
	Subject RankSubject
	Limit   int
	Now     time.Time
}

// RankExplanation records why an eligible hit ranked in its slot.
type RankExplanation struct {
	Slot       RankSlot       `json:"slot"`
	Authority  AuthorityTier  `json:"authority"`
	Freshness  FreshnessState `json:"freshness"`
	Relevance  float64        `json:"relevance"`
	TimeWeight float64        `json:"time_weight"`
}

// StratifiedHit carries the time-adjusted Score and its explanation.
type StratifiedHit struct {
	StratifiedCandidate
	Explanation RankExplanation `json:"rank_explanation"`
}

var primaryRankSlots = [...]RankSlot{SlotBindingLaw, SlotLivingBasis, SlotReferenceDocs}

// RankStratified filters candidates by clearance and freshness before scoring.
// Binding law, living basis, and reference docs share the primary capacity in
// round-robin order, redistributing unused places. Experience has a hard cap
// of 15% of the returned hits. Quarantine can fill remaining operator places.
// Results are grouped by slot in that order and ranked within each slot.
func RankStratified(candidates []StratifiedCandidate, opts RankOptions) []StratifiedHit {
	if opts.Limit <= 0 || (opts.Subject != RankWorker && opts.Subject != RankOperator) {
		return nil
	}
	operator := opts.Subject == RankOperator
	clearance := ReadClearance{AllowPrivate: operator, AllowUntrusted: operator}
	groups := make(map[RankSlot][]StratifiedHit)
	for _, c := range candidates {
		if !c.Provenance.CanRead(clearance) {
			continue
		}
		if c.Freshness != FreshnessValid && c.Freshness != FreshnessAging {
			continue
		}
		slot := authoritySlot(c.Authority)
		if slot == "" || (slot == SlotQuarantine && !operator) {
			continue
		}
		if c.Score < 0 || math.IsNaN(c.Score) || math.IsInf(c.Score, 0) {
			continue
		}

		weight := rankTimeWeight(c, opts.Now)
		explanation := RankExplanation{
			Slot:       slot,
			Authority:  c.Authority,
			Freshness:  c.Freshness,
			Relevance:  c.Score,
			TimeWeight: weight,
		}
		c.Score *= weight
		groups[slot] = append(groups[slot], StratifiedHit{StratifiedCandidate: c, Explanation: explanation})
	}
	for _, group := range groups {
		slices.SortStableFunc(group, compareStratifiedHits)
	}
	return takeRankSlots(groups, opts.Limit)
}

func authoritySlot(tier AuthorityTier) RankSlot {
	switch tier {
	case T0, T1:
		return SlotBindingLaw
	case T2:
		return SlotLivingBasis
	case T3:
		return SlotReferenceDocs
	case T4:
		return SlotQuarantine
	case T5:
		return SlotExperience
	default:
		return ""
	}
}

func rankTimeWeight(c StratifiedCandidate, now time.Time) float64 {
	const day = 24 * time.Hour
	var floor float64
	var halfLife time.Duration
	var churn float64
	switch c.Authority {
	case T1:
		floor, halfLife = 0.85, 365*day
	case T2:
		floor, halfLife = 0.65, 90*day
	case T3:
		floor, halfLife = 0.75, 180*day
	case T5:
		floor, halfLife = 0.30, 45*day
		if !math.IsNaN(c.FileChurn) {
			churn = min(1, max(0, c.FileChurn))
		}
	default:
		return 1
	}
	decay := 1.0
	if !now.IsZero() && !c.ObservedAt.IsZero() && now.After(c.ObservedAt) {
		decay = math.Exp2(-float64(now.Sub(c.ObservedAt)) / float64(halfLife))
	}
	return floor + (1-floor)*decay*(1-churn)
}

func compareStratifiedHits(a, b StratifiedHit) int {
	if order := cmp.Compare(b.Score, a.Score); order != 0 {
		return order
	}
	if order := cmp.Compare(a.Authority, b.Authority); order != 0 {
		return order
	}
	if order := cmp.Compare(a.URI, b.URI); order != 0 {
		return order
	}
	return cmp.Compare(a.Version, b.Version)
}

func takeRankSlots(groups map[RankSlot][]StratifiedHit, limit int) []StratifiedHit {
	var primaryCount int
	for _, slot := range primaryRankSlots {
		primaryCount += len(groups[slot])
	}
	experience := groups[SlotExperience]
	limit = min(limit, primaryCount+len(experience)+len(groups[SlotQuarantine]))
	// If primary capacity is undersubscribed, e/(primaryCount+e) <= 3/20
	// requires e <= 3*primaryCount/17. Quarantine never increases that allowance.
	experienceCount := min(len(experience), 3*limit/20, 3*primaryCount/17)

	var counts [len(primaryRankSlots)]int
	remaining := min(limit-experienceCount, primaryCount)
	for remaining > 0 {
		for i, slot := range primaryRankSlots {
			if counts[i] < len(groups[slot]) {
				counts[i]++
				remaining--
				if remaining == 0 {
					break
				}
			}
		}
	}

	var ranked []StratifiedHit
	for i, slot := range primaryRankSlots {
		ranked = append(ranked, groups[slot][:counts[i]]...)
	}
	ranked = append(ranked, experience[:experienceCount]...)
	quarantine := groups[SlotQuarantine]
	return append(ranked, quarantine[:min(len(quarantine), limit-len(ranked))]...)
}
