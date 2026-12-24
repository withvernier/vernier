package coord_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"vernier/internal/coordinator"
	"vernier/internal/desk/coord"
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

	budgets := coord.CollectPromptFileBudgets(wt, allowed)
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

	pkgs := coord.CollectPromptGoPackages(wt, allowed)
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

	comps := coord.CollectPromptComponentBoundaries(wt, []string{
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

	partCtx := coord.ExtractPromptPartContext(rawState, "task-uuid-1", "R2")
	if partCtx.DeskRev != 2739 {
		t.Fatalf("deskRev = %d, want 2739", partCtx.DeskRev)
	}
	if !strings.Contains(partCtx.Criterion, "Обогатить Turn-1 Dispatch Prompt") {
		t.Fatalf("unexpected criterion: %q", partCtx.Criterion)
	}
	if len(partCtx.DiffComments) != 1 || partCtx.DiffComments[0].LineNumber != 95 {
		t.Fatalf("unexpected diffComments: %+v", partCtx.DiffComments)
	}

	prompt, err := coordinator.BuildDispatchPrompt(coordinator.PromptInput{
		TaskKey:        "VRN-404",
		PartKey:        "R2",
		PlanVersion:    1,
		WorkRunID:      466,
		DeskRev:        partCtx.DeskRev,
		Criterion:      partCtx.Criterion,
		ReturnReason:   partCtx.ReturnReason,
		DiffComments:   partCtx.DiffComments,
		AllowedPaths:   []string{"internal/coordinator/prompt.go", "internal/desk/coordinator_prompt_enrich.go"},
		FileBudgets:    []coordinator.FileLineBudget{{Path: "internal/coordinator/prompt.go", Lines: 294, MaxFile: 600, MaxFunc: 120}},
		Components:     []coordinator.ComponentBoundary{{ID: "coordinator", Container: "server", AllowedOutgoing: []string{"coordinator -> executor"}}},
		GoPackages:     []string{"./internal/coordinator", "./internal/desk"},
		RequiredChecks: partCtx.RequiredChecks,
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
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("prompt missing %q:\n%s", want, prompt)
		}
	}

	const wantSubmit = `NEXT=$(vrn agent next VRN-404) && ` +
		`REV=$(printf '%s' "$NEXT" | jq -er '.rev | select(type == "number" and . > 0)') && ` +
		`printf '%s' "$EV" | vrn agent submit VRN-404 -rev "$REV" -part R2 -run 466 -sha "$(git rev-parse HEAD)" -evidence - -body <SUMMARY>`
	if !slices.Contains(strings.Split(prompt, "\n"), "   "+wantSubmit) {
		t.Fatalf("prompt missing fresh-revision submit command %q:\n%s", wantSubmit, prompt)
	}
	for _, staleRevArg := range []string{`-rev 2739`, `-rev "2739"`, `-rev '2739'`} {
		if strings.Contains(prompt, staleRevArg) {
			t.Fatalf("prompt uses the context revision as a command argument %q:\n%s", staleRevArg, prompt)
		}
	}
}
