package agentcli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"vernier/internal/agentcli/contextpack"
)

func TestSlimStateSummaryQueryForBriefWatchInbox(t *testing.T) {
	t.Setenv("VRN_AGENT_STATE_DIR", t.TempDir())

	var mu sync.Mutex
	var stateQueries []string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/state":
			mu.Lock()
			stateQueries = append(stateQueries, r.URL.RawQuery)
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"project":      "demo",
				"binary_stale": false,
				"merges":       []any{},
				"unblocks":     map[string]any{},
				"repos":        map[string]any{},
				"data": map[string]any{
					"rev": 7,
					"tasks": []any{
						map[string]any{
							"id": "t-10", "number": 10, "title": "Slim state", "kind": "work",
							"state": "plan_review", "plan": 1, "request": 21,
							"history": []any{map[string]any{"id": 21, "plan": 1}},
						},
					},
					"letters": []any{
						map[string]any{"id": 31, "private": false, "status": "pending", "title": "Proposal"},
					},
					"sources": []any{},
				},
			})
		case "/api/events", "/api/revision":
			http.NotFound(w, r)
		default:
			t.Errorf("unexpected route %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	port := strings.TrimPrefix(srv.URL, "http://127.0.0.1:")

	wantQuery := "mode=summary&closed_limit=0&include_sources=false"
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"brief", []string{"-port", port, "brief"}, `"task":"VRN-10"`},
		{"inbox", []string{"-port", port, "inbox", "-consumer", "slim-inbox"}, `"changes":`},
		{"watch", []string{"-port", port, "watch", "-consumer", "slim-watch", "-timeout", "2s"}, `"changes":`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mu.Lock()
			before := len(stateQueries)
			mu.Unlock()

			var out bytes.Buffer
			if err := RunAgent(t.Context(), "vrn-agent", tc.args, strings.NewReader(""), &out); err != nil {
				t.Fatalf("%s failed: %v", tc.name, err)
			}
			if !strings.Contains(out.String(), tc.want) {
				t.Fatalf("%s output missing %s: %s", tc.name, tc.want, out.String())
			}

			mu.Lock()
			got := append([]string(nil), stateQueries[before:]...)
			mu.Unlock()
			if len(got) == 0 {
				t.Fatalf("%s made no /api/state request", tc.name)
			}
			for _, q := range got {
				if q != wantQuery {
					t.Fatalf("%s sent /api/state?%s, want %s", tc.name, q, wantQuery)
				}
			}
		})
	}
}

func slimDetailFixture() (summaryState, fullState map[string]any, taskDetail, letterDetail, reviewDetail map[string]any) {
	fullSpec := "# Full Plan Spec\nDetailed acceptance rules."
	fullReport := "PASS TestSlimDetail 0.01s"
	planReview := map[string]any{
		"id":   51,
		"plan": 1,
		"ref":  "plan-v1",
		"body": `[{"text":"Implement slim client","paths":["internal/agentcli/"]}]`,
		"spec": fullSpec,
		"openspec": map[string]any{
			"change": "vrn-735",
			"files": []any{
				map[string]any{"path": "openspec/changes/vrn-735/proposal.md", "body": "# VRN-735 Proposal"},
			},
		},
		"decision": "approve",
	}
	resultReview := map[string]any{
		"id":       52,
		"plan":     1,
		"key":      "R1",
		"ref":      "res-v1",
		"body":     "Submitted result body",
		"decision": "approve",
		"evidence": []any{
			map[string]any{
				"capability":  "cli",
				"requirement": "slim",
				"scenario":    "detail",
				"required":    true,
				"status":      "passed",
				"report":      fullReport,
			},
		},
	}
	slimTask := map[string]any{
		"id": "task-uuid-10", "number": 10, "title": "Hydrated task", "kind": "work",
		"state": "results_due", "plan": 1, "request": 51, "verdict": "approve",
		"parts": []any{
			map[string]any{"key": "R1", "text": "Implement slim client", "paths": []string{"internal/agentcli/"}, "version": 1, "state": "accepted", "request": 52, "source": 9},
		},
		"history": []any{
			map[string]any{"id": 51, "plan": 1, "ref": "plan-v1", "decision": "approve"},
			map[string]any{"id": 52, "plan": 1, "key": "R1", "ref": "res-v1", "decision": "approve"},
		},
	}
	fullTask := map[string]any{
		"id": "task-uuid-10", "number": 10, "title": "Hydrated task", "kind": "work",
		"state": "results_due", "plan": 1, "request": 51, "verdict": "approve",
		"parts":   slimTask["parts"],
		"history": []any{planReview, resultReview},
	}
	letterObj := map[string]any{
		"id": 77, "task": "task-uuid-10", "private": false, "status": "linked",
		"title": "Detail Mail", "body": "Full detail letter body", "sender": "Оператор", "thread": "thr-77",
	}
	sources := []any{map[string]any{"id": 9, "title": "Pinned source", "revision": "1", "body": "Pinned body"}}

	summaryState = map[string]any{
		"project": "demo", "binary_stale": false, "merges": []any{}, "unblocks": map[string]any{}, "repos": map[string]any{},
		"data": map[string]any{"rev": 20, "tasks": []any{slimTask}, "letters": []any{letterObj}, "sources": []any{}},
	}
	fullState = map[string]any{
		"project": "demo", "binary_stale": false, "merges": []any{}, "unblocks": map[string]any{}, "repos": map[string]any{},
		"data": map[string]any{"rev": 20, "tasks": []any{fullTask}, "letters": []any{letterObj}, "sources": sources},
	}
	taskDetail = map[string]any{"rev": 20, "task": fullTask}
	letterDetail = map[string]any{"rev": 20, "letter": letterObj}
	reviewDetail = map[string]any{"rev": 20, "task_id": "task-uuid-10", "task": "VRN-10", "review": resultReview}
	return summaryState, fullState, taskDetail, letterDetail, reviewDetail
}

