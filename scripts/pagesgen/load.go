//go:build pagesgen

package pagesgen

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

func loadPortalData(cfg Config) (*portalData, error) {
	if strings.TrimSpace(cfg.RootDir) == "" {
		cfg.RootDir = "."
	}
	if strings.TrimSpace(cfg.OutDir) == "" {
		return nil, fmt.Errorf("output directory is required")
	}
	if strings.TrimSpace(cfg.GitHubRepo) == "" {
		cfg.GitHubRepo = DefaultGitHubRepo
	}

	arch, err := loadArchitecture(filepath.Join(cfg.RootDir, "openspec", "architecture.yaml"))
	if err != nil {
		return nil, fmt.Errorf("load architecture: %w", err)
	}
	specs, err := loadSpecs(filepath.Join(cfg.RootDir, "openspec", "specs"))
	if err != nil {
		return nil, fmt.Errorf("load specs: %w", err)
	}
	adrs, err := loadADRs(filepath.Join(cfg.RootDir, "docs", "adr"))
	if err != nil {
		return nil, fmt.Errorf("load ADRs: %w", err)
	}

	lctx := LinkContext{
		GitHubRepo: cfg.GitHubRepo,
		ADRByFile:  make(map[string]string, len(adrs)),
		SpecSet:    make(map[string]bool, len(specs)),
	}
	for _, a := range adrs {
		lctx.ADRByFile[path.Base(a.SrcRel)] = a.ID
	}
	for _, s := range specs {
		lctx.SpecSet[s.Name] = true
	}

	stats := Stats{
		ComponentCount: len(arch.Components),
		ContainerCount: len(arch.Containers),
		RelationCount:  len(arch.Relations),
		TraceCount:     len(arch.Traces),
		SpecCount:      len(specs),
		ADRCount:       len(adrs),
	}
	for _, s := range specs {
		stats.RequirementCount += s.RequirementCount
		stats.ScenarioCount += s.ScenarioCount
	}
	for _, a := range adrs {
		switch strings.ToLower(strings.TrimSpace(a.Status)) {
		case "accepted":
			stats.AcceptedADRCount++
		case "proposed":
			stats.ProposedADRCount++
		}
	}

	return &portalData{
		cfg:         cfg,
		arch:        arch,
		specs:       specs,
		adrs:        adrs,
		adrReadmeMD: readOptionalFile(filepath.Join(cfg.RootDir, "docs", "adr", "README.md")),
		agentMD:     readOptionalFile(filepath.Join(cfg.RootDir, "docs", "agent.md")),
		c4MD:        readOptionalFile(filepath.Join(cfg.RootDir, "docs", "c4.md")),
		changelogMD: readOptionalFile(filepath.Join(cfg.RootDir, "CHANGELOG.md")),
		lctx:        lctx,
		stats:       stats,
	}, nil
}

func loadArchitecture(filePath string) (archManifest, error) {
	raw, err := os.ReadFile(filePath)
	if err != nil {
		return archManifest{}, err
	}
	var m archManifest
	if err := yaml.Unmarshal(raw, &m); err != nil {
		return archManifest{}, err
	}
	return m, nil
}

