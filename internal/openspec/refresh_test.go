package openspec

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func verifySpecTestReferences(t *testing.T, root string, specPaths []string) int {
	t.Helper()
	if len(specPaths) == 0 {
		t.Fatal("no spec paths to verify")
	}
	fileCache := map[string]string{}
	checked := 0
	for _, specRel := range specPaths {
		data, err := os.ReadFile(filepath.Join(root, specRel))
		if err != nil {
			t.Fatalf("read spec %s: %v", specRel, err)
		}
		for _, line := range strings.Split(string(data), "\n") {
			if !strings.HasPrefix(line, "- Test: ") {
				continue
			}
			ref := strings.Trim(strings.TrimPrefix(line, "- Test: "), "`")
			path, symbol, ok := strings.Cut(ref, "#")
			if !ok {
				continue
			}
			checked++
			content, cached := fileCache[path]
			if !cached {
				raw, err := os.ReadFile(filepath.Join(root, path))
				if err != nil {
					t.Errorf("%s: missing test file %s (%s)", specRel, path, ref)
					fileCache[path] = ""
					continue
				}
				content = string(raw)
				fileCache[path] = content
			}
			if content == "" || !strings.Contains(content, symbol) {
				t.Errorf("%s: missing test symbol %s", specRel, ref)
			}
		}
	}
	if checked == 0 {
		t.Fatal("expected at least one - Test: reference")
	}
	return checked
}

func assertLiveRequirementGapVisibility(t *testing.T, root, specRel, reqTitle string) {
	t.Helper()
	archRaw, err := os.ReadFile(filepath.Join(root, manifest))
	if err != nil {
		t.Fatal(err)
	}
	specRaw, err := os.ReadFile(filepath.Join(root, specRel))
	if err != nil {
		t.Fatal(err)
	}
	specText := string(specRaw)
	blocks := requirementBlocks(specText)
	reqBody, ok := blocks[reqTitle]
	if !ok {
		t.Fatalf("%s: missing requirement %q", specRel, reqTitle)
	}
	capName := filepath.Base(filepath.Dir(specRel))
	bundle := Bundle{
		Change: "synthetic-" + capName,
		Files: []File{
			{Path: manifest, Body: string(archRaw)},
			{Path: "openspec/changes/synthetic-" + capName + "/specs/" + capName + "/spec.md", Body: "## MODIFIED Requirements\n### Requirement: " + reqTitle + "\n" + reqBody + "\n"},
		},
	}
	files := map[string]string{manifest: string(archRaw), specRel: specText}
	gaps, err := KnowledgeGaps(bundle, files)
	if err != nil || len(gaps) > 0 {
		t.Fatalf("unexpected gaps for %q in %s: %v (err=%v)", reqTitle, specRel, gaps, err)
	}
	files[specRel] = strings.Replace(specText, "### Requirement: "+reqTitle, "### Requirement: Другой заголовок", 1)
	gaps, err = KnowledgeGaps(bundle, files)
	if err != nil || !strings.Contains(strings.Join(gaps, "\n"), "Добавить «"+reqTitle+"»") {
		t.Fatalf("expected missing requirement gap for %q, got gaps=%v err=%v", reqTitle, gaps, err)
	}
}

func TestKnowledgeGaps(t *testing.T) {
	const req = "### Requirement: Export\nSystem SHALL export CSV.\n#### Scenario: Example\n- **WHEN** asked\n- **THEN** export\n"
	const arch = "components:\n  - {id: desk, capabilities: [mail]}\nrelations:\n  - {from: desk, to: db, label: writes}\n"
	const spec = "openspec/specs/mail/spec.md"
	const test = "- Test: example.go#TestExport\n"
	b := Bundle{Change: "add-export", Files: []File{
		{Path: manifest, Body: arch},
		{Path: "docs/adr/ADR-0001-export.md", Body: "---\nstatus: proposed\naffects_c4: [desk]\ncapabilities: [mail]\n---\n# ADR-0001: Export\n"},
		{Path: "openspec/changes/add-export/specs/mail/spec.md", Body: "## MODIFIED Requirements\n" + req},
	}}
	files := map[string]string{manifest: arch, spec: "## Requirements\n" + req + test}
	check := func(expected, omitted []string) {
		t.Helper()
		gaps, err := KnowledgeGaps(b, files)
		if err != nil {
			t.Fatal(err)
		}
		text := strings.Join(gaps, "\n")
		if len(expected) == 0 && text != "" {
			t.Fatal(text)
		}
		for _, s := range expected {
			if !strings.Contains(text, s) {
				t.Fatal(s, text)
			}
		}
		for _, s := range omitted {
			if strings.Contains(text, s) {
				t.Fatal(s, text)
			}
		}
	}
	check(nil, nil)
	files[spec] = strings.Replace(files[spec], "CSV", "Excel", 1)
	check([]string{"Сверить редакцию", "Excel", "CSV", "ADR-0001", "desk"}, []string{"Проверить связь", "- Test:"})
	files[spec] = "## Requirements\n" + req + test
	files[manifest] = "components:\n  - {id: desk, capabilities: [mail]}\n"
	check([]string{"desk -> db"}, []string{"Добавить", "Сверить редакцию", "desk с mail"})
	files[manifest] = arch
	b.Files[2].Body += strings.Replace(req, "Export", "Another", 1)
	check([]string{"Добавить «Another»", spec}, []string{"«Export»", "Проверить связь"})
	files[spec] = "invalid"
	if _, err := KnowledgeGaps(b, files); err == nil {
		t.Fatal("broken baseline treated as missing")
	}
}

