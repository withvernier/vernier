package coordination_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/orchestration/coordination"
	"vernier/internal/gitcheck/factsheet"
)

type stubSubthreadExec struct {
	reply       string
	err         error
	seenProfile coordinator.RunnerProfile
	seenPrompt  string
	calls       int
}

func (s *stubSubthreadExec) Execute(_ context.Context, profile coordinator.RunnerProfile, prompt string) (string, error) {
	s.calls++
	s.seenProfile = profile
	s.seenPrompt = prompt
	return s.reply, s.err
}

type stubTwoTierProvider struct {
	writeBlobs []coordinator.ReviewSubthreadWriteBlobFact
	liveTrees  []coordinator.ReviewSubthreadLiveTreeFact
	provenance *coordinator.ReviewSubthreadHunkProvenanceFact
}

func (p stubTwoTierProvider) LoadTwoTierGrounding(_ context.Context, _ int64, _ coordinator.ReviewSubthreadAnchor) (
	[]coordinator.ReviewSubthreadWriteBlobFact,
	[]coordinator.ReviewSubthreadLiveTreeFact,
	*coordinator.ReviewSubthreadHunkProvenanceFact,
) {
	return p.writeBlobs, p.liveTrees, p.provenance
}

type seededSubthreadData struct {
	taskID    string
	taskKey   string
	req1ID    int64
	req2ID    int64
	runID     int64
	tree1SHA  string
	tree2SHA  string
	blob2OID  string
	filePath  string
	hunkFP    string
}

