package agentcli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"vernier/internal/agentcli/deskclient"
	"vernier/internal/agentcli/deskcmd"
	"vernier/internal/gitcheck"
)

func TestAgentPassthroughHelpExitsZero(t *testing.T) {
	cmds := []string{
		"proposal", "plan", "inbox", "watch", "ack", "doctor", "worktree",
		"spec", "adr", "arch", "context", "check", "check-write",
		"test-guard", "evaluate", "audit", "consult", "handoff", "wait",
	}
	for _, cmd := range cmds {
		for _, flag := range []string{"-h", "--help"} {
			var out bytes.Buffer
			err := RunAgent(t.Context(), "vrn", []string{"agent", cmd, flag}, strings.NewReader(""), &out)
			if err != nil {
				t.Fatalf("vrn agent %s %s returned error: %v", cmd, flag, err)
			}
			got := out.String()
			if !strings.Contains(got, "Использование:") || !strings.Contains(got, cmd) {
				t.Fatalf("vrn agent %s %s unexpected help output:\n%s", cmd, flag, got)
			}
		}
	}
	// Flags before the passthrough subcommand still route -h cleanly.
	var out bytes.Buffer
	if err := RunAgent(t.Context(), "vrn-agent", []string{"-port", "1", "wait", "--help"}, strings.NewReader(""), &out); err != nil {
		t.Fatalf("vrn-agent -port 1 wait --help failed: %v", err)
	}
	if !strings.Contains(out.String(), "-request") {
		t.Fatalf("expected -request in wait help:\n%s", out.String())
	}
}

func TestAgentTypoSuggestionAndCloseBoundary(t *testing.T) {
	// 1. Typo within Levenshtein distance <= 2 gets a suggestion.
	for _, tc := range []struct {
		typo string
		want string
	}{
		{"breif", `"brief"`},
		{"sumbit", `"submit"`},
		{"wiatt", `"wait"`},
	} {
		var out bytes.Buffer
		err := RunAgent(t.Context(), "vrn", []string{"agent", tc.typo}, strings.NewReader(""), &out)
		if err == nil {
			t.Fatalf("expected error for typo %q", tc.typo)
		}
		if !strings.Contains(err.Error(), "возможно, вы имели в виду") || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("typo %q: expected suggestion %s, got %q", tc.typo, tc.want, err.Error())
		}
	}

	// 2. Distant unknown command does not produce a bogus suggestion.
	var out bytes.Buffer
	err := RunAgent(t.Context(), "vrn", []string{"agent", "completelyunknowncommand"}, strings.NewReader(""), &out)
	if err == nil {
		t.Fatal("expected error for unknown command")
	}
	if strings.Contains(err.Error(), "возможно, вы имели в виду") {
		t.Fatalf("unexpected suggestion for distant unknown command: %q", err.Error())
	}

	// 3. `vrn agent close` and `vrn-agent close` return explicit operator-only refusal.
	for _, tc := range []struct {
		prog string
		args []string
	}{
		{"vrn", []string{"agent", "close", "VRN-1"}},
		{"vrn-agent", []string{"close", "VRN-1"}},
		{"vrn", []string{"agent", "--pretty", "close", "VRN-1"}},
	} {
		out.Reset()
		err := RunAgent(t.Context(), tc.prog, tc.args, strings.NewReader(""), &out)
		if err == nil {
			t.Fatalf("%s %v: expected operator-only error", tc.prog, tc.args)
		}
		if !strings.Contains(err.Error(), "только оператору") || !strings.Contains(err.Error(), "vrn close") {
			t.Fatalf("%s %v: expected operator-only refusal pointing to vrn close, got %q", tc.prog, tc.args, err.Error())
		}
	}
}

