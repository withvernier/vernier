package intake_test

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"vernier/internal/desk/transaction"
)

func TestRequestSyncSingleAndBatch(t *testing.T) {
	f := newMergeFixture(t)
	sha1 := f.accept(t, "first sync task")
	sha2 := f.accept(t, "second sync task")

	t1 := f.Tasks[0]
	t2 := f.Tasks[1]
	code1 := fmt.Sprintf("VRN-%d", t1.Number)
	code2 := fmt.Sprintf("VRN-%d", t2.Number)

	// Single-card request_sync creates a non-private linked letter with conflicts and merge-sync command.
	beforeRev := f.Rev
	res := acceptedAction(t, postFeature(f.handler, Command{
		Rev:       beforeRev,
		Action:    "request_sync",
		Source:    "feat/one",
		Target:    "main",
		SHA:       sha1,
		Conflicts: []string{"b.go", "a.go", "a.go"},
		Tasks:     []string{code1},
	}))
	f.read(t)
	if res.Letter < 1 || res.Synced != 1 || len(res.Letters) != 1 || f.Rev != beforeRev+1 {
		t.Fatalf("unexpected single request_sync result: %+v rev=%d (before=%d)", res, f.Rev, beforeRev)
	}

	var sender, title, body, status, linkedTask string
	var private bool
	err := f.app.db.QueryRow(t.Context(), `select l.sender,l.title,l.body,l.private,l.status,mt.task_id::text
		from letter l join message_task mt on mt.message_id=l.id where l.id=$1`, res.Letter).
		Scan(&sender, &title, &body, &private, &status, &linkedTask)
	if err != nil {
		t.Fatalf("query sync letter: %v", err)
	}
	if sender != "Вы" || private || status != "linked" || linkedTask != t1.ID {
		t.Fatalf("unexpected letter metadata: sender=%q private=%v status=%q task=%q", sender, private, status, linkedTask)
	}
	if !strings.Contains(title, "feat/one") || !strings.Contains(title, "main") {
		t.Fatalf("unexpected sync letter title: %q", title)
	}
	if !strings.Contains(body, "`a.go`") || !strings.Contains(body, "`b.go`") || !strings.Contains(body, "vrn-agent merge-sync") {
		t.Fatalf("sync letter body missing conflicts or command: %q", body)
	}

	// Batch request_sync via sync_items creates letters for both tasks in a single rev increment.
	batchRev := f.Rev
	batchRes := acceptedAction(t, postFeature(f.handler, Command{
		Rev:    batchRev,
		Action: "request_sync",
		SyncItems: []SyncRequest{
			{Source: "feat/one", Target: "main", SHA: sha1, Conflicts: []string{"x.go"}, Tasks: []string{code1}},
			{Source: "feat/two", Target: "main", SHA: sha2, Conflicts: []string{"y.go"}, Tasks: []string{code2, code2}},
		},
	}))
	f.read(t)
	if batchRes.Synced != 2 || len(batchRes.Letters) != 2 || f.Rev != batchRev+1 {
		t.Fatalf("unexpected batch request_sync result: %+v rev=%d (before=%d)", batchRes, f.Rev, batchRev)
	}
}

func TestRequestSyncRejectsInvalidStateAndInputs(t *testing.T) {
	f := newMergeFixture(t)
	repo := f.app.repos[f.app.project]
	// Create a task that is NOT in merge_due (still in plan_due).
	nonMergeTaskID := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "not ready"}, 200)
	mergeSHA := f.accept(t, "ready task")
	readyCode := fmt.Sprintf("VRN-%d", f.Tasks[len(f.Tasks)-1].Number)

	cases := []struct {
		name string
		cmd  Command
		code int
	}{
		{
			name: "stale rev",
			cmd:  Command{Rev: f.Rev - 1, Action: "request_sync", Source: "feat/one", Target: "main", Tasks: []string{readyCode}},
			code: 409,
		},
		{
			name: "task not in merge_due",
			cmd:  Command{Rev: f.Rev, Action: "request_sync", Source: "feat/one", Target: "main", Tasks: []string{nonMergeTaskID}},
			code: 400,
		},
		{
			name: "missing source branch",
			cmd:  Command{Rev: f.Rev, Action: "request_sync", Source: "", Target: "main", Tasks: []string{readyCode}},
			code: 400,
		},
		{
			name: "conflict with NUL byte",
			cmd:  Command{Rev: f.Rev, Action: "request_sync", Source: "feat/one", Target: "main", SHA: mergeSHA, Conflicts: []string{"bad\x00path"}, Tasks: []string{readyCode}},
			code: 400,
		},
		{
			name: "invalid task ref",
			cmd:  Command{Rev: f.Rev, Action: "request_sync", Source: "feat/one", Target: "main", Tasks: []string{"NOT-A-TASK"}},
			code: 400,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := postFeature(f.handler, tc.cmd)
			if rec.Code != tc.code {
				t.Fatalf("got HTTP %d (%s), want %d", rec.Code, rec.Body.String(), tc.code)
			}
		})
	}

	// Verify /api/state exposes the created non-private sync letter when sent properly.
	rec := postFeature(f.handler, Command{
		Rev:       f.Rev,
		Action:    "request_sync",
		Source:    "feat/one",
		Target:    "main",
		SHA:       mergeSHA,
		Conflicts: []string{"conflict.go"},
		Tasks:     []string{readyCode},
	})
	if rec.Code != 200 {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body)
	}
	var out transaction.Result
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || out.Letter < 1 {
		t.Fatalf("unexpected response: %s (%v)", rec.Body, err)
	}
	stateReq := httptest.NewRequest("GET", origin+"/api/state", nil)
	stateReq.Header.Set("X-VRN-Desk", "1")
	attachOperatorSession(stateReq, f.handler, testHost)
	stateRec := httptest.NewRecorder()
	f.handler.ServeHTTP(stateRec, stateReq)
	if !strings.Contains(stateRec.Body.String(), "vrn-agent merge-sync") || !strings.Contains(stateRec.Body.String(), "conflict.go") {
		t.Fatalf("state snapshot missing sync letter content")
	}
}