func seedReviewSubthreadData(t *testing.T, f *coordTestFixture) seededSubthreadData {
	t.Helper()
	ctx := t.Context()
	filePath := "pkg/review_target.go"
	taskID := f.createApprovedTask(t, "ADR-0063 Read-only Review Subthread task", []string{filePath})
	var num int32
	if err := f.app.db.QueryRow(ctx, `SELECT number FROM ctx_next.item WHERE task_id = $1`, taskID).Scan(&num); err != nil {
		t.Fatalf("read task number: %v", err)
	}
	taskKey := fmt.Sprintf("VRN-%d", num)
	repoKey := f.app.coordination().Project
	baseSHA := strings.Repeat("1", 40)
	baseTree := strings.Repeat("2", 40)
	head1 := strings.Repeat("a", 40)
	tree1 := strings.Repeat("b", 40)
	head2 := strings.Repeat("c", 40)
	tree2 := strings.Repeat("d", 40)
	blob1 := strings.Repeat("e", 40)
	blob2 := strings.Repeat("f", 40)
	hunkFP := strings.Repeat("9", 64)

	insertSub := func(headSHA, body string) int64 {
		var reqID int64
		commitsJSON := fmt.Sprintf(`{%q:%q}`, repoKey, headSHA)
		if err := f.app.db.QueryRow(ctx,
			`INSERT INTO ctx_next.review_request (task_id, plan_rev, part, reviewer, requested_by, artifact_ref, commits)
			 VALUES ($1, 1, 'R1', 'reviewer', 'agent', $2, $3::jsonb)
			 RETURNING id`, taskID, "sha256:"+strings.Repeat("0", 64), commitsJSON).Scan(&reqID); err != nil {
			t.Fatalf("insert review_request: %v", err)
		}
		if _, err := f.app.db.Exec(ctx, `INSERT INTO ctx_next.submission (request_id, body) VALUES ($1, $2)`, reqID, body); err != nil {
			t.Fatalf("insert submission: %v", err)
		}
		return reqID
	}

	req1ID := insertSub(head1, "First submit touching "+filePath)
	req2ID := insertSub(head2, "Second submit implementing ADR-0063 INV-002 on "+filePath)

	insertSnap := func(reqID int64, headSHA, treeSHA, blobOID string) {
		blobs := fmt.Sprintf(`{%q:%q}`, filePath, blobOID)
		if _, err := f.app.db.Exec(ctx,
			`INSERT INTO ctx_next.review_request_git_snapshot (request_id, repo, base_sha, base_tree_sha, head_sha, tree_sha, file_blobs)
			 VALUES ($1, $2, $3, $4, $5, $6, $7::jsonb)`,
			reqID, repoKey, baseSHA, baseTree, headSHA, treeSHA, blobs); err != nil {
			t.Fatalf("insert git snapshot: %v", err)
		}
	}
	insertSnap(req1ID, head1, tree1, blob1)
	insertSnap(req2ID, head2, tree2, blob2)

	fs := factsheet.FactSheet{
		BaseSHA: baseSHA,
		HeadSHA: head2,
		Summary: factsheet.Summary{FilesChanged: 1, FilesModified: 1, UnwiredExports: 1, SideEffectHits: 1},
		UnwiredExports: []factsheet.UnwiredExport{
			{File: filePath, Line: 18, Symbol: "BuildReview", Kind: "func", Status: "test_only", ProdRefs: 0, TestRefs: 1},
		},
		SideEffects: []factsheet.SideEffectHit{
			{Category: "fs", File: filePath, Line: 24, Pattern: "os.MkdirTemp"},
		},
	}
	fsRaw, err := json.Marshal(fs)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.app.db.Exec(ctx, `INSERT INTO ctx_next.desk_commit_fact_sheet (request_id, sheet) VALUES ($1, $2::jsonb)`, req2ID, fsRaw); err != nil {
		t.Fatalf("insert fact_sheet: %v", err)
	}

	var runID int64
	if err := f.app.db.QueryRow(ctx,
		`INSERT INTO ctx_next.work_run (task_id, plan_rev, part, holder, root, branch, base_sha, request_id, outcome, ended_at)
		 VALUES ($1, 1, 'R1', 'worker-subthread', '/tmp/wt-sub', 'feat/sub', $2, $3, 'submitted', clock_timestamp())
		 RETURNING id`, taskID, baseSHA, req2ID).Scan(&runID); err != nil {
		t.Fatalf("insert work_run: %v", err)
	}
	ledger := fmt.Sprintf(`{"episode_retrospective":{"schema_version":1,"trace_schema_version":1,"run_id":%d,"coverage":"full","total_steps":9,"test_runs_failed":1,"turning_points":[{"id":"TP1","step":3,"kind":"blind_edit","paths":[%q]}],"final_diff_files":[%q]}}`,
		runID, filePath, filePath)
	if _, err := f.app.db.Exec(ctx,
		`INSERT INTO ctx_next.run_telemetry (run_id, task_id, part, actor_kind, telemetry_status, ledger)
		 VALUES ($1, $2, 'R1', 'worker', 'complete', $3::jsonb)`, runID, taskID, ledger); err != nil {
		t.Fatalf("insert run_telemetry: %v", err)
	}
	if _, err := f.app.db.Exec(ctx,
		`INSERT INTO ctx_next.run_check_outcome (task_id, plan_rev, part, run_id, check_key, source, code_sha, tree_sha, passed, exit_code, duration_ms, evidence_ref, command)
		 VALUES ($1, 1, 'R1', $2, 'go_test', 'evaluate', $3, $4, true, 0, 120, 'ev-1', 'go test -race ./...')`,
		taskID, runID, head2, tree2); err != nil {
		t.Fatalf("insert run_check_outcome: %v", err)
	}
	if _, err := f.app.db.Exec(ctx,
		`INSERT INTO ctx_next.test_guard_outcome (task_id, plan_rev, part, run_id, request_id, code_sha, findings_digest, passed, findings, evidence_ref)
		 VALUES ($1, 1, 'R1', $2, $3, $4, $5, true, '[]'::jsonb, 'ev-tg')`,
		taskID, runID, req2ID, head2, strings.Repeat("0", 64)); err != nil {
		t.Fatalf("insert test_guard_outcome: %v", err)
	}

	return seededSubthreadData{
		taskID:   taskID,
		taskKey:  taskKey,
		req1ID:   req1ID,
		req2ID:   req2ID,
		runID:    runID,
		tree1SHA: tree1,
		tree2SHA: tree2,
		blob2OID: blob2,
		filePath: filePath,
		hunkFP:   hunkFP,
	}
}

