package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"vernier/internal/agentcli/deskclient"
	"vernier/internal/coordinator"
)

func TestTraceImportOperatorHelpCompletionAndAgentAliases(t *testing.T) {
	for _, tt := range []struct {
		args []string
		want []string
	}{
		{[]string{"--help"}, []string{"trace", "Import scrubbed local agent traces"}},
		{[]string{"trace", "--help"}, []string{"import"}},
		{[]string{"trace", "import", "--help"}, []string{"--source", "codex, agy, claude, cursor, opencode, or auto"}},
		{[]string{"completion", "bash"}, []string{"rag trace mcp", `compgen -W "import"`, "codex agy claude cursor opencode auto"}},
		{[]string{"completion", "zsh"}, []string{"'trace:Import", "compadd -- import", "codex agy claude cursor opencode auto"}},
		{[]string{"completion", "fish"}, []string{"-a 'trace'", "' -a 'import'", "codex agy claude cursor opencode auto"}},
	} {
		var out bytes.Buffer
		err := runWithProgram(t.Context(), "vrn", tt.args, nil, &out, io.Discard)
		if err != nil {
			t.Fatalf("%v: %v", tt.args, err)
		}
		for _, want := range tt.want {
			got := out.String()
			if slices.Contains(tt.args, "--help") {
				got = strings.Join(strings.Fields(got), " ")
			}
			if !strings.Contains(got, want) {
				t.Errorf("%v missing %q in %s", tt.args, want, out.String())
			}
		}
	}
	for _, tt := range []struct {
		prog string
		args []string
	}{
		{"vrn", []string{"agent", "trace", "import", "--source", "auto"}},
		{"vrn-agent", []string{"trace", "import", "--source", "auto"}},
		{"vrn", []string{"trace", "import"}},
		{"vrn", []string{"trace", "import", "--source", "unsupported"}},
	} {
		if err := runWithProgram(t.Context(), tt.prog, tt.args, nil, io.Discard, io.Discard); err == nil {
			t.Errorf("%s %v accepted", tt.prog, tt.args)
		}
	}
}

func TestTraceImportAutoUsesAllSupportedSourcesInOrder(t *testing.T) {
	repo, home, hash := traceCommandFixture(t)
	writeTraceCommandCodex(t, home, repo, 1)
	writeTraceCommandAgy(t, home, repo)

	foreign := filepath.Join(home, "foreign")
	traceImportGit(t, home, "init", "--template=", foreign)
	for id, cwd := range map[string]string{"private-claude-session": repo, "foreign-claude-session": foreign} {
		writeTraceJSONLFixture(t, home, ".claude/projects/-fixture/"+id+".jsonl", claudeTraceFixtureRows(t, id, cwd))
	}
	writeTraceCommandCursor(t, home, repo)
	writeTraceCommandOpenCode(t, home, repo)

	desk := newTraceCommandDesk(t, hash)
	first, err := runTraceCommand(t, "auto")
	if err != nil {
		t.Fatal(err)
	}
	second, err := runTraceCommand(t, "auto")
	if err != nil {
		t.Fatal(err)
	}
	const skip = "Skipped claude: repository_mismatch (1).\n"
	if first != skip+"Trace import: 5 imported, 0 duplicates, 1 skipped.\n" ||
		second != skip+"Trace import: 0 imported, 5 duplicates, 1 skipped.\n" {
		t.Fatalf("unexpected summaries %q and %q", first, second)
	}
	desk.mu.Lock()
	defer desk.mu.Unlock()
	if desk.probes != 2 || len(desk.requests) != 2 || !reflect.DeepEqual(desk.requests[0], desk.requests[1]) {
		t.Fatalf("auto did not replay the same ordered batch, probes=%d requests=%d", desk.probes, len(desk.requests))
	}
	var sources []string
	for _, episode := range desk.requests[0].Episodes {
		sources = append(sources, episode.Source)
	}
	if want := []string{"codex", "agy", "claude", "cursor", "opencode"}; !slices.Equal(sources, want) {
		t.Errorf("sources = %v, want %v", sources, want)
	}
}

