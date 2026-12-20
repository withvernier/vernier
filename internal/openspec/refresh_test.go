package openspec

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

func loadChangeOrArchived(dir, name string) (Bundle, error) {
	if b, err := Change(dir, name, ""); err == nil {
		return b, nil
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return Bundle{}, err
	}
	defer root.Close()
	archPrefix := archiveRootRel + "/" + name + "/"
	livePrefix := "openspec/changes/" + name + "/"
	pfile, err := read(root, archPrefix+"proposal.md")
	if err != nil {
		return Bundle{}, err
	}
	var p proposal
	if _, err = front(pfile.Body, &p); err != nil {
		return Bundle{}, err
	}
	pfile.Path = livePrefix + "proposal.md"
	for _, file := range []string{"design.md", "tasks.md"} {
		if _, err := read(root, archPrefix+file); err != nil {
			return Bundle{}, err
		}
	}
	m, err := read(root, manifest)
	if err != nil {
		return Bundle{}, err
	}
	b := Bundle{Change: name, Files: []File{pfile, m}}
	dirs, err := entries(root, archPrefix+"specs")
	if err != nil {
		return Bundle{}, err
	}
	for _, d := range dirs {
		if strings.HasPrefix(d.Name(), ".") || !d.IsDir() || !slug.MatchString(d.Name()) {
			continue
		}
		f, err := read(root, archPrefix+"specs/"+d.Name()+"/spec.md")
		if err != nil {
			return Bundle{}, err
		}
		f.Path = livePrefix + "specs/" + d.Name() + "/spec.md"
		b.Files = append(b.Files, f)
	}
	adrFiles, err := entries(root, "docs/adr")
	if err != nil {
		return Bundle{}, err
	}
	for _, d := range adrFiles {
		if strings.HasPrefix(d.Name(), ".") {
			continue
		}
		filename := "docs/adr/" + d.Name()
		if match := decisionPath.FindStringSubmatch(filename); match != nil && slices.Contains(p.ADRs, match[1]) {
			f, err := read(root, filename)
			if err != nil {
				return Bundle{}, err
			}
			b.Files = append(b.Files, f)
		}
	}
	slices.SortFunc(b.Files, func(a, b File) int { return strings.Compare(a.Path, b.Path) })
	return b, b.Validate(p.Task)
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

func TestPromotedKnowledgeGaps(t *testing.T) {
	root := filepath.Join("..", "..")
	const spec = "openspec/specs/spec-governance/spec.md"
	files := map[string]string{}
	for _, p := range []string{manifest, spec} {
		data, err := os.ReadFile(filepath.Join(root, p))
		if err != nil {
			t.Fatal(err)
		}
		files[p] = string(data)
	}
	for _, slug := range []string{"reconcile-merged-knowledge", "verify-promoted-knowledge"} {
		b, err := loadChangeOrArchived(root, slug)
		if err != nil {
			t.Fatal(err)
		}
		gaps, err := KnowledgeGaps(b, files)
		if err != nil || len(gaps) > 0 {
			t.Fatalf("%s: %v %v", slug, gaps, err)
		}
		for _, f := range b.Files {
			if !strings.HasSuffix(f.Path, "/spec.md") {
				continue
			}
			for name := range requirementBlocks(f.Body) {
				original := files[spec]
				before, rest, found := strings.Cut(original, "### Requirement: "+name)
				if !found {
					t.Fatal(name)
				}
				_, after, next := strings.Cut(rest, "\n### Requirement: ")
				files[spec] = before
				if next {
					files[spec] += "### Requirement: " + after
				}
				gaps, err = KnowledgeGaps(b, files)
				files[spec] = original
				if err != nil || !strings.Contains(strings.Join(gaps, "\n"), "Добавить «"+name+"»") {
					t.Fatalf("%s: %v %v", name, gaps, err)
				}
			}
		}
	}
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
	files := map[string]string{}
	for _, p := range []string{manifest, "openspec/specs/mail/spec.md", "openspec/specs/work-review/spec.md", "openspec/specs/worktree-git/spec.md", "openspec/specs/spec-governance/spec.md"} {
		body, err := os.ReadFile(filepath.Join(root, p))
		if err != nil {
			t.Fatal(err)
		}
		files[p] = string(body)
	}
	var arch Architecture
	if err := decode(files[manifest], &arch); err != nil {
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
	for _, slug := range []string{"return-from-criterion-thread", "measure-result-diff", "check-integration-tree", "trace-integrated-mail-checks"} {
		t.Run(slug, func(t *testing.T) {
			b, err := loadChangeOrArchived(root, slug)
			if err != nil {
				t.Fatal(err)
			}
			gaps, err := KnowledgeGaps(b, files)
			if err != nil || len(gaps) > 0 {
				t.Fatal(gaps, err)
			}
			for _, f := range b.Files {
				if !strings.HasSuffix(f.Path, "/spec.md") {
					continue
				}
				live := "openspec/specs/" + filepath.Base(filepath.Dir(f.Path)) + "/spec.md"
				for _, line := range strings.Split(files[live], "\n") {
					if !strings.HasPrefix(line, "- Test: ") {
						continue
					}
					ref := strings.Trim(strings.TrimPrefix(line, "- Test: "), "`")
					path, symbol, ok := strings.Cut(ref, "#")
					if !ok {
						continue
					}
					body, err := os.ReadFile(filepath.Join(root, path))
					if err != nil || !strings.Contains(string(body), symbol) {
						t.Errorf("missing test %s", ref)
					}
				}
			}
		})
	}
}

func TestBrowserAndBackgroundKnowledge(t *testing.T) {
	root := filepath.Join("..", "..")
	specPaths := []string{
		"openspec/specs/mail/spec.md",
		"openspec/specs/work-review/spec.md",
		"openspec/specs/worktree-git/spec.md",
		"openspec/specs/spec-governance/spec.md",
	}
	files := map[string]string{}
	for _, p := range append([]string{manifest}, specPaths...) {
		body, err := os.ReadFile(filepath.Join(root, p))
		if err != nil {
			t.Fatal(err)
		}
		files[p] = string(body)
	}
	slugs := []string{
		"separate-built-assets",
		"browser-mail-regressions",
		"async-merge-checks",
		"trace-browser-and-background-checks",
	}
	for _, slug := range slugs {
		t.Run(slug, func(t *testing.T) {
			b, err := loadChangeOrArchived(root, slug)
			if err != nil {
				t.Fatal(err)
			}
			gaps, err := KnowledgeGaps(b, files)
			if err != nil || len(gaps) > 0 {
				t.Fatalf("unexpected gaps for %s: %v (err=%v)", slug, gaps, err)
			}
			for _, f := range b.Files {
				if !strings.HasSuffix(f.Path, "/spec.md") {
					continue
				}
				live := "openspec/specs/" + filepath.Base(filepath.Dir(f.Path)) + "/spec.md"
				for _, line := range strings.Split(files[live], "\n") {
					if !strings.HasPrefix(line, "- Test: ") {
						continue
					}
					ref := strings.Trim(strings.TrimPrefix(line, "- Test: "), "`")
					path, symbol, ok := strings.Cut(ref, "#")
					if !ok {
						continue
					}
					body, err := os.ReadFile(filepath.Join(root, path))
					if err != nil || !strings.Contains(string(body), symbol) {
						t.Errorf("missing test %s", ref)
					}
				}
			}
		})
	}
	// Verify browser regression suite and embedded UI build verifier exist with required checks.
	for path, tokens := range map[string][]string{
		"e2e/mail.spec.ts":        {"responsive boundaries", "discussion R2 and back", "AxeBuilder"},
		"scripts/check-ui-build.sh": {"internal/desk/ui/app.js", "internal/desk/ui/style.css", "Сборка отличается"},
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
	// Verify that removing a promoted requirement makes the gap visible again.
	missingFiles := map[string]string{}
	for k, v := range files {
		missingFiles[k] = v
	}
	missingFiles["openspec/specs/worktree-git/spec.md"] = strings.Replace(
		missingFiles["openspec/specs/worktree-git/spec.md"],
		"### Requirement: Выполнять долгую проверку слияния независимо от HTTP-соединения",
		"### Requirement: Другой заголовок",
		1,
	)
	b, err := loadChangeOrArchived(root, "async-merge-checks")
	if err != nil {
		t.Fatal(err)
	}
	gaps, err := KnowledgeGaps(b, missingFiles)
	if err != nil || len(gaps) == 0 {
		t.Fatalf("expected missing requirement gap to remain visible, got gaps=%v err=%v", gaps, err)
	}
}

func TestSearchAndHybridKnowledge(t *testing.T) {
	root := filepath.Join("..", "..")
	specPaths := []string{
		"openspec/specs/context-sources/spec.md",
		"openspec/specs/spec-governance/spec.md",
	}
	files := map[string]string{}
	for _, p := range append([]string{manifest}, specPaths...) {
		body, err := os.ReadFile(filepath.Join(root, p))
		if err != nil {
			t.Fatal(err)
		}
		files[p] = string(body)
	}
	slugs := []string{
		"verify-search-origins",
		"evaluate-project-retrieval",
		"explicit-semantic-search",
		"local-hybrid-search",
		"consolidate-search-knowledge",
	}
	for _, slug := range slugs {
		t.Run(slug, func(t *testing.T) {
			b, err := loadChangeOrArchived(root, slug)
			if err != nil {
				t.Fatal(err)
			}
			gaps, err := KnowledgeGaps(b, files)
			if err != nil || len(gaps) > 0 {
				t.Fatalf("unexpected gaps for %s: %v (err=%v)", slug, gaps, err)
			}
			for _, f := range b.Files {
				if !strings.HasSuffix(f.Path, "/spec.md") {
					continue
				}
				live := "openspec/specs/" + filepath.Base(filepath.Dir(f.Path)) + "/spec.md"
				for _, line := range strings.Split(files[live], "\n") {
					if !strings.HasPrefix(line, "- Test: ") {
						continue
					}
					ref := strings.Trim(strings.TrimPrefix(line, "- Test: "), "`")
					path, symbol, ok := strings.Cut(ref, "#")
					if !ok {
						continue
					}
					body, err := os.ReadFile(filepath.Join(root, path))
					if err != nil || !strings.Contains(string(body), symbol) {
						t.Errorf("missing test %s", ref)
					}
				}
			}
		})
	}
	missingFiles := map[string]string{}
	for k, v := range files {
		missingFiles[k] = v
	}
	missingFiles["openspec/specs/context-sources/spec.md"] = strings.Replace(
		missingFiles["openspec/specs/context-sources/spec.md"],
		"### Requirement: Встроенный локальный гибридный поиск в PostgreSQL 17",
		"### Requirement: Другой заголовок",
		1,
	)
	b, err := loadChangeOrArchived(root, "local-hybrid-search")
	if err != nil {
		t.Fatal(err)
	}
	gaps, err := KnowledgeGaps(b, missingFiles)
	if err != nil || len(gaps) == 0 {
		t.Fatalf("expected missing requirement gap to remain visible, got gaps=%v err=%v", gaps, err)
	}
}
