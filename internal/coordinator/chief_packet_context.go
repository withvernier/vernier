package coordinator

import (
	"encoding/json"
	"fmt"
	"strings"
)

const (
	maxChiefFailedDispatches  = 6
	maxChiefFailedErrBytes    = 180
	maxChiefTaskAttention     = 8
	maxChiefPinnedBriefBytes  = 1536
	maxChiefLanguageCodeBytes = 24
)

// ChiefFailedDispatch summarizes a recent failed/stalled worker dispatch for Chief visibility.
type ChiefFailedDispatch struct {
	ID           int64  `json:"id"`
	TaskKey      string `json:"task_key"`
	PartKey      string `json:"part_key,omitempty"`
	Status       string `json:"status"`
	ErrorMessage string `json:"error_message,omitempty"`
	ExitCode     int    `json:"exit_code,omitempty"`
}

// ChiefTaskAttention summarizes an open public human task_attention obligation without raw bodies.
type ChiefTaskAttention struct {
	ID             int64  `json:"id"`
	TaskKey        string `json:"task_key,omitempty"`
	SourceLetterID int64  `json:"source_letter_id"`
	Status         string `json:"status"`
	AssignedRunID  int64  `json:"assigned_run_id,omitempty"`
	OutcomeKind    string `json:"outcome_kind,omitempty"`
}

// ChiefLanguagePolicy embeds .vernier/policy.yaml languages into CoordinatorTurnPacket
// so Chief does not need to spend a tool call reading the policy file.
type ChiefLanguagePolicy struct {
	Document      string `json:"document,omitempty"`
	Communication string `json:"communication,omitempty"`
	Enforce       string `json:"enforce,omitempty"`
}

func boundFailedDispatches(items []ChiefFailedDispatch) []ChiefFailedDispatch {
	if len(items) == 0 {
		return nil
	}
	n := min(len(items), maxChiefFailedDispatches)
	out := make([]ChiefFailedDispatch, 0, n)
	for _, it := range items[:n] {
		out = append(out, ChiefFailedDispatch{
			ID:           it.ID,
			TaskKey:      truncateUTF8Bytes(strings.TrimSpace(it.TaskKey), 64),
			PartKey:      truncateUTF8Bytes(strings.TrimSpace(it.PartKey), 32),
			Status:       truncateUTF8Bytes(strings.TrimSpace(it.Status), 32),
			ErrorMessage: truncateUTF8Bytes(strings.TrimSpace(it.ErrorMessage), maxChiefFailedErrBytes),
			ExitCode:     it.ExitCode,
		})
	}
	return out
}

func boundTaskAttention(items []ChiefTaskAttention) []ChiefTaskAttention {
	if len(items) == 0 {
		return nil
	}
	n := min(len(items), maxChiefTaskAttention)
	out := make([]ChiefTaskAttention, 0, n)
	for _, it := range items[:n] {
		out = append(out, ChiefTaskAttention{
			ID:             it.ID,
			TaskKey:        truncateUTF8Bytes(strings.TrimSpace(it.TaskKey), 64),
			SourceLetterID: it.SourceLetterID,
			Status:         truncateUTF8Bytes(strings.TrimSpace(it.Status), 32),
			AssignedRunID:  it.AssignedRunID,
			OutcomeKind:    truncateUTF8Bytes(strings.TrimSpace(it.OutcomeKind), 48),
		})
	}
	return out
}

func boundPinnedBrief(brief string) string {
	return truncateUTF8Bytes(strings.TrimSpace(brief), maxChiefPinnedBriefBytes)
}

func sanitizeLanguagePolicy(p *ChiefLanguagePolicy) *ChiefLanguagePolicy {
	if p == nil {
		return nil
	}
	doc := truncateUTF8Bytes(strings.TrimSpace(p.Document), maxChiefLanguageCodeBytes)
	comm := truncateUTF8Bytes(strings.TrimSpace(p.Communication), maxChiefLanguageCodeBytes)
	enf := strings.ToLower(truncateUTF8Bytes(strings.TrimSpace(p.Enforce), 16))
	if doc == "" && comm == "" && enf == "" {
		return nil
	}
	return &ChiefLanguagePolicy{Document: doc, Communication: comm, Enforce: enf}
}

func shrinkPacketContextStage(pkt *CoordinatorTurnPacket) bool {
	if len(pkt.PinnedBrief) > 0 {
		if len(pkt.PinnedBrief) > 256 {
			pkt.PinnedBrief = truncateUTF8Bytes(pkt.PinnedBrief, len(pkt.PinnedBrief)/2)
		} else {
			pkt.PinnedBrief = ""
		}
		return true
	}
	if len(pkt.RecentFastChat) > 0 {
		pkt.RecentFastChat = pkt.RecentFastChat[1:]
		return true
	}
	if halveSlice(&pkt.TaskAttention, 0) {
		return true
	}
	return halveSlice(&pkt.FailedDispatches, 0)
}

func extractPacketLanguagePolicy(packetJSON []byte) *ChiefLanguagePolicy {
	var env struct {
		Languages *ChiefLanguagePolicy `json:"languages"`
	}
	if err := json.Unmarshal(packetJSON, &env); err != nil {
		return nil
	}
	return sanitizeLanguagePolicy(env.Languages)
}

func chiefPromptLanguageGuidanceForPacket(packetJSON []byte, locale string) string {
	pol := extractPacketLanguagePolicy(packetJSON)
	if pol != nil {
		effectiveLocale := cmpOr(pol.Communication, locale)
		guidance := BuildChiefLanguageGuidance(effectiveLocale)
		if directive := FormatDualLanguageDirective(pol.Document, effectiveLocale); directive != "" {
			guidance += "\nRepository language policy (preloaded from `.vernier/policy.yaml` into `CoordinatorTurnPacket.languages`; do NOT call a tool to read `.vernier/policy.yaml`):\n" + directive
		}
		if pol.Enforce != "" && pol.Enforce != "off" {
			guidance += fmt.Sprintf("\nLanguage enforcement mode: `%s`.", pol.Enforce)
		}
		return guidance
	}
	guidance := BuildChiefLanguageGuidance(locale)
	if directive := FormatDualLanguageDirective("", locale); directive != "" {
		guidance += "\nUse this communication_language fallback when the operator has not explicitly switched languages:\n" + directive
	}
	return guidance + "\nIf `CoordinatorTurnPacket.languages` is present, use it directly without calling a tool to read `.vernier/policy.yaml`. " +
		"`languages.document` sets document_language for project documentation (ADRs, OpenSpec); " +
		"`languages.communication` sets communication_language for replies, cards, journal notes, task titles, and plan rows. " +
		"Configured values take precedence over locale fallback. With `enforce: warn`, report mismatches; with `block`, fix mismatches before responding."
}