func TestRequestSyncReusesThread(t *testing.T) {
	f := newMergeFixture(t)
	sha := f.accept(t, "sync state")
	task := f.Tasks[0].ID
	send := func(c Command) int64 {
		t.Helper()
		c.Action = "request_sync"
		c.Rev = f.Rev
		res := acceptedAction(t, postFeature(f.handler, c))
		f.read(t)
		if res.Synced != 1 || res.Letter == 0 || len(res.Letters) != 1 {
			t.Fatalf("sync result: %+v", res)
		}
		return res.Letter
	}
	c := Command{Source: "feat/one", Target: "main", SHA: sha, Conflicts: []string{"b.go", "a.go"}, Tasks: []string{task}}
	root := send(c)
	count := len(f.Letters)
	batch := SyncRequest{Source: c.Source, Target: c.Target, SHA: strings.ToUpper(sha), Conflicts: []string{"a.go", "b.go", "a.go"}, Tasks: []string{fmt.Sprintf("VRN-%d", f.Tasks[0].Number)}}
	if send(Command{SyncItems: []SyncRequest{batch, batch}}) != root || len(f.Letters) != count {
		t.Fatal("batch repeated a sync request")
	}
	reply := acceptedAction(t, postFeature(f.handler, Command{Rev: f.Rev, Action: "receive", ID: root, Sender: "agent", Title: "Review", Body: "Checking"}))
	f.read(t)
	if send(c) != root || f.Letters[0].ID != reply.Letter {
		t.Fatal("an ordinary reply changed the sync state")
	}
	c.SHA = sha[:12] + strings.Repeat("0", len(sha)-12)
	changed := send(c)
	if changed == root || send(c) != changed {
		t.Fatal("full SHA was not used")
	}
	c.SHA = sha
	again := send(c)
	if again == root || again == changed {
		t.Fatal("return to earlier state was lost")
	}
	c.Conflicts = []string{"c.go"}
	paths := send(c)
	if paths == again || send(c) != paths || len(f.Letters) != count+4 {
		t.Fatal("conflict change lost or duplicated")
	}
	thread := f.Letters[0].Thread
	for _, l := range f.Letters {
		if l.ID > root && (l.Parent == nil || *l.Parent != root || l.Thread != thread) {
			t.Fatalf("wrong thread for %d", l.ID)
		}
	}
	c.Target = "release"
	send(c)
	if f.Letters[0].Thread == thread || f.Letters[0].Parent != nil {
		t.Fatal("different target grouped")
	}
}

func TestLegacySyncProjection(t *testing.T) {
	f := newMergeFixture(t)
	f.accept(t, "legacy sync")
	f.accept(t, "separate task")
	task := f.Tasks[0].ID
	add := func(c Command) int64 {
		t.Helper()
		c.Rev = f.Rev
		c.Action = "receive"
		id := acceptedAction(t, postFeature(f.handler, c)).Letter
		f.read(t)
		return id
	}
	c := Command{Task: task, Title: transaction.FormatSyncTitle("feat/one", "main"), Body: transaction.FormatSyncBody("feat/one", "main", "abcdef0", nil)}
	first := add(c)
	second := add(c)
	answer := add(Command{ID: second, Sender: "agent", Title: "Reply", Body: "Checking"})
	mixed := add(c)
	privateReply := add(Command{ID: mixed, Private: true, Title: "Private", Body: "Private reply"})
	other := c
	other.Task = f.Tasks[1].ID
	separate := add(other)
	other = c
	other.Private = true
	private := add(other)
	other = c
	other.Body += " changed"
	changed := add(other)
	old := Command{Task: task, Title: "Актуализировать ветку feat/one для слияния в main", Body: "Требуется актуализировать ветку для слияния в main.\n\n- Задача: VRN-101\n- Ветка: feat/one"}
	a, b := add(old), add(old)
	threads := map[int64]string{}
	for _, l := range f.Letters {
		threads[l.ID] = l.Thread
		if l.ID == answer && (l.Parent == nil || *l.Parent != second) {
			t.Fatal("reply lost its original parent")
		}
	}
	if len(threads) < 10 || threads[first] == "" || threads[second] != threads[first] || threads[answer] != threads[first] || threads[a] == "" || threads[a] != threads[b] {
		t.Fatalf("missing messages or threads: %v", threads)
	}
	for _, id := range []int64{mixed, privateReply, separate, private, changed, a} {
		if threads[id] == "" || threads[id] == threads[first] {
			t.Fatalf("incorrectly merged %d", id)
		}
	}
	var distinct int
	if err := f.app.db.QueryRow(t.Context(), "select count(distinct thread_key) from message where id in ($1,$2)", first, second).Scan(&distinct); err != nil || distinct != 2 {
		t.Fatalf("stored keys changed: %d %v", distinct, err)
	}
}