func TestTraceImportRejectsDeskMismatchBeforeAdapterReads(t *testing.T) {
	_, _, hash := traceCommandFixture(t)
	for _, tt := range []struct {
		name, repoHeader, project, role, mode string
		authenticated                         bool
		want                                  error
	}{
		{"wrong repository", strings.Repeat("f", 64), "selected", "admin", "local", true, errTraceImportBinding},
		{"missing repository", "", "selected", "admin", "local", true, errTraceImportBinding},
		{"missing project", hash, "", "admin", "local", true, errTraceImportBinding},
		{"wrong project", hash, "other", "admin", "local", true, errTraceImportBinding},
		{"agent credential", hash, "selected", "agent", "local", true, errTraceImportOperator},
		{"unauthenticated", hash, "selected", "", "local", false, errTraceImportOperator},
		{"remote Desk", hash, "selected", "admin", "remote", true, errTraceImportOperator},
	} {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != "/api/auth/me" {
					t.Errorf("unexpected Desk request %s %s", r.Method, r.URL.Path)
				}
				w.Header().Set(deskclient.HeaderRepoHash, tt.repoHeader)
				w.Header().Set(deskclient.HeaderProjectID, tt.project)
				fmt.Fprintf(w, `{"authenticated":%t,"mode":%q,"role":%q}`, tt.authenticated, tt.mode, tt.role)
			}))
			defer srv.Close()
			port := srv.Listener.Addr().(*net.TCPAddr).Port
			publishTraceCommandDesk(t, hash, port)
			restore := deskclient.PushActiveTarget(deskclient.ActiveTarget{Project: "selected"})
			defer restore()
			adapters := []traceImportAdapter{{
				name: "codex",
				root: func(string) string {
					t.Error("adapter root was resolved before Desk verification")
					return ""
				},
				read: func(context.Context, traceImportScope, string) (traceJSONLBatch, error) {
					t.Error("adapter read logs before Desk verification")
					return traceJSONLBatch{}, nil
				},
			}}
			env := &ctxRunEnv{ctx: t.Context(), port: port, out: io.Discard}
			if err := runTraceImport(env, "auto", adapters); !errors.Is(err, tt.want) {
				t.Errorf("error = %v, want %v", err, tt.want)
			}
		})
	}
}

func TestTraceImportRetryAfterPartialBatchUsesScrubbedStableEpisodes(t *testing.T) {
	repo, home, hash := traceCommandFixture(t)
	desk := newTraceCommandDesk(t, hash)
	desk.mu.Lock()
	desk.failOn = 2
	desk.mu.Unlock()
	writeTraceCommandCodex(t, home, repo, 25)

	first, err := runTraceCommand(t, "codex")
	if err == nil || !strings.Contains(err.Error(), "Rerun the same command") ||
		first != "Trace import: 12 imported, 0 duplicates, 0 skipped, 13 unconfirmed.\n" {
		t.Fatalf("partial summary = %q, err = %v", first, err)
	}
	if strings.Contains(err.Error(), "secret-output") {
		t.Fatal("Desk response body leaked into retry diagnostic")
	}
	second, err := runTraceCommand(t, "codex")
	if err != nil || second != "Trace import: 1 imported, 24 duplicates, 0 skipped.\n" {
		t.Fatalf("retry summary = %q, err = %v", second, err)
	}
	desk.mu.Lock()
	defer desk.mu.Unlock()
	if len(desk.seen) != 25 || len(desk.requests) != 5 {
		t.Fatalf("stored = %d, requests = %d", len(desk.seen), len(desk.requests))
	}
	for i := range 2 {
		if !reflect.DeepEqual(desk.requests[i], desk.requests[i+2]) {
			t.Errorf("retry batch %d changed", i)
		}
	}
	if len(desk.requests[4].Episodes) != 1 {
		t.Error("final batch should contain the one remaining episode")
	}
}

