package openspec

import (
	"strings"
	"testing"
)

type earsRejectCase struct {
	name     string
	body     string
	wantRule string
	wantTerm string
}

var earsRejectCases = []earsRejectCase{
	{
		name: "russian vague term in requirement",
		body: `# demo
## ADDED Requirements
### Requirement: Быстрый ответ
Система SHALL работать быстро и надёжно при обработке запросов.
#### Scenario: Обычный запрос
- **WHEN** поступает HTTP-запрос
- **THEN** сервер возвращает HTTP 200
`,
		wantRule: "spec.ears-vague-term",
		wantTerm: "работать быстро",
	},
	{
		name: "russian open-ended list etc in THEN",
		body: `# demo
## ADDED Requirements
### Requirement: Формат ответа
Клиент SHALL возвращать поля ответа в JSON.
#### Scenario: Ответ содержит метаданные
- **WHEN** клиент читает карточку задачи
- **THEN** ответ включает поля id, title и т.д.
`,
		wantRule: "spec.ears-vague-term",
		wantTerm: "и т.д.",
	},
	{
		name: "english vague weasel phrase user-friendly",
		body: `# demo
## ADDED Requirements
### Requirement: UI ergonomics
The dashboard SHALL provide a user-friendly layout for reviewers.
#### Scenario: Opening inbox
- **WHEN** a reviewer opens the inbox
- **THEN** pending reviews are listed
`,
		wantRule: "spec.ears-vague-term",
		wantTerm: "user-friendly",
	},
	{
		name: "english TBD placeholder",
		body: `# demo
## ADDED Requirements
### Requirement: Export format
The exporter SHALL serialize records according to TBD schema.
#### Scenario: Export call
- **WHEN** the user runs export
- **THEN** a CSV file is written
`,
		wantRule: "spec.ears-vague-term",
		wantTerm: "TBD",
	},
	{
		name: "russian conditional weasel phrase as needed",
		body: `# demo
## ADDED Requirements
### Requirement: Обновление кэша
Сервер SHALL сбрасывать кэш при необходимости.
#### Scenario: Сброс кэша
- **WHEN** обновляется запись в базе
- **THEN** устаревший ключ удаляется из кэша
`,
		wantRule: "spec.ears-vague-term",
		wantTerm: "при необходимости",
	},
	{
		name: "placeholder empty THEN clause",
		body: `# demo
## ADDED Requirements
### Requirement: Проверка статуса
Сервер SHALL возвращать JSON-ответ состояния.
#### Scenario: Проверка
- **WHEN** вызывается GET /api/health
- **THEN** ...
`,
		wantRule: "spec.ears-empty-clause",
		wantTerm: "THEN",
	},
	{
		name: "trivial requirement without predicate",
		body: `# demo
## ADDED Requirements
### Requirement: Пустое требование
Система SHALL
#### Scenario: Базовый запуск
- **WHEN** запускается процесс сервера
- **THEN** порт 8791 открывается на 127.0.0.1
`,
		wantRule: "spec.ears-trivial-requirement",
	},
}

func TestLintFileEARSRejectsVagueAndUntestableFormulations(t *testing.T) {
	for _, tc := range earsRejectCases {
		t.Run(tc.name, func(t *testing.T) {
			f := File{Path: "openspec/specs/demo/spec.md", Body: tc.body}
			rep := LintFileEARS(f)
			if rep.OK || rep.Errors == 0 {
				t.Fatalf("expected EARS error for %q, got %+v", tc.name, rep)
			}
			found := false
			for _, issue := range rep.Issues {
				if issue.Severity == EARSSeverityError && issue.RuleID == tc.wantRule {
					if tc.wantTerm == "" || strings.EqualFold(issue.Term, tc.wantTerm) {
						found = true
						break
					}
				}
			}
			if !found {
				t.Fatalf("expected issue rule=%s term=%q, got %+v", tc.wantRule, tc.wantTerm, rep.Issues)
			}

			// Verify spec validate / requirements() rejects the spec with structured Remediation.
			_, err := requirements(f, true, nil)
			if err == nil {
				t.Fatalf("expected requirements() to reject %q", tc.name)
			}
			rem, ok := ExtractRemediation(err)
			if !ok {
				t.Fatalf("expected structured Remediation in error %v", err)
			}
			if rem.RuleID != tc.wantRule {
				t.Fatalf("expected remediation rule_id=%s, got %+v", tc.wantRule, rem)
			}
			specRem := RemediationForSpecValidate("demo-change", err)
			if specRem.RuleID != tc.wantRule {
				t.Fatalf("RemediationForSpecValidate lost EARS rule_id: %+v", specRem)
			}
		})
	}
}

