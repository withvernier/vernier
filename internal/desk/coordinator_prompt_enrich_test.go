package desk

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
)

func TestCollectPromptFileBudgetsAndGoPackages(t *testing.T) {
	t.Parallel()
	wt := t.TempDir()
	writeTestFile := func(rel, content string) {
		t.Helper()
		full := filepath.Join(wt, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	writeTestFile("internal/coordinator/prompt.go", "package coordinator\n"+strings.Repeat("// line\n", 41))
	writeTestFile("internal/desk/tight.go", "package desk\n"+strings.Repeat("// line\n", 574))

	allowed := []string{
		"internal/coordinator/prompt.go",
		"internal/desk/tight.go",
		"internal/desk/new_helper.go",
		"../escape.go",
	}

	budgets := collectPromptFileBudgets(wt, allowed)
	if len(budgets) != 3 {
		t.Fatalf("expected 3 file budgets, got %d: %+v", len(budgets), budgets)
	}
	if budgets[0].Path != "internal/coordinator/prompt.go" || budgets[0].Lines != 42 || budgets[0].New || budgets[0].MaxFile != 600 || budgets[0].MaxFunc != 120 {
		t.Fatalf("unexpected budget[0]: %+v", budgets[0])
	}
	if budgets[1].Path != "internal/desk/tight.go" || budgets[1].Lines != 575 || budgets[1].New {
		t.Fatalf("unexpected budget[1]: %+v", budgets[1])
	}
	if budgets[2].Path != "internal/desk/new_helper.go" || !budgets[2].New || budgets[2].Lines != 0 {
		t.Fatalf("unexpected budget[2]: %+v", budgets[2])
	}

	pkgs := collectPromptGoPackages(wt, allowed)
	wantPkgs := []string{"./internal/coordinator", "./internal/desk"}
	if !slices.Equal(pkgs, wantPkgs) {
		t.Fatalf("collectPromptGoPackages = %v, want %v", pkgs, wantPkgs)
	}
}

func TestCollectPromptComponentBoundaries(t *testing.T) {
	t.Parallel()
	wt := t.TempDir()
	archYAML := strings.TrimSpace(`
system: {id: vernier, name: Vernier}
external:
  - {id: executor, name: Агент}
containers:
  - {id: server, name: Сервер}
  - {id: cli, name: CLI}
components:
  - id: coordinator
    name: Движок Координатора
    container: server
    code: [internal/coordinator]
  - id: desk
    name: HTTP и обработка команд
    container: server
    code: [internal/desk]
  - id: spec-catalog
    name: OpenSpec
    container: cli
    code: [internal/openspec]
relations:
  - {from: desk, to: coordinator, label: Вызывает раннер}
  - {from: desk, to: spec-catalog, label: Проверяет каталог}
  - {from: coordinator, to: executor, label: Запускает CLI-воркеров}
`) + "\n"
	archPath := filepath.Join(wt, "openspec", "architecture.yaml")
	if err := os.MkdirAll(filepath.Dir(archPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(archPath, []byte(archYAML), 0o644); err != nil {
		t.Fatal(err)
	}

	comps := collectPromptComponentBoundaries(wt, []string{
		"internal/coordinator/prompt.go",
		"internal/desk/coordinator_prompt_enrich.go",
	})
	if len(comps) != 2 {
		t.Fatalf("expected 2 component boundaries, got %d: %+v", len(comps), comps)
	}
	if comps[0].ID != "coordinator" || !slices.Equal(comps[0].AllowedOutgoing, []string{"coordinator -> executor"}) {
		t.Fatalf("unexpected component[0]: %+v", comps[0])
	}
	if comps[1].ID != "desk" || !slices.Equal(comps[1].AllowedOutgoing, []string{"desk -> coordinator", "desk -> spec-catalog"}) {
		t.Fatalf("unexpected component[1]: %+v", comps[1])
	}
}

func TestExtractPromptPartContextAndBuildDispatchPrompt(t *testing.T) {
	t.Parallel()
	rawState := json.RawMessage(`{
		"rev": 2739,
		"tasks": [
			{
				"id": "task-uuid-1",
				"parts": [
					{
						"key": "R2",
						"text": "Обогатить Turn-1 Dispatch Prompt реальным критерием и таблицей строк",
						"required_checks": ["BuildDispatchPrompt содержит реальный критерий и без плейсхолдеров"],
						"reason": "Убрать плейсхолдеры <PKG> и <REQUIRED_CHECK>",
						"diff_comments": [
							{
								"file_path": "internal/coordinator/prompt.go",
								"line_number": 95,
								"commit_sha": "e6fe8741818a9bba",
								"body": "Подставлять реальные Go-пакеты",
								"author": "Вы"
							}
						]
					}
				]
			}
		]
	}`)

	partCtx := extractPromptPartContext(rawState, "task-uuid-1", "R2")
	if partCtx.deskRev != 2739 {
		t.Fatalf("deskRev = %d, want 2739", partCtx.deskRev)
	}
	if !strings.Contains(partCtx.criterion, "Обогатить Turn-1 Dispatch Prompt") {
		t.Fatalf("unexpected criterion: %q", partCtx.criterion)
	}
	if len(partCtx.diffComments) != 1 || partCtx.diffComments[0].LineNumber != 95 {
		t.Fatalf("unexpected diffComments: %+v", partCtx.diffComments)
	}

	prompt, err := coordinator.BuildDispatchPrompt(coordinator.PromptInput{
		TaskKey:        "VRN-404",
		PartKey:        "R2",
		PlanVersion:    1,
		WorkRunID:      466,
		DeskRev:        partCtx.deskRev,
		Criterion:      partCtx.criterion,
		ReturnReason:   partCtx.returnReason,
		DiffComments:   partCtx.diffComments,
		AllowedPaths:   []string{"internal/coordinator/prompt.go", "internal/desk/coordinator_prompt_enrich.go"},
		FileBudgets:    []coordinator.FileLineBudget{{Path: "internal/coordinator/prompt.go", Lines: 294, MaxFile: 600, MaxFunc: 120}},
		Components:     []coordinator.ComponentBoundary{{ID: "coordinator", Container: "server", AllowedOutgoing: []string{"coordinator -> executor"}}},
		GoPackages:     []string{"./internal/coordinator", "./internal/desk"},
		RequiredChecks: partCtx.requiredChecks,
	})
	if err != nil {
		t.Fatalf("BuildDispatchPrompt: %v", err)
	}
	for _, want := range []string{
		"Desk Rev: 2739",
		"Обогатить Turn-1 Dispatch Prompt реальным критерием и таблицей строк",
		"internal/coordinator/prompt.go:95 [e6fe874] (Вы): Подставлять реальные Go-пакеты",
		"| internal/coordinator/prompt.go | 294 | 306 remaining (of 600) |",
		"coordinator (server)",
		"Allowed outgoing: coordinator -> executor",
		"go test -race ./internal/coordinator ./internal/desk",
		"vrn agent evaluate -ref HEAD -scenario 'BuildDispatchPrompt содержит реальный критерий и без плейсхолдеров'",
		"vrn agent submit VRN-404 -rev 2739 -part R2 -run 466",
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("prompt missing %q:\n%s", want, prompt)
		}
	}
}

func TestSupervisorBuildPromptAndResumePromptEnrichedEndToEnd(t *testing.T) {
	f, sup, _ := newSupervisorFixture(t)
	repoDir := f.app.repos[f.app.project].Path
	archYAML := strings.TrimSpace(`
system: {id: vernier, name: Vernier}
containers:
  - {id: server, name: Сервер}
components:
  - id: desk
    name: HTTP и обработка команд
    container: server
    code: [pkg]
  - id: model
    name: Данные
    container: server
    code: [sql]
relations:
  - {from: desk, to: model, label: Читает состояние}
`) + "\n"
	archPath := filepath.Join(repoDir, "openspec", "architecture.yaml")
	if err := os.MkdirAll(filepath.Dir(archPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(archPath, []byte(archYAML), 0o644); err != nil {
		t.Fatal(err)
	}

	taskID := createEnrichApprovedTask(t, f, "Enriched prompt task", []Criteria{{
		Text:           "Реальный критерий части R1 для Turn-1 промпта",
		Paths:          []string{"pkg/a.go", "pkg/new_part.go"},
		RequiredChecks: []string{"Реальная проверка R1 проходит без плейсхолдеров"},
	}})
	taskKey := "VRN-1"

	q := dbgen.New(f.app.db)
	d := CoordinatorDispatch{
		TaskID:      taskID,
		TaskKey:     taskKey,
		TaskTitle:   "Enriched prompt task",
		PartKey:     "R1",
		PlanVersion: 1,
		Paths:       []string{"pkg/a.go", "pkg/new_part.go"},
	}

	prompt, err := sup.buildPrompt(t.Context(), q, d, taskID, 99, "codex-r1", repoDir, "coord/r1", "main")
	if err != nil {
		t.Fatalf("buildPrompt: %v", err)
	}
	for _, want := range []string{
		"Part criterion:",
		"Реальный критерий части R1 для Turn-1 промпта",
		"| File | Lines | Budget (600/120) |",
		"| pkg/a.go | 1 | 599 remaining (of 600) |",
		"| pkg/new_part.go | new | 600 remaining (of 600) |",
		"desk (server) — HTTP и обработка команд",
		"Allowed outgoing: desk -> model",
		"go test -race ./pkg && vrn agent arch check -reflexion -strict && vrn agent arch check -erosion -base main && vrn agent test-guard -worktree",
		`EV=$(vrn agent evaluate -ref HEAD -scenario 'Реальная проверка R1 проходит без плейсхолдеров' -cmd 'go test -race ./pkg' | jq -c '[.scenario_evidence]')`,
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("buildPrompt missing %q:\n%s", want, prompt)
		}
	}
	for _, forbidden := range []string{"<PKG>", "<REQUIRED_CHECK>", "<REV>"} {
		if strings.Contains(prompt, forbidden) {
			t.Fatalf("buildPrompt must not contain %q:\n%s", forbidden, prompt)
		}
	}

	resumePrompt, err := sup.buildResumePrompt(t.Context(), q, d, d, taskID, 100, "codex-r1", repoDir, "coord/r1", "main", " M pkg/a.go", "finish", true)
	if err != nil {
		t.Fatalf("buildResumePrompt: %v", err)
	}
	for _, want := range []string{
		"Resume Task:",
		"| pkg/a.go | 1 | 599 remaining (of 600) |",
		"go test -race ./pkg && vrn agent arch check -reflexion -strict && vrn agent arch check -erosion -base main && vrn agent test-guard -worktree",
		`EV=$(vrn agent evaluate -ref HEAD -scenario 'Реальная проверка R1 проходит без плейсхолдеров' -cmd 'go test -race ./pkg' | jq -c '[.scenario_evidence]')`,
	} {
		if !strings.Contains(resumePrompt, want) {
			t.Fatalf("buildResumePrompt missing %q:\n%s", want, resumePrompt)
		}
	}
	for _, forbidden := range []string{"<PKG>", "<REQUIRED_CHECK>", "<REV>"} {
		if strings.Contains(resumePrompt, forbidden) {
			t.Fatalf("buildResumePrompt must not contain %q:\n%s", forbidden, resumePrompt)
		}
	}
}

func createEnrichApprovedTask(t *testing.T, f *coordTestFixture, title string, rows []Criteria) string {
	t.Helper()
	rec := f.doOperator(t, http.MethodPost, "/api/action", Command{
		Action: "create", Title: title, Body: "task body", Repo: f.app.project, Rev: f.currentRev(t),
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("create task = %d %s", rec.Code, rec.Body.String())
	}
	var created actionResult
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	planRec := f.doOperator(t, http.MethodPost, "/api/action", Command{
		Action: "plan", Task: created.Task, Rows: rows, Rev: f.currentRev(t),
	})
	if planRec.Code != http.StatusOK {
		t.Fatalf("plan task = %d %s", planRec.Code, planRec.Body.String())
	}
	var planned actionResult
	if err := json.Unmarshal(planRec.Body.Bytes(), &planned); err != nil {
		t.Fatal(err)
	}
	appRec := f.doOperator(t, http.MethodPost, "/api/action", Command{
		Action: "approve", ID: planned.Request, Rev: f.currentRev(t),
	})
	if appRec.Code != http.StatusOK {
		t.Fatalf("approve plan = %d %s", appRec.Code, appRec.Body.String())
	}
	return created.Task
}