func traceCommandFixture(t *testing.T) (repo, home, hash string) {
	t.Helper()
	scope, repo, home := traceImportFixtureScope(t)
	t.Chdir(repo)
	for key, val := range map[string]string{
		"HOME": home, "USERPROFILE": home, "VRN_CONFIG_DIR": filepath.Join(home, "config"),
		"VRN_RUNTIME_PORTS_DIR": filepath.Join(home, "ports"),
		"CODEX_HOME":            "", "CLAUDE_CONFIG_DIR": "", "APPDATA": "", "XDG_DATA_HOME": "", "XDG_CONFIG_HOME": "",
		"VRN_TOKEN": "", "VRN_SERVER_URL": "", "VRN_PROFILE": "", "VRN_PORT": "", "VRN_PROJECT": "", "VRN_REPO": "",
		"VRN_OPERATOR_TOKEN": "synthetic-operator-token",
	} {
		t.Setenv(key, val)
	}
	if err := os.Unsetenv("VRN_PORT"); err != nil {
		t.Fatal(err)
	}
	return repo, home, deskclient.RepoRootHash(scope.repo.projectRoot)
}

func publishTraceCommandDesk(t *testing.T, hash string, port int) {
	t.Helper()
	repo, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	dir := os.Getenv("VRN_RUNTIME_PORTS_DIR")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	writeTraceJSONLFixture(t, dir, hash[:16]+".json", marshalTraceFixture(t, deskclient.RuntimePortRecord{
		Repo: repo, RepoHash: hash, ProjectID: "selected", ProjectSlug: "selected", PID: os.Getpid(), Port: port,
	}))
}

func runTraceCommand(t *testing.T, source string) (string, error) {
	t.Helper()
	// No explicit port. The production resolver selects the registered project.
	var out bytes.Buffer
	err := runWithProgram(t.Context(), "vrn", []string{"--project", "selected", "trace", "import", "--source", source},
		nil, &out, io.Discard)
	return out.String(), err
}

func writeTraceCommandCodex(t *testing.T, home, repo string, count int) {
	t.Helper()
	dir := filepath.Join(home, ".codex", "sessions", "2026", "04", "02")
	for i := range count {
		id := fmt.Sprintf("private-codex-session-%02d", i)
		writeTraceJSONLFixture(t, dir, "rollout-"+id+".jsonl", codexTraceFixtureHeader(t, id, repo, "")+
			codexTraceFixtureCall(t, "private-call-id", "pytest private_case.py", repo)+
			codexTraceFixtureOutput(t, "private-call-id", codexTraceFixtureExit(1)))
	}
}

func writeTraceCommandAgy(t *testing.T, home, repo string) {
	t.Helper()
	id := "private-agy-session"
	dir := filepath.Join(home, ".gemini", "antigravity-cli")
	writeTraceJSONLFixture(t, dir, "workspaces.json",
		marshalTraceFixture(t, []map[string]string{{"conversationId": id, "workspacePath": repo}}))
	writeTraceJSONLFixture(t, dir, "conversations/"+id+".jsonl",
		agyTraceFixtureRecord(id, `"step_index":1,"step_type":"tool","state":"ACTIVE","tool_name":"run_command","tool_info":{"parameters":{"CommandLine":"pytest private_case.py"}}`)+"\n"+
			agyTraceFixtureRecord(id, `"step_index":1,"step_type":"tool","state":"ERROR","tool_info":{"exit_code":1,"output":"secret@example.invalid"}`))
}

