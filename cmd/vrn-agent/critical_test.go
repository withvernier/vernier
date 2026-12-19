package main

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestCriticalSubmission(t *testing.T) {
	port := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		var msg object
		want := object{"task": "u", "action": "critical", "rev": float64(12), "part": "R1", "plan": float64(2), "change": "Excel", "body": "description"}
		if json.NewDecoder(r.Body).Decode(&msg) != nil || !maps.Equal(msg, want) {
			t.Errorf("unexpected request %v", msg)
		}
		fmt.Fprint(w, `{"letter":35}`)
	})
	got, err := invoke(port, "critical VRN-102 -rev 12 -part R1 -change Excel -body -")
	if err != nil || !strings.Contains(got, "#msg-35") || !strings.Contains(got, `"plan":2`) {
		t.Fatal(got, err)
	}
	port = fixture(t, nil)
	for _, line := range []string{
		"decide_critical VRN-102 -rev 12 -part R1 -verdict approve",
		"critical VRN-102 -rev 11 -part R1 -change Excel -body test",
		"critical VRN-102 -rev 12 -part R1 -change Excel",
		"critical VRN-102 -rev 12 -part R1 -body test",
		"critical VRN-102 -rev 12 -part R3 -change Excel -body test",
		"critical VRN-103 -rev 12 -part R1 -change Excel -body test",
	} {
		if got, err := invoke(port, line); err == nil || got != "" {
			t.Fatal(line, got, err)
		}
	}
}

func TestCriticalActions(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	root, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	checkoutGit(t, dir, "init", "-b", "feature", "--template=")
	c := local(8791)
	var s state
	if err := json.Unmarshal([]byte(sample), &s); err != nil {
		t.Fatal(err)
	}
	s.Repos = map[string]struct{ Path, Branch string }{"local": {root, "main"}}
	item := s.Data.Tasks[0]
	item.Repo, item.Branch = "local", "main"
	item.Runs = []binding{{ID: 7, Root: root, Branch: "feature", Part: "R1", Plan: 2}}
	for _, tc := range []struct{ status, step string }{
		{"pending", "wait_critical"}, {"returned", "request_critical"}, {"renew", "request_critical"}, {"unauthorized", "check_authority"}, {"unknown", "inspect"}, {"approved", "resume"},
	} {
		item.Parts[0].Critical = &criticalRef{Letter: 35, Status: tc.status}
		out, err := c.next(t.Context(), s, item)
		if err != nil || out["next"] != tc.step || len(out["parts_due"].([]string)) != 0 {
			t.Fatal(tc, out, err)
		}
		if tc.status == "approved" {
			if out["resume"] != int64(7) || out["critical"] != nil {
				t.Fatal(out)
			}
			continue
		}
		if out["resume"] != nil || out["participation"].(participation)["critical"] != "A3" {
			t.Fatal(out)
		}
		block := out["critical"].([]object)[0]
		if block["next"] != tc.step || block["part"] != "R1" || block["url"] != "http://127.0.0.1:8791/#msg-35" {
			t.Fatal(block)
		}
		other := item
		other.Parts = append(other.Parts, part{Key: "R2", State: "missing"})
		out, err = c.next(t.Context(), s, other)
		if err != nil || out["next"] != "prepare_result" || fmt.Sprint(out["parts_due"]) != "[R2]" || out["resume"] != nil {
			t.Fatal(tc, out, err)
		}
	}
}

func TestCriticalMail(t *testing.T) {
	const snap = `{"data":{"rev":12,"tasks":[{"id":"u","number":102,"state":"results_due","plan":2,"verdict":"approve",
	"parts":[{"key":"R1","state":"missing","critical":{"letter":35,"status":"pending"}},
	{"key":"R2","state":"missing","critical":{"letter":36,"status":"unauthorized"}}]}],
	"letters":[{"id":35,"status":"linked","task":"u","thread":"X","private":false,"body":"Effect",
	"critical":{"part":"R1","plan":2,"before":"CSV","change":"Excel","allowed":true,"page_sha256":"abc"}},
	{"id":36,"status":"linked","task":"u","thread":"X","private":true,"critical":{"allowed":true,"change":"secret"}},
	{"id":37,"task":"u","private":false,"obsolete":true,"critical":{"allowed":true,"verdict":"approve"}},
	{"id":38,"task":"u","private":false,"critical":{"allowed":false}},
	{"id":39,"task":"u","private":false,"critical":{"allowed":true,"verdict":"return","reason":"revise"}},
	{"id":40,"task":"u","private":false,"critical":{"allowed":true,"verdict":"approve"}}]}}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			t.Error("unexpected write")
		}
		fmt.Fprint(w, snap)
	}))
	defer srv.Close()
	port := strings.TrimPrefix(srv.URL, "http://127.0.0.1:")
	for line, want := range map[string]string{
		"brief":           `"mail":["` + srv.URL + `/#msg-35"]`,
		"next VRN-102":    `"critical":"A3"`,
		"show VRN-102":    `"change":"Excel"`,
		"thread 35":       `"page_sha256":"abc"`,
		"wait -letter 37": `"status":"obsolete"`,
		"wait -letter 38": `"status":"unauthorized"`,
		"wait -letter 39": `"reason":"revise"`,
		"wait -letter 40": `"status":"approve"`,
	} {
		got, err := invoke(port, line)
		if err != nil || !strings.Contains(got, want) || strings.Contains(got, "secret") || strings.Contains(got, "msg-36") || strings.Contains(got, `"letter":36`) {
			t.Fatal(line, got, err)
		}
	}
	for _, line := range []string{
		"critical VRN-102 -rev 12 -part R1 -change new -body test",
		"critical VRN-102 -rev 12 -part R2 -change new -body test",
		"start VRN-102 -rev 12 -part R1",
		"submit VRN-102 -rev 12 -part R1 -body test",
		"wait -letter 35 -timeout 50ms",
		"wait -letter 36 -timeout 50ms",
		"thread 36",
	} {
		if got, err := invoke(port, line); err == nil || got != "" {
			t.Fatal(line, got, err)
		}
	}
}
