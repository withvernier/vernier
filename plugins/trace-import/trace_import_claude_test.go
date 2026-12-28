package traceimport

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"vernier/plugins/trace-import/internal/coordinator"
)

func TestClaudeTraceImportVerifiesCwdAndKeepsLinkedTools(t *testing.T) {
	_, _, base := traceImportFixtureScope(t)
	checkout := filepath.Join(base, "shared-name")
	foreign := filepath.Join(base, "shared", "name")
	traceImportGit(t, base, "init", "--template=", checkout)
	traceImportGit(t, base, "init", "--template=", foreign)
	scope, err := newTraceImportScope(t.Context(), checkout)
	if err != nil {
		t.Fatal(err)
	}
	projects := filepath.Join(base, "projects")
	encode := strings.NewReplacer("/", "-", "_", "-")
	dir := encode.Replace(checkout)
	if dir != encode.Replace(foreign) {
		t.Fatal("fixture paths must produce the same Claude directory name")
	}

	trusted := claudeTraceFixtureRows(t, "verified-session", checkout)
	writeTraceJSONLFixture(t, projects, filepath.Join(dir, "verified-session.jsonl"), trusted)
	writeTraceJSONLFixture(t, projects, filepath.Join(dir, "foreign-session.jsonl"),
		claudeTraceFixtureRow(t, "foreign-session", foreign, "user", `"secret@example.invalid"`)+"\ninvalid payload")
	writeTraceJSONLFixture(t, projects, filepath.Join(dir, "missing-cwd.jsonl"),
		claudeTraceFixtureRow(t, "missing-cwd", "", "user", `[{"type":"text","cwd":`+marshalTraceFixture(t, checkout)+`}]`)+"\ninvalid payload")
	writeTraceJSONLFixture(t, projects, filepath.Join(dir, "remote-cwd.jsonl"),
		claudeTraceFixtureRow(t, "remote-cwd", "ssh://example.invalid/repo", "user", `"remote"`)+"\ninvalid payload")
	writeTraceJSONLFixture(t, projects, filepath.Join(dir, "conflicting-cwd.jsonl"),
		claudeTraceFixtureRows(t, "conflicting-cwd", checkout)+"\n"+
			claudeTraceFixtureRow(t, "conflicting-cwd", foreign, "user", `"change of cwd"`))
	writeTraceJSONLFixture(t, projects, filepath.Join(dir, "conflicting-session.jsonl"),
		claudeTraceFixtureRows(t, "conflicting-session", checkout)+"\n"+
			claudeTraceFixtureRow(t, "changed-session", checkout, "user", `"change of session"`))
	writeTraceJSONLFixture(t, projects, filepath.Join(dir, "duplicate-cwd.jsonl"),
		strings.Replace(claudeTraceFixtureRow(t, "duplicate-cwd", checkout, "user", `"content"`),
			`"cwd":`, `"cwd":`+marshalTraceFixture(t, foreign)+`,"cwd":`, 1))
	writeTraceJSONLFixture(t, projects, filepath.Join(dir, "duplicate-session.jsonl"), "invalid payload")
	writeTraceJSONLFixture(t, projects, filepath.Join("-other-project", "duplicate-session.jsonl"), "invalid payload")

	batch, err := importClaudeTraceSessions(t.Context(), scope, projects)
	if err != nil {
		t.Fatal(err)
	}
	assertTraceJSONLFixtureEpisode(t, batch, "verified-session", coordinator.TPTestPass, coordinator.TPTestFail)
	want := map[traceImportSkip]int{
		traceImportRepositoryMismatch: 1,
		traceImportOwnershipMissing:   1,
		traceImportOwnershipMalformed: 2,
		traceImportOwnershipConflict:  3,
	}
	if !reflect.DeepEqual(batch.Skipped, want) {
		t.Fatalf("skip counts = %v, want %v", batch.Skipped, want)
	}
}

