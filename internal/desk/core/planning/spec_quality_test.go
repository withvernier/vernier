package planning

import (
	"slices"
	"strings"
	"testing"

	"vernier/internal/desk/core/action"
	"vernier/internal/openspec"
)

func TestEvaluatePlanSpecQualityWellSpecifiedPartsEmitNoWarnings(t *testing.T) {
	rows := []action.Criteria{
		{
			Text:           "Добавить проверку срока действия токена в auth/middleware.go: возвращать 401 при истёкшем JWT; Out-of-Scope: обновление OAuth-провайдера",
			Paths:          []string{"internal/desk/auth/middleware.go", "internal/desk/auth/middleware_test.go"},
			RequiredChecks: []string{"go test -count=1 ./internal/desk/auth/..."},
		},
		{
			Text:           "Рефакторинг модуля планирования: гарантировать сохранение порядка частей R1..Rk и 0 блокировок для advisory-кодов; контрольный случай: warn/block",
			Paths:          []string{"internal/desk/core/planning/a.go", "internal/desk/core/planning/b.go", "internal/desk/core/planning/c.go", "internal/desk/core/planning/d.go"},
			RequiredChecks: []string{"go test -race ./internal/desk/core/planning/..."},
		},
		{
			Text:           "Ensure hook policy rejects writes outside allowed_paths with exit code 2; Out-of-Scope: remote sync",
			Paths:          []string{"internal/hook/policy.go"},
			RequiredChecks: []string{"go test ./internal/hook/..."},
		},
	}

	if got := EvaluatePlanSpecQuality(rows); len(got) != 0 {
		t.Fatalf("expected 0 warnings for well-specified parts, got %+v", got)
	}
}

func TestEvaluatePlanSpecQualityLowRiskSmallPartProducesNoNoise(t *testing.T) {
	rows := []action.Criteria{
		{
			Text:  "Починить",
			Paths: []string{"internal/desk/core/planning/preflight.go"},
		},
		{
			Text: "Улучшить вывод",
			Paths: []string{
				"internal/desk/core/planning/a.go",
				"internal/desk/core/planning/b.go",
				"internal/desk/core/planning/c.go",
				"internal/desk/core/planning/a_test.go",
				"internal/desk/core/planning/tests/fixture.go",
			},
		},
		{
			Text:  "Fix tests",
			Paths: []string{"internal/desk/auth/oauth_test.go"},
		},
	}

	if got := EvaluatePlanSpecQuality(rows); len(got) != 0 {
		t.Fatalf("expected 0 warnings for small low-risk or test-only parts, got %+v", got)
	}
}

func TestEvaluatePlanSpecQualityDetectsSecurityPerimeterPaths(t *testing.T) {
	cases := []struct {
		name string
		path string
		text string
	}{
		{name: "auth", path: "internal/desk/auth/session.go", text: "Улучшить работу сессий и авторизации"},
		{name: "routes", path: "internal/desk/routes/registry.go", text: "Починить маршрутизацию и обработку запросов"},
		{name: "hook", path: "internal/hook/policy.go", text: "Доработать хуки и поправить проверки"},
		{name: "pgops", path: "internal/desk/pgops/client.go", text: "Рефакторинг модуля работы с базой данных"},
		{name: "backup", path: "cmd/vrn-desk/backup.go", text: "Fix issues in backup logic"},
		{name: "testguard", path: "internal/gitcheck/testguard/guard.go", text: "Refactor guard checks and cleanup"},
		{name: "knowledge", path: "internal/desk/knowledge/claims.go", text: "Оптимизировать поиск по базе знаний"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rows := []action.Criteria{{
				Text:           tc.text,
				Paths:          []string{tc.path},
				RequiredChecks: []string{"go test ./..."},
			}}
			got := EvaluatePlanSpecQuality(rows)
			if len(got) != 1 {
				t.Fatalf("expected 1 warning for %s, got %+v", tc.path, got)
			}
			w := got[0]
			if w.Code != SpecQualityGapCode || w.Part != "R1" || w.Path != tc.path {
				t.Fatalf("unexpected warning identity: %+v", w)
			}
			if !w.HighRisk || w.Blocking {
				t.Fatalf("expected HighRisk=true and Blocking=false, got %+v", w)
			}
			if !slices.Equal(w.Reasons, []string{SpecQualityReasonVagueText}) {
				t.Fatalf("reasons = %v, want [%s]", w.Reasons, SpecQualityReasonVagueText)
			}
			assertSpecQualitySuggestion(t, w.Suggestion)
		})
	}
}

