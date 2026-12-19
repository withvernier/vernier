package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"vernier/internal/agentcli"
)

func withFastWaitPoll(t *testing.T) {
	t.Helper()
	t.Cleanup(agentcli.SetWaitInterval(15 * time.Millisecond))
}

func waitServer(t *testing.T, snapshots []object) (string, *atomic.Int32, *atomic.Int32) {
	t.Helper()
	var reads, writes atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-VRN-Desk") != "1" || r.Header.Get("Origin") != "http://"+r.Host {
			t.Error("wrong headers")
		}
		if r.Method == "GET" && (r.URL.Path == "/api/events" || r.URL.Path == "/api/revision") {
			http.NotFound(w, r) // Legacy Desk supports only /api/state.
			return
		}
		if r.Method != "GET" || r.URL.Path != "/api/state" {
			writes.Add(1)
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(405)
			return
		}
		idx := int(reads.Add(1)) - 1
		if idx >= len(snapshots) {
			idx = len(snapshots) - 1
		}
		if err := json.NewEncoder(w).Encode(snapshots[idx]); err != nil {
			t.Error(err)
		}
	}))
	t.Cleanup(srv.Close)
	return strings.TrimPrefix(srv.URL, "http://127.0.0.1:"), &reads, &writes
}

func TestWaitReplyToSameThreadTwoQuestions(t *testing.T) {
	withFastWaitPoll(t)
	tasks := []object{
		{"number": 102, "id": "u", "title": "Отчёт", "kind": "work", "state": "results_due"},
	}
	baseLetters := []object{
		{"id": 3, "private": false, "task": "u", "thread": "th-export", "sender": "Агент", "status": "linked", "title": "CSV", "body": "Нужен ли разделитель ; в CSV?"},
		{"id": 4, "private": false, "task": "u", "thread": "th-export", "sender": "Агент", "status": "linked", "title": "Excel", "body": "Нужен ли отдельный лист для итогов Excel?"},
	}
	csvReply := object{
		"id": 10, "parent": 3, "private": false, "task": "u", "thread": "th-export",
		"sender": "Алексей", "status": "linked", "title": "CSV", "body": "Для CSV оставьте запятую",
	}
	csvNestedReply := object{
		"id": 11, "parent": 10, "private": false, "task": "u", "thread": "th-export",
		"sender": "Мария", "status": "linked", "title": "CSV", "body": "Подтверждаю запятую",
	}
	excelReply := object{
		"id": 12, "parent": 4, "private": false, "task": "u", "thread": "th-export",
		"sender": "Алексей", "status": "linked", "title": "Excel", "body": "excel-body-should-not-leak",
	}

	snapshots := []object{
		{"project": "local", "data": object{"rev": 20, "tasks": tasks, "letters": append([]object{csvReply}, baseLetters...)}},
		{"project": "local", "data": object{"rev": 21, "tasks": tasks, "letters": append([]object{csvNestedReply, csvReply}, baseLetters...)}},
		{"project": "local", "data": object{"rev": 22, "tasks": tasks, "letters": append([]object{excelReply, csvNestedReply, csvReply}, baseLetters...)}},
	}
	port, reads, writes := waitServer(t, snapshots)

	raw, err := invoke(port, "wait --reply-to 4 -timeout 2s")
	if err != nil {
		t.Fatalf("wait --reply-to 4 failed: %v", err)
	}
	if reads.Load() != 3 {
		t.Fatalf("expected 3 polls until Excel reply, got %d", reads.Load())
	}
	if writes.Load() != 0 {
		t.Fatalf("expected read-only wait, got %d write requests", writes.Load())
	}
	if strings.Contains(raw, "excel-body-should-not-leak") {
		t.Fatalf("reply body leaked into wait output: %s", raw)
	}

	var got struct {
		ReplyTo int64  `json:"reply_to"`
		Reply   int64  `json:"reply"`
		Letter  int64  `json:"letter"`
		Task    string `json:"task"`
		Status  string `json:"status"`
		Sender  string `json:"sender"`
		URL     string `json:"url"`
		Rev     int64  `json:"rev"`
	}
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatalf("unmarshal %s: %v", raw, err)
	}
	wantURL := fmt.Sprintf("http://127.0.0.1:%s/#msg-12", port)
	if got.ReplyTo != 4 || got.Reply != 12 || got.Letter != 12 || got.Task != "VRN-102" || got.Status != "linked" || got.Sender != "Алексей" || got.URL != wantURL || got.Rev != 22 {
		t.Fatalf("unexpected wait reply payload: %+v", got)
	}
}

