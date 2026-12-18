package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestUnblocksLabelPluralization(t *testing.T) {
	cases := []struct {
		n    int
		want string
	}{
		{0, ""},
		{1, "Ждёт 1 задача"},
		{2, "Ждут 2 задачи"},
		{4, "Ждут 4 задачи"},
		{5, "Ждут 5 задач"},
		{11, "Ждут 11 задач"},
		{12, "Ждут 12 задач"},
		{14, "Ждут 14 задач"},
		{21, "Ждёт 21 задача"},
		{22, "Ждут 22 задачи"},
		{25, "Ждут 25 задач"},
	}
	for _, tc := range cases {
		if got := unblocksLabel(tc.n); got != tc.want {
			t.Errorf("unblocksLabel(%d) = %q, want %q", tc.n, got, tc.want)
		}
	}
}

func TestAskWithAffectsFlag(t *testing.T) {
	const askState = `{
		"project": "repo",
		"data": {
			"rev": 7,
			"tasks": [
				{"number": 101, "id": "t-101", "title": "Экспорт", "kind": "work", "state": "needs_plan"},
				{"number": 102, "id": "t-102", "title": "Импорт", "kind": "work", "state": "needs_plan"},
				{"number": 103, "id": "t-103", "title": "Группа", "kind": "group", "state": "group"}
			],
			"letters": [],
			"sources": []
		}
	}`

	var posted object
	var posts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "GET" && r.URL.Path == "/api/state":
			io.WriteString(w, askState)
		case r.Method == "POST" && r.URL.Path == "/api/action":
			posts.Add(1)
			raw, _ := io.ReadAll(r.Body)
			if err := json.Unmarshal(raw, &posted); err != nil {
				t.Errorf("invalid json: %v", err)
			}
			fmt.Fprint(w, `{"letter": 41, "task": "t-101"}`)
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(srv.Close)
	port := strings.TrimPrefix(srv.URL, "http://127.0.0.1:")

	// Invalid -affects must fail before POST.
	for _, bad := range [][]string{
		{"ask", "VRN-101", "-rev", "7", "-title", "Q", "-body", "B", "-option", "CSV", "-option", "JSON", "-affects", "VRN-999"},
		{"ask", "VRN-101", "-rev", "7", "-title", "Q", "-body", "B", "-option", "CSV", "-option", "JSON", "-affects", "VRN-103"},
		{"ask", "VRN-101", "-rev", "7", "-title", "Q", "-body", "B", "-option", "CSV", "-option", "JSON", "-affects", "VRN-102=XML:неверный вариант"},
		{"ask", "VRN-101", "-rev", "7", "-title", "Q", "-body", "B", "-option", "CSV", "-option", "JSON", "-affects", "VRN-102=:пустой вариант"},
		{"ask", "VRN-101", "-rev", "7", "-title", "Q", "-body", "B", "-option", "CSV", "-option", "JSON", "-affects", "VRN-102:A", "-affects", "VRN-102:B"},
	} {
		var out bytes.Buffer
		err := run(context.Background(), append([]string{"-port", port}, bad...), strings.NewReader(""), &out)
		if err == nil {
			t.Fatalf("expected error for %v, got output %s", bad, out.String())
		}
	}
	if posts.Load() != 0 {
		t.Fatalf("invalid asks posted %d requests, want 0", posts.Load())
	}

	// Valid ask with multiple -affects flags (task:reason and task=option:reason).
	var out bytes.Buffer
	args := []string{
		"-port", port,
		"ask", "VRN-101", "-rev", "7",
		"-title", "Формат обмена",
		"-body", "Выберите формат",
		"-option", "CSV", "-option", "JSON",
		"-affects", "VRN-101:Выбор формата выгрузки",
		"-affects", "VRN-102=CSV:Парсер CSV ждёт схему",
	}
	if err := run(context.Background(), args, strings.NewReader(""), &out); err != nil {
		t.Fatalf("ask failed: %v", err)
	}
	if posts.Load() != 1 {
		t.Fatalf("expected 1 POST, got %d", posts.Load())
	}
	rawImpacts, _ := json.Marshal(posted["impacts"])
	var impacts []questionImpact
	if err := json.Unmarshal(rawImpacts, &impacts); err != nil || len(impacts) != 2 {
		t.Fatalf("unexpected impacts payload %s: %v", rawImpacts, err)
	}
	if impacts[0] != (questionImpact{Task: "t-101", Reason: "Выбор формата выгрузки"}) {
		t.Fatalf("impacts[0] = %+v", impacts[0])
	}
	if impacts[1] != (questionImpact{Task: "t-102", Option: "CSV", Reason: "Парсер CSV ждёт схему"}) {
		t.Fatalf("impacts[1] = %+v", impacts[1])
	}
}

