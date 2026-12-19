package agentcli

import (
	"bytes"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/go-cmp/cmp"

	"vernier/internal/agentcli/delivery"
)

type inboxPageResponse struct {
	Kind      string                   `json:"kind"`
	Rev       int64                    `json:"rev"`
	Total     int                      `json:"total"`
	Unread    int                      `json:"unread"`
	Cursor    string                   `json:"cursor"`
	NextPage  string                   `json:"next_page"`
	Changes   []object                 `json:"changes"`
	Decisions []delivery.InboxDecision `json:"decisions"`
}

func TestInboxSummaryAndPagesMatchFullDelivery(t *testing.T) {
	s := newInboxTestState()
	for i := range 1000 {
		s.Data.Tasks[0].History = append(s.Data.Tasks[0].History, review{
			ID: int64(i + 100), Plan: 1, Decision: "approve", When: "2026-03-01T10:00:00Z",
		})
	}
	s.Data.Tasks[0].History = append(s.Data.Tasks[0].History,
		review{ID: 2, Plan: 1, Decision: "return", When: "2026-03-02T10:00:00Z"},
		review{ID: 3, Plan: 1, Decision: "approve", When: "2026-03-02T10:01:00Z"})
	fixture := serveInboxTestState(t, s)
	summary, size := inboxTestRead(t, "inbox", "-summary", "-consumer", "paged")
	t.Logf("summary bytes=%d unread=%d", size, summary.Unread)
	if summary.Kind != "inbox_summary" || summary.Unread != 1004 || size > 8*1024 {
		t.Fatalf("summary kind=%q unread=%d bytes=%d", summary.Kind, summary.Unread, size)
	}
	if len(summary.Decisions) != delivery.InboxDecisionLimit || summary.Decisions[0].Request != 3 || summary.Decisions[1].Request != 2 {
		t.Fatalf("new decisions missing from summary: %+v", summary.Decisions)
	}
	if summary.Cursor == "" || strings.HasPrefix(summary.Cursor, delivery.PageTokenPrefix) {
		t.Fatalf("expected ack-compatible cursor in summary: %+v", summary)
	}
	if _, err := runInboxTestCLI(t, "ack", "-consumer", "paged", "-cursor", ""); err == nil {
		t.Fatal("ack accepted empty cursor")
	}
	if files, err := filepath.Glob(filepath.Join(fixture.dir, "*.json")); err != nil || len(files) != 1 {
		t.Fatalf("summary did not materialize checkpoint: %v, %v", files, err)
	}

	full, _ := inboxTestRead(t, "inbox", "-consumer", "full")
	page, _ := inboxTestRead(t, "inbox", "-consumer", "paged", "-page-size", "97")
	got, last := collectInboxPages(t, page, "paged")
	if len(got) != 1004 {
		t.Fatalf("pages returned %d events, full returned %d", len(got), len(full.Changes))
	}
	if diff := cmp.Diff(full.Changes, got); diff != "" {
		t.Fatalf("changes (-want +got):\n%s", diff)
	}
	inboxTestRead(t, "ack", "-consumer", "paged", "-cursor", last.Cursor)
	empty, _ := inboxTestRead(t, "inbox", "-consumer", "paged")
	if len(empty.Changes) != 0 {
		t.Fatalf("package repeated after ack: %d changes", len(empty.Changes))
	}
}

