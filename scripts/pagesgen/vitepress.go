//go:build pagesgen

package pagesgen

import (
	"encoding/json"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
)

const defaultLogoSVG = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64" fill="none">
  <rect width="64" height="64" rx="16" fill="#17181C"/>
  <rect x="1" y="1" width="62" height="62" rx="15" stroke="#FFFFFF" stroke-opacity="0.1" stroke-width="1.5"/>
  <path d="M21 21.5C21 18.4624 23.4624 16 26.5 16H37.5C40.5376 16 43 18.4624 43 21.5V24.5H37.5V21.5H26.5V42.5H37.5V39.5H43V42.5C43 45.5376 40.5376 48 37.5 48H26.5C23.4624 48 21 45.5376 21 42.5V21.5Z" fill="#F6F5F2"/>
  <rect x="46.5" y="19" width="3.5" height="26" rx="1.75" fill="#F6F5F2" fill-opacity="0.28"/>
  <circle cx="40.5" cy="32" r="4.25" fill="#3B9A78"/>
</svg>
`

func GenerateVitePressDocs(cfg Config) (Stats, error) {
	data, err := loadPortalData(cfg)
	if err != nil {
		return Stats{}, err
	}
	if err := os.RemoveAll(data.cfg.OutDir); err != nil {
		return Stats{}, fmt.Errorf("clean output dir: %w", err)
	}
	if err := os.MkdirAll(filepath.Join(data.cfg.OutDir, "public"), 0o755); err != nil {
		return Stats{}, fmt.Errorf("mkdir public: %w", err)
	}
	if err := writeVitePressPublicAssets(data.cfg.RootDir, data.cfg.OutDir); err != nil {
		return Stats{}, err
	}
	if err := writeVitePressCorePages(data); err != nil {
		return Stats{}, err
	}
	if err := writeVitePressGuidePages(data); err != nil {
		return Stats{}, err
	}
	if err := writeVitePressConceptPages(data); err != nil {
		return Stats{}, err
	}
	if err := writeVitePressResearchPages(data); err != nil {
		return Stats{}, err
	}
	if err := writeVitePressCatalogPages(data); err != nil {
		return Stats{}, err
	}
	if err := writeVitePressDevPages(data); err != nil {
		return Stats{}, err
	}
	if err := writeVitePressLocalePages(data); err != nil {
		return Stats{}, err
	}
	if err := writeVitePressSidebar(data); err != nil {
		return Stats{}, err
	}
	return data.stats, nil
}

func writeVitePressPublicAssets(rootDir, outDir string) error {
	logoContent := readOptionalFile(filepath.Join(rootDir, "docs-site", "public", "logo.svg"))
	if strings.TrimSpace(logoContent) == "" {
		logoContent = defaultLogoSVG
	}
	if err := writeTextFile(filepath.Join(outDir, "public", "logo.svg"), logoContent); err != nil {
		return err
	}
	return writeTextFile(filepath.Join(outDir, "public", ".nojekyll"), "")
}

func writeVitePressMD(data *portalData, relPath, content string) error {
	if err := writeTextFile(filepath.Join(data.cfg.OutDir, filepath.FromSlash(relPath)), content); err != nil {
		return err
	}
	data.stats.PagesWritten++
	return nil
}

func writeVitePressCorePages(data *portalData) error {
	if err := writeVitePressMD(data, "index.md", buildVitePressHomeENMD(data.arch, data.stats, data.lctx)); err != nil {
		return err
	}
	return writeVitePressMD(data, "architecture/index.md", buildVitePressArchitectureMD(data.arch, data.adrs, data.c4MD, data.lctx))
}

func writeVitePressCatalogPages(data *portalData) error {
	if err := writeVitePressMD(data, "specs/index.md", buildVitePressSpecsIndexMD(data.arch, data.specs, data.adrs)); err != nil {
		return err
	}
	for _, s := range data.specs {
		if err := writeVitePressMD(data, path.Join("specs", s.Name+".md"), buildVitePressSpecDetailMD(s, data.arch, data.adrs, data.lctx)); err != nil {
			return err
		}
	}
	if err := writeVitePressMD(data, "adr/index.md", buildVitePressADRIndexMD(data.adrs, data.stats, data.adrReadmeMD, data.lctx)); err != nil {
		return err
	}
	for _, a := range data.adrs {
		if err := writeVitePressMD(data, path.Join("adr", a.ID+".md"), buildVitePressADRDetailMD(a, data.lctx)); err != nil {
			return err
		}
	}
	return nil
}

func writeVitePressSidebar(data *portalData) error {
	sidebar := VPGeneratedSidebar{
		Guide:      data.guideSidebar,
		Concepts:   data.conceptsSidebar,
		Research:   data.researchSidebar,
		Specs:      make([]VPSidebarItem, 0, len(data.specs)),
		ADRs:       make([]VPSidebarItem, 0, len(data.adrs)),
		Dev:         buildVitePressDevSidebar(),
		RuGuide:     data.ruGuideSidebar,
		RuConcepts:  data.ruConceptsSidebar,
		Tier2Guides: data.tier2GuideSidebars,
	}
	for _, s := range data.specs {
		sidebar.Specs = append(sidebar.Specs, VPSidebarItem{
			Text: s.Name,
			Link: "/specs/" + s.Name,
		})
	}
	for _, a := range data.adrs {
		sidebar.ADRs = append(sidebar.ADRs, VPSidebarItem{
			Text: sidebarADRLabel(a),
			Link: "/adr/" + a.ID,
		})
	}
	sidebarJSON, err := json.MarshalIndent(sidebar, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal sidebar json: %w", err)
	}
	sidebarPath := strings.TrimSpace(data.cfg.SidebarPath)
	if sidebarPath == "" {
		sidebarPath = filepath.Join(data.cfg.OutDir, "generated-sidebar.json")
	}
	if err := writeTextFile(sidebarPath, string(sidebarJSON)+"\n"); err != nil {
		return fmt.Errorf("write sidebar json: %w", err)
	}
	return nil
}

func sidebarADRLabel(a adrDoc) string {
	title := strings.TrimSpace(a.Title)
	if strings.HasPrefix(title, a.ID+":") {
		title = strings.TrimSpace(strings.TrimPrefix(title, a.ID+":"))
	} else if strings.HasPrefix(title, a.ID) {
		title = strings.TrimSpace(strings.TrimPrefix(title, a.ID))
	}
	if title == "" {
		return a.ID
	}
	return a.ID + ": " + truncateText(title, 44)
}

func yamlQuote(s string) string {
	b, _ := json.Marshal(strings.TrimSpace(s))
	return string(b)
}

func adrBadgeType(status string) string {
	if strings.EqualFold(strings.TrimSpace(status), "accepted") {
		return "tip"
	}
	return "warning"
}

func escapeMDTableCell(s string) string {
	s = strings.ReplaceAll(s, "|", `\|`)
	s = strings.ReplaceAll(s, "\n", " ")
	return strings.TrimSpace(s)
}
