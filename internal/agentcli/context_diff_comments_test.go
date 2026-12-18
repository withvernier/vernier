package agentcli

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

func TestContextSinceDeliversDiffCommentsOnL3Return(t *testing.T) {
	var mu sync.Mutex
	var currentState state
	currentState.Project = "proj"
	currentState.Repos = map[string]struct{ Path, Branch string }{}
	currentState.Data.Rev = 10
	currentState.Data.Tasks = []task{{
		ID:      "task-310",
		Number:  310,
		Title:   "Inline diff comments",
		Kind:    "work",
		Repo:    "",
		Branch:  "main",
		State:   "results_due",
		Verdict: "approve",
		Plan:    2,
		Request: 596,
		Parts: []part{{
			Key:     "R1",
			Text:    "Добавить построчные комментарии (file:line + sha)",
			Paths:   []string{"internal/desk/work_submit.go"},
			Version: 2,
			State:   "review",
			Request: 601,
		}},
		History: []review{
			{ID: 601, Plan: 2, Key: "R1", Ref: "sha256:aaa", Commits: map[string]string{"proj": "abcdef1234567890"}},
			{ID: 596, Plan: 2, Ref: "sha256:plan2", Decision: "approve"},
		},
	}}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		snap := currentState
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(snap)
	}))
	defer srv.Close()

	c := client{origin: srv.URL, http: srv.Client()}

	// 1. Full context before L3 return has no diff_comments.
	fullResp, err := c.taskContext(context.Background(), []string{"VRN-310", "--part", "R1"})
	if err != nil {
		t.Fatalf("initial taskContext failed: %v", err)
	}
	cursor1, _ := fullResp["cursor"].(string)
	if cursor1 == "" {
		t.Fatalf("expected non-empty cursor in full response: %+v", fullResp)
	}
	work1, _ := fullResp["work"].(object)
	if _, has := work1["diff_comments"]; has {
		t.Fatalf("expected no diff_comments before return, got %+v", work1["diff_comments"])
	}

	// 2. Operator returns R1 with inline diff comment (file:line + sha).
	mu.Lock()
	currentState.Data.Rev = 11
	dc := diffComment{
		ID:         77,
		FilePath:   "internal/desk/work_submit.go",
		LineNumber: 82,
		LineKey:    "internal/desk/work_submit.go:19",
		CommitSHA:  "abcdef1234567890",
		Body:       "Проверьте сохранение commit_sha при возврате L3",
		Author:     "Вы",
		CreatedAt:  "2026-12-16T11:20:00Z",
	}
	currentState.Data.Tasks[0].Parts[0].State = "returned"
	currentState.Data.Tasks[0].Parts[0].Reason = "Поправьте строку 82"
	currentState.Data.Tasks[0].Parts[0].DiffComments = []diffComment{dc}
	currentState.Data.Tasks[0].History[0].Decision = "return"
	currentState.Data.Tasks[0].History[0].Reason = "Поправьте строку 82"
	currentState.Data.Tasks[0].History[0].DiffComments = []diffComment{dc}
	mu.Unlock()

	// 3. Delta context --since delivers work with diff_comments (both top-level and per-part).
	deltaResp, err := c.taskContext(context.Background(), []string{"VRN-310", "--part", "R1", "--since", cursor1})
	if err != nil {
		t.Fatalf("delta taskContext --since failed: %v", err)
	}
	if deltaResp["mode"] != "delta" {
		t.Fatalf("expected delta mode, got %v", deltaResp["mode"])
	}
	work2, ok := deltaResp["work"].(object)
	if !ok {
		t.Fatalf("expected work delta after L3 return, got %+v", deltaResp)
	}
	topComments, ok := work2["diff_comments"].([]object)
	if !ok || len(topComments) != 1 {
		t.Fatalf("expected 1 top-level work.diff_comments, got %+v", work2["diff_comments"])
	}
	got := topComments[0]
	if got["file_path"] != "internal/desk/work_submit.go" ||
		got["line_number"] != 82 ||
		got["commit_sha"] != "abcdef1234567890" ||
		got["part"] != "R1" ||
		got["request"] != int64(601) {
		t.Fatalf("unexpected diff_comment payload: %+v", got)
	}
	parts2, _ := work2["parts"].([]object)
	if len(parts2) != 1 {
		t.Fatalf("expected 1 part, got %+v", parts2)
	}
	partComments, _ := parts2[0]["diff_comments"].([]object)
	if len(partComments) != 1 || partComments[0]["body"] != dc.Body {
		t.Fatalf("expected part diff_comments to match, got %+v", partComments)
	}

	// 4. Subsequent --since with no further changes omits unchanged work section.
	cursor2, _ := deltaResp["cursor"].(string)
	idleResp, err := c.taskContext(context.Background(), []string{"VRN-310", "--part", "R1", "--since", cursor2})
	if err != nil {
		t.Fatalf("idle delta taskContext --since failed: %v", err)
	}
	if _, hasWork := idleResp["work"]; hasWork {
		t.Fatalf("expected unchanged work section omitted in idle delta, got %+v", idleResp["work"])
	}
}