func TestWaitReplyToPreExistingAfterRestartAndNoInboxAck(t *testing.T) {
	t.Setenv("VRN_AGENT_STATE_DIR", t.TempDir())
	tasks := []object{
		{"number": 102, "id": "u", "title": "Отчёт", "kind": "work", "state": "results_due"},
	}
	// Letters deliberately placed out of ID order to verify deterministic selection (latest ID).
	snapshot := object{
		"project": "local",
		"data": object{
			"rev":   30,
			"tasks": tasks,
			"letters": []object{
				{"id": 4, "private": false, "task": "u", "thread": "th-export", "sender": "Агент", "status": "linked", "body": "Вопрос про Excel"},
				{"id": 15, "parent": 4, "private": false, "task": "u", "thread": "th-export", "sender": "Алексей", "status": "linked", "body": "Первый ответ"},
				{"id": 18, "parent": 4, "private": false, "task": "u", "thread": "th-export", "sender": "Мария", "status": "linked", "body": "Уточнённый ответ"},
			},
		},
	}
	port, reads, writes := waitServer(t, []object{snapshot})

	// Read inbox first (unacked) so we can confirm wait --reply-to never touches or acks inbox state.
	beforeInbox, err := invoke(port, "inbox -consumer restart-check")
	if err != nil {
		t.Fatalf("inbox before wait: %v", err)
	}
	readsBeforeWait := reads.Load()

	for _, flagForm := range []string{"wait --reply-to 4 -timeout 2s", "wait -reply-to 4 -timeout 2s"} {
		beforeCall := reads.Load()
		raw, err := invoke(port, flagForm)
		if err != nil {
			t.Fatalf("%s: %v", flagForm, err)
		}
		if reads.Load()-beforeCall != 1 {
			t.Fatalf("%s: expected immediate hit on first snapshot, got %d reads", flagForm, reads.Load()-beforeCall)
		}
		var got struct {
			ReplyTo int64  `json:"reply_to"`
			Reply   int64  `json:"reply"`
			Letter  int64  `json:"letter"`
			URL     string `json:"url"`
			Sender  string `json:"sender"`
			Rev     int64  `json:"rev"`
		}
		if err := json.Unmarshal([]byte(raw), &got); err != nil {
			t.Fatalf("%s: unmarshal %s: %v", flagForm, raw, err)
		}
		wantURL := fmt.Sprintf("http://127.0.0.1:%s/#msg-18", port)
		if got.ReplyTo != 4 || got.Reply != 18 || got.Letter != 18 || got.URL != wantURL || got.Sender != "Мария" || got.Rev != 30 {
			t.Fatalf("%s: unexpected payload %+v", flagForm, got)
		}
	}

	if reads.Load() != readsBeforeWait+2 {
		t.Fatalf("unexpected total reads: %d", reads.Load())
	}
	if writes.Load() != 0 {
		t.Fatalf("wait performed write calls: %d", writes.Load())
	}

	// Inbox must still return the exact same unacked packet with the same cursor.
	afterInbox, err := invoke(port, "inbox -consumer restart-check")
	if err != nil {
		t.Fatalf("inbox after wait: %v", err)
	}
	if afterInbox != beforeInbox {
		t.Fatalf("wait --reply-to mutated inbox position:\nbefore: %s\nafter:  %s", beforeInbox, afterInbox)
	}
}

