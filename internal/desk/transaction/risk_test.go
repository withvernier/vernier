package transaction_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"vernier/internal/desk/reviewpolicy"
)

func TestAssessRiskTiersAndRoutes(t *testing.T) {
	tests := append(lightAndStandardRiskCases(), strictRiskCases()...)

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := reviewpolicy.AssessRisk(tc.paths, tc.changedLines)
			if got.Tier != tc.wantTier {
				t.Fatalf("Tier = %q, want %q (profile=%+v)", got.Tier, tc.wantTier, got)
			}
			if got.Route != tc.wantRoute {
				t.Fatalf("Route = %q, want %q (profile=%+v)", got.Route, tc.wantRoute, got)
			}
			if got.LightweightEligible != tc.wantLightweight {
				t.Fatalf("LightweightEligible = %v, want %v", got.LightweightEligible, tc.wantLightweight)
			}
			if got.FileCount != tc.wantFileCount {
				t.Fatalf("FileCount = %d, want %d", got.FileCount, tc.wantFileCount)
			}
			if tc.changedLines < 0 && got.ChangedLines != 0 {
				t.Fatalf("negative ChangedLines should clamp to 0, got %d", got.ChangedLines)
			}
			if len(got.Reasons) == 0 {
				t.Fatalf("expected non-empty Russian Reasons, got empty")
			}
			joined := strings.Join(got.Reasons, " ")
			if !strings.Contains(joined, tc.wantReasonSub) {
				t.Fatalf("Reasons %q does not contain %q", joined, tc.wantReasonSub)
			}
		})
	}
}

func TestComputeRisksUnit(t *testing.T) {
	// Empty or invalid JSON never fails and yields an empty map.
	if got := reviewpolicy.ComputeRisks(nil); len(got) != 0 {
		t.Fatalf("nil state: expected empty map, got %+v", got)
	}
	if got := reviewpolicy.ComputeRisks(json.RawMessage(`{invalid`)); len(got) != 0 {
		t.Fatalf("invalid json: expected empty map, got %+v", got)
	}

	raw := json.RawMessage(`{
		"tasks": [
			{
				"id": "task-low",
				"plan": 1,
				"request": 101,
				"parts": [
					{"key": "R1", "paths": ["docs/guide.md", "internal/desk/risk_test.go"], "request": 102}
				],
				"history": [
					{"id": 101, "plan": 1, "key": "", "body": "[{\"Text\":\"Docs\",\"Paths\":[\"docs/guide.md\",\"internal/desk/risk_test.go\"]}]"},
					{"id": 102, "plan": 1, "key": "R1", "body": "done"}
				]
			},
			{
				"id": "task-med",
				"plan": 1,
				"request": 201,
				"parts": [
					{"key": "R1", "paths": ["internal/desk/api.go", "internal/desk/zones.go"]}
				],
				"history": [
					{"id": 201, "plan": 1, "key": ""}
				]
			},
			{
				"id": "task-high",
				"plan": 2,
				"request": 302,
				"parts": [
					{"key": "R1", "paths": ["docs/notes.md"]},
					{"key": "R2", "paths": ["internal/security/guard.go"], "request": 303}
				],
				"history": [
					{"id": 301, "plan": 1, "key": "", "body": "[{\"Text\":\"Old\",\"Paths\":[\"docs/old.md\"]}]"},
					{"id": 302, "plan": 2, "key": ""},
					{"id": 303, "plan": 2, "key": "R2"}
				]
			},
			{
				"id": "task-empty",
				"plan": 0,
				"parts": []
			}
		]
	}`)

	got := reviewpolicy.ComputeRisks(raw)

	check := func(key string, wantTier reviewpolicy.RiskTier, wantRoute reviewpolicy.ReviewRoute, wantFiles int) {
		t.Helper()
		p, ok := got[key]
		if !ok {
			t.Fatalf("missing risk entry %q in %+v", key, got)
		}
		if p.Tier != wantTier || p.Route != wantRoute || p.FileCount != wantFiles {
			t.Fatalf("%s: got tier=%q route=%q files=%d, want tier=%q route=%q files=%d",
				key, p.Tier, p.Route, p.FileCount, wantTier, wantRoute, wantFiles)
		}
	}

	check("task:task-low", reviewpolicy.RiskLow, reviewpolicy.RouteLightweight, 2)
	check("review:101", reviewpolicy.RiskLow, reviewpolicy.RouteLightweight, 2)
	check("review:102", reviewpolicy.RiskLow, reviewpolicy.RouteLightweight, 2)
	check("task:task-med", reviewpolicy.RiskMedium, reviewpolicy.RouteStandard, 2)
	check("review:201", reviewpolicy.RiskMedium, reviewpolicy.RouteStandard, 2)
	check("task:task-high", reviewpolicy.RiskHigh, reviewpolicy.RouteStrict, 2)
	check("review:301", reviewpolicy.RiskLow, reviewpolicy.RouteLightweight, 1)
	check("review:302", reviewpolicy.RiskHigh, reviewpolicy.RouteStrict, 2)
	check("review:303", reviewpolicy.RiskHigh, reviewpolicy.RouteStrict, 1)
	if _, exists := got["task:task-empty"]; exists {
		t.Fatalf("task without paths should not produce risk entry, got %+v", got["task:task-empty"])
	}
}

