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
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"vernier/internal/agentcli/deskclient"
	"vernier/internal/coordinator"
	"vernier/internal/gitcheck/gitcmd"
)

const (
	traceCmdFixtureTime      = "2026-12-24T00:00:00Z"
	traceCmdCodexFixtureTime = "2026-04-02T03:04:05Z"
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
	traceCmdGit(t, home, "init", "--template=", foreign)
	for id, cwd := range map[string]string{"private-claude-session": repo, "foreign-claude-session": foreign} {
		writeTraceCmdFile(t, home, ".claude/projects/-fixture/"+id+".jsonl", traceCmdClaudeRows(t, id, cwd))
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
			collect := func(context.Context, string, string, string) ([]traceImportSourceBatch, error) {
				t.Error("plugin collector read logs before Desk verification")
				return nil, nil
			}
			env := &ctxRunEnv{ctx: t.Context(), port: port, out: io.Discard}
			if err := runTraceImport(env, "auto", collect); !errors.Is(err, tt.want) {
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

func TestTraceImportMissingPluginFailsClosed(t *testing.T) {
	_, _, hash := traceCommandFixture(t)
	t.Setenv("VRN_PLUGINS_DIR", t.TempDir())
	_ = newTraceCommandDesk(t, hash)
	_, err := runTraceCommand(t, "codex")
	if err == nil || !strings.Contains(err.Error(), "vrn-plugin-trace-import") {
		t.Fatalf("missing plugin err = %v, want vrn-plugin-trace-import diagnostic", err)
	}
}

func setupTraceImportTestPlugin(t *testing.T) string {
	t.Helper()
	repoRoot, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	pluginSrc := filepath.Join(repoRoot, "plugins", "trace-import")
	pluginsDir := t.TempDir()
	destDir := filepath.Join(pluginsDir, "trace-import")
	if err := os.MkdirAll(destDir, 0o700); err != nil {
		t.Fatal(err)
	}
	binPath := filepath.Join(destDir, "vrn-plugin-trace-import")
	cmd := exec.CommandContext(t.Context(), "go", "build", "-o", binPath, "./cmd/vrn-plugin-trace-import")
	cmd.Dir = pluginSrc
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build vrn-plugin-trace-import: %v\n%s", err, out)
	}
	manifestRaw, err := os.ReadFile(filepath.Join(pluginSrc, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(destDir, "manifest.json"), manifestRaw, 0o600); err != nil {
		t.Fatal(err)
	}
	return pluginsDir
}

func traceCommandFixture(t *testing.T) (repo, home, hash string) {
	t.Helper()
	pluginsDir := setupTraceImportTestPlugin(t)
	home = t.TempDir()
	repo = filepath.Join(home, "checkout")
	traceCmdGit(t, home, "init", "--template=", repo)
	projectRoot, err := resolveVerifiedTraceCheckout(t.Context(), repo)
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(repo)
	for key, val := range map[string]string{
		"HOME": home, "USERPROFILE": home, "VRN_CONFIG_DIR": filepath.Join(home, "config"),
		"VRN_RUNTIME_PORTS_DIR": filepath.Join(home, "ports"),
		"VRN_PLUGINS_DIR":       pluginsDir,
		"CODEX_HOME":            "", "CLAUDE_CONFIG_DIR": "", "APPDATA": "", "XDG_DATA_HOME": "", "XDG_CONFIG_HOME": "",
		"VRN_TOKEN": "", "VRN_SERVER_URL": "", "VRN_PROFILE": "", "VRN_PORT": "", "VRN_PROJECT": "", "VRN_REPO": "",
		"VRN_OPERATOR_TOKEN": "synthetic-operator-token",
	} {
		t.Setenv(key, val)
	}
	if err := os.Unsetenv("VRN_PORT"); err != nil {
		t.Fatal(err)
	}
	return repo, home, deskclient.RepoRootHash(projectRoot)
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
	writeTraceCmdFile(t, dir, hash[:16]+".json", marshalTraceCmdJSON(t, deskclient.RuntimePortRecord{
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
		header := marshalTraceCmdJSON(t, map[string]any{
			"type":    "session_meta",
			"payload": map[string]string{"id": id, "cwd": repo, "timestamp": traceCmdCodexFixtureTime},
		}) + "\n"
		call := marshalTraceCmdJSON(t, map[string]any{
			"type": "response_item",
			"payload": map[string]string{
				"type":      "function_call",
				"name":      "exec_command",
				"call_id":   "private-call-id",
				"arguments": marshalTraceCmdJSON(t, map[string]string{"cmd": "pytest private_case.py", "workdir": repo}),
			},
		}) + "\n"
		output := marshalTraceCmdJSON(t, map[string]any{
			"type": "response_item",
			"payload": map[string]string{
				"type":    "function_call_output",
				"call_id": "private-call-id",
				"output":  "Chunk ID: abc123\nWall time: 0.1 seconds\nProcess exited with code 1\nFinal output:\nsecret-output",
			},
		}) + "\n"
		writeTraceCmdFile(t, dir, "rollout-"+id+".jsonl", header+call+output)
	}
}

func writeTraceCommandAgy(t *testing.T, home, repo string) {
	t.Helper()
	id := "private-agy-session"
	dir := filepath.Join(home, ".gemini", "antigravity-cli")
	writeTraceCmdFile(t, dir, "workspaces.json",
		marshalTraceCmdJSON(t, []map[string]string{{"conversationId": id, "workspacePath": repo}}))
	rec1 := `{"type":"step_update","conversation_id":"` + id + `","timestamp":"` + traceCmdFixtureTime +
		`","step_update":{"step_index":1,"step_type":"tool","state":"ACTIVE","tool_name":"run_command","tool_info":{"parameters":{"CommandLine":"pytest private_case.py"}}}}`
	rec2 := `{"type":"step_update","conversation_id":"` + id + `","timestamp":"` + traceCmdFixtureTime +
		`","step_update":{"step_index":1,"step_type":"tool","state":"ERROR","tool_info":{"exit_code":1,"output":"secret@example.invalid"}}}`
	writeTraceCmdFile(t, dir, "conversations/"+id+".jsonl", rec1+"\n"+rec2)
}

func writeTraceCommandCursor(t *testing.T, home, repo string) {
	t.Helper()
	id := "private-cursor-session"
	root := traceCmdCursorRoot(home)
	wsPath := filepath.Join(root, "workspaceStorage", "local")
	writeTraceCmdFile(t, wsPath, "workspace.json", marshalTraceCmdJSON(t, map[string]string{"folder": traceCmdFileURI(repo)}))

	when, err := time.Parse(time.RFC3339, traceCmdFixtureTime)
	if err != nil {
		t.Fatal(err)
	}
	wsIndex := marshalTraceCmdJSON(t, map[string]any{
		"allComposers":        []map[string]any{{"composerId": id, "createdAt": when.UnixMilli(), "name": "synthetic-token"}},
		"selectedComposerIds": []string{"unindexed"},
	})
	globalIndex := marshalTraceCmdJSON(t, map[string]any{
		"allComposers": []map[string]any{{
			"composerId": id,
			"createdAt":  when.UnixMilli(),
			"name":       "synthetic-token",
			"workspaceIdentifier": map[string]any{
				"id":  "local",
				"uri": map[string]string{"external": traceCmdFileURI(repo), "scheme": "file", "fsPath": repo},
			},
		}},
		"selectedComposerIds": []string{"unindexed"},
	})
	bubble := marshalTraceCmdJSON(t, map[string]any{
		"type": 2, "bubbleId": "private-bubble", "createdAt": when, "text": "synthetic-token",
		"toolFormerData": map[string]any{
			"tool": 15, "name": "run_terminal_command_v2", "toolCallId": "private-call-id",
			"status": "completed", "result": `{"exitCode":0,"output":"secret@example.invalid"}`,
			"params": marshalTraceCmdJSON(t, map[string]string{"command": "pytest private_case.py", "cwd": "private_case.py"}),
		},
	})
	globalDir := filepath.Join(root, "globalStorage")
	if err := os.MkdirAll(globalDir, 0o700); err != nil {
		t.Fatal(err)
	}
	runTraceCmdSQLitePython(t, `
import sqlite3, sys
ws_db, global_db, ws_idx, global_idx, bubble_key, bubble_val = sys.argv[1:7]
c = sqlite3.connect(ws_db)
c.execute("CREATE TABLE ItemTable (key TEXT UNIQUE ON CONFLICT REPLACE, value BLOB)")
c.execute("INSERT INTO ItemTable VALUES ('composer.composerData', CAST(? AS BLOB))", (ws_idx,))
c.commit()
c.close()

g = sqlite3.connect(global_db)
g.execute("CREATE TABLE ItemTable (key TEXT UNIQUE ON CONFLICT REPLACE, value BLOB)")
g.execute("CREATE TABLE cursorDiskKV (key TEXT PRIMARY KEY, value BLOB)")
g.execute("INSERT INTO ItemTable VALUES ('composer.composerHeaders', CAST(? AS BLOB))", (global_idx,))
g.execute("INSERT INTO cursorDiskKV VALUES (?, CAST(? AS BLOB))", (bubble_key, bubble_val))
g.commit()
g.close()
`, filepath.Join(wsPath, "state.vscdb"), filepath.Join(globalDir, "state.vscdb"), wsIndex, globalIndex, "bubbleId:"+id+":private-bubble", bubble)
}

func writeTraceCommandOpenCode(t *testing.T, home, repo string) {
	t.Helper()
	root := filepath.Join(home, ".local", "share", "opencode")
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	when, err := time.Parse(time.RFC3339, traceCmdFixtureTime)
	if err != nil {
		t.Fatal(err)
	}
	partData := `{"type":"tool","tool":"bash","callID":"private-call-id","state":{"status":"completed","input":{"command":"pytest private_case.py"},"metadata":{"exit":0},"output":"synthetic-token"}}`
	runTraceCmdSQLitePython(t, `
import sqlite3, sys
db_path, repo, when_ms, part_data = sys.argv[1:5]
c = sqlite3.connect(db_path)
c.executescript("""
PRAGMA journal_mode=WAL;
CREATE TABLE project (id TEXT PRIMARY KEY, worktree TEXT NOT NULL);
CREATE TABLE session (id TEXT PRIMARY KEY, project_id TEXT NOT NULL, directory TEXT NOT NULL, time_created INTEGER NOT NULL);
CREATE TABLE message (id TEXT PRIMARY KEY, session_id TEXT NOT NULL);
CREATE TABLE part (id TEXT PRIMARY KEY, message_id TEXT NOT NULL, session_id TEXT NOT NULL, time_created INTEGER NOT NULL, data TEXT NOT NULL);
CREATE INDEX part_session_idx ON part (session_id);
""")
c.execute("INSERT INTO project VALUES ('local', ?)", (repo,))
c.execute("INSERT INTO session VALUES ('private-opencode-session', 'local', ?, ?)", (repo, int(when_ms)))
c.execute("INSERT INTO message VALUES ('msg-private-opencode-session', 'private-opencode-session')")
c.execute("INSERT INTO part VALUES ('part-0', 'msg-private-opencode-session', 'private-opencode-session', 0, ?)", (part_data,))
c.commit()
c.close()
`, filepath.Join(root, "opencode.db"), repo, fmt.Sprintf("%d", when.UnixMilli()), partData)
}

func runTraceCmdSQLitePython(t *testing.T, script string, args ...string) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "python3", append([]string{"-c", script}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("python3 sqlite3 fixture failed: %v\n%s", err, out)
	}
}

func traceCmdGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	if _, err := gitcmd.DirRaw(t.Context(), dir, args...); err != nil {
		t.Fatalf("fixture git %s: %v", args[0], err)
	}
}

func writeTraceCmdFile(t *testing.T, root, name, content string) {
	t.Helper()
	path := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
}

func marshalTraceCmdJSON(t *testing.T, value any) string {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func traceCmdFileURI(path string) string {
	path = filepath.ToSlash(path)
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	return (&url.URL{Scheme: "file", Path: path}).String()
}

func traceCmdCursorRoot(home string) string {
	var config string
	switch runtime.GOOS {
	case "darwin":
		config = filepath.Join(home, "Library", "Application Support")
	case "windows":
		config = filepath.Join(home, "AppData", "Roaming")
	default:
		config = filepath.Join(home, ".config")
	}
	return filepath.Join(config, "Cursor", "User")
}

func traceCmdClaudeRows(t *testing.T, id, cwd string) string {
	t.Helper()
	row := func(kind, rowCWD, content string) string {
		var compact bytes.Buffer
		if err := json.Compact(&compact, []byte(content)); err != nil {
			t.Fatal(err)
		}
		out := `{"type":"` + kind + `","sessionId":"` + id + `","timestamp":"` + traceCmdFixtureTime + `"`
		if rowCWD != "" {
			out += `,"cwd":` + marshalTraceCmdJSON(t, rowCWD)
		}
		return out + `,"message":{"role":"` + kind + `","content":` + compact.String() + "}}"
	}
	return strings.Join([]string{
		`{"type":"file-history-snapshot","snapshot":{"cwd":"untrusted"}}`,
		row("user", cwd, `"synthetic-token"`),
		row("assistant", "", `[
			{"type":"tool_use","id":"pass","name":"Bash","input":{"command":"go test ./internal/private"}},
			{"type":"tool_use","id":"fail","name":"Bash","input":{"command":"pytest private_case.py"}}
		]`),
		strings.TrimSuffix(row("user", "", `[
			{"type":"tool_result","tool_use_id":"pass","is_error":false,"content":"secret@example.invalid"}
		]`), "}") + `,"toolUseResult":{"stdout":"secret@example.invalid","interrupted":false}}`,
		row("user", "", `[
			{"type":"tool_result","tool_use_id":"fail","is_error":true,"exit_code":1}
		]`),
	}, "\n")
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
