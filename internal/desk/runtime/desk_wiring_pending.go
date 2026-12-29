package runtime

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"strings"

	"vernier/internal/desk/dbgen"
	"vernier/internal/security"
)

type chatPendingStateSnapshot struct {
	Letters []chatPendingStateLetter `json:"letters"`
}

type chatPendingStateLetter struct {
	ID         int64                        `json:"id"`
	Title      string                       `json:"title"`
	Body       string                       `json:"body"`
	Private    *bool                        `json:"private"`
	Status     string                       `json:"status"`
	Task       string                       `json:"task"`
	Parent     *int64                       `json:"parent"`
	Options    []string                     `json:"options"`
	Critical   json.RawMessage              `json:"critical"`
	Obsolete   bool                         `json:"obsolete"`
	Provenance *chatPendingLetterProvenance `json:"provenance"`
}

type chatPendingLetterProvenance struct {
	Confidentiality string `json:"confidentiality"`
}

// appendPendingPublicProposals appends pending public incoming proposal letters
// to items. Private letters, processed letters, task-linked letters, replies,
// questions, critical requests, and unreadable rows are dropped fail-closed.
func appendPendingPublicProposals(ctx context.Context, q *dbgen.Queries, rev int64, items []ChatPendingItem) []ChatPendingItem {
	if q == nil {
		return items
	}
	raw, err := q.GetDeskStateSummaryJSON(ctx, dbgen.GetDeskStateSummaryJSONParams{
		Column1: 0,
		Column2: false,
	})
	if err != nil || len(bytes.TrimSpace(raw)) == 0 {
		return items
	}
	var snap chatPendingStateSnapshot
	if err := json.Unmarshal(raw, &snap); err != nil || len(snap.Letters) == 0 {
		return items
	}

	seen := collectPendingLetterIDs(items)
	candidates := make([]chatPendingStateLetter, 0, len(snap.Letters))
	for _, l := range snap.Letters {
		if !isPendingPublicProposalCandidate(l, seen) {
			continue
		}
		seen[l.ID] = true
		candidates = append(candidates, l)
	}
	if len(candidates) == 0 {
		return items
	}

	slices.SortFunc(candidates, func(a, b chatPendingStateLetter) int {
		return cmp.Compare(b.ID, a.ID)
	})
	for _, l := range candidates {
		row, lErr := q.NotifyGetLetterStatusPrivate(ctx, l.ID)
		if lErr != nil || row.Private || !isPendingLetterStatus(row.Status) {
			continue
		}
		title := cmp.Or(strings.TrimSpace(l.Title), firstPendingBodyLine(l.Body))
		summary := cmp.Or(firstPendingBodyLine(l.Body), title)
		items = append(items, ChatPendingItem{
			GateLevel:       "A2",
			Kind:            "proposal",
			Title:           title,
			Summary:         summary,
			QuestionID:      strconv.FormatInt(l.ID, 10),
			Rev:             rev,
			Confidentiality: "public",
		})
	}
	return items
}

func collectPendingLetterIDs(items []ChatPendingItem) map[int64]bool {
	seen := make(map[int64]bool, len(items))
	for _, it := range items {
		if id, err := strconv.ParseInt(strings.TrimSpace(it.QuestionID), 10, 64); err == nil && id > 0 {
			seen[id] = true
		}
	}
	return seen
}

func isPendingPublicProposalCandidate(l chatPendingStateLetter, seen map[int64]bool) bool {
	if l.ID <= 0 || seen[l.ID] || l.Obsolete {
		return false
	}
	if !isPendingLetterStatus(l.Status) {
		return false
	}
	if strings.TrimSpace(l.Task) != "" || (l.Parent != nil && *l.Parent > 0) {
		return false
	}
	if len(l.Options) > 0 || hasPendingJSONValue(l.Critical) {
		return false
	}
	if l.Private == nil || *l.Private {
		return false
	}
	if l.Provenance != nil && !isPendingPublicConfidentiality(l.Provenance.Confidentiality) {
		return false
	}
	return true
}

func isPendingLetterStatus(status string) bool {
	return strings.EqualFold(strings.TrimSpace(status), "pending")
}

func isPendingPublicConfidentiality(raw string) bool {
	clean, _ := security.StripIngressUnicode(raw)
	vis := strings.TrimSpace(clean)
	return vis == "" || strings.EqualFold(vis, "public")
}

func hasPendingJSONValue(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null"))
}

func firstPendingBodyLine(body string) string {
	for line := range strings.SplitSeq(body, "\n") {
		if clean := strings.TrimSpace(line); clean != "" {
			return clean
		}
	}
	return ""
}
