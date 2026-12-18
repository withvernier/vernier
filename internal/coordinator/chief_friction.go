package coordinator

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

const (
	CardKindHarnessImprovement  = "harness_improvement"
	MaxChiefFrictionPacketBytes = 2048
	MaxChiefFrictionGroups      = 8
)

// ChiefFrictionGroup summarizes open agent friction reports grouped by (category, skill_sha).
// Corroboration counts are server-computed against harness_event and visible only to Chief/operator.
type ChiefFrictionGroup struct {
	Category            string   `json:"category"`
	SkillSHA            string   `json:"skill_sha"`
	TotalCount          int      `json:"total_count"`
	HighCount           int      `json:"high_count"`
	CorroboratedCount   int      `json:"corroborated_count"`
	UncorroboratedCount int      `json:"uncorroborated_count"`
	ContradictedCount   int      `json:"contradicted_count"`
	ReportIDs           []int64  `json:"report_ids,omitempty"`
	TaskKeys            []string `json:"task_keys,omitempty"`
	SampleSummaries     []string `json:"sample_summaries,omitempty"`
	SampleSuggestions   []string `json:"sample_suggestions,omitempty"`
	CommandHints        []string `json:"command_hints,omitempty"`
	ActionRecommended   bool     `json:"action_recommended,omitempty"`
}

func boundFrictionContext(groups []ChiefFrictionGroup, maxBytes int) []ChiefFrictionGroup {
	if len(groups) == 0 || maxBytes <= 0 {
		return nil
	}
	out := make([]ChiefFrictionGroup, 0, min(len(groups), MaxChiefFrictionGroups))
	for _, g := range groups {
		cat := strings.ToLower(strings.TrimSpace(g.Category))
		if cat == "" || cat == "none" || g.TotalCount <= 0 {
			continue
		}
		item := ChiefFrictionGroup{
			Category:            cat,
			SkillSHA:            truncateUTF8Bytes(strings.TrimSpace(g.SkillSHA), 16),
			TotalCount:          g.TotalCount,
			HighCount:           g.HighCount,
			CorroboratedCount:   g.CorroboratedCount,
			UncorroboratedCount: g.UncorroboratedCount,
			ContradictedCount:   g.ContradictedCount,
			ReportIDs:           clampInt64Slice(g.ReportIDs, 8),
			TaskKeys:            clampTrimmedStrings(g.TaskKeys, 4, 24),
			SampleSummaries:     clampTrimmedStrings(g.SampleSummaries, 3, 160),
			SampleSuggestions:   clampTrimmedStrings(g.SampleSuggestions, 2, 160),
			CommandHints:        clampTrimmedStrings(g.CommandHints, 2, 120),
			ActionRecommended:   g.ActionRecommended,
		}
		cand := append(slices.Clone(out), item)
		raw, err := json.Marshal(cand)
		if err != nil || len(raw) > maxBytes {
			break
		}
		out = cand
		if len(out) >= MaxChiefFrictionGroups {
			break
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func shrinkFrictionOrJournalStage(pkt *CoordinatorTurnPacket) bool {
	if pkt != nil && len(pkt.Friction) > 0 {
		if len(pkt.Friction) > 1 {
			pkt.Friction = pkt.Friction[:len(pkt.Friction)-1]
			return true
		}
		if len(pkt.Friction[0].SampleSuggestions) > 0 {
			pkt.Friction[0].SampleSuggestions = nil
			return true
		}
		if len(pkt.Friction[0].SampleSummaries) > 1 {
			pkt.Friction[0].SampleSummaries = pkt.Friction[0].SampleSummaries[:1]
			return true
		}
		pkt.Friction = nil
		return true
	}
	return shrinkJournalStage(pkt)
}

func clampInt64Slice(in []int64, limit int) []int64 {
	if len(in) == 0 || limit <= 0 {
		return nil
	}
	if len(in) > limit {
		in = in[:limit]
	}
	return slices.Clone(in)
}

func clampTrimmedStrings(in []string, maxItems, maxBytes int) []string {
	if len(in) == 0 || maxItems <= 0 {
		return nil
	}
	out := make([]string, 0, min(len(in), maxItems))
	for _, raw := range in {
		s := truncateUTF8Bytes(strings.TrimSpace(raw), maxBytes)
		if s == "" || slices.Contains(out, s) {
			continue
		}
		out = append(out, s)
		if len(out) >= maxItems {
			break
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func writePromptFrictionSection(b *strings.Builder, taskKey string) {
	fmt.Fprintf(b,
		"\nHonest friction report (blameless):\n"+
			"- If a skill instruction, CLI ergonomics, hook false positive, path conflict, slow test, or missing context genuinely slowed you down, report it once before submit:\n"+
			"  vrn agent friction %s -category <CAT> -severity low|med|high -summary \"<WHAT_BLOCKED_YOU>\" [-suggestion \"<FIX>\"] [-cmd \"<CMD>\"]\n"+
			"- Never invent friction when the run went smoothly (use `-category none` or omit).\n",
		taskKey,
	)
}
