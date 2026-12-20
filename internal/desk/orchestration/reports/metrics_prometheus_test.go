package reports_test

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"vernier/internal/desk/dbgen/metricsdb"
)

// Keep the public label contract independent from the renderer. Adding a label
// to the renderer alone must not silently expand the accepted response.
const (
	maxPromProfileCardinality = 16
	maxPromCodeCardinality    = 16
)

var prometheusAllowedLabels = map[string]map[string]bool{
	"vernier_dispatches_total":               {"runner_profile": true, "status": true},
	"vernier_dispatches_active":              {"status": true},
	"vernier_tokens_total":                   {"runner_profile": true, "token_type": true},
	"vernier_cost_usd_total":                 {"runner_profile": true},
	"vernier_friction_events_total":          {"kind": true, "code": true},
	"vernier_first_error_events_total":       {"kind": true},
	"vernier_first_pass_yield_ratio":         {},
	"vernier_cycle_time_seconds":             {"phase": true},
	"vernier_telemetry_dropped_events_total": {},
	"vernier_skill_info":                     {"skill_sha": true},
}

func TestMetricsCardinalityAllowlist(t *testing.T) {
	ctx := t.Context()
	pool, _ := initTempPGPool(t, "ctx-prom-card-")
	app := &App{db: pool, project: "vernier-prom"}
	if _, err := migrationsFor(app).migrate(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	h := app.Handler(testHost)
	mq := metricsdb.New(pool)

	// Seed high-cardinality data: 22 profiles, 24 distinct task keys, 25 friction codes, sensitive paths.
	for i := 1; i <= 22; i++ {
		prof := fmt.Sprintf("profile_%02d", i)
		taskKey := fmt.Sprintf("VRN-%d", 500+i)
		mustExec(t, ctx, pool, `
			INSERT INTO ctx_next.coordinator_dispatch(task_key, part_key, profile_id, status, paths, error_message)
			VALUES ($1, 'R1', $2, 'completed', '["internal/secret/file_99.go"]'::jsonb, 'unique error detail')
		`, taskKey, prof)
		if _, err := mq.MetricsInsertRunTelemetry(ctx, metricsdb.MetricsInsertRunTelemetryParams{
			RunID: int64(i), TaskID: taskKey, Part: "R1", Model: prof,
			TokensIn: 100, TokensOut: 25, CachedTokens: 40, DurationMs: 500, CostUsd: 0.001,
			DispatchID: int64(i), RunnerProfile: prof, SkillSha: currentSkillSHA(), Status: "completed",
		}); err != nil {
			t.Fatalf("insert telemetry %d: %v", i, err)
		}
	}
	for i := 1; i <= 25; i++ {
		if _, err := mq.MetricsInsertHarnessEvent(ctx, metricsdb.MetricsInsertHarnessEventParams{
			OccurredAt: time.Now().UTC(), ProjectKey: "vernier-prom",
			TaskKey: fmt.Sprintf("VRN-%d", 900+i), PartKey: "R1", RunID: int64(i), DispatchID: int64(i),
			RunnerProfile: "claude", SkillSha: currentSkillSHA(),
			Kind: "hook_block", Code: fmt.Sprintf("rule_%02d", i),
			Target:       fmt.Sprintf("internal/secret/path_%d.go", i),
			IsFirstError: i%2 == 0, Column15: json.RawMessage(`{}`),
		}); err != nil {
			t.Fatalf("insert friction %d: %v", i, err)
		}
	}

	// Cross-site /metrics must be rejected with 403.
	csReq := httptest.NewRequest(http.MethodGet, origin+"/metrics", nil)
	csReq.Host = testHost
	csReq.Header.Set("Sec-Fetch-Site", "cross-site")
	csRec := httptest.NewRecorder()
	h.ServeHTTP(csRec, csReq)
	if csRec.Code != http.StatusForbidden {
		t.Fatalf("cross-site GET /metrics = %d, want 403", csRec.Code)
	}

	scrape := func(handler http.Handler) string {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, origin+"/metrics", nil)
		req.Host = testHost
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /metrics = %d: %s", rec.Code, rec.Body.String())
		}
		if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/plain") {
			t.Fatalf("unexpected Content-Type: %q", ct)
		}
		return rec.Body.String()
	}

	body := scrape(h)
	assertPrometheusCardinalityAllowlist(t, body)

	// Simulate vrn-desk restart with fresh App instance -> PG17 counters must remain identical.
	restarted := (&App{db: pool, project: "vernier-prom"}).Handler(testHost)
	bodyAfterRestart := scrape(restarted)
	if bodyAfterRestart != body {
		t.Fatalf("Prometheus metrics changed across restart:\nbefore:\n%s\nafter:\n%s", body, bodyAfterRestart)
	}
}