func TestWaitReplyToSkipsOwnServiceAndPrivateLetters(t *testing.T) {
	withFastWaitPoll(t)
	tasks := []object{
		{"number": 102, "id": "u", "title": "Отчёт", "kind": "work", "state": "results_due"},
	}
	noiseLetters := []object{
		{"id": 4, "private": false, "task": "u", "thread": "th-export", "sender": "Агент", "status": "linked", "body": "Вопрос про Excel"},
		{"id": 10, "parent": 4, "private": false, "task": "u", "thread": "th-export", "sender": "Агент", "status": "linked", "body": "Собственная реплика агента"},
		{"id": 11, "parent": 4, "private": false, "task": "u", "thread": "th-export", "sender": "Vernier", "status": "linked", "body": "Служебное уведомление"},
		{"id": 12, "parent": 4, "private": false, "task": "u", "thread": "th-export", "sender": "Алексей", "status": "linked", "options": []string{"Да", "Нет"}, "answer": "Да"},
		{"id": 13, "parent": 4, "private": false, "task": "u", "thread": "th-export", "sender": "Алексей", "status": "linked", "critical": object{"part": "R2", "plan": 1, "allowed": true, "verdict": "approve"}},
		{"id": 14, "parent": 4, "private": true, "task": "u", "thread": "th-export", "sender": "Алексей", "status": "linked", "body": "private-secret-reply"},
		{"id": 15, "parent": 4, "task": "u", "thread": "th-export", "sender": "Алексей", "status": "linked", "body": "nil-private-secret"},
		{"id": 16, "parent": 4, "private": false, "task": "u", "thread": "th-export", "sender": "Алексей", "status": "linked", "obsolete": true, "body": "Устаревшее событие"},
		{"id": 99, "private": true, "task": "u", "thread": "th-private", "sender": "Алексей", "status": "linked", "body": "hidden-target-secret"},
		{"id": 100, "task": "u", "thread": "th-nil", "sender": "Алексей", "status": "linked", "body": "nil-target-secret"},
	}
	humanReply := object{
		"id": 17, "parent": 4, "private": false, "task": "u", "thread": "th-export",
		"sender": "Вы", "status": "linked", "body": "Делайте отдельный лист для итогов",
	}

	// Phase 1: Only noise exists -> must time out without matching any skipped letter or leaking secrets.
	portNoise, _, writesNoise := waitServer(t, []object{
		{"project": "local", "data": object{"rev": 40, "tasks": tasks, "letters": noiseLetters}},
	})
	out, err := invoke(portNoise, "wait --reply-to 4 -timeout 45ms")
	if !errors.Is(err, context.DeadlineExceeded) || out != "" {
		t.Fatalf("expected DeadlineExceeded on skipped replies, got out=%q err=%v", out, err)
	}
	if writesNoise.Load() != 0 {
		t.Fatalf("expected no writes, got %d", writesNoise.Load())
	}

	// Private, nil-private, and missing target letters must all return the exact same unavailable error without leaking content.
	for _, targetID := range []string{"99", "100", "999"} {
		out, err := invoke(portNoise, "wait --reply-to "+targetID+" -timeout 1s")
		if err == nil || out != "" || err.Error() != "письмо недоступно" || strings.Contains(err.Error(), "secret") {
			t.Fatalf("target %s: expected 'письмо недоступно', got out=%q err=%v", targetID, out, err)
		}
	}

	// Phase 2: Noise first, then an open human reply arrives -> matches only #17.
	portArrive, readsArrive, writesArrive := waitServer(t, []object{
		{"project": "local", "data": object{"rev": 40, "tasks": tasks, "letters": noiseLetters}},
		{"project": "local", "data": object{"rev": 41, "tasks": tasks, "letters": append([]object{humanReply}, noiseLetters...)}},
	})
	raw, err := invoke(portArrive, "wait --reply-to 4 -timeout 2s")
	if err != nil {
		t.Fatalf("wait --reply-to 4 failed: %v", err)
	}
	if readsArrive.Load() != 2 || writesArrive.Load() != 0 {
		t.Fatalf("expected 2 reads and 0 writes, got reads=%d writes=%d", readsArrive.Load(), writesArrive.Load())
	}
	for _, forbidden := range []string{"private-secret-reply", "nil-private-secret", "hidden-target-secret", "nil-target-secret", "Делайте отдельный лист"} {
		if strings.Contains(raw, forbidden) {
			t.Fatalf("forbidden text %q leaked in %s", forbidden, raw)
		}
	}
	wantURL := fmt.Sprintf("http://127.0.0.1:%s/#msg-17", portArrive)
	if !strings.Contains(raw, `"reply":17`) || !strings.Contains(raw, `"letter":17`) || !strings.Contains(raw, `"reply_to":4`) || !strings.Contains(raw, wantURL) {
		t.Fatalf("unexpected result: %s", raw)
	}
}

