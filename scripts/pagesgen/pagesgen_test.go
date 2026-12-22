//go:build pagesgen

package pagesgen

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var mdLinkTargetRe = regexp.MustCompile(`\]\(([^)\s]+)\)`)

func TestLoadADRsSummaryPrefersThreeRulesWithContextFallback(t *testing.T) {
	t.Parallel()

	adrs, err := loadADRs(filepath.Join("..", "..", "docs", "adr"))
	if err != nil {
		t.Fatalf("loadADRs(repo) failed: %v", err)
	}
	if len(adrs) < 21 {
		t.Fatalf("expected at least 21 ADRs (ADR-0001..ADR-0021), got %d", len(adrs))
	}

	byID := make(map[string]adrDoc, len(adrs))
	for _, a := range adrs {
		byID[a.ID] = a
	}

	threeRulesCases := map[string]string{
		"ADR-0013": "Внешнее не становится правдой и командой само по себе.",
		"ADR-0014": "Один честный граф вместо трёх парсеров.",
		"ADR-0015": "Движение вправо всегда расширяет картину, а точка входа никогда не теряется.",
		"ADR-0020": "Один самодостаточный бандл без локального прокси и чтения токенов.",
		"ADR-0021": "Сырой недоверенный текст никогда не попадает в мозг координатора",
	}
	for id, wantPrefix := range threeRulesCases {
		a, ok := byID[id]
		if !ok {
			t.Fatalf("missing %s", id)
		}
		if !strings.HasPrefix(a.Summary, wantPrefix) {
			t.Errorf("%s summary = %q, want prefix %q", id, a.Summary, wantPrefix)
		}
	}

	// ADR-0001 has no "В трёх правилах" section and must fall back to "Контекст".
	if strings.TrimSpace(byID["ADR-0001"].Summary) == "" {
		t.Errorf("ADR-0001 summary is empty; expected fallback to Контекст")
	}

	// Synthetic test: "В трёх правилах" with a plain paragraph (no bullets).
	tmp := t.TempDir()
	synth := "---\nstatus: proposed\n---\n\n# ADR-0099: Тест\n\n## В трёх правилах\n\nКраткое правило одним абзацем.\n\n## Контекст\n\nДлинный контекст.\n"
	if err := writeTextFile(filepath.Join(tmp, "ADR-0099-test.md"), synth); err != nil {
		t.Fatalf("write synthetic ADR: %v", err)
	}
	loaded, err := loadADRs(tmp)
	if err != nil {
		t.Fatalf("loadADRs(tmp) failed: %v", err)
	}
	if len(loaded) != 1 || loaded[0].Summary != "Краткое правило одним абзацем." {
		t.Fatalf("synthetic ADR summary = %+v, want plain paragraph from В трёх правилах", loaded)
	}
}

func TestEscapeMDTableCellEscapesAngleBracketsOutsideCode(t *testing.T) {
	t.Parallel()
	got := escapeMDTableCell("http://127.0.0.1:<port> и `refs/vernier/runs/<id>` | ok")
	want := "http://127.0.0.1:&lt;port&gt; и `refs/vernier/runs/<id>` \\| ok"
	if got != want {
		t.Fatalf("escapeMDTableCell() = %q, want %q", got, want)
	}
}

func TestRewriteLinkVitePressAllPortalSectionsAndFallbacks(t *testing.T) {
	t.Parallel()

	lctx := LinkContext{
		GitHubRepo: DefaultGitHubRepo,
		ADRByFile: map[string]string{
			"ADR-0013-external-ingress-provenance-and-claims.md":          "ADR-0013",
			"ADR-0014-bidirectional-reality-graph-and-epistemic-edges.md": "ADR-0014",
			"ADR-0015-entry-agnostic-sliding-desk-and-dual-lens-graph.md": "ADR-0015",
		},
		SpecSet: map[string]bool{
			"mail":            true,
			"spec-governance": true,
		},
	}

	cases := append(portalSectionLinkCases(), portalAliasAndFallbackLinkCases()...)

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			got := rewriteLinkVitePress(tc.raw, tc.srcRel, lctx)
			if got != tc.want {
				t.Errorf("rewriteLinkVitePress(%q, %q) = %q, want %q", tc.raw, tc.srcRel, got, tc.want)
			}
		})
	}
}

type portalLinkCase struct {
	name   string
	raw    string
	srcRel string
	want   string
}

