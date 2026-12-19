package knowledge

import (
	"context"
	"encoding/json"
	"strings"
	"time"
)

const (
	ClaimStateUnverified   = "unverified"
	ClaimStateVerified     = "verified"
	ClaimStateStaleInput   = "stale_input"
	ClaimStateContradicted = "contradicted"
)

type ClaimEvidenceRecord struct {
	ID              string          `json:"id"`
	ClaimID         string          `json:"claim_id"`
	Kind            string          `json:"kind"`
	Relation        string          `json:"relation"`
	SourceRef       json.RawMessage `json:"source_ref"`
	ActorID         string          `json:"actor_id,omitempty"`
	Integrity       string          `json:"integrity"`
	Confidentiality string          `json:"confidentiality"`
	InputDigest     string          `json:"input_digest,omitempty"`
	ValidFrom       *time.Time      `json:"valid_from,omitempty"`
	ValidUntil      *time.Time      `json:"valid_until,omitempty"`
	RecordedAt      time.Time       `json:"recorded_at"`
	SupersedesID    string          `json:"supersedes_id,omitempty"`
	Stale           bool            `json:"stale,omitempty"`
	Superseded      bool            `json:"superseded,omitempty"`
}

func EvidenceActiveAt(ev ClaimEvidenceRecord, validAt *time.Time) bool {
	if validAt == nil {
		return true
	}
	t := *validAt
	if ev.ValidFrom != nil && t.Before(*ev.ValidFrom) {
		return false
	}
	if ev.ValidUntil != nil && !t.Before(*ev.ValidUntil) {
		return false
	}
	return true
}

func IntervalsOverlap(aFrom, aUntil, bFrom, bUntil *time.Time) bool {
	if aUntil != nil && bFrom != nil && !aUntil.After(*bFrom) {
		return false
	}
	if bUntil != nil && aFrom != nil && !bUntil.After(*aFrom) {
		return false
	}
	return true
}

func IsDraftEvidence(ev ClaimEvidenceRecord) bool {
	if ev.Kind != "decision" || len(ev.SourceRef) == 0 {
		return false
	}
	var ref struct {
		DraftTarget  string `json:"draft_target"`
		EvidenceRole string `json:"evidence_role"`
	}
	if err := json.Unmarshal(ev.SourceRef, &ref); err != nil {
		return false
	}
	return strings.TrimSpace(ref.DraftTarget) != "" || strings.TrimSpace(ref.EvidenceRole) == "draft_link"
}

func EvaluateClaimState(ctx context.Context, all []ClaimEvidenceRecord, recordedAt, validAt *time.Time, currentDigest func(context.Context, json.RawMessage) (string, bool, bool)) (string, []ClaimEvidenceRecord) {
	visible := make([]ClaimEvidenceRecord, 0, len(all))
	for _, ev := range all {
		if recordedAt != nil && ev.RecordedAt.After(*recordedAt) {
			continue
		}
		visible = append(visible, ev)
	}

	// Mark superseded evidence within the visible timeline.
	superseded := make(map[string]bool)
	for _, ev := range visible {
		if ev.Relation == "supersedes" && ev.SupersedesID != "" && EvidenceActiveAt(ev, validAt) {
			superseded[ev.SupersedesID] = true
		}
	}

	var activeSupports []ClaimEvidenceRecord
	var activeContradicts []ClaimEvidenceRecord
	hasFreshSupport := false
	hasStaleObservation := false

	for i := range visible {
		if superseded[visible[i].ID] {
			visible[i].Superseded = true
			continue
		}
		if visible[i].Relation == "supersedes" {
			continue
		}
		if !EvidenceActiveAt(visible[i], validAt) {
			continue
		}
		if IsDraftEvidence(visible[i]) {
			continue
		}

		// Check observation staleness against canonical input_digest.
		if visible[i].Kind == "observation" && visible[i].InputDigest != "" {
			if curDigest, deleted, ok := currentDigest(ctx, visible[i].SourceRef); ok && (deleted || (curDigest != "" && curDigest != visible[i].InputDigest)) {
				visible[i].Stale = true
			}
		}

		switch visible[i].Relation {
		case "supports":
			if visible[i].Integrity != "trusted" {
				continue
			}
			activeSupports = append(activeSupports, visible[i])
			if visible[i].Stale {
				hasStaleObservation = true
			} else {
				hasFreshSupport = true
			}
		case "contradicts":
			activeContradicts = append(activeContradicts, visible[i])
			if visible[i].Stale {
				hasStaleObservation = true
			}
		}
	}

	if len(activeSupports) == 0 && len(activeContradicts) == 0 {
		return ClaimStateUnverified, visible
	}

	// Check for fresh contradictions (and overlapping validity windows when validAt is nil).
	for _, c := range activeContradicts {
		if c.Stale {
			continue
		}
		if len(activeSupports) == 0 {
			return ClaimStateContradicted, visible
		}
		for _, s := range activeSupports {
			if s.Stale {
				continue
			}
			if validAt != nil || IntervalsOverlap(c.ValidFrom, c.ValidUntil, s.ValidFrom, s.ValidUntil) {
				return ClaimStateContradicted, visible
			}
		}
	}

	if hasFreshSupport {
		return ClaimStateVerified, visible
	}
	if hasStaleObservation {
		return ClaimStateStaleInput, visible
	}
	return ClaimStateUnverified, visible
}
