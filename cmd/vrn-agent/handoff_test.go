package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
)

func runJSON(t *testing.T, port string, args ...string) (object, string) {
	t.Helper()
	var buf bytes.Buffer
	full := append([]string{"-port", port}, args...)
	if err := run(t.Context(), full, strings.NewReader(""), &buf); err != nil {
		t.Fatalf("vrn-agent %v: %v", args, err)
	}
	var got object
	if err := json.Unmarshal(buf.Bytes(), &got); err != nil {
		t.Fatalf("decode %v: %v (%s)", args, err, buf.String())
	}
	return got, buf.String()
}

func runFail(t *testing.T, port string, args ...string) error {
	t.Helper()
	var buf bytes.Buffer
	full := append([]string{"-port", port}, args...)
	err := run(t.Context(), full, strings.NewReader(""), &buf)
	if err == nil {
		t.Fatalf("expected failure for %v, got %s", args, buf.String())
	}
	return err
}

func TestConsultReadOnlyAndPublicBoundary(t *testing.T) {
	var s state
	if err := json.Unmarshal([]byte(sample), &s); err != nil {
		t.Fatal(err)
	}
	s.Data.Tasks[0].Runs = []binding{{ID: 7, Plan: 1, Part: "R1", Root: "/tmp/wt", Branch: "feat/one", Base: "abc", Holder: "alice"}}
	// Letter 21 is private; letter 22 replies to hidden private parent 21; letter 23 replies to public 22.
	s.Data.Letters[0].Body = "TOP-SECRET-PRIVATE-MAIL"
	s.Data.Letters[1].Parent = 21
	s.Data.Letters[2].Parent = 22
	s.Data.Letters[2].Task = "u"
	rawState, _ := json.Marshal(s)

	var posts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/api/state" {
			posts.Add(1)
			http.Error(w, "unexpected mutation", 500)
			return
		}
		_, _ = io.WriteString(w, string(rawState))
	}))
	defer srv.Close()
	port := strings.TrimPrefix(srv.URL, "http://127.0.0.1:")

	got, raw := runJSON(t, port, "consult", "VRN-102", "-part", "R1", "-to", "bob")
	if posts.Load() != 0 {
		t.Fatalf("read-only consult performed %d mutations", posts.Load())
	}
	if got["mode"] != "consult" || got["write_access"] != false || got["recipient"] != "bob" {
		t.Fatalf("unexpected consult header: %+v", got)
	}
	if strings.Contains(raw, "TOP-SECRET-PRIVATE-MAIL") || strings.Contains(raw, `"parent":21`) || strings.Contains(raw, "#msg-21") {
		t.Fatalf("private letter or hidden parent leaked in consult: %s", raw)
	}
	discussion, ok := got["discussion"].([]any)
	if !ok || len(discussion) != 2 {
		t.Fatalf("expected 2 public discussion entries, got %+v", got["discussion"])
	}
	first := discussion[0].(map[string]any)
	second := discussion[1].(map[string]any)
	if first["parent"] != nil || second["parent"] != float64(22) {
		t.Fatalf("unexpected parent visibility: first=%+v second=%+v", first, second)
	}
	runs := got["runs"].([]any)
	if len(runs) != 1 || runs[0].(map[string]any)["holder"] != "alice" {
		t.Fatalf("active run holder altered: %+v", runs)
	}

	// Replying to a private letter in consult must be rejected before POST.
	runFail(t, port, "consult", "VRN-102", "-rev", "4", "-reply", "21", "-body", "Trying private reply")
	if posts.Load() != 0 {
		t.Fatalf("invalid private reply sent %d requests", posts.Load())
	}
}

