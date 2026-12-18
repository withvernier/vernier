package agentcli

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func setupUnboundMainHookClient(t *testing.T) (string, client) {
	t.Helper()
	repo := initTestGitRepoBranch(t, "main")
	t.Setenv("XDG_STATE_HOME", "")
	t.Setenv("VRN_AGENT_STATE_DIR", t.TempDir())
	t.Setenv("VRN_HOOK_UNBOUND_MAIN", "")
	if err := os.MkdirAll(filepath.Join(repo, ".vrn"), 0o755); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/hook/binding" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"rev":      1,
			"project":  "demo",
			"bindings": []any{},
		})
	}))
	t.Cleanup(srv.Close)
	return repo, client{origin: srv.URL, actor: "agent", http: srv.Client()}
}

func TestHookUnboundMainReadOnlyAnalysisAllowed(t *testing.T) {
	repo, cli := setupUnboundMainHookClient(t)

	allowedCmds := []string{
		`cd web && bun test`,
		`cd web && bun run lint`,
		`cd web && bun run typecheck`,
		`nl README.md`,
		`golangci-lint run ./...`,
	}

	for _, cmd := range allowedCmds {
		t.Run("agy/"+cmd, func(t *testing.T) {
			var out bytes.Buffer
			payload, _ := json.Marshal(map[string]any{
				"conversationId": "conv-unbound-ro",
				"toolCall": map[string]any{
					"name": "run_command",
					"args": map[string]any{"CommandLine": cmd},
				},
			})
			err := cli.hookCmd(context.Background(), []string{
				"-harness", "agy", "-event", "pre_tool", "-dir", repo,
			}, bytes.NewReader(payload), &out)
			if err != nil || strings.TrimSpace(out.String()) != `{"decision":"allow"}` {
				t.Fatalf("agy unbound main %q expected allow, got out=%q err=%v", cmd, out.String(), err)
			}
		})

		t.Run("codex/"+cmd, func(t *testing.T) {
			var out bytes.Buffer
			payload, _ := json.Marshal(map[string]any{
				"session_id": "sess-codex-ro",
				"tool_name":  "Bash",
				"tool_input": map[string]any{"command": cmd},
			})
			err := cli.hookCmd(context.Background(), []string{
				"-harness", "codex", "-event", "pre_tool", "-dir", repo,
			}, bytes.NewReader(payload), &out)
			if err != nil {
				t.Fatalf("codex unbound main %q expected allow (nil err), got out=%q err=%v", cmd, out.String(), err)
			}
		})
	}
}

func TestHookUnboundMainDenialSurfacesConcreteReason(t *testing.T) {
	repo, cli := setupUnboundMainHookClient(t)

	const wantPrefix = "запись в защищённую ветку main без активного запуска запрещена"

	deniedShell := []struct {
		name       string
		command    string
		wantReason string
	}{
		{"python3 interpreter", `python3 -c 'print(1)'`, `command "python3" is not in read-only allowlist`},
		{"bun install", `bun install`, `bun subcommand "install" is not in read-only allowlist`},
		{"bun run lint --write", `cd web && bun run lint --write`, `bun run lint flag "--write" is not read-only`},
		{"golangci-lint --fix", `golangci-lint run --fix ./...`, `golangci-lint run flag "--fix" mutates files`},
		{"output redirect", `echo hi > out.txt`, `output redirection > out.txt is not read-only`},
		{"cd then rm", `cd web && rm -f a.ts`, `command "rm" is not in read-only allowlist`},
	}

	for _, tc := range deniedShell {
		t.Run("agy/"+tc.name, func(t *testing.T) {
			var out bytes.Buffer
			payload, _ := json.Marshal(map[string]any{
				"conversationId": "conv-unbound-deny",
				"toolCall": map[string]any{
					"name": "run_command",
					"args": map[string]any{"CommandLine": tc.command},
				},
			})
			err := cli.hookCmd(context.Background(), []string{
				"-harness", "agy", "-event", "pre_tool", "-dir", repo,
			}, bytes.NewReader(payload), &out)
			if err != nil {
				t.Fatalf("agy hookCmd err=%v", err)
			}
			var resp struct {
				Decision string `json:"decision"`
				Reason   string `json:"reason"`
			}
			if err := json.Unmarshal(out.Bytes(), &resp); err != nil {
				t.Fatalf("decode agy response %q: %v", out.String(), err)
			}
			if resp.Decision != "deny" {
				t.Fatalf("cmd=%q decision=%q, want deny (raw=%q)", tc.command, resp.Decision, out.String())
			}
			if !strings.Contains(resp.Reason, wantPrefix) {
				t.Fatalf("cmd=%q reason=%q missing prefix %q", tc.command, resp.Reason, wantPrefix)
			}
			if !strings.Contains(resp.Reason, tc.wantReason) {
				t.Fatalf("cmd=%q reason=%q missing concrete read-only reason %q", tc.command, resp.Reason, tc.wantReason)
			}
		})

		t.Run("codex/"+tc.name, func(t *testing.T) {
			var out bytes.Buffer
			payload, _ := json.Marshal(map[string]any{
				"session_id": "sess-codex-deny",
				"tool_name":  "Bash",
				"tool_input": map[string]any{"command": tc.command},
			})
			err := cli.hookCmd(context.Background(), []string{
				"-harness", "codex", "-event", "pre_tool", "-dir", repo,
			}, bytes.NewReader(payload), &out)
			if code, _, ok := IsHookExit(err); !ok || code != 2 {
				t.Fatalf("codex %q expected exit 2, got out=%q err=%v", tc.command, out.String(), err)
			}
			var resp struct {
				Decision string `json:"decision"`
				Reason   string `json:"reason"`
			}
			if err := json.Unmarshal(out.Bytes(), &resp); err != nil {
				t.Fatalf("decode codex response %q: %v", out.String(), err)
			}
			if resp.Decision != "block" {
				t.Fatalf("codex %q decision=%q, want block", tc.command, resp.Decision)
			}
			if !strings.Contains(resp.Reason, wantPrefix) || !strings.Contains(resp.Reason, tc.wantReason) {
				t.Fatalf("codex %q reason=%q missing prefix or concrete reason %q", tc.command, resp.Reason, tc.wantReason)
			}
		})
	}

	t.Run("write_tool_surfaces_reason", func(t *testing.T) {
		var out bytes.Buffer
		payload, _ := json.Marshal(map[string]any{
			"conversationId": "conv-unbound-write",
			"toolCall": map[string]any{
				"name": "edit_file",
				"args": map[string]any{"Path": "README.md", "Replacement": "x"},
			},
		})
		err := cli.hookCmd(context.Background(), []string{
			"-harness", "agy", "-event", "pre_tool", "-dir", repo,
		}, bytes.NewReader(payload), &out)
		if err != nil {
			t.Fatalf("agy edit_file err=%v", err)
		}
		var resp struct {
			Decision string `json:"decision"`
			Reason   string `json:"reason"`
		}
		if err := json.Unmarshal(out.Bytes(), &resp); err != nil {
			t.Fatalf("decode agy edit_file response %q: %v", out.String(), err)
		}
		if resp.Decision != "deny" || !strings.Contains(resp.Reason, wantPrefix) || !strings.Contains(resp.Reason, "write tool on protected branch") {
			t.Fatalf("unexpected edit_file denial: %+v", resp)
		}
	})
}
