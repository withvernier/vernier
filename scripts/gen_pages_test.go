//go:build pagesgen

package main

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var attrLinkRe = regexp.MustCompile(`\b(?:href|src)="([^"]+)"`)

func TestGeneratePagesPortalFromOpenSpecAndADRs(t *testing.T) {
	t.Parallel()

	outDir := t.TempDir()
	stats, err := generateSite(generateConfig{
		RootDir:    "..",
		OutDir:     outDir,
		GitHubRepo: defaultGitHubRepo,
	})
	if err != nil {
		t.Fatalf("generateSite(repo root) failed: %v", err)
	}

	if stats.ComponentCount != 19 {
		t.Fatalf("expected 19 C4 components, got %d", stats.ComponentCount)
	}
	if stats.SpecCount != 6 {
		t.Fatalf("expected 6 OpenSpec specs, got %d", stats.SpecCount)
	}
	if stats.ADRCount < 15 {
		t.Fatalf("expected at least 15 ADRs, got %d", stats.ADRCount)
	}
	if stats.AcceptedADRCount == 0 || stats.ProposedADRCount == 0 {
		t.Fatalf("expected both accepted and proposed ADRs, got accepted=%d proposed=%d",
			stats.AcceptedADRCount, stats.ProposedADRCount)
	}
	if stats.TraceCount < 20 {
		t.Fatalf("expected at least 20 traces, got %d", stats.TraceCount)
	}

	// Verify core static files exist.
	requiredFiles := []string{
		".nojekyll",
		"assets/style.css",
		"assets/theme.js",
		"index.html",
		"architecture/index.html",
		"specs/index.html",
		"adr/index.html",
		"cli/index.html",
		"downloads/index.html",
	}
	for _, rel := range requiredFiles {
		full := filepath.Join(outDir, filepath.FromSlash(rel))
		info, err := os.Stat(full)
		if err != nil {
			t.Fatalf("missing generated file %s: %v", rel, err)
		}
		if rel != ".nojekyll" && info.Size() == 0 {
			t.Fatalf("generated file %s is empty", rel)
		}
	}

	// Verify index.html content and theme toggle.
	indexHTML := mustReadFile(t, filepath.Join(outDir, "index.html"))
	for _, want := range []string{
		"Vernier",
		"install.sh",
		"withvernier/vernier",
		"theme-toggle",
		"architecture/index.html",
		"specs/index.html",
		"adr/index.html",
		"downloads/index.html",
	} {
		if !strings.Contains(indexHTML, want) {
			t.Errorf("index.html missing expected content %q", want)
		}
	}

	// Verify all 19 C4 components in architecture/index.html.
	archHTML := mustReadFile(t, filepath.Join(outDir, "architecture", "index.html"))
	expectedComponents := []string{
		"ui-kit", "ui-api", "ui-hq", "ui-desk", "macos-shell",
		"skill-catalog", "coordinator", "rag", "research", "agent", "desk", "spec-catalog", "security",
		"ctx-compare", "gitcheck", "eval", "jira", "viking", "model",
	}
	for _, comp := range expectedComponents {
		marker := `id="comp-` + comp + `"`
		if !strings.Contains(archHTML, marker) {
			t.Errorf("architecture/index.html missing component marker %s", marker)
		}
	}

	// Verify all 6 OpenSpec specs exist and are linked.
	specsIndexHTML := mustReadFile(t, filepath.Join(outDir, "specs", "index.html"))
	expectedSpecs := []string{
		"agent-inbox", "context-sources", "mail",
		"spec-governance", "work-review", "worktree-git",
	}
	for _, specName := range expectedSpecs {
		if !strings.Contains(specsIndexHTML, specName+"/index.html") {
			t.Errorf("specs/index.html missing link to %s", specName)
		}
		detailHTML := mustReadFile(t, filepath.Join(outDir, "specs", specName, "index.html"))
		if !strings.Contains(detailHTML, specName) {
			t.Errorf("specs/%s/index.html does not contain spec name", specName)
		}
	}

	// Verify all 15 ADRs exist and display status badges.
	assertPublishedADRPagesAndDownloads(t, outDir)

	// Walk every generated HTML file and assert ZERO broken internal links.
	assertGeneratedHTMLLinksResolve(t, outDir)
}