func TestWaitFlagValidationAndExistingLetterBehavior(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(500)
	}))
	defer srv.Close()
	deadPort := strings.TrimPrefix(srv.URL, "http://127.0.0.1:")

	// Invalid / conflicting flag combinations must be rejected before any HTTP call.
	for _, line := range []string{
		"wait",
		"wait --reply-to 0",
		"wait --reply-to -3",
		"wait -letter 22 --reply-to 22",
		"wait -request 3 --reply-to 22",
		"wait -letter 22 -request 3",
		"wait -letter 22 --reply-to 0",
		"wait -letter 22 -request 3 --reply-to 4",
		"wait --reply-to 4 extra",
		"wait --reply-to 4 -timeout 0s",
	} {
		if out, err := invoke(deadPort, line); err == nil || out != "" {
			t.Fatalf("%s: expected rejection, got out=%q err=%v", line, out, err)
		}
	}
	if hits.Load() != 0 {
		t.Fatalf("invalid flags must not contact server, got %d requests", hits.Load())
	}

	// Preserve existing wait -letter and wait -request semantics (proposals, L1 options, L3 critical, L2 requests).
	port := fixture(t, nil)
	for _, tc := range []struct{ line, expect string }{
		{"wait -letter 22", `"status":"answered"`},
		{"wait -letter 23", `"status":"accepted"`},
		{"wait -letter 25", `"status":"obsolete"`},
		{"wait -request 3", `"status":"approve"`},
		{"wait -request 5", `"status":"return"`},
	} {
		got, err := invoke(port, tc.line)
		if err != nil || !strings.Contains(got, tc.expect) {
			t.Fatalf("%s: got %q err=%v", tc.line, got, err)
		}
	}

	// Contrast: wait -letter on a linked letter returns status=linked immediately, while wait --reply-to works without a task too.
	unlinkedPort, _, _ := waitServer(t, []object{
		{"project": "local", "data": object{
			"rev": 50,
			"letters": []object{
				{"id": 3, "private": false, "status": "linked", "sender": "Агент", "body": "Вопрос"},
				{"id": 10, "parent": 3, "private": false, "status": "dismissed", "sender": "Алексей", "body": "Ответ без задачи"},
			},
		}},
	})
	if got, err := invoke(unlinkedPort, "wait -letter 3"); err != nil || !strings.Contains(got, `"status":"linked"`) {
		t.Fatalf("wait -letter 3: got %q err=%v", got, err)
	}
	if got, err := invoke(unlinkedPort, "wait --reply-to 3"); err != nil || !strings.Contains(got, `"reply":10`) || strings.Contains(got, `"task"`) {
		t.Fatalf("wait --reply-to 3 (no task): got %q err=%v", got, err)
	}
}