func TestConsultAndHandoffEndToEndWorkflow(t *testing.T) {
	srv, repo := workflowDesk(t)
	port := strings.TrimPrefix(srv.URL, "http://127.0.0.1:")

	checkoutGit(t, repo, "switch", "-c", "feat/alice")
	bobWT := filepath.Join(t.TempDir(), "bob")
	checkoutGit(t, repo, "worktree", "add", "-b", "feat/bob", bobWT, "main")

	// Create task, plan, approve, and add both private and public mail + unanswered question.
	st := readWorkflowState(t, srv)
	taskID := deskPost(t, srv, object{"action": "create", "rev": st.Rev, "repo": st.Project, "title": "Handoff CLI"})
	st = readWorkflowState(t, srv)
	deskPost(t, srv, object{
		"action": "plan", "rev": st.Rev, "task": taskID,
		"rows": []object{
			{"text": "CSV parser", "paths": []string{"reports/csv/"}},
			{"text": "Excel parser", "paths": []string{"reports/excel/"}},
		},
	})
	st = readWorkflowState(t, srv)
	deskPost(t, srv, object{"action": "approve", "rev": st.Rev, "id": st.Request})
	st = readWorkflowState(t, srv)
	deskPost(t, srv, object{"action": "receive", "rev": st.Rev, "task": taskID, "title": "Private CEO note", "body": "PRIVATE-DO-NOT-LEAK", "sender": "Owner", "private": true})
	st = readWorkflowState(t, srv)
	deskPost(t, srv, object{"action": "receive", "rev": st.Rev, "task": taskID, "title": "Public design", "body": "Use streaming CSV reader", "sender": "Lead"})
	st = readWorkflowState(t, srv)
	deskPost(t, srv, object{"action": "ask", "rev": st.Rev, "task": taskID, "title": "CSV dialect", "body": "RFC 4180?", "options": []string{"yes", "custom"}})

	// Alice starts R1.
	st = readWorkflowState(t, srv)
	started, _ := runJSON(t, port, "start", "VRN-101", "-rev", fmt.Sprint(st.Rev), "-part", "R1", "-holder", "alice")
	run1 := int64(started["run"].(float64))
	if run1 <= 0 || started["holder"] != "alice" {
		t.Fatalf("unexpected start output: %+v", started)
	}

	// Create staged and untracked uncommitted changes in alice's worktree.
	csvDir := filepath.Join(repo, "reports", "csv")
	if err := os.MkdirAll(csvDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(csvDir, "wip.csv"), []byte("a,b\n"), 0600); err != nil {
		t.Fatal(err)
	}
	checkoutGit(t, repo, "add", "--", "reports/csv/wip.csv")
	if err := os.WriteFile(filepath.Join(csvDir, "untracked.csv"), []byte("c,d\n"), 0600); err != nil {
		t.Fatal(err)
	}

	// 1) Read-only consult and public consult message keep alice as sole owner and hide private mail.
	consultRO, consultRORaw := runJSON(t, port, "consult", "VRN-101", "-part", "R1", "-to", "bob")
	if consultRO["mode"] != "consult" || consultRO["write_access"] != false || strings.Contains(consultRORaw, "PRIVATE-DO-NOT-LEAK") {
		t.Fatalf("bad read-only consult: %s", consultRORaw)
	}
	st = readWorkflowState(t, srv)
	consultPost, consultPostRaw := runJSON(t, port, "consult", "VRN-101", "-rev", fmt.Sprint(st.Rev), "-part", "R1", "-to", "bob", "-holder", "alice", "-body", "Check CSV quoting")
	if consultPost["write_access"] != false || consultPost["letter"] == nil || strings.Contains(consultPostRaw, "PRIVATE-DO-NOT-LEAK") {
		t.Fatalf("bad consult post: %s", consultPostRaw)
	}
	nextAfterConsult, _ := runJSON(t, port, "next", "VRN-101")
	if runs := nextAfterConsult["runs"].([]any); len(runs) != 1 || runs[0].(map[string]any)["holder"] != "alice" {
		t.Fatalf("consult changed active run: %+v", nextAfterConsult)
	}

	// 2) handoff show displays recipient, part, plan, worktree, uncommitted changes, blockers, and NO private mail.
	preview, previewRaw := runJSON(t, port, "handoff", "show", "VRN-101", "-run", fmt.Sprint(run1), "-part", "R1", "-to", "bob", "-holder", "alice")
	if strings.Contains(previewRaw, "PRIVATE-DO-NOT-LEAK") || strings.Contains(previewRaw, "Private CEO note") {
		t.Fatalf("private mail leaked into handoff preview: %s", previewRaw)
	}
	if preview["mode"] != "handoff" || preview["recipient"] != "bob" || preview["from"] != "alice" || preview["part"] != "R1" || preview["plan"] != float64(1) {
		t.Fatalf("incomplete handoff preview header: %+v", preview)
	}
	uncommitted := preview["uncommitted"].(map[string]any)
	if uncommitted["dirty"] != true || uncommitted["staged"] != true {
		t.Fatalf("expected dirty+staged in handoff preview: %+v", uncommitted)
	}
	rawPaths := uncommitted["paths"].([]any)
	gotPaths := make([]string, 0, len(rawPaths))
	for _, p := range rawPaths {
		gotPaths = append(gotPaths, p.(string))
	}
	if !slices.Contains(gotPaths, "reports/csv/wip.csv") || !slices.Contains(gotPaths, "reports/csv/untracked.csv") {
		t.Fatalf("missing uncommitted paths in handoff preview: %v", gotPaths)
	}
	blockers := preview["blockers"].(map[string]any)
	if len(blockers["active_runs"].([]any)) != 1 || len(blockers["questions"].([]any)) != 1 {
		t.Fatalf("expected active_runs and public question blockers: %+v", blockers)
	}

	// 3) handoff offer -> visible in next & context -> bob declines -> alice keeps run1 unchanged.
	st = readWorkflowState(t, srv)
	offered1, _ := runJSON(t, port, "handoff", "offer", "VRN-101", "-rev", fmt.Sprint(st.Rev), "-run", fmt.Sprint(run1), "-part", "R1", "-to", "bob", "-holder", "alice", "-body", "Take over parser")
	handoff1 := int64(offered1["handoff"].(float64))

	nextPending, nextPendingRaw := runJSON(t, port, "next", "VRN-101")
	if len(nextPending["handoffs"].([]any)) != 1 || strings.Contains(nextPendingRaw, "PRIVATE-DO-NOT-LEAK") {
		t.Fatalf("expected pending handoff in next without private mail: %s", nextPendingRaw)
	}
	ctxPending, ctxPendingRaw := runJSON(t, port, "context", "VRN-101")
	if len(ctxPending["handoffs"].([]any)) != 1 || strings.Contains(ctxPendingRaw, "PRIVATE-DO-NOT-LEAK") {
		t.Fatalf("expected pending handoff in context without private mail: %s", ctxPendingRaw)
	}

	st = readWorkflowState(t, srv)
	runJSON(t, port, "handoff", "decline", "VRN-101", "-rev", fmt.Sprint(st.Rev), "-handoff", fmt.Sprint(handoff1), "-holder", "bob", "-body", "Busy")
	nextAfterDecline, _ := runJSON(t, port, "next", "VRN-101")
	if nextAfterDecline["handoffs"] != nil || nextAfterDecline["holder"] != "alice" {
		t.Fatalf("decline did not preserve alice as owner: %+v", nextAfterDecline)
	}
	runJSON(t, port, "check-write", "VRN-101", "-run", fmt.Sprint(run1), "-part", "R1", "-path", "reports/csv/wip.csv")

	// 4) Re-offer -> bob accepts atomically in bobWT -> old run revoked, new run bounded by same plan paths.
	acceptHandoffAndSubmitCSV(t, srv, port, run1, bobWT, repo)
}