func TestStateEndpointReturnsRiskProfiles(t *testing.T) {
	f := newProjectFixture(t)
	repo := f.app.repos[f.app.project]

	lowTask := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Задача с низким риском"}, 200)
	lowPlanRes := acceptedAction(t, postFeature(f.handler, Command{
		Rev:    f.Rev,
		Action: "plan",
		Task:   lowTask,
		Rows:   []Criteria{{Text: "Обновить документацию", Paths: []string{"docs/readme.md", "internal/desk/risk_test.go"}}},
	}))
	f.read(t)

	medTask := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Задача со средним риском"}, 200)
	medPlanRes := acceptedAction(t, postFeature(f.handler, Command{
		Rev:    f.Rev,
		Action: "plan",
		Task:   medTask,
		Rows:   []Criteria{{Text: "Обновить API", Paths: []string{"internal/desk/api.go"}}},
	}))
	f.read(t)

	highTask := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Задача с высоким риском"}, 200)
	highPlanRes := acceptedAction(t, postFeature(f.handler, Command{
		Rev:    f.Rev,
		Action: "plan",
		Task:   highTask,
		Rows:   []Criteria{{Text: "Обновить хуки и миграции", Paths: []string{"internal/hook/lifecycle.go", "internal/desk/migrations.go"}}},
	}))
	f.read(t)

	req := httptest.NewRequest(http.MethodGet, origin+"/api/state", nil)
	req.Header.Set("X-VRN-Desk", "1")
	attachOperatorSession(req, f.handler, testHost)
	rec := httptest.NewRecorder()
	f.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/state: got %d body=%s", rec.Code, rec.Body.String())
	}

	var snap StateSnapshot
	if err := json.Unmarshal(rec.Body.Bytes(), &snap); err != nil {
		t.Fatalf("decode StateSnapshot: %v", err)
	}

	assertRisk := func(key string, wantTier reviewpolicy.RiskTier, wantRoute reviewpolicy.ReviewRoute) {
		t.Helper()
		profile, ok := snap.Risks[key]
		if !ok {
			t.Fatalf("GET /api/state missing risks[%q]; keys=%v", key, snap.Risks)
		}
		if profile.Tier != wantTier || profile.Route != wantRoute {
			t.Fatalf("risks[%q] = (%q, %q), want (%q, %q)", key, profile.Tier, profile.Route, wantTier, wantRoute)
		}
	}

	assertRisk("task:"+lowTask, reviewpolicy.RiskLow, reviewpolicy.RouteLightweight)
	assertRisk("review:"+strconv.FormatInt(lowPlanRes.Request, 10), reviewpolicy.RiskLow, reviewpolicy.RouteLightweight)
	assertRisk("task:"+medTask, reviewpolicy.RiskMedium, reviewpolicy.RouteStandard)
	assertRisk("review:"+strconv.FormatInt(medPlanRes.Request, 10), reviewpolicy.RiskMedium, reviewpolicy.RouteStandard)
	assertRisk("task:"+highTask, reviewpolicy.RiskHigh, reviewpolicy.RouteStrict)
	assertRisk("review:"+strconv.FormatInt(highPlanRes.Request, 10), reviewpolicy.RiskHigh, reviewpolicy.RouteStrict)
}

