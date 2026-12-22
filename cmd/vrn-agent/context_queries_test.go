package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"vernier/internal/agentcli"
	"vernier/internal/openspec"
)

func TestContextCleanSession(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("VRN_AGENT_STATE_DIR", dir)
	var snapshot atomic.Value
	snapshot.Store(sample)
	var reads, finds atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /api/state":
			reads.Add(1)
			io.WriteString(w, snapshot.Load().(string))
		case "GET /api/agent/coordinator/journal":
			_ = json.NewEncoder(w).Encode(map[string]any{"entries": []any{}})
		case "POST /api/search":
			data, _ := io.ReadAll(r.Body)
			if string(data) != `{"query":"OpenSpec"}` {
				t.Errorf("search input %s", data)
			}
			if finds.Add(1) == 1 {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(503)
				io.WriteString(w, `{"available":false,"status":"index_unavailable","scope":"viking://resources/test/","backend":"openviking","reason":"Индекс поиска недоступен.","hits":[]}`)
				return
			}
			io.WriteString(w, `{"available":true,"status":"ok","scope":"viking://resources/test/","backend":"openviking","mode":"semantic","reason":"Найдены совпадения.","hits":[{"Title":"Spec","URI":"viking://resources/test/spec.md","Version":"2","Body":"secret"}]}`)
		default:
			t.Errorf("unexpected request %v", r.URL)
		}
	}))
	defer server.Close()
	port := strings.TrimPrefix(server.URL, "http://127.0.0.1:")
	first := readContext(t, port, "VRN-102")
	if reads.Load() != 1 || finds.Load() != 0 || first["mode"] != "full" || first["next"] != "prepare_result" {
		t.Fatal(first)
	}
	token := first["cursor"].(string)
	raw, _ := json.Marshal(first)
	if strings.Contains(string(raw), "secret") || strings.Contains(string(raw), "pinned") || !strings.Contains(string(raw), "bad;rm") {
		t.Fatal(string(raw))
	}
	if diff := readContext(t, port, "VRN-102 --since "+token); diff["mode"] != "delta" || diff["mail"] != nil || diff["work"] != nil || diff["git"] != nil {
		t.Fatal(diff)
	}
	for _, line := range []string{"VRN-102 --since invalid", "VRN-103 --since " + token, "VRN-102 --since " + token + "0"} {
		if r := readContext(t, port, line); r["mode"] != "full" || r["work"] == nil {
			t.Fatal(r)
		}
	}
	var s state
	if err := json.Unmarshal([]byte(sample), &s); err != nil {
		t.Fatal(err)
	}
	task := &s.Data.Tasks[0]
	task.Parts = append(task.Parts, part{Key: "R2", Text: "CSV", State: "accepted", Request: 8})
	task.History = append(task.History, review{ID: 8, Plan: 1, Key: "R2", Decision: "approve"})
	task.Parent = s.Data.Tasks[1].ID
	s.Data.Letters[1].Answer = "Два знака"
	s.Data.Letters[1].Parent = 21
	s.Data.Letters = append(s.Data.Letters, letter{ID: 32, Task: "u", Private: new(false), Body: "Пример Excel", Status: "linked"})
	s.Data.Rev++
	raw, _ = json.Marshal(s)
	snapshot.Store(string(raw))
	for range 2 {
		got := readContext(t, port, "VRN-102 --since "+token)
		b, _ := json.Marshal(got)
		for _, want := range []string{"Два знака", "Пример Excel", `"result_plan":1`, `"parent":"VRN-103"`, "CSV"} {
			if !strings.Contains(string(b), want) {
				t.Fatalf("missing %s %s", want, b)
			}
		}
		if strings.Contains(string(b), `"parent":21`) || strings.Contains(string(b), "secret") || strings.Contains(string(b), "#msg-23") {
			t.Fatal(string(b))
		}
	}
	off := readContext(t, port, "VRN-102 --search OpenSpec")
	if off["search"].(map[string]any)["available"] != false || off["work"] == nil || off["mail"] == nil {
		t.Fatal(off)
	}
	on := readContext(t, port, "VRN-102 --search OpenSpec")
	if text := fmt.Sprint(on["search"]); !strings.Contains(text, "viking://") || strings.Contains(text, "secret") {
		t.Fatal(text)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatal("context touched inbox", entries, err)
	}
	inbox, err := invoke(port, "inbox")
	if err != nil || !strings.Contains(inbox, `"letter":22`) || !strings.Contains(inbox, `"letter":32`) {
		t.Fatal(inbox, err)
	}
}

