package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestAskAndProgressPartBinding(t *testing.T) {
	for _, tc := range []struct {
		name, line, action, wantPart string
	}{
		{"ask with part", "ask VRN-102 -rev 12 -part R1 -title Rounding -body Choose -option A -option B", "ask", "R1"},
		{"progress with part", "progress VRN-102 -rev 12 -part R1 -body Checked", "receive", "R1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var posted atomic.Int32
			port := fixture(t, func(w http.ResponseWriter, r *http.Request) {
				posted.Add(1)
				var cmd object
				if err := json.NewDecoder(r.Body).Decode(&cmd); err != nil {
					t.Errorf("decode: %v", err)
				}
				if cmd["action"] != tc.action || cmd["part"] != tc.wantPart || cmd["task"] != "u" {
					t.Errorf("unexpected payload: %+v", cmd)
				}
				fmt.Fprint(w, `{"letter":77,"task":"u"}`)
			})
			got, err := invoke(port, tc.line)
			if err != nil || !strings.Contains(got, "#msg-77") || posted.Load() != 1 {
				t.Fatalf("got=%s err=%v posted=%d", got, err, posted.Load())
			}
		})
	}

	// Reject invalid part or combining -part with -reply before sending any POST.
	port := fixture(t, nil)
	for _, bad := range []string{
		"ask VRN-102 -rev 12 -part R9 -title t -body b -option A -option B",
		"ask VRN-102 -rev 12 -part bad -title t -body b -option A -option B",
		"ask VRN-103 -rev 12 -part R1 -title t -body b -option A -option B",
		"progress VRN-102 -rev 12 -part R9 -body b",
		"progress VRN-102 -rev 12 -part R1 -reply 22 -body b",
	} {
		if got, err := invoke(port, bad); err == nil || got != "" {
			t.Fatalf("%q: expected rejection, got %q %v", bad, got, err)
		}
	}
}

func TestContextAndThreadCriterionStatusAndPrivacy(t *testing.T) {
	var s state
	if err := json.Unmarshal([]byte(sample), &s); err != nil {
		t.Fatal(err)
	}
	t0 := &s.Data.Tasks[0]
	t0.Plan = 1
	t0.Request = 1
	t0.Parts = []part{
		{Key: "R1", Version: 1, Text: "CSV export", State: "accepted"},
		{Key: "R2", Version: 1, Text: "Excel rounding 2 decimals", State: "missing"},
	}
	s.Data.Letters = []letter{
		// Private thread with criterion binding must never leak.
		{
			ID: 10, Task: "u", Thread: "priv-thread", Private: new(true), Status: "linked",
			Title: "Private Excel", Body: "secret private body", Sender: "Dev",
			Criterion: &letterCriterion{Part: "R2", Plan: 1, PlanRequest: 1, Version: 1, CurrentVersion: 1, CurrentPlan: 1, Status: "current"},
		},
		{
			ID: 11, Parent: 10, Task: "u", Thread: "priv-thread", Private: new(true), Status: "linked",
			Title: "Re: Private Excel", Body: "secret private reply", Sender: "Lead",
			Criterion: &letterCriterion{Part: "R2", Plan: 1, PlanRequest: 1, Version: 1, CurrentVersion: 1, CurrentPlan: 1, Status: "current"},
		},
		// Public R1 (CSV) reply bound to plan v1.
		{
			ID: 20, Task: "u", Thread: "csv-thread", Private: new(false), Status: "linked",
			Title: "CSV delimiter", Body: "Use comma", Sender: "Dev",
			Criterion: &letterCriterion{Part: "R1", Plan: 1, PlanRequest: 1, Version: 1, CurrentVersion: 1, CurrentPlan: 1, Status: "current"},
		},
		// Public R2 (Excel) reply bound to plan v1 (parent 10 is private so parent must not leak).
		{
			ID: 30, Parent: 10, Task: "u", Thread: "excel-thread", Private: new(false), Status: "linked",
			Title: "Excel rounding", Body: "Round half up to 2 decimals", Sender: "Dev",
			Criterion: &letterCriterion{Part: "R2", Plan: 1, PlanRequest: 1, Version: 1, CurrentVersion: 1, CurrentPlan: 1, Status: "current"},
		},
		// Legacy task message without criterion binding.
		{
			ID: 40, Task: "u", Thread: "excel-thread", Parent: 30, Private: new(false), Status: "linked",
			Title: "Legacy note", Body: "Older note without binding", Sender: "Dev",
		},
		// Non-task pending proposal should not fabricate criterion status.
		{
			ID: 50, Thread: "proposal-thread", Private: new(false), Status: "pending",
			Title: "Unlinked proposal", Body: "Idea", Sender: "PM",
		},
	}

	var snapshot atomic.Value
	raw1, _ := json.Marshal(s)
	snapshot.Store(string(raw1))

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" && r.URL.Path == "/api/state" {
			io.WriteString(w, snapshot.Load().(string))
			return
		}
		w.WriteHeader(404)
	}))
	defer srv.Close()
	port := strings.TrimPrefix(srv.URL, "http://127.0.0.1:")

	// Initial context (plan v1): CSV and Excel are current, legacy is unknown, private is excluded.
	ctx1 := readContext(t, port, "VRN-102")
	b1, _ := json.Marshal(ctx1)
	if strings.Contains(string(b1), "secret") || strings.Contains(string(b1), `"parent":10`) || strings.Contains(string(b1), "#msg-10") || strings.Contains(string(b1), "#msg-11") {
		t.Fatalf("private letter leaked in context: %s", b1)
	}
	msgs1 := ctx1["mail"].(map[string]any)["messages"].([]any)
	byID := func(rows []any) map[int64]map[string]any {
		out := make(map[int64]map[string]any, len(rows))
		for _, item := range rows {
			m := item.(map[string]any)
			out[int64(m["id"].(float64))] = m
		}
		return out
	}
	m1 := byID(msgs1)
	if len(m1) != 3 {
		t.Fatalf("expected 3 visible task letters, got %v", m1)
	}
	if crit := m1[20]["criterion"].(map[string]any); crit["part"] != "R1" || crit["status"] != "current" || crit["version"] != float64(1) || crit["plan_url"] != srv.URL+"/#review-1" {
		t.Fatalf("unexpected CSV criterion: %v", crit)
	}
	if crit := m1[30]["criterion"].(map[string]any); crit["part"] != "R2" || crit["status"] != "current" || crit["version"] != float64(1) || crit["plan_url"] != srv.URL+"/#review-1" {
		t.Fatalf("unexpected Excel criterion: %v", crit)
	}
	if crit := m1[40]["criterion"].(map[string]any); crit["status"] != "unknown" || len(crit) != 1 {
		t.Fatalf("expected unknown criterion for legacy message, got %v", crit)
	}

	// Simulate plan v2 modifying ONLY R2 (Excel); R1 (CSV) stays current, R2 becomes changed.
	assertChangedCriterionAndThreadPrivacy(t, s, t0, &snapshot, port, ctx1, byID, srv)
}

