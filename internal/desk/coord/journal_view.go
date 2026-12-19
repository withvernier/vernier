package coord

import (
	"encoding/json"
	"slices"
	"strings"
	"time"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
)

type CoordinatorJournalEntryView struct {
	ID              int64          `json:"id"`
	EntryDate       string         `json:"entry_date"`
	Kind            string         `json:"kind"`
	Title           string         `json:"title"`
	BodyMarkdown    string         `json:"body_markdown"`
	FactsJSON       map[string]any `json:"facts_json,omitempty"`
	RefsJSON        []string       `json:"refs_json,omitempty"`
	SkillSHA        string         `json:"skill_sha,omitempty"`
	TurnID          *int64         `json:"turn_id,omitempty"`
	Confidentiality string         `json:"confidentiality"`
	Pinned          bool           `json:"pinned"`
	CreatedAt       time.Time      `json:"created_at"`
	UpdatedAt       time.Time      `json:"updated_at"`
}

type CoordinatorJournalListResponse struct {
	Entries []CoordinatorJournalEntryView `json:"entries"`
	Total   int                           `json:"total"`
}

type CoordinatorJournalNoteRequest struct {
	Title           string   `json:"title,omitempty"`
	BodyMarkdown    string   `json:"body_markdown"`
	Pinned          bool     `json:"pinned,omitempty"`
	EntryDate       string   `json:"entry_date,omitempty"`
	Kind            string   `json:"kind,omitempty"`
	Refs            []string `json:"refs,omitempty"`
	Confidentiality string   `json:"confidentiality,omitempty"`
}

type CoordinatorJournalPinRequest struct {
	Pinned bool `json:"pinned"`
}

type CoordinatorJournalDigestRequest struct {
	EntryDate string `json:"entry_date,omitempty"`
	Kind      string `json:"kind,omitempty"`
	ProfileID string `json:"profile_id,omitempty"`
}

func normalizeJournalDate(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return time.Now().UTC().Format("2006-01-02"), nil
	}
	if _, err := time.Parse("2006-01-02", trimmed); err != nil {
		return "", deskkit.Problem("Некорректная дата entry_date (ожидается формат YYYY-MM-DD)")
	}
	return trimmed, nil
}

func parseOptionalJournalDate(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	if _, err := time.Parse("2006-01-02", trimmed); err != nil {
		return "", deskkit.Problem("Некорректный фильтр даты (ожидается формат YYYY-MM-DD)")
	}
	return trimmed, nil
}

func mergeJournalRefs(a, b []string) []string {
	seen := make(map[string]bool)
	var out []string
	for _, list := range [][]string{a, b} {
		for _, item := range list {
			s := strings.TrimSpace(item)
			if s == "" {
				continue
			}
			key := strings.ToLower(s)
			if strings.HasPrefix(strings.ToUpper(s), "VRN-") {
				s = strings.ToUpper(s)
				key = s
			}
			if !seen[key] {
				seen[key] = true
				out = append(out, s)
			}
		}
	}
	slices.Sort(out)
	return out
}

func decodeJournalRefs(raw json.RawMessage) []string {
	if len(raw) == 0 {
		return nil
	}
	var arr []string
	if json.Unmarshal(raw, &arr) == nil {
		return arr
	}
	var obj map[string]any
	if json.Unmarshal(raw, &obj) == nil {
		var out []string
		for _, v := range obj {
			if list, ok := v.([]any); ok {
				for _, item := range list {
					if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
						out = append(out, strings.TrimSpace(s))
					}
				}
			}
		}
		return out
	}
	return nil
}

func mapJournalListRow(r dbgen.CoordinatorJournalListRow) CoordinatorJournalEntryView {
	return mapJournalRow(r.ID, r.EntryDate, r.Kind, r.Title, r.BodyMarkdown, r.FactsJson, r.RefsJson, r.SkillSha, r.TurnID, r.Confidentiality, r.Pinned, r.CreatedAt, r.UpdatedAt)
}

func mapJournalRow(
	id int64, entryDate, kind, title, body string, factsRaw, refsRaw json.RawMessage,
	skillSHA string, turnID *int64, conf string, pinned bool, createdAt, updatedAt time.Time,
) CoordinatorJournalEntryView {
	var facts map[string]any
	if len(factsRaw) > 2 {
		_ = json.Unmarshal(factsRaw, &facts)
	}
	return CoordinatorJournalEntryView{
		ID: id, EntryDate: entryDate, Kind: kind, Title: title, BodyMarkdown: body,
		FactsJSON: facts, RefsJSON: decodeJournalRefs(refsRaw), SkillSHA: skillSHA,
		TurnID: turnID, Confidentiality: conf, Pinned: pinned, CreatedAt: createdAt, UpdatedAt: updatedAt,
	}
}
