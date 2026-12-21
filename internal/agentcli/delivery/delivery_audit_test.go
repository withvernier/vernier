package delivery

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"sync/atomic"
	"testing"

	"vernier/internal/agentcli/deskclient"
	"vernier/internal/openspec"
)

func auditTestState() deskclient.State {
	s := deskclient.State{Project: "test-project"}
	s.Data.Rev = 50
	s.Data.Tasks = []deskclient.Task{
		{
			ID: "first", Number: 101, Plan: 1, Verdict: "approve", State: "results_due",
			Parts: []deskclient.Part{{Key: "R1", State: "missing"}, {Key: "R2", State: "missing"}},
			Runs:  []deskclient.Binding{{ID: 7, Plan: 1, Part: "R1"}, {ID: 8, Plan: 1, Part: "R2"}},
		},
		{
			ID: "second", Number: 102, Plan: 1, Verdict: "approve", State: "results_due",
			Parts: []deskclient.Part{{Key: "R1", State: "missing"}},
			Runs:  []deskclient.Binding{{ID: 7, Plan: 1, Part: "R1"}},
		},
	}
	return s
}

func auditTestLetter(id int64) deskclient.Letter {
	visible := false
	return deskclient.Letter{ID: id, Task: "first", Private: &visible, Body: "test reply", Status: "answered"}
}

func auditDeliver(t *testing.T, c *deskclient.Client, cmd string, args ...string) deskclient.Object {
	t.Helper()
	out, err := Deliver(t.Context(), c, cmd, args, nil)
	if err != nil {
		t.Fatalf("%s %v: %v", cmd, args, err)
	}
	return out
}

func auditChanges(t *testing.T, out deskclient.Object) []deskclient.Object {
	t.Helper()
	raw, ok := out["changes"]
	if !ok {
		return nil
	}
	changes, ok := raw.([]deskclient.Object)
	if !ok {
		t.Fatalf("unexpected changes type %T: %#v", raw, raw)
	}
	return changes
}

func auditStringField(out deskclient.Object, key string) string {
	s, _ := out[key].(string)
	return s
}