func TestInboxPagesKeepArrivalsUnreadAcrossRestart(t *testing.T) {
	s := newInboxTestState()
	s.Data.Letters = []letter{inboxTestLetter(10), inboxTestLetter(11)}
	fixture := serveInboxTestState(t, s)
	first, _ := inboxTestRead(t, "inbox", "-consumer", "worker", "-page-size", "1")
	requireUnacknowledgeable(t, first)
	if first.NextPage == "" || first.Total != 4 {
		t.Fatalf("missing first continuation: %+v", first)
	}

	newer := s
	newer.Data.Rev++
	newer.Data.Letters = append(newer.Data.Letters, inboxTestLetter(12))
	fixture.snapshot.Store(&newer)
	// Each read uses RunAgent with a fresh CLI instance and the same on-disk position.
	second, _ := inboxTestRead(t, "inbox", "-consumer", "worker", "-page", first.NextPage)
	retry, _ := inboxTestRead(t, "inbox", "-consumer", "worker", "-page", first.NextPage)
	// Include delivery.InboxDecision.when and compare its full time.Time representation.
	if !reflect.DeepEqual(retry, second) || second.Rev != first.Rev || second.Total != first.Total {
		t.Fatalf("replayed continuation changed snapshot: first %+v, second %+v, retry %+v", first, second, retry)
	}

	changes, last := collectInboxPages(t, second, "worker")
	if len(changes)+len(first.Changes) != first.Total {
		t.Fatalf("snapshot included an arrival: %+v", changes)
	}
	inboxTestRead(t, "ack", "-consumer", "worker", "-cursor", last.Cursor)
	remaining, _ := inboxTestRead(t, "inbox", "-consumer", "worker")
	if len(remaining.Changes) != 1 || remaining.Changes[0]["letter"] != float64(12) {
		t.Fatalf("arrival was acknowledged with the earlier snapshot: %+v", remaining)
	}
}

func TestInboxPageTokenScopeAndRecovery(t *testing.T) {
	s := newInboxTestState()
	s.Data.Letters = []letter{inboxTestLetter(10), inboxTestLetter(11)}
	fixture := serveInboxTestState(t, s)
	scoped := []string{"-project", "test-project", "-consumer", "worker", "-task", "VRN-101", "-run", "7"}
	first, _ := inboxTestRead(t, append([]string{"inbox", "-page-size", "1"}, scoped...)...)
	if first.NextPage == "" || first.Total != 3 {
		t.Fatalf("missing scoped continuation: %+v", first)
	}
	for i, value := range map[int]string{1: "another-project", 3: "other", 5: "VRN-102", 7: "8"} {
		other := append([]string{}, scoped...)
		other[i] = value
		if _, err := runInboxTestCLI(t, append([]string{"inbox", "-page", first.NextPage}, other...)...); err == nil {
			t.Fatalf("continued a different subscription: %v", other)
		}
	}
	ack := append([]string{"ack", "-cursor", first.NextPage}, scoped...)
	if _, err := runInboxTestCLI(t, ack...); err == nil {
		t.Fatal("ack accepted intermediate page token")
	}

	newer := s
	newer.Data.Rev++
	newer.Data.Letters = append([]letter{}, s.Data.Letters...)
	newer.Data.Letters[0].Obsolete = true
	fixture.snapshot.Store(&newer)
	if _, err := runInboxTestCLI(t, append([]string{"inbox", "-page", first.NextPage}, scoped...)...); err == nil {
		t.Fatal("continuation accepted a changed snapshot")
	}
	restart, _ := inboxTestRead(t, append([]string{"inbox", "-page-size", "100"}, scoped...)...)
	if restart.Rev != newer.Data.Rev || len(restart.Changes) != first.Total || restart.Cursor == "" ||
		restart.Changes[1]["status"] != "obsolete" {
		t.Fatalf("restart failed to recover from last ack: %+v", restart)
	}
}

func TestInboxPageFlags(t *testing.T) {
	cases := [][]string{
		{"inbox", "-summary", "-page-size", "2"},
		{"inbox", "-summary", "-page", "token"},
		{"inbox", "-page-size", "2", "-page", "token"},
		{"inbox", "-page-size", "0"},
		{"inbox", "-page-size", "101"},
		{"inbox", "-page="},
		{"watch", "-summary"},
		{"ack", "-cursor", "old", "-page-size", "2"},
	}
	for _, args := range cases {
		if _, _, _, err := parseDeliveryFlags(args[0], args[1:]); err == nil {
			t.Errorf("accepted incompatible flags %v", args)
		}
	}
}

func collectInboxPages(t *testing.T, page inboxPageResponse, consumer string) ([]object, inboxPageResponse) {
	t.Helper()
	var changes []object
	for fetched := 0; fetched <= page.Total; fetched++ {
		changes = append(changes, page.Changes...)
		if page.NextPage == "" {
			if page.Cursor == "" {
				t.Fatalf("final page has no ack cursor: %+v", page)
			}
			return changes, page
		}
		requireUnacknowledgeable(t, page)
		page, _ = inboxTestRead(t, "inbox", "-consumer", consumer, "-page", page.NextPage)
	}
	t.Fatal("pagination did not finish")
	return nil, inboxPageResponse{}
}

