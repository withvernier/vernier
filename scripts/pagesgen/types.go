//go:build pagesgen

package pagesgen

import (
	"flag"
	"fmt"
	"html/template"
	"os"
	"regexp"
	"strings"
)

const DefaultGitHubRepo = "withvernier/vernier"

type Config struct {
	RootDir     string
	OutDir      string
	GitHubRepo  string
	SidebarPath string
}

type Stats struct {
	ComponentCount   int
	ContainerCount   int
	RelationCount    int
	TraceCount       int
	SpecCount        int
	RequirementCount int
	ScenarioCount    int
	ADRCount         int
	AcceptedADRCount int
	ProposedADRCount int
	PagesWritten     int
}

type archManifest struct {
	System     archNamed       `yaml:"system"`
	People     []archNamed     `yaml:"people"`
	External   []archNamed     `yaml:"external"`
	Containers []archNamed     `yaml:"containers"`
	Components []archComponent `yaml:"components"`
	Relations  []archRelation  `yaml:"relations"`
	Traces     []archTrace     `yaml:"traces"`
}

type archNamed struct {
	ID   string `yaml:"id"`
	Name string `yaml:"name"`
}

type archComponent struct {
	ID           string   `yaml:"id"`
	Name         string   `yaml:"name"`
	Container    string   `yaml:"container"`
	Code         []string `yaml:"code"`
	Capabilities []string `yaml:"capabilities"`
}

type archRelation struct {
	From  string `yaml:"from"`
	To    string `yaml:"to"`
	Label string `yaml:"label"`
}

type archTrace struct {
	Component string `yaml:"component"`
	File      string `yaml:"file"`
	Symbol    string `yaml:"symbol"`
	Test      string `yaml:"test"`
}

type adrFrontmatter struct {
	Status       string   `yaml:"status"`
	AffectsC4    []string `yaml:"affects_c4"`
	Capabilities []string `yaml:"capabilities"`
}

type adrDoc struct {
	ID           string
	Slug         string
	SrcRel       string
	Title        string
	Status       string
	AffectsC4    []string
	Capabilities []string
	Summary      string
	BodyMarkdown string
}

type specDoc struct {
	Name             string
	SrcRel           string
	Title            string
	Purpose          string
	RequirementCount int
	ScenarioCount    int
	BodyMarkdown     string
}

type LinkContext struct {
	GitHubRepo string
	ADRByFile  map[string]string // filename e.g. ADR-0001-git-and-decisions.md -> ADR-0001
	SpecSet    map[string]bool   // spec dir name -> true
}

type navItem struct {
	Key   string
	Label string
	Href  string
}

type layoutData struct {
	PageTitle   string
	Description string
	ActiveNav   string
	RootPrefix  string
	GitHubRepo  string
	NavItems    []navItem
	Body        template.HTML
}

type VPSidebarItem struct {
	Text string `json:"text"`
	Link string `json:"link"`
}

type VPGeneratedSidebar struct {
	Guide      []VPSidebarItem `json:"guide"`
	Concepts   []VPSidebarItem `json:"concepts"`
	Research   []VPSidebarItem `json:"research"`
	Specs      []VPSidebarItem `json:"specs"`
	ADRs       []VPSidebarItem `json:"adrs"`
	Dev        []VPSidebarItem `json:"dev"`
	RuGuide     []VPSidebarItem            `json:"ruGuide,omitempty"`
	RuConcepts  []VPSidebarItem            `json:"ruConcepts,omitempty"`
	Tier2Guides map[string][]VPSidebarItem `json:"tier2Guides,omitempty"`
}

type portalData struct {
	cfg               Config
	arch              archManifest
	specs             []specDoc
	adrs              []adrDoc
	adrReadmeMD       string
	readmeMD          string
	agentMD           string
	c4MD              string
	changelogMD       string
	lctx              LinkContext
	stats             Stats
	guideSidebar      []VPSidebarItem
	conceptsSidebar   []VPSidebarItem
	researchSidebar   []VPSidebarItem
	ruGuideSidebar     []VPSidebarItem
	ruConceptsSidebar  []VPSidebarItem
	tier2GuideSidebars map[string][]VPSidebarItem
}

var (
	adrIDRe        = regexp.MustCompile(`^(ADR-\d{4})`)
	inlineLinkRe   = regexp.MustCompile(`\[([^\]]+)\]\(([^)\s]+)\)`)
	inlineBoldRe   = regexp.MustCompile(`\*\*([^*]+)\*\*`)
	inlineItalicRe = regexp.MustCompile(`\*([^*\n]+)\*`)
	orderedListRe  = regexp.MustCompile(`^\d+\.\s+(.*)$`)
	tableSepCellRe = regexp.MustCompile(`^:?-{2,}:?$`)
	alertPrefixRe  = regexp.MustCompile(`^\[!(NOTE|TIP|IMPORTANT|WARNING|CAUTION)\]\s*(.*)$`)
	vueTagRe       = regexp.MustCompile(`<(/?)([A-Za-zА-Яа-яЁё][A-Za-zА-Яа-яЁё0-9._:-]*)([^>\n]*)>`)
	allowedVueTags = map[string]bool{
		"Badge":   true,
		"a":       true,
		"br":      true,
		"details": true,
		"summary": true,
		"sup":     true,
		"sub":     true,
		"kbd":     true,
		"img":     true,
		"div":     true,
		"span":    true,
	}
)

func RunCLI() {
	rootDir := flag.String("root", ".", "Repository root directory")
	outDir := flag.String("out", "_site", "Output directory for generated static site")
	repo := flag.String("repo", DefaultGitHubRepo, "GitHub repository owner/name")
	format := flag.String("format", "html", "Output format: html or vitepress")
	sidebar := flag.String("sidebar", "", "Optional path for VitePress generated-sidebar.json")
	flag.Parse()

	cfg := Config{
		RootDir:     *rootDir,
		OutDir:      *outDir,
		GitHubRepo:  *repo,
		SidebarPath: *sidebar,
	}

	var (
		stats Stats
		err   error
	)
	switch strings.ToLower(strings.TrimSpace(*format)) {
	case "", "html":
		stats, err = GenerateSite(cfg)
	case "vitepress":
		stats, err = GenerateVitePressDocs(cfg)
	default:
		err = fmt.Errorf("unsupported -format %q (expected html or vitepress)", *format)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "gen_pages: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("Generated Vernier Pages (%s) in %s: %d pages (%d C4 components, %d specs, %d ADRs, %d traces)\n",
		*format, *outDir, stats.PagesWritten, stats.ComponentCount, stats.SpecCount, stats.ADRCount, stats.TraceCount)
}
