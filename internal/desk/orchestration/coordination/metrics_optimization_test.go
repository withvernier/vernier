package coordination_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen/metricsdb"
	"vernier/internal/desk/observability"
	"vernier/internal/desk/orchestration/coordination"
	"vernier/skills"
)

func TestMigration021OptimizationMetricsUpgradeAndIdempotency(t *testing.T) {
	ctx := t.Context()
	pool, _ := initTempPGPool(t, "ctx-mig-021-")
	app := &App{db: pool}

	_, trace, err := migrationsFor(app).migrateWithTrace(ctx)
	if err != nil {
		t.Fatalf("fresh migrateWithTrace failed: %v", err)
	}
	if !slices.Contains(trace, "021_optimization_metrics.sql") {
		t.Fatalf("expected 021_optimization_metrics.sql in fresh trace, got %v", trace)
	}
	assertTablesExist(t, ctx, pool, "ctx_next.harness_event", "ctx_next.agent_telemetry_event")
	assertRepeatMigrateNoop(t, ctx, app)

	// Simulate pre-021 database and verify probed upgrade path restores schema cleanly.
	mustExec(t, ctx, pool, `
		DROP VIEW IF EXISTS ctx_next.agent_telemetry_event;
		DROP TABLE IF EXISTS ctx_next.harness_event;
		ALTER TABLE ctx_next.coordinator_dispatch DROP COLUMN IF EXISTS skill_sha;
		ALTER TABLE ctx_next.run_telemetry
			DROP COLUMN IF EXISTS cached_tokens,
			DROP COLUMN IF EXISTS cache_creation_tokens,
			DROP COLUMN IF EXISTS dispatch_id,
			DROP COLUMN IF EXISTS runner_profile,
			DROP COLUMN IF EXISTS skill_sha,
			DROP COLUMN IF EXISTS status;
	`)
	_, traceUp, err := migrationsFor(app).migrateWithTrace(ctx)
	if err != nil {
		t.Fatalf("upgrade migrateWithTrace failed: %v", err)
	}
	if !slices.Contains(traceUp, "021_optimization_metrics.sql") {
		t.Fatalf("expected 021_optimization_metrics.sql in upgrade trace, got %v", traceUp)
	}
	assertTablesExist(t, ctx, pool, "ctx_next.harness_event", "ctx_next.agent_telemetry_event")
	assertRepeatMigrateNoop(t, ctx, app)
}

