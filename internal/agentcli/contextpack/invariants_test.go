package contextpack

import (
	"context"
	"slices"
	"strings"
	"testing"

	"vernier/internal/agentcli/deskclient"
	"vernier/internal/openspec"
)

func TestDomainInvariantHintsClassifiesAllDomainClasses(t *testing.T) {
	cases := []struct {
		name        string
		paths       []string
		wantClass   string
		wantSnippet string
	}{
		{"parsers_rag", []string{"internal/rag/chunker.go"}, "parsers", "UTF-8/BOM"},
		{"parsers_openspec", []string{"internal/openspec/tiers.go"}, "parsers", ">8 KiB"},
		{"parsers_research", []string{"internal/research/arxiv.go"}, "parsers", "4-символьные"},
		{"parsers_plan_draft", []string{"web/src/components/ui/plan-draft-block.tsx"}, "parsers", "однократное декодирование"},
		{"parsers_diff_patch", []string{"internal/gitcheck/diff_patch.go"}, "parsers", "пустой вход"},
		{"parsers_markdown", []string{"web/src/components/ui/markdown.tsx"}, "parsers", "эмодзи"},
		{"security_auth", []string{"internal/desk/auth/session.go"}, "security-perimeter", "min роли/TTL"},
		{"security_routes", []string{"internal/desk/routes/api.go"}, "security-perimeter", "fail-closed"},
		{"security_hook", []string{"internal/hook/policy.go"}, "security-perimeter", "env/sudo/subshell"},
		{"security_backup", []string{"internal/desk/backup.go"}, "security-perimeter", "мета-команд"},
		{"security_pgops", []string{"internal/desk/pgops/restore.go"}, "security-perimeter", "fail-closed"},
		{"security_testguard", []string{"internal/eval/testguard/guard.go"}, "security-perimeter", "кешей"},
		{"security_knowledge", []string{"internal/desk/knowledge/store.go"}, "security-perimeter", "видимости"},
		{"ui_sliding", []string{"web/src/features/sliding/deck.tsx"}, "ui-state-streaming", "A->B->A"},
		{"ui_inbox", []string{"web/src/features/inbox/thread.tsx"}, "ui-state-streaming", "черновика"},
		{"ui_coordinator", []string{"internal/coordinator/chief.go"}, "ui-state-streaming", "корреляция по ID"},
		{"ui_stream", []string{"internal/desk/stream/hub.go"}, "ui-state-streaming", "Переподключение"},
		{"ui_app_use_desk", []string{"web/src/app/use-desk-controls.ts"}, "ui-state-streaming", "цепочке"},
		{"concurrency_schedule", []string{"internal/schedule/planner.go"}, "concurrency-git", "singleflight"},
		{"concurrency_merge", []string{"internal/desk/merge/apply.go"}, "concurrency-git", "пустой diff"},
		{"concurrency_eval", []string{"internal/eval/runner.go"}, "concurrency-git", "[since, now]"},
		{"concurrency_factsheet", []string{"internal/desk/factsheet/build.go"}, "concurrency-git", "порядку входов"},
		{"concurrency_langast", []string{"internal/langast/index.go"}, "concurrency-git", "не-ASCII"},
		{"concurrency_observability", []string{"internal/desk/observability/metrics.go"}, "concurrency-git", "префиксов"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			hints := DomainInvariantHints(tc.paths)
			if len(hints) == 0 {
				t.Fatalf("expected invariant hints for %v, got none", tc.paths)
			}
			idx := slices.IndexFunc(hints, func(h DomainInvariantChecklist) bool { return h.Class == tc.wantClass })
			if idx < 0 {
				t.Fatalf("class %q not found in hints %+v", tc.wantClass, hints)
			}
			body := hints[idx].Body()
			if !strings.Contains(body, tc.wantSnippet) {
				t.Fatalf("class %q body missing %q:\n%s", tc.wantClass, tc.wantSnippet, body)
			}
		})
	}
}

func TestDomainInvariantHintsEmptyNonMatchingAndFalsePositives(t *testing.T) {
	for _, tc := range []struct {
		name  string
		paths []string
	}{
		{"nil", nil},
		{"empty", []string{}},
		{"whitespace_only", []string{"", "   ", "./", "/"}},
		{"unrelated_paths", []string{"README.md", "internal/agentcli/contextpack/context.go", "web/src/App.tsx", "internal/desk/api.go"}},
		{"segment_boundary_guard", []string{"internal/storage/repo.go", "internal/reval/check.go", "myapp/use-desk.ts", "internal/agentcli/contextpack/rag_cmd.go"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if hints := DomainInvariantHints(tc.paths); len(hints) != 0 {
				t.Fatalf("expected no hints for %v, got %+v", tc.paths, hints)
			}
		})
	}
}

