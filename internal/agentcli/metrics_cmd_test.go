package agentcli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func runMetricsCLI(t *testing.T, opt, snapshot string, args ...string) (string, error) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.Header.Get("X-VRN-Actor") != "agent" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(403)
			return
		}
		switch r.URL.Path {
		case "/api/metrics/optimization":
			if opt == "" {
				t.Error("unexpected request for invalid window")
			}
			want := "window=7d"
			if len(args) == 2 {
				want = "window=" + args[1]
			}
			if r.URL.RawQuery != want {
				t.Errorf("window query %s, expected %s", r.URL.RawQuery, want)
			}
			fmt.Fprint(w, opt)
		case "/api/state":
			if snapshot == "" {
				t.Error("unexpected state request")
			}
			fmt.Fprint(w, snapshot)
		default:
			t.Errorf("unexpected route %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	port := strings.TrimPrefix(srv.URL, "http://127.0.0.1:")
	var out bytes.Buffer
	cmd := append([]string{"agent", "-port", port, "metrics"}, args...)
	err := RunAgent(t.Context(), "vrn", cmd, strings.NewReader(""), &out)
	return out.String(), err
}

func TestMetricsWindowAndAttribution(t *testing.T) {
	const optimization = `{
	  "window":"24h","from":"2026-01-02T00:00:00Z","to":"2026-01-03T00:00:00Z",
	  "cycle_time":{"human":{"samples":12,"avg_ms":902}},
	  "first_pass_yield":{"total_parts_decided":25,"first_pass_approved":23,"first_pass_yield_pct":92},
	  "top_friction":[{"target":"SECRET"}],
	  "runner_economics":[
	    {"runner_profile":"codex","runs":8,"cost_usd":2.5,"tokens_in":700,"extra":"SECRET"},
	    {"runner_profile":"agent-2","runs":2},
	    {"runner_profile":"token=SECRET","runs":1,"cost_usd":0,"cost_status":"SECRET"}
	  ]}`
	const snapshot = `{"project":"a","data":{"rev":12,"tasks":[
	  {"repo":"a","id":"a1","history":[
	    {"id":7,"plan":2,"key":"R1","at":"2026-01-02T09:00:00Z"},
	    {"id":6,"plan":1,"key":"R1","at":"2026-01-02T05:00:00Z","decision":"approve","when":"2026-01-02T06:00:00Z"},
	    {"id":5,"plan":1,"key":"R2","at":"2026-01-02T00:00:00Z","decision":"return","when":"2026-01-04T00:00:00Z"},
	    {"id":4,"plan":1,"key":"R1","at":"2026-01-02T04:00:00Z","decision":"approve","when":"2026-01-02T04:10:00Z"},
	    {"id":3,"plan":1,"key":"R1","at":"2026-01-01T22:00:00Z","decision":"return","when":"2026-01-02T03:01:00+03:00","reason":"SECRET"},
	    {"id":2,"plan":1,"at":"2026-01-02T01:00:00Z","decision":"return","when":"2026-01-02T01:01:00Z"}
	  ]},
	  {"repo":"a","id":"a2","history":[{"id":10,"plan":1,"key":"R1","at":"invalid","decision":"return"}]},
	  {"repo":"b","id":"b1","history":[{"id":11,"plan":1,"key":"R1","at":"2026-01-02T00:00:00Z"}]}
	],"letters":[
	  {"task":"a1","body":"SECRET","answer":"SECRET","answered_at":"2026-01-02T01:00:00Z","answered_by":"operator"},
	  {"task":"a1","answered_at":"2026-01-02T02:00:00Z","answered_by":"coordinator:chief"},
	  {"task":"a1","answered_at":"2026-01-02T03:00:00Z"},
	  {"task":"a1","answered_at":"2026-01-01T03:00:00Z","answered_by":"operator"},
	  {"task":"a1","private":true,"answered_at":"2026-01-02T01:00:00Z","answered_by":"operator"},
	  {"task":"b1","answered_at":"2026-01-02T01:00:00Z","answered_by":"operator"}
	]}}`
	raw, err := runMetricsCLI(t, optimization, snapshot, "-window", "24h")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(raw, "SECRET") {
		t.Fatal("unexpected sensitive field in metrics")
	}
	var result struct {
		History      map[string]any `json:"project_history"`
		Human        map[string]any `json:"human_interventions"`
		Optimization struct {
			Profiles []metricsProfile        `json:"runner_economics"`
			Phases   map[string]metricsPhase `json:"cycle_time"`
		}
	}
	if err := json.Unmarshal([]byte(raw), &result); err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]int{"tasks_scanned": 2, "submissions": 4, "resubmissions": 2, "approvals": 2, "returns": 1,
		"distinct_approved_parts": 1, "distinct_submitted_parts": 3,
		"undated_submissions_excluded": 1, "undated_decisions_excluded": 1,
	} {
		if result.History[key] != float64(want) {
			t.Errorf("%s: got %v, want %d", key, result.History[key], want)
		}
	}
	for key, want := range map[string]any{"confirmed_operator_answers": 1.0, "coordinator_answers": 1.0, "unattributed_answers": 1.0, "review_attribution": "unavailable", "human_review_decisions": nil, "total": nil} {
		if got, ok := result.Human[key]; !ok || got != want {
			t.Errorf("%s: got %v, want %v", key, got, want)
		}
	}
	profiles := result.Optimization.Profiles
	if len(profiles) != 3 || profiles[0].Profile != "codex" || profiles[0].Cost == nil || *profiles[0].Cost != 2.5 || profiles[1].Cost != nil || profiles[2].Profile != "[redacted]" {
		t.Fatalf("wrong profile coverage: %+v", profiles)
	}
	if profiles[0].CostStatus != "reported" || profiles[1].CostStatus != "unknown" || profiles[2].CostStatus != "zero_or_unreported" {
		t.Errorf("missing cost attribution: %+v", profiles)
	}
	if result.Optimization.Phases["review_wait"].Avg != 902 || !strings.Contains(raw, `"task_cost_usd":null`) || !strings.Contains(raw, `"first_pass_yield_pct":92`) {
		t.Errorf("incorrect optimization summary: %s", raw)
	}
}

func TestMetricsRejectsInvalidWindow(t *testing.T) {
	for _, window := range []string{"0h", "366d", "8761h", "24h&x=1", "-1h", "00d"} {
		if got, err := runMetricsCLI(t, "", "", "-window", window); err == nil || got != "" {
			t.Errorf("accepted %q", window)
		}
	}
}

func TestMetricsWindowAndMissingData(t *testing.T) {
	const snap = `{"project":"a","data":{"rev":12,"tasks":[],"letters":[]}}`
	const opt = `{"window":"7d","from":"2026-01-02T00:00:00Z","to":"2026-01-09T00:00:00Z"}`
	for _, args := range [][]string{nil, {"-window", "all"}} {
		data := opt
		if len(args) > 0 {
			data = strings.ReplaceAll(opt, "7d", "all")
		}
		raw, err := runMetricsCLI(t, data, snap, args...)
		if err != nil || !strings.Contains(raw, `"runner_economics":null`) || !strings.Contains(raw, `"task_cost_usd":null`) {
			t.Fatalf("expected unknown costs, got %q %v", raw, err)
		}
	}
	for _, input := range [][2]string{{"{}", ""}, {strings.ReplaceAll(opt, "7d", "24h"), ""}, {opt, "{}"}} {
		if raw, err := runMetricsCLI(t, input[0], input[1]); err == nil || raw != "" {
			t.Fatalf("invalid response produced metrics: %q", raw)
		}
	}
}