func portalSectionLinkCases() []portalLinkCase {
	return []portalLinkCase{
		{
			name:   "adr to concepts",
			raw:    "../concepts/reality-graph.md#layers",
			srcRel: "docs/adr/ADR-0014-bidirectional-reality-graph-and-epistemic-edges.md",
			want:   "/concepts/reality-graph#layers",
		},
		{
			name:   "adr to research README",
			raw:    "../research/README.md",
			srcRel: "docs/adr/ADR-0014-bidirectional-reality-graph-and-epistemic-edges.md",
			want:   "/research/",
		},
		{
			name:   "adr to research dossier",
			raw:    "../research/reality-graph-reflexion-and-provenance.md",
			srcRel: "docs/adr/ADR-0014-bidirectional-reality-graph-and-epistemic-edges.md",
			want:   "/research/reality-graph-reflexion-and-provenance",
		},
		{
			name:   "research README to sibling dossier",
			raw:    "./ego-centric-and-stratified-graph-viz.md#hubs",
			srcRel: "docs/research/README.md",
			want:   "/research/ego-centric-and-stratified-graph-viz#hubs",
		},
		{
			name:   "concepts to guide",
			raw:    "../guide/sliding-desk.md",
			srcRel: "docs/concepts/spatial-navigation.md",
			want:   "/guide/sliding-desk",
		},
		{
			name:   "concepts to guide getting-started",
			raw:    "../guide/getting-started.md",
			srcRel: "docs/concepts/overview.md",
			want:   "/guide/getting-started",
		},
		{
			name:   "guide to external-signals",
			raw:    "external-signals.md",
			srcRel: "docs/guide/getting-started.md",
			want:   "/guide/external-signals",
		},
		{
			name:   "guide to macos-app",
			raw:    "macos-app.md",
			srcRel: "docs/guide/getting-started.md",
			want:   "/guide/macos-app",
		},
		{
			name:   "guide to coordinator",
			raw:    "coordinator.md",
			srcRel: "docs/guide/sliding-desk.md",
			want:   "/guide/coordinator",
		},
		{
			name:   "guide to concepts coordinator-agent",
			raw:    "../concepts/coordinator-agent.md",
			srcRel: "docs/guide/coordinator.md",
			want:   "/concepts/coordinator-agent",
		},
		{
			name:   "concepts to 6th research dossier",
			raw:    "../research/coordinator-security-and-proactive-agents.md",
			srcRel: "docs/concepts/coordinator-agent.md",
			want:   "/research/coordinator-security-and-proactive-agents",
		},
		{
			name:   "guide to cli via docs/agent.md",
			raw:    "../agent.md#brief",
			srcRel: "docs/guide/getting-started.md",
			want:   "/guide/cli#brief",
		},
		{
			name:   "guide to dev merge-checks",
			raw:    "../dev/merge-checks.md",
			srcRel: "docs/guide/getting-started.md",
			want:   "/dev/merge-checks",
		},
		{
			name:   "dev index to merge-checks",
			raw:    "merge-checks.md",
			srcRel: "docs/dev/index.md",
			want:   "/dev/merge-checks",
		},
		{
			name:   "dev to architecture/c4.md",
			raw:    "../architecture/c4.md",
			srcRel: "docs/dev/codebase.md",
			want:   "/architecture/",
		},
		{
			name:   "concepts to data-model and libraries",
			raw:    "../data-model.md",
			srcRel: "docs/concepts/trust-and-claims.md",
			want:   "/dev/data-model",
		},
		{
			name:   "concepts to libraries",
			raw:    "../libraries.md",
			srcRel: "docs/concepts/overview.md",
			want:   "/dev/libraries",
		},
	}
}

func portalAliasAndFallbackLinkCases() []portalLinkCase {
	return []portalLinkCase{
		{
			name:   "docs to root README SECURITY CONTRIBUTING",
			raw:    "../../README.md",
			srcRel: "docs/guide/getting-started.md",
			want:   "/",
		},
		{
			name:   "docs to SECURITY.md",
			raw:    "../../SECURITY.md",
			srcRel: "docs/concepts/trust-and-claims.md",
			want:   "/dev/security",
		},
		{
			name:   "docs to CONTRIBUTING.md",
			raw:    "../../CONTRIBUTING.md",
			srcRel: "docs/dev/development.md",
			want:   "/dev/contributing",
		},
		{
			name:   "docs to openspec spec file",
			raw:    "../../openspec/specs/mail/spec.md",
			srcRel: "docs/concepts/trust-and-claims.md",
			want:   "/specs/mail",
		},
		{
			name:   "docs to openspec spec dir",
			raw:    "../../openspec/specs/spec-governance/",
			srcRel: "docs/adr/ADR-0014-bidirectional-reality-graph-and-epistemic-edges.md",
			want:   "/specs/spec-governance",
		},
		{
			name:   "short ADR ID link",
			raw:    "../adr/ADR-0015.md",
			srcRel: "docs/guide/sliding-desk.md",
			want:   "/adr/ADR-0015",
		},
		{
			name:   "directory link to docs/research/",
			raw:    "../research/",
			srcRel: "docs/concepts/overview.md",
			want:   "/research/",
		},
		{
			name:   "already rewritten vitepress route preserved",
			raw:    "/guide/downloads",
			srcRel: "docs/guide/getting-started.md",
			want:   "/guide/downloads",
		},
		{
			name:   "outside portal root research/*.md falls back to GitHub blob",
			raw:    "../../research/workflow.md",
			srcRel: "docs/concepts/overview.md",
			want:   "https://github.com/withvernier/vernier/blob/main/research/workflow.md",
		},
		{
			name:   "Go source file falls back to GitHub blob",
			raw:    "../../internal/desk/merge.go",
			srcRel: "docs/dev/merge-checks.md",
			want:   "https://github.com/withvernier/vernier/blob/main/internal/desk/merge.go",
		},
	}
}