func TestDomainInvariantHintsDeduplicationCapAndDeterministicOrder(t *testing.T) {
	dupHints := DomainInvariantHints([]string{
		"internal/rag/a.go",
		"./internal/rag/a.go",
		"Internal\\RAG\\a.go",
		"internal/rag/b.go",
		"internal/openspec/spec.go",
	})
	if len(dupHints) != 1 || dupHints[0].Class != "parsers" {
		t.Fatalf("expected single deduplicated parsers checklist, got %+v", dupHints)
	}

	basePaths := []string{
		"internal/eval/a.go",
		"internal/merge/b.go",
		"internal/schedule/c.go",
		"internal/desk/auth/d.go",
		"internal/desk/routes/e.go",
		"internal/rag/f.go",
		"web/src/features/sliding/g.tsx",
	}
	reversed := slices.Clone(basePaths)
	slices.Reverse(reversed)

	gotA := DomainInvariantHints(basePaths)
	gotB := DomainInvariantHints(reversed)
	if len(gotA) != 2 || len(gotB) != 2 {
		t.Fatalf("expected cap at 2 classes, got len(A)=%d len(B)=%d", len(gotA), len(gotB))
	}
	for i, want := range []string{"concurrency-git", "security-perimeter"} {
		if gotA[i].Class != want || gotB[i].Class != want {
			t.Fatalf("order mismatch at %d: A=%v B=%v want=%s", i, gotA, gotB, want)
		}
	}

	tieA := DomainInvariantHints([]string{"internal/eval/x.go", "internal/rag/y.go"})
	tieB := DomainInvariantHints([]string{"internal/rag/y.go", "internal/eval/x.go"})
	if len(tieA) != 2 || len(tieB) != 2 ||
		tieA[0].Class != "parsers" || tieA[1].Class != "concurrency-git" ||
		tieB[0].Class != "parsers" || tieB[1].Class != "concurrency-git" {
		t.Fatalf("tied classes not deterministic: A=%+v B=%+v", tieA, tieB)
	}

	tieA[0].Checks[0] = "mutated"
	if fresh := DomainInvariantHints([]string{"internal/rag/y.go"}); fresh[0].Checks[0] == "mutated" {
		t.Fatal("DomainInvariantHints exposed mutable internal slice")
	}
}

func makeInvariantTestFixture() (openspec.Library, *deskclient.Part, deskclient.Task, deskclient.Task) {
	specBody := "# rag-spec\n\nMandatory RAG specification.\n\n## Requirements\nPreserve UTF-8 boundaries."
	adrBody := "---\nstatus: accepted\n---\n# ADR-0026: RAG\n\nKeep retrieval deterministic."
	lib := openspec.Library{
		Architecture: openspec.Architecture{
			Components: []openspec.Component{
				{ID: "rag", Name: "RAG", Code: []string{"internal/rag"}, Capabilities: []string{"rag-spec"}},
			},
		},
		Specs: []openspec.SpecDocument{
			{Spec: openspec.Spec{Name: "rag-spec", Path: "openspec/specs/rag-spec/spec.md"}, Body: specBody},
		},
		ADRs: []openspec.DecisionDocument{
			{
				ADR:  openspec.ADR{ID: "ADR-0026", Title: "RAG", Path: "docs/adr/ADR-0026.md", Status: "accepted", Affects: []string{"rag"}},
				Body: adrBody,
			},
		},
		UsageSpecs: []openspec.UsageSpecDocument{
			{
				UsageSpec: openspec.UsageSpec{
					ID:         "rag-dep",
					Dependency: "example.com/rag",
					Title:      "RAG Usage",
					Path:       "openspec/usage/rag-dep.md",
					Components: []string{"rag"},
					Summary:    "RAG dependency notes",
					Source:     "repo",
				},
				Body: "# RAG Usage\n\n" + strings.Repeat("x", 10000),
			},
		},
	}
	focus := &deskclient.Part{
		Key:     "R1",
		Text:    "Update RAG chunking",
		Paths:   []string{"internal/rag/chunker.go"},
		Version: 1,
		State:   "missing",
	}
	planTask := deskclient.Task{
		ID: "t1015", Number: 1015, Kind: "work", State: "needs_plan", Plan: 1,
		Parts: []deskclient.Part{*focus},
	}
	implTask := deskclient.Task{
		ID: "t1015", Number: 1015, Kind: "work", State: "results_due", Plan: 1,
		Parts: []deskclient.Part{*focus},
	}
	return lib, focus, planTask, implTask
}