func assertPrometheusCardinalityAllowlist(t *testing.T, body string) {
	t.Helper()
	for _, forbiddenSubstr := range []string{"VRN-501", "VRN-901", "internal/secret/", "task_key=", "task_id=", "run_id=", "dispatch_id=", "target=", "path=", "error_message="} {
		if strings.Contains(body, forbiddenSubstr) {
			t.Fatalf("GET /metrics leaked high-cardinality token %q:\n%s", forbiddenSubstr, body)
		}
	}
	sampleRe := regexp.MustCompile(`^([a-zA-Z_:][a-zA-Z0-9_:]*)(?:\{([^}]*)\})?\s+([0-9eE.+\-]+)$`)
	labelRe := regexp.MustCompile(`([a-zA-Z_][a-zA-Z0-9_]*)="((?:\\.|[^"\\])*)"`)
	seenMetrics := make(map[string]int)
	seenProfiles := make(map[string]bool)
	seenCodes := make(map[string]bool)

	sc := bufio.NewScanner(strings.NewReader(body))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		m := sampleRe.FindStringSubmatch(line)
		if m == nil {
			t.Fatalf("invalid Prometheus exposition line: %q", line)
		}
		metricName, rawLabels, rawVal := m[1], m[2], m[3]
		if _, err := strconv.ParseFloat(rawVal, 64); err != nil {
			t.Fatalf("non-numeric metric value on line %q: %v", line, err)
		}
		allowed, known := prometheusAllowedLabels[metricName]
		if !known {
			t.Fatalf("metric %q is not in prometheusAllowedLabels allowlist", metricName)
		}
		seenMetrics[metricName]++
		if rawLabels != "" {
			for _, lm := range labelRe.FindAllStringSubmatch(rawLabels, -1) {
				lk, lv := lm[1], lm[2]
				if !allowed[lk] {
					t.Fatalf("label %q is NOT allowed on metric %q (line=%q)", lk, metricName, line)
				}
				if metricName == "vernier_dispatches_total" && lk == "runner_profile" {
					seenProfiles[lv] = true
				}
				if metricName == "vernier_friction_events_total" && lk == "code" {
					seenCodes[lv] = true
				}
			}
		}
	}
	for _, wantMetric := range []string{
		"vernier_dispatches_total", "vernier_dispatches_active", "vernier_tokens_total",
		"vernier_cost_usd_total", "vernier_friction_events_total", "vernier_first_error_events_total",
		"vernier_first_pass_yield_ratio", "vernier_cycle_time_seconds", "vernier_skill_info",
	} {
		if seenMetrics[wantMetric] == 0 {
			t.Fatalf("missing required Prometheus metric %q in /metrics output:\n%s", wantMetric, body)
		}
	}
	if len(seenProfiles) > maxPromProfileCardinality+1 || !seenProfiles["other"] {
		t.Fatalf("profile cardinality cap violated: count=%d profiles=%v", len(seenProfiles), seenProfiles)
	}
	if len(seenCodes) > maxPromCodeCardinality+1 || !seenCodes["other"] {
		t.Fatalf("friction code cardinality cap violated: count=%d codes=%v", len(seenCodes), seenCodes)
	}
}