func TestGenerateVitePressDiataxisSectionsAndGettingStartedFallback(t *testing.T) {
	t.Parallel()

	repo := t.TempDir()
	write := func(rel, content string) {
		t.Helper()
		if err := writeTextFile(filepath.Join(repo, filepath.FromSlash(rel)), content); err != nil {
			t.Fatalf("write %s: %v", rel, err)
		}
	}

	write("openspec/architecture.yaml", `system:
  id: vernier
  name: Vernier
containers:
  - id: desk
    name: Desk
components:
  - id: desk
    name: Desk Server
    container: desk
    code: [internal/desk]
    capabilities: [mail]
relations: []
traces: []
`)
	write("openspec/specs/mail/spec.md", "# Mail Spec\n\n## Purpose\n\nLocal mail cockpit.\n\n### Requirement: REQ-1\n\n#### Scenario: S1\n")
	write("docs/adr/ADR-0001-git-and-decisions.md", "---\nstatus: accepted\naffects_c4: [desk]\ncapabilities: [mail]\n---\n\n# ADR-0001: Git\n\n## Контекст\n\nGit proof.\n")
	write("docs/adr/ADR-0006-hooks-and-cli-split.md", "---\nstatus: accepted\naffects_c4: [desk]\ncapabilities: [mail]\n---\n\n# ADR-0006: CLI Split\n\n## Контекст\n\nCLI split.\n")
	write("docs/adr/ADR-0012-risk-proportional-decision-cockpit.md", "---\nstatus: proposed\naffects_c4: [desk]\ncapabilities: [mail]\n---\n\n# ADR-0012: Decision Cockpit\n\n## Контекст\n\nA0-A4.\n")
	write("docs/adr/ADR-0014-bidirectional-reality-graph-and-epistemic-edges.md", "---\nstatus: proposed\naffects_c4: [desk]\ncapabilities: [mail]\n---\n\n# ADR-0014: RealityGraph\n\n## В трёх правилах (объяснение за 60 секунд)\n\nВводная:\n\n1. **Единый граф.** Описание.\n\n## Контекст\n\nПодробности и [концепция](../concepts/reality-graph.md).\n")
	write("docs/adr/ADR-0015-entry-agnostic-sliding-desk-and-dual-lens-graph.md", "---\nstatus: accepted\naffects_c4: [desk]\ncapabilities: [mail]\n---\n\n# ADR-0015: Sliding Desk\n\n## В трёх правилах (объяснение за 60 секунд)\n\n1. **Невытесняемый Якорь.** См. [гайд](../guide/sliding-desk.md).\n")
	write("docs/adr/ADR-0020-macos-desktop-app-and-dmg.md", "---\nstatus: accepted\naffects_c4: [desk]\ncapabilities: [mail]\n---\n\n# ADR-0020: Vernier.app\n\n## В трёх правилах (объяснение за 60 секунд)\n\n1. **Самодостаточный бандл.** См. [macOS](../guide/macos-app.md).\n")
	write("docs/adr/ADR-0021-chief-coordinator-and-quarantined-intake.md", "---\nstatus: proposed\naffects_c4: [desk]\ncapabilities: [mail]\n---\n\n# ADR-0021: Chief Coordinator\n\n## В трёх правилах (объяснение за 60 секунд)\n\n1. **Три контура.** См. [координатор](../concepts/coordinator-agent.md).\n")

	write("docs/agent.md", "# Agent CLI\n\nСм. [проверки слияния](dev/merge-checks.md).\n")
	write("docs/data-model.md", "# Data Model\n\nSchema.\n")
	write("docs/libraries.md", "# Libraries\n\nStack.\n")
	write("CONTRIBUTING.md", "# Contributing\n\nRules.\n")
	write("SECURITY.md", "# Security\n\nPolicy.\n")
	for _, spec := range devPageSpecs() {
		if strings.HasPrefix(spec.SrcRel, "docs/dev/") {
			write(spec.SrcRel, "# "+spec.FallbackTitle+"\n\nСм. [концепции](../concepts/overview.md) и [код](../../internal/desk/merge.go).\n")
		}
	}

	// New Diataxis sections (guide, concepts, research), including optional YAML frontmatter on getting-started.
	write("docs/guide/getting-started.md", "---\ntitle: Быстрый старт из файла\ndescription: Кастомное описание.\n---\n\n# Быстрый старт из файла\n\nУникальный текст из docs/guide/getting-started.md. См. [Vernier.app](macos-app.md), [Sliding Desk](sliding-desk.md), [Координатор](coordinator.md), [Внешние сигналы](external-signals.md), [Концепции](../concepts/overview.md), [Исследования](../research/README.md) и [Проверки слияния](../dev/merge-checks.md).\n")
	write("docs/guide/macos-app.md", "# Приложение macOS\n\nСм. [ADR-0020](../adr/ADR-0020-macos-desktop-app-and-dmg.md).\n")
	write("docs/guide/sliding-desk.md", "# Рабочий стол\n\nСм. [ADR-0015](../adr/ADR-0015-entry-agnostic-sliding-desk-and-dual-lens-graph.md).\n")
	write("docs/guide/coordinator.md", "# Чат с Координатором\n\nСм. [Агент-Координатор](../concepts/coordinator-agent.md) и [ADR-0021](../adr/ADR-0021-chief-coordinator-and-quarantined-intake.md).\n")
	write("docs/guide/external-signals.md", "# Внешние сигналы\n\nСм. [Доверие](../concepts/trust-and-claims.md).\n")

	for _, spec := range conceptPageSpecs() {
		write(spec.SrcRel, "# "+spec.FallbackTitle+"\n\nСм. [исследования](../research/README.md) и [сырой файл](../../research/notes.md).\n")
	}
	for _, spec := range researchPageSpecs() {
		write(spec.SrcRel, "# "+spec.FallbackTitle+"\n\nСм. [ADR-0014](../adr/ADR-0014-bidirectional-reality-graph-and-epistemic-edges.md) и [обзор](../concepts/overview.md).\n")
	}

	outDir := t.TempDir()
	sidebarPath := filepath.Join(t.TempDir(), "generated-sidebar.json")
	if _, err := GenerateVitePressDocs(Config{
		RootDir:     repo,
		OutDir:      outDir,
		GitHubRepo:  DefaultGitHubRepo,
		SidebarPath: sidebarPath,
	}); err != nil {
		t.Fatalf("GenerateVitePressDocs failed: %v", err)
	}

	// 1. Verify getting-started.md came from docs/guide/getting-started.md with NO duplicate frontmatter.
	gsRaw, err := os.ReadFile(filepath.Join(outDir, "guide", "getting-started.md"))
	if err != nil {
		t.Fatalf("read guide/getting-started.md: %v", err)
	}
	gs := string(gsRaw)
	if !strings.Contains(gs, "Уникальный текст из docs/guide/getting-started.md") {
		t.Errorf("guide/getting-started.md did not read content from docs/guide/getting-started.md")
	}
	if strings.Count(gs, "\n---\n") != 1 {
		t.Errorf("guide/getting-started.md expected single frontmatter block, got:\n%s", gs)
	}

	// 2. Verify generated-sidebar.json contains all Diataxis sections.
	sbRaw, err := os.ReadFile(sidebarPath)
	if err != nil {
		t.Fatalf("read sidebar: %v", err)
	}
	var sb VPGeneratedSidebar
	if err := json.Unmarshal(sbRaw, &sb); err != nil {
		t.Fatalf("unmarshal sidebar: %v", err)
	}
	if len(sb.Guide) != 7 {
		t.Errorf("expected 7 guide sidebar items, got %d: %+v", len(sb.Guide), sb.Guide)
	}
	if len(sb.Concepts) != 5 {
		t.Errorf("expected 5 concepts sidebar items, got %d: %+v", len(sb.Concepts), sb.Concepts)
	}
	if len(sb.Research) != 7 {
		t.Errorf("expected 7 research sidebar items (index + 6 dossiers), got %d: %+v", len(sb.Research), sb.Research)
	}
	if len(sb.Dev) != 11 {
		t.Errorf("expected 11 dev sidebar items (including merge-checks), got %d", len(sb.Dev))
	}

	assertDiataxisHomes(t, outDir)

	// 3. Verify ZERO dead internal links across every generated markdown file.
	assertDiataxisLinksAndGettingStartedFallback(t, outDir, repo)
}