type riskRouteCase struct {
	name            string
	paths           []string
	changedLines    int
	wantTier        reviewpolicy.RiskTier
	wantRoute       reviewpolicy.ReviewRoute
	wantLightweight bool
	wantFileCount   int
	wantReasonSub   string
}

func lightAndStandardRiskCases() []riskRouteCase {
	return []riskRouteCase{
		{
			name:            "docs and tests within threshold -> low/lightweight",
			paths:           []string{"docs/guide.md", "README.md", "internal/desk/risk_test.go", "web/test/ui.spec.js", "openspec/changes/foo/proposal.md"},
			changedLines:    200,
			wantTier:        reviewpolicy.RiskLow,
			wantRoute:       reviewpolicy.RouteLightweight,
			wantLightweight: true,
			wantFileCount:   5,
			wantReasonSub:   "облегчённый маршрут",
		},
		{
			name:            "deduplicates and normalizes paths",
			paths:           []string{"./docs/a.md", "docs/a.md", "docs\\a.md", " ", "."},
			changedLines:    -5,
			wantTier:        reviewpolicy.RiskLow,
			wantRoute:       reviewpolicy.RouteLightweight,
			wantLightweight: true,
			wantFileCount:   1,
			wantReasonSub:   "1/5",
		},
		{
			name:            "docs exceeding low file limit -> medium/standard",
			paths:           []string{"docs/1.md", "docs/2.md", "docs/3.md", "docs/4.md", "docs/5.md", "docs/6.md"},
			changedLines:    50,
			wantTier:        reviewpolicy.RiskMedium,
			wantRoute:       reviewpolicy.RouteStandard,
			wantLightweight: false,
			wantFileCount:   6,
			wantReasonSub:   "выходят за порог",
		},
		{
			name:            "docs exceeding low lines limit -> medium/standard",
			paths:           []string{"docs/1.md"},
			changedLines:    201,
			wantTier:        reviewpolicy.RiskMedium,
			wantRoute:       reviewpolicy.RouteStandard,
			wantLightweight: false,
			wantFileCount:   1,
			wantReasonSub:   "выходят за порог",
		},
		{
			name:            "regular application code -> medium/standard",
			paths:           []string{"internal/desk/work.go", "internal/desk/work_test.go"},
			changedLines:    80,
			wantTier:        reviewpolicy.RiskMedium,
			wantRoute:       reviewpolicy.RouteStandard,
			wantLightweight: false,
			wantFileCount:   2,
			wantReasonSub:   "рабочий код",
		},
		{
			name:            "empty paths -> medium/standard",
			paths:           nil,
			changedLines:    0,
			wantTier:        reviewpolicy.RiskMedium,
			wantRoute:       reviewpolicy.RouteStandard,
			wantLightweight: false,
			wantFileCount:   0,
			wantReasonSub:   "пуст",
		},
	}
}

