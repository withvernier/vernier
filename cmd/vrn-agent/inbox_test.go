package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestInboxDelivery(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("VRN_AGENT_STATE_DIR", dir)
	var s state
	if e := json.Unmarshal([]byte(sample), &s); e != nil {
		t.Fatal(e)
	}
	c := local(8791)
	s.Data.Letters[1].Parent = 21
	s.Data.Letters[1].Body = "private-to-thread"
	s.Data.Tasks[0].History[0].Spec = "approved-text"
	s.Data.Tasks[0].History[0].Reason = "review-note"
	first, changed, e := c.inbox(s, "alpha")
	if e != nil || !changed {
		t.Fatal(e)
	}
	raw, _ := json.Marshal(first)
	for _, key := range []string{"secret", "private-to-thread", "approved-text", "review-note", "msg-21", "msg-27", "bad;rm", "\"parent\":21"} {
		if strings.Contains(string(raw), key) {
			t.Errorf("leaked %q", key)
		}
	}
	if !strings.Contains(string(raw), "msg-22") {
		t.Fatal("missing visible answer")
	}
	cursor := first["cursor"].(string)
	other, _, e := c.inbox(s, "beta")
	if e != nil || other["cursor"] == cursor {
		t.Fatal("consumer collision", e)
	}
	if _, e = c.acknowledge(s, "beta", cursor); e == nil {
		t.Fatal("cross-consumer ack")
	}
	s.Project = "second"
	if _, e = c.acknowledge(s, "alpha", cursor); e == nil {
		t.Fatal("cross-project ack")
	}
	s.Project = "local"
	s.Data.Rev++
	s.Data.Tasks[1].History[0].Decision = "approve"
	updated, _, e := c.inbox(s, "alpha")
	if e != nil {
		t.Fatal(e)
	}
	if _, e = c.acknowledge(s, "alpha", cursor); e == nil {
		t.Fatal("superseded cursor acknowledged")
	}
	for range 2 {
		if _, e = c.acknowledge(s, "alpha", updated["cursor"].(string)); e != nil {
			t.Fatal(e)
		}
	}
	s.Data.Rev++
	s.Data.Letters[0].Body = "invisible-change"
	if _, changed, e = c.inbox(s, "alpha"); e != nil || changed {
		t.Fatal("private change woke agent", e)
	}
	if _, changed, e = c.inbox(s, "beta"); e != nil || !changed {
		t.Fatal("beta lost snapshot", e)
	}
	paths, _ := filepath.Glob(filepath.Join(dir, "*.json"))
	if len(paths) != 2 {
		t.Fatal(paths)
	}
	for _, path := range paths {
		data, e := os.ReadFile(path)
		if e != nil {
			t.Fatal(e)
		}
		info, e := os.Stat(path)
		if e != nil || info.Mode().Perm()&0077 != 0 {
			t.Fatal("permissions", e)
		}
		for _, key := range []string{"alpha", "beta", "local", "secret", "private-to-thread", "approved-text", "review-note", "Excel", "bad;rm", "letter-21"} {
			if strings.Contains(string(data), key) {
				t.Fatalf("persisted %q", key)
			}
		}
	}
}

