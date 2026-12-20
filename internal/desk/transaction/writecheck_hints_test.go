package transaction_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"vernier/internal/desk/transaction"
	"vernier/internal/openspec"
)

const testWriteCheckHintsManifest = `system: {id: demo, name: Demo}
components:
  - id: agent
    name: Команды CLI
    container: cli
    code: [internal/agentcli, cmd/vrn-agent]
  - id: desk
    name: Сервер Desk
    container: server
    code: [internal/desk, cmd/vrn-desk]
traces:
  - {component: agent, file: internal/agentcli/cmd_write.go, symbol: Run, test: internal/agentcli/discover_test.go#TestDiscoverCreatesProposalWithProvenanceWithoutExpandingWriteScope}
  - {component: desk, file: internal/desk/writecheck.go, symbol: checkWrite, test: internal/desk/writecheck_test.go#TestWriteCheckTwoWorktrees}
`

func TestWriteCheckReturnsC4PathHintsOnAllowAndDeny(t *testing.T) {
	f := newProjectFixture(t)
	repo := f.app.repos[f.app.project]
	if err := os.MkdirAll(filepath.Join(repo.Path, "openspec"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo.Path, "openspec", "architecture.yaml"), []byte(testWriteCheckHintsManifest), 0o644); err != nil {
		t.Fatal(err)
	}

	taskID := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Path hints test"}, 200)
	f.post(t, Command{Action: "plan", Task: taskID, Rows: []Criteria{
		{Text: "Edit CLI", Paths: []string{"internal/agentcli/cmd_write.go"}},
	}}, 200)
	f.post(t, Command{Action: "approve", ID: f.Tasks[0].Request}, 200)
	head := f.git("rev-parse", "HEAD")
	runID := criticalAccept(t, &f.client, Command{
		Action: "start", Task: taskID, Part: "R1", Root: repo.Path, Branch: "feat/one", SHA: head, Holder: "agy-discover",
	}).Run

	postCheck := func(paths []string) *httptest.ResponseRecorder {
		t.Helper()
		raw, err := json.Marshal(transaction.WriteRequest{
			Rev: f.Rev, Run: runID, Plan: 1, Task: taskID, Part: "R1",
			Repo: repo.Key, Root: repo.Path, Branch: "feat/one", SHA: head, Holder: "agy-discover",
			Paths: paths,
		})
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, origin+"/api/check-write", bytes.NewReader(raw))
		req.Header.Set("X-VRN-Desk", "1")
		req.Header.Set("X-VRN-Actor", "agent")
		req.Header.Set("Origin", origin)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		f.handler.ServeHTTP(rec, req)
		return rec
	}

	// 1. In-scope path returns HTTP 200 with structured path_hints for C4 component "agent".
	recOK := postCheck([]string{"internal/agentcli/cmd_write.go"})
	if recOK.Code != http.StatusOK {
		t.Fatalf("allowed check-write HTTP %d: %s", recOK.Code, recOK.Body.String())
	}
	var okBody transaction.CheckWriteResponse
	if err := json.Unmarshal(recOK.Body.Bytes(), &okBody); err != nil {
		t.Fatalf("decode checkWriteResponse: %v", err)
	}
	if !okBody.Allowed || len(okBody.PathHints) != 1 || okBody.PathHints[0].Component != "agent" {
		t.Fatalf("expected agent path_hints on allow, got %+v", okBody)
	}
	if !slices.Equal(okBody.PathHints[0].Code, []string{"cmd/vrn-agent", "internal/agentcli"}) {
		t.Fatalf("unexpected agent code hints: %+v", okBody.PathHints[0].Code)
	}

	// 2. Out-of-scope path returns HTTP 400 problem+json with both structured path_hints and discover guidance.
	recDeny := postCheck([]string{"internal/desk/writecheck.go"})
	if recDeny.Code != http.StatusBadRequest {
		t.Fatalf("denied check-write HTTP %d: %s", recDeny.Code, recDeny.Body.String())
	}
	var denyBody struct {
		Status    int                 `json:"status"`
		Detail    string              `json:"detail"`
		PathHints []openspec.PathHint `json:"path_hints"`
	}
	if err := json.Unmarshal(recDeny.Body.Bytes(), &denyBody); err != nil {
		t.Fatalf("decode problem response: %v\n%s", err, recDeny.Body.String())
	}
	if !strings.Contains(denyBody.Detail, "vrn agent discover") || !strings.Contains(denyBody.Detail, "path_hints: desk [cmd/vrn-desk, internal/desk]") {
		t.Fatalf("expected discover + desk path_hints in denial detail, got %q", denyBody.Detail)
	}
	if len(denyBody.PathHints) != 1 || denyBody.PathHints[0].Component != "desk" {
		t.Fatalf("expected structured desk path_hints on deny, got %+v", denyBody.PathHints)
	}
	if !slices.Equal(denyBody.PathHints[0].Tests, []string{"internal/desk/writecheck_test.go"}) {
		t.Fatalf("expected desk trace test in path_hints, got %+v", denyBody.PathHints[0].Tests)
	}
}