func seedOptimizationMetricsFixture(t *testing.T, ctx context.Context, pool *pgxpool.Pool, curSHA, oldSHA string) {
	t.Helper()
	now := time.Now().UTC()
	taskID := "44444444-4444-4444-4444-444444444444"
	mustExec(t, ctx, pool, `INSERT INTO ctx_next.task(id, kind, title, owner_id) VALUES ($1, 'work', 'VRN-388 test', 'local')`, taskID)
	mustExec(t, ctx, pool, `INSERT INTO ctx_next.item(task_id, repo, branch) VALUES ($1, 'vernier-test', 'main')`, taskID)
	mustExec(t, ctx, pool, `INSERT INTO ctx_next.criterion(task_id, code, revision, meaning) VALUES ($1, 'R1', 1, 'part 1'), ($1, 'R2', 1, 'part 2')`, taskID)
	mustExec(t, ctx, pool, `INSERT INTO ctx_next.plan(task_id, rev, body_ref) VALUES ($1, 1, 'sha256:plan1')`, taskID)
	mustExec(t, ctx, pool, `INSERT INTO ctx_next.plan_part(task_id, plan_rev, part, target_branches) VALUES ($1, 1, 'R1', '{"vernier-test":"main"}'::jsonb), ($1, 1, 'R2', '{"vernier-test":"main"}'::jsonb)`, taskID)
	mustExec(t, ctx, pool, `INSERT INTO ctx_next.part_criterion(task_id, plan_rev, part, code, revision) VALUES ($1, 1, 'R1', 'R1', 1), ($1, 1, 'R2', 'R2', 1)`, taskID)

	var planReqID int64
	if err := pool.QueryRow(ctx, `INSERT INTO ctx_next.review_request(task_id, plan_rev, part, reviewer, requested_by, artifact_ref) VALUES ($1, 1, NULL, 'local', 'agent', 'sha256:plan1') RETURNING id`, taskID).Scan(&planReqID); err != nil {
		t.Fatalf("insert plan review_request: %v", err)
	}
	mustExec(t, ctx, pool, `INSERT INTO ctx_next.decision(request_id, actor_id, verdict, reason) VALUES ($1, 'local', 'approve', 'ok')`, planReqID)

	var r1ReqID, r2Req1, r2Req2 int64
	if err := pool.QueryRow(ctx, `INSERT INTO ctx_next.review_request(task_id, plan_rev, part, reviewer, requested_by, artifact_ref, commits, requested_at) VALUES ($1, 1, 'R1', 'local', 'agent', 'sha256:r1a', '{"vernier-test":"abc1"}'::jsonb, $2) RETURNING id`, taskID, now.Add(-10*time.Second)).Scan(&r1ReqID); err != nil {
		t.Fatalf("insert r1 req: %v", err)
	}
	mustExec(t, ctx, pool, `INSERT INTO ctx_next.decision(request_id, actor_id, verdict, reason, decided_at) VALUES ($1, 'local', 'approve', 'good', $2)`, r1ReqID, now.Add(-6*time.Second))
	if err := pool.QueryRow(ctx, `INSERT INTO ctx_next.review_request(task_id, plan_rev, part, reviewer, requested_by, artifact_ref, commits, requested_at) VALUES ($1, 1, 'R2', 'local', 'agent', 'sha256:r2a', '{"vernier-test":"abc2"}'::jsonb, $2) RETURNING id`, taskID, now.Add(-8*time.Second)).Scan(&r2Req1); err != nil {
		t.Fatalf("insert r2 req1: %v", err)
	}
	mustExec(t, ctx, pool, `INSERT INTO ctx_next.decision(request_id, actor_id, verdict, reason, decided_at) VALUES ($1, 'local', 'return', 'fix', $2)`, r2Req1, now.Add(-6*time.Second))
	if err := pool.QueryRow(ctx, `INSERT INTO ctx_next.review_request(task_id, plan_rev, part, reviewer, requested_by, artifact_ref, commits, requested_at) VALUES ($1, 1, 'R2', 'local', 'agent', 'sha256:r2b', '{"vernier-test":"abc3"}'::jsonb, $2) RETURNING id`, taskID, now.Add(-4*time.Second)).Scan(&r2Req2); err != nil {
		t.Fatalf("insert r2 req2: %v", err)
	}
	mustExec(t, ctx, pool, `INSERT INTO ctx_next.decision(request_id, actor_id, verdict, reason, decided_at) VALUES ($1, 'local', 'approve', 'ok now', $2)`, r2Req2, now.Add(-2*time.Second))

	var runID int64
	if err := pool.QueryRow(ctx, `INSERT INTO ctx_next.work_run(task_id, plan_rev, part, root, branch, base_sha, holder, started_at, ended_at, outcome, request_id) VALUES ($1, 1, 'R1', '/tmp/wt1', 'feat/r1', '0000000000000000000000000000000000000001', 'worker-1', $2, $3, 'submitted', $4) RETURNING id`, taskID, now.Add(-30*time.Second), now.Add(-15*time.Second), r1ReqID).Scan(&runID); err != nil {
		t.Fatalf("insert work_run: %v", err)
	}
	mustExec(t, ctx, pool, `INSERT INTO ctx_next.run_check_outcome(run_id, task_id, plan_rev, part, check_key, source, code_sha, passed, exit_code, duration_ms, evidence_ref, observed_at) VALUES ($1, $2, 1, 'R1', 'go test', 'evaluate', '0000000000000000000000000000000000000002', true, 0, 1500, 'sha256:ev1', $3)`, runID, taskID, now.Add(-5*time.Second))
	mustExec(t, ctx, pool, `
		INSERT INTO ctx_next.coordinator_dispatch(task_id, task_key, part_key, profile_id, status, paths, skill_sha, created_at, started_at, ended_at)
		VALUES
			($1, 'VRN-388', 'R1', 'claude', 'completed', '["internal/desk/http.go","skills/embed.go"]'::jsonb, $2, $4, $5, $6),
			($1, 'VRN-388', 'R2', 'codex',  'completed', '["internal/desk/http.go","cmd/vrn/metrics.go"]'::jsonb, $2, $4, $5, $6),
			($1, 'VRN-389', 'R1', 'claude', 'failed',    '["internal/desk/http.go"]'::jsonb, $3, $4, $5, $6)
	`, taskID, curSHA, oldSHA, now.Add(-20*time.Second), now.Add(-18*time.Second), now.Add(-10*time.Second))

	mq := metricsdb.New(pool)
	if _, err := mq.MetricsInsertRunTelemetry(ctx, metricsdb.MetricsInsertRunTelemetryParams{
		RunID: runID, TaskID: "VRN-388", Part: "R1", Model: "claude-sonnet-4-5",
		TokensIn: 2000, TokensOut: 500, CachedTokens: 1000, CacheCreationTokens: 100,
		DurationMs: 8000, CostUsd: 0.05, DispatchID: 1, RunnerProfile: "claude", SkillSha: curSHA, Status: "completed",
	}); err != nil {
		t.Fatalf("insert run_telemetry claude: %v", err)
	}
	if _, err := mq.MetricsInsertRunTelemetry(ctx, metricsdb.MetricsInsertRunTelemetryParams{
		RunID: runID, TaskID: "VRN-388", Part: "R2", Model: "gpt-5.3-codex",
		TokensIn: 1500, TokensOut: 300, CachedTokens: 900, CacheCreationTokens: 0,
		DurationMs: 6000, CostUsd: 0.02, DispatchID: 2, RunnerProfile: "codex", SkillSha: oldSHA, Status: "completed",
	}); err != nil {
		t.Fatalf("insert run_telemetry codex: %v", err)
	}
}

