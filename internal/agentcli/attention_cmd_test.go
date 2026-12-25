package agentcli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
)

type capturedAttentionRequest struct {
	method string
	path   string
	actor  string
	query  url.Values
	body   map[string]any
}

func startAttentionMockServer(t *testing.T) (*capturedAttentionRequest, string) {
	t.Helper()
	rec := &capturedAttentionRequest{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.method = r.Method
		rec.path = r.URL.Path
		rec.actor = r.Header.Get("X-VRN-Actor")
		rec.query = r.URL.Query()
		rec.body = nil
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodGet {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"task_id": "11111111-1111-1111-1111-111111111111",
				"entries": []map[string]any{{
					"id": 7, "source_letter_id": 1262,
					"source_uri":      "vernier://self/this/-/letters/1262",
					"status":          "waiting_worker",
					"assigned_run_id": 2097,
					"created_at":      "2026-12-25T20:20:00Z",
				}},
				"summary": map[string]any{
					"status":    "processing",
					"total":     1,
					"by_status": map[string]int{"waiting_worker": 1},
				},
			})
			return
		}
		_ = json.NewDecoder(r.Body).Decode(&rec.body)
		status := "completed"
		switch rec.body["outcome"] {
		case "answered":
			status = "replied"
		case "requires_replan", "blocked":
			status = "escalated"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"task_id":          "11111111-1111-1111-1111-111111111111",
			"attention_id":     7,
			"source_letter_id": 1262,
			"source_uri":       "vernier://self/this/-/letters/1262",
			"run_id":           rec.body["run_id"],
			"status":           status,
			"outcome":          rec.body["outcome"],
			"outcome_ref":      rec.body["outcome_ref"],
			"idempotent":       false,
			"rev":              11680,
		})
	}))
	t.Cleanup(srv.Close)
	return rec, strings.TrimPrefix(srv.URL, "http://127.0.0.1:")
}

func TestAttentionCLIListAndResolve(t *testing.T) {
	rec, port := startAttentionMockServer(t)
	t.Setenv("VRN_PORT", port)

	var out bytes.Buffer
	err := RunAgent(t.Context(), "vrn", []string{
		"agent", "attention", "list", "vrn-1209", "-run", "2097", "-status", "waiting_worker",
	}, strings.NewReader(""), &out)
	if err != nil {
		t.Fatalf("attention list failed: %v", err)
	}
	if rec.method != http.MethodGet || rec.path != "/api/tasks/VRN-1209/attention" || rec.actor != "agent" {
		t.Fatalf("unexpected list request: %s %s actor=%q", rec.method, rec.path, rec.actor)
	}
	if rec.query.Get("run_id") != "2097" || rec.query.Get("status") != "waiting_worker" {
		t.Fatalf("unexpected list query: %s", rec.query.Encode())
	}
	if !strings.Contains(out.String(), `"assigned_run_id":2097`) {
		t.Fatalf("unexpected list output: %s", out.String())
	}

	out.Reset()
	err = RunAgent(t.Context(), "vrn", []string{"agent", "attention", "list", "-task", "VRN-1209"}, strings.NewReader(""), &out)
	if err != nil {
		t.Fatalf("attention list -task failed: %v", err)
	}
	if rec.path != "/api/tasks/VRN-1209/attention" || rec.query.Encode() != "" {
		t.Fatalf("unexpected list -task request: %s?%s", rec.path, rec.query.Encode())
	}

	cases := []struct {
		name       string
		args       []string
		stdin      string
		wantPath   string
		wantFields map[string]any
	}{
		{
			name:     "answered with ref",
			args:     []string{"agent", "attention", "resolve", "VRN-1209", "-id", "7", "-run", "2097", "-outcome", "answered", "-ref", "vernier://self/this/-/letters/1263"},
			wantPath: "/api/tasks/VRN-1209/attention/7/resolve",
			wantFields: map[string]any{
				"run_id": float64(2097), "outcome": "answered", "outcome_ref": "vernier://self/this/-/letters/1263",
			},
		},
		{
			name:     "incorporated with stdin body",
			args:     []string{"agent", "attention", "resolve", "VRN-1209", "-id", "8", "-run", "2097", "-outcome", "incorporated", "-body", "-"},
			stdin:    "Учтено в реализации CLI\n",
			wantPath: "/api/tasks/VRN-1209/attention/8/resolve",
			wantFields: map[string]any{
				"run_id": float64(2097), "outcome": "incorporated", "body": "Учтено в реализации CLI",
			},
		},
		{
			name:     "needs_clarification with reason",
			args:     []string{"agent", "attention", "resolve", "VRN-1209", "-id", "9", "-run", "2097", "-outcome", "needs_clarification", "-reason", "Нужно уточнить формат ошибки"},
			wantPath: "/api/tasks/VRN-1209/attention/9/resolve",
			wantFields: map[string]any{
				"run_id": float64(2097), "outcome": "needs_clarification", "reason": "Нужно уточнить формат ошибки",
			},
		},
		{
			name:     "requires_replan with aliases",
			args:     []string{"agent", "attention", "resolve", "-task", "VRN-1209", "-attention-id", "10", "-run", "2097", "-outcome", "requires_replan", "-outcome-ref", "vernier://self/this/-/letters/1264", "-reason", "Требуется расширение scope"},
			wantPath: "/api/tasks/VRN-1209/attention/10/resolve",
			wantFields: map[string]any{
				"run_id": float64(2097), "outcome": "requires_replan", "outcome_ref": "vernier://self/this/-/letters/1264", "reason": "Требуется расширение scope",
			},
		},
		{
			name:     "blocked with reason",
			args:     []string{"agent", "attention", "resolve", "VRN-1209", "-id", "11", "-run", "2097", "-outcome", "blocked", "-reason", "Заблокировано внешним контрактом"},
			wantPath: "/api/tasks/VRN-1209/attention/11/resolve",
			wantFields: map[string]any{
				"run_id": float64(2097), "outcome": "blocked", "reason": "Заблокировано внешним контрактом",
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out.Reset()
			if err := RunAgent(t.Context(), "vrn", tc.args, strings.NewReader(tc.stdin), &out); err != nil {
				t.Fatalf("resolve failed: %v", err)
			}
			if rec.method != http.MethodPost || rec.path != tc.wantPath || rec.actor != "agent" {
				t.Fatalf("unexpected request: %s %s actor=%q", rec.method, rec.path, rec.actor)
			}
			for k, want := range tc.wantFields {
				if rec.body[k] != want {
					t.Fatalf("body[%q] = %#v, want %#v (full=%#v)", k, rec.body[k], want, rec.body)
				}
			}
		})
	}
}

