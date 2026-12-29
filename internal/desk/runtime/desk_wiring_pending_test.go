package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"vernier/internal/desk/dbgen"
)

type fakePendingLetterCheck struct {
	status  string
	private bool
	err     error
}

type fakePendingProposalsDB struct {
	rev           int64
	activeRuns    []dbgen.DayListActiveRunsRow
	criticals     []dbgen.DayListCriticalPrioritiesRow
	reviews       []dbgen.DayListReviewPrioritiesRow
	questions     []dbgen.DayListQuestionPrioritiesRow
	merges        []dbgen.DayListMergePrioritiesRow
	summaryJSON   json.RawMessage
	summaryErr    error
	letterChecks  map[int64]fakePendingLetterCheck
	checkedIDs    []int64
}

func (f *fakePendingProposalsDB) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, errors.New("unexpected Exec in fakePendingProposalsDB")
}

func (f *fakePendingProposalsDB) CopyFrom(context.Context, pgx.Identifier, []string, pgx.CopyFromSource) (int64, error) {
	return 0, errors.New("unexpected CopyFrom in fakePendingProposalsDB")
}

func (f *fakePendingProposalsDB) QueryRow(_ context.Context, query string, args ...any) pgx.Row {
	switch {
	case strings.Contains(query, "GetDeskRev"):
		return fakeDecideRow{scanFn: func(dest ...any) error {
			*(dest[0].(*int64)) = f.rev
			return nil
		}}
	case strings.Contains(query, "GetDeskStateSummaryJSON"):
		return fakeDecideRow{scanFn: func(dest ...any) error {
			if f.summaryErr != nil {
				return f.summaryErr
			}
			*(dest[0].(*json.RawMessage)) = f.summaryJSON
			return nil
		}}
	case strings.Contains(query, "NotifyGetLetterStatusPrivate"):
		id, _ := args[0].(int64)
		f.checkedIDs = append(f.checkedIDs, id)
		return fakeDecideRow{scanFn: func(dest ...any) error {
			chk, ok := f.letterChecks[id]
			if !ok {
				return pgx.ErrNoRows
			}
			if chk.err != nil {
				return chk.err
			}
			*(dest[0].(*string)) = chk.status
			*(dest[1].(*bool)) = chk.private
			return nil
		}}
	default:
		return fakeDecideRow{scanFn: func(...any) error {
			return fmt.Errorf("unexpected QueryRow in fakePendingProposalsDB: %s", query)
		}}
	}
}

func (f *fakePendingProposalsDB) Query(_ context.Context, query string, _ ...any) (pgx.Rows, error) {
	switch {
	case strings.Contains(query, "DayListActiveRuns"):
		return newFakeRows(f.activeRuns, func(row dbgen.DayListActiveRunsRow, d ...any) error {
			*(d[0].(*int64)), *(d[1].(*int32)), *(d[2].(*string)) = row.ID, row.Number, row.Part
			*(d[3].(*string)), *(d[4].(*string)) = row.Branch, row.Holder
			*(d[5].(*int64)), *(d[6].(*int64)), *(d[7].(*int64)), *(d[8].(*float64)) = row.TokensIn, row.TokensOut, row.DurationMs, row.CostUsd
			return nil
		}), nil
	case strings.Contains(query, "DayListCriticalPriorities"):
		return newFakeRows(f.criticals, func(row dbgen.DayListCriticalPrioritiesRow, d ...any) error {
			*(d[0].(*int64)), *(d[1].(*int32)), *(d[2].(*string)), *(d[3].(*string)) = row.LetterID, row.Number, row.Part, row.ChangeText
			return nil
		}), nil
	case strings.Contains(query, "DayListReviewPriorities"):
		return newFakeRows(f.reviews, func(row dbgen.DayListReviewPrioritiesRow, d ...any) error {
			*(d[0].(*int64)), *(d[1].(*string)), *(d[2].(*string)), *(d[3].(*int32)), *(d[4].(*string)) = row.ID, row.Kind, row.Part, row.Number, row.Title
			return nil
		}), nil
	case strings.Contains(query, "DayListQuestionPriorities"):
		return newFakeRows(f.questions, func(row dbgen.DayListQuestionPrioritiesRow, d ...any) error {
			*(d[0].(*int64)), *(d[1].(*int32)), *(d[2].(*string)) = row.LetterID, row.Number, row.Title
			return nil
		}), nil
	case strings.Contains(query, "DayListMergePriorities"):
		return newFakeRows(f.merges, func(row dbgen.DayListMergePrioritiesRow, d ...any) error {
			*(d[0].(*int32)), *(d[1].(*string)), *(d[2].(*int32)) = row.Number, row.Title, row.PartsDue
			return nil
		}), nil
	default:
		return nil, fmt.Errorf("unexpected Query in fakePendingProposalsDB: %s", query)
	}
}