func TestWatchAfterDisconnect(t *testing.T) {
	t.Setenv("VRN_AGENT_STATE_DIR", t.TempDir())
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			t.Error("unexpected write")
		}
		switch r.URL.Path {
		case "/api/events":
			w.WriteHeader(http.StatusNotFound)
		case "/api/revision":
			// Lose the response between the initial read and a new reply.
			conn, _, err := w.(http.Hijacker).Hijack()
			if err != nil {
				t.Error(err)
				return
			}
			conn.Close()
			calls.Add(1)
		case "/api/state":
			if calls.Load() == 0 {
				fmt.Fprint(w, sample)
				return
			}
			updated := strings.Replace(sample, `"rev":12`, `"rev":13`, 1)
			fmt.Fprint(w, strings.Replace(updated, `"letters":[`, `"letters":[{"id":28,"private":false,"task":"u","parent":22,"status":"linked","body":"thread-only"},`, 1))
		default:
			t.Error(r.URL.Path)
		}
	}))
	defer srv.Close()
	port := strings.TrimPrefix(srv.URL, "http://127.0.0.1:")
	first, e := invoke(port, "inbox")
	if e != nil {
		t.Fatal(e)
	}
	var packet struct{ Cursor string }
	if e = json.Unmarshal([]byte(first), &packet); e != nil {
		t.Fatal(e)
	}
	if _, e = invoke(port, "ack -cursor "+packet.Cursor); e != nil {
		t.Fatal(e)
	}
	if _, e = invoke(port, "watch -timeout 90ms"); !errors.Is(e, context.DeadlineExceeded) {
		t.Fatal(e)
	}
	out, e := invoke(port, "watch -timeout 8s")
	if e != nil || !strings.Contains(out, `"letter":28`) || !strings.Contains(out, `"parent":22`) || strings.Contains(out, "thread-only") {
		t.Fatalf("%v %s", e, out)
	}
	if repeat, e := invoke(port, "inbox"); e != nil || repeat != out {
		t.Fatal("watch consumed reply", e)
	}
}

func TestReviewCarriedAcceptance(t *testing.T) {
	c := local(8791)
	var s state
	s.Data.Tasks = []task{{Number: 100, Plan: 2, Request: 3, Verdict: "approve",
		Parts:   []part{{Key: "R1", Request: 2, State: "accepted"}},
		History: []review{{ID: 3, Plan: 2, Spec: "Excel v2"}, {ID: 2, Plan: 1, Key: "R1", Body: "CSV", Decision: "approve"}, {ID: 1, Plan: 1, Spec: "CSV v1", Body: `[{"Text":"csv","Source":9}]`}}}}
	out, e := c.review(s, 2)
	if e != nil || out["spec"] != "CSV v1" || out["status"] != "approve" || out["criteria"].([]row)[0].Source != 9 {
		t.Fatal(out, e)
	}
	s.Data.Tasks[0].History = s.Data.Tasks[0].History[:2]
	s.Data.Tasks[0].Parts[0].Request = 4
	out, e = c.review(s, 2)
	if e != nil || out["spec"] != nil || out["status"] != "obsolete" || out["decision"] != "approve" {
		t.Fatal(out, e)
	}
}

func TestNextPinnedSource(t *testing.T) {
	var s state
	if e := json.Unmarshal([]byte(sample), &s); e != nil {
		t.Fatal(e)
	}
	c := local(8791)
	s.Data.Sources[0].Revision = "v7"
	s.Data.Sources[0].Digest = "pin"
	item := s.Data.Tasks[0]
	item.Parts = append(item.Parts, part{Key: "R2", Source: 11, State: "missing"})
	out, err := c.next(t.Context(), s, item)
	if err != nil {
		t.Fatal(err)
	}
	pins := out["sources"].([]object)
	if len(pins) != 2 || pins[0]["revision"] != "v7" || pins[0]["digest"] != "pin" || pins[1]["available"] != false || out["plan_url"] != c.link("review", 3) {
		t.Fatal(out)
	}
}