func TestEvaluatePlanSpecQualityLargePartVagueAndMissingChecks(t *testing.T) {
	largePaths := []string{
		"internal/desk/core/planning/a.go",
		"internal/desk/core/planning/b.go",
		"internal/desk/core/planning/c.go",
		"internal/desk/core/planning/d.go",
		"internal/desk/core/planning/d.go", // duplicate must not inflate count
	}

	t.Run("short text and missing checks", func(t *testing.T) {
		rows := []action.Criteria{{
			Text:           "   Короткое описание   ",
			Paths:          largePaths,
			RequiredChecks: []string{"   "},
		}}
		got := EvaluatePlanSpecQuality(rows)
		if len(got) != 1 {
			t.Fatalf("expected 1 warning, got %+v", got)
		}
		w := got[0]
		if w.Code != SpecQualityGapCode || w.Blocking || w.HighRisk || w.ProdPaths != 4 {
			t.Fatalf("unexpected warning metadata: %+v", w)
		}
		wantReasons := []string{SpecQualityReasonVagueText, SpecQualityReasonMissingChecks}
		if !slices.Equal(w.Reasons, wantReasons) {
			t.Fatalf("reasons = %v, want %v", w.Reasons, wantReasons)
		}
		if !strings.Contains(w.Suggestion, "-check") {
			t.Fatalf("expected -check hint in suggestion: %q", w.Suggestion)
		}
		assertSpecQualitySuggestion(t, w.Suggestion)
	})

	t.Run("clear text but missing checks", func(t *testing.T) {
		rows := []action.Criteria{{
			Text:  "Добавить проверку границ плана: возвращать предупреждение spec_quality_gap при >= 4 prod-путях; Out-of-Scope: UI",
			Paths: largePaths,
		}}
		got := EvaluatePlanSpecQuality(rows)
		if len(got) != 1 {
			t.Fatalf("expected 1 warning for missing checks, got %+v", got)
		}
		if !slices.Equal(got[0].Reasons, []string{SpecQualityReasonMissingChecks}) {
			t.Fatalf("reasons = %v, want [%s]", got[0].Reasons, SpecQualityReasonMissingChecks)
		}
		assertSpecQualitySuggestion(t, got[0].Suggestion)
	})

	t.Run("vague verb with file path alone is still flagged", func(t *testing.T) {
		rows := []action.Criteria{{
			Text:           "Рефакторинг auth/token.go",
			Paths:          []string{"internal/desk/auth/token.go"},
			RequiredChecks: []string{"go test ./internal/desk/auth/..."},
		}}
		got := EvaluatePlanSpecQuality(rows)
		if len(got) != 1 || !slices.Equal(got[0].Reasons, []string{SpecQualityReasonVagueText}) {
			t.Fatalf("expected vague text warning for bare refactor path, got %+v", got)
		}
	})
}

func TestPreflightIntegratesSpecQualityAsAdvisory(t *testing.T) {
	if !IsInformationalWarning(SpecQualityGapCode) {
		t.Fatalf("IsInformationalWarning(%q) = false, want true", SpecQualityGapCode)
	}

	rows := []action.Criteria{
		{
			Text:           "Улучшить авторизацию",
			Paths:          []string{"internal/desk/auth/oauth.go"},
			RequiredChecks: []string{"shared-suite"},
		},
		{
			Text:           "Обновить документацию",
			Paths:          []string{"docs/guide.md"},
			RequiredChecks: []string{"docs-check"},
		},
	}
	existing := []CheckEntry{
		{
			TaskID: "task-1",
			Label:  "VRN-101:R1",
			Branch: "main",
			Part:   "R1",
			Checks: []string{"shared-suite"},
		},
	}

	advisory := AdvisoryWarnings("main", "task-2", rows, existing)
	if len(advisory) != 2 {
		t.Fatalf("expected 2 advisory warnings (shared_check + spec_quality_gap), got %+v", advisory)
	}
	if !slices.ContainsFunc(advisory, func(w openspec.PlanPreflightWarning) bool {
		return w.Code == SharedCheckScenarioCode && w.Part == "R1"
	}) {
		t.Fatalf("missing %s in %+v", SharedCheckScenarioCode, advisory)
	}
	if !slices.ContainsFunc(advisory, func(w openspec.PlanPreflightWarning) bool {
		return w.Code == SpecQualityGapCode && w.Part == "R1" && w.Path == "internal/desk/auth/oauth.go" && w.FileCount == 1
	}) {
		t.Fatalf("missing %s in %+v", SpecQualityGapCode, advisory)
	}
	if got := CountBlockingWarnings(advisory); got != 0 {
		t.Fatalf("CountBlockingWarnings(advisory) = %d, want 0", got)
	}

	mixed := append(slices.Clone(advisory), openspec.PlanPreflightWarning{
		Code: "ghost_path_typo",
		Part: "R1",
		Path: "missing.go",
	})
	if got := CountBlockingWarnings(mixed); got != 1 {
		t.Fatalf("CountBlockingWarnings(mixed) = %d, want 1", got)
	}
}

func assertSpecQualitySuggestion(t *testing.T, suggestion string) {
	t.Helper()
	for _, want := range []string{"наблюдаемый критерий приёмки", "контрольный случай", "Out-of-Scope"} {
		if !strings.Contains(suggestion, want) {
			t.Fatalf("suggestion %q missing required guidance %q", suggestion, want)
		}
	}
}