func TestContextWorktreeAndTarget(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(root)
	git := func(args ...string) string { return checkoutGit(t, root, args...) }
	git("init", "--template=", "-b", "main")
	git("commit", "--allow-empty", "-m", "base")
	git("switch", "-c", "feature")
	git("commit", "--allow-empty", "-m", "accepted")
	sha := git("rev-parse", "HEAD")
	var s state
	if err := json.Unmarshal([]byte(sample), &s); err != nil {
		t.Fatal(err)
	}
	s.Repos = map[string]struct{ Path, Branch string }{"local": {root, "main"}}
	item := &s.Data.Tasks[0]
	item.Repo, item.Branch = "local", "main"
	item.Runs = []binding{{Root: root, Branch: "feature", ID: 50, Part: "R1", Plan: 2}}
	item.Parts = append(item.Parts, part{Key: "R2", State: "accepted", Commits: map[string]string{"local": sha}})
	item.History[1].OpenSpec = &openspec.Bundle{Change: "test", Files: []openspec.File{{Path: "openspec/architecture.yaml", Body: "frozen"}}}
	var calls atomic.Int32
	payload, _ := json.Marshal(s)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/agent/coordinator/journal" {
			_ = json.NewEncoder(w).Encode(map[string]any{"entries": []any{}})
			return
		}
		calls.Add(1)
		w.Write(payload)
	}))
	defer server.Close()
	port := strings.TrimPrefix(server.URL, "http://127.0.0.1:")
	first := readContext(t, port, "")
	if first["task"] != "VRN-102" || first["next"] != "resume" || !strings.Contains(fmt.Sprint(first["git"]), "unverified") || !strings.Contains(fmt.Sprint(first["git"]), "absent") {
		t.Fatal(first)
	}
	git("branch", "-f", "main", sha)
	second := readContext(t, port, "--since "+first["cursor"].(string))
	if second["rev"] != first["rev"] || second["mode"] != "delta" || second["mail"] != nil || second["work"] != nil || !strings.Contains(fmt.Sprint(second["git"]), "included") || calls.Load() != 2 {
		t.Fatal(second)
	}
	other := *item
	other.Number, other.ID = 105, "other"
	s.Data.Tasks = append(s.Data.Tasks, other)
	c := local(8791)
	if _, _, choices, err := c.contextTask(t.Context(), s, ""); err != nil || len(choices) != 3 || strings.Contains(fmt.Sprint(choices), "body") {
		t.Fatal(choices, err)
	}
	t.Chdir(t.TempDir())
	if got := readContext(t, port, ""); got["next"] != "select_task" || got["mail"] != nil {
		t.Fatal(got)
	}
	if got := readContext(t, port, "VRN-102"); got["resume"] != nil || got["checkout_warning"] == nil {
		t.Fatal(got)
	}
}