func acceptHandoffAndSubmitCSV(t *testing.T, srv *httptest.Server, port string, run1 int64, bobWT, repo string) {
	t.Helper()
	st := readWorkflowState(t, srv)
	offered2, _ := runJSON(t, port, "handoff", "offer", "VRN-101", "-rev", fmt.Sprint(st.Rev), "-run", fmt.Sprint(run1), "-part", "R1", "-to", "bob", "-holder", "alice")
	handoff2 := int64(offered2["handoff"].(float64))

	t.Chdir(bobWT)
	st = readWorkflowState(t, srv)
	runFail(t, port, "handoff", "accept", "VRN-101", "-rev", fmt.Sprint(st.Rev), "-handoff", fmt.Sprint(handoff2), "-holder", "bob")
	runFail(t, port, "handoff", "accept", "VRN-101", "-rev", fmt.Sprint(st.Rev), "-handoff", fmt.Sprint(handoff2), "-holder", "mallory", "-accept")

	accepted, _ := runJSON(t, port, "handoff", "accept", "VRN-101", "-rev", fmt.Sprint(st.Rev), "-handoff", fmt.Sprint(handoff2), "-holder", "bob", "-accept")
	run2 := int64(accepted["run"].(float64))
	if run2 <= 0 || run2 == run1 || accepted["holder"] != "bob" || accepted["status"] != "accepted" {
		t.Fatalf("unexpected handoff accept output: %+v", accepted)
	}

	nextBob, _ := runJSON(t, port, "next", "VRN-101")
	if nextBob["resume"] != float64(run2) || nextBob["holder"] != "bob" || nextBob["handoffs"] != nil {
		t.Fatalf("next did not reflect new owner bob: %+v", nextBob)
	}

	// Old run is immediately rejected by check-write and submit.
	t.Chdir(repo)
	aliceHead := checkoutGit(t, repo, "rev-parse", "HEAD")
	st = readWorkflowState(t, srv)
	runFail(t, port, "check-write", "VRN-101", "-run", fmt.Sprint(run1), "-part", "R1", "-path", "reports/csv/wip.csv")
	runFail(t, port, "submit", "VRN-101", "-rev", fmt.Sprint(st.Rev), "-part", "R1", "-run", fmt.Sprint(run1), "-sha", aliceHead, "-holder", "alice", "-body", "stale")

	// Bob passes check-write inside reports/csv/, fails outside, and submits successfully.
	t.Chdir(bobWT)
	runFail(t, port, "check-write", "VRN-101", "-run", fmt.Sprint(run2), "-part", "R1", "-path", "reports/excel/bad.xlsx")
	cw, _ := runJSON(t, port, "check-write", "VRN-101", "-run", fmt.Sprint(run2), "-part", "R1", "-path", "reports/csv/final.csv")
	if cw["allowed"] != true || cw["run"] != float64(run2) {
		t.Fatalf("unexpected check-write for bob: %+v", cw)
	}
	bobFile := filepath.Join(bobWT, "reports", "csv", "final.csv")
	if err := os.MkdirAll(filepath.Dir(bobFile), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bobFile, []byte("done\n"), 0600); err != nil {
		t.Fatal(err)
	}
	checkoutGit(t, bobWT, "add", "--", "reports/csv/final.csv")
	checkoutGit(t, bobWT, "commit", "-m", "feat: finish csv")
	bobHead := checkoutGit(t, bobWT, "rev-parse", "HEAD")
	st = readWorkflowState(t, srv)
	sub, _ := runJSON(t, port, "submit", "VRN-101", "-rev", fmt.Sprint(st.Rev), "-part", "R1", "-run", fmt.Sprint(run2), "-sha", bobHead, "-holder", "bob", "-body", "Finished CSV after handoff")
	if sub["request"] == nil {
		t.Fatalf("unexpected submit output: %+v", sub)
	}
}