func TestAgentPrettyJSONAndEnvPort(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/state" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"project": "demo",
			"data": map[string]any{
				"rev":     99,
				"tasks":   []any{},
				"letters": []any{},
			},
			"merges": []any{},
			"repos":  map[string]any{},
		})
	}))
	defer srv.Close()
	portStr := strings.TrimPrefix(srv.URL, "http://127.0.0.1:")
	t.Setenv("VRN_PORT", portStr)

	// 1. Default output is compact single-line JSON using VRN_PORT.
	var compact bytes.Buffer
	if err := RunAgent(t.Context(), "vrn-agent", []string{"brief"}, strings.NewReader(""), &compact); err != nil {
		t.Fatalf("vrn-agent brief with VRN_PORT: %v", err)
	}
	trimmedCompact := strings.TrimSpace(compact.String())
	if strings.Contains(trimmedCompact, "\n") || !strings.Contains(trimmedCompact, `"rev":99`) {
		t.Fatalf("expected compact single-line JSON with rev 99, got:\n%s", compact.String())
	}

	// 2. --pretty produces indented multi-line JSON.
	var pretty bytes.Buffer
	if err := RunAgent(t.Context(), "vrn", []string{"agent", "--pretty", "brief"}, strings.NewReader(""), &pretty); err != nil {
		t.Fatalf("vrn agent --pretty brief: %v", err)
	}
	if !strings.Contains(pretty.String(), "\n  \"project\": \"demo\"") {
		t.Fatalf("expected indented JSON with --pretty, got:\n%s", pretty.String())
	}

	// 3. -pretty also pretty-prints passthrough JSON writer commands like audit.
	tmpFile := filepath.Join(t.TempDir(), "clean.txt")
	if err := os.WriteFile(tmpFile, []byte("clean sample text\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var auditOut bytes.Buffer
	if err := RunAgent(t.Context(), "vrn", []string{"agent", "-pretty", "audit", tmpFile}, strings.NewReader(""), &auditOut); err != nil {
		t.Fatalf("vrn agent -pretty audit: %v", err)
	}
	if !strings.Contains(auditOut.String(), "\n  \"") {
		t.Fatalf("expected indented JSON from audit with -pretty, got:\n%s", auditOut.String())
	}
}

func TestDoctorReportsFinalDeskAfterPortChange(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("HOME", t.TempDir())
	t.Setenv("VRN_RUNTIME_PORTS_DIR", filepath.Join(t.TempDir(), "ports"))
	t.Setenv("VRN_PORT", "")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(deskclient.HeaderProjectID, "after-rebind")
		w.Header().Set("X-VRN-Repo-Full-Name", "team/services/orders")
		_, _ = w.Write([]byte(`{"data":{"rev":23}}`))
	}))
	defer srv.Close()
	port := testServerPort(t, srv)
	c := deskclient.NewLocalClient(deadLocalPort(t), "agent", false)
	defer c.Close()
	c.LookupPort = func(string) (int, bool) { return port, true }
	report, err := deskcmd.DoctorCmd(t.Context(), c, nil)
	if err != nil {
		t.Fatal(err)
	}
	desk := report["checks"].(deskclient.Object)["desk"].(deskclient.Object)
	if desk["ok"] != true || desk["url"] != srv.URL || desk["project"] != "after-rebind" ||
		desk["repo_full_name"] != "team/services/orders" || desk["rev"] != int64(23) {
		t.Fatalf("doctor lost Desk identity after a port change: %+v", desk)
	}
}

