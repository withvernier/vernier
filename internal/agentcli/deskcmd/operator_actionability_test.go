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
		baseURL, got := runStatusActionabilityTest(t, false, "1", operatorStatusSnapshot, func(w http.ResponseWriter, r *http.Request) {
			q := r.URL.Query()
			items := []object{}
			switch {
			case q.Get("group") == "past" && q.Get("limit") == "1":
				items = append(items, object{"task_id": "past-id", "group": "past", "phase": "done"})
			case q.Get("include_closed") == "false" && q.Get("limit") == "100" && q.Get("offset") == "0":
				items = append(items, object{"task_id": "wait-id", "group": "other", "phase": "running"})
				for i := 0; i < 99; i++ {
					items = append(items, object{"task_id": fmt.Sprintf("other-%d", i), "group": "other", "phase": "running"})
				}
			case q.Get("include_closed") == "false" && q.Get("limit") == "100" && q.Get("offset") == "100":
				items = append(items, object{"task_id": "review-id", "group": "mine", "phase": "review", "primary_part": "R2"})
			default:
				t.Errorf("unexpected actionability query: %s", r.URL.RawQuery)
				http.NotFound(w, r)
				return
			}
			_ = json.NewEncoder(w).Encode(object{
				"items": items, "counts": object{"mine": 1, "other": 100, "past": 1}, "rev": 42,
			})
		})
		if !strings.HasPrefix(got, fmt.Sprintf("Vernier  %s/#inbox  (rev 42)\nПроект:      demo\n", baseURL)) {
			t.Fatalf("unexpected status header:\n%s", got)
		}
		want := fmt.Sprintf("Ваше решение: 1\n  - DEMO-7 R2 [review] Review me  %[1]s/#task-7\n"+
			"Без вашего участия: 100\n  - DEMO-8 [running] In progress  %[1]s/#task-8\n", baseURL)
		wantHistory := fmt.Sprintf("  - other-98 [running]\nИстория: 1\n  - DEMO-9 [done] Retired  %s/#task-9\n", baseURL)
		if !strings.Contains(got, want) || !strings.HasSuffix(got, wantHistory) || strings.Contains(got, "Задачи:") {
			t.Fatalf("unexpected grouped status:\n%s", got)
		}
	})

	t.Run("empty projection", func(t *testing.T) {
		_, got := runStatusActionabilityTest(t, false, "0", operatorStatusSnapshot, func(w http.ResponseWriter, _ *http.Request) {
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
		{"revision changes before history", func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("group") == "past" {
				_, _ = io.WriteString(w, `{"items":[{"task_id":"past-id","group":"past","phase":"done"}],"counts":{"mine":0,"other":0,"past":1},"rev":42}`)
				return
			}
			_, _ = io.WriteString(w, `{"items":[],"counts":{"mine":0,"other":0,"past":1},"rev":41}`)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, got := runStatusActionabilityTest(t, false, "0", operatorStatusSnapshot, tc.handler)
			if !strings.Contains(got, "Задачи:      2\n  - DEMO-7 [results_due] Review me") ||
				strings.Contains(got, "Ваше решение:") {
				t.Fatalf("unexpected snapshot fallback:\n%s", got)
			}
		})
	}

	t.Run("JSON snapshot", func(t *testing.T) {
		_, got := runStatusActionabilityTest(t, true, "0", operatorStatusSnapshot, func(w http.ResponseWriter, r *http.Request) {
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

func TestOperatorStatusHistoryCap(t *testing.T) {
	const total = 1001
	var tasks []object
	items := make([]object, 0, 5)
	for i := total; i > total-5; i-- {
		id := fmt.Sprintf("past-%d", i)
		tasks = append(tasks, object{"id": id, "number": i, "title": fmt.Sprintf("Retired %d", i), "state": "cancelled"})
		items = append(items, object{"task_id": id, "group": "past", "phase": "done"})
	}
	snapshot, err := json.Marshal(object{
		"project": "demo", "task_prefix": "DEMO", "data": object{"rev": 42, "tasks": tasks},
	})
	if err != nil {
		t.Fatal(err)
	}
	baseURL, got := runStatusActionabilityTest(t, false, "5", string(snapshot), func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		var page []object
		switch {
		case q.Get("group") == "past" && q.Get("limit") == "5" && q.Get("offset") == "":
			page = items
		case q.Get("group") == "" && q.Get("include_closed") == "false" && q.Get("offset") == "0":
			page = []object{}
		default:
			t.Errorf("unexpected actionability query: %s", r.URL.RawQuery)
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(object{
			"items": page, "counts": object{"mine": 0, "other": 0, "past": total}, "rev": 42,
		})
	})
	var want strings.Builder
	fmt.Fprintf(&want, "Ваше решение: 0\nБез вашего участия: 0\nИстория: %d\n", total)
	for i := total; i > total-5; i-- {
		fmt.Fprintf(&want, "  - DEMO-%d [done] Retired %d  %s/#task-%d\n", i, i, baseURL, i)
	}
	if !strings.HasSuffix(got, want.String()) {
		t.Fatalf("unexpected history preview:\n%s", got)
	}
}

func runStatusActionabilityTest(t *testing.T, asJSON bool, closedLimit, snapshot string, actionability http.HandlerFunc) (string, string) {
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
			_, _ = io.WriteString(w, snapshot)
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