func strictRiskCases() []riskRouteCase {
	return []riskRouteCase{
		{
			name:            "sql schema change -> high/strict",
			paths:           []string{"internal/desk/extensions.sql"},
			changedLines:    10,
			wantTier:        reviewpolicy.RiskHigh,
			wantRoute:       reviewpolicy.RouteStrict,
			wantLightweight: false,
			wantFileCount:   1,
			wantReasonSub:   "SQL-схема",
		},
		{
			name:            "migrations.go -> high/strict",
			paths:           []string{"internal/desk/migrations.go"},
			changedLines:    5,
			wantTier:        reviewpolicy.RiskHigh,
			wantRoute:       reviewpolicy.RouteStrict,
			wantLightweight: false,
			wantFileCount:   1,
			wantReasonSub:   "миграции",
		},
		{
			name:            "internal/security -> high/strict",
			paths:           []string{"internal/security/guard.go"},
			changedLines:    12,
			wantTier:        reviewpolicy.RiskHigh,
			wantRoute:       reviewpolicy.RouteStrict,
			wantLightweight: false,
			wantFileCount:   1,
			wantReasonSub:   "безопасности",
		},
		{
			name:            "internal/hook even test file -> high/strict",
			paths:           []string{"internal/hook/diagnostics_test.go"},
			changedLines:    15,
			wantTier:        reviewpolicy.RiskHigh,
			wantRoute:       reviewpolicy.RouteStrict,
			wantLightweight: false,
			wantFileCount:   1,
			wantReasonSub:   "хуки",
		},
		{
			name:            "internal/gitcheck -> high/strict",
			paths:           []string{"internal/gitcheck/scope.go"},
			changedLines:    20,
			wantTier:        reviewpolicy.RiskHigh,
			wantRoute:       reviewpolicy.RouteStrict,
			wantLightweight: false,
			wantFileCount:   1,
			wantReasonSub:   "Git-инвариантов",
		},
		{
			name:            "openspec/architecture.yaml -> high/strict",
			paths:           []string{"openspec/architecture.yaml"},
			changedLines:    3,
			wantTier:        reviewpolicy.RiskHigh,
			wantRoute:       reviewpolicy.RouteStrict,
			wantLightweight: false,
			wantFileCount:   1,
			wantReasonSub:   "архитектурная карта",
		},
		{
			name: "more than 10 files -> high/strict",
			paths: []string{
				"docs/1.md", "docs/2.md", "docs/3.md", "docs/4.md", "docs/5.md",
				"docs/6.md", "docs/7.md", "docs/8.md", "docs/9.md", "docs/10.md", "docs/11.md",
			},
			changedLines:    30,
			wantTier:        reviewpolicy.RiskHigh,
			wantRoute:       reviewpolicy.RouteStrict,
			wantLightweight: false,
			wantFileCount:   11,
			wantReasonSub:   "более 10 файлов",
		},
		{
			name:            "more than 500 changed lines -> high/strict",
			paths:           []string{"docs/big.md"},
			changedLines:    501,
			wantTier:        reviewpolicy.RiskHigh,
			wantRoute:       reviewpolicy.RouteStrict,
			wantLightweight: false,
			wantFileCount:   1,
			wantReasonSub:   "превышает 500 строк",
		},
	}
}

func TestComputeRisksWithPolicyAndInvalidFailClosed(t *testing.T) {
	raw := json.RawMessage(`{
		"tasks": [{
			"id": "task-custom",
			"plan": 1,
			"request": 501,
			"parts": [{"key": "R1", "paths": ["internal/payments/charge.go"], "request": 502}],
			"history": [{"id": 501, "plan": 1, "key": ""}]
		}]
	}`)

	p, err := reviewpolicy.ParsePolicyYAML([]byte(`
version: 1
profile: strict
rules:
  - name: payments
    paths: ["internal/payments/**"]
    risk: high
    level: L4
    reason: "Платёжное ядро"
`))
	if err != nil {
		t.Fatalf("ParsePolicyYAML: %v", err)
	}
	got := reviewpolicy.ComputeRisksWithPolicy(raw, p)
	prof := got["task:task-custom"]
	if prof.Tier != reviewpolicy.RiskHigh || prof.Route != reviewpolicy.RouteStrict || prof.PolicyProfile != reviewpolicy.StrictPolicyProfile || prof.PolicyLevel != "A4" {
		t.Fatalf("expected strict policy high/A4, got %+v", prof)
	}

	invalid := reviewpolicy.FailClosedPolicy(nil)
	gotBad := reviewpolicy.ComputeRisksWithPolicy(raw, invalid)
	badProf := gotBad["task:task-custom"]
	if badProf.Tier != reviewpolicy.RiskHigh || badProf.Route != reviewpolicy.RouteStrict || badProf.PolicyProfile != reviewpolicy.FailClosedPolicyProfile || badProf.PolicyLevel != "A3" {
		t.Fatalf("expected fail-closed high/A3, got %+v", badProf)
	}
}