func TestGuideWarnings(t *testing.T) {
	files := map[string]string{
		"docs/diagrams/atlas.html":      "<p>В Next реализовано сравнение без записи</p>",
		"docs/diagrams/03-execution.md": "Строка 1\nАтомарная передача прав другому исполнителю на схеме 14 пока проектируется.",
	}
	if warnings := GuideWarnings(files, []string{"add-export"}); len(warnings) != 1 || !strings.Contains(warnings[0], "atlas.html") {
		t.Fatal(warnings)
	}
	files["docs/diagrams/atlas.html"] = "Режим сравнения работает без записи"
	if warnings := GuideWarnings(files, []string{"consult-vs-handoff-run"}); len(warnings) != 1 || !strings.Contains(warnings[0], "строка 2") {
		t.Fatal(warnings)
	}
}

func TestLiveSpecsTestReferencesExist(t *testing.T) {
	root := filepath.Join("..", "..")
	matches, err := filepath.Glob(filepath.Join(root, "openspec/specs", "*", "spec.md"))
	if err != nil {
		t.Fatal(err)
	}
	specPaths := make([]string, 0, len(matches))
	for _, m := range matches {
		rel, err := filepath.Rel(root, m)
		if err != nil {
			t.Fatal(err)
		}
		specPaths = append(specPaths, filepath.ToSlash(rel))
	}
	verifySpecTestReferences(t, root, specPaths)
}

func TestPromotedKnowledgeGaps(t *testing.T) {
	root := filepath.Join("..", "..")
	const spec = "openspec/specs/spec-governance/spec.md"
	assertLiveRequirementGapVisibility(t, root, spec, "Сверка обновления знаний перед включением")
	assertLiveRequirementGapVisibility(t, root, spec, "Связь принятых изменений Почты с проверками")
}

func TestPromotedKnowledgeRegistry(t *testing.T) {
	docs := filepath.Join("..", "..", "docs")
	body, err := os.ReadFile(filepath.Join(docs, "knowledge-reconciliation.md"))
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	link := regexp.MustCompile(`\[([^]]+)\]\(([^)]+)\)`)
	for _, line := range strings.Split(string(body), "\n") {
		if !strings.HasPrefix(line, "| VRN-") && !strings.HasPrefix(line, "| CTX-") {
			continue
		}
		links := link.FindAllStringSubmatch(line, -1)
		if len(links) < 2 || seen[links[0][1]] {
			t.Fatal(line)
		}
		seen[links[0][1]] = true
		for _, l := range links {
			if _, err := os.Stat(filepath.Join(docs, l[2])); err != nil {
				t.Fatal(err)
			}
		}
	}
	if len(seen) < 90 {
		t.Fatal(len(seen))
	}
	for _, evidence := range []string{"-240", "-219", "-238", "#day", "до проверки релизной среды"} {
		if !strings.Contains(string(body), evidence) {
			t.Fatal(evidence)
		}
	}
}

func TestIntegratedMailKnowledge(t *testing.T) {
	root := filepath.Join("..", "..")
	raw, err := os.ReadFile(filepath.Join(root, manifest))
	if err != nil {
		t.Fatal(err)
	}
	var arch Architecture
	if err := decode(string(raw), &arch); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, relation := range arch.Relations {
		if relation.From == "desk" && relation.To == "eval" {
			found = true
		}
	}
	if !found {
		t.Fatal("missing desk to eval relation")
	}
	verifySpecTestReferences(t, root, []string{
		"openspec/specs/mail/spec.md",
		"openspec/specs/work-review/spec.md",
		"openspec/specs/worktree-git/spec.md",
		"openspec/specs/spec-governance/spec.md",
	})
}

func TestBrowserAndBackgroundKnowledge(t *testing.T) {
	root := filepath.Join("..", "..")
	verifySpecTestReferences(t, root, []string{
		"openspec/specs/mail/spec.md",
		"openspec/specs/work-review/spec.md",
		"openspec/specs/worktree-git/spec.md",
		"openspec/specs/spec-governance/spec.md",
	})
	for path, tokens := range map[string][]string{
		"e2e/mail.spec.ts":          {"responsive boundaries", "discussion R2 and back", "AxeBuilder"},
		"scripts/check-ui-build.sh": {"vite build --outDir", "index.html app.js style.css", "compare_dirs"},
	} {
		raw, err := os.ReadFile(filepath.Join(root, path))
		if err != nil {
			t.Fatalf("missing verification script %s: %v", path, err)
		}
		for _, tok := range tokens {
			if !strings.Contains(string(raw), tok) {
				t.Errorf("%s missing expected check %q", path, tok)
			}
		}
	}
	assertLiveRequirementGapVisibility(
		t,
		root,
		"openspec/specs/worktree-git/spec.md",
		"Выполнять долгую проверку слияния независимо от HTTP-соединения",
	)
}

func TestSearchAndHybridKnowledge(t *testing.T) {
	root := filepath.Join("..", "..")
	verifySpecTestReferences(t, root, []string{
		"openspec/specs/context-sources/spec.md",
		"openspec/specs/spec-governance/spec.md",
	})
	assertLiveRequirementGapVisibility(
		t,
		root,
		"openspec/specs/context-sources/spec.md",
		"Встроенный локальный гибридный поиск в PostgreSQL 17",
	)
}
