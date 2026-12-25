package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"

	"vernier/internal/desk"
)

type attentionEntryFixture struct {
	ID             int64  `json:"id"`
	SourceLetterID int64  `json:"source_letter_id"`
	SourceURI      string `json:"source_uri"`
	Status         string `json:"status"`
	AssignedRunID  int64  `json:"assigned_run_id,omitempty"`
	OutcomeKind    string `json:"outcome_kind,omitempty"`
	OutcomeRef     string `json:"-"`
}

type attentionContractStore struct {
	mu      sync.Mutex
	entries []*attentionEntryFixture
}

func newAttentionContractServer(t *testing.T) string {
	t.Helper()
	store := &attentionContractStore{
		entries: []*attentionEntryFixture{
			{ID: 1, SourceLetterID: 1460, SourceURI: "vernier://self/this/-/letters/1460", Status: "waiting_worker", AssignedRunID: 2097},
			{ID: 2, SourceLetterID: 1461, SourceURI: "vernier://self/this/-/letters/1461", Status: "waiting_worker", AssignedRunID: 2098},
		},
	}
	srv := httptest.NewServer(http.HandlerFunc(store.serveHTTP))
	t.Cleanup(srv.Close)
	return strings.TrimPrefix(srv.URL, "http://127.0.0.1:")
}

func (s *attentionContractStore) serveHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("X-VRN-Desk") != "1" || r.Header.Get("X-VRN-Actor") != "agent" {
		http.Error(w, "missing agent headers", http.StatusForbidden)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	s.mu.Lock()
	defer s.mu.Unlock()

	if r.Method == http.MethodGet && r.URL.Path == "/api/tasks/VRN-1209/attention" {
		s.handleList(w, r)
		return
	}
	if r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/api/tasks/VRN-1209/attention/") && strings.HasSuffix(r.URL.Path, "/resolve") {
		s.handleResolve(w, r)
		return
	}
	w.WriteHeader(http.StatusNotFound)
}

func (s *attentionContractStore) handleList(w http.ResponseWriter, r *http.Request) {
	wantRun := r.URL.Query().Get("run_id")
	wantStatus := r.URL.Query().Get("status")
	filtered := make([]attentionEntryFixture, 0, len(s.entries))
	byStatus := map[string]int{}
	for _, e := range s.entries {
		if wantRun != "" && strconv.FormatInt(e.AssignedRunID, 10) != wantRun {
			continue
		}
		if wantStatus != "" && e.Status != wantStatus {
			continue
		}
		filtered = append(filtered, *e)
		byStatus[e.Status]++
	}
	_ = json.NewEncoder(w).Encode(map[string]any{
		"task_id": "11111111-1111-1111-1111-111111111111",
		"entries": filtered,
		"summary": map[string]any{"total": len(filtered), "by_status": byStatus},
	})
}