func assertPublishedADRPagesAndDownloads(t *testing.T, outDir string) {
	t.Helper()
	adrIndexHTML := mustReadFile(t, filepath.Join(outDir, "adr", "index.html"))
	expectedADRs := []struct {
		id     string
		status string
	}{
		{"ADR-0001", "accepted"},
		{"ADR-0002", "accepted"},
		{"ADR-0003", "accepted"},
		{"ADR-0004", "accepted"},
		{"ADR-0005", "accepted"},
		{"ADR-0006", "accepted"},
		{"ADR-0007", "accepted"},
		{"ADR-0008", "accepted"},
		{"ADR-0009", "accepted"},
		{"ADR-0010", "accepted"},
		{"ADR-0011", "accepted"},
		{"ADR-0012", "accepted"},
		{"ADR-0013", "accepted"},
		{"ADR-0014", "accepted"},
		{"ADR-0015", "accepted"},
		{"ADR-0016", "accepted"},
		{"ADR-0017", "accepted"},
	}
	for _, adr := range expectedADRs {
		if !strings.Contains(adrIndexHTML, adr.id+"/index.html") {
			t.Errorf("adr/index.html missing link to %s", adr.id)
		}
		detailHTML := mustReadFile(t, filepath.Join(outDir, "adr", adr.id, "index.html"))
		if !strings.Contains(detailHTML, adr.id) {
			t.Errorf("adr/%s/index.html missing ID", adr.id)
		}
		badge := "badge-" + adr.status
		if !strings.Contains(detailHTML, badge) {
			t.Errorf("adr/%s/index.html missing status badge class %s", adr.id, badge)
		}
	}

	// Verify downloads page references Vernier binaries only (no ctx-serve or pi-go).
	downloadsHTML := mustReadFile(t, filepath.Join(outDir, "downloads", "index.html"))
	for _, want := range []string{
		"withvernier/vernier",
		"vrn-darwin-arm64",
		"vrn-desk-darwin-arm64",
		"vrn-linux-amd64",
		"vrn-desk-linux-amd64",
		"vrn-windows-amd64.exe",
		"vrn-desk-windows-amd64.exe",
		"checksums.txt",
		"install.sh",
		"install.ps1",
		"vrn setup",
		"vrn init",
		"vrn doctor",
	} {
		if !strings.Contains(downloadsHTML, want) {
			t.Errorf("downloads/index.html missing %q", want)
		}
	}
	for _, forbidden := range []string{"ctx-serve", "pi-go"} {
		if strings.Contains(downloadsHTML, forbidden) {
			t.Errorf("downloads/index.html must not contain legacy reference %q", forbidden)
		}
	}
}

