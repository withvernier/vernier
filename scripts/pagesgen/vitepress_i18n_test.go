//go:build pagesgen

package pagesgen

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRewriteLinkVitePressLocaleAndEnglishSources(t *testing.T) {
	t.Parallel()

	lctx := LinkContext{
		GitHubRepo: DefaultGitHubRepo,
		ADRByFile: map[string]string{
			"ADR-0011-2d-ifc-monotonic-pretool-and-spokes.md":    "ADR-0011",
			"ADR-0020-macos-desktop-app-and-dmg.md":              "ADR-0020",
			"ADR-0021-chief-coordinator-and-quarantined-intake.md": "ADR-0021",
		},
		SpecSet: map[string]bool{
			"mail": true,
		},
	}

	cases := []struct {
		name         string
		raw          string
		srcRel       string
		localePrefix string
		want         string
	}{
		{
			name:   "en guide sibling link",
			raw:    "macos-app.md",
			srcRel: "docs/en/guide/getting-started.md",
			want:   "/guide/macos-app",
		},
		{
			name:   "en guide to en concepts",
			raw:    "../concepts/overview.md",
			srcRel: "docs/en/guide/getting-started.md",
			want:   "/concepts/overview",
		},
		{
			name:   "en guide to shared ADR",
			raw:    "../../adr/ADR-0020-macos-desktop-app-and-dmg.md",
			srcRel: "docs/en/guide/macos-app.md",
			want:   "/adr/ADR-0020",
		},
		{
			name:   "en guide to agent cli",
			raw:    "../../agent.md",
			srcRel: "docs/en/guide/getting-started.md",
			want:   "/guide/cli",
		},
		{
			name:         "ru guide sibling stays in /ru/",
			raw:          "macos-app.md",
			srcRel:       "docs/guide/getting-started.md",
			localePrefix: "/ru",
			want:         "/ru/guide/macos-app",
		},
		{
			name:         "ru guide to concepts stays in /ru/",
			raw:          "../concepts/overview.md",
			srcRel:       "docs/guide/getting-started.md",
			localePrefix: "/ru",
			want:         "/ru/concepts/overview",
		},
		{
			name:         "ru guide to shared ADR stays at root /adr/",
			raw:          "../adr/ADR-0021-chief-coordinator-and-quarantined-intake.md",
			srcRel:       "docs/guide/coordinator.md",
			localePrefix: "/ru",
			want:         "/adr/ADR-0021",
		},
		{
			name:         "ru guide to dev stays at root /dev/",
			raw:          "../dev/api-and-mcp.md",
			srcRel:       "docs/guide/coordinator.md",
			localePrefix: "/ru",
			want:         "/dev/api-and-mcp",
		},
		{
			name:         "ru guide to README routes to /ru/",
			raw:          "../../README.md",
			srcRel:       "docs/guide/getting-started.md",
			localePrefix: "/ru",
			want:         "/ru/",
		},
		{
			name:   "explicit README.ru.md routes to /ru/",
			raw:    "README.ru.md",
			srcRel: "README.md",
			want:   "/ru/",
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			got := rewriteLinkVitePressLocale(tc.raw, tc.srcRel, tc.localePrefix, lctx)
			if got != tc.want {
				t.Errorf("rewriteLinkVitePressLocale(%q, %q, %q) = %q, want %q",
					tc.raw, tc.srcRel, tc.localePrefix, got, tc.want)
			}
		})
	}
}