func TestClaudeTraceImportAcceptsLinkedWorktreeFromCwd(t *testing.T) {
	scope, checkout, base := traceImportFixtureScope(t)
	traceImportGit(t, checkout, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid",
		"commit", "--allow-empty", "-m", "fixture")
	linked := filepath.Join(base, "linked")
	traceImportGit(t, checkout, "worktree", "add", "--detach", linked)
	projects := filepath.Join(base, "projects")
	dir := strings.ReplaceAll(linked, "/", "-")
	writeTraceJSONLFixture(t, projects, filepath.Join(dir, "linked-session.jsonl"),
		claudeTraceFixtureRows(t, "linked-session", linked)+"\n"+
			claudeTraceFixtureRow(t, "linked-session", checkout, "user", `"same repository"`))

	batch, err := importClaudeTraceSessions(t.Context(), scope, projects)
	if err != nil {
		t.Fatal(err)
	}
	assertTraceJSONLFixtureEpisode(t, batch, "linked-session", coordinator.TPTestPass, coordinator.TPTestFail)
	if len(batch.Skipped) != 0 {
		t.Fatalf("unexpected skip counts: %v", batch.Skipped)
	}
}

func claudeTraceFixtureRows(t *testing.T, id, cwd string) string {
	t.Helper()
	return strings.Join([]string{
		`{"type":"file-history-snapshot","snapshot":{"cwd":"untrusted"}}`,
		claudeTraceFixtureRow(t, id, cwd, "user", `"synthetic-token"`),
		claudeTraceFixtureRow(t, id, "", "assistant", `[
			{"type":"tool_use","id":"pass","name":"Bash","input":{"command":"go test ./internal/private"}},
			{"type":"tool_use","id":"fail","name":"Bash","input":{"command":"pytest private_case.py"}},
			{"type":"tool_use","id":"incomplete","name":"Bash","input":{"command":"go test ./..."}},
			{"type":"tool_use","id":"ambiguous","name":"Bash","input":{"command":"go test ./..."}},
			{"type":"tool_use","id":"compound","name":"Bash","input":{"command":"go test ./...; true"}},
			{"type":"tool_use","id":"setup","name":"Bash","input":{"command":"go test ./..."}},
			{"type":"tool_use","id":"denied","name":"Bash","input":{"command":"pytest"}},
			{"type":"tool_use","id":"unsupported","name":"Read","input":{"command":"go test ./..."}}
		]`),
		strings.TrimSuffix(claudeTraceFixtureRow(t, id, "", "user", `[
			{"type":"tool_result","tool_use_id":"pass","is_error":false,"content":"secret@example.invalid"}
		]`), "}") + `,"toolUseResult":{"stdout":"secret@example.invalid","interrupted":false}}`,
		claudeTraceFixtureRow(t, id, "", "user", `[
			{"type":"tool_result","tool_use_id":"orphan","is_error":false,"exit_code":0},
			{"type":"tool_result","tool_use_id":"fail","is_error":true,"exit_code":1},
			{"type":"tool_result","tool_use_id":"compound","is_error":false,"exit_code":0},
			{"type":"tool_result","tool_use_id":"unsupported","is_error":false,"exit_code":0},
			{"type":"tool_result","tool_use_id":"ambiguous","is_error":false,"exit_code":0},
			{"type":"tool_result","tool_use_id":"ambiguous","is_error":true,"exit_code":1},
			{"type":"tool_result","tool_use_id":"setup","is_error":true,"exit_code":1},
			{"type":"tool_result","tool_use_id":"denied","is_error":true,"content":"permission denied"},
			{"type":"text","text":"exit_code=0","tool_use_id":"incomplete"}
		]`),
	}, "\n")
}

func claudeTraceFixtureRow(t *testing.T, id, cwd, kind, content string) string {
	t.Helper()
	var compact bytes.Buffer
	if err := json.Compact(&compact, []byte(content)); err != nil {
		t.Fatal(err)
	}
	row := `{"type":"` + kind + `","sessionId":"` + id + `","timestamp":"` + traceJSONLFixtureTime + `"`
	if cwd != "" {
		row += `,"cwd":` + marshalTraceFixture(t, cwd)
	}
	return row + `,"message":{"role":"` + kind + `","content":` + compact.String() + "}}"
}