func assertGeneratedHTMLLinksResolve(t *testing.T, outDir string) {
	t.Helper()
	checkedLinks := 0
	absOut, err := filepath.Abs(outDir)
	if err != nil {
		t.Fatalf("abs outDir: %v", err)
	}
	err = filepath.WalkDir(absOut, func(fullPath string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() || !strings.HasSuffix(d.Name(), ".html") {
			return nil
		}
		raw := mustReadFile(t, fullPath)
		matches := attrLinkRe.FindAllStringSubmatch(raw, -1)
		for _, m := range matches {
			target := m[1]
			if target == "" ||
				strings.HasPrefix(target, "#") ||
				strings.HasPrefix(target, "http://") ||
				strings.HasPrefix(target, "https://") ||
				strings.HasPrefix(target, "mailto:") {
				continue
			}
			checkedLinks++
			pathOnly := target
			if hash := strings.IndexByte(pathOnly, '#'); hash >= 0 {
				pathOnly = pathOnly[:hash]
			}
			resolved := filepath.Clean(filepath.Join(filepath.Dir(fullPath), filepath.FromSlash(pathOnly)))
			relToOut, relErr := filepath.Rel(absOut, resolved)
			if relErr != nil || strings.HasPrefix(relToOut, "..") {
				t.Errorf("broken internal link escaping site root in %s: %q -> %s", fullPath, target, resolved)
				continue
			}
			if _, statErr := os.Stat(resolved); statErr != nil {
				relSrc, _ := filepath.Rel(absOut, fullPath)
				t.Errorf("broken internal link in %s: %q (resolved to %s): %v", relSrc, target, relToOut, statErr)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk generated site: %v", err)
	}
	if checkedLinks < 100 {
		t.Fatalf("expected at least 100 internal links checked, got %d", checkedLinks)
	}
}

func mustReadFile(t *testing.T, p string) string {
	t.Helper()
	raw, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("read %s: %v", p, err)
	}
	return string(raw)
}

func TestGenerateVitePressDocsFromOpenSpecAndADRs(t *testing.T) {
	t.Parallel()

	outDir := t.TempDir()
	sidebarPath := filepath.Join(t.TempDir(), "generated-sidebar.json")
	stats, err := generateVitePressDocs(generateConfig{
		RootDir:     "..",
		OutDir:      outDir,
		GitHubRepo:  defaultGitHubRepo,
		SidebarPath: sidebarPath,
	})
	if err != nil {
		t.Fatalf("generateVitePressDocs(repo root) failed: %v", err)
	}

	if stats.ComponentCount != 19 {
		t.Fatalf("expected 19 C4 components, got %d", stats.ComponentCount)
	}
	if stats.SpecCount != 6 {
		t.Fatalf("expected 6 OpenSpec specs, got %d", stats.SpecCount)
	}
	if stats.ADRCount < 15 {
		t.Fatalf("expected at least 15 ADRs, got %d", stats.ADRCount)
	}
	if stats.TraceCount < 20 {
		t.Fatalf("expected at least 20 traces, got %d", stats.TraceCount)
	}

	requiredFiles := []string{
		"index.md",
		"guide/getting-started.md",
		"guide/cli.md",
		"guide/downloads.md",
		"architecture/index.md",
		"specs/index.md",
		"adr/index.md",
		"public/logo.svg",
		"public/.nojekyll",
	}
	for _, rel := range requiredFiles {
		full := filepath.Join(outDir, filepath.FromSlash(rel))
		info, statErr := os.Stat(full)
		if statErr != nil {
			t.Fatalf("missing generated VitePress file %s: %v", rel, statErr)
		}
		if rel != "public/.nojekyll" && info.Size() == 0 {
			t.Fatalf("generated VitePress file %s is empty", rel)
		}
	}

	guide := mustReadFile(t, filepath.Join(outDir, "guide", "getting-started.md"))
	for _, want := range []string{"-path format.txt -check", "scripts/review_yield.py", "check-write"} {
		if !strings.Contains(guide, want) {
			t.Errorf("generated quick start missing %q", want)
		}
	}

	// Verify English root home page and Russian mirror (/ru/index.md).
	indexMD := mustReadFile(t, filepath.Join(outDir, "index.md"))
	for _, want := range []string{
		"layout: home",
		"name: Vernier",
		"/guide/getting-started",
		"/concepts/overview",
		"/research/",
		"/architecture/",
		"/specs/",
		"/adr/ADR-0014",
		"/adr/ADR-0015",
		"Guide",
		"Concepts",
		"Research",
		fmt.Sprintf("%d ADRs", stats.ADRCount),
		"/guide/downloads",
		"vrn demo --open",
		"| **L0** |",
		"| **L4** |",
	} {
		if !strings.Contains(indexMD, want) {
			t.Errorf("index.md missing expected content %q", want)
		}
	}
	ruIndexMD := mustReadFile(t, filepath.Join(outDir, "ru", "index.md"))
	for _, want := range []string{"/ru/guide/getting-started", "/ru/concepts/overview", "Руководство", "Концепции", "Исследования"} {
		if !strings.Contains(ruIndexMD, want) {
			t.Errorf("ru/index.md missing expected content %q", want)
		}
	}

	// Verify architecture page includes Mermaid C4 diagram and all 19 components.
	assertVitePressCatalogContent(t, outDir, stats)

	if !strings.Contains(indexMD, "https://github.com/"+defaultGitHubRepo+"/releases") {
		t.Error("home page must link to the current repository releases")
	}
	assertVitePressDownloads(t, outDir)

	// Verify generated-sidebar.json lists all 6 specs and all ADRs.
	assertVitePressSidebarAndInternalLinks(t, sidebarPath, stats, outDir)
}

func assertVitePressDownloads(t *testing.T, outDir string) {
	t.Helper()
	downloadsMD := mustReadFile(t, filepath.Join(outDir, "guide", "downloads.md"))
	for _, want := range []string{
		"::: code-group",
		"[macOS / Linux (install.sh)]",
		"[Windows PowerShell (install.ps1)]",
		"[From source (Go)]",
		"vrn-darwin-arm64",
		"vrn-desk-darwin-arm64",
		"vrn-linux-amd64",
		"vrn-desk-linux-amd64",
		"checksums.txt",
		"When included in release",
		"gh release download --repo withvernier/vernier",
		"VRN_BASE_URL=",
		"SHA-256",
	} {
		if !strings.Contains(downloadsMD, want) {
			t.Errorf("guide/downloads.md missing %q", want)
		}
	}
	ruDownloadsMD := mustReadFile(t, filepath.Join(outDir, "ru", "guide", "downloads.md"))
	for _, want := range []string{"[Из исходников (Go)]", "При наличии в выпуске", "/ru/guide/getting-started"} {
		if !strings.Contains(ruDownloadsMD, want) {
			t.Errorf("ru/guide/downloads.md missing %q", want)
		}
	}
	for _, forbidden := range []string{
		"| sh", "| iex",
		"vrn-windows-amd64.exe",
		"vrn-desk-windows-amd64.exe",
		"vrn-windows-arm64.exe",
		"vrn-desk-windows-arm64.exe",
	} {
		if strings.Contains(downloadsMD, forbidden) {
			t.Errorf("guide/downloads.md contains forbidden download instruction or link %q", forbidden)
		}
	}
}

func assertVitePressCatalogContent(t *testing.T, outDir string, stats generateStats) {
	t.Helper()
	archMD := mustReadFile(t, filepath.Join(outDir, "architecture", "index.md"))
	for _, want := range []string{
		"```mermaid",
		"flowchart LR",
		"subgraph sg_mailbox",
		"subgraph sg_cli",
		"subgraph sg_server",
		"subgraph sg_postgres",
	} {
		if !strings.Contains(archMD, want) {
			t.Errorf("architecture/index.md missing %q", want)
		}
	}
	expectedComponents := []string{
		"ui-kit", "ui-api", "ui-hq", "ui-desk", "macos-shell",
		"skill-catalog", "coordinator", "rag", "research", "agent", "desk", "spec-catalog", "security",
		"ctx-compare", "gitcheck", "eval", "jira", "viking", "model",
	}
	for _, comp := range expectedComponents {
		if !strings.Contains(archMD, "`"+comp+"`") {
			t.Errorf("architecture/index.md missing component %q", comp)
		}
	}

	// Verify all 6 OpenSpec specs exist and are linked.
	specsIndexMD := mustReadFile(t, filepath.Join(outDir, "specs", "index.md"))
	expectedSpecs := []string{
		"agent-inbox", "context-sources", "mail",
		"spec-governance", "work-review", "worktree-git",
	}
	for _, specName := range expectedSpecs {
		if !strings.Contains(specsIndexMD, "/specs/"+specName) {
			t.Errorf("specs/index.md missing link to %s", specName)
		}
		detailMD := mustReadFile(t, filepath.Join(outDir, "specs", specName+".md"))
		if !strings.Contains(detailMD, "<Badge type=\"tip\"") {
			t.Errorf("specs/%s.md missing requirement Badge", specName)
		}
	}

	// Verify all ADRs exist and have proper status badges.
	adrIndexMD := mustReadFile(t, filepath.Join(outDir, "adr", "index.md"))
	for i := 1; i <= stats.ADRCount; i++ {
		id := fmt.Sprintf("ADR-%04d", i)
		if !strings.Contains(adrIndexMD, "/adr/"+id) {
			t.Errorf("adr/index.md missing link to %s", id)
		}
		detailMD := mustReadFile(t, filepath.Join(outDir, "adr", id+".md"))
		if !strings.Contains(detailMD, id) {
			t.Errorf("adr/%s.md missing ID", id)
		}
	}

	// Verify ADR-0008 preserves bold-with-inline-code cleanly.
	adr8MD := mustReadFile(t, filepath.Join(outDir, "adr", "ADR-0008.md"))
	if !strings.Contains(adr8MD, "**Двухконтурная проверка по точному `tree_sha`:**") {
		t.Errorf("adr/ADR-0008.md did not preserve bold-with-inline-code markdown cleanly")
	}
}

func assertVitePressSidebarAndInternalLinks(t *testing.T, sidebarPath string, stats generateStats, outDir string) {
	t.Helper()
	var sb vpGeneratedSidebar
	if err := json.Unmarshal([]byte(mustReadFile(t, sidebarPath)), &sb); err != nil {
		t.Fatalf("unmarshal generated-sidebar.json: %v", err)
	}
	if len(sb.Specs) != 6 {
		t.Fatalf("expected 6 specs in sidebar, got %d", len(sb.Specs))
	}
	if len(sb.ADRs) != stats.ADRCount {
		t.Fatalf("expected %d ADRs in sidebar, got %d", stats.ADRCount, len(sb.ADRs))
	}
	if len(sb.Guide) < 3 {
		t.Fatalf("expected at least 3 guide items in sidebar, got %d", len(sb.Guide))
	}

	// Check legacy references and internal links in the complete portal.
	mdLinkRe := regexp.MustCompile(`\]\(([^)\s]+)\)`)
	err := filepath.WalkDir(outDir, func(fullPath string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil || d.IsDir() || !strings.HasSuffix(d.Name(), ".md") {
			return walkErr
		}
		raw := mustReadFile(t, fullPath)
		for _, forbidden := range []string{"ctx-serve", "pi-go"} {
			if strings.Contains(raw, forbidden) {
				t.Errorf("%s must not contain legacy reference %q", fullPath, forbidden)
			}
		}
		for _, m := range mdLinkRe.FindAllStringSubmatch(raw, -1) {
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
		t.Fatalf("walk vitepress output: %v", err)
	}
}

func TestGenerateVitePressDevDocsSection(t *testing.T) {
	t.Parallel()

	outDir := t.TempDir()
	sidebarPath := filepath.Join(t.TempDir(), "generated-sidebar.json")
	if _, err := generateVitePressDocs(generateConfig{
		RootDir:     "..",
		OutDir:      outDir,
		GitHubRepo:  defaultGitHubRepo,
		SidebarPath: sidebarPath,
	}); err != nil {
		t.Fatalf("generateVitePressDocs failed: %v", err)
	}

	devFiles := []string{
		"dev/index.md", "dev/codebase.md", "dev/development.md",
		"dev/api-and-mcp.md", "dev/security-and-hooks.md", "dev/merge-checks.md",
		"dev/web-ui.md", "dev/data-model.md", "dev/libraries.md",
		"dev/contributing.md", "dev/security.md",
	}
	for _, rel := range devFiles {
		raw := mustReadFile(t, filepath.Join(outDir, filepath.FromSlash(rel)))
		if strings.TrimSpace(raw) == "" {
			t.Errorf("%s is empty", rel)
		}
		for _, forbidden := range []string{"ctx-serve", "pi-go"} {
			if strings.Contains(raw, forbidden) {
				t.Errorf("%s must not contain legacy reference %q", rel, forbidden)
			}
		}
	}

	devIndex := mustReadFile(t, filepath.Join(outDir, "dev", "index.md"))
	for _, want := range []string{"```mermaid", "sequenceDiagram", "/dev/codebase", "/dev/api-and-mcp", "/dev/contributing"} {
		if !strings.Contains(devIndex, want) {
			t.Errorf("dev/index.md missing %q", want)
		}
	}

	apiMD := mustReadFile(t, filepath.Join(outDir, "dev", "api-and-mcp.md"))
	for _, want := range []string{
		"/api/action", "/api/zones", "/api/day", "/api/events", "/mcp",
		"sdd_get_spec", "sdd_get_adr", "sdd_list_adrs",
		"sdd_get_context_pack", "sdd_search_context", "sdd_propose_note",
	} {
		if !strings.Contains(apiMD, want) {
			t.Errorf("dev/api-and-mcp.md missing %q", want)
		}
	}

	if homeMD := mustReadFile(t, filepath.Join(outDir, "index.md")); !strings.Contains(homeMD, "/dev/") {
		t.Errorf("index.md missing link to /dev/")
	}

	var sb vpGeneratedSidebar
	if err := json.Unmarshal([]byte(mustReadFile(t, sidebarPath)), &sb); err != nil {
		t.Fatalf("unmarshal generated-sidebar.json: %v", err)
	}
	if len(sb.Dev) != len(devFiles) {
		t.Fatalf("expected %d dev items in sidebar, got %d", len(devFiles), len(sb.Dev))
	}
	if sb.Dev[0].Link != "/dev/" {
		t.Errorf("expected first dev sidebar link /dev/, got %q", sb.Dev[0].Link)
	}
}