func TestAgentProposalWithAndWithoutPlanRows(t *testing.T) {
	var received []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/state":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"project": "demo",
				"data":    map[string]any{"rev": 12, "tasks": []any{}, "letters": []any{}},
				"merges":  []any{},
				"repos":   map[string]any{},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/action":
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			received = append(received, body)
			_ = json.NewEncoder(w).Encode(map[string]any{"letter": len(received) + 100})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	port := strings.TrimPrefix(srv.URL, "http://127.0.0.1:")

	// 1. Without --row/--path/--check: body is untouched and has no vrn-plan block.
	var out bytes.Buffer
	if err := RunAgent(t.Context(), "vrn", []string{
		"agent", "-port", port, "proposal", "--rev", "12", "--title", "Plain idea", "--body", "Simple description",
	}, strings.NewReader(""), &out); err != nil {
		t.Fatalf("plain proposal failed: %v", err)
	}
	if len(received) != 1 || received[0]["body"] != "Simple description" || received[0]["title"] != "Plain idea" {
		t.Fatalf("unexpected plain proposal payload: %+v", received)
	}

	// 2. With repeatable --row/--path/--check: appends fenced ```vrn-plan JSON block.
	out.Reset()
	if err := RunAgent(t.Context(), "vrn", []string{
		"agent", "-port", port, "proposal",
		"--rev", "12",
		"--title", "Idea with plan",
		"--body", "Proposal summary",
		"--row", "R1: Add CLI command",
		"--path", "cmd/vrn/",
		"--path", "internal/agentcli/",
		"--check", "go test -race ./cmd/vrn/...",
		"--row", "R2: Add UI wiring",
		"--path", "web/src/",
		"--check", "bun test",
	}, strings.NewReader(""), &out); err != nil {
		t.Fatalf("proposal with plan failed: %v", err)
	}
	if len(received) != 2 {
		t.Fatalf("expected 2 requests, got %d", len(received))
	}
	gotBody, _ := received[1]["body"].(string)
	if !strings.HasPrefix(gotBody, "Proposal summary\n\n```vrn-plan\n") || !strings.HasSuffix(gotBody, "\n```") {
		t.Fatalf("unexpected vrn-plan formatted body:\n%s", gotBody)
	}
	jsonPart := strings.TrimSuffix(strings.TrimPrefix(gotBody, "Proposal summary\n\n```vrn-plan\n"), "\n```")
	var planRows []proposalPlanRow
	if err := json.Unmarshal([]byte(jsonPart), &planRows); err != nil {
		t.Fatalf("unmarshal vrn-plan block failed: %v\n%s", err, jsonPart)
	}
	if len(planRows) != 2 ||
		planRows[0].Text != "R1: Add CLI command" ||
		len(planRows[0].Paths) != 2 || planRows[0].Paths[0] != "cmd/vrn/" || planRows[0].Paths[1] != "internal/agentcli/" ||
		len(planRows[0].RequiredChecks) != 1 || planRows[0].RequiredChecks[0] != "go test -race ./cmd/vrn/..." ||
		planRows[1].Text != "R2: Add UI wiring" ||
		len(planRows[1].Paths) != 1 || planRows[1].Paths[0] != "web/src/" ||
		len(planRows[1].RequiredChecks) != 1 || planRows[1].RequiredChecks[0] != "bun test" {
		t.Fatalf("unexpected decoded vrn-plan rows: %+v", planRows)
	}

	// 3. Validation errors: path/check before row, absolute/traversal path, empty row, duplicate check, task ref in row.
	invalidCases := [][]string{
		{"agent", "-port", port, "proposal", "--rev", "12", "--title", "Bad", "--body", "Body", "--path", "cmd/vrn/"},
		{"agent", "-port", port, "proposal", "--rev", "12", "--title", "Bad", "--body", "Body", "--check", "go test"},
		{"agent", "-port", port, "proposal", "--rev", "12", "--title", "Bad", "--body", "Body", "--row", "R1", "--path", "/etc/passwd"},
		{"agent", "-port", port, "proposal", "--rev", "12", "--title", "Bad", "--body", "Body", "--row", "R1", "--path", "../outside"},
		{"agent", "-port", port, "proposal", "--rev", "12", "--title", "Bad", "--body", "Body", "--row", "   "},
		{"agent", "-port", port, "proposal", "--rev", "12", "--title", "Bad", "--body", "Body", "--row", "R1", "--check", "dup", "--check", "dup"},
		{"agent", "-port", port, "proposal", "--rev", "12", "--title", "Bad", "--body", "Body", "--row", "Refs VRN-99"},
	}
	for _, args := range invalidCases {
		out.Reset()
		if err := RunAgent(t.Context(), "vrn", args, strings.NewReader(""), &out); err == nil {
			t.Fatalf("expected error for invalid proposal args %v, got nil (out=%s)", args, out.String())
		}
	}
}

func TestHelpDocumentsContextTierAndSpecSubcommands(t *testing.T) {
	var ctxHelp bytes.Buffer
	if err := RunAgent(t.Context(), "vrn", []string{"agent", "context", "--help"}, strings.NewReader(""), &ctxHelp); err != nil {
		t.Fatalf("context --help failed: %v", err)
	}
	for _, want := range []string{"--tier", "l0", "l1", "l2", "--search"} {
		if !strings.Contains(ctxHelp.String(), want) {
			t.Fatalf("context --help missing %q:\n%s", want, ctxHelp.String())
		}
	}

	var specHelp bytes.Buffer
	if err := RunAgent(t.Context(), "vrn", []string{"agent", "spec", "--help"}, strings.NewReader(""), &specHelp); err != nil {
		t.Fatalf("spec --help failed: %v", err)
	}
	for _, want := range []string{"archive", "overview", "read", "ls", "tree", "abstract"} {
		if !strings.Contains(specHelp.String(), want) {
			t.Fatalf("spec --help missing %q:\n%s", want, specHelp.String())
		}
	}
}