func TestOptimizationMetricsEndToEndFPYCycleTimeEconomicsFrictionAndSkills(t *testing.T) {
	ctx := t.Context()
	pool, _ := initTempPGPool(t, "ctx-opt-e2e-")
	app := &App{db: pool, project: "vernier-test"}
	if _, err := migrationsFor(app).migrate(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	h := app.Handler(testHost)
	curSHA, err := skills.SkillSHA256()
	if err != nil || len(curSHA) != 64 {
		t.Fatalf("SkillSHA256 failed: sha=%q err=%v", curSHA, err)
	}
	oldSHA := strings.Repeat("a", 64)
	seedOptimizationMetricsFixture(t, ctx, pool, curSHA, oldSHA)

	// Verify unauthenticated POST /api/telemetry/event fails closed (403).
	unauthReq := httptest.NewRequest(http.MethodPost, origin+"/api/telemetry/event", strings.NewReader(`{"kind":"hook_block"}`))
	unauthReq.Host = testHost
	unauthReq.Header.Set("X-VRN-Desk", "1")
	unauthReq.Header.Set("Origin", origin)
	unauthReq.Header.Set("Content-Type", "application/json")
	unauthRec := httptest.NewRecorder()
	h.ServeHTTP(unauthRec, unauthReq)
	if unauthRec.Code != http.StatusForbidden {
		t.Fatalf("unauthenticated POST /api/telemetry/event = %d, want 403", unauthRec.Code)
	}

	// Post non-blocking telemetry events as Agent (and Operator).
	postEvent := func(actor string, body string) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, origin+"/api/telemetry/event", strings.NewReader(body))
		req.Host = testHost
		req.Header.Set("X-VRN-Desk", "1")
		req.Header.Set("Content-Type", "application/json")
		if actor == "operator" {
			req.Header.Set("Authorization", "Bearer "+app.OperatorToken())
		} else {
			req.Header.Set("X-VRN-Actor", "agent")
			req.Header.Set("Origin", origin)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusAccepted {
			t.Fatalf("POST /api/telemetry/event (%s) = %d: %s", actor, rec.Code, rec.Body.String())
		}
		var ack HarnessEventIngestResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &ack); err != nil || !ack.Accepted || !ack.Queued {
			t.Fatalf("unexpected ingest response: %s (err=%v)", rec.Body.String(), err)
		}
	}
	for i := 0; i < 3; i++ {
		postEvent("agent", `{"kind":"hook_block","code":"pretool_forbidden_path","target":"operator.token","task_key":"VRN-388","part_key":"R1","runner_profile":"claude","is_first_error":true}`)
	}
	for i := 0; i < 2; i++ {
		postEvent("operator", fmt.Sprintf(`{"kind":"cli_error","code":"exit_2","target":"vrn agent submit","skill_sha":%q,"is_first_error":true}`, oldSHA))
	}
	postEvent("agent", `{"kind":"context_fetch","code":"ok","target":"vrn agent context","bytes":4096,"duration_ms":120}`)

	// Immediately query GET /api/metrics/optimization?window=7d (verifying read-your-writes flush).
	getReq := httptest.NewRequest(http.MethodGet, origin+"/api/metrics/optimization?window=7d", nil)
	getReq.Host = testHost
	getReq.Header.Set("X-VRN-Desk", "1")
	getReq.Header.Set("Authorization", "Bearer "+app.OperatorToken())
	getRec := httptest.NewRecorder()
	h.ServeHTTP(getRec, getReq)
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET /api/metrics/optimization = %d: %s", getRec.Code, getRec.Body.String())
	}
	var got observability.OptimizationMetricsResponse
	if err := json.Unmarshal(getRec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode optimization metrics: %v", err)
	}
	if got.CurrentSkillSHA != curSHA {
		t.Fatalf("current_skill_sha = %q, want %q", got.CurrentSkillSHA, curSHA)
	}
	if got.FirstPassYield.TotalPartsDecided != 2 || got.FirstPassYield.FirstPassApproved != 1 || got.FirstPassYield.ReturnedFirstPass != 1 || math.Abs(got.FirstPassYield.FirstPassYieldPct-50.0) > 0.01 {
		t.Fatalf("unexpected FPY stats: %+v", got.FirstPassYield)
	}
	if got.CycleTime.Queue.Samples == 0 || got.CycleTime.Agent.Samples == 0 || got.CycleTime.Eval.Samples == 0 || got.CycleTime.Human.Samples == 0 {
		t.Fatalf("expected non-zero samples for all 4 cycle time phases, got %+v", got.CycleTime)
	}
	if len(got.RunnerEconomics) != 2 || got.RunnerEconomics[0].RunnerProfile != "claude" || got.RunnerEconomics[0].CachedTokens != 1000 {
		t.Fatalf("unexpected runner_economics: %+v", got.RunnerEconomics)
	}
	if got.FrictionSummary.TotalEvents != 6 || got.FrictionSummary.FirstErrorEvents != 5 || got.FrictionSummary.ContextBytesTotal != 4096 {
		t.Fatalf("unexpected friction_summary: %+v", got.FrictionSummary)
	}
	if len(got.TopFriction) < 2 || got.TopFriction[0].Kind != "hook_block" || got.TopFriction[0].Events != 3 {
		t.Fatalf("unexpected top_friction: %+v", got.TopFriction)
	}
	if len(got.TopPathContention) < 1 || got.TopPathContention[0].Path != "internal/desk/http.go" || got.TopPathContention[0].Dispatches != 3 || got.TopPathContention[0].Tasks != 2 {
		t.Fatalf("unexpected top_path_contention: %+v", got.TopPathContention)
	}
	if len(got.SkillVersions) != 2 || !got.SkillVersions[0].IsCurrent || got.SkillVersions[0].SkillSHA != curSHA || got.SkillVersions[1].SkillSHA != oldSHA {
		t.Fatalf("unexpected skill_versions comparison: %+v", got.SkillVersions)
	}

	// Verify invalid window returns 400.
	badReq := httptest.NewRequest(http.MethodGet, origin+"/api/metrics/optimization?window=9999d", nil)
	badReq.Host = testHost
	badReq.Header.Set("X-VRN-Desk", "1")
	badReq.Header.Set("Authorization", "Bearer "+app.OperatorToken())
	badRec := httptest.NewRecorder()
	h.ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("invalid window status = %d, want 400", badRec.Code)
	}
}