func TestContextLongMailAndStaleDecisions(t *testing.T) {
	var s state
	if err := json.Unmarshal([]byte(sample), &s); err != nil {
		t.Fatal(err)
	}
	c := local(8791)
	item := s.Data.Tasks[0]
	for i := range 40 {
		s.Data.Letters = append(s.Data.Letters, letter{ID: int64(100 + i), Task: "u", Private: new(false), Body: strings.Repeat("я", 2000), Status: "linked"})
	}
	s.Data.Letters[1].Obsolete = true
	rows := c.contextLetters(s, item)
	out := object{}
	contextChanges(out, "s", "", 12, nil, rows, nil, fileSnapshot{}, nil)
	raw, _ := json.Marshal(out)
	if len(raw) > 14000 || strings.Contains(string(raw), "bad;rm") || !strings.Contains(string(raw), `"omitted":30`) || !strings.Contains(string(raw), "#msg-23") {
		t.Fatal(len(raw), out["mail"])
	}
	item.History = nil
	if plan, _ := c.contextPlan(item); plan["available"] != false {
		t.Fatal(plan)
	}
}

func TestContextRecentReplyAfterQuestions(t *testing.T) {
	var s state
	c := local(8791)
	item := task{ID: "one"}
	for i := range 20 {
		s.Data.Letters = append(s.Data.Letters, letter{ID: int64(i + 1), Private: new(false), Task: item.ID, Options: []string{"A", "B"}})
	}
	first := object{}
	contextChanges(first, "scope", "", 1, nil, c.contextLetters(s, item), nil, fileSnapshot{}, nil)
	s.Data.Letters[0].Answer = "late answer"
	s.Data.Letters = append(s.Data.Letters, letter{ID: 21, Task: item.ID, Private: new(false), Body: "fresh reply", Status: "linked"})
	delta := object{}
	contextChanges(delta, "scope", first["cursor"].(string), 2, nil, c.contextLetters(s, item), nil, fileSnapshot{}, nil)
	if !strings.Contains(fmt.Sprint(delta["mail"]), "fresh reply") || !strings.Contains(fmt.Sprint(delta["mail"]), "late answer") {
		t.Fatal(delta)
	}
}

func TestContextBlockAndForeignCursor(t *testing.T) {
	var s state
	if err := json.Unmarshal([]byte(sample), &s); err != nil {
		t.Fatal(err)
	}
	item := &s.Data.Tasks[0]
	item.Parts[0].Critical = &criticalRef{Letter: 21, Status: "pending"}
	agentcli.FilterCriticalLinks(&s)
	out, err := local(8791).projectNext(s, *item, nil)
	if err != nil || out["next"] != "wait_critical" || out["participation"].(participation)["critical"] != "A3" || item.Parts[0].Critical.Letter != 0 {
		t.Fatal(err, out)
	}
	a, b := object{}, object{}
	contextChanges(a, "project A", "", 1, nil, nil, nil, fileSnapshot{}, nil)
	contextChanges(b, "project B", a["cursor"].(string), 1, nil, nil, nil, fileSnapshot{}, nil)
	if b["mode"] != "full" || b["full_reason"] != "cursor_invalid" {
		t.Fatal(b)
	}
}