func TestBriefUnblocksOrderingAndReadOnly(t *testing.T) {
	const briefState = `{
		"project": "repo",
		"unblocks": {
			"msg-10": {
				"count": 2,
				"tasks": [
					{"task": "VRN-101", "task_id": "t-101", "title": "Выгрузка отчёта", "reason": "Ждёт выбора формата"},
					{"task": "VRN-102", "task_id": "t-102", "title": "Клиент отчёта", "reason": "Зависит от контракта"}
				]
			},
			"msg-11": {
				"count": 1,
				"depends_on_option": true,
				"tasks": [
					{"task": "VRN-104", "task_id": "t-104", "title": "Кэш", "reason": "Зависит от движка"}
				],
				"by_option": [
					{"option": "Redis", "count": 1, "tasks": [{"task": "VRN-104", "task_id": "t-104", "title": "Кэш", "reason": "Подключит Redis"}]},
					{"option": "Memory", "count": 0, "tasks": []}
				]
			},
			"review-99": {
				"count": 0,
				"tasks": []
			}
		},
		"data": {
			"rev": 15,
			"tasks": [
				{"number": 101, "id": "t-101", "title": "Выгрузка отчёта", "kind": "work", "state": "needs_plan"},
				{"number": 102, "id": "t-102", "title": "Клиент отчёта", "kind": "work", "state": "needs_plan"},
				{
					"number": 103, "id": "t-103", "title": "Патч к слиянию", "kind": "work",
					"repo": "repo", "branch": "main", "plan": 1, "request": 50, "verdict": "approve", "state": "results_due",
					"parts": [{"key": "R1", "version": 1, "state": "review", "request": 99}],
					"history": [{"id": 99, "plan": 1, "key": "R1"}, {"id": 50, "plan": 1, "decision": "approve"}]
				},
				{"number": 104, "id": "t-104", "title": "Кэш", "kind": "work", "state": "needs_plan"}
			],
			"letters": [
				{"id": 999, "task": "t-101", "private": true, "title": "Секрет", "options": ["X", "Y"]},
				{"id": 11, "task": "t-104", "private": false, "title": "Выбор кэша", "options": ["Redis", "Memory"]},
				{"id": 10, "task": "t-101", "private": false, "title": "Формат отчёта", "options": ["CSV", "Parquet"]}
			],
			"sources": []
		}
	}`

	var gets, posts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "GET" && r.URL.Path == "/api/state":
			gets.Add(1)
			io.WriteString(w, briefState)
		default:
			posts.Add(1)
			t.Errorf("brief must be read-only, got %s %s", r.Method, r.URL.Path)
			w.WriteHeader(405)
		}
	}))
	t.Cleanup(srv.Close)
	port := strings.TrimPrefix(srv.URL, "http://127.0.0.1:")

	gotRaw, err := invoke(port, "brief")
	if err != nil {
		t.Fatalf("brief failed: %v", err)
	}
	if gets.Load() != 1 || posts.Load() != 0 {
		t.Fatalf("expected 1 GET and 0 POST, got gets=%d posts=%d", gets.Load(), posts.Load())
	}
	if strings.Contains(gotRaw, "Секрет") || strings.Contains(gotRaw, "msg-999") {
		t.Fatalf("private letter leaked into brief: %s", gotRaw)
	}

	assertBriefUnblockOrder(t, gotRaw)
}