func TestComputeRisksReconcilesCachedResultRiskAgainstPolicy(t *testing.T) {
	raw := json.RawMessage(`{
		"tasks": [{
			"id": "task-cached",
			"plan": 1,
			"request": 601,
			"parts": [
				{"key": "R1", "paths": ["internal/payments/charge.go"], "request": 602},
				{"key": "R2", "paths": ["docs/"], "request": 603}
			],
			"history": [
				{
					"id": 602, "plan": 1, "key": "R1",
					"result_risk": {"source": "measured", "tier": "medium", "route": "standard", "file_count": 1, "measured_files": 1, "changed_lines": 12, "policy_profile": "standard", "policy_level": "L2"}
				},
				{
					"id": 603, "plan": 1, "key": "R2",
					"result_risk": {"source": "measured", "tier": "medium", "route": "standard", "file_count": 7, "measured_files": 7, "changed_lines": 300, "policy_profile": "standard", "policy_level": "L2"}
				},
				{
					"id": 604, "plan": 1, "key": "R2",
					"result_risk": {"source": "measured", "tier": "high", "route": "strict", "file_count": 1, "changed_lines": 5, "policy_profile": "strict", "policy_level": "L4", "reasons": ["Previously high"]}
				}
			]
		}]
	}`)

	strictPol, err := reviewpolicy.ParsePolicyYAML([]byte(`
version: 1
profile: strict
rules:
  - name: payments
    paths: ["internal/payments/**"]
    risk: high
    level: L4
    reason: "Платёжное ядро"
`))
	if err != nil {
		t.Fatalf("ParsePolicyYAML: %v", err)
	}

	got := reviewpolicy.ComputeRisksWithPolicy(raw, strictPol)
	if r1 := got["review:602"]; r1.Tier != reviewpolicy.RiskHigh || r1.Route != reviewpolicy.RouteStrict || r1.Source != "measured" || r1.PolicyLevel != "A4" {
		t.Fatalf("cached R1 must upgrade under strict custom rule, got %+v", r1)
	}
	if r2 := got["review:603"]; r2.Tier != reviewpolicy.RiskHigh || r2.Route != reviewpolicy.RouteStrict || r2.Source != "measured" || r2.ChangedLines != 300 {
		t.Fatalf("cached R2 (300 lines, 7 files) must upgrade to high under strict thresholds, got %+v", r2)
	}

	// Standard policy must never downgrade an already-high cached profile.
	stdGot := reviewpolicy.ComputeRisksWithPolicy(raw, reviewpolicy.DefaultRiskPolicy())
	if rHigh := stdGot["review:604"]; rHigh.Tier != reviewpolicy.RiskHigh || rHigh.Route != reviewpolicy.RouteStrict || rHigh.PolicyLevel != "A4" {
		t.Fatalf("standard policy downgraded cached RiskHigh: %+v", rHigh)
	}

	// Corrupt/fail-closed policy must escalate cached profiles to high/A3.
	badGot := reviewpolicy.ComputeRisksWithPolicy(raw, reviewpolicy.FailClosedPolicy(nil))
	if rBad := badGot["review:602"]; rBad.Tier != reviewpolicy.RiskHigh || rBad.PolicyProfile != reviewpolicy.FailClosedPolicyProfile || rBad.PolicyLevel != "A3" {
		t.Fatalf("fail-closed policy must escalate cached review, got %+v", rBad)
	}
}
