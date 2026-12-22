package desk

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"

	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/orchestration/mail"
	"vernier/internal/desk/reviewpolicy"
	"vernier/internal/gitcheck"
)

func getDeskJSON(t *testing.T, h http.Handler, path string, agent bool) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, origin+path, nil)
	req.Host = testHost
	req.Header.Set("X-VRN-Desk", "1")
	if agent {
		req.Header.Set("X-VRN-Actor", "agent")
	} else {
		attachOperatorSession(req, h, testHost)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func seedBulkyTaskArtifacts(t *testing.T, f *projectFixture, taskID, commitSHA string, planReqID, resultReqID, runID int64) {
	t.Helper()
	ctx := t.Context()
	largeSpec := strings.Repeat("# Spec Detail\n", 900)
	largeReport := strings.Repeat("PASS scenario output line\n", 600)
	largeExcerpt := strings.Repeat("check stdout line\n", 500)
	openspecBundle, err := json.Marshal(map[string]any{
		"change": "vrn-728",
		"files": []map[string]any{
			{"path": "openspec/changes/vrn-728/specs/state/spec.md", "body": strings.Repeat("Requirement text\n", 800)},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.app.db.Exec(ctx, `INSERT INTO desk_spec(request_id, body) VALUES ($1, $2) ON CONFLICT DO NOTHING`, planReqID, largeSpec); err != nil {
		t.Fatalf("insert desk_spec: %v", err)
	}
	if _, err := f.app.db.Exec(ctx, `INSERT INTO desk_openspec(request_id, bundle) VALUES ($1, $2::jsonb) ON CONFLICT DO NOTHING`, planReqID, string(openspecBundle)); err != nil {
		t.Fatalf("insert desk_openspec: %v", err)
	}
	if _, err := f.app.db.Exec(ctx, `INSERT INTO review_scenario_evidence(request_id, position, capability, requirement, scenario, required, status, code_sha, run_report)
		VALUES ($1, 0, 'state', 'slim', 'summary mode', true, 'passed', $2, $3)`, resultReqID, commitSHA, largeReport); err != nil {
		t.Fatalf("insert review_scenario_evidence: %v", err)
	}
	if _, err := f.app.db.Exec(ctx, `INSERT INTO run_check_outcome(task_id, plan_rev, part, run_id, check_key, source, code_sha, passed, exit_code, duration_ms, evidence_ref, output_excerpt)
		VALUES ($1, 1, 'R1', $2, 'go-test', 'local', $3, true, 0, 120, 'ev:1', $4)`, taskID, runID, commitSHA, largeExcerpt); err != nil {
		t.Fatalf("insert run_check_outcome: %v", err)
	}
	if _, err := f.app.db.Exec(ctx, `INSERT INTO review_diff_comment(request_id, file_path, line_number, line_key, commit_sha, body, author)
		VALUES ($1, 'internal/desk/api.go', 10, 'L10', $2, 'Check payload size', 'operator')`, resultReqID, commitSHA); err != nil {
		t.Fatalf("insert review_diff_comment: %v", err)
	}
	var verID int64
	if err := f.app.db.QueryRow(ctx, `INSERT INTO source_version(source_id, object_key, revision, digest) VALUES ('local-note', 'note/1', '1', 'digest-1') RETURNING id`).Scan(&verID); err != nil {
		t.Fatalf("insert source_version: %v", err)
	}
	if _, err := f.app.db.Exec(ctx, `INSERT INTO note(id, title, body) VALUES ($1, 'Source note', $2)`, verID, strings.Repeat("source body text\n", 400)); err != nil {
		t.Fatalf("insert note: %v", err)
	}
}

func setupActiveTaskWithArtifacts(t *testing.T, f *projectFixture) (taskID string, taskNum int, planReqID, resultReqID int64) {
	t.Helper()
	repo := f.app.repos[f.app.project]
	taskID = f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Active slim task"}, 200)
	planRes := acceptedAction(t, postFeature(f.handler, Command{
		Rev:    f.Rev,
		Action: "plan",
		Task:   taskID,
		Rows:   []Criteria{{Text: "Implement slim state", Paths: []string{"internal/desk/api.go", "slim.txt"}}},
	}))
	planReqID = planRes.Request
	f.read(t)
	f.post(t, Command{Action: "approve", ID: planReqID}, 200)
	startCmd := Command{Rev: f.Rev, Action: "start", Task: taskID, Part: "R1", Root: repo.Path, Branch: "feat/one", SHA: f.git("rev-parse", "HEAD")}
	runID := acceptedAction(t, postFeature(f.handler, startCmd)).Run
	f.read(t)
	if err := os.WriteFile(filepath.Join(repo.Path, "slim.txt"), []byte("hello\n"), 0600); err != nil {
		t.Fatal(err)
	}
	f.git("add", "slim.txt")
	f.git("commit", "-m", "test: slim")
	commitSHA := f.git("rev-parse", "HEAD")
	subRes := acceptedAction(t, postFeature(f.handler, Command{
		Rev: f.Rev, Action: "submit", Task: taskID, Part: "R1",
		Root: repo.Path, Branch: "feat/one", Run: runID, SHA: commitSHA, Body: "Result body",
	}))
	resultReqID = subRes.Request
	f.read(t)
	seedBulkyTaskArtifacts(t, f, taskID, commitSHA, planReqID, resultReqID, runID)
	for _, tk := range f.Tasks {
		if tk.ID == taskID {
			taskNum = int(tk.Number)
		}
	}
	return taskID, taskNum, planReqID, resultReqID
}

func assertFullStateBaseline(t *testing.T, fullRec *httptest.ResponseRecorder, activeID, closedOlder string) {
	t.Helper()
	if fullRec.Code != http.StatusOK {
		t.Fatalf("GET /api/state = %d: %s", fullRec.Code, fullRec.Body.String())
	}
	var fullSnap StateSnapshot
	if err := json.Unmarshal(fullRec.Body.Bytes(), &fullSnap); err != nil {
		t.Fatalf("decode full snapshot: %v", err)
	}
	if !fullSnap.BinaryStale || fullSnap.BinaryStaleReason == "" {
		t.Fatalf("expected binary_stale metadata on full snapshot, got stale=%v reason=%q", fullSnap.BinaryStale, fullSnap.BinaryStaleReason)
	}
	if _, hasActiveRisk := fullSnap.Risks["task:"+activeID]; !hasActiveRisk {
		t.Fatalf("expected risk for active task %s", activeID)
	}
	if _, hasClosedRisk := fullSnap.Risks["task:"+closedOlder]; hasClosedRisk {
		t.Fatalf("closed task %s must be skipped by ComputeRisksWithPolicy", closedOlder)
	}
	var fullData struct {
		Tasks   []json.RawMessage `json:"tasks"`
		Sources []json.RawMessage `json:"sources"`
	}
	if err := json.Unmarshal(fullSnap.Data, &fullData); err != nil {
		t.Fatalf("decode full data: %v", err)
	}
	if len(fullData.Tasks) != 3 || len(fullData.Sources) == 0 {
		t.Fatalf("full state tasks=%d sources=%d, want 3 tasks and >0 sources", len(fullData.Tasks), len(fullData.Sources))
	}
	fullBodyStr := fullRec.Body.String()
	for _, needle := range []string{`"openspec"`, `"report"`, `"output_excerpt"`} {
		if !strings.Contains(fullBodyStr, needle) {
			t.Fatalf("full state missing expected bulky key %s", needle)
		}
	}
}

func TestStateSlimSummaryAndBackwardCompat(t *testing.T) {
	f := newProjectFixture(t)
	activeID, _, _, _ := setupActiveTaskWithArtifacts(t, f)
	repo := f.app.repos[f.app.project]
	if err := os.MkdirAll(filepath.Join(repo.Path, "cmd", "vrn-desk"), 0755); err != nil {
		t.Fatal(err)
	}
	prevBuild := GetBuildInfo()
	t.Cleanup(func() { SetBuildInfo(prevBuild) })
	SetBuildInfo(BuildInfo{Commit: "0000000000000000000000000000000000000000"})
	closedOlder := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Closed older"}, 200)
	f.post(t, Command{Action: "plan", Task: closedOlder, Rows: []Criteria{{Text: "Old", Paths: []string{"internal/desk/api.go"}}}}, 200)
	f.post(t, Command{Action: "close_task", Task: closedOlder, Status: "cancelled", Reason: "done old"}, 200)

	closedNewer := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Closed newer"}, 200)
	f.post(t, Command{Action: "plan", Task: closedNewer, Rows: []Criteria{{Text: "New", Paths: []string{"internal/desk/api.go"}}}}, 200)
	f.post(t, Command{Action: "close_task", Task: closedNewer, Status: "cancelled", Reason: "done newer"}, 200)

	// 1. Default GET /api/state stays 100% backward compatible.
	fullRec := getDeskJSON(t, f.handler, "/api/state", false)
	assertFullStateBaseline(t, fullRec, activeID, closedOlder)

	// 2. Slim mode: mode=summary&closed_limit=0&include_sources=false drops closed tasks, sources, and bulky fields.
	slimRec := getDeskJSON(t, f.handler, "/api/state?mode=summary&closed_limit=0&include_sources=false", false)
	if slimRec.Code != http.StatusOK {
		t.Fatalf("GET /api/state slim = %d: %s", slimRec.Code, slimRec.Body.String())
	}
	var slimSnap StateSnapshot
	if err := json.Unmarshal(slimRec.Body.Bytes(), &slimSnap); err != nil {
		t.Fatalf("decode slim snapshot: %v", err)
	}
	if !slimSnap.BinaryStale || slimSnap.BinaryStaleReason == "" {
		t.Fatalf("expected binary_stale intact on slim snapshot, got stale=%v reason=%q", slimSnap.BinaryStale, slimSnap.BinaryStaleReason)
	}
	var slimData struct {
		Tasks []struct {
			ID         string `json:"id"`
			Title      string `json:"title"`
			State      string `json:"state"`
			UpdatedRev int64  `json:"updated_rev"`
			History    []struct {
				Key      string `json:"key"`
				OpenSpec *struct {
					Change string `json:"change"`
					Files  []struct {
						Path string `json:"path"`
						Body string `json:"body"`
					} `json:"files"`
				} `json:"openspec"`
			} `json:"history"`
		} `json:"tasks"`
		Sources []json.RawMessage `json:"sources"`
	}
	if err := json.Unmarshal(slimSnap.Data, &slimData); err != nil {
		t.Fatalf("decode slim data: %v", err)
	}
	if len(slimData.Tasks) != 1 || slimData.Tasks[0].ID != activeID || slimData.Tasks[0].Title != "Active slim task" || slimData.Tasks[0].UpdatedRev == 0 {
		t.Fatalf("unexpected slim tasks: %+v", slimData.Tasks)
	}
	foundSlimOpenSpec := false
	for _, h := range slimData.Tasks[0].History {
		if h.Key != "" || h.OpenSpec == nil {
			continue
		}
		if h.OpenSpec.Change != "vrn-728" || len(h.OpenSpec.Files) != 1 || h.OpenSpec.Files[0].Path != "openspec/changes/vrn-728/specs/state/spec.md" || h.OpenSpec.Files[0].Body != "" {
			t.Fatalf("unexpected slim openspec manifest: %+v", h.OpenSpec)
		}
		foundSlimOpenSpec = true
	}
	if !foundSlimOpenSpec {
		t.Fatalf("slim summary response missing lightweight openspec manifest on active task")
	}
	if len(slimData.Sources) != 0 {
		t.Fatalf("slim include_sources=false kept %d sources", len(slimData.Sources))
	}
	slimBodyStr := slimRec.Body.String()
	for _, forbidden := range []string{`"report"`, `"output_excerpt"`, `"spec"`, "Requirement text"} {
		if strings.Contains(slimBodyStr, forbidden) {
			t.Fatalf("slim summary response still contains stripped content %s", forbidden)
		}
	}
	t.Logf("state payload bytes: full=%d slim=%d (%.1f%% reduction)",
		len(fullRec.Body.Bytes()), len(slimRec.Body.Bytes()),
		100.0*(1.0-float64(len(slimRec.Body.Bytes()))/float64(len(fullRec.Body.Bytes()))))
	if len(slimRec.Body.Bytes()) >= len(fullRec.Body.Bytes())/2 {
		t.Fatalf("expected >50%% size reduction: full=%d slim=%d", len(fullRec.Body.Bytes()), len(slimRec.Body.Bytes()))
	}

	// 3. mode=summary defaults include_sources=false, and closed_limit=1 keeps active + latest closed.
	sumDefaultRec := getDeskJSON(t, f.handler, "/api/state?mode=summary", false)
	var sumDefaultSnap StateSnapshot
	if sumDefaultRec.Code != 200 || json.Unmarshal(sumDefaultRec.Body.Bytes(), &sumDefaultSnap) != nil {
		t.Fatalf("summary default failed: %d", sumDefaultRec.Code)
	}
	var sumDefaultData struct {
		Sources []json.RawMessage `json:"sources"`
	}
	_ = json.Unmarshal(sumDefaultSnap.Data, &sumDefaultData)
	if len(sumDefaultData.Sources) != 0 {
		t.Fatalf("mode=summary should default include_sources=false, got %d sources", len(sumDefaultData.Sources))
	}
	limitRec := getDeskJSON(t, f.handler, "/api/state?closed_limit=1", false)
	var limitSnap StateSnapshot
	if limitRec.Code != http.StatusOK || json.Unmarshal(limitRec.Body.Bytes(), &limitSnap) != nil {
		t.Fatalf("GET /api/state?closed_limit=1 = %d", limitRec.Code)
	}
	var limitData struct {
		Tasks []struct {
			ID string `json:"id"`
		} `json:"tasks"`
	}
	_ = json.Unmarshal(limitSnap.Data, &limitData)
	if len(limitData.Tasks) != 2 || limitData.Tasks[0].ID != activeID || limitData.Tasks[1].ID != closedNewer {
		t.Fatalf("closed_limit=1 returned %+v, want [%s, %s]", limitData.Tasks, activeID, closedNewer)
	}
}

func assertLetterDetailSecurity(t *testing.T, f *projectFixture) {
	t.Helper()
	pubRes := acceptedAction(t, postFeature(f.handler, Command{
		Rev: f.Rev, Action: "receive", Sender: "Оператор", Title: "Public letter", Body: "Visible public body",
	}))
	f.read(t)
	privRes := acceptedAction(t, postFeature(f.handler, Command{
		Rev: f.Rev, Action: "receive", Sender: "Оператор", Title: "Secret note", Body: "Top secret operator note", Private: true,
	}))
	f.read(t)
	ctx := t.Context()
	var untrustedID int64
	if err := f.app.db.QueryRow(ctx, `INSERT INTO message(account, external_id, thread_key) VALUES ('maildir', 'ext-1', 'thr-ext-1') RETURNING id`).Scan(&untrustedID); err != nil {
		t.Fatalf("insert untrusted message: %v", err)
	}
	if _, err := f.app.db.Exec(ctx, `INSERT INTO letter(id, sender, title, body, private, status) VALUES ($1, 'ext@example.com', 'External', 'Untrusted external body', false, 'pending')`, untrustedID); err != nil {
		t.Fatalf("insert untrusted letter: %v", err)
	}
	if _, err := f.app.db.Exec(ctx, `INSERT INTO message_provenance(message_id, channel, sender_kind, integrity, confidentiality) VALUES ($1, 'eml', 'external_ai', 'untrusted', 'public')`, untrustedID); err != nil {
		t.Fatalf("insert untrusted provenance: %v", err)
	}
	for _, id := range []int64{pubRes.Letter, privRes.Letter, untrustedID} {
		if rec := getDeskJSON(t, f.handler, fmt.Sprintf("/api/letters/%d", id), false); rec.Code != http.StatusOK {
			t.Fatalf("operator GET /api/letters/%d = %d: %s", id, rec.Code, rec.Body.String())
		}
	}
	if rec := getDeskJSON(t, f.handler, fmt.Sprintf("/api/letters/%d", pubRes.Letter), true); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Visible public body") {
		t.Fatalf("agent public letter = %d body=%s", rec.Code, rec.Body.String())
	}
	if rec := getDeskJSON(t, f.handler, fmt.Sprintf("/api/letters/%d", privRes.Letter), true); rec.Code != http.StatusNotFound {
		t.Fatalf("agent private letter must return 404, got %d body=%s", rec.Code, rec.Body.String())
	}
	untrustedRec := getDeskJSON(t, f.handler, fmt.Sprintf("/api/letters/%d", untrustedID), true)
	var untrustedResp struct {
		Rev    int64 `json:"rev"`
		Letter struct {
			Body         string `json:"body"`
			BodyRedacted bool   `json:"body_redacted"`
		} `json:"letter"`
	}
	if untrustedRec.Code != http.StatusOK || json.Unmarshal(untrustedRec.Body.Bytes(), &untrustedResp) != nil {
		t.Fatalf("agent untrusted letter = %d: %s", untrustedRec.Code, untrustedRec.Body.String())
	}
	if untrustedResp.Rev <= 0 || untrustedResp.Letter.Body != "" || !untrustedResp.Letter.BodyRedacted {
		t.Fatalf("agent untrusted letter not redacted: %+v", untrustedResp)
	}
	if rec := getDeskJSON(t, f.handler, "/api/letters/999999", false); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown letter expected 404, got %d", rec.Code)
	}
}

func TestStateDetailEndpointsAndAgentSecurityParity(t *testing.T) {
	f := newProjectFixture(t)
	taskID, taskNum, planReqID, resultReqID := setupActiveTaskWithArtifacts(t, f)
	taskKey := fmt.Sprintf("VRN-%d", taskNum)

	// Test GET /api/tasks/{id} by VRN-N, numeric ID, and UUID for both operator and agent.
	for _, ref := range []string{taskKey, strconv.Itoa(taskNum), taskID} {
		for _, isAgent := range []bool{false, true} {
			rec := getDeskJSON(t, f.handler, "/api/tasks/"+ref, isAgent)
			if rec.Code != http.StatusOK {
				t.Fatalf("GET /api/tasks/%s (agent=%v) = %d: %s", ref, isAgent, rec.Code, rec.Body.String())
			}
			var detail struct {
				Rev   int64                               `json:"rev"`
				Task  json.RawMessage                     `json:"task"`
				Risk  *reviewpolicy.RiskProfile           `json:"risk"`
				Risks map[string]reviewpolicy.RiskProfile `json:"risks"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &detail); err != nil {
				t.Fatalf("decode task detail: %v", err)
			}
			if detail.Rev <= 0 || detail.Risk == nil || len(detail.Risks) == 0 {
				t.Fatalf("task detail missing rev/risk: rev=%d risk=%+v risks=%+v", detail.Rev, detail.Risk, detail.Risks)
			}
			taskBody := string(detail.Task)
			for _, want := range []string{`"openspec"`, `"report"`, `"diff_comments"`, `"output_excerpt"`} {
				if !strings.Contains(taskBody, want) {
					t.Fatalf("task detail missing full field %s", want)
				}
			}
		}
	}
	if rec := getDeskJSON(t, f.handler, "/api/tasks/VRN-999999", false); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown task expected 404, got %d", rec.Code)
	}

	assertLetterDetailSecurity(t, f)

	// Test GET /api/reviews/{id} for plan and result reviews.
	for _, rid := range []int64{planReqID, resultReqID} {
		for _, isAgent := range []bool{false, true} {
			rec := getDeskJSON(t, f.handler, fmt.Sprintf("/api/reviews/%d", rid), isAgent)
			if rec.Code != http.StatusOK {
				t.Fatalf("GET /api/reviews/%d (agent=%v) = %d: %s", rid, isAgent, rec.Code, rec.Body.String())
			}
			var revResp struct {
				Rev    int64           `json:"rev"`
				TaskID string          `json:"task_id"`
				Task   string          `json:"task"`
				Review json.RawMessage `json:"review"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &revResp); err != nil {
				t.Fatalf("decode review detail: %v", err)
			}
			if revResp.Rev <= 0 || revResp.TaskID != taskID || revResp.Task != taskKey {
				t.Fatalf("unexpected review metadata: %+v", revResp)
			}
			if rid == planReqID && !strings.Contains(string(revResp.Review), `"openspec"`) {
				t.Fatalf("plan review detail missing openspec: %s", string(revResp.Review))
			}
			if rid == resultReqID && (!strings.Contains(string(revResp.Review), `"report"`) || !strings.Contains(string(revResp.Review), `"diff_comments"`)) {
				t.Fatalf("result review detail missing evidence report or diff_comments: %s", string(revResp.Review))
			}
		}
	}
	if rec := getDeskJSON(t, f.handler, "/api/reviews/999999", false); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown review expected 404, got %d", rec.Code)
	}
}

func TestComputeRisksSkipsClosedTasks(t *testing.T) {
	raw := json.RawMessage(`{
		"tasks": [
			{"id": "active-1", "state": "plan_review", "plan": 1, "request": 11, "parts": [{"key": "R1", "paths": ["internal/desk/api.go"]}]},
			{"id": "closed-1", "state": "evidence_complete", "plan": 1, "request": 12, "parts": [{"key": "R1", "paths": ["internal/security/guard.go"]}]},
			{"id": "closed-2", "state": "cancelled", "closed_status": "cancelled", "plan": 1, "request": 13, "parts": [{"key": "R1", "paths": ["internal/desk/api.go"]}]},
			{"id": "closed-3", "state": "superseded", "closed_status": "superseded", "plan": 1, "request": 14, "parts": [{"key": "R1", "paths": ["internal/desk/api.go"]}]}
		]
	}`)
	got := reviewpolicy.ComputeRisks(raw)
	if _, ok := got["task:active-1"]; !ok {
		t.Fatalf("expected active task risk, got %+v", got)
	}
	for _, id := range []string{"task:closed-1", "task:closed-2", "task:closed-3", "review:12", "review:13", "review:14"} {
		if _, ok := got[id]; ok {
			t.Fatalf("closed entry %s should be skipped in ComputeRisks, got %+v", id, got)
		}
	}
	single := reviewpolicy.ComputeSingleTaskRisksWithPolicy(
		json.RawMessage(`{"id":"closed-1","state":"evidence_complete","plan":1,"request":12,"parts":[{"key":"R1","paths":["internal/security/guard.go"]}]}`),
		reviewpolicy.DefaultRiskPolicy(),
	)
	if prof, ok := single["task:closed-1"]; !ok || prof.Tier != reviewpolicy.RiskHigh {
		t.Fatalf("single task risk helper must still compute risk for closed task, got %+v", single)
	}
}

type legacyFullOnlySource struct {
	base mailAdapter
}

func (s legacyFullOnlySource) ReadRawState(ctx context.Context) (json.RawMessage, error) {
	return s.base.ReadRawState(ctx)
}
func (s legacyFullOnlySource) Metadata(ctx context.Context) StateSnapshot {
	return s.base.Metadata(ctx)
}
func (s legacyFullOnlySource) Integrations(ctx context.Context, raw json.RawMessage) []gitcheck.Integration {
	return s.base.Integrations(ctx, raw)
}
func (s legacyFullOnlySource) RiskPolicy() reviewpolicy.RiskPolicy {
	return s.base.RiskPolicy()
}

func canonicalizeJSONBytes(t *testing.T, raw json.RawMessage) string {
	t.Helper()
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatalf("unmarshal json for canonical comparison: %v", err)
	}
	out, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal canonical json: %v", err)
	}
	return string(out)
}