func TestGenerateVitePressMultilingualLocalesFromRepo(t *testing.T) {
	t.Parallel()

	outDir := t.TempDir()
	sidebarPath := filepath.Join(t.TempDir(), "generated-sidebar.json")
	if _, err := GenerateVitePressDocs(Config{
		RootDir:     filepath.Join("..", ".."),
		OutDir:      outDir,
		GitHubRepo:  DefaultGitHubRepo,
		SidebarPath: sidebarPath,
	}); err != nil {
		t.Fatalf("GenerateVitePressDocs failed: %v", err)
	}

	// 1. Verify English root guides and concepts come from docs/en/.
	enFiles := map[string]string{
		"guide/getting-started.md":  "docs/en/guide/getting-started.md",
		"guide/macos-app.md":        "docs/en/guide/macos-app.md",
		"guide/sliding-desk.md":     "docs/en/guide/sliding-desk.md",
		"guide/coordinator.md":      "docs/en/guide/coordinator.md",
		"guide/external-signals.md":  "docs/en/guide/external-signals.md",
		"guide/remote-deployment.md": "docs/en/guide/remote-deployment.md",
		"concepts/overview.md":       "docs/en/concepts/overview.md",
	}
	for rel, wantSrc := range enFiles {
		raw, err := os.ReadFile(filepath.Join(outDir, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		if !strings.Contains(string(raw), wantSrc) {
			t.Errorf("%s expected source reference %q", rel, wantSrc)
		}
	}

	// 2. Verify Russian full mirror exists under ru/.
	ruFiles := []string{
		"ru/index.md",
		"ru/guide/getting-started.md",
		"ru/guide/macos-app.md",
		"ru/guide/sliding-desk.md",
		"ru/guide/coordinator.md",
		"ru/guide/external-signals.md",
		"ru/guide/remote-deployment.md",
		"ru/guide/cli.md",
		"ru/guide/downloads.md",
		"ru/concepts/overview.md",
		"ru/concepts/trust-and-claims.md",
		"ru/concepts/reality-graph.md",
		"ru/concepts/spatial-navigation.md",
		"ru/concepts/coordinator-agent.md",
	}
	for _, rel := range ruFiles {
		raw, err := os.ReadFile(filepath.Join(outDir, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatalf("missing Russian page %s: %v", rel, err)
		}
		if strings.TrimSpace(string(raw)) == "" {
			t.Errorf("Russian page %s is empty", rel)
		}
	}

	// 3. Verify generated sidebar includes EN, RU, and all 7 Tier-2 locales.
	sbRaw, err := os.ReadFile(sidebarPath)
	if err != nil {
		t.Fatalf("read sidebar: %v", err)
	}
	var sb VPGeneratedSidebar
	if err := json.Unmarshal(sbRaw, &sb); err != nil {
		t.Fatalf("unmarshal sidebar: %v", err)
	}
	if len(sb.Guide) != 8 || len(sb.RuGuide) != 8 {
		t.Errorf("expected 8 EN and 8 RU guide sidebar items, got en=%d ru=%d", len(sb.Guide), len(sb.RuGuide))
	}
	if len(sb.Concepts) != 5 || len(sb.RuConcepts) != 5 {
		t.Errorf("expected 5 EN and 5 RU concept sidebar items, got en=%d ru=%d", len(sb.Concepts), len(sb.RuConcepts))
	}
	if sb.RuGuide[0].Link != "/ru/guide/getting-started" {
		t.Errorf("unexpected first RU guide link: %q", sb.RuGuide[0].Link)
	}

	// 4. Verify all 7 Tier-2 locales have localized landings, all 3 starter guides, and sidebar entries.
	assertTier2LocalesAndGuides(t, outDir, sb)

	// 5. Walk every generated markdown file and ensure ZERO dead internal links.
	assertNoDeadInternalLinks(t, outDir)
}

func assertTier2LocalesAndGuides(t *testing.T, outDir string, sb VPGeneratedSidebar) {
	t.Helper()
	specs := tier2LocaleSpecs()
	if len(specs) != 7 {
		t.Fatalf("expected 7 Tier-2 locales, got %d", len(specs))
	}
	for _, loc := range specs {
		landingRel := filepath.Join(outDir, loc.Code, "index.md")
		landingRaw, err := os.ReadFile(landingRel)
		if err != nil {
			t.Fatalf("missing Tier-2 landing %s/index.md: %v", loc.Code, err)
		}
		landing := string(landingRaw)
		wantLanding := []string{
			"layout: home",
			loc.HeroText,
			"vrn demo --open",
			"/" + loc.Code + "/guide/getting-started",
			"/" + loc.Code + "/guide/sliding-desk",
			"/" + loc.Code + "/guide/coordinator",
			"/guide/downloads",
			"/ru/",
		}
		for _, want := range wantLanding {
			if !strings.Contains(landing, want) {
				t.Errorf("%s/index.md missing %q", loc.Code, want)
			}
		}

		for _, slug := range tier2GuideSlugs {
			guideRel := filepath.Join(outDir, loc.Code, "guide", slug+".md")
			guideRaw, err := os.ReadFile(guideRel)
			if err != nil {
				t.Fatalf("missing Tier-2 guide %s/guide/%s.md: %v", loc.Code, slug, err)
			}
			guideText := string(guideRaw)
			wantSrc := "docs/i18n/" + loc.Code + "/guide/" + slug + ".md"
			if !strings.Contains(guideText, wantSrc) {
				t.Errorf("%s/guide/%s.md missing source reference %q", loc.Code, slug, wantSrc)
			}
			if !strings.Contains(guideText, `text="`+loc.GuideBadge+`"`) {
				t.Errorf("%s/guide/%s.md missing badge %q", loc.Code, slug, loc.GuideBadge)
			}
		}

		items := sb.Tier2Guides[loc.Code]
		if len(items) != 3 {
			t.Errorf("expected 3 sidebar guides for %s, got %d: %+v", loc.Code, len(items), items)
			continue
		}
		for i, slug := range tier2GuideSlugs {
			wantLink := "/" + loc.Code + "/guide/" + slug
			if items[i].Link != wantLink {
				t.Errorf("sidebar %s[%d].Link = %q, want %q", loc.Code, i, items[i].Link, wantLink)
			}
		}
	}
}

func assertNoDeadInternalLinks(t *testing.T, outDir string) {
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
			var expected string
			switch {
			case pathOnly == "/":
				expected = filepath.Join(outDir, "index.md")
			case strings.HasSuffix(pathOnly, "/"):
				expected = filepath.Join(outDir, filepath.FromSlash(strings.TrimPrefix(pathOnly, "/")), "index.md")
			default:
				expected = filepath.Join(outDir, filepath.FromSlash(strings.TrimPrefix(pathOnly, "/"))+".md")
			}
			if _, statErr := os.Stat(expected); statErr != nil {
				relSrc, _ := filepath.Rel(outDir, fullPath)
				t.Errorf("dead internal link in %s: %q (expected %s)", relSrc, target, expected)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk outDir: %v", err)
	}
}