func TestShowDetailEndpoints(t *testing.T) {
	t.Setenv("VRN_AGENT_STATE_DIR", t.TempDir())
	summaryState, fullState, taskDetail, letterDetail, reviewDetail := slimDetailFixture()

	var mu sync.Mutex
	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.URL.RequestURI())
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/state":
			if r.URL.Query().Get("include_sources") == "true" {
				out := map[string]any{
					"project": "demo", "binary_stale": false, "merges": []any{}, "unblocks": map[string]any{}, "repos": map[string]any{},
					"data": map[string]any{"rev": 20, "tasks": summaryState["data"].(map[string]any)["tasks"], "letters": summaryState["data"].(map[string]any)["letters"], "sources": fullState["data"].(map[string]any)["sources"]},
				}
				_ = json.NewEncoder(w).Encode(out)
				return
			}
			_ = json.NewEncoder(w).Encode(summaryState)
		case "/api/tasks/VRN-10":
			_ = json.NewEncoder(w).Encode(taskDetail)
		case "/api/letters/77":
			_ = json.NewEncoder(w).Encode(letterDetail)
		case "/api/reviews/52":
			_ = json.NewEncoder(w).Encode(reviewDetail)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	port := strings.TrimPrefix(srv.URL, "http://127.0.0.1:")

	var taskOut, mailOut, revOut, nextOut, ctxOut bytes.Buffer
	if err := RunAgent(t.Context(), "vrn-agent", []string{"-port", port, "show", "VRN-10"}, strings.NewReader(""), &taskOut); err != nil {
		t.Fatalf("show VRN-10 failed: %v", err)
	}
	for _, want := range []string{"# Full Plan Spec", "PASS TestSlimDetail 0.01s", "Pinned body", "vrn-735"} {
		if !strings.Contains(taskOut.String(), want) {
			t.Fatalf("show VRN-10 missing hydrated field %q: %s", want, taskOut.String())
		}
	}

	if err := RunAgent(t.Context(), "vrn-agent", []string{"-port", port, "show", "MAIL-77"}, strings.NewReader(""), &mailOut); err != nil {
		t.Fatalf("show MAIL-77 failed: %v", err)
	}
	if !strings.Contains(mailOut.String(), "Full detail letter body") || !strings.Contains(mailOut.String(), `"kind":"letter"`) {
		t.Fatalf("unexpected show MAIL-77 output: %s", mailOut.String())
	}

	if err := RunAgent(t.Context(), "vrn-agent", []string{"-port", port, "show", "review-52"}, strings.NewReader(""), &revOut); err != nil {
		t.Fatalf("show review-52 failed: %v", err)
	}
	if !strings.Contains(revOut.String(), "Submitted result body") || !strings.Contains(revOut.String(), "PASS TestSlimDetail 0.01s") {
		t.Fatalf("unexpected show review-52 output: %s", revOut.String())
	}

	if err := RunAgent(t.Context(), "vrn-agent", []string{"-port", port, "next", "VRN-10"}, strings.NewReader(""), &nextOut); err != nil {
		t.Fatalf("next VRN-10 failed: %v", err)
	}
	if !strings.Contains(nextOut.String(), `"task":"VRN-10"`) || !strings.Contains(nextOut.String(), `"Pinned source"`) {
		t.Fatalf("unexpected next VRN-10 output: %s", nextOut.String())
	}

	if err := RunAgent(t.Context(), "vrn-agent", []string{"-port", port, "context", "VRN-10"}, strings.NewReader(""), &ctxOut); err != nil {
		t.Fatalf("context VRN-10 failed: %v", err)
	}
	if !strings.Contains(ctxOut.String(), "vrn-735") || !strings.Contains(ctxOut.String(), "VRN-735 Proposal") {
		t.Fatalf("context VRN-10 did not hydrate openspec from /api/tasks/VRN-10: %s", ctxOut.String())
	}

	mu.Lock()
	joined := strings.Join(paths, "\n")
	mu.Unlock()
	for _, wantPath := range []string{"/api/tasks/VRN-10", "/api/letters/77", "/api/reviews/52"} {
		if !strings.Contains(joined, wantPath) {
			t.Fatalf("expected request to %s, got:\n%s", wantPath, joined)
		}
	}
}

