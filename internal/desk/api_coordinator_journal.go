package desk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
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

type coordinatorJournalListInput struct {
	Pinned bool   `query:"pinned" required:"false" doc:"Return only pinned lessons"`
	Kind   string `query:"kind" required:"false" doc:"Filter by kind: note, wave_summary, daily_digest, operator_note"`
	Q      string `query:"q" required:"false" doc:"Full-text search query"`
	Date   string `query:"date" required:"false" doc:"Filter by exact YYYY-MM-DD entry_date"`
	From   string `query:"from" required:"false" doc:"Filter entries from YYYY-MM-DD (inclusive)"`
	To     string `query:"to" required:"false" doc:"Filter entries to YYYY-MM-DD (inclusive)"`
	Limit  int    `query:"limit" required:"false" doc:"Maximum number of entries to return"`
}

type coordinatorJournalIDInput struct {
	ID int64 `path:"id" doc:"Coordinator journal entry identifier"`
}

type coordinatorJournalNoteInput struct {
	Body CoordinatorJournalNoteRequest
}

type coordinatorJournalPinInput struct {
	ID   int64 `path:"id" doc:"Coordinator journal entry identifier"`
	Body CoordinatorJournalPinRequest
}

type coordinatorJournalDigestInput struct {
	Body CoordinatorJournalDigestRequest
}

type coordinatorJournalListOutput struct {
	Body CoordinatorJournalListResponse
}

type coordinatorJournalEntryOutput struct {
	Body CoordinatorJournalEntryView
}

func (a *App) registerCoordinatorJournalAPI(api huma.API) {
	eng := a.chiefEngine()
	errs := []int{http.StatusBadRequest, http.StatusForbidden, http.StatusNotFound, http.StatusInternalServerError}
	opOnly := func(ctx context.Context) error {
		if !principalFromContext(ctx).IsOperator() {
			return huma.Error403Forbidden(coordinatorOperatorOnlyMsg)
		}
		return nil
	}
	allowAgent := func(ctx context.Context) error {
		if p := principalFromContext(ctx); !p.IsAgent() && !p.IsOperator() {
			return huma.Error403Forbidden(agentReadOnlyDenyMsg)
		}
		return nil
	}

	huma.Register(api, huma.Operation{
		OperationID: "get-coordinator-journal", Method: http.MethodGet, Path: "/api/coordinator/journal",
		Summary: "List and search Coordinator Journal entries (operator-only)", Errors: errs,
	}, func(ctx context.Context, in *coordinatorJournalListInput) (*coordinatorJournalListOutput, error) {
		if err := opOnly(ctx); err != nil {
			return nil, err
		}
		res, err := eng.listJournalEntries(ctx, journalListFilter{
			Kind: in.Kind, PinnedOnly: in.Pinned, EntryDate: in.Date,
			DateFrom: in.From, DateTo: in.To, Query: in.Q, Limit: in.Limit,
		})
		return &coordinatorJournalListOutput{Body: res}, mapJournalErr(err)
	})

	huma.Register(api, huma.Operation{
		OperationID: "get-coordinator-journal-by-id", Method: http.MethodGet, Path: "/api/coordinator/journal/{id}",
		Summary: "Get a single Coordinator Journal entry by ID (operator-only)", Errors: errs,
	}, func(ctx context.Context, in *coordinatorJournalIDInput) (*coordinatorJournalEntryOutput, error) {
		if err := opOnly(ctx); err != nil {
			return nil, err
		}
		res, err := eng.getJournalEntry(ctx, in.ID)
		return &coordinatorJournalEntryOutput{Body: res}, mapJournalErr(err)
	})

	huma.Register(api, huma.Operation{
		OperationID: "post-coordinator-journal", Method: http.MethodPost, Path: "/api/coordinator/journal",
		Summary:      "Create an operator_note entry in Coordinator Journal with IFC and reference checks (operator-only)",
		MaxBodyBytes: maxAPIBodyBytes, SkipValidateBody: true, Errors: errs,
	}, func(ctx context.Context, in *coordinatorJournalNoteInput) (*coordinatorJournalEntryOutput, error) {
		if err := opOnly(ctx); err != nil {
			return nil, err
		}
		res, err := eng.createOperatorJournalNote(ctx, in.Body)
		return &coordinatorJournalEntryOutput{Body: res}, mapJournalErr(err)
	})

	huma.Register(api, huma.Operation{
		OperationID: "post-coordinator-journal-pin", Method: http.MethodPost, Path: "/api/coordinator/journal/{id}/pin",
		Summary:      "Pin or unpin a Coordinator Journal entry as a lesson for future Chief sessions (operator-only)",
		MaxBodyBytes: maxAPIBodyBytes, SkipValidateBody: true, Errors: errs,
	}, func(ctx context.Context, in *coordinatorJournalPinInput) (*coordinatorJournalEntryOutput, error) {
		if err := opOnly(ctx); err != nil {
			return nil, err
		}
		res, err := eng.setJournalEntryPinned(ctx, in.ID, in.Body.Pinned)
		return &coordinatorJournalEntryOutput{Body: res}, mapJournalErr(err)
	})

	huma.Register(api, huma.Operation{
		OperationID: "post-coordinator-journal-digest", Method: http.MethodPost, Path: "/api/coordinator/journal/digest",
		Summary:      "Generate a daily_digest or wave_summary entry from PG17 facts via fast profile (operator-only)",
		MaxBodyBytes: maxAPIBodyBytes, SkipValidateBody: true, Errors: errs,
	}, func(ctx context.Context, in *coordinatorJournalDigestInput) (*coordinatorJournalEntryOutput, error) {
		if err := opOnly(ctx); err != nil {
			return nil, err
		}
		res, err := eng.generateJournalDigest(ctx, in.Body)
		return &coordinatorJournalEntryOutput{Body: res}, mapJournalErr(err)
	})

	huma.Register(api, huma.Operation{
		OperationID: "get-agent-coordinator-journal", Method: http.MethodGet, Path: "/api/agent/coordinator/journal",
		Summary: "List and search public Coordinator Journal entries (agent read-only)", Errors: errs,
	}, func(ctx context.Context, in *coordinatorJournalListInput) (*coordinatorJournalListOutput, error) {
		if err := allowAgent(ctx); err != nil {
			return nil, err
		}
		res, err := eng.listJournalEntries(ctx, journalListFilter{
			Kind: in.Kind, PinnedOnly: in.Pinned, EntryDate: in.Date,
			DateFrom: in.From, DateTo: in.To, Query: in.Q, Limit: in.Limit,
		})
		return &coordinatorJournalListOutput{Body: res}, mapJournalErr(err)
	})

	huma.Register(api, huma.Operation{
		OperationID: "get-agent-coordinator-journal-by-id", Method: http.MethodGet, Path: "/api/agent/coordinator/journal/{id}",
		Summary: "Show a single public Coordinator Journal entry by ID (agent read-only)", Errors: errs,
	}, func(ctx context.Context, in *coordinatorJournalIDInput) (*coordinatorJournalEntryOutput, error) {
		if err := allowAgent(ctx); err != nil {
			return nil, err
		}
		res, err := eng.getJournalEntry(ctx, in.ID)
		return &coordinatorJournalEntryOutput{Body: res}, mapJournalErr(err)
	})
}