func TestChatDeskBridgePendingProposalsPublicAndFailClosed(t *testing.T) {
	summary := `{
		"letters": [
			{"id": 101, "title": "  Добавить экспорт PDF  ", "body": "Первая строка тела\nВторая строка", "private": false, "status": "pending", "provenance": {"confidentiality": "public"}},
			{"id": 101, "title": "Дубликат ID", "body": "dup", "private": false, "status": "pending"},
			{"id": 105, "title": "", "body": "\n  Предложение только с телом  \nДетали", "private": false, "status": "pending"},
			{"id": 102, "title": "Приватное письмо", "body": "secret", "private": true, "status": "pending"},
			{"id": 103, "title": "Без поля private (fail-closed)", "body": "secret", "status": "pending"},
			{"id": 104, "title": "Private в provenance", "body": "secret", "private": false, "status": "pending", "provenance": {"confidentiality": "private"}},
			{"id": 106, "title": "Unicode private spoof", "body": "secret", "private": false, "status": "pending", "provenance": {"confidentiality": "pri\u200Bvate"}},
			{"id": 107, "title": "Confidential provenance", "body": "secret", "private": false, "status": "pending", "provenance": {"confidentiality": "confidential"}},
			{"id": 108, "title": "Стало приватным в БД", "body": "secret", "private": false, "status": "pending"},
			{"id": 109, "title": "Ошибка проверки БД (fail-closed)", "body": "secret", "private": false, "status": "pending"},
			{"id": 110, "title": "Уже принято", "body": "done", "private": false, "status": "accepted"},
			{"id": 111, "title": "Уже отклонено", "body": "done", "private": false, "status": "dismissed"},
			{"id": 112, "title": "Уже привязано", "body": "done", "private": false, "status": "linked"},
			{"id": 113, "title": "Обработано в БД до проверки", "body": "done", "private": false, "status": "pending"},
			{"id": 114, "title": "Устаревшее письмо", "body": "old", "private": false, "status": "pending", "obsolete": true},
			{"id": 115, "title": "Привязано к задаче", "body": "linked", "private": false, "status": "pending", "task": "11111111-1111-4111-8111-111111111111"},
			{"id": 116, "title": "Ответ в треде", "body": "reply", "private": false, "status": "pending", "parent": 101},
			{"id": 117, "title": "Вопрос A1", "body": "q", "private": false, "status": "pending", "options": ["A", "B"]},
			{"id": 118, "title": "Критичное A3", "body": "c", "private": false, "status": "pending", "critical": {"part": "R1"}},
			{"id": 701, "title": "Уже в blockers A3", "body": "dup", "private": false, "status": "pending"},
			{"id": 901, "title": "Уже в questions A1", "body": "dup", "private": false, "status": "pending"}
		]
	}`

	db := &fakePendingProposalsDB{
		rev:         15055,
		criticals:   []dbgen.DayListCriticalPrioritiesRow{{LetterID: 701, Number: 1399, Part: "R1", ChangeText: "A3 halt"}},
		reviews:     []dbgen.DayListReviewPrioritiesRow{{ID: 501, Kind: "result", Part: "R1", Number: 1399, Title: "Review R1"}},
		questions:   []dbgen.DayListQuestionPrioritiesRow{{LetterID: 901, Number: 1399, Title: "Вопрос A1"}},
		merges:      []dbgen.DayListMergePrioritiesRow{{Number: 1398, Title: "Merge R1", PartsDue: 1}},
		summaryJSON: json.RawMessage(summary),
		letterChecks: map[int64]fakePendingLetterCheck{
			701: {status: "linked", private: false},
			101: {status: "pending", private: false},
			105: {status: "pending", private: false},
			108: {status: "pending", private: true},
			109: {err: errors.New("db check failed")},
			113: {status: "accepted", private: false},
		},
	}

	bridge := NewChatDeskBridge(ChatDeskDeps{
		Queries: func() (*dbgen.Queries, error) { return dbgen.New(db), nil },
	})

	items, err := bridge.ListPending(context.Background())
	if err != nil {
		t.Fatalf("ListPending error: %v", err)
	}

	var proposals []ChatPendingItem
	for _, it := range items {
		if it.Kind == "proposal" {
			proposals = append(proposals, it)
		}
	}
	if len(proposals) != 2 {
		t.Fatalf("proposals len = %d, want 2; got %+v", len(proposals), proposals)
	}
	if len(items) != 6 {
		t.Fatalf("total items = %d, want 6 (A3+A4+A2+A1+2 proposals); got %+v", len(items), items)
	}

	// Proposals must be sorted by letter ID DESC (newest first).
	wantFirst := ChatPendingItem{
		GateLevel:       "A2",
		Kind:            "proposal",
		Title:           "Предложение только с телом",
		Summary:         "Предложение только с телом",
		QuestionID:      "105",
		Rev:             15055,
		Confidentiality: "public",
	}
	if proposals[0] != wantFirst {
		t.Fatalf("proposals[0] = %+v, want %+v", proposals[0], wantFirst)
	}

	wantSecond := ChatPendingItem{
		GateLevel:       "A2",
		Kind:            "proposal",
		Title:           "Добавить экспорт PDF",
		Summary:         "Первая строка тела",
		QuestionID:      "101",
		Rev:             15055,
		Confidentiality: "public",
	}
	if proposals[1] != wantSecond {
		t.Fatalf("proposals[1] = %+v, want %+v", proposals[1], wantSecond)
	}

	// Private and pre-filtered letters must never even be queried for status re-check.
	for _, id := range db.checkedIDs {
		switch id {
		case 102, 103, 104, 106, 107, 110, 111, 112, 114, 115, 116, 117, 118, 901:
			t.Fatalf("filtered letter #%d should not trigger NotifyGetLetterStatusPrivate", id)
		}
	}
}