func loadSpecs(specsDir string) ([]specDoc, error) {
	entries, err := os.ReadDir(specsDir)
	if err != nil {
		return nil, err
	}
	var out []specDoc
	for _, ent := range entries {
		if !ent.IsDir() {
			continue
		}
		name := ent.Name()
		specPath := filepath.Join(specsDir, name, "spec.md")
		raw, err := os.ReadFile(specPath)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return nil, err
		}
		content := strings.ReplaceAll(string(raw), "\r\n", "\n")
		title := extractFirstHeading(content)
		if title == "" {
			title = name + " Specification"
		}
		purpose := extractSectionFirstParagraph(content, "Purpose")
		reqCount, scnCount := countSpecItems(content)
		out = append(out, specDoc{
			Name:             name,
			SrcRel:           path.Join("openspec", "specs", name, "spec.md"),
			Title:            title,
			Purpose:          purpose,
			RequirementCount: reqCount,
			ScenarioCount:    scnCount,
			BodyMarkdown:     stripFirstH1(content),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func loadADRs(adrDir string) ([]adrDoc, error) {
	entries, err := os.ReadDir(adrDir)
	if err != nil {
		return nil, err
	}
	var out []adrDoc
	for _, ent := range entries {
		if ent.IsDir() || !strings.HasSuffix(ent.Name(), ".md") || !strings.HasPrefix(ent.Name(), "ADR-") {
			continue
		}
		m := adrIDRe.FindStringSubmatch(ent.Name())
		if len(m) < 2 {
			continue
		}
		id := m[1]
		raw, err := os.ReadFile(filepath.Join(adrDir, ent.Name()))
		if err != nil {
			return nil, err
		}
		content := strings.ReplaceAll(string(raw), "\r\n", "\n")
		fm, body := parseFrontmatter(content)
		title := extractFirstHeading(body)
		if title == "" {
			title = id
		}
		summary := extractADRSummary(body)
		status := strings.TrimSpace(fm.Status)
		if status == "" {
			status = "proposed"
		}
		out = append(out, adrDoc{
			ID:           id,
			Slug:         strings.TrimSuffix(ent.Name(), ".md"),
			SrcRel:       path.Join("docs", "adr", ent.Name()),
			Title:        title,
			Status:       status,
			AffectsC4:    fm.AffectsC4,
			Capabilities: fm.Capabilities,
			Summary:      summary,
			BodyMarkdown: stripFirstH1(body),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func parseFrontmatter(content string) (adrFrontmatter, string) {
	var fm adrFrontmatter
	if !strings.HasPrefix(content, "---\n") {
		return fm, content
	}
	rest := content[4:]
	idx := strings.Index(rest, "\n---\n")
	if idx < 0 {
		return fm, content
	}
	fmRaw := rest[:idx]
	body := strings.TrimLeft(rest[idx+5:], "\n")
	_ = yaml.Unmarshal([]byte(fmRaw), &fm)
	return fm, body
}

type docFrontmatter struct {
	Title       string `yaml:"title"`
	Description string `yaml:"description"`
}

func stripOptionalDocFrontmatter(content string) (title, description, body string) {
	content = strings.TrimPrefix(content, "\uFEFF")
	if !strings.HasPrefix(content, "---\n") {
		return "", "", content
	}
	rest := content[4:]
	idx := strings.Index(rest, "\n---\n")
	if idx < 0 {
		return "", "", content
	}
	var fm docFrontmatter
	_ = yaml.Unmarshal([]byte(rest[:idx]), &fm)
	return strings.TrimSpace(fm.Title), strings.TrimSpace(fm.Description), strings.TrimLeft(rest[idx+5:], "\n")
}

func readOptionalFile(p string) string {
	raw, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	return strings.ReplaceAll(string(raw), "\r\n", "\n")
}

func writeTextFile(p, content string) error {
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	return os.WriteFile(p, []byte(content), 0o644)
}

func extractFirstHeading(md string) string {
	for _, line := range strings.Split(md, "\n") {
		trim := strings.TrimSpace(line)
		if strings.HasPrefix(trim, "# ") {
			return strings.TrimSpace(strings.TrimPrefix(trim, "# "))
		}
	}
	return ""
}

func stripFirstH1(md string) string {
	lines := strings.Split(md, "\n")
	for i, line := range lines {
		trim := strings.TrimSpace(line)
		if trim == "" {
			continue
		}
		if strings.HasPrefix(trim, "# ") {
			return strings.TrimLeft(strings.Join(lines[i+1:], "\n"), "\n")
		}
		break
	}
	return md
}

func extractADRSummary(body string) string {
	if summary := extractSectionFirstBulletOrParagraph(body, "В трёх правилах"); summary != "" {
		return summary
	}
	if summary := extractSectionFirstParagraph(body, "Контекст"); summary != "" {
		return summary
	}
	return extractFirstParagraph(stripFirstH1(body))
}

func extractSectionFirstBulletOrParagraph(md, headingPrefix string) string {
	lines := strings.Split(md, "\n")
	inSec := false
	target := strings.ToLower(strings.TrimSpace(headingPrefix))
	var firstPara []string
	paraDone := false

	for _, line := range lines {
		trim := strings.TrimSpace(line)
		if strings.HasPrefix(trim, "## ") {
			h := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(trim, "## ")))
			if inSec {
				break
			}
			if h == target || strings.HasPrefix(h, target) {
				inSec = true
				continue
			}
		}
		if !inSec {
			continue
		}
		if strings.HasPrefix(trim, "### ") {
			break
		}
		if trim == "" {
			if len(firstPara) > 0 {
				paraDone = true
			}
			continue
		}
		if strings.HasPrefix(trim, "|") || strings.HasPrefix(trim, "```") {
			if len(firstPara) > 0 {
				paraDone = true
			}
			continue
		}
		if strings.HasPrefix(trim, "- ") || strings.HasPrefix(trim, "* ") {
			return cleanInlineMarkdown(strings.TrimSpace(trim[2:]))
		}
		if m := orderedListRe.FindStringSubmatch(trim); len(m) == 2 {
			return cleanInlineMarkdown(strings.TrimSpace(m[1]))
		}
		if !paraDone {
			firstPara = append(firstPara, trim)
		}
	}
	if len(firstPara) > 0 {
		return cleanInlineMarkdown(strings.Join(firstPara, " "))
	}
	return ""
}

func extractSectionFirstParagraph(md, heading string) string {
	lines := strings.Split(md, "\n")
	inSec := false
	var para []string
	target := strings.ToLower(strings.TrimSpace(heading))
	for _, line := range lines {
		trim := strings.TrimSpace(line)
		if strings.HasPrefix(trim, "## ") {
			h := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(trim, "## ")))
			if inSec {
				break
			}
			if h == target {
				inSec = true
				continue
			}
		}
		if !inSec {
			continue
		}
		if trim == "" {
			if len(para) > 0 {
				break
			}
			continue
		}
		if strings.HasPrefix(trim, "#") || strings.HasPrefix(trim, "|") || strings.HasPrefix(trim, "```") {
			if len(para) > 0 {
				break
			}
			continue
		}
		para = append(para, trim)
	}
	return cleanInlineMarkdown(strings.Join(para, " "))
}

func extractFirstParagraph(md string) string {
	var para []string
	for _, line := range strings.Split(md, "\n") {
		trim := strings.TrimSpace(line)
		if trim == "" {
			if len(para) > 0 {
				break
			}
			continue
		}
		if strings.HasPrefix(trim, "#") || strings.HasPrefix(trim, "|") || strings.HasPrefix(trim, "```") || strings.HasPrefix(trim, "---") {
			if len(para) > 0 {
				break
			}
			continue
		}
		para = append(para, trim)
	}
	return cleanInlineMarkdown(strings.Join(para, " "))
}

func cleanInlineMarkdown(s string) string {
	s = inlineLinkRe.ReplaceAllString(s, "$1")
	s = strings.ReplaceAll(s, "**", "")
	s = inlineItalicRe.ReplaceAllString(s, "$1")
	s = strings.ReplaceAll(s, "`", "")
	return strings.TrimSpace(s)
}

func countSpecItems(md string) (reqs, scns int) {
	for _, line := range strings.Split(md, "\n") {
		trim := strings.TrimSpace(line)
		if strings.HasPrefix(trim, "### Requirement:") {
			reqs++
		} else if strings.HasPrefix(trim, "#### Scenario:") {
			scns++
		}
	}
	return reqs, scns
}

func truncateText(s string, maxRunes int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= maxRunes {
		return string(r)
	}
	return strings.TrimSpace(string(r[:maxRunes-1])) + "…"
}

func extractMarkdownSection(md, heading string) string {
	lines := strings.Split(md, "\n")
	target := strings.ToLower(strings.TrimSpace(heading))
	inSec := false
	var out []string
	for _, line := range lines {
		trim := strings.TrimSpace(line)
		if strings.HasPrefix(trim, "## ") {
			h := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(trim, "## ")))
			if inSec {
				break
			}
			if h == target {
				inSec = true
				continue
			}
		}
		if inSec {
			out = append(out, line)
		}
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}