func TestContextRevRollbackKeepsInboxUntouched(t *testing.T) {
	stateDir := t.TempDir()
	t.Setenv("VRN_AGENT_STATE_DIR", stateDir)

	var s state
	if err := json.Unmarshal([]byte(sample), &s); err != nil {
		t.Fatal(err)
	}
	s.Data.Rev = 166

	var snapshot atomic.Value
	raw166, _ := json.Marshal(s)
	snapshot.Store(string(raw166))

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" && r.URL.Path == "/api/state" {
			io.WriteString(w, snapshot.Load().(string))
			return
		}
		if r.Method == "GET" && r.URL.Path == "/api/agent/coordinator/journal" {
			_ = json.NewEncoder(w).Encode(map[string]any{"entries": []any{}})
			return
		}
		t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		w.WriteHeader(404)
	}))
	defer server.Close()
	port := strings.TrimPrefix(server.URL, "http://127.0.0.1:")

	// Establish an acked inbox consumer position at rev 166.
	inboxRaw, err := invoke(port, "inbox")
	if err != nil {
		t.Fatal(err)
	}
	var inboxResp object
	if err := json.Unmarshal([]byte(inboxRaw), &inboxResp); err != nil {
		t.Fatal(err)
	}
	if _, err := invoke(port, "ack -cursor "+inboxResp["cursor"].(string)); err != nil {
		t.Fatal(err)
	}
	readStateDir := func() map[string]string {
		t.Helper()
		entries, err := os.ReadDir(stateDir)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]string{}
		for _, e := range entries {
			if strings.HasSuffix(e.Name(), ".lock") {
				continue
			}
			data, err := os.ReadFile(filepath.Join(stateDir, e.Name()))
			if err != nil {
				t.Fatal(err)
			}
			out[e.Name()] = string(data)
		}
		return out
	}
	beforeInbox := readStateDir()
	if len(beforeInbox) != 1 {
		t.Fatalf("expected 1 inbox state file, got %v", beforeInbox)
	}

	// Obtain context cursor at rev 166.
	first := readContext(t, port, "VRN-102")
	if first["mode"] != "full" || first["rev"] != float64(166) {
		t.Fatalf("unexpected rev 166 context: %v", first)
	}
	tok166 := first["cursor"].(string)

	// Simulate Desk revision rollback: 166 -> 160.
	s.Data.Rev = 160
	raw160, _ := json.Marshal(s)
	snapshot.Store(string(raw160))

	rolled := readContext(t, port, "VRN-102 --since "+tok166)
	if rolled["mode"] != "full" || rolled["full_reason"] != "rev_rollback" {
		t.Fatalf("expected rev_rollback full mode, got %v", rolled)
	}
	reason, _ := rolled["reason"].(string)
	if !strings.Contains(reason, "166") || !strings.Contains(reason, "160") {
		t.Fatalf("expected rollback reason mentioning 166 and 160, got %q", reason)
	}
	if rolled["work"] == nil || rolled["git"] == nil || rolled["mail"] == nil {
		t.Fatalf("expected full sections on rollback, got %v", rolled)
	}

	// Verify inbox consumer state files on disk are completely unchanged.
	afterInbox := readStateDir()
	if len(afterInbox) != len(beforeInbox) {
		t.Fatalf("inbox state files changed: before=%v after=%v", beforeInbox, afterInbox)
	}
	for name, body := range beforeInbox {
		if afterInbox[name] != body {
			t.Fatalf("inbox state %s modified:\nbefore=%s\nafter=%s", name, body, afterInbox[name])
		}
	}
	// Verify inbox itself still sees rev 166 as its acked position and rejects rev 160.
	if _, err := invoke(port, "inbox"); err == nil || !strings.Contains(err.Error(), "старше позиции чтения") {
		t.Fatalf("expected inbox to keep rev 166 and reject rev 160, got err=%v", err)
	}
}

func TestContextCursorOverflowFallsBackToFull(t *testing.T) {
	many := make(map[string]string, contextCursorMaxFiles+5)
	for i := range contextCursorMaxFiles + 5 {
		many[fmt.Sprintf("dir/file_%04d.go", i)] = fingerprint(i)
	}
	snap := agentcli.NewFileSnapshot("scope123", many)
	first := object{}
	contextChanges(first, "scope", "", 10, nil, nil, object{"verified": true}, snap, nil)
	tok := first["cursor"].(string)
	if len(tok) > contextCursorMaxBytes {
		t.Fatalf("overflowed cursor exceeded max bytes: %d", len(tok))
	}
	if !strings.Contains(fmt.Sprint(first["git"]), "files_warning") {
		t.Fatalf("expected files_warning on overflow, got %v", first["git"])
	}
	second := object{}
	contextChanges(second, "scope", tok, 10, nil, nil, object{"verified": true}, snap, nil)
	if second["mode"] != "full" || second["full_reason"] != "cursor_overflow" {
		t.Fatalf("expected cursor_overflow full mode, got %v", second)
	}
}

func readContext(t *testing.T, port, line string) object {
	t.Helper()
	raw, err := invoke(port, "context "+line)
	if err != nil {
		t.Fatal(err)
	}
	var got object
	if err = json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatal(err)
	}
	return got
}