func TestOTelGenAIJSONLExportAndCLIMetrics(t *testing.T) {
	ctx := t.Context()
	pool, _ := initTempPGPool(t, "ctx-otel-cli-")
	app := &App{db: pool, project: "vernier-otel"}
	if _, err := migrationsFor(app).migrate(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	mq := metricsdb.New(pool)
	curSHA := currentSkillSHA()
	if _, err := mq.MetricsInsertRunTelemetry(ctx, metricsdb.MetricsInsertRunTelemetryParams{
		RunID: 77, TaskID: "VRN-388", Part: "R1", Model: "claude-sonnet-4-5",
		TokensIn: 1200, TokensOut: 300, CachedTokens: 600, CacheCreationTokens: 50,
		DurationMs: 4200, CostUsd: 0.018, DispatchID: 12, RunnerProfile: "claude", SkillSha: curSHA, Status: "completed",
	}); err != nil {
		t.Fatalf("insert run_telemetry: %v", err)
	}
	if _, err := mq.MetricsInsertHarnessEvent(ctx, metricsdb.MetricsInsertHarnessEventParams{
		OccurredAt: time.Now().UTC(), ProjectKey: "vernier-otel", TaskKey: "VRN-388", PartKey: "R1",
		RunID: 77, DispatchID: 12, RunnerProfile: "claude", SkillSha: curSHA,
		Kind: "hook_block", Code: "pretool_test_rule", Target: "cmd/vrn/main.go",
		DurationMs: 15, Bytes: 256, IsFirstError: true, Column15: json.RawMessage(`{"rule":"r1"}`),
	}); err != nil {
		t.Fatalf("insert harness_event: %v", err)
	}

	// Start real loopback HTTP server with App.Handler bound to its exact host.
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		app.Handler(r.Host).ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	parsedURL, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatalf("parse server url: %v", err)
	}
	port := parsedURL.Port()

	// Build cmd/vrn once into temp dir and test `vrn -port <P> metrics -window 7d -export jsonl` & summary.
	vrnBin := filepath.Join(t.TempDir(), "vrn")
	buildCmd := exec.CommandContext(ctx, "go", "build", "-o", vrnBin, "../../cmd/vrn")
	if out, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("go build cmd/vrn failed: %v\n%s", err, out)
	}

	jsonlCmd := exec.CommandContext(ctx, vrnBin, "-port", port, "metrics", "-window", "7d", "-export", "jsonl")
	jsonlOut, err := jsonlCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("vrn metrics -export jsonl failed: %v\n%s", err, jsonlOut)
	}
	lines := strings.Split(strings.TrimSpace(string(jsonlOut)), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected 2 OTel JSONL lines, got %d:\n%s", len(lines), jsonlOut)
	}
	var sawSpan, sawEvent bool
	for _, line := range lines {
		var rec observability.OTelGenAIRecord
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("invalid JSONL line %q: %v", line, err)
		}
		if rec.SchemaURL != "https://opentelemetry.io/schemas/1.37.0" || rec.Resource["service.name"] != "vernier" || rec.Resource["vernier.skill.sha256"] != curSHA {
			t.Fatalf("unexpected OTel envelope: %+v", rec)
		}
		if rec.RecordType == "span" && rec.Attributes["gen_ai.operation.name"] == "invoke_agent" && rec.Attributes["gen_ai.provider.name"] == "anthropic" {
			if rec.Attributes["gen_ai.usage.input_tokens"].(float64) != 1200 || rec.Attributes["gen_ai.usage.cache_read.input_tokens"].(float64) != 600 {
				t.Fatalf("unexpected OTel GenAI token attributes: %+v", rec.Attributes)
			}
			sawSpan = true
		}
		if rec.RecordType == "event" && rec.Attributes["vernier.event.kind"] == "hook_block" && rec.Attributes["vernier.event.is_first_error"] == true {
			sawEvent = true
		}
	}
	if !sawSpan || !sawEvent {
		t.Fatalf("missing OTel span (%v) or event (%v) in output:\n%s", sawSpan, sawEvent, jsonlOut)
	}

	// Also test human-readable summary and Prometheus export modes.
	summaryOut, err := exec.CommandContext(ctx, vrnBin, "-port", port, "metrics", "-window", "7d").CombinedOutput()
	if err != nil || !bytes.Contains(summaryOut, []byte("Vernier Optimization Metrics")) || !bytes.Contains(summaryOut, []byte("First-Pass Yield")) {
		t.Fatalf("vrn metrics summary failed: err=%v out=%s", err, summaryOut)
	}
	promOut, err := exec.CommandContext(ctx, vrnBin, "-port", port, "metrics", "-export", "prometheus").CombinedOutput()
	if err != nil || !bytes.Contains(promOut, []byte("vernier_tokens_total")) {
		t.Fatalf("vrn metrics -export prometheus failed: err=%v out=%s", err, promOut)
	}
}