func writeTraceCommandCursor(t *testing.T, home, repo string) {
	t.Helper()
	id := "private-cursor-session"
	root := traceImportCursorRoot(home)
	writeCursorTraceWorkspace(t, root, "local", map[string]string{"folder": cursorTraceFixtureURI(repo)}, []string{id})
	db := openCursorTraceFixture(t, filepath.Join(root, "globalStorage"), true)
	writeCursorTraceIndex(t, db, cursorTraceGlobalIndex, []map[string]any{cursorTraceHeader(t, id, "local", repo)})
	insertCursorTraceTool(t, db, id, "private-bubble", "private-call-id", "pytest private_case.py",
		"completed", `{"exitCode":0,"output":"secret@example.invalid"}`, 0)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
}

func writeTraceCommandOpenCode(t *testing.T, home, repo string) {
	t.Helper()
	root := filepath.Join(home, ".local", "share", "opencode")
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	db := openOpenCodeTraceFixture(t, root)
	id := "private-opencode-session"
	execTraceSQLiteFixture(t, db, "INSERT INTO project VALUES (?, ?)", "local", repo)
	insertOpenCodeTraceSession(t, db, id, "local", repo)
	insertOpenCodeTracePart(t, db, id, id, 0,
		`{"type":"tool","tool":"bash","callID":"private-call-id","state":{"status":"completed","input":{"command":"pytest private_case.py"},"metadata":{"exit":0},"output":"synthetic-token"}}`)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
}

type traceCommandDesk struct {
	mu       sync.Mutex
	seen     map[string]bool
	requests []traceImportRequest
	probes   int
	failOn   int
}

func newTraceCommandDesk(t *testing.T, hash string) *traceCommandDesk {
	t.Helper()
	desk := &traceCommandDesk{seen: make(map[string]bool)}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		desk.mu.Lock()
		defer desk.mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer synthetic-operator-token" || r.Header.Get("X-VRN-Actor") != "operator" {
			t.Error("Desk request lacked operator authentication")
			w.WriteHeader(http.StatusForbidden)
			return
		}
		w.Header().Set(deskclient.HeaderProjectID, "selected")
		w.Header().Set(deskclient.HeaderRepoHash, hash)
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/auth/me":
			desk.probes++
			fmt.Fprintln(w, `{"authenticated":true,"mode":"local","role":"admin"}`)
		case r.Method == http.MethodPost && r.URL.Path == "/api/trace/import":
			desk.importBatch(t, w, r, hash)
		default:
			t.Errorf("unexpected Desk request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	port := srv.Listener.Addr().(*net.TCPAddr).Port
	publishTraceCommandDesk(t, hash, port)
	return desk
}

func (d *traceCommandDesk) importBatch(t *testing.T, w http.ResponseWriter, r *http.Request, hash string) {
	t.Helper()
	var request traceImportRequest
	body, err := io.ReadAll(r.Body)
	if err != nil || json.Unmarshal(body, &request) != nil || request.RepoHash != hash ||
		len(request.Episodes) == 0 || len(request.Episodes) > 12 || r.Header.Get("Content-Type") != "application/json" {
		t.Error("invalid trace batch")
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	for _, secret := range []string{"secret-output", "secret@example.invalid", "synthetic-token", "private_", "private-", "checkout"} {
		if bytes.Contains(body, []byte(secret)) {
			t.Error("raw fixture data was sent to Desk")
		}
	}
	d.requests = append(d.requests, request)
	var result traceImportResult
	for _, episode := range request.Episodes {
		if _, err := coordinator.ValidateImportedEpisodeJSON(episode.Trace); err != nil ||
			!traceImportDigest.MatchString(episode.SessionIDHash) || episode.ObservedAt.IsZero() {
			t.Error("Desk received an episode outside the canonical wire contract")
		}
		key := episode.Source + ":" + episode.SessionIDHash
		if d.seen[key] {
			result.Duplicates++
		} else {
			d.seen[key] = true
			result.Imported++
		}
	}
	if len(d.requests) == d.failOn {
		http.Error(w, "secret-output", http.StatusServiceUnavailable)
		return
	}
	_ = json.NewEncoder(w).Encode(result)
}