func requireUnacknowledgeable(t *testing.T, page inboxPageResponse) {
	t.Helper()
	if page.Cursor != "" {
		t.Fatalf("unexpected ack cursor for %q", page.Kind)
	}
	for _, token := range []string{"", page.NextPage} {
		if _, err := runInboxTestCLI(t, "ack", "-cursor", token); err == nil {
			t.Fatal("ack accepted a non-delivery token")
		}
	}
}

type inboxTestFixture struct {
	snapshot atomic.Pointer[state]
	dir      string
}

func serveInboxTestState(t *testing.T, s state) *inboxTestFixture {
	t.Helper()
	fixture := &inboxTestFixture{dir: t.TempDir()}
	fixture.snapshot.Store(&s)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/state" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(fixture.snapshot.Load())
	}))
	t.Cleanup(srv.Close)
	_, port, err := net.SplitHostPort(srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("VRN_PORT", port)
	t.Setenv("VRN_AGENT_STATE_DIR", fixture.dir)
	return fixture
}

func inboxTestRead(t *testing.T, args ...string) (inboxPageResponse, int) {
	t.Helper()
	data, err := runInboxTestCLI(t, args...)
	if err != nil {
		t.Fatalf("%v: %v", args, err)
	}
	var out inboxPageResponse
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatalf("%v: %v", args, err)
	}
	return out, len(data)
}

func runInboxTestCLI(t *testing.T, args ...string) ([]byte, error) {
	t.Helper()
	var stdout bytes.Buffer
	err := RunAgent(t.Context(), "vrn-agent", args, bytes.NewReader(nil), &stdout)
	return stdout.Bytes(), err
}

func newInboxTestState() state {
	s := state{Project: "test-project"}
	s.Data.Rev = 50
	s.Data.Tasks = []task{
		{ID: "first", Number: 101, Plan: 1, Verdict: "approve", State: "results_due",
			Parts: []part{{Key: "R1", State: "missing"}, {Key: "R2", State: "missing"}},
			Runs:  []binding{{ID: 7, Plan: 1, Part: "R1"}, {ID: 8, Plan: 1, Part: "R2"}}},
		{ID: "second", Number: 102, Plan: 1, Verdict: "approve", State: "results_due",
			Parts: []part{{Key: "R1", State: "missing"}}, Runs: []binding{{ID: 7, Plan: 1, Part: "R1"}}},
	}
	return s
}

func inboxTestLetter(id int64) letter {
	visible := false
	return letter{ID: id, Task: "first", Private: &visible, Body: "test reply", Status: "answered"}
}

