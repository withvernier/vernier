package agentcli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"vernier/internal/agentcli/deskclient"
)

func testServerPort(t *testing.T, srv *httptest.Server) int {
	t.Helper()
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatalf("parse server url: %v", err)
	}
	p, err := strconv.Atoi(u.Port())
	if err != nil {
		t.Fatalf("parse server port: %v", err)
	}
	return p
}

func TestRunOperatorCloseSingleAndBatch(t *testing.T) {
	var mu sync.Mutex
	rev := int64(10)
	type recordedAction struct {
		Actor        string
		Action       string
		Rev          int64
		Task         string
		Status       string
		SupersededBy string
		Reason       string
	}
	var actions []recordedAction

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.Header.Get("X-VRN-Desk") != "1" {
			http.Error(w, "missing header", http.StatusForbidden)
			return
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/state":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"project": "demo",
				"data": map[string]any{
					"rev": rev,
					"tasks": []map[string]any{
						{"id": "uuid-162", "number": 162, "kind": "work", "title": "Дубль 1", "state": "needs_plan"},
						{"id": "uuid-163", "number": 163, "kind": "work", "title": "Дубль 2", "state": "needs_plan"},
						{"id": "uuid-216", "number": 216, "kind": "work", "title": "Основная", "state": "results_due"},
					},
					"letters": []any{},
					"sources": []any{},
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/action":
			var body struct {
				Action       string `json:"action"`
				Rev          int64  `json:"rev"`
				Task         string `json:"task"`
				Status       string `json:"status"`
				SupersededBy string `json:"superseded_by"`
				Reason       string `json:"reason"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			if body.Rev != rev {
				w.Header().Set("Content-Type", "application/problem+json")
				w.WriteHeader(http.StatusConflict)
				_ = json.NewEncoder(w).Encode(map[string]any{"detail": "stale rev"})
				return
			}
			actions = append(actions, recordedAction{
				Actor:        r.Header.Get("X-VRN-Actor"),
				Action:       body.Action,
				Rev:          body.Rev,
				Task:         body.Task,
				Status:       body.Status,
				SupersededBy: body.SupersededBy,
				Reason:       body.Reason,
			})
			rev++
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"task": body.Task, "letter": 42})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	port := testServerPort(t, srv)

	// 1. Single task close with -by (status defaults to superseded).
	assertSingleAndBatchCloseResults(t, port)

	mu.Lock()
	defer mu.Unlock()
	if len(actions) != 3 {
		t.Fatalf("expected 3 recorded close_task calls, got %d (%+v)", len(actions), actions)
	}
	for i, a := range actions {
		if a.Actor != "operator" {
			t.Fatalf("call %d: expected actor=operator, got %q", i, a.Actor)
		}
		if a.Action != "close_task" {
			t.Fatalf("call %d: expected action=close_task, got %q", i, a.Action)
		}
		if a.Rev != int64(10+i) {
			t.Fatalf("call %d: expected fresh rev=%d, got %d", i, 10+i, a.Rev)
		}
	}
	if actions[0].Task != "uuid-162" || actions[0].Status != "superseded" || actions[0].SupersededBy != "VRN-216" {
		t.Fatalf("unexpected call 0: %+v", actions[0])
	}
	if actions[1].Task != "uuid-162" || actions[2].Task != "uuid-163" || actions[2].Status != "cancelled" {
		t.Fatalf("unexpected batch calls: %+v %+v", actions[1], actions[2])
	}
}

func assertSingleAndBatchCloseResults(t *testing.T, port int) {
	t.Helper()
	var out bytes.Buffer
	if err := RunOperatorClose(t.Context(), port, []string{"-by", "VRN-216", "-reason", "Объединено с основной", "VRN-162"}, &out); err != nil {
		t.Fatalf("single RunOperatorClose failed: %v", err)
	}
	var singleRes struct {
		OK           bool     `json:"ok"`
		Closed       []string `json:"closed"`
		Status       string   `json:"status"`
		SupersededBy string   `json:"superseded_by"`
		Reason       string   `json:"reason"`
	}
	if err := json.Unmarshal(out.Bytes(), &singleRes); err != nil {
		t.Fatalf("decode single output: %v (raw=%s)", err, out.String())
	}
	if !singleRes.OK || !slices.Equal(singleRes.Closed, []string{"VRN-162"}) || singleRes.Status != "superseded" || singleRes.SupersededBy != "VRN-216" || singleRes.Reason != "Объединено с основной" {
		t.Fatalf("unexpected single result: %+v", singleRes)
	}

	// 2. Batch close with flags after task keys and explicit -status cancelled.
	out.Reset()
	if err := RunOperatorClose(t.Context(), port, []string{"VRN-162", "VRN-163", "-status", "cancelled", "-reason", "Пакетная очистка"}, &out); err != nil {
		t.Fatalf("batch RunOperatorClose failed: %v", err)
	}
	var batchRes struct {
		OK           bool     `json:"ok"`
		Closed       []string `json:"closed"`
		Status       string   `json:"status"`
		SupersededBy string   `json:"superseded_by"`
		Reason       string   `json:"reason"`
	}
	if err := json.Unmarshal(out.Bytes(), &batchRes); err != nil {
		t.Fatalf("decode batch output: %v (raw=%s)", err, out.String())
	}
	if !batchRes.OK || !slices.Equal(batchRes.Closed, []string{"VRN-162", "VRN-163"}) || batchRes.Status != "cancelled" || batchRes.SupersededBy != "" || batchRes.Reason != "Пакетная очистка" {
		t.Fatalf("unexpected batch result: %+v", batchRes)
	}
}

func TestRunOperatorCloseValidationErrors(t *testing.T) {
	var out bytes.Buffer
	cases := [][]string{
		{},
		{"-status", "invalid", "VRN-162"},
		{"-by", "bad-key", "VRN-162"},
		{"-by", "VRN-162", "VRN-162"},
		{"NOT-A-TASK"},
	}
	for _, args := range cases {
		out.Reset()
		if err := RunOperatorClose(t.Context(), 8791, args, &out); err == nil {
			t.Fatalf("expected validation error for args %v", args)
		}
	}

	// Server 400 problem+json detail is surfaced cleanly.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/state":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"project": "demo",
				"data": map[string]any{
					"rev":     3,
					"tasks":   []map[string]any{{"id": "uuid-162", "number": 162, "kind": "work", "title": "Активная", "state": "results_due"}},
					"letters": []any{},
					"sources": []any{},
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/action":
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{"detail": "Нельзя закрыть задачу с активным запуском."})
		}
	}))
	defer srv.Close()
	out.Reset()
	err := RunOperatorClose(t.Context(), testServerPort(t, srv), []string{"VRN-162"}, &out)
	if err == nil || !strings.Contains(err.Error(), "активным запуском") {
		t.Fatalf("expected server refusal detail, got %v", err)
	}
}

func TestBriefAndScheduleExcludeClosedTasks(t *testing.T) {
	c := local(8791)
	var s state
	s.Project = "demo"
	s.Data.Rev = 5
	s.Data.Tasks = []task{
		{ID: "t-open", Number: 201, Kind: "work", Title: "Открытая задача", State: "needs_plan"},
		{ID: "t-done", Number: 202, Kind: "work", Title: "Завершённая задача", State: "evidence_complete"},
		{ID: "t-cancel", Number: 203, Kind: "work", Title: "Отменённая задача", State: "cancelled", ClosedStatus: "cancelled", ClosedReason: "Не нужна"},
		{ID: "t-dup", Number: 204, Kind: "work", Title: "Дубликат задачи", State: "superseded", ClosedStatus: "superseded", SupersededBy: "VRN-201"},
		{ID: "t-grp", Number: 205, Kind: "group", Title: "Группа"},
	}

	brief := c.brief(s)
	tasksRaw, ok := brief["tasks"].([]object)
	if !ok {
		t.Fatalf("expected tasks slice in brief, got %T", brief["tasks"])
	}
	if len(tasksRaw) != 1 || tasksRaw[0]["task"] != "VRN-201" {
		t.Fatalf("expected only VRN-201 in brief open tasks, got %+v", tasksRaw)
	}

	sched := buildSchedule(s, "")
	if len(sched.Compatible) != 0 || len(sched.Waiting) != 0 || len(sched.Active) != 0 {
		t.Fatalf("expected closed tasks excluded from schedule, got %+v", sched)
	}

	// show() still preserves closed metadata when inspecting a closed task directly.
	shown := c.show(s, s.Data.Tasks[3])
	if shown["state"] != "superseded" || shown["superseded_by"] != "VRN-201" || shown["closed_status"] != "superseded" {
		t.Fatalf("expected closed metadata in show(), got %+v", shown)
	}
}

func TestRunOperatorStatusHumanAndJSON(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/state" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("X-VRN-Actor") != "operator" {
			t.Errorf("expected operator actor header, got %q", r.Header.Get("X-VRN-Actor"))
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"project": "vernier",
			"data": map[string]any{
				"rev": 55,
				"tasks": []map[string]any{
					{
						"id":     "u-267",
						"number": 267,
						"kind":   "work",
						"title":  "Улучшить CLI",
						"state":  "results_due",
						"plan":   1,
						"repo":   "main-repo",
						"branch": "main",
						"parts": []map[string]any{
							{"key": "R1", "state": "missing", "paths": []string{"cmd/vrn/main.go"}},
						},
						"runs": []map[string]any{
							{"id": 232, "plan": 1, "part": "R1", "holder": "agy-267", "branch": "feat/ctx-267", "root": "/tmp/wt-267"},
						},
					},
				},
				"letters": []map[string]any{
					{"id": 328, "private": false, "status": "pending", "title": "Новое предложение"},
				},
			},
			"merges": []map[string]any{
				{
					"repo":      "main-repo",
					"source":    "feat/ctx-266",
					"target":    "main",
					"mergeMode": "three_way",
					"sha":       "abc1234",
					"tasks":     []string{"VRN-266"},
				},
			},
			"repos": map[string]any{},
		})
	}))
	defer srv.Close()
	port := testServerPort(t, srv)

	// 1. Human-readable status shows tasks, active runs, decisions, and merges without <nil>.
	var human bytes.Buffer
	if err := RunOperatorStatus(t.Context(), port, false, &human); err != nil {
		t.Fatalf("RunOperatorStatus human failed: %v", err)
	}
	got := human.String()
	if strings.Contains(got, "<nil>") {
		t.Fatalf("vrn status output must not contain <nil>:\n%s", got)
	}
	for _, want := range []string{
		"(rev 55)",
		"Проект:      vernier",
		"Задачи:      1",
		"VRN-267 [results_due] Улучшить CLI",
		"#task-267",
		"В работе:    1",
		"holder=agy-267",
		"branch=feat/ctx-267",
		"Решения:     1",
		"msg-328",
		"К слиянию:   1",
		"feat/ctx-266 → main [three_way]",
		"[VRN-266]",
		"#git-abc1234",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("vrn status missing %q:\n%s", want, got)
		}
	}

	// 2. JSON mode keeps the full brief payload intact.
	var rawJSON bytes.Buffer
	if err := RunOperatorStatus(t.Context(), port, true, &rawJSON); err != nil {
		t.Fatalf("RunOperatorStatus --json failed: %v", err)
	}
	var parsed map[string]any
	if err := json.Unmarshal(rawJSON.Bytes(), &parsed); err != nil {
		t.Fatalf("decode status --json: %v (raw=%s)", err, rawJSON.String())
	}
	if parsed["project"] != "vernier" || parsed["rev"] != float64(55) {
		t.Fatalf("unexpected status --json payload: %+v", parsed)
	}
}

func TestOperatorClientSendsBearerToken(t *testing.T) {
	dataDir := t.TempDir()
	wantVal := strings.Repeat("v", 48)
	if err := os.WriteFile(filepath.Join(dataDir, "operator.token"), []byte(wantVal+"\n"), 0600); err != nil {
		t.Fatalf("write operator file: %v", err)
	}
	t.Setenv("VRN_OPERATOR_TOKEN", "")
	t.Setenv("VRN_DATA_DIR", dataDir)

	var seenAuth []string
	var seenActor []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenAuth = append(seenAuth, r.Header.Get("Authorization"))
		seenActor = append(seenActor, r.Header.Get("X-VRN-Actor"))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"project":"vernier","data":{"rev":1}}`))
	}))
	defer srv.Close()

	port := testServerPort(t, srv)
	op := localWithActor(port, "operator")
	if _, err := op.read(t.Context()); err != nil {
		t.Fatalf("operator read failed: %v", err)
	}
	ag := local(port)
	if _, err := ag.read(t.Context()); err != nil {
		t.Fatalf("agent read failed: %v", err)
	}

	if len(seenAuth) != 2 || seenAuth[0] != "Bearer "+wantVal || seenActor[0] != "operator" {
		t.Fatalf("expected operator Bearer header, got auth=%v actor=%v", seenAuth, seenActor)
	}
	if seenAuth[1] != "" || seenActor[1] != "agent" {
		t.Fatalf("agent client must not send operator Bearer header, got auth=%v actor=%v", seenAuth, seenActor)
	}
}