func TestSubcommandUsageErrorsAreShort(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/state" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"project": "demo",
			"repos":   map[string]any{},
			"data": map[string]any{
				"rev": 15,
				"tasks": []any{
					map[string]any{
						"id": "t-544", "number": 544, "plan": 1, "verdict": "approve", "state": "results_due",
						"parts": []any{map[string]any{"key": "R1", "state": "missing", "paths": []string{"a.go"}}},
					},
				},
			},
		})
	}))
	defer srv.Close()
	port := strings.TrimPrefix(srv.URL, "http://127.0.0.1:")

	cases := []struct {
		name       string
		subcmd     string
		args       []string
		wantReason string
	}{
		{"check-write unknown flag", "check-write", []string{"check-write", "VRN-544", "-rev", "15", "-part", "R1"}, "-rev"},
		{"check-write missing run", "check-write", []string{"check-write", "VRN-544", "-part", "R1", "-all"}, "-run"},
		{"check-write missing part", "check-write", []string{"check-write", "VRN-544", "-run", "7", "-all"}, "-part"},
		{"check-write missing paths", "check-write", []string{"check-write", "VRN-544", "-run", "7", "-part", "R1"}, "-all"},
		{"start missing rev", "start", []string{"start", "VRN-544", "-part", "R1"}, "-rev"},
		{"start invalid task", "start", []string{"start", "BAD", "-rev", "15", "-part", "R1"}, "VRN-N"},
		{"stop missing rev", "stop", []string{"stop", "VRN-544", "-run", "7"}, "-rev"},
		{"submit missing rev", "submit", []string{"submit", "VRN-544", "-part", "R1", "-body", "ok"}, "-rev"},
		{"submit missing body", "submit", []string{"submit", "VRN-544", "-rev", "15", "-part", "R1"}, "-body"},
		{"plan invalid task", "plan", []string{"plan", "BAD", "-rev", "15"}, "VRN-N"},
		{"plan unknown flag", "plan", []string{"plan", "VRN-544", "-unknown"}, "-unknown"},
		{"plan missing rev", "plan", []string{"plan", "VRN-544", "-row", "R1"}, "-rev"},
		{"proposal missing rev", "proposal", []string{"proposal", "-title", "T", "-body", "B"}, "-rev"},
		{"proposal missing body", "proposal", []string{"proposal", "-rev", "15", "-title", "T"}, "-title"},
		{"progress missing body", "progress", []string{"progress", "VRN-544", "-rev", "15"}, "-body"},
		{"ask missing title", "ask", []string{"ask", "VRN-544", "-rev", "15", "-body", "B"}, "-title"},
		{"critical missing body", "critical", []string{"critical", "VRN-544", "-rev", "15", "-part", "R1", "-change", "C"}, "-body"},
		{"discover missing body", "discover", []string{"discover", "-title", "T"}, "-title"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			fullArgs := append([]string{"agent", "-port", port}, tc.args...)
			err := RunAgent(t.Context(), "vrn", fullArgs, strings.NewReader(""), &out)
			if err == nil || out.Len() != 0 {
				t.Fatalf("expected error with empty stdout, got err=%v out=%q", err, out.String())
			}
			msg := err.Error()
			if len(msg) > maxUsageErrorBytes {
				t.Fatalf("error too long (%d > %d): %q", len(msg), maxUsageErrorBytes, msg)
			}
			if !strings.Contains(msg, "Использование: vrn agent "+tc.subcmd) {
				t.Fatalf("expected %s usage hint, got %q", tc.subcmd, msg)
			}
			if !strings.Contains(msg, tc.wantReason) {
				t.Fatalf("expected reason containing %q, got %q", tc.wantReason, msg)
			}
			if strings.Contains(msg, "handoff offer") {
				t.Fatalf("unexpected global usage dump: %q", msg)
			}
		})
	}
}

