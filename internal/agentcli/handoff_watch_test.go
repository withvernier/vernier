package agentcli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestWatchHandoffInvalidRoles(t *testing.T) {
	for _, extra := range []string{"-accept", "-offer", "-holder a -from b", "-offer -holder a -to a", "-offer -accept -holder b -from a", "-offer -holder a -to b -idle 1s", "-timeout 10m"} {
		args := strings.Fields("watch VRN-12 -part R1 -run 12 " + extra)
		if _, err := (client{}).handoffCmd(t.Context(), args, nil); err == nil {
			t.Errorf("accepted %q", extra)
		}
	}
}

func TestWatchClock(t *testing.T) {
	now := time.Now()
	short := handoffWatch{idle: time.Second}
	if short.idleAt(now, "x") || !short.idleAt(now.Add(1500*time.Millisecond), "x") {
		t.Fatal("slow poll reset")
	}
	w := handoffWatch{idle: time.Minute}
	for _, s := range []struct {
		sec    int
		digest string
		idle   bool
	}{
		{0, "a", false}, {30, "a", false}, {59, "b", false}, {89, "b", false}, {119, "b", true}, {220, "b", false},
	} {
		if w.idleAt(now.Add(time.Duration(s.sec)*time.Second), s.digest) != s.idle {
			t.Fatal(s)
		}
	}
}

func TestWatchHandoffRoundTrip(t *testing.T) {
	s, sha, git := pendingFixture(t)
	git("switch", "export-csv")
	root, err := filepath.EvalSymlinks(s.Repos[s.Project].Path)
	if err != nil {
		t.Fatal(err)
	}
	u := binding{ID: 5, Holder: "alice", Plan: 1, Part: "R1", Root: root, Branch: "export-csv", Base: sha}
	s.Data.Rev = 5
	s.Data.Tasks = []task{{ID: "a", Number: 12, Plan: 1, Kind: "work", Repo: s.Project, Branch: "main", State: "results_due", Verdict: "approve", Runs: []binding{u}, Parts: []part{{Key: "R1", State: "missing", Paths: []string{"export.csv"}}}}}
	var mu sync.Mutex
	var actions []string
	mode := "standard"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		enc := json.NewEncoder(w)
		if r.Method == "GET" && r.URL.Path == "/api/state" {
			raw, _ := json.Marshal(s)
			w.Write([]byte(strings.Replace(string(raw), `"holder":"alice"`, `"holder":"alice","session_mode":"`+mode+`"`, 1)))
			return
		}
		var msg struct {
			Action, Body, Holder, Recipient, Root, SHA string
			Rev, Run, Handoff                          int64
			Accept                                     bool
		}
		if r.URL.Path != "/api/action" || r.Method != "POST" || json.NewDecoder(r.Body).Decode(&msg) != nil ||
			msg.Rev != s.Data.Rev || msg.Root != root || msg.SHA != sha || msg.Run != 5 {
			t.Error("wrong checkout or request")
			w.WriteHeader(400)
			return
		}
		actions = append(actions, msg.Action)
		s.Data.Rev++
		switch msg.Action {
		case "handoff_offer":
			if msg.Holder != "alice" || msg.Recipient != "bob" || !strings.HasPrefix(msg.Body, "handoff-watch/v1 ") {
				t.Error("bad offer")
			}
			s.Data.Tasks[0].Handoffs = []handoff{{ID: 7, Run: 5, Plan: 1, Part: "R1", From: "alice", To: "bob", Status: "pending", Summary: object{"note": msg.Body}}}
			enc.Encode(object{"handoff": 7, "run": 5})
		case "handoff_accept":
			if msg.Holder != "bob" || msg.Handoff != 7 || !msg.Accept {
				t.Error("bad acceptance")
			}
			enc.Encode(object{"handoff": 7, "run": 6})
		default:
			t.Errorf("unexpected action %v", msg.Action)
		}
	}))
	defer srv.Close()
	c := local(testServerPort(t, srv))
	now := time.Now()
	owner := handoffWatch{task: "VRN-12", part: "R1", run: 5, from: "alice", to: "bob", offer: true, idle: time.Minute}
	receiver := owner
	receiver.offer, receiver.accept = false, true
	monitor := handoffWatch{task: owner.task, part: "R1", run: 5, idle: time.Minute}
	poll := func(w *handoffWatch, sec int, status string) {
		t.Helper()
		out, err := w.poll(t.Context(), c, now.Add(time.Duration(sec)*time.Second))
		if err != nil || status == "" && out != nil || status != "" && out["status"] != status {
			t.Fatalf("expected %q, got %v %v", status, out, err)
		}
	}
	write := func(data string) {
		if err := os.WriteFile("export.csv", []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("dirty")
	for _, w := range []*handoffWatch{&owner, &receiver, &monitor} {
		poll(w, 0, "")
	}
	write("updated")
	for _, w := range []*handoffWatch{&owner, &receiver, &monitor} {
		poll(w, 30, "")
		poll(w, 60, "")
	}
	poll(&monitor, 90, "idle")
	poll(&receiver, 90, "")
	reject := func(w handoffWatch) {
		t.Helper()
		if _, err := w.poll(t.Context(), c, now.Add(90*time.Second)); err == nil {
			t.Fatal("unsafe automatic transfer")
		}
	}
	mu.Lock()
	mode = "pair"
	mu.Unlock()
	reject(owner)
	mu.Lock()
	mode = "standard"
	s.Data.Tasks[0].Runs = append(s.Data.Tasks[0].Runs, binding{ID: 99, Holder: "bob"})
	mu.Unlock()
	reject(owner)
	mu.Lock()
	s.Data.Tasks[0].Runs = []binding{u}
	mu.Unlock()
	cancelled := receiver
	cancelled.pending = 9
	reject(cancelled)
	poll(&owner, 90, "pending")
	write("resumed")
	reject(receiver)
	write("updated")
	poll(&receiver, 92, "accepted")
	mu.Lock()
	defer mu.Unlock()
	if strings.Join(actions, ",") != "handoff_offer,handoff_accept" {
		t.Fatal(actions)
	}
	if b, err := os.ReadFile("export.csv"); err != nil || string(b) != "updated" {
		t.Fatal("dirty work lost")
	}
}