func TestShowDetailEndpoints404Fallback(t *testing.T) {
	t.Setenv("VRN_AGENT_STATE_DIR", t.TempDir())
	_, fullState, _, _, _ := slimDetailFixture()

	var mu sync.Mutex
	var fallbackFullCount int
	var detail404Count int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/state" {
			mu.Lock()
			detail404Count++
			mu.Unlock()
			http.NotFound(w, r)
			return
		}
		if r.URL.RawQuery == "" {
			mu.Lock()
			fallbackFullCount++
			mu.Unlock()
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(fullState)
	}))
	defer srv.Close()
	port := strings.TrimPrefix(srv.URL, "http://127.0.0.1:")

	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"-port", port, "show", "VRN-10"}, "PASS TestSlimDetail 0.01s"},
		{[]string{"-port", port, "show", "MAIL-77"}, "Full detail letter body"},
		{[]string{"-port", port, "show", "review-52"}, "Submitted result body"},
	} {
		var out bytes.Buffer
		if err := RunAgent(t.Context(), "vrn-agent", tc.args, strings.NewReader(""), &out); err != nil {
			t.Fatalf("%v fallback failed: %v", tc.args, err)
		}
		if !strings.Contains(out.String(), tc.want) {
			t.Fatalf("%v fallback missing %q: %s", tc.args, tc.want, out.String())
		}
	}
	mu.Lock()
	got404, gotFull := detail404Count, fallbackFullCount
	mu.Unlock()
	if got404 < 3 || gotFull < 3 {
		t.Fatalf("expected >=3 404 detail probes and >=3 full /api/state fallbacks, got 404=%d full=%d", got404, gotFull)
	}
}

func TestVernierResourceURIDualAccept(t *testing.T) {
	if got := contextpack.NormalizeResourceURI("viking://resources/git/local-abc/docs/a.md"); got != "vernier://resources/git/local-abc/docs/a.md" {
		t.Fatalf("NormalizeResourceURI legacy = %q", got)
	}
	if got := contextpack.NormalizeResourceURI("vernier://resources/git/local-abc/docs/a.md"); got != "vernier://resources/git/local-abc/docs/a.md" {
		t.Fatalf("NormalizeResourceURI canonical = %q", got)
	}

	repoDir, vernierScope := seedLocalVikingRepo(t)
	t.Chdir(repoDir)
	legacyScope := strings.Replace(vernierScope, "vernier://", "viking://", 1)
	vernierDoc := vernierScope + "docs/guide.md"
	legacyDoc := legacyScope + "docs/guide.md"

	for _, tc := range []struct {
		name string
		args []string
	}{
		{"vernier overview", []string{"agent", "search", "-overview", vernierDoc}},
		{"legacy viking overview", []string{"agent", "search", "-overview", legacyDoc}},
		{"vernier read", []string{"agent", "spec", "read", vernierDoc}},
		{"legacy viking read", []string{"agent", "spec", "read", legacyDoc}},
		{"vernier ls", []string{"agent", "spec", "ls", vernierScope}},
		{"legacy viking ls", []string{"agent", "spec", "ls", legacyScope}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			if err := RunAgent(t.Context(), "vrn", tc.args, strings.NewReader(""), &out); err != nil {
				t.Fatalf("%s failed: %v", tc.name, err)
			}
			var decoded map[string]any
			if err := json.Unmarshal(out.Bytes(), &decoded); err != nil {
				t.Fatalf("%s invalid json: %v\n%s", tc.name, err, out.String())
			}
			uri, _ := decoded["uri"].(string)
			scope, _ := decoded["scope"].(string)
			if !strings.HasPrefix(uri, "vernier://resources/git/") || !strings.HasPrefix(scope, "vernier://resources/git/") {
				t.Fatalf("%s did not emit canonical vernier:// URI: uri=%q scope=%q", tc.name, uri, scope)
			}
		})
	}

	for _, bad := range [][]string{
		{"agent", "search", "-read", vernierScope + "../outside-secret.txt"},
		{"agent", "search", "-read", legacyScope + "../outside-secret.txt"},
		{"agent", "spec", "abstract", "vernier://user/private/doc.md"},
		{"agent", "spec", "abstract", "viking://user/private/doc.md"},
	} {
		var out bytes.Buffer
		if err := RunAgent(t.Context(), "vrn", bad, strings.NewReader(""), &out); err == nil {
			t.Fatalf("expected security rejection for %v", bad)
		}
	}

	// Check help text mentions vernier://.
	var specHelp bytes.Buffer
	if err := RunAgent(t.Context(), "vrn", []string{"agent", "spec", "--help"}, strings.NewReader(""), &specHelp); err != nil {
		t.Fatalf("spec --help failed: %v", err)
	}
	if !strings.Contains(specHelp.String(), "vernier://") {
		t.Fatalf("spec --help should reference vernier://:\n%s", specHelp.String())
	}
}