func TestChatDeskBridgePendingProposalsSummaryErrorFailClosed(t *testing.T) {
	cases := []struct {
		name        string
		summaryJSON json.RawMessage
		summaryErr  error
	}{
		{name: "query_error", summaryErr: errors.New("state summary unavailable")},
		{name: "malformed_json", summaryJSON: json.RawMessage(`{"letters": [broken}`)},
		{name: "empty_payload", summaryJSON: nil},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			db := &fakePendingProposalsDB{
				rev:         15056,
				reviews:     []dbgen.DayListReviewPrioritiesRow{{ID: 601, Kind: "plan", Number: 1399, Title: "Plan review"}},
				summaryJSON: tc.summaryJSON,
				summaryErr:  tc.summaryErr,
			}
			bridge := NewChatDeskBridge(ChatDeskDeps{
				Queries: func() (*dbgen.Queries, error) { return dbgen.New(db), nil },
			})
			items, err := bridge.ListPending(context.Background())
			if err != nil {
				t.Fatalf("ListPending error: %v", err)
			}
			if len(items) != 1 || items[0].Kind != "plan" || items[0].ReviewID != 601 {
				t.Fatalf("ListPending = %+v, want only existing plan review", items)
			}
		})
	}
}

func TestChatDeskBridgePendingGetShiftStatusIncludesPublicProposals(t *testing.T) {
	summary := `{
		"letters": [
			{"id": 201, "title": "Публичное предложение", "body": "ok", "private": false, "status": "pending"},
			{"id": 202, "title": "Приватное предложение", "body": "secret", "private": true, "status": "pending"},
			{"id": 203, "title": "Отклонённое предложение", "body": "old", "private": false, "status": "dismissed"}
		]
	}`
	db := &fakePendingProposalsDB{
		rev:         15057,
		summaryJSON: json.RawMessage(summary),
		letterChecks: map[int64]fakePendingLetterCheck{
			201: {status: "pending", private: false},
		},
	}
	bridge := NewChatDeskBridge(ChatDeskDeps{
		Queries:            func() (*dbgen.Queries, error) { return dbgen.New(db), nil },
		GetCoordinatorMode: func(context.Context) (string, error) { return "suggest", nil },
	})

	status, err := bridge.GetShiftStatus(context.Background())
	if err != nil {
		t.Fatalf("GetShiftStatus error: %v", err)
	}
	for _, want := range []string{
		"Смена Vernier (rev 15057)",
		"Ожидают решения: 1",
		"Критических блокеров: 0",
	} {
		if !strings.Contains(status, want) {
			t.Fatalf("status missing %q:\n%s", want, status)
		}
	}
}