func TestDiscoverReceiveDoesNotAutoLinkSourceTask(t *testing.T) {
	f := newProjectFixture(t)
	repo := f.app.repos[f.app.project]
	taskID := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Original task"}, 200)
	f.post(t, Command{Action: "plan", Task: taskID, Rows: []Criteria{
		{Text: "Part R1", Paths: []string{"internal/agentcli/cmd_write.go"}},
	}}, 200)
	f.post(t, Command{Action: "approve", ID: f.Tasks[0].Request}, 200)

	postAgentReceive := func(title, body string) int64 {
		t.Helper()
		raw, err := json.Marshal(Command{
			Action: "receive",
			Rev:    f.Rev,
			Sender: "Агент",
			Title:  title,
			Body:   body,
		})
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, origin+"/api/action", bytes.NewReader(raw))
		req.Header.Set("X-VRN-Desk", "1")
		req.Header.Set("X-VRN-Actor", "agent")
		req.Header.Set("Origin", origin)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		f.handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("agent receive HTTP %d: %s", rec.Code, rec.Body.String())
		}
		var out transaction.Result
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode actionResult: %v", err)
		}
		f.read(t)
		return out.Letter
	}

	taskKey := fmt.Sprintf("VRN-%d", f.Tasks[0].Number)

	// 1. Discover proposal with discovered-from: <taskKey>:R1 stays pending and unlinked, preserving write-scope.
	discoverID := postAgentReceive(
		"Находка вне scope",
		"Найден баг в другом пакете.\n\n---\ndiscovered-from: "+taskKey+":R1 (run 1, plan 1, branch feat/one, holder agy-discover)",
	)
	var foundDiscover bool
	for _, l := range f.Letters {
		if l.ID == discoverID {
			foundDiscover = true
			if l.Status != "pending" || l.Task != "" {
				t.Fatalf("discover proposal must stay pending & unlinked, got status=%q task=%q", l.Status, l.Task)
			}
		}
	}
	if !foundDiscover {
		t.Fatalf("discover letter %d not found in snapshot", discoverID)
	}
	stateReq := httptest.NewRequest(http.MethodGet, origin+"/api/state", nil)
	stateReq.Header.Set("X-VRN-Desk", "1")
	stateReq.Header.Set("X-VRN-Actor", "agent")
	stateReq.Header.Set("Origin", origin)
	stateRec := httptest.NewRecorder()
	f.handler.ServeHTTP(stateRec, stateReq)
	if stateRec.Code != http.StatusOK || !strings.Contains(stateRec.Body.String(), "discovered-from: "+taskKey+":R1") {
		t.Fatalf("discover provenance missing from /api/state (HTTP %d): %s", stateRec.Code, stateRec.Body.String())
	}
	if !slices.Equal(f.Tasks[0].Parts[0].Paths, []string{"internal/agentcli/cmd_write.go"}) {
		t.Fatalf("source task write-scope changed unexpectedly: %+v", f.Tasks[0].Parts[0].Paths)
	}

	// 2. Normal agent receive referencing <taskKey> without discovered-from still auto-links.
	linkedID := postAgentReceive("Заметка по "+taskKey, "Обычное сообщение по "+taskKey+" без provenance.")
	var foundLinked bool
	for _, l := range f.Letters {
		if l.ID == linkedID {
			foundLinked = true
			if l.Status != "linked" || l.Task != taskID {
				t.Fatalf("normal %s letter should auto-link to %q, got status=%q task=%q", taskKey, taskID, l.Status, l.Task)
			}
		}
	}
	if !foundLinked {
		t.Fatalf("linked letter %d not found in snapshot", linkedID)
	}
}
