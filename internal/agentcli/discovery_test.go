package agentcli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestDiscoveryDraft(t *testing.T) {
	dir := t.TempDir()
	head := initDiscoverTestGitRepo(t, dir, "main")
	t.Chdir(dir)
	var actions []object
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/state":
			json.NewEncoder(w).Encode(object{"project": "demo", "data": object{"rev": 12}, "repos": object{}})
		case "/api/action":
			var action object
			if err := json.NewDecoder(r.Body).Decode(&action); err != nil {
				t.Error(err)
			}
			actions = append(actions, action)
			json.NewEncoder(w).Encode(object{"letter": 7})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	port := "1"
	var out bytes.Buffer
	run := func(args ...string) error {
		out.Reset()
		return RunAgent(t.Context(), "vrn", append([]string{"agent", "-port", port, "discovery"}, args...), nil, &out)
	}
	if err := run("draft"); err != nil {
		t.Fatal(err)
	}
	var d discoveryDraft
	if err := json.Unmarshal(out.Bytes(), &d); err != nil || d.Head != head || d.Version != 1 || d.Findings == nil {
		t.Fatal(err, d)
	}
	write := func() {
		raw, err := json.Marshal(d)
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile("audit.json", raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	d.Findings = []discoveryFinding{{"F1", "First", "confirmed", "file.ts:5"}, {"F2", "Second", "refuted", "local only"}}
	write()
	if err := run("check", "audit.json"); err != nil {
		t.Fatal(err)
	}
	port = strings.TrimPrefix(srv.URL, "http://127.0.0.1:")
	promote := func(id string) error { return run("promote", "audit.json", "--id", id, "--rev", "12") }
	if promote("missing") == nil {
		t.Fatal("missing id")
	}
	d.Head = "stale"
	write()
	if promote("F1") == nil {
		t.Fatal("stale draft")
	}
	d.Head = head
	d.Findings[1].ID = "F1"
	write()
	if promote("F1") == nil {
		t.Fatal("duplicate id")
	}
	d.Findings[1].ID = "F2"
	d.Findings[0].Status = "unverified"
	write()
	if promote("F1") == nil {
		t.Fatal("invalid status")
	}
	d.Findings[0].Status = "confirmed"
	write()
	if err := promote("F1"); err != nil {
		t.Fatal(err)
	}
	if len(actions) != 1 || actions[0]["action"] != "receive" || actions[0]["title"] != "First" {
		t.Fatal(actions)
	}
	body := actions[0]["body"].(string)
	if !strings.Contains(body, head) || !strings.Contains(body, "file.ts:5") || strings.Contains(body, "local only") {
		t.Fatal(body)
	}
}