func TestAttentionCLIValidationBeforeHTTP(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()
	t.Setenv("VRN_PORT", strings.TrimPrefix(srv.URL, "http://127.0.0.1:"))

	cases := [][]string{
		{"agent", "attention", "list"},
		{"agent", "attention", "list", "BADKEY"},
		{"agent", "attention", "list", "VRN-1209", "-task", "VRN-1210"},
		{"agent", "attention", "list", "VRN-1209", "-run", "-1"},
		{"agent", "attention", "list", "VRN-1209", "-status", "unknown_status"},
		{"agent", "attention", "resolve"},
		{"agent", "attention", "resolve", "VRN-1209", "-run", "2097", "-outcome", "answered", "-body", "ok"},
		{"agent", "attention", "resolve", "VRN-1209", "-id", "7", "-outcome", "answered", "-body", "ok"},
		{"agent", "attention", "resolve", "VRN-1209", "-id", "7", "-run", "2097", "-outcome", "bogus", "-body", "ok"},
		{"agent", "attention", "resolve", "VRN-1209", "-id", "7", "-run", "2097", "-outcome", "answered"},
		{"agent", "attention", "resolve", "VRN-1209", "-id", "7", "-run", "2097", "-outcome", "incorporated"},
		{"agent", "attention", "resolve", "VRN-1209", "-id", "7", "-run", "2097", "-outcome", "needs_clarification"},
		{"agent", "attention", "resolve", "VRN-1209", "-id", "7", "-run", "2097", "-outcome", "requires_replan"},
		{"agent", "attention", "resolve", "VRN-1209", "-id", "7", "-run", "2097", "-outcome", "blocked", "-ref", "vernier://self/this/-/letters/1"},
	}

	for _, args := range cases {
		var out bytes.Buffer
		if err := RunAgent(t.Context(), "vrn", args, strings.NewReader(""), &out); err == nil {
			t.Errorf("expected validation error for args %v", args)
		}
		if out.Len() != 0 {
			t.Errorf("expected empty stdout on validation error for %v, got %q", args, out.String())
		}
	}
	if hits.Load() != 0 {
		t.Fatalf("expected 0 HTTP requests on validation errors, got %d", hits.Load())
	}
}

func TestAttentionCLIErrorPropagationAndHelp(t *testing.T) {
	statusCodes := []struct {
		code   int
		detail string
	}{
		{http.StatusForbidden, "чужой run_id не может закрыть обязательство"},
		{http.StatusConflict, "запуск завершён или запись уже закрыта другим исходом"},
		{http.StatusNotFound, "обязательство task_attention не найдено"},
	}

	for _, tc := range statusCodes {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(tc.code)
			_ = json.NewEncoder(w).Encode(map[string]any{"title": "Error", "detail": tc.detail})
		}))
		t.Setenv("VRN_PORT", strings.TrimPrefix(srv.URL, "http://127.0.0.1:"))

		var out bytes.Buffer
		err := RunAgent(t.Context(), "vrn", []string{
			"agent", "attention", "resolve", "VRN-1209", "-id", "7", "-run", "2097", "-outcome", "blocked", "-reason", "fail",
		}, strings.NewReader(""), &out)
		srv.Close()
		if err == nil || !strings.Contains(err.Error(), tc.detail) {
			t.Fatalf("status %d: expected detail %q, got %v", tc.code, tc.detail, err)
		}
	}

	for _, helpArgs := range [][]string{
		{"agent", "attention", "-h"},
		{"agent", "attention", "list", "-h"},
		{"agent", "attention", "resolve", "-h"},
	} {
		var out bytes.Buffer
		if err := RunAgent(t.Context(), "vrn", helpArgs, strings.NewReader(""), &out); err != nil {
			t.Fatalf("%v failed: %v", helpArgs, err)
		}
		if strings.TrimSpace(out.String()) == "" {
			t.Fatalf("%v produced empty help output", helpArgs)
		}
	}
}