func mapJournalErr(err error) error {
	if errors.Is(err, errJournalEntryNotFound) {
		return huma.Error404NotFound(err.Error())
	}
	return mapAPIError(err)
}

func writeFileAtomic0600(targetPath string, data []byte) error {
	dir := filepath.Dir(targetPath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("создание каталога дневника: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".journal-*.tmp")
	if err != nil {
		return fmt.Errorf("создание временного файла дневника: %w", err)
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, targetPath); err != nil {
		return fmt.Errorf("атомарная запись зеркала дневника: %w", err)
	}
	cleanup = false
	return nil
}

func renderJournalDayMarkdown(project, entryDate string, rows []dbgen.CoordinatorJournalListByDateRow) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Дневник Координатора — %s (%s)\n\n", entryDate, project)
	fmt.Fprintf(&b, "_Зеркало PG17 (`confidentiality: public`, derived-only)._\n\n")
	for _, r := range rows {
		pinTag := ""
		if r.Pinned {
			pinTag = " [PINNED]"
		}
		fmt.Fprintf(&b, "## [%s] %s: %s%s\n\n", r.CreatedAt.UTC().Format("15:04"), r.Kind, r.Title, pinTag)
		meta := []string{fmt.Sprintf("id=%d", r.ID), "confidentiality=" + r.Confidentiality}
		if r.TurnID != nil {
			meta = append(meta, fmt.Sprintf("turn_id=%d", *r.TurnID))
		}
		if r.SkillSha != "" {
			meta = append(meta, "skill="+r.SkillSha[:min(12, len(r.SkillSha))])
		}
		if refs := decodeJournalRefs(r.RefsJson); len(refs) > 0 {
			meta = append(meta, "refs="+strings.Join(refs, ", "))
		}
		fmt.Fprintf(&b, "- %s\n\n%s\n\n", strings.Join(meta, " · "), strings.TrimSpace(r.BodyMarkdown))
	}
	return b.String()
}

func buildFactualDigestFallback(entryDate, kind string, facts map[string]any) (string, string) {
	prefix := "Итог дня"
	if kind == coordinator.JournalKindWaveSummary {
		prefix = "Итог волны"
	}
	merged, _ := facts["merged_tasks"].([]string)
	l4, _ := facts["l4_rollbacks"].(int)
	breaker, _ := facts["breaker_trips"].(int)
	cards, _ := facts["card_decisions"].(int)
	tokens, _ := facts["tokens_total"].(int64)
	title := fmt.Sprintf("%s %s: влито %d, откаты A4 %d", prefix, entryDate, len(merged), l4)
	mergedText := "нет"
	if len(merged) > 0 {
		mergedText = strings.Join(merged, ", ")
	}
	body := fmt.Sprintf(
		"- Влитые задачи: %s\n- Откаты A4: %d\n- Сработки FailFastBreaker: %d\n- Решения по Action Cards: %d\n- Суммарные токены: %d",
		mergedText, l4, breaker, cards, tokens,
	)
	return title, body
}

func safeJournalProjectSlug(project string) string {
	trimmed := strings.TrimSpace(project)
	if trimmed == "" || trimmed == "." || trimmed == ".." {
		return "default"
	}
	var b strings.Builder
	for _, r := range trimmed {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	slug := strings.Trim(b.String(), ".")
	if slug == "" {
		return "default"
	}
	return slug
}

func normalizeJournalDate(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return time.Now().UTC().Format("2006-01-02"), nil
	}
	if _, err := time.Parse("2006-01-02", trimmed); err != nil {
		return "", problem("Некорректная дата entry_date (ожидается формат YYYY-MM-DD)")
	}
	return trimmed, nil
}

func parseOptionalJournalDate(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	if _, err := time.Parse("2006-01-02", trimmed); err != nil {
		return "", problem("Некорректный фильтр даты (ожидается формат YYYY-MM-DD)")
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