func TestScopedWatchExcelRestartAndIsolation(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("VRN_AGENT_STATE_DIR", dir)
	port, update := startStateServer(t, scopedFixtureState())
	privTrue, privFalse := true, false

	// Baseline read + ack for Excel, CSV, and default project inbox.
	excelScope := "-project local -task VRN-102 -run 7 -consumer excel"
	csvScope := "-project local -task VRN-103 -run 8 -consumer csv"

	excelInitRaw, err := invoke(port, "inbox "+excelScope)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{
		"SecretExcelTitle", "SecretCSVTitle", "VRN-103", "msg-25", "msg-24", "msg-21",
		`"parent":21`, "excel-initial-body", "excel-spec-body", "excel-review-note",
		"excel-private-secret", "proposal-secret", `"tasks"`, `"merges"`, `"participation"`,
	} {
		if strings.Contains(excelInitRaw, forbidden) {
			t.Fatalf("scoped notification leaked %q: %s", forbidden, excelInitRaw)
		}
	}
	excelInit := decodeJSON(t, excelInitRaw)
	if excelInit["task"] != "VRN-102" || excelInit["run"] != float64(7) || excelInit["run_active"] != true || excelInit["run_status"] != "active" || excelInit["part"] != "R1" || excelInit["plan"] != float64(2) {
		t.Fatalf("unexpected excel metadata: %v", excelInit)
	}
	if _, err := invoke(port, "ack "+excelScope+" -cursor "+excelInit["cursor"].(string)); err != nil {
		t.Fatal(err)
	}

	csvInitRaw, err := invoke(port, "inbox "+csvScope)
	if err != nil {
		t.Fatal(err)
	}
	csvInit := decodeJSON(t, csvInitRaw)
	if _, err := invoke(port, "ack "+csvScope+" -cursor "+csvInit["cursor"].(string)); err != nil {
		t.Fatal(err)
	}

	defInitRaw, err := invoke(port, "inbox")
	if err != nil {
		t.Fatal(err)
	}
	defInit := decodeJSON(t, defInitRaw)
	if _, err := invoke(port, "ack -cursor "+defInit["cursor"].(string)); err != nil {
		t.Fatal(err)
	}

	// Excel executor is stopped. Replies arrive for Excel, CSV, private mail, and an unlinked proposal.
	update(func(s *state) {
		s.Data.Rev = 16
		s.Data.Letters = append(s.Data.Letters,
			letter{ID: 28, Task: "u", Parent: 22, Private: &privFalse, Body: "excel-reply-body", Status: "linked"},
			letter{ID: 29, Task: "v", Parent: 25, Private: &privFalse, Body: "csv-reply-body", Status: "linked"},
			letter{ID: 30, Task: "u", Private: &privTrue, Body: "excel-private-reply", Status: "linked"},
			letter{ID: 31, Private: &privFalse, Body: "unlinked-proposal", Status: "pending"},
		)
	})

	// Restart Excel executor and watch: receives ONLY letter 28 without texts or other tasks.
	excelReplyRaw, err := invoke(port, "watch "+excelScope+" -timeout 2s")
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{
		"excel-reply-body", "csv-reply-body", "excel-private-reply", "unlinked-proposal",
		"msg-29", "msg-30", "msg-31", "VRN-103", "SecretExcelTitle", "SecretCSVTitle",
	} {
		if strings.Contains(excelReplyRaw, forbidden) {
			t.Fatalf("excel watch leaked %q: %s", forbidden, excelReplyRaw)
		}
	}
	excelReply := decodeJSON(t, excelReplyRaw)
	changes := excelReply["changes"].([]any)
	if len(changes) != 1 {
		t.Fatalf("expected 1 excel change, got %v", changes)
	}
	ch := changes[0].(map[string]any)
	if ch["kind"] != "letter" || ch["letter"] != float64(28) || ch["parent"] != float64(22) || ch["task"] != "VRN-102" || !strings.HasSuffix(ch["url"].(string), "/#msg-28") {
		t.Fatalf("unexpected change item: %v", ch)
	}
	excelCursor := excelReply["cursor"].(string)
	if excelCursor == "" {
		t.Fatal("empty excel cursor")
	}

	// Unrelated CSV activity bumps global rev before Excel acks; redelivery keeps exact same cursor.
	assertExcelAckRedeliveryAndScopeIsolation(t, update, privFalse, port, excelScope, excelCursor, csvScope, dir)
}