func assertDiataxisHomes(t *testing.T, outDir string) {
	t.Helper()
	homeRaw, err := os.ReadFile(filepath.Join(outDir, "index.md"))
	if err != nil {
		t.Fatalf("read index.md: %v", err)
	}
	home := string(homeRaw)
	for _, needle := range []string{"Desk", "Coordinator Chat", "Knowledge", "Graph", "Vernier.app", "ADR-0021"} {
		if !strings.Contains(home, needle) {
			t.Errorf("generated home index.md missing %q", needle)
		}
	}
	ruHomeRaw, err := os.ReadFile(filepath.Join(outDir, "ru", "index.md"))
	if err != nil {
		t.Fatalf("read ru/index.md: %v", err)
	}
	ruHome := string(ruHomeRaw)
	for _, needle := range []string{"Стол", "Чат с Координатором", "Знания", "Граф", "Vernier.app", "ADR-0021"} {
		if !strings.Contains(ruHome, needle) {
			t.Errorf("generated ru/index.md missing %q", needle)
		}
	}
}

func assertDiataxisLinksAndGettingStartedFallback(t *testing.T, outDir, repo string) {
	t.Helper()
	err := filepath.WalkDir(outDir, func(fullPath string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil || d.IsDir() || !strings.HasSuffix(d.Name(), ".md") {
			return walkErr
		}
		raw, err := os.ReadFile(fullPath)
		if err != nil {
			return err
		}
		for _, m := range mdLinkTargetRe.FindAllStringSubmatch(string(raw), -1) {
			target := m[1]
			if !strings.HasPrefix(target, "/") {
				continue
			}
			pathOnly := target
			if hash := strings.IndexByte(pathOnly, '#'); hash >= 0 {
				pathOnly = pathOnly[:hash]
			}
			var expectedFile string
			if pathOnly == "/" {
				expectedFile = filepath.Join(outDir, "index.md")
			} else if strings.HasSuffix(pathOnly, "/") {
				expectedFile = filepath.Join(outDir, filepath.FromSlash(strings.TrimPrefix(pathOnly, "/")), "index.md")
			} else {
				expectedFile = filepath.Join(outDir, filepath.FromSlash(strings.TrimPrefix(pathOnly, "/"))+".md")
			}
			if _, statErr := os.Stat(expectedFile); statErr != nil {
				relSrc, _ := filepath.Rel(outDir, fullPath)
				t.Errorf("dead internal VitePress link in %s: %q (expected %s)", relSrc, target, expectedFile)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk outDir: %v", err)
	}

	// 4. Remove docs/guide/getting-started.md and verify graceful fallback works.
	if err := os.Remove(filepath.Join(repo, "docs", "guide", "getting-started.md")); err != nil {
		t.Fatalf("remove getting-started.md: %v", err)
	}
	outDirFallback := t.TempDir()
	sidebarFallback := filepath.Join(t.TempDir(), "generated-sidebar.json")
	if _, err := GenerateVitePressDocs(Config{
		RootDir:     repo,
		OutDir:      outDirFallback,
		GitHubRepo:  DefaultGitHubRepo,
		SidebarPath: sidebarFallback,
	}); err != nil {
		t.Fatalf("GenerateVitePressDocs(fallback) failed: %v", err)
	}
	fbRaw, err := os.ReadFile(filepath.Join(outDirFallback, "guide", "getting-started.md"))
	if err != nil {
		t.Fatalf("read fallback guide/getting-started.md: %v", err)
	}
	if !strings.Contains(string(fbRaw), "vrn setup") {
		t.Errorf("fallback guide/getting-started.md missing expected fallback content")
	}
}

func TestEscapeVueTagsOutsideCode(t *testing.T) {
	t.Parallel()

	md := "Вне кода <thought> и <dir>, но в коде `<thought>` и бейдж <Badge type=\"tip\" text=\"ok\" />.\n```sh\necho <cmd>\n```\n"
	escaped := EscapeVueTagsOutsideCode(md)
	for _, want := range []string{
		"&lt;thought&gt;",
		"&lt;dir&gt;",
		"`<thought>`",
		`<Badge type="tip" text="ok" />`,
		"echo <cmd>",
	} {
		if !strings.Contains(escaped, want) {
			t.Errorf("EscapeVueTagsOutsideCode output missing %q:\n%s", want, escaped)
		}
	}
}