func TestStateSummarySQLEquivalence(t *testing.T) {
	f := newProjectFixture(t)
	setupActiveTaskWithArtifacts(t, f)
	repo := f.app.repos[f.app.project]

	// Seed two closed tasks with bulky artifacts and approved plans so history/risk/unblocks are all exercised.
	for _, title := range []string{"Closed older eq", "Closed newer eq"} {
		tid := f.post(t, Command{Action: "create", Repo: repo.Key, Title: title}, 200)
		planRes := acceptedAction(t, postFeature(f.handler, Command{
			Rev: f.Rev, Action: "plan", Task: tid,
			Rows: []Criteria{{Text: title, Paths: []string{"internal/desk/api.go"}}},
		}))
		f.read(t)
		f.post(t, Command{Action: "approve", ID: planRes.Request}, 200)
		if _, err := f.app.db.Exec(t.Context(), `INSERT INTO desk_spec(request_id, body) VALUES ($1, $2)`, planRes.Request, "bulky closed spec"); err != nil {
			t.Fatalf("insert closed desk_spec: %v", err)
		}
		f.post(t, Command{Action: "close_task", Task: tid, Status: "cancelled", Reason: title}, 200)
	}
	f.post(t, Command{Action: "receive", Sender: "Оператор", Title: "Public eq", Body: "Visible"}, 200)
	f.post(t, Command{Action: "receive", Sender: "Оператор", Title: "Private eq", Body: "Hidden", Private: true}, 200)

	adapter := mailAdapter{app: f.app, host: testHost}
	summaryState := mail.State{Source: adapter, Enricher: adapter, Cache: mail.NewStateCache()}
	legacyState := mail.State{Source: legacyFullOnlySource{base: adapter}, Enricher: adapter}

	for _, isOperator := range []bool{true, false} {
		role := deskkit.RoleAgent
		if isOperator {
			role = deskkit.RoleOperator
		}
		ctx := deskkit.WithPrincipal(t.Context(), deskkit.Principal{Role: role})
		for _, closedLimit := range []int{-1, 0, 1} {
			for _, includeSources := range []bool{false, true} {
				opts := mail.StateOptions{
					Mode:           mail.StateModeSummary,
					ClosedLimit:    closedLimit,
					IncludeSources: includeSources,
				}
				got, err := summaryState.SnapshotWithOptions(ctx, opts)
				if err != nil {
					t.Fatalf("summary snapshot (op=%v closed=%d src=%v): %v", isOperator, closedLimit, includeSources, err)
				}
				want, err := legacyState.SnapshotWithOptions(ctx, opts)
				if err != nil {
					t.Fatalf("legacy snapshot (op=%v closed=%d src=%v): %v", isOperator, closedLimit, includeSources, err)
				}
				gotCanon := canonicalizeJSONBytes(t, got.Data)
				wantCanon := canonicalizeJSONBytes(t, want.Data)
				if gotCanon != wantCanon {
					t.Fatalf("summary SQL mismatch (op=%v closed=%d src=%v):\ngot:  %s\nwant: %s", isOperator, closedLimit, includeSources, gotCanon, wantCanon)
				}
				if !reflect.DeepEqual(got.Risks, want.Risks) {
					t.Fatalf("risks mismatch (op=%v closed=%d src=%v): got=%+v want=%+v", isOperator, closedLimit, includeSources, got.Risks, want.Risks)
				}
				if !reflect.DeepEqual(got.Unblocks, want.Unblocks) {
					t.Fatalf("unblocks mismatch (op=%v closed=%d src=%v): got=%+v want=%+v", isOperator, closedLimit, includeSources, got.Unblocks, want.Unblocks)
				}
				if !reflect.DeepEqual(got.Merges, want.Merges) {
					t.Fatalf("merges mismatch (op=%v closed=%d src=%v): got=%+v want=%+v", isOperator, closedLimit, includeSources, got.Merges, want.Merges)
				}
			}
		}
	}

	// Verify concurrent HTTP summary requests coalesce cleanly and see updated rev after mutation.
	const concurrent = 4
	bodies := make([]string, concurrent)
	var wg sync.WaitGroup
	wg.Add(concurrent)
	for i := range concurrent {
		go func(idx int) {
			defer wg.Done()
			rec := getDeskJSON(t, f.handler, "/api/state?mode=summary&closed_limit=0&include_sources=false", false)
			if rec.Code != http.StatusOK {
				t.Errorf("concurrent summary[%d] = %d: %s", idx, rec.Code, rec.Body.String())
				return
			}
			bodies[idx] = canonicalizeJSONBytes(t, rec.Body.Bytes())
		}(i)
	}
	wg.Wait()
	for i := 1; i < concurrent; i++ {
		if bodies[i] != bodies[0] {
			t.Fatalf("concurrent HTTP summary responses diverged")
		}
	}
	f.post(t, Command{Action: "create", Repo: repo.Key, Title: "After rev bump"}, 200)
	afterRec := getDeskJSON(t, f.handler, "/api/state?mode=summary&closed_limit=0&include_sources=false", false)
	if afterRec.Code != http.StatusOK || !strings.Contains(afterRec.Body.String(), "After rev bump") {
		t.Fatalf("summary cache did not invalidate on rev bump: code=%d body=%s", afterRec.Code, afterRec.Body.String())
	}
}