func assertExcelAckRedeliveryAndScopeIsolation(t *testing.T, update func(func(*state)), privFalse bool, port string, excelScope string, excelCursor string, csvScope string, dir string) {
	t.Helper()
	update(func(s *state) {
		s.Data.Rev = 17
		s.Data.Letters = append(s.Data.Letters,
			letter{ID: 32, Task: "v", Parent: 29, Private: &privFalse, Body: "csv-second-reply", Status: "linked"},
		)
	})
	repeatInboxRaw, err := invoke(port, "inbox "+excelScope)
	if err != nil {
		t.Fatal(err)
	}
	repeatWatchRaw, err := invoke(port, "watch "+excelScope+" -timeout 2s")
	if err != nil {
		t.Fatal(err)
	}
	if decodeJSON(t, repeatInboxRaw)["cursor"] != excelCursor || decodeJSON(t, repeatWatchRaw)["cursor"] != excelCursor {
		t.Fatalf("redelivery cursor drifted: inbox=%s watch=%s want=%s", repeatInboxRaw, repeatWatchRaw, excelCursor)
	}

	// Cross-scope ack attempts must all fail.
	for _, wrong := range []string{
		"ack " + csvScope + " -cursor " + excelCursor,
		"ack -cursor " + excelCursor,
		"ack -project local -task VRN-102 -run 7 -consumer other -cursor " + excelCursor,
		"ack -project local -task VRN-102 -run 8 -consumer excel -cursor " + excelCursor,
		"ack -project local -task VRN-102 -consumer excel -cursor " + excelCursor,
	} {
		if _, err := invoke(port, wrong); err == nil {
			t.Fatalf("cross-scope ack succeeded: %s", wrong)
		}
	}

	// Explicit ack (twice, idempotent) commits Excel's snapshot and stops redelivery.
	for range 2 {
		ackRaw, err := invoke(port, "ack "+excelScope+" -cursor "+excelCursor)
		if err != nil {
			t.Fatal(err)
		}
		ackOut := decodeJSON(t, ackRaw)
		if ackOut["task"] != "VRN-102" || ackOut["run"] != float64(7) || ackOut["rev"] != float64(16) {
			t.Fatalf("unexpected ack output: %v", ackOut)
		}
	}
	afterAckRaw, err := invoke(port, "inbox "+excelScope)
	if err != nil {
		t.Fatal(err)
	}
	afterAck := decodeJSON(t, afterAckRaw)
	if len(afterAck["changes"].([]any)) != 0 || afterAck["cursor"] != excelCursor {
		t.Fatalf("expected empty changes after ack: %v", afterAck)
	}
	if _, err := invoke(port, "watch "+excelScope+" -timeout 80ms"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected timeout after ack, got %v", err)
	}

	// CSV executor and default project inbox still have their own unread changes.
	csvNextRaw, err := invoke(port, "inbox "+csvScope)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(csvNextRaw, `"letter":29`) || !strings.Contains(csvNextRaw, `"letter":32`) || strings.Contains(csvNextRaw, `"letter":28`) {
		t.Fatalf("unexpected csv inbox: %s", csvNextRaw)
	}
	defNextRaw, err := invoke(port, "inbox")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"letter":28`, `"letter":29`, `"letter":31`, `"letter":32`} {
		if !strings.Contains(defNextRaw, want) {
			t.Fatalf("default inbox lost %s: %s", want, defNextRaw)
		}
	}

	// Verify cursor files on disk are isolated, private, and free of sensitive text.
	paths, _ := filepath.Glob(filepath.Join(dir, "*.json"))
	if len(paths) != 3 {
		t.Fatalf("expected 3 isolated cursor files, got %d: %v", len(paths), paths)
	}
	for _, p := range paths {
		info, err := os.Stat(p)
		if err != nil || info.Mode().Perm()&0077 != 0 {
			t.Fatalf("cursor permissions %s: %v", p, err)
		}
		data, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		for _, secret := range []string{
			"excel", "csv", "local", "SecretExcelTitle", "SecretCSVTitle",
			"excel-reply-body", "csv-reply-body", "excel-private-secret",
			"excel-private-reply", "excel-spec-body", "excel-review-note", "letter-21", "letter-30",
		} {
			if strings.Contains(string(data), secret) {
				t.Fatalf("cursor file %s persisted %q", p, secret)
			}
		}
	}
}

func TestScopedWatchInactiveAndSupersededRuns(t *testing.T) {
	privFalse := false

	cases := []struct {
		name       string
		mutate     func(*state)
		wantStatus string
	}{
		{
			name: "stopped_before_watch",
			mutate: func(s *state) {
				s.Data.Rev = 13
				s.Data.Tasks[0].Runs = nil
				// Even if a new visible reply arrived, a stopped run gets no continuation changes.
				s.Data.Letters = append(s.Data.Letters,
					letter{ID: 40, Task: "u", Parent: 22, Private: &privFalse, Body: "late-reply", Status: "linked"},
				)
			},
			wantStatus: "inactive",
		},
		{
			name: "submitted_finished",
			mutate: func(s *state) {
				s.Data.Rev = 13
				s.Data.Tasks[0].Runs = nil
				s.Data.Tasks[0].Parts[0].State = "review"
				s.Data.Tasks[0].History = append(s.Data.Tasks[0].History, review{
					ID: 9, Plan: 2, Key: "R1",
					Checkout: &struct {
						Run    int64  `json:"run"`
						Branch string `json:"branch"`
						Base   string `json:"base"`
						Holder string `json:"holder,omitempty"`
					}{Run: 7, Branch: "feat/excel", Base: "aaa"},
				})
			},
			wantStatus: "finished",
		},
		{
			name: "superseded_by_new_plan",
			mutate: func(s *state) {
				s.Data.Rev = 13
				s.Data.Tasks[0].Plan = 3
				s.Data.Tasks[0].State = "plan_review"
				s.Data.Tasks[0].Verdict = ""
				s.Data.Tasks[0].Runs = nil
			},
			wantStatus: "superseded",
		},
		{
			name: "superseded_by_newer_run",
			mutate: func(s *state) {
				s.Data.Rev = 13
				s.Data.Tasks[0].Runs = []binding{{ID: 9, Plan: 2, Part: "R1", Root: "/wt/excel2", Branch: "feat/excel2", Base: "ccc"}}
			},
			wantStatus: "superseded",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("VRN_AGENT_STATE_DIR", t.TempDir())
			s := scopedFixtureState()
			tc.mutate(&s)
			port, _ := startStateServer(t, s)
			outRaw, err := invoke(port, "watch -project local -task VRN-102 -run 7 -timeout 2s")
			if err != nil {
				t.Fatal(err)
			}
			out := decodeJSON(t, outRaw)
			if out["run"] != float64(7) || out["run_active"] != false || out["run_status"] != tc.wantStatus || out["cursor"] != "" || len(out["changes"].([]any)) != 0 {
				t.Fatalf("unexpected inactive response: %v", out)
			}
			if strings.Contains(outRaw, "msg-40") || strings.Contains(outRaw, "late-reply") {
				t.Fatalf("inactive run received continuation signal: %s", outRaw)
			}
		})
	}

	assertWatchOnSupersededPlan(t)
}

func assertWatchOnSupersededPlan(t *testing.T) {
	t.Helper()
	t.Run("superseded_during_watch", func(t *testing.T) {
		t.Setenv("VRN_AGENT_STATE_DIR", t.TempDir())
		var revCalls atomic.Int32
		base := scopedFixtureState()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			snap := base
			if revCalls.Load() > 0 {
				snap.Data.Rev = 13
				snap.Data.Tasks = append([]task(nil), base.Data.Tasks...)
				snap.Data.Tasks[0].Plan = 3
				snap.Data.Tasks[0].State = "plan_review"
				snap.Data.Tasks[0].Verdict = ""
				snap.Data.Tasks[0].Runs = nil
			}
			switch r.URL.Path {
			case "/api/revision":
				revCalls.Add(1)
				fmt.Fprint(w, 13)
			case "/api/state":
				_ = json.NewEncoder(w).Encode(snap)
			default:
				w.WriteHeader(404)
			}
		}))
		defer srv.Close()
		port := strings.TrimPrefix(srv.URL, "http://127.0.0.1:")
		scope := "-project local -task VRN-102 -run 7"
		initRaw, err := invoke(port, "inbox "+scope)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := invoke(port, "ack "+scope+" -cursor "+decodeJSON(t, initRaw)["cursor"].(string)); err != nil {
			t.Fatal(err)
		}
		outRaw, err := invoke(port, "watch "+scope+" -timeout 4s")
		if err != nil {
			t.Fatal(err)
		}
		out := decodeJSON(t, outRaw)
		if out["run_active"] != false || out["run_status"] != "superseded" || len(out["changes"].([]any)) != 0 || out["cursor"] != "" {
			t.Fatalf("watch did not stop on superseded run: %v", out)
		}
	})
}