func TestCheckWriteAllAndStartNextCmd(t *testing.T) {
	dir := t.TempDir()
	root, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	head := initDiscoverTestGitRepo(t, root, "feat/vrn-544-r1")
	t.Chdir(root)

	partPaths := []string{"internal/agentcli/usage_hint.go", "internal/agentcli/check_write.go"}
	var runs []any
	var checkedPaths []string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/state":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"project": "demo",
				"repos":   map[string]any{"demo": map[string]any{"Path": root, "Branch": "main"}},
				"data": map[string]any{
					"rev": 40,
					"tasks": []any{
						map[string]any{
							"id": "t-544", "number": 544, "repo": "demo", "branch": "main",
							"plan": 1, "verdict": "approve", "state": "results_due",
							"runs":  runs,
							"parts": []any{map[string]any{"key": "R1", "state": "missing", "paths": partPaths}},
						},
					},
				},
			})
		case "/api/action":
			runs = []any{map[string]any{"id": 77, "part": "R1", "plan": 1, "root": root, "branch": "feat/vrn-544-r1", "base": head, "holder": "sol-544-r1"}}
			_ = json.NewEncoder(w).Encode(map[string]any{"run": 77})
		case "/api/check-write":
			var req struct {
				Paths []string `json:"paths"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			checkedPaths = slices.Clone(req.Paths)
			if err := gitcheck.CheckWritePaths(root, partPaths, req.Paths); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"allowed": true, "rev": 40, "run": 77, "part": "R1"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	port := strings.TrimPrefix(srv.URL, "http://127.0.0.1:")

	// 1. start returns ready-to-run next_cmd and context_cmd.
	var out bytes.Buffer
	if err := RunAgent(t.Context(), "vrn", []string{
		"agent", "-port", port, "start", "VRN-544", "-rev", "40", "-part", "R1", "-holder", "sol-544-r1",
	}, strings.NewReader(""), &out); err != nil {
		t.Fatalf("start failed: %v", err)
	}
	var startResp map[string]any
	if err := json.Unmarshal(out.Bytes(), &startResp); err != nil {
		t.Fatalf("decode start output: %v\n%s", err, out.String())
	}
	if startResp["next_cmd"] != "vrn agent check-write VRN-544 -run 77 -part R1 -all" {
		t.Fatalf("unexpected next_cmd: %v", startResp["next_cmd"])
	}
	if startResp["context_cmd"] != "vrn agent context VRN-544 --part R1 --tier l0" {
		t.Fatalf("unexpected context_cmd: %v", startResp["context_cmd"])
	}

	// 2. check-write -all validates every approved path of the part through /api/check-write.
	out.Reset()
	if err := RunAgent(t.Context(), "vrn", []string{
		"agent", "-port", port, "check-write", "VRN-544", "-run", "77", "-part", "R1", "-all",
	}, strings.NewReader(""), &out); err != nil {
		t.Fatalf("check-write -all failed: %v", err)
	}
	if !slices.Equal(checkedPaths, partPaths) {
		t.Fatalf("expected server to check %v, got %v", partPaths, checkedPaths)
	}
	if !strings.Contains(out.String(), `"allowed":true`) {
		t.Fatalf("expected allowed=true, got %s", out.String())
	}

	// 3. Server symlink/containment checks are preserved when using -all.
	outside := filepath.Join(t.TempDir(), "outside.go")
	if err := os.WriteFile(outside, []byte("package outside\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	linkPath := filepath.Join(root, "internal", "agentcli", "usage_hint.go")
	if err := os.MkdirAll(filepath.Dir(linkPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, linkPath); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := RunAgent(t.Context(), "vrn", []string{
		"agent", "-port", port, "check-write", "VRN-544", "-run", "77", "-part", "R1", "-all",
	}, strings.NewReader(""), &out); err == nil || out.Len() != 0 {
		t.Fatalf("expected symlink rejection with -all, got err=%v out=%q", err, out.String())
	}
}

func TestErgonomicsCommonFlagMistakeHints(t *testing.T) {
	repoDir := t.TempDir()
	initDiscoverTestGitRepo(t, repoDir, "main")

	var submitCount int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/state":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"project": "demo",
				"repos":   map[string]any{},
				"data": map[string]any{
					"rev": 15,
					"tasks": []any{
						map[string]any{
							"id": "t-500", "number": 500, "plan": 1, "verdict": "approve", "state": "results_due",
							"parts": []any{map[string]any{"key": "R1", "state": "missing"}},
						},
					},
				},
			})
		case "/api/action":
			submitCount++
			_ = json.NewEncoder(w).Encode(map[string]any{"request": 101, "rev": 16})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	port := strings.TrimPrefix(srv.URL, "http://127.0.0.1:")

	mistakeCases := []struct {
		name  string
		args  []string
		wants []string
	}{
		{"submit --proof", []string{"submit", "VRN-500", "-rev", "15", "-part", "R1", "--proof", "p.json"}, []string{"-evidence", "Использование: vrn agent submit"}},
		{"submit -proof", []string{"submit", "VRN-500", "-rev", "15", "-part", "R1", "-proof", "p.json"}, []string{"-evidence", "Использование: vrn agent submit"}},
		{"submit --proof empty", []string{"submit", "VRN-500", "-rev", "15", "-part", "R1", "--proof", ""}, []string{"-evidence", "Использование: vrn agent submit"}},
		{"submit --summary", []string{"submit", "VRN-500", "-rev", "15", "-part", "R1", "--summary", "done"}, []string{"-body", "Использование: vrn agent submit"}},
		{"submit -summary", []string{"submit", "VRN-500", "-rev", "15", "-part", "R1", "-summary", "done"}, []string{"-body", "Использование: vrn agent submit"}},
		{"evaluate positional task + -run", []string{"evaluate", "VRN-500", "-run", "12"}, []string{"VRN-500", `vrn agent evaluate -ref HEAD -cmd "..."`}},
		{"evaluate -run", []string{"evaluate", "-run", "12", "-cmd", "echo ok"}, []string{"-run", `vrn agent evaluate -ref HEAD -cmd "..."`}},
		{"evaluate --run", []string{"evaluate", "--run", "12", "-cmd", "echo ok"}, []string{"-run", `vrn agent evaluate -ref HEAD -cmd "..."`}},
		{"brief VRN-500", []string{"brief", "VRN-500"}, []string{"vrn agent show VRN-500 -compact", "Использование: vrn agent brief"}},
		{"brief -ready VRN-500", []string{"brief", "-ready", "VRN-500"}, []string{"vrn agent show VRN-500 -compact", "Использование: vrn agent brief"}},
		{"brief unknown positional", []string{"brief", "extra"}, []string{"extra", "Использование: vrn agent brief"}},
	}

	for _, tc := range mistakeCases {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			err := RunAgent(t.Context(), "vrn", append([]string{"agent", "-port", port}, tc.args...), strings.NewReader(""), &out)
			if err == nil || out.Len() != 0 {
				t.Fatalf("expected error with empty stdout, got err=%v out=%q", err, out.String())
			}
			msg := err.Error()
			if len(msg) > maxUsageErrorBytes {
				t.Fatalf("error too long (%d > %d): %q", len(msg), maxUsageErrorBytes, msg)
			}
			for _, want := range tc.wants {
				if !strings.Contains(msg, want) {
					t.Fatalf("error %q missing %q", msg, want)
				}
			}
		})
	}

	// Valid invocations continue to succeed unchanged.
	var out bytes.Buffer
	if err := RunAgent(t.Context(), "vrn", []string{"agent", "-port", port, "brief", "-compact"}, strings.NewReader(""), &out); err != nil {
		t.Fatalf("valid brief failed: %v", err)
	}
	out.Reset()
	if err := RunAgent(t.Context(), "vrn", []string{"agent", "-port", port, "submit", "VRN-500", "-rev", "15", "-part", "R1", "-body", "done --proof"}, strings.NewReader(""), &out); err != nil || submitCount != 1 {
		t.Fatalf("valid submit failed: err=%v submitCount=%d out=%s", err, submitCount, out.String())
	}
	out.Reset()
	if err := RunAgent(t.Context(), "vrn", []string{"agent", "evaluate", "-ref", "HEAD", "-dir", repoDir, "-cmd", "echo ok"}, strings.NewReader(""), &out); err != nil {
		t.Fatalf("valid evaluate failed: %v\nout=%s", err, out.String())
	}

	// Hidden mistype traps stay invisible in submit --help output.
	out.Reset()
	if err := RunAgent(t.Context(), "vrn", []string{"agent", "submit", "--help"}, strings.NewReader(""), &out); err != nil {
		t.Fatalf("submit --help failed: %v", err)
	}
	for _, bad := range []string{"--proof", "--summary"} {
		if strings.Contains(out.String(), bad) {
			t.Fatalf("submit --help leaked hidden flag %q:\n%s", bad, out.String())
		}
	}
}