func TestRunOperatorStatusUsesRemoteEffectiveBaseURL(t *testing.T) {
	t.Setenv("VRN_CONFIG_DIR", t.TempDir())
	t.Setenv("VRN_SERVER_URL", "")
	t.Setenv("VRN_PROJECT", "")
	t.Setenv("VRN_TOKEN", "")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/p/demo-proj/api/state" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set(deskclient.HeaderProjectID, "demo-proj")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"project": "demo-proj",
			"data": map[string]any{
				"rev": 77,
				"tasks": []map[string]any{
					{"id": "u-947", "number": 947, "kind": "work", "title": "Remote status URL", "state": "results_due", "plan": 2},
				},
				"letters": []map[string]any{},
			},
			"merges": []map[string]any{},
			"repos":  map[string]any{},
		})
	}))
	defer srv.Close()

	restore := deskclient.PushActiveTarget(deskclient.ActiveTarget{
		Server:         srv.URL,
		ServerExplicit: true,
		Project:        "demo-proj",
		Token:          "vrn_pat_remote",
	})
	defer restore()

	var human bytes.Buffer
	if err := RunOperatorStatus(t.Context(), deskclient.DefaultPort, false, &human); err != nil {
		t.Fatalf("RunOperatorStatus remote failed: %v", err)
	}
	got := human.String()
	wantInbox := srv.URL + "/p/demo-proj/#inbox"
	wantTask := srv.URL + "/p/demo-proj/#task-947"
	if !strings.Contains(got, wantInbox) || !strings.Contains(got, wantTask) {
		t.Fatalf("remote status missing expected URLs (%q, %q):\n%s", wantInbox, wantTask, got)
	}
	if strings.Contains(got, "http://127.0.0.1:8791") {
		t.Fatalf("remote status must not print hardcoded loopback URL:\n%s", got)
	}
}