func TestHandoffAcceptBlockedWhenWorktreeHeldByOtherRun(t *testing.T) {
	srv, repo := workflowDesk(t)
	port := strings.TrimPrefix(srv.URL, "http://127.0.0.1:")

	checkoutGit(t, repo, "switch", "-c", "feat/alice")
	carolWT := filepath.Join(t.TempDir(), "carol")
	checkoutGit(t, repo, "worktree", "add", "-b", "feat/carol", carolWT, "main")

	st := readWorkflowState(t, srv)
	taskID := deskPost(t, srv, object{"action": "create", "rev": st.Rev, "repo": st.Project, "title": "Occupied worktree"})
	st = readWorkflowState(t, srv)
	deskPost(t, srv, object{
		"action": "plan", "rev": st.Rev, "task": taskID,
		"rows": []object{
			{"text": "CSV", "paths": []string{"reports/csv/"}},
			{"text": "Excel", "paths": []string{"reports/excel/"}},
		},
	})
	st = readWorkflowState(t, srv)
	deskPost(t, srv, object{"action": "approve", "rev": st.Rev, "id": st.Request})

	st = readWorkflowState(t, srv)
	s1, _ := runJSON(t, port, "start", "VRN-101", "-rev", fmt.Sprint(st.Rev), "-part", "R1", "-holder", "alice")
	run1 := int64(s1["run"].(float64))

	t.Chdir(carolWT)
	st = readWorkflowState(t, srv)
	runJSON(t, port, "start", "VRN-101", "-rev", fmt.Sprint(st.Rev), "-part", "R2", "-holder", "carol")

	t.Chdir(repo)
	st = readWorkflowState(t, srv)
	off, _ := runJSON(t, port, "handoff", "offer", "VRN-101", "-rev", fmt.Sprint(st.Rev), "-run", fmt.Sprint(run1), "-part", "R1", "-to", "bob", "-holder", "alice")
	handoffID := int64(off["handoff"].(float64))

	// Bob tries to accept into carol's occupied worktree/branch -> must fail without revoking alice's run.
	t.Chdir(carolWT)
	st = readWorkflowState(t, srv)
	runFail(t, port, "handoff", "accept", "VRN-101", "-rev", fmt.Sprint(st.Rev), "-handoff", fmt.Sprint(handoffID), "-holder", "bob", "-accept")

	t.Chdir(repo)
	nextAfter, _ := runJSON(t, port, "next", "VRN-101")
	if nextAfter["resume"] != float64(run1) || nextAfter["holder"] != "alice" || len(nextAfter["handoffs"].([]any)) != 1 {
		t.Fatalf("failed accept altered state: %+v", nextAfter)
	}
}