func (s *attentionContractStore) handleResolve(w http.ResponseWriter, r *http.Request) {
	idPart := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/tasks/VRN-1209/attention/"), "/resolve")
	attID, err := strconv.ParseInt(idPart, 10, 64)
	if err != nil {
		http.Error(w, "bad id", http.StatusBadRequest)
		return
	}
	var req struct {
		RunID      int64  `json:"run_id"`
		Outcome    string `json:"outcome"`
		OutcomeRef string `json:"outcome_ref"`
		Body       string `json:"body"`
		Reason     string `json:"reason"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "bad json", http.StatusBadRequest)
		return
	}
	target := s.findEntry(attID)
	if target == nil {
		writeAttentionProblem(w, http.StatusNotFound, "attention entry not found")
		return
	}
	if target.AssignedRunID != req.RunID {
		writeAttentionProblem(w, http.StatusForbidden, "run_id does not own attention entry")
		return
	}
	idempotent, conflict := applyAttentionResolve(target, req.Outcome, req.OutcomeRef)
	if conflict {
		writeAttentionProblem(w, http.StatusConflict, "attention entry already resolved with different outcome")
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{
		"task_id":          "11111111-1111-1111-1111-111111111111",
		"attention_id":     target.ID,
		"source_letter_id": target.SourceLetterID,
		"source_uri":       target.SourceURI,
		"run_id":           req.RunID,
		"status":           target.Status,
		"outcome":          target.OutcomeKind,
		"outcome_ref":      target.OutcomeRef,
		"idempotent":       idempotent,
		"rev":              11681,
	})
}

func (s *attentionContractStore) findEntry(id int64) *attentionEntryFixture {
	for _, e := range s.entries {
		if e.ID == id {
			return e
		}
	}
	return nil
}

func applyAttentionResolve(target *attentionEntryFixture, outcome, ref string) (idempotent, conflict bool) {
	if target.Status != "waiting_worker" {
		if target.OutcomeKind == outcome && target.OutcomeRef == ref {
			return true, false
		}
		return false, true
	}
	target.OutcomeKind = outcome
	target.OutcomeRef = ref
	switch outcome {
	case "answered":
		target.Status = "replied"
	case "incorporated":
		target.Status = "completed"
	default:
		target.Status = "escalated"
	}
	return false, false
}

func writeAttentionProblem(w http.ResponseWriter, code int, detail string) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]any{"detail": detail})
}

func TestAttentionCLIIntegrationListAndResolveFlow(t *testing.T) {
	port := newAttentionContractServer(t)

	// List filtered by run_id through `vrn agent` prefix.
	var out bytes.Buffer
	err := runWithProgram(context.Background(), "/usr/local/bin/vrn", []string{
		"agent", "-port", port, "attention", "list", "VRN-1209", "-run", "2097", "-status", "waiting_worker",
	}, strings.NewReader(""), &out)
	if err != nil {
		t.Fatalf("vrn agent attention list failed: %v", err)
	}
	var listResp struct {
		Entries []attentionEntryFixture `json:"entries"`
	}
	if err := json.Unmarshal(out.Bytes(), &listResp); err != nil || len(listResp.Entries) != 1 || listResp.Entries[0].ID != 1 {
		t.Fatalf("unexpected list response: %s (%v)", out.String(), err)
	}

	// Wrong run_id fails with 403 detail.
	out.Reset()
	err = run(context.Background(), []string{
		"-port", port, "attention", "resolve", "VRN-1209", "-id", "2", "-run", "2097", "-outcome", "incorporated", "-ref", "commit:abcdef1",
	}, strings.NewReader(""), &out)
	if err == nil || !strings.Contains(err.Error(), "run_id does not own attention entry") {
		t.Fatalf("expected 403 ownership error, got: %v", err)
	}

	// Resolve entry 1, replay idempotently, reject conflicting second outcome.
	out.Reset()
	err = run(context.Background(), []string{
		"-port", port, "attention", "resolve", "VRN-1209", "-id", "1", "-run", "2097", "-outcome", "incorporated", "-ref", "commit:abcdef1",
	}, strings.NewReader(""), &out)
	if err != nil || !strings.Contains(out.String(), `"status":"completed"`) || !strings.Contains(out.String(), `"idempotent":false`) {
		t.Fatalf("attention resolve failed: out=%q err=%v", out.String(), err)
	}

	out.Reset()
	err = run(context.Background(), []string{
		"-port", port, "attention", "resolve", "VRN-1209", "-id", "1", "-run", "2097", "-outcome", "incorporated", "-ref", "commit:abcdef1",
	}, strings.NewReader(""), &out)
	if err != nil || !strings.Contains(out.String(), `"idempotent":true`) {
		t.Fatalf("idempotent resolve replay failed: out=%q err=%v", out.String(), err)
	}

	out.Reset()
	err = run(context.Background(), []string{
		"-port", port, "attention", "resolve", "VRN-1209", "-id", "1", "-run", "2097", "-outcome", "blocked", "-reason", "conflict",
	}, strings.NewReader(""), &out)
	if err == nil || !strings.Contains(err.Error(), "already resolved with different outcome") {
		t.Fatalf("expected 409 conflict error, got: %v", err)
	}

	// After resolve, waiting_worker list for run 2097 is empty.
	out.Reset()
	err = run(context.Background(), []string{
		"-port", port, "attention", "list", "VRN-1209", "-run", "2097", "-status", "waiting_worker",
	}, strings.NewReader(""), &out)
	if err != nil {
		t.Fatalf("post-resolve list failed: %v", err)
	}
	listResp.Entries = nil
	if err := json.Unmarshal(out.Bytes(), &listResp); err != nil || len(listResp.Entries) != 0 {
		t.Fatalf("expected 0 waiting_worker entries after resolve, got: %s", out.String())
	}
}

func TestAttentionCLIIntegrationLiveDeskList(t *testing.T) {
	srv, _ := workflowDesk(t)
	port := strconv.Itoa(srv.Listener.Addr().(*net.TCPAddr).Port)

	var briefBuf bytes.Buffer
	if err := run(t.Context(), []string{"-port", port, "brief"}, strings.NewReader(""), &briefBuf); err != nil {
		t.Fatalf("brief: %v", err)
	}
	var brief workflowReply
	if err := json.Unmarshal(briefBuf.Bytes(), &brief); err != nil {
		t.Fatalf("decode brief: %v", err)
	}

	user := localOperator(srv.Listener.Addr().(*net.TCPAddr).Port)
	t.Cleanup(user.http.CloseIdleConnections)
	raw, _ := json.Marshal(desk.Command{Action: "create", Rev: brief.Rev, Title: "Attention live list", Repo: brief.Project})
	if err := user.exchange(t.Context(), raw, &struct{}{}); err != nil {
		t.Fatalf("create task: %v", err)
	}

	var inboxBuf bytes.Buffer
	if err := run(t.Context(), []string{"-port", port, "inbox"}, strings.NewReader(""), &inboxBuf); err != nil {
		t.Fatalf("inbox: %v", err)
	}
	var inbox workflowReply
	if err := json.Unmarshal(inboxBuf.Bytes(), &inbox); err != nil {
		t.Fatalf("decode inbox: %v", err)
	}
	taskKey := inbox.change(t, "task", 0, "needs_plan").Task

	var out bytes.Buffer
	if err := run(t.Context(), []string{"-port", port, "attention", "list", taskKey}, strings.NewReader(""), &out); err != nil {
		t.Fatalf("live desk attention list failed: %v", err)
	}
	var resp struct {
		TaskID  string `json:"task_id"`
		Entries []any  `json:"entries"`
		Summary struct {
			Status string `json:"status"`
			Total  int    `json:"total"`
		} `json:"summary"`
	}
	if err := json.Unmarshal(out.Bytes(), &resp); err != nil {
		t.Fatalf("decode attention list response: %v (raw=%s)", err, out.String())
	}
	if resp.TaskID == "" || len(resp.Entries) != 0 || resp.Summary.Status != "empty" || resp.Summary.Total != 0 {
		t.Fatalf("unexpected live desk attention list response: %+v", resp)
	}

	out.Reset()
	if err := run(t.Context(), []string{"-port", port, "attention", "list", "VRN-99999"}, strings.NewReader(""), &out); err == nil {
		t.Fatalf("expected 404 error for nonexistent task, got nil (out=%s)", out.String())
	}
}