func assertBriefUnblockOrder(t *testing.T, gotRaw string) {
	t.Helper()
	var parsed struct {
		Rev           int64             `json:"rev"`
		Project       string            `json:"project"`
		Tasks         []object          `json:"tasks"`
		Mail          []string          `json:"mail"`
		Merges        []object          `json:"merges"`
		Participation map[string]string `json:"participation"`
		Decisions     []struct {
			Key             string `json:"key"`
			Kind            string `json:"kind"`
			URL             string `json:"url"`
			Title           string `json:"title"`
			UnblocksCount   int    `json:"unblocks_count"`
			UnblocksLabel   string `json:"unblocks_label"`
			DependsOnOption bool   `json:"depends_on_option"`
			Unblocks        []struct {
				Task   string `json:"task"`
				Title  string `json:"title"`
				URL    string `json:"url"`
				Reason string `json:"reason"`
			} `json:"unblocks"`
			ByOption []struct {
				Option string `json:"option"`
				Count  int    `json:"count"`
				Label  string `json:"label"`
				Tasks  []struct {
					Task   string `json:"task"`
					URL    string `json:"url"`
					Reason string `json:"reason"`
				} `json:"tasks"`
			} `json:"by_option"`
		} `json:"decisions"`
	}
	if err := json.Unmarshal([]byte(gotRaw), &parsed); err != nil {
		t.Fatalf("decode brief: %v\n%s", err, gotRaw)
	}
	if parsed.Rev != 15 || parsed.Project != "repo" || len(parsed.Tasks) != 4 || len(parsed.Mail) != 2 {
		t.Fatalf("existing brief fields broken: %+v", parsed)
	}
	if len(parsed.Decisions) != 3 {
		t.Fatalf("expected 3 decisions, got %d: %+v", len(parsed.Decisions), parsed.Decisions)
	}

	// 1st: question unblocking 2 tasks.
	d0 := parsed.Decisions[0]
	if d0.Key != "msg-10" || d0.Kind != "question" || d0.UnblocksCount != 2 || d0.UnblocksLabel != "Ждут 2 задачи" || len(d0.Unblocks) != 2 {
		t.Fatalf("decisions[0] = %+v, want msg-10 count=2 label='Ждут 2 задачи'", d0)
	}
	if d0.Unblocks[0].Task != "VRN-101" || !strings.HasSuffix(d0.Unblocks[0].URL, "/#task-101") || d0.Unblocks[0].Reason != "Ждёт выбора формата" {
		t.Fatalf("decisions[0].unblocks[0] = %+v", d0.Unblocks[0])
	}
	if d0.Unblocks[1].Task != "VRN-102" || !strings.HasSuffix(d0.Unblocks[1].URL, "/#task-102") || d0.Unblocks[1].Reason != "Зависит от контракта" {
		t.Fatalf("decisions[0].unblocks[1] = %+v", d0.Unblocks[1])
	}

	// 2nd: option-dependent question unblocking 1 task.
	d1 := parsed.Decisions[1]
	if d1.Key != "msg-11" || d1.UnblocksCount != 1 || d1.UnblocksLabel != "Ждёт 1 задача" || !d1.DependsOnOption || len(d1.ByOption) != 2 {
		t.Fatalf("decisions[1] = %+v, want msg-11 count=1 depends_on_option=true", d1)
	}
	if d1.ByOption[0].Option != "Redis" || d1.ByOption[0].Count != 1 || d1.ByOption[0].Label != "Ждёт 1 задача" || len(d1.ByOption[0].Tasks) != 1 || d1.ByOption[0].Tasks[0].Reason != "Подключит Redis" {
		t.Fatalf("decisions[1].by_option[0] = %+v", d1.ByOption[0])
	}
	if d1.ByOption[1].Option != "Memory" || d1.ByOption[1].Count != 0 || d1.ByOption[1].Label != "" || len(d1.ByOption[1].Tasks) != 0 {
		t.Fatalf("decisions[1].by_option[1] = %+v", d1.ByOption[1])
	}

	// 3rd: result review leading to merge_due (count 0) goes last despite higher ID 99.
	d2 := parsed.Decisions[2]
	if d2.Key != "review-99" || d2.Kind != "result" || d2.UnblocksCount != 0 || d2.UnblocksLabel != "" || len(d2.Unblocks) != 0 {
		t.Fatalf("decisions[2] = %+v, want review-99 count=0", d2)
	}
}