func TestLintFileEARSAllowsMeasurableBoundsAndInlineCode(t *testing.T) {
	body := `# demo
## ADDED Requirements

### Requirement: SLA времени ответа и имена флагов
Сервер SHALL respond fast за <= 200ms для fast-forward слияния, флага ` + "`--fast`" + ` и не принимать ` + "`TODO`" + ` как статус.

#### Scenario: Ответ в пределах SLA
- **WHEN** клиент вызывает ` + "`GET /api/state`" + ` с флагом ` + "`--fast`" + `
- **THEN** сервер возвращает HTTP 200 за <= 200ms с полем ` + "`status`" + `
`
	f := File{Path: "openspec/specs/demo/spec.md", Body: body}
	rep := LintFileEARS(f)
	if !rep.OK || rep.Errors != 0 {
		t.Fatalf("expected measurable SLA and inline code to pass EARS lint, got %+v", rep)
	}
	if _, err := requirements(f, true, nil); err != nil {
		t.Fatalf("requirements() unexpectedly rejected measurable spec: %v", err)
	}
}

func TestLintFileEARSAdvisoryWarningsAndPatternClassification(t *testing.T) {
	body := `# demo
## Requirements

### Requirement: Составное требование
WHEN приходит событие, сервер SHALL записать аудит, SHALL обновить счётчик и SHALL отправить уведомление.

#### Scenario: Нечёткий THEN
- **WHEN** приходит событие
- **THEN** уведомление возможно отправлено клиенту
`
	rep := LintFileEARS(File{Path: "openspec/specs/demo/spec.md", Body: body})
	if !rep.OK || rep.Errors != 0 {
		t.Fatalf("advisory warnings must not fail EARS lint: %+v", rep)
	}
	if rep.Warnings < 2 {
		t.Fatalf("expected compound-requirement and weak-modal warnings, got %+v", rep)
	}

	if got := ClassifyEARSPattern("WHEN a request arrives, server SHALL return 200"); got != EARSPatternEventDriven {
		t.Fatalf("expected event-driven, got %s", got)
	}
	if got := ClassifyEARSPattern("WHILE locked, worker SHALL NOT mutate main"); got != EARSPatternUnwanted {
		t.Fatalf("expected unwanted-behavior for SHALL NOT, got %s", got)
	}
	if got := ClassifyEARSPattern("WHILE running, worker SHALL keep lock"); got != EARSPatternStateDriven {
		t.Fatalf("expected state-driven, got %s", got)
	}
	if got := ClassifyEARSPattern("WHERE search is enabled, desk SHALL index chunks"); got != EARSPatternOptional {
		t.Fatalf("expected optional-feature, got %s", got)
	}
	if got := ClassifyEARSPattern("Desk SHALL validate every commit SHA"); got != EARSPatternUbiquitous {
		t.Fatalf("expected ubiquitous, got %s", got)
	}
}

func TestLintCatalogEARSCurrentRepository(t *testing.T) {
	rep, err := LintCatalogEARS("../..")
	if err != nil {
		t.Fatalf("LintCatalogEARS failed: %v", err)
	}
	if !rep.OK || rep.Errors != 0 {
		t.Fatalf("current repository specs must pass EARS verifiability lint without errors: %+v", rep.Issues)
	}
	if rep.Checked == 0 {
		t.Fatal("expected LintCatalogEARS to check existing requirements")
	}
}