func TestContextMaterialsDomainInvariantsBudgetAndNonEviction(t *testing.T) {
	lib, focus, planTask, _ := makeInvariantTestFixture()
	c := deskclient.Client{}

	mat := ContextMaterialsWithOptions(c, context.Background(), deskclient.State{}, planTask, object{"next": "plan"}, object{}, &lib, "git:abc", "", nil, nil, MaterialsOptions{
		Tier:        openspec.TierAuto,
		BudgetBytes: openspec.DefaultMaterialBudgetBytes,
	})
	used, _ := mat["used_bytes"].(int)
	if used > openspec.DefaultMaterialBudgetBytes {
		t.Fatalf("used_bytes=%d exceeded default budget=%d", used, openspec.DefaultMaterialBudgetBytes)
	}
	if !hasItemKind(mat["items"], "spec") || !hasItemKind(mat["items"], "adr") || !hasItemKind(mat["items"], "invariants") {
		t.Fatalf("expected spec, adr, and invariants together, got %+v", mat["items"])
	}

	invBodyLen := len(DomainInvariantHints(focus.Paths)[0].Body())
	baseUsed := used - invBodyLen

	exactBudget := baseUsed + invBodyLen
	matExact := ContextMaterialsWithOptions(c, context.Background(), deskclient.State{}, planTask, object{"next": "plan"}, object{}, &lib, "git:abc", "", nil, nil, MaterialsOptions{
		Tier:        openspec.TierAuto,
		BudgetBytes: exactBudget,
	})
	if usedExact, _ := matExact["used_bytes"].(int); usedExact > exactBudget {
		t.Fatalf("exact budget exceeded: used=%d > budget=%d", usedExact, exactBudget)
	}
	if !hasItemKind(matExact["items"], "invariants") {
		t.Fatalf("expected invariants to fit at exact boundary budget=%d", exactBudget)
	}

	shortBudget := baseUsed + invBodyLen - 1
	matShort := ContextMaterialsWithOptions(c, context.Background(), deskclient.State{}, planTask, object{"next": "plan"}, object{}, &lib, "git:abc", "", nil, nil, MaterialsOptions{
		Tier:        openspec.TierAuto,
		BudgetBytes: shortBudget,
	})
	if usedShort, _ := matShort["used_bytes"].(int); usedShort > shortBudget {
		t.Fatalf("short budget exceeded: used=%d > budget=%d", usedShort, shortBudget)
	}
	if hasItemKind(matShort["items"], "invariants") {
		t.Fatalf("expected invariants to be omitted when rem < len(body): budget=%d used=%v", shortBudget, matShort["used_bytes"])
	}
	if !hasItemKind(matShort["items"], "spec") || !hasItemKind(matShort["items"], "adr") {
		t.Fatalf("mandatory spec/ADR must not be evicted under tight budget: %+v", matShort["items"])
	}
}

func TestContextMaterialsDomainInvariantsTiersAndNonMatchingPaths(t *testing.T) {
	lib, focus, _, implTask := makeInvariantTestFixture()
	c := deskclient.Client{}

	matImplTight := ContextMaterialsWithOptions(c, context.Background(), deskclient.State{}, implTask, object{"next": "start"}, object{}, &lib, "git:abc", "", focus, nil, MaterialsOptions{
		Tier:        openspec.TierL2,
		BudgetBytes: 1024,
	})
	if usedTight, _ := matImplTight["used_bytes"].(int); usedTight > 1024 {
		t.Fatalf("implementation L2 tight budget exceeded: used=%d > 1024", usedTight)
	}

	matL0 := ContextMaterialsWithOptions(c, context.Background(), deskclient.State{}, implTask, object{"next": "start"}, object{}, &lib, "git:abc", "", focus, nil, MaterialsOptions{
		Tier: openspec.TierL0,
	})
	if hasItemKind(matL0["items"], "invariants") {
		t.Fatalf("L0 index_only mode must not include invariants body: %+v", matL0["items"])
	}

	otherFocus := &deskclient.Part{Key: "R1", Text: "Touch generic file", Paths: []string{"pkg/probe/x.go"}, Version: 1, State: "missing"}
	otherTask := deskclient.Task{ID: "t1016", Number: 1016, Kind: "work", State: "results_due", Plan: 1, Parts: []deskclient.Part{*otherFocus}}
	matOther := ContextMaterialsWithOptions(c, context.Background(), deskclient.State{}, otherTask, object{"next": "start"}, object{}, nil, "", "", otherFocus, nil, MaterialsOptions{
		Tier: openspec.TierAuto,
	})
	if hasItemKind(matOther["items"], "invariants") {
		t.Fatalf("non-matching path must not inject invariants: %+v", matOther["items"])
	}
}

func hasItemKind(raw any, kind string) bool {
	items, _ := raw.([]object)
	for _, it := range items {
		if it["kind"] == kind {
			return true
		}
	}
	return false
}