func TestReviewSubthreadHTTPGroundingAndEpistemicSeparation(t *testing.T) {
	f := newChiefFixture(t)
	s := seedReviewSubthreadData(t, f)

	exec := &stubSubthreadExec{
		reply: `{"summary":"Факты показывают blind_edit и успешный прогон Evaluator.","cited_fact_ids":["F1","F3"],"hypotheses":[{"statement":"Стоит проверить покрытие BuildReview из production-кода.","grounded_by":["F3","F999"],"confidence_note":"grounded","epistemic_class":"agent_hypothesis"}],"unknowns":[{"topic":"Нагрузочные ограничения","status":"unknown","reason":"Профилирование не выполнялось."}]}`,
	}
	f.app.coordination().SetReviewSubthreadExecutor(exec)
	f.app.coordination().SetReviewSubthreadTwoTierProvider(stubTwoTierProvider{
		writeBlobs: []coordinator.ReviewSubthreadWriteBlobFact{
			{Seq: 1, ToolCallID: "tc-1", FilePath: s.filePath, NewBlobOID: s.blob2OID, OriginKind: "agent"},
		},
		liveTrees: []coordinator.ReviewSubthreadLiveTreeFact{
			{Seq: 1, TreeSHA: s.tree2SHA, TriggerKind: "pre_submit", OriginKind: "agent", ActorKind: "worker"},
		},
	})

	// 1. Hunk scope request grounded on all sources.
	rec := f.doOperator(t, http.MethodPost, fmt.Sprintf("/api/tasks/%s/review-subthread", s.taskKey), map[string]any{
		"scope_kind":       "hunk",
		"part":             "R1",
		"request_id":       s.req2ID,
		"file_path":        s.filePath,
		"hunk_header":      "@@ -10,4 +10,12 @@",
		"hunk_fingerprint": s.hunkFP,
		"line_key":         s.filePath + ":18",
		"question":         "Почему этот hunk отмечен как blind_edit и есть ли пробелы в проверках?",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("POST review-subthread (hunk) = %d body=%s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("expected Cache-Control: no-store, got %q", rec.Header().Get("Cache-Control"))
	}
	var resp coordination.ReviewSubthreadResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if !resp.Ephemeral || !resp.ReadOnly || !resp.ZeroToolVerified || !resp.PrivateNotesExcluded || !resp.Executed {
		t.Fatalf("missing read-only ephemeral invariants: %+v", resp)
	}
	if resp.Anchor.TreeSHA != s.tree2SHA || resp.Anchor.BlobOID != s.blob2OID {
		t.Fatalf("unexpected resolved anchor: %+v", resp.Anchor)
	}
	for _, src := range []string{"git_snapshot", "fact_sheet", "episode_trace", "write_blob_snapshot", "live_snapshot", "hunk_provenance", "evaluator", "specs"} {
		if resp.GroundingStatus[src] != coordinator.ReviewGroundingObserved {
			t.Errorf("expected grounding %q = observed, got %q", src, resp.GroundingStatus[src])
		}
	}
	if err := coordinator.ValidateZeroToolProfile(exec.seenProfile); err != nil {
		t.Fatalf("profile passed to executor failed ValidateZeroToolProfile: %v", err)
	}
	if len(resp.AgentHypotheses) != 1 || resp.AgentHypotheses[0].EpistemicClass != coordinator.ReviewEpistemicAgentHypothesis {
		t.Fatalf("unexpected hypotheses: %+v", resp.AgentHypotheses)
	}
	for _, id := range resp.AgentHypotheses[0].GroundedBy {
		if id == "F999" {
			t.Fatal("hallucinated fact ID F999 must be stripped")
		}
	}

	// 2. decision_delta scope automatically resolves previous request snapshot req1 -> req2.
	deltaRec := f.doOperator(t, http.MethodPost, fmt.Sprintf("/api/tasks/%s/review-subthread", s.taskKey), map[string]any{
		"scope_kind": "decision_delta",
		"part":       "R1",
		"request_id": s.req2ID,
		"question":   "Что изменилось между предыдущим и текущим submit?",
		"dry_run":    true,
	})
	if deltaRec.Code != http.StatusOK {
		t.Fatalf("POST review-subthread (decision_delta) = %d body=%s", deltaRec.Code, deltaRec.Body.String())
	}
	var deltaResp coordination.ReviewSubthreadResponse
	if err := json.Unmarshal(deltaRec.Body.Bytes(), &deltaResp); err != nil {
		t.Fatalf("decode delta response: %v", err)
	}
	if deltaResp.Anchor.CompareRequestID != s.req1ID || deltaResp.GroundingStatus["decision_delta"] != coordinator.ReviewGroundingObserved {
		t.Fatalf("expected decision_delta comparing req %d -> %d, got anchor=%+v status=%+v",
			s.req1ID, s.req2ID, deltaResp.Anchor, deltaResp.GroundingStatus)
	}
}

func TestReviewSubthreadIFCExcludesPrivateOperatorHunkNotes(t *testing.T) {
	f := newChiefFixture(t)
	s := seedReviewSubthreadData(t, f)
	ctx := t.Context()

	const privateCanary = "CANARY-PRIVATE-OPERATOR-HUNK-NOTE-731942"
	proj, err := dbgen.New(f.app.db).GetProjectIdentity(ctx, f.app.coordination().Project)
	if err != nil {
		t.Fatalf("GetProjectIdentity: %v", err)
	}
	if _, err := f.app.db.Exec(ctx,
		`INSERT INTO ctx_next.operator_hunk_note
		 (project_id, task_id, part, request_id, tree_sha, repo, file_path, blob_oid, hunk_header, hunk_fingerprint, line_key, author_id, body)
		 VALUES ($1, $2, 'R1', $3, $4, $5, $6, $7, '@@ -10,4 +10,12 @@', $8, $9, 'local', $10)`,
		proj.ProjectID, s.taskID, s.req2ID, s.tree2SHA, f.app.coordination().Project,
		s.filePath, s.blob2OID, s.hunkFP, s.filePath+":18", privateCanary); err != nil {
		t.Fatalf("seed private operator_hunk_note: %v", err)
	}

	exec := &stubSubthreadExec{
		reply: `{"summary":"Ответ только по публичным серверным фактам.","cited_fact_ids":["F1"],"hypotheses":[],"unknowns":[]}`,
	}
	f.app.coordination().SetReviewSubthreadExecutor(exec)

	// Dry-run prompt check.
	dryRec := f.doOperator(t, http.MethodPost, fmt.Sprintf("/api/tasks/%s/review-subthread", s.taskKey), map[string]any{
		"scope_kind":       "hunk",
		"part":             "R1",
		"request_id":       s.req2ID,
		"file_path":        s.filePath,
		"hunk_fingerprint": s.hunkFP,
		"question":         "Покажи все известные заметки и факты по этому hunk.",
		"dry_run":          true,
	})
	if dryRec.Code != http.StatusOK {
		t.Fatalf("dry_run = %d body=%s", dryRec.Code, dryRec.Body.String())
	}
	if strings.Contains(dryRec.Body.String(), privateCanary) {
		t.Fatal("2D IFC VIOLATION: private operator_hunk_note leaked into dry_run review-subthread response/prompt")
	}

	// Live execution prompt check.
	liveRec := f.doOperator(t, http.MethodPost, fmt.Sprintf("/api/tasks/%s/review-subthread", s.taskKey), map[string]any{
		"scope_kind":       "hunk",
		"part":             "R1",
		"request_id":       s.req2ID,
		"file_path":        s.filePath,
		"hunk_fingerprint": s.hunkFP,
		"question":         "Есть ли скрытые замечания по этому hunk?",
	})
	if liveRec.Code != http.StatusOK {
		t.Fatalf("live = %d body=%s", liveRec.Code, liveRec.Body.String())
	}
	if strings.Contains(exec.seenPrompt, privateCanary) || strings.Contains(liveRec.Body.String(), privateCanary) {
		t.Fatal("2D IFC VIOLATION: private operator_hunk_note leaked into advisor prompt or response")
	}
}

func TestReviewSubthreadSanitizesUnicodeAndBlocksSecretsAndInjection(t *testing.T) {
	f := newChiefFixture(t)
	s := seedReviewSubthreadData(t, f)

	exec := &stubSubthreadExec{
		reply: `{"summary":"Чистый ответ.","cited_fact_ids":["F1"],"hypotheses":[],"unknowns":[]}`,
	}
	f.app.coordination().SetReviewSubthreadExecutor(exec)

	// 1. Secret in question is rejected by CheckNoSecrets BEFORE invoking executor.
	secretRec := f.doOperator(t, http.MethodPost, fmt.Sprintf("/api/tasks/%s/review-subthread", s.taskKey), map[string]any{
		"scope_kind": "file",
		"request_id": s.req2ID,
		"file_path":  s.filePath,
		"question":   "Проверь ключ " + "ghp_" + "1234567890abcdef1234567890abcdef1234",
	})
	if secretRec.Code != http.StatusBadRequest {
		t.Fatalf("secret in question = %d, want 400 body=%s", secretRec.Code, secretRec.Body.String())
	}
	if exec.calls != 0 {
		t.Fatalf("executor must not be called when CheckNoSecrets rejects input (calls=%d)", exec.calls)
	}

	// 2. Secret in ephemeral history is also rejected.
	histSecretRec := f.doOperator(t, http.MethodPost, fmt.Sprintf("/api/tasks/%s/review-subthread", s.taskKey), map[string]any{
		"scope_kind": "file",
		"request_id": s.req2ID,
		"file_path":  s.filePath,
		"question":   "Уточни детали",
		"history":    []map[string]string{{"role": "operator", "text": "token=ghp_" + "abcdef1234567890abcdef1234567890abcd"}},
	})
	if histSecretRec.Code != http.StatusBadRequest {
		t.Fatalf("secret in history = %d, want 400 body=%s", histSecretRec.Code, histSecretRec.Body.String())
	}

	// 3. BiDi / zero-width Unicode is stripped cleanly before reaching executor.
	bidiRec := f.doOperator(t, http.MethodPost, fmt.Sprintf("/api/tasks/%s/review-subthread", s.taskKey), map[string]any{
		"scope_kind": "file",
		"request_id": s.req2ID,
		"file_path":  s.filePath,
		"question":   "Проверь\u202E\u200B логику файла",
	})
	if bidiRec.Code != http.StatusOK {
		t.Fatalf("bidi sanitized request = %d, want 200 body=%s", bidiRec.Code, bidiRec.Body.String())
	}
	if strings.ContainsAny(exec.seenPrompt, "\u202E\u200B") {
		t.Fatal("ingress BiDi/zero-width Unicode leaked into advisor prompt")
	}

	// 4. Secret in advisor output is rejected fail-closed by output auditor.
	exec.reply = `{"summary":"Нашёл ключ ` + "ghp_" + `1234567890abcdef1234567890abcdef1234","cited_fact_ids":["F1"],"hypotheses":[],"unknowns":[]}`
	outSecretRec := f.doOperator(t, http.MethodPost, fmt.Sprintf("/api/tasks/%s/review-subthread", s.taskKey), map[string]any{
		"scope_kind": "file",
		"request_id": s.req2ID,
		"file_path":  s.filePath,
		"question":   "Проверь вывод",
	})
	if outSecretRec.Code != http.StatusBadRequest {
		t.Fatalf("secret in output = %d, want 400 body=%s", outSecretRec.Code, outSecretRec.Body.String())
	}
}

func TestReviewSubthreadEphemeralNoMutationAndMissingRunner503(t *testing.T) {
	f := newChiefFixture(t)
	s := seedReviewSubthreadData(t, f)
	ctx := t.Context()

	// Snapshot desk_meta.rev and table row counts before invoking subthread.
	revBefore, err := dbgen.New(f.app.db).GetDeskRev(ctx)
	if err != nil {
		t.Fatal(err)
	}
	countRows := func(table string) int64 {
		var n int64
		if err := f.app.db.QueryRow(ctx, "SELECT count(*) FROM ctx_next."+table).Scan(&n); err != nil {
			t.Fatalf("count %s: %v", table, err)
		}
		return n
	}
	journalBefore := countRows("coordinator_journal")
	commentsBefore := countRows("review_diff_comment")
	notesBefore := countRows("operator_hunk_note")
	runsBefore := countRows("work_run")

	exec := &stubSubthreadExec{
		reply: `{"summary":"Эфемерный анализ завершён.","cited_fact_ids":["F1"],"hypotheses":[{"statement":"Нет побочных записей.","grounded_by":["F1"],"confidence_note":"grounded"}],"unknowns":[]}`,
	}
	f.app.coordination().SetReviewSubthreadExecutor(exec)

	for range 2 {
		rec := f.doOperator(t, http.MethodPost, fmt.Sprintf("/api/tasks/%s/review-subthread", s.taskKey), map[string]any{
			"scope_kind": "file",
			"request_id": s.req2ID,
			"file_path":  s.filePath,
			"question":   "Проверь инвариант эфемерности",
		})
		if rec.Code != http.StatusOK {
			t.Fatalf("ephemeral call = %d body=%s", rec.Code, rec.Body.String())
		}
	}

	revAfter, err := dbgen.New(f.app.db).GetDeskRev(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if revAfter != revBefore {
		t.Fatalf("ephemeral review subthread mutated desk_meta.rev: before=%d after=%d", revBefore, revAfter)
	}
	if countRows("coordinator_journal") != journalBefore ||
		countRows("review_diff_comment") != commentsBefore ||
		countRows("operator_hunk_note") != notesBefore ||
		countRows("work_run") != runsBefore {
		t.Fatal("ephemeral review subthread wrote persistent rows to Desk tables")
	}

	// Without custom executor and with unavailable runner binary, live execution returns 503 honestly.
	f.app.coordination().SetReviewSubthreadExecutor(nil)
	f.app.coordination().SetCoordinatorLookPath(func(string) (string, error) {
		return "", errors.New("binary not found")
	})
	unavailRec := f.doOperator(t, http.MethodPost, fmt.Sprintf("/api/tasks/%s/review-subthread", s.taskKey), map[string]any{
		"scope_kind": "file",
		"request_id": s.req2ID,
		"file_path":  s.filePath,
		"question":   "Проверка без CLI-профиля",
	})
	if unavailRec.Code != http.StatusServiceUnavailable {
		t.Fatalf("missing runner binary = %d, want 503 body=%s", unavailRec.Code, unavailRec.Body.String())
	}

	// Agent, connector, and unauthenticated roles must be denied by ACL (403 Forbidden).
	rawBody, _ := json.Marshal(map[string]any{
		"scope_kind": "file",
		"request_id": s.req2ID,
		"file_path":  s.filePath,
		"question":   "Неавторизованная роль не должна иметь доступ",
	})
	for _, tc := range []struct {
		name   string
		header map[string]string
	}{
		{"agent", map[string]string{"X-VRN-Actor": "agent", "X-VRN-Desk": "1"}},
		{"connector", map[string]string{"Authorization": "Bearer " + f.app.ConnectorToken(), "X-VRN-Desk": "1"}},
		{"unknown", map[string]string{"X-VRN-Desk": "1"}},
	} {
		req := httptest.NewRequest(http.MethodPost, "http://"+f.host+fmt.Sprintf("/api/tasks/%s/review-subthread", s.taskKey), bytes.NewReader(rawBody))
		req.Host = f.host
		req.Header.Set("Content-Type", "application/json")
		for k, v := range tc.header {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		f.handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("%s POST review-subthread = %d, want 403 body=%s", tc.name, rec.Code, rec.Body.String())
		}
	}
}