func TestInboxPreservesIntermediateDecisionsAcrossSummaryAndPages(t *testing.T) {
	s := newInboxTestState()
	s.Data.Tasks[0].Parts[0].Request = 5
	s.Data.Tasks[0].History = []review{{ID: 5, Plan: 1, Key: "R1", When: "2026-03-02T10:00:00Z"}}
	fixture := serveInboxTestState(t, s)

	initResp, _ := inboxTestRead(t, "inbox", "-consumer", "worker")
	inboxTestRead(t, "ack", "-consumer", "worker", "-cursor", initResp.Cursor)

	// First decision: return. Notification is observed without ack (simulated delivery loss).
	s1 := cloneInboxTestState(s, 51, "return", "2026-03-02T10:01:00Z", "secret-return-reason")
	fixture.snapshot.Store(&s1)
	first, _ := inboxTestRead(t, "inbox", "-consumer", "worker")
	repeatFirst, _ := inboxTestRead(t, "inbox", "-consumer", "worker")
	if len(first.Changes) != 1 || first.Changes[0]["decision"] != "return" || repeatFirst.Cursor != first.Cursor || len(repeatFirst.Changes) != 1 {
		t.Fatalf("first decision or redelivery mismatch: first=%+v repeat=%+v", first, repeatFirst)
	}

	// Second decision on the exact same review before ack: approve.
	s2 := cloneInboxTestState(s1, 52, "approve", "2026-03-02T10:02:00Z", "secret-approve-reason")
	fixture.snapshot.Store(&s2)

	summary, _ := inboxTestRead(t, "inbox", "-summary", "-consumer", "worker")
	if summary.Unread != 2 || len(summary.Decisions) != 2 ||
		summary.Decisions[0].Decision != "approve" || summary.Decisions[1].Decision != "return" {
		t.Fatalf("summary collapsed intermediate decision: %+v", summary)
	}

	full, _ := inboxTestRead(t, "inbox", "-consumer", "worker")
	repeatFull, _ := inboxTestRead(t, "inbox", "-consumer", "worker")
	if len(full.Changes) != 2 || full.Changes[0]["decision"] != "return" || full.Changes[1]["decision"] != "approve" {
		t.Fatalf("full inbox collapsed intermediate decision: %+v", full.Changes)
	}
	if repeatFull.Cursor != full.Cursor {
		t.Fatal("repeated delivery changed cursor")
	}
	if diff := cmp.Diff(full.Changes, repeatFull.Changes); diff != "" {
		t.Fatalf("changes (-want +got):\n%s", diff)
	}

	// Paginated read matches full sequence while keeping new arrivals unread.
	page1, _ := inboxTestRead(t, "inbox", "-consumer", "worker", "-page-size", "1")
	requireUnacknowledgeable(t, page1)
	s3 := s2
	s3.Data.Rev = 53
	s3.Data.Letters = []letter{inboxTestLetter(12)}
	fixture.snapshot.Store(&s3)
	got, last := collectInboxPages(t, page1, "worker")
	if diff := cmp.Diff(full.Changes, got); diff != "" {
		t.Fatalf("changes (-want +got):\n%s", diff)
	}
	if _, err := runInboxTestCLI(t, "ack", "-consumer", "worker", "-cursor", first.Cursor); err == nil {
		t.Fatal("ack accepted superseded cursor from first decision")
	}
	for range 2 {
		inboxTestRead(t, "ack", "-consumer", "worker", "-cursor", last.Cursor)
	}
	if evFiles, _ := filepath.Glob(filepath.Join(fixture.dir, "*.events")); len(evFiles) != 0 {
		t.Fatalf("expected empty event log cleanup after ack, got %v", evFiles)
	}
	remaining, _ := inboxTestRead(t, "inbox", "-consumer", "worker")
	if len(remaining.Changes) != 1 || remaining.Changes[0]["letter"] != float64(12) {
		t.Fatalf("arrival lost after acking paged sequence: %+v", remaining)
	}
}

func TestInboxMaterializesEventsBeforeCursorAndSurvivesRollbackToAcked(t *testing.T) {
	s := newInboxTestState()
	s.Data.Tasks[0].Parts[0].Request = 5
	s.Data.Tasks[0].History = []review{{ID: 5, Plan: 1, Key: "R1", When: "2026-03-02T10:00:00Z"}}
	fixture := serveInboxTestState(t, s)

	initResp, _ := inboxTestRead(t, "inbox", "-consumer", "crasher")
	inboxTestRead(t, "ack", "-consumer", "crasher", "-cursor", initResp.Cursor)

	// Transition A -> B (return) -> A (pending, identical hash to acked state).
	s1 := cloneInboxTestState(s, 51, "return", "2026-03-02T10:01:00Z", "private-note-b")
	fixture.snapshot.Store(&s1)
	if resp, _ := inboxTestRead(t, "inbox", "-consumer", "crasher"); len(resp.Changes) != 1 {
		t.Fatalf("expected 1 transition event, got %+v", resp)
	}
	s2 := cloneInboxTestState(s, 52, "", "2026-03-02T10:00:00Z", "")
	fixture.snapshot.Store(&s2)
	both, _ := inboxTestRead(t, "inbox", "-consumer", "crasher")
	if len(both.Changes) != 2 || both.Changes[0]["status"] != "return" || both.Changes[1]["status"] != "pending" {
		t.Fatalf("A->B->A collapsed intermediate return: %+v", both.Changes)
	}

	// Simulate crash after materializing .events but before advancing Pending in .json.
	posFiles, _ := filepath.Glob(filepath.Join(fixture.dir, "*.json"))
	evFiles, _ := filepath.Glob(filepath.Join(fixture.dir, "*.events"))
	if len(posFiles) != 1 || len(evFiles) != 1 {
		t.Fatalf("expected 1 .json and 1 .events file, got pos=%v ev=%v", posFiles, evFiles)
	}
	evInfo, err := os.Stat(evFiles[0])
	if err != nil || evInfo.Mode().Perm()&0077 != 0 {
		t.Fatalf("unexpected .events permissions: %v", err)
	}
	evRaw, err := os.ReadFile(evFiles[0])
	if err != nil || strings.Contains(string(evRaw), "private-note-b") || strings.Contains(string(evRaw), "crasher") {
		t.Fatalf("event log leaked sensitive text: %v %s", err, string(evRaw))
	}
	var pos delivery.Position
	rawPos, err := os.ReadFile(posFiles[0])
	if err != nil || json.Unmarshal(rawPos, &pos) != nil {
		t.Fatalf("read position: %v", err)
	}
	pos.Pending = delivery.Checkpoint{}
	if err := pos.Save(posFiles[0]); err != nil {
		t.Fatal(err)
	}

	recovered, _ := inboxTestRead(t, "inbox", "-consumer", "crasher")
	if len(recovered.Changes) != 2 || recovered.Changes[0]["status"] != "return" || recovered.Changes[1]["status"] != "pending" {
		t.Fatalf("crash recovery lost or duplicated materialized events: %+v", recovered.Changes)
	}
	inboxTestRead(t, "ack", "-consumer", "crasher", "-cursor", recovered.Cursor)
	if after, _ := inboxTestRead(t, "inbox", "-consumer", "crasher"); len(after.Changes) != 0 {
		t.Fatalf("expected empty inbox after ack, got %+v", after.Changes)
	}
}