func newAuditInboxServer(t *testing.T, mode string, phase *atomic.Int32) (*httptest.Server, *sync.Mutex, *map[string]int) {
	t.Helper()
	var mu sync.Mutex
	detailHits := map[string]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := phase.Load()
		s := auditTestState()
		first := s.Data.Tasks[0]
		if p > 0 {
			s.Data.Rev++
			s.Data.Tasks = s.Data.Tasks[1:]
			s.Data.Letters = []deskclient.Letter{auditTestLetter(10), auditTestLetter(11)}
		}
		if p > 1 {
			s.Data.Rev++
			s.Data.Tasks = nil
		}
		switch r.URL.Path {
		case "/api/state":
			_ = json.NewEncoder(w).Encode(map[string]any{"project": s.Project, "binary_stale": false, "data": s.Data})
		case "/api/tasks/VRN-101":
			mu.Lock()
			detailHits["VRN-101"]++
			mu.Unlock()
			if mode == "fail" && p == 1 {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			first.State = "cancelled"
			_ = json.NewEncoder(w).Encode(map[string]any{"rev": s.Data.Rev, "task": first})
		case "/api/tasks/VRN-102":
			mu.Lock()
			detailHits["VRN-102"]++
			mu.Unlock()
			second := auditTestState().Data.Tasks[1]
			second.State = "cancelled"
			_ = json.NewEncoder(w).Encode(map[string]any{"rev": s.Data.Rev, "task": second})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &mu, &detailHits
}

func TestDeliveryAuditInboxModes(t *testing.T) {
	for _, mode := range []string{"page", "fail", "control"} {
		t.Run(mode, func(t *testing.T) {
			t.Setenv("VRN_AGENT_STATE_DIR", t.TempDir())
			var phase atomic.Int32
			srv, mu, detailHits := newAuditInboxServer(t, mode, &phase)
			client := &deskclient.Client{Origin: srv.URL, HTTP: srv.Client(), Stream: srv.Client()}

			initial := auditDeliver(t, client, "inbox")
			auditDeliver(t, client, "ack", "-cursor", auditStringField(initial, "cursor"))

			phase.Store(1)
			if mode == "page" {
				page := auditDeliver(t, client, "inbox", "-page-size", "1")
				phase.Store(2)
				for next := auditStringField(page, "next_page"); next != ""; next = auditStringField(page, "next_page") {
					page = auditDeliver(t, client, "inbox", "-page", next)
				}
				auditDeliver(t, client, "ack", "-cursor", auditStringField(page, "cursor"))
			} else {
				batch := auditDeliver(t, client, "inbox")
				auditDeliver(t, client, "ack", "-cursor", auditStringField(batch, "cursor"))
				phase.Store(2)
			}

			last := auditDeliver(t, client, "inbox")
			changes := auditChanges(t, last)
			want := []string{"VRN-102"}
			if mode == "fail" {
				want = []string{"VRN-101", "VRN-102"}
			}
			var gotTasks []string
			for _, ch := range changes {
				if ch["kind"] == "task" && ch["status"] == "cancelled" {
					gotTasks = append(gotTasks, auditStringField(ch, "task"))
				}
			}
			slices.Sort(gotTasks)
			if len(changes) != len(want) || !slices.Equal(gotTasks, want) {
				t.Fatalf("mode=%s: want cancelled tasks %v, got changes=%v", mode, want, changes)
			}

			auditDeliver(t, client, "ack", "-cursor", auditStringField(last, "cursor"))
			mu.Lock()
			hitsBefore := (*detailHits)["VRN-101"] + (*detailHits)["VRN-102"]
			mu.Unlock()
			empty := auditDeliver(t, client, "inbox")
			if len(auditChanges(t, empty)) != 0 {
				t.Fatalf("mode=%s: expected empty inbox after final ack, got %v", mode, empty["changes"])
			}
			mu.Lock()
			hitsAfter := (*detailHits)["VRN-101"] + (*detailHits)["VRN-102"]
			mu.Unlock()
			if hitsAfter != hitsBefore {
				t.Fatalf("mode=%s: acked closed tasks were re-fetched (%d -> %d)", mode, hitsBefore, hitsAfter)
			}
		})
	}
}

func TestDeliveryAuditEventLogPagingBindsClosedTasksToCursor(t *testing.T) {
	t.Setenv("VRN_AGENT_STATE_DIR", t.TempDir())
	var phase atomic.Int32
	srv, _, _ := newAuditInboxServer(t, "page", &phase)
	client := &deskclient.Client{Origin: srv.URL, HTTP: srv.Client(), Stream: srv.Client()}

	initial := auditDeliver(t, client, "inbox")
	auditDeliver(t, client, "ack", "-cursor", auditStringField(initial, "cursor"))

	// Materialize phase 1 events into .events first so ReadInboxPageWithLog uses the log path.
	phase.Store(1)
	firstPending := auditDeliver(t, client, "inbox")
	firstCursor := auditStringField(firstPending, "cursor")

	page := auditDeliver(t, client, "inbox", "-page-size", "1")
	phase.Store(2)
	for next := auditStringField(page, "next_page"); next != ""; next = auditStringField(page, "next_page") {
		page = auditDeliver(t, client, "inbox", "-page", next)
	}
	if auditStringField(page, "cursor") == "" {
		t.Fatalf("expected ack cursor on final log page, got %v", page)
	}
	auditDeliver(t, client, "ack", "-cursor", auditStringField(page, "cursor"))

	// Verify VRN-102 was not marked closed by the rev-51 cursor.
	last := auditDeliver(t, client, "inbox")
	changes := auditChanges(t, last)
	if len(changes) != 1 || changes[0]["task"] != "VRN-102" || changes[0]["status"] != "cancelled" {
		t.Fatalf("want VRN-102 cancellation after log-backed paged ack, got %v", changes)
	}

	// Verify starting an uncompleted page at a newer rev does not clobber PendingClosed of an existing pending cursor.
	t.Run("partial_page_preserves_prior_pending_cursor", func(t *testing.T) {
		t.Setenv("VRN_AGENT_STATE_DIR", t.TempDir())
		var p2 atomic.Int32
		srv2, _, _ := newAuditInboxServer(t, "page", &p2)
		c2 := &deskclient.Client{Origin: srv2.URL, HTTP: srv2.Client(), Stream: srv2.Client()}

		init2 := auditDeliver(t, c2, "inbox")
		auditDeliver(t, c2, "ack", "-cursor", auditStringField(init2, "cursor"))

		p2.Store(1)
		pending1 := auditDeliver(t, c2, "inbox")
		cursor1 := auditStringField(pending1, "cursor")
		if cursor1 == "" || firstCursor == "" {
			t.Fatal("expected non-empty pending cursor")
		}

		// Phase 2 cancels VRN-102; caller opens page 1 (no cursor yet), then acks cursor1 from phase 1.
		p2.Store(2)
		partial := auditDeliver(t, c2, "inbox", "-page-size", "1")
		if auditStringField(partial, "next_page") == "" {
			t.Fatalf("expected intermediate page, got %v", partial)
		}
		auditDeliver(t, c2, "ack", "-cursor", cursor1)

		remaining := auditDeliver(t, c2, "inbox")
		remChanges := auditChanges(t, remaining)
		if len(remChanges) != 1 || remChanges[0]["task"] != "VRN-102" || remChanges[0]["status"] != "cancelled" {
			t.Fatalf("want VRN-102 cancellation preserved after acking phase-1 cursor, got %v", remChanges)
		}
	})
}

func TestDeliveryAudit503RetentionAcrossSummaryAndPaging(t *testing.T) {
	for _, deliveryMode := range []string{"summary", "paged"} {
		t.Run(deliveryMode, func(t *testing.T) {
			t.Setenv("VRN_AGENT_STATE_DIR", t.TempDir())
			var phase atomic.Int32
			srv, _, _ := newAuditInboxServer(t, "fail", &phase)
			client := &deskclient.Client{Origin: srv.URL, HTTP: srv.Client(), Stream: srv.Client()}

			initOut := auditDeliver(t, client, "inbox")
			auditDeliver(t, client, "ack", "-cursor", auditStringField(initOut, "cursor"))

			phase.Store(1)
			var cursor string
			if deliveryMode == "summary" {
				sum := auditDeliver(t, client, "inbox", "-summary")
				cursor = auditStringField(sum, "cursor")
			} else {
				page := auditDeliver(t, client, "inbox", "-page-size", "1")
				for next := auditStringField(page, "next_page"); next != ""; next = auditStringField(page, "next_page") {
					page = auditDeliver(t, client, "inbox", "-page", next)
				}
				cursor = auditStringField(page, "cursor")
			}
			auditDeliver(t, client, "ack", "-cursor", cursor)

			phase.Store(2)
			recovered := auditDeliver(t, client, "inbox")
			changes := auditChanges(t, recovered)
			var gotTasks []string
			for _, ch := range changes {
				if ch["kind"] == "task" && ch["status"] == "cancelled" {
					gotTasks = append(gotTasks, auditStringField(ch, "task"))
				}
			}
			slices.Sort(gotTasks)
			want := []string{"VRN-101", "VRN-102"}
			if len(changes) != 2 || !slices.Equal(gotTasks, want) {
				t.Fatalf("mode=%s: want recovered cancellations %v, got %v", deliveryMode, want, changes)
			}
		})
	}
}

func TestDeliveryAuditProjectionReviewHash(t *testing.T) {
	t.Setenv("VRN_AGENT_STATE_DIR", t.TempDir())
	var closed atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s := auditTestState()
		s.Data.Tasks[0].Request = 77
		s.Data.Tasks[0].History = []deskclient.Review{{ID: 77, Plan: 1, Decision: "approve"}}
		first := s.Data.Tasks[0]
		if closed.Load() {
			s.Data.Rev++
			s.Data.Tasks = s.Data.Tasks[1:]
		}
		switch r.URL.Path {
		case "/api/state":
			_ = json.NewEncoder(w).Encode(map[string]any{"project": s.Project, "binary_stale": false, "data": s.Data})
		case "/api/tasks/VRN-101":
			first.State = "cancelled"
			first.History[0].Spec = "existing spec"
			first.History[0].Body = "detail-only body"
			first.History[0].OpenSpec = &openspec.Bundle{Change: "vrn-891"}
			first.History[0].Evidence = []openspec.ScenarioEvidence{{Scenario: "s1", Status: "passed", Report: "full log"}}
			first.History[0].DiffComments = []deskclient.DiffComment{{ID: 1, FilePath: "a.go", LineNumber: 10, Body: "note"}}
			_ = json.NewEncoder(w).Encode(map[string]any{"rev": s.Data.Rev, "task": first})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client := &deskclient.Client{Origin: srv.URL, HTTP: srv.Client(), Stream: srv.Client()}
	a := auditDeliver(t, client, "inbox")
	auditDeliver(t, client, "ack", "-cursor", auditStringField(a, "cursor"))

	closed.Store(true)
	b := auditDeliver(t, client, "inbox")
	changes := auditChanges(t, b)
	if len(changes) != 1 || changes[0]["kind"] != "task" || changes[0]["task"] != "VRN-101" || changes[0]["status"] != "cancelled" {
		t.Fatalf("want cancellation only without duplicate review-77, got %v", changes)
	}
}

func TestReviewNoticeHashSensitivity(t *testing.T) {
	c := deskclient.Client{Origin: "http://127.0.0.1:1"}
	makeNotice := func(tState string, r deskclient.Review) Notice {
		s := auditTestState()
		s.Data.Tasks[0].State = tState
		s.Data.Tasks[0].Request = r.ID
		s.Data.Tasks[0].History = []deskclient.Review{r}
		for _, n := range TaskNotices(c, s, s.Data.Tasks[0]) {
			if n.Key == "review-77" {
				return n
			}
		}
		t.Fatal("review-77 notice not found")
		return Notice{}
	}

	base := deskclient.Review{ID: 77, Plan: 1, Decision: "approve", Reason: "ok", When: "2026-03-02T10:00:00Z", At: "2026-03-02T09:50:00Z", Ref: "ref-1", Proof: "abc"}
	baseHash := makeNotice("results_due", base).Hash

	// Detail-only projection fields must not alter the hash.
	detail := base
	detail.Spec = "# Spec"
	detail.Body = "full body"
	detail.OpenSpec = &openspec.Bundle{Change: "vrn-891"}
	detail.Evidence = []openspec.ScenarioEvidence{{Scenario: "sc", Status: "passed", Report: "report"}}
	detail.DiffComments = []deskclient.DiffComment{{ID: 9, FilePath: "f.go", LineNumber: 3, Body: "comment"}}
	if got := makeNotice("results_due", detail).Hash; got != baseHash {
		t.Fatalf("detail-only review fields changed hash: %s != %s", got, baseHash)
	}

	// Real review decision/metadata changes must alter the hash.
	pending := base
	pending.Decision = ""
	if makeNotice("results_due", pending).Hash == baseHash {
		t.Fatal("pending -> approve did not change hash")
	}
	returned := base
	returned.Decision = "return"
	if makeNotice("results_due", returned).Hash == baseHash {
		t.Fatal("approve -> return did not change hash")
	}
	reasonChanged := base
	reasonChanged.Reason = "updated reason"
	if makeNotice("results_due", reasonChanged).Hash == baseHash {
		t.Fatal("reason change did not change hash")
	}
	proofChanged := base
	proofChanged.Proof = "def"
	if makeNotice("results_due", proofChanged).Hash == baseHash {
		t.Fatal("proof change did not change hash")
	}
	refChanged := base
	refChanged.Ref = "ref-2"
	if makeNotice("results_due", refChanged).Hash == baseHash {
		t.Fatal("ref change did not change hash")
	}
}