type workflowStateSummary struct {
	Rev     int64
	Project string
	Request int64
}

func readWorkflowState(t *testing.T, srv *httptest.Server) workflowStateSummary {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), "GET", srv.URL+"/api/state", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-VRN-Desk", "1")
	if tok := readWorkflowOperatorToken(); tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	res, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		body, _ := io.ReadAll(res.Body)
		t.Fatalf("GET /api/state: %d %s", res.StatusCode, body)
	}
	var parsed state
	if err := json.NewDecoder(res.Body).Decode(&parsed); err != nil {
		t.Fatal(err)
	}
	out := workflowStateSummary{Rev: parsed.Data.Rev, Project: parsed.Project}
	if len(parsed.Data.Tasks) > 0 {
		out.Request = parsed.Data.Tasks[0].Request
	}
	return out
}

func deskPost(t *testing.T, srv *httptest.Server, payload object) string {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequestWithContext(t.Context(), "POST", srv.URL+"/api/action", bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-VRN-Desk", "1")
	if tok := readWorkflowOperatorToken(); tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	req.Header.Set("Origin", srv.URL)
	req.Header.Set("Content-Type", "application/json")
	res, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	if res.StatusCode != 200 {
		t.Fatalf("POST /api/action %s: HTTP %d: %s", raw, res.StatusCode, body)
	}
	var out struct {
		Task string `json:"task"`
	}
	_ = json.Unmarshal(body, &out)
	return out.Task
}