func cloneInboxTestState(base state, rev int64, decision, when, reason string) state {
	out := base
	out.Data.Rev = rev
	out.Data.Tasks = append([]task(nil), base.Data.Tasks...)
	out.Data.Tasks[0].History = append([]review(nil), base.Data.Tasks[0].History...)
	out.Data.Tasks[0].History[0].Decision = decision
	out.Data.Tasks[0].History[0].When = when
	out.Data.Tasks[0].History[0].Reason = reason
	return out
}

func TestInboxSummaryCursorCompatibleWithAck(t *testing.T) {
	s := newInboxTestState()
	s.Data.Letters = []letter{inboxTestLetter(10)}
	fixture := serveInboxTestState(t, s)

	summary, _ := inboxTestRead(t, "inbox", "-summary", "-consumer", "summary-worker")
	if summary.Kind != "inbox_summary" || summary.Unread != 3 || summary.Cursor == "" {
		t.Fatalf("expected inbox_summary with unread=3 and non-empty cursor, got %+v", summary)
	}
	repeat, _ := inboxTestRead(t, "inbox", "-summary", "-consumer", "summary-worker")
	if repeat.Cursor != summary.Cursor || repeat.Unread != summary.Unread {
		t.Fatalf("repeated summary must return stable cursor: first=%+v repeat=%+v", summary, repeat)
	}

	// Arrival after summary but before ack must NOT be swallowed when acking summary.Cursor.
	newer := s
	newer.Data.Rev++
	newer.Data.Letters = append(append([]letter(nil), s.Data.Letters...), inboxTestLetter(11))
	fixture.snapshot.Store(&newer)

	inboxTestRead(t, "ack", "-consumer", "summary-worker", "-cursor", summary.Cursor)
	// Idempotent re-ack with the same cursor succeeds.
	inboxTestRead(t, "ack", "-consumer", "summary-worker", "-cursor", summary.Cursor)

	afterSummary, _ := inboxTestRead(t, "inbox", "-summary", "-consumer", "summary-worker")
	if afterSummary.Unread != 1 || afterSummary.Cursor == "" || afterSummary.Cursor == summary.Cursor {
		t.Fatalf("expected only arrival unread=1 with new cursor after ack, got %+v", afterSummary)
	}
	inboxTestRead(t, "ack", "-consumer", "summary-worker", "-cursor", afterSummary.Cursor)

	emptySummary, _ := inboxTestRead(t, "inbox", "-summary", "-consumer", "summary-worker")
	if emptySummary.Unread != 0 || emptySummary.Cursor != afterSummary.Cursor {
		t.Fatalf("expected unread=0 and last acked cursor after full ack, got %+v", emptySummary)
	}
}
