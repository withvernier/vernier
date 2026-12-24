package deskcmd

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"vernier/internal/agentcli/deskclient"
)

const operatorStatusSnapshot = `{
	"project": "demo", "task_prefix": "DEMO",
	"data": {"rev": 41, "tasks": [
		{"id": "review-id", "number": 7, "kind": "work", "title": "Review me", "state": "results_due"},
		{"id": "wait-id", "number": 8, "kind": "work", "title": "In progress", "state": "results_due"},
		{"id": "past-id", "number": 9, "kind": "work", "title": "Retired", "state": "cancelled"}
	]}
}`

func TestOperatorStatusActionability(t *testing.T) {
	t.Run("groups and pagination", func(t *testing.T) {
		baseURL, got := runStatusActionabilityTest(t, false, "-1", func(w http.ResponseWriter, r *http.Request) {
			q := r.URL.Query()
			if q.Get("include_closed") != "true" || q.Get("limit") != "100" {
				t.Errorf("unexpected actionability query: %s", r.URL.RawQuery)
			}
			items := []object{}
			switch q.Get("offset") {
			case "0":
				items = append(items,
					object{"task_id": "past-id", "group": "past", "phase": "done"},
					object{"task_id": "wait-id", "group": "other", "phase": "running"},
				)
				for i := 0; i < 98; i++ {
					items = append(items, object{"task_id": fmt.Sprintf("past-%d", i), "group": "past", "phase": "done"})
				}
			case "100":
				items = append(items, object{"task_id": "review-id", "group": "mine", "phase": "review", "primary_part": "R2"})
			default:
				t.Errorf("unexpected page offset: %q", q.Get("offset"))
				http.NotFound(w, r)
				return
			}
			_ = json.NewEncoder(w).Encode(object{
				"items": items, "counts": object{"mine": 1, "other": 1, "past": 99}, "rev": 42,
			})
		})
		if !strings.HasPrefix(got, fmt.Sprintf("Vernier  %s/#inbox  (rev 42)\nПроект:      demo\n", baseURL)) {
			t.Fatalf("unexpected status header:\n%s", got)
		}
		want := fmt.Sprintf(
			"Ваше решение: 1\n  - DEMO-7 R2 [review] Review me  %[1]s/#task-7\n"+
				"Без вашего участия: 1\n  - DEMO-8 [running] In progress  %[1]s/#task-8\n"+
				"История: 99\n  - DEMO-9 [done] Retired  %[1]s/#task-9\n", baseURL)
		if !strings.Contains(got, want) || strings.Contains(got, "Задачи:") {
			t.Fatalf("unexpected grouped status:\n%s", got)
		}
	})

	t.Run("empty projection", func(t *testing.T) {
		_, got := runStatusActionabilityTest(t, false, "0", func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, `{"items":[],"counts":{"mine":0,"other":0,"past":0},"rev":41}`)
		})
		if !strings.HasSuffix(got, "Ваше решение: 0\nБез вашего участия: 0\nИстория: 0\n") {
			t.Fatalf("unexpected empty status:\n%s", got)
		}
	})

	for _, tc := range []struct {
		name    string
		handler http.HandlerFunc
	}{
		{"missing endpoint", http.NotFound},
		{"invalid response", func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, `{"unrecognized":"response"}`)
		}},
		{"revision changes between pages", func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("offset") == "0" {
				_, _ = io.WriteString(w, `{"items":[{"task_id":"review-id","group":"mine","phase":"review"}],"counts":{"mine":1,"other":1,"past":0},"rev":41}`)
				return
			}
			_, _ = io.WriteString(w, `{"items":[{"task_id":"wait-id","group":"other","phase":"running"}],"counts":{"mine":1,"other":1,"past":0},"rev":42}`)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, got := runStatusActionabilityTest(t, false, "0", tc.handler)
			if !strings.Contains(got, "Задачи:      2\n  - DEMO-7 [results_due] Review me") ||
				strings.Contains(got, "Ваше решение:") {
				t.Fatalf("unexpected snapshot fallback:\n%s", got)
			}
		})
	}

	t.Run("JSON snapshot", func(t *testing.T) {
		_, got := runStatusActionabilityTest(t, true, "0", func(w http.ResponseWriter, r *http.Request) {
			t.Error("--json requested the actionability endpoint")
			http.NotFound(w, r)
		})
		var payload struct {
			Rev      int64    `json:"rev"`
			Project  string   `json:"project"`
			Tasks    []object `json:"tasks"`
			Schedule object   `json:"schedule"`
		}
		if err := json.Unmarshal([]byte(got), &payload); err != nil {
			t.Fatal(err)
		}
		if payload.Rev != 41 || payload.Project != "demo" || len(payload.Tasks) != 2 ||
			payload.Tasks[0]["task"] != "DEMO-7" || payload.Schedule == nil {
			t.Fatalf("unexpected JSON snapshot:\n%s", got)
		}
	})
}

func runStatusActionabilityTest(t *testing.T, asJSON bool, closedLimit string, actionability http.HandlerFunc) (string, string) {
	t.Helper()
	t.Setenv("VRN_CONFIG_DIR", t.TempDir())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.Header.Get("X-VRN-Actor") != "operator" {
			t.Errorf("unexpected status request: %s %s (actor %q)", r.Method, r.URL, r.Header.Get("X-VRN-Actor"))
		}
		w.Header().Set(deskclient.HeaderProjectID, "demo")
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/p/demo/api/actionability":
			actionability(w, r)
		case "/p/demo/api/state":
			q := r.URL.Query()
			if q.Get("mode") != "summary" || q.Get("closed_limit") != closedLimit || q.Get("include_sources") != "false" {
				t.Errorf("unexpected state query: %s", r.URL.RawQuery)
			}
			_, _ = io.WriteString(w, operatorStatusSnapshot)
		default:
			t.Errorf("unexpected status path: %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	restore := deskclient.PushActiveTarget(deskclient.ActiveTarget{
		Server: srv.URL, ServerExplicit: true, Project: "demo", Token: "vrn_pat_test",
	})
	defer restore()
	var out bytes.Buffer
	if err := RunOperatorStatus(t.Context(), deskclient.DefaultPort, asJSON, &out); err != nil {
		t.Fatal(err)
	}
	return srv.URL + "/p/demo", out.String()
}