func TestSupervisorFinalizeDispatchTelemetryNoDoubleCount(t *testing.T) {
	ctx := t.Context()
	pool, _ := initTempPGPool(t, "ctx-sup-tel-")
	app := &App{db: pool, project: "vernier-sup"}
	if _, err := migrationsFor(app).migrate(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	var dispatchID int64
	if err := pool.QueryRow(ctx, `INSERT INTO ctx_next.coordinator_dispatch(task_key, part_key, profile_id, status) VALUES ('VRN-388', 'R1', 'claude', 'running') RETURNING id`).Scan(&dispatchID); err != nil {
		t.Fatalf("insert dispatch: %v", err)
	}

	sup := NewDeskCoordinatorSupervisor(app)
	profile := coordinator.RunnerProfile{Label: "Claude", Binary: "claude", Parser: coordinator.ParserClaudeJSONL}
	ad := sup.TrackDispatch(coordination.CoordinatorDispatch{ID: dispatchID, TaskKey: "VRN-388", PartKey: "R1", ProfileID: "claude"}, profile, 42)

	parser := coordinator.NewLineParser(coordinator.ParserClaudeJSONL)
	var sessionRec atomic.Bool
	for _, line := range []string{
		`{"type":"system","subtype":"init","session_id":"sess-sup-1","model":"claude-sonnet-4-5"}`,
		`{"type":"assistant","message":{"id":"m1","content":[{"type":"text","text":"step"}],"usage":{"input_tokens":500,"cache_read_input_tokens":200,"output_tokens":90}}}`,
		`{"type":"result","subtype":"success","is_error":false,"total_cost_usd":0.025,"usage":{"input_tokens":500,"cache_read_input_tokens":200,"cache_creation_input_tokens":40,"output_tokens":90}}`,
	} {
		sup.HandleDispatchEvent(ad, dispatchID, "", &sessionRec, parser.ParseLine(coordinator.StreamStdout, line))
	}
	now := time.Now().UTC()
	sup.FinalizeDispatchTelemetry(ad, coordinator.RunResult{StartedAt: now.Add(-3 * time.Second), EndedAt: now, ExitCode: 0}, coordinator.DispatchCompleted, "")

	var gotSkillSHA string
	if err := pool.QueryRow(ctx, `SELECT skill_sha FROM ctx_next.coordinator_dispatch WHERE id = $1`, dispatchID).Scan(&gotSkillSHA); err != nil {
		t.Fatalf("query dispatch skill_sha: %v", err)
	}
	if gotSkillSHA != currentSkillSHA() || len(gotSkillSHA) != 64 {
		t.Fatalf("dispatch skill_sha = %q, want %q", gotSkillSHA, currentSkillSHA())
	}
	rows, err := metricsdb.New(pool).MetricsListRunTelemetryWindow(ctx, metricsdb.MetricsListRunTelemetryWindowParams{
		Since: now.Add(-time.Hour), RowLimit: 10,
	})
	if err != nil || len(rows) != 1 {
		t.Fatalf("expected 1 run_telemetry row, got len=%d err=%v", len(rows), err)
	}
	r := rows[0]
	if r.TokensIn != 500 || r.TokensOut != 90 || r.CachedTokens != 200 || r.CacheCreationTokens != 40 || math.Abs(r.CostUsd-0.025) > 1e-6 || r.RunnerProfile != "claude" || r.SkillSha != currentSkillSHA() {
		t.Fatalf("unexpected supervisor run_telemetry row (possible double count): %+v", r)
	}
}

func TestOptimizationMetricsReturnCodesAndStageLatencies(t *testing.T) {
	for _, tc := range []struct{ reason, want string }{
		{"Для проверки «unit» нужна команда в файле проекта или VRN_MERGE_CHECKS [l4_missing_cmd: scenario=unit].", l4CodeMissingCmd},
		{"Для кода нужна проверка проекта. Укажите её в локальных настройках проекта или VRN_MERGE_CHECKS.", l4CodeMissingCmd},
		{"Проверка 1 из 1 («unit») не прошла (код 1) [l4_check_failed: scenario=unit, exit_code=1].", l4CodeCheckFailed},
		{"Проверка 1 из 2 не прошла (код 2). Ветка не изменена.", l4CodeCheckFailed},
		{"Проверка («unit») изменила файлы [l4_dirty_eval: scenario=unit, dirty_files=a.go].", l4CodeDirtyEval},
		{"Проверка изменила файлы. Исправьте проверку и повторите слияние.", l4CodeDirtyEval},
		{"Нужно добавить тест граничного случая", observability.ReviewReturn},
		{"", observability.ReviewReturn},
	} {
		if got := reportL4Codes().Classify(tc.reason); got != tc.want {
			t.Fatalf("L4Codes.Classify(%q) = %q, want %q", tc.reason, got, tc.want)
		}
	}

	ctx := t.Context()
	pool, _ := initTempPGPool(t, "ctx-opt-ret-")
	app := &App{db: pool, project: "vernier-test"}
	if _, err := migrationsFor(app).migrate(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	base := time.Now().UTC().Add(-2 * time.Hour)
	seedTask := func(id, title, sha string, dCreate, dSubmit, dDecide, dMerge time.Duration, returnReason string) {
		t.Helper()
		mustExec(t, ctx, pool, `INSERT INTO ctx_next.task(id, kind, title, owner_id) VALUES ($1, 'work', $2, 'local')`, id, title)
		for _, q := range []string{
			`INSERT INTO ctx_next.item(task_id, repo, branch) VALUES ($1, 'vernier-test', 'main')`,
			`INSERT INTO ctx_next.criterion(task_id, code, revision, meaning) VALUES ($1, 'R1', 1, 'part')`,
			`INSERT INTO ctx_next.plan(task_id, rev, body_ref) VALUES ($1, 1, 'sha256:p')`,
			`INSERT INTO ctx_next.plan_part(task_id, plan_rev, part, target_branches) VALUES ($1, 1, 'R1', '{"vernier-test":"main"}'::jsonb)`,
			`INSERT INTO ctx_next.part_criterion(task_id, plan_rev, part, code, revision) VALUES ($1, 1, 'R1', 'R1', 1)`,
		} {
			mustExec(t, ctx, pool, q, id)
		}
		var planReq, reqID int64
		if err := pool.QueryRow(ctx, `INSERT INTO ctx_next.review_request(task_id, plan_rev, part, reviewer, requested_by, artifact_ref, requested_at) VALUES ($1, 1, NULL, 'local', 'agent', 'sha256:p', $2) RETURNING id`, id, base).Scan(&planReq); err != nil {
			t.Fatal(err)
		}
		approvedAt := base.Add(dCreate)
		submittedAt := approvedAt.Add(dSubmit)
		decidedAt := submittedAt.Add(dDecide)
		mustExec(t, ctx, pool, `INSERT INTO ctx_next.decision(request_id, actor_id, verdict, reason, decided_at) VALUES ($1, 'local', 'approve', 'ok', $2)`, planReq, approvedAt)
		if err := pool.QueryRow(ctx, `INSERT INTO ctx_next.review_request(task_id, plan_rev, part, reviewer, requested_by, artifact_ref, commits, requested_at) VALUES ($1, 1, 'R1', 'local', 'agent', 'sha256:r', $2::jsonb, $3) RETURNING id`, id, fmt.Sprintf(`{"vernier-test":%q}`, sha), submittedAt).Scan(&reqID); err != nil {
			t.Fatal(err)
		}
		if returnReason != "" {
			mustExec(t, ctx, pool, `INSERT INTO ctx_next.decision(request_id, actor_id, verdict, reason, decided_at) VALUES ($1, 'local', 'return', $2, $3)`, reqID, returnReason, decidedAt)
			return
		}
		mustExec(t, ctx, pool, `INSERT INTO ctx_next.decision(request_id, actor_id, verdict, reason, decided_at) VALUES ($1, 'local', 'approve', 'ok', $2)`, reqID, decidedAt)
		if dMerge > 0 {
			mustExec(t, ctx, pool, `INSERT INTO ctx_next.git_proof(request_id, repo, branch, reviewed_commit, observed_head, evidence_ref, observed_at) VALUES ($1, 'vernier-test', 'main', $2, $2, 'sha256:proof', $3)`, reqID, sha, decidedAt.Add(dMerge))
		}
	}
	seedTask("55555555-5555-5555-5555-555555555501", "T1", "sha1", 10*time.Second, 20*time.Second, 5*time.Second, 30*time.Second, "")
	seedTask("55555555-5555-5555-5555-555555555502", "T2", "sha2", 30*time.Second, 40*time.Second, 15*time.Second, 90*time.Second, "")
	seedTask("55555555-5555-5555-5555-555555555503", "T3", "sha3", 50*time.Second, 60*time.Second, 25*time.Second, 0, "[l4_missing_cmd: scenario=unit]")
	seedTask("55555555-5555-5555-5555-555555555504", "T4", "sha4", 70*time.Second, 80*time.Second, 35*time.Second, 0, "Проверка 1 из 1 не прошла (код 1) [l4_check_failed: exit_code=1]")
	seedTask("55555555-5555-5555-5555-555555555505", "T5", "sha5", 90*time.Second, 100*time.Second, 45*time.Second, 0, "Проверка изменила файлы [l4_dirty_eval: dirty_files=a.go]")
	seedTask("55555555-5555-5555-5555-555555555506", "T6", "sha6", 110*time.Second, 120*time.Second, 55*time.Second, 0, "Уточнить обработку ошибок")

	day, err := reportsFor(app).Metrics.DaySummary(ctx)
	if err != nil {
		t.Fatalf("buildDaySummary: %v", err)
	}
	opt, err := reportsFor(app).Metrics.Optimization(ctx, "7d")
	if err != nil {
		t.Fatalf("buildOptimizationMetrics: %v", err)
	}
	for name, rc := range map[string]observability.ReturnCodeBreakdown{"day": day.ReturnCodes, "opt": opt.ReturnCodes} {
		if rc.Total != 4 || rc.L4MissingCmd != 1 || rc.L4CheckFailed != 1 || rc.L4DirtyEval != 1 || rc.ReviewReturn != 1 {
			t.Fatalf("%s return_codes = %+v", name, rc)
		}
	}
	for name, st := range map[string]observability.StageLatencyBreakdown{"day": day.StageLatencies, "opt": opt.StageLatencies} {
		if st.CreatedToApproved != (observability.StageLatencyStats{Samples: 6, P50MS: 60000, P90MS: 100000}) ||
			st.ApprovedToSubmitted != (observability.StageLatencyStats{Samples: 6, P50MS: 70000, P90MS: 110000}) ||
			st.SubmittedToDecided != (observability.StageLatencyStats{Samples: 6, P50MS: 30000, P90MS: 50000}) ||
			st.DecidedToMerged != (observability.StageLatencyStats{Samples: 2, P50MS: 60000, P90MS: 84000}) {
			t.Fatalf("%s stage_latencies = %+v", name, st)
		}
	}
}

func TestOptimizationMetricsRouteAccess(t *testing.T) {
	for _, route := range []struct{ method, path string }{
		{http.MethodGet, "/api/metrics/optimization"},
		{http.MethodGet, "/api/metrics/otel"},
		{http.MethodPost, "/api/telemetry/event"},
	} {
		for _, role := range []PrincipalRole{RoleAgent, RoleOperator, RoleConnector, RoleUnknown} {
			allowed, matched := defaultRouteRegistry.Authorize(role, route.method, route.path)
			if want := role == RoleAgent || role == RoleOperator; !matched || allowed != want {
				t.Errorf("%s %s role=%v: allow=%t matched=%t, want allow=%t", route.method, route.path, role, allowed, matched, want)
			}
		}
	}
}

func TestOptimizationMetricsHandlesMalformedJSONBAndNullBounds(t *testing.T) {
	ctx := t.Context()
	pool, _ := initTempPGPool(t, "ctx-opt-jsonb-")
	app := &App{db: pool, project: "vernier-test"}
	if _, err := migrationsFor(app).migrate(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	now := time.Now().UTC()
	taskID := "66666666-6666-6666-6666-666666666666"
	for _, q := range []string{
		`INSERT INTO ctx_next.task(id, kind, title, owner_id) VALUES ($1, 'work', 'VRN-1297 edge', 'local')`,
		`INSERT INTO ctx_next.item(task_id, repo, branch) VALUES ($1, 'vernier-test', 'main')`,
		`INSERT INTO ctx_next.criterion(task_id, code, revision, meaning) VALUES ($1, 'R1', 1, 'part 1')`,
		`INSERT INTO ctx_next.plan(task_id, rev, body_ref) VALUES ($1, 1, 'sha256:p1')`,
		`INSERT INTO ctx_next.plan_part(task_id, plan_rev, part) VALUES ($1, 1, 'R1')`,
		`INSERT INTO ctx_next.part_criterion(task_id, plan_rev, part, code, revision) VALUES ($1, 1, 'R1', 'R1', 1)`,
	} {
		mustExec(t, ctx, pool, q, taskID)
	}
	var planReq, partReq, runID int64
	if err := pool.QueryRow(ctx, `INSERT INTO ctx_next.review_request(task_id, plan_rev, part, reviewer, requested_by, artifact_ref, requested_at) VALUES ($1, 1, NULL, 'local', 'agent', 'sha256:p1', $2) RETURNING id`, taskID, now.Add(-6*time.Hour)).Scan(&planReq); err != nil {
		t.Fatal(err)
	}
	mustExec(t, ctx, pool, `INSERT INTO ctx_next.decision(request_id, actor_id, verdict, reason, decided_at) VALUES ($1, 'local', 'approve', 'ok', $2)`, planReq, now.Add(-6*time.Hour))
	if err := pool.QueryRow(ctx, `INSERT INTO ctx_next.review_request(task_id, plan_rev, part, reviewer, requested_by, artifact_ref, commits, requested_at) VALUES ($1, 1, 'R1', 'local', 'agent', 'sha256:r1', '{}'::jsonb, $2) RETURNING id`, taskID, now.Add(-5*time.Hour)).Scan(&partReq); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO ctx_next.work_run(task_id, plan_rev, part, root, branch, base_sha, holder, started_at, ended_at, outcome, request_id) VALUES ($1, 1, 'R1', '/tmp/wt', 'feat/r1', '0000000000000000000000000000000000000001', 'worker-1', $2, $3, 'submitted', $4) RETURNING id`, taskID, now.Add(-5*time.Hour-10*time.Minute), now.Add(-5*time.Hour), partReq).Scan(&runID); err != nil {
		t.Fatal(err)
	}
	mustExec(t, ctx, pool, `INSERT INTO ctx_next.work_run(task_id, plan_rev, part, root, branch, base_sha, holder, started_at, ended_at) VALUES ($1, 1, 'R1', '/tmp/wt2', 'feat/r1-open', '0000000000000000000000000000000000000002', 'worker-2', $2, NULL)`, taskID, now.Add(-4*time.Hour-30*time.Minute))
	mustExec(t, ctx, pool, `
		INSERT INTO ctx_next.autonomy_audit_log(task_id, request_id, stage, action, risk_tier, gate_snapshot, created_at, updated_at)
		VALUES
			($1, $2, 'A2', 'audit_sample', 'low', 'null'::jsonb, $3, $3),
			($1, $2, 'A4', 'auto_merged', 'low', '["control_level"]'::jsonb, $3, $3)
	`, taskID, partReq, now.Add(-5*time.Hour))
	mustExec(t, ctx, pool, `
		INSERT INTO ctx_next.coordinator_dispatch(task_id, task_key, part_key, profile_id, status, paths, created_at, started_at, ended_at)
		VALUES
			($1, 'VRN-1297', 'R1', 'claude', 'failed', 'null'::jsonb, $2, NULL, NULL),
			($1, 'VRN-1297', 'R2', 'claude', 'stopped', '{}'::jsonb, $2, NULL, NULL),
			($1, 'VRN-1297', 'R3', 'claude', 'completed', '"scalar"'::jsonb, $2, $3, $4),
			($1, 'VRN-1297', 'R4', 'claude', 'completed', '[null, "", "internal/desk/http.go"]'::jsonb, $2, $3, $4)
	`, taskID, now.Add(-5*time.Hour), now.Add(-4*time.Hour-50*time.Minute), now.Add(-4*time.Hour-40*time.Minute))

	// Drop the ledger check constraint to verify query safety against legacy/unconstrained rows.
	mustExec(t, ctx, pool, `ALTER TABLE ctx_next.run_telemetry DROP CONSTRAINT IF EXISTS run_telemetry_ledger_check`)
	mustExec(t, ctx, pool, `
		INSERT INTO ctx_next.run_telemetry(run_id, task_id, part, model, runner_profile, tokens_in, tokens_out, status, ledger, created_at)
		VALUES
			($1, 'VRN-1297', 'R1', 'claude-sonnet', 'claude', 100, 20, 'completed', 'null'::jsonb, $2),
			($1, 'VRN-1297', 'R2', 'claude-sonnet', 'claude', 100, 20, 'completed', '[]'::jsonb, $2),
			($1, 'VRN-1297', 'R3', 'claude-sonnet', 'claude', 100, 20, 'completed', '{"write_ops":2,"test_runs":"bad","blind_edits":"9999999999999999999999999","rot":null}'::jsonb, $2),
			($1, 'VRN-1297', 'R4', 'claude-sonnet', 'claude', 100, 20, 'completed', '{"write_ops":1}'::jsonb, $2)
	`, runID, now.Add(-5*time.Hour))

	req := httptest.NewRequest(http.MethodGet, origin+"/api/metrics/optimization?window=24h", nil)
	req.Host = testHost
	req.Header.Set("X-VRN-Desk", "1")
	req.Header.Set("Authorization", "Bearer "+app.OperatorToken())
	rec := httptest.NewRecorder()
	app.Handler(testHost).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/metrics/optimization?window=24h = %d: %s", rec.Code, rec.Body.String())
	}
	var got observability.OptimizationMetricsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode optimization metrics: %v", err)
	}
	if len(got.TopPathContention) != 1 || got.TopPathContention[0].Path != "internal/desk/http.go" || got.TopPathContention[0].Dispatches != 1 {
		t.Fatalf("unexpected top_path_contention: %+v", got.TopPathContention)
	}
	if len(got.RunnerEconomics) != 1 || got.RunnerEconomics[0].TelemetryRuns != 4 || got.RunnerEconomics[0].BlindEdits != 0 || got.RunnerEconomics[0].UntestedRuns != 2 {
		t.Fatalf("unexpected runner_economics: %+v", got.RunnerEconomics)
	}
	if got.TokenWasteBreakdown == nil || math.Abs(got.TokenWasteBreakdown.Coverage-0.5) > 1e-6 {
		t.Fatalf("unexpected token_waste_breakdown: %+v", got.TokenWasteBreakdown)
	}
	if got.WaveEconomics == nil || got.WaveEconomics.Coverage.Attempts == 0 {
		t.Fatalf("expected non-nil wave_economics, got %+v", got.WaveEconomics)
	}
}