func assertChangedCriterionAndThreadPrivacy(t *testing.T, s state, t0 *task, snapshot *atomic.Value, port string, ctx1 object, byID func(rows []any) map[int64]map[string]any, srv *httptest.Server) {
	t.Helper()
	s.Data.Rev++
	t0.Plan = 2
	t0.Request = 3
	t0.Parts[1].Version = 2
	s.Data.Letters[2].Criterion.CurrentPlan = 2 // R1 stays version 1 == current_version 1 -> current
	s.Data.Letters[3].Criterion.CurrentPlan = 2
	s.Data.Letters[3].Criterion.CurrentVersion = 2
	s.Data.Letters[3].Criterion.Status = "changed"
	raw2, _ := json.Marshal(s)
	snapshot.Store(string(raw2))

	// context --since MUST surface the Excel reply transitioning from current -> changed in delta.
	delta := readContext(t, port, "VRN-102 --since "+ctx1["cursor"].(string))
	if delta["mode"] != "delta" || delta["mail"] == nil {
		t.Fatalf("expected mail delta after criterion change, got %v", delta)
	}
	deltaMsgs := byID(delta["mail"].(map[string]any)["messages"].([]any))
	if _, hasLegacy := deltaMsgs[40]; hasLegacy {
		t.Fatalf("unchanged legacy message should not be re-emitted in delta: %v", deltaMsgs)
	}
	excelCrit := deltaMsgs[30]["criterion"].(map[string]any)
	if excelCrit["part"] != "R2" || excelCrit["plan"] != float64(1) || excelCrit["version"] != float64(1) ||
		excelCrit["current_version"] != float64(2) || excelCrit["current_plan"] != float64(2) ||
		excelCrit["status"] != "changed" || excelCrit["plan_url"] != srv.URL+"/#review-1" {
		t.Fatalf("unexpected changed Excel criterion in delta: %v", excelCrit)
	}

	// Full context after v2: CSV remains current, Excel is changed, legacy is unknown.
	ctx2 := readContext(t, port, "VRN-102")
	m2 := byID(ctx2["mail"].(map[string]any)["messages"].([]any))
	if m2[20]["criterion"].(map[string]any)["status"] != "current" {
		t.Fatalf("CSV should remain current: %v", m2[20]["criterion"])
	}
	if m2[30]["criterion"].(map[string]any)["status"] != "changed" {
		t.Fatalf("Excel should be changed: %v", m2[30]["criterion"])
	}
	if m2[40]["criterion"].(map[string]any)["status"] != "unknown" {
		t.Fatalf("Legacy should remain unknown: %v", m2[40]["criterion"])
	}

	// thread command: private thread rejected; public thread shows changed + unknown without hidden parent; non-task thread omits criterion.
	if _, err := invoke(port, "thread 10"); err == nil {
		t.Fatal("private thread root accessible")
	}
	if _, err := invoke(port, "thread 11"); err == nil {
		t.Fatal("private thread reply accessible")
	}
	threadRaw, err := invoke(port, "thread 30")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(threadRaw, "secret") || strings.Contains(threadRaw, `"parent":10`) {
		t.Fatalf("private info leaked in thread: %s", threadRaw)
	}
	var threadResp map[string]any
	if err := json.Unmarshal([]byte(threadRaw), &threadResp); err != nil {
		t.Fatal(err)
	}
	tm := byID(threadResp["messages"].([]any))
	if len(tm) != 2 {
		t.Fatalf("expected 2 public messages in excel-thread, got %v", tm)
	}
	if tc := tm[30]["criterion"].(map[string]any); tc["status"] != "changed" || tc["plan_url"] != srv.URL+"/#review-1" {
		t.Fatalf("thread Excel criterion: %v", tc)
	}
	if tc := tm[40]["criterion"].(map[string]any); tc["status"] != "unknown" {
		t.Fatalf("thread legacy criterion: %v", tc)
	}

	propRaw, err := invoke(port, "thread 50")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(propRaw, `"criterion"`) {
		t.Fatalf("unlinked proposal should not emit criterion: %s", propRaw)
	}

	// show command also keeps private messages excluded and exposes criterion for visible task mail.
	showRaw, err := invoke(port, "show VRN-102")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(showRaw, "secret") || strings.Contains(showRaw, "#msg-10") || !strings.Contains(showRaw, `"status":"changed"`) || !strings.Contains(showRaw, `"status":"unknown"`) {
		t.Fatalf("unexpected show output: %s", showRaw)
	}
}
