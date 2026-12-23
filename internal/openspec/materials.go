package openspec

import (
	"cmp"
	"fmt"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
	"go.abhg.dev/goldmark/frontmatter"
)

// Stage identifies which phase of a task needs catalog materials.
type Stage string

const (
	StagePlanning       Stage = "planning"
	StageImplementation Stage = "implementation"
	StageReview         Stage = "review"
)

const unverifiedTestNote = "ссылка в каталоге не подтверждает прохождение теста"

// NormalizeStage maps aliases to canonical stage names.
func NormalizeStage(raw string) Stage {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "plan", "planning":
		return StagePlanning
	case "implement", "implementation":
		return StageImplementation
	case "review", "acceptance", "checks":
		return StageReview
	default:
		return StagePlanning
	}
}

// Material is one stage-selected catalog hint with provenance and open action.
type Material struct {
	Kind         string   `json:"kind"`
	ID           string   `json:"id,omitempty"`
	Title        string   `json:"title"`
	Path         string   `json:"path,omitempty"`
	Component    string   `json:"component,omitempty"`
	Container    string   `json:"container,omitempty"`
	Symbol       string   `json:"symbol,omitempty"`
	Code         []string `json:"code,omitempty"`
	Capabilities []string `json:"capabilities,omitempty"`
	Relations    []string `json:"relations,omitempty"`
	Requirements []string `json:"requirements,omitempty"`
	Requirement  string   `json:"requirement,omitempty"`
	Scenario     string   `json:"scenario,omitempty"`
	Status       string   `json:"status,omitempty"`
	Verified     *bool    `json:"verified,omitempty"`
	Note         string   `json:"note,omitempty"`
	Reason       string   `json:"reason"`
	Version      string   `json:"version"`
	Open         string   `json:"open"`
	Tier         string   `json:"tier,omitempty"`
	Freshness    string   `json:"freshness,omitempty"`
	Content      string   `json:"content,omitempty"`
	Truncated    bool     `json:"truncated,omitempty"`
	Body         string   `json:"-"`
	Pinned       bool     `json:"-"`
}

// MaterialQuery defines the focus for selecting catalog materials.
type MaterialQuery struct {
	Stage        Stage
	Paths        []string
	Capabilities []string
	ADRs         []string
	PartScoped   bool
	Version      string
	Limit        int
	Tier         string
	BudgetBytes  int
	UpdatedAt    map[string]time.Time
	Now          time.Time
	UShaped      bool
}

// MaterialSelection is the bounded, deterministic selection for one stage.
type MaterialSelection struct {
	Stage       Stage      `json:"stage"`
	Version     string     `json:"version,omitempty"`
	Tier        string     `json:"tier,omitempty"`
	BudgetBytes int        `json:"budget_bytes,omitempty"`
	UsedBytes   int        `json:"used_bytes,omitempty"`
	Components  []string   `json:"components,omitempty"`
	Items       []Material `json:"items"`
	Total       int        `json:"total"`
	Omitted     int        `json:"omitted"`
}

// BundleScope summarizes capabilities and ADRs declared in a frozen OpenSpec bundle.
type BundleScope struct {
	Change       string   `json:"change,omitempty"`
	Capabilities []string `json:"capabilities,omitempty"`
	ADRs         []string `json:"adrs,omitempty"`
}

// Scope extracts referenced capabilities and ADR identifiers from a frozen bundle.
func (b *Bundle) Scope() BundleScope {
	if b == nil {
		return BundleScope{}
	}
	scope := BundleScope{Change: b.Change}
	caps := map[string]bool{}
	adrs := map[string]bool{}
	prefix := "openspec/changes/" + b.Change + "/"
	for _, f := range b.Files {
		switch {
		case f.Path == prefix+"proposal.md":
			var p proposal
			if _, err := materialParseFrontmatter(f.Body, &p); err == nil {
				for _, id := range p.ADRs {
					if id = strings.TrimSpace(id); id != "" {
						adrs[id] = true
					}
				}
			}
		case decisionPath.MatchString(f.Path):
			if m := decisionPath.FindStringSubmatch(f.Path); m != nil {
				adrs[m[1]] = true
			}
		default:
			if rest, ok := strings.CutPrefix(f.Path, prefix+"specs/"); ok {
				capName := path.Dir(rest)
				if rest == capName+"/spec.md" && slug.MatchString(capName) {
					caps[capName] = true
				}
			}
		}
	}
	for c := range caps {
		scope.Capabilities = append(scope.Capabilities, c)
	}
	for id := range adrs {
		scope.ADRs = append(scope.ADRs, id)
	}
	slices.Sort(scope.Capabilities)
	slices.Sort(scope.ADRs)
	return scope
}

// Library builds a partial catalog directly from a frozen OpenSpec bundle when Git baseline docs are absent.
func (b *Bundle) Library() (Library, error) {
	if b == nil {
		return Library{}, fmt.Errorf("нет снимка OpenSpec")
	}
	var l Library
	hasManifest := false
	prefix := "openspec/changes/" + b.Change + "/"
	for _, f := range b.Files {
		switch {
		case f.Path == manifest:
			if err := decode(f.Body, &l.Architecture); err != nil {
				return Library{}, err
			}
			hasManifest = true
		case decisionPath.MatchString(f.Path):
			if a, err := materialParseADR(f); err == nil {
				l.ADRs = append(l.ADRs, DecisionDocument{ADR: a, Body: f.Body})
			}
		default:
			if rest, ok := strings.CutPrefix(f.Path, prefix+"specs/"); ok {
				capName := path.Dir(rest)
				if rest == capName+"/spec.md" && slug.MatchString(capName) {
					if reqs, err := requirements(f, true, nil); err == nil {
						l.Specs = append(l.Specs, SpecDocument{
							Spec:       Spec{Name: capName, Path: f.Path, Requirements: reqs},
							Body:       f.Body,
							Invariants: ParseSpecInvariants(capName, f.Body),
						})
					}
				}
			}
		}
	}
	if !hasManifest {
		return Library{}, fmt.Errorf("в снимке OpenSpec нет %s", manifest)
	}
	return l, nil
}

func cleanRelPath(p string) string {
	p = strings.TrimSpace(p)
	p = strings.TrimPrefix(p, "./")
	p = strings.TrimSuffix(p, "/")
	return p
}

func pathOverlaps(a, b string) bool {
	ca, cb := cleanRelPath(a), cleanRelPath(b)
	if ca == "" || cb == "" {
		return false
	}
	return ca == cb || strings.HasPrefix(ca, cb+"/") || strings.HasPrefix(cb, ca+"/")
}

func uniqueClean(items []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, raw := range items {
		v := strings.TrimSpace(raw)
		if v == "" || seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	return out
}

func specFromPath(p string) string {
	clean := cleanRelPath(p)
	if m := specPath.FindStringSubmatch(clean); m != nil {
		return m[1]
	}
	if _, rest, ok := strings.Cut(clean, "/specs/"); ok {
		capName, tail, _ := strings.Cut(rest, "/")
		if slug.MatchString(capName) && (tail == "" || tail == "spec.md") {
			return capName
		}
	}
	return ""
}

func adrFromPath(p string) string {
	clean := cleanRelPath(p)
	if m := decisionPath.FindStringSubmatch(clean); m != nil {
		return m[1]
	}
	return ""
}

type compMatchInfo struct {
	partPath string
	codePath string
	exact    bool
}

type rankedMaterial struct {
	rank int
	item Material
}

func sortRanked(in []rankedMaterial) []Material {
	slices.SortStableFunc(in, func(a, b rankedMaterial) int {
		if c := cmp.Compare(a.rank, b.rank); c != 0 {
			return c
		}
		return cmp.Compare(a.item.ID, b.item.ID)
	})
	out := make([]Material, len(in))
	for i, r := range in {
		out[i] = r.item
	}
	return out
}

// balanceAndLimit keeps both primary and secondary groups visible under a tight budget.
func balanceAndLimit(primary, secondary []Material, limit int) ([]Material, int, int) {
	total := len(primary) + len(secondary)
	if limit <= 0 || total <= limit {
		out := make([]Material, 0, total)
		out = append(out, primary...)
		out = append(out, secondary...)
		return out, total, 0
	}
	if len(primary) == 0 {
		return secondary[:limit], total, total - limit
	}
	if len(secondary) == 0 {
		return primary[:limit], total, total - limit
	}
	pCap := (limit + 1) / 2
	sCap := limit - pCap
	if len(primary) < pCap {
		sCap += pCap - len(primary)
		pCap = len(primary)
	}
	if len(secondary) < sCap {
		pCap = min(len(primary), pCap+(sCap-len(secondary)))
		sCap = len(secondary)
	}
	out := make([]Material, 0, pCap+sCap)
	out = append(out, primary[:pCap]...)
	out = append(out, secondary[:sCap]...)
	return out, total, total - len(out)
}

type materialMarkdownAST struct {
	root           ast.Node
	src            []byte
	yaml           string
	hasFrontmatter bool
}

var (
	materialYAMLFrontmatterFormat = frontmatter.Format{
		Name:  "YAML",
		Delim: '-',
		Unmarshal: func(raw []byte, dst any) error {
			*dst.(*string) = string(raw)
			return nil
		},
	}
	materialFrontmatterParser = goldmark.New(
		goldmark.WithExtensions(
			extension.Table,
			&frontmatter.Extender{Formats: []frontmatter.Format{materialYAMLFrontmatterFormat}},
		),
	).Parser()
	materialMarkdownParser = goldmark.New(
		goldmark.WithExtensions(extension.Table),
	).Parser()
)

func materialParseMarkdown(body string, allowLooseFrontmatter bool) materialMarkdownAST {
	norm := strings.TrimPrefix(body, "\uFEFF")
	norm = strings.TrimSuffix(strings.ReplaceAll(norm, "\r\n", "\n"), "\r")
	candidate := norm
	if allowLooseFrontmatter {
		candidate = materialTrimLeadingBlankLines(norm)
	}
	if doc, ok := materialTryParseFrontmatter(candidate); ok {
		return doc
	}
	if allowLooseFrontmatter {
		if rewritten, ok := materialRewriteYAMLDocEnd(candidate); ok {
			if doc, parsed := materialTryParseFrontmatter(rewritten); parsed {
				return doc
			}
		}
	}
	src := []byte(norm)
	return materialMarkdownAST{
		root: materialMarkdownParser.Parse(text.NewReader(src)),
		src:  src,
	}
}

func materialTryParseFrontmatter(candidate string) (materialMarkdownAST, bool) {
	const delim = "---"
	if !strings.HasPrefix(candidate, delim+"\n") {
		return materialMarkdownAST{}, false
	}
	ctx := parser.NewContext()
	src := []byte(candidate)
	root := materialFrontmatterParser.Parse(text.NewReader(src), parser.WithContext(ctx))
	var rawYAML string
	meta := frontmatter.Get(ctx)
	if meta == nil || meta.Decode(&rawYAML) != nil {
		return materialMarkdownAST{}, false
	}
	end := len(delim) + 1 + len(rawYAML)
	if end > len(candidate) || (candidate[end:] != delim && !strings.HasPrefix(candidate[end:], delim+"\n")) {
		return materialMarkdownAST{}, false
	}
	return materialMarkdownAST{
		root:           root,
		src:            src,
		yaml:           rawYAML,
		hasFrontmatter: true,
	}, true
}

func materialTrimLeadingBlankLines(s string) string {
	for {
		idx := strings.IndexByte(s, '\n')
		if idx < 0 {
			if strings.TrimSpace(s) == "" {
				return ""
			}
			return s
		}
		if strings.TrimSpace(s[:idx]) != "" {
			return s
		}
		s = s[idx+1:]
	}
}

func materialRewriteYAMLDocEnd(candidate string) (string, bool) {
	if !strings.HasPrefix(candidate, "---\n") {
		return "", false
	}
	pos := len("---\n")
	for pos < len(candidate) {
		rel := strings.IndexByte(candidate[pos:], '\n')
		end := len(candidate)
		if rel >= 0 {
			end = pos + rel
		}
		if candidate[pos:end] == "..." {
			return candidate[:pos] + "---" + candidate[end:], true
		}
		if rel < 0 {
			break
		}
		pos = end + 1
	}
	return "", false
}

func materialHeadingLinesText(h *ast.Heading, src []byte) string {
	var parts []string
	for i := 0; i < h.Lines().Len(); i++ {
		seg := h.Lines().At(i)
		if s := strings.TrimSpace(string(seg.Value(src))); s != "" {
			parts = append(parts, s)
		}
	}
	return strings.Join(parts, " ")
}

func materialParseFrontmatter(body string, out any) (materialMarkdownAST, error) {
	doc := materialParseMarkdown(body, false)
	if !doc.hasFrontmatter {
		return materialMarkdownAST{}, fmt.Errorf("нужны метаданные YAML и заголовок")
	}
	h, ok := doc.root.FirstChild().(*ast.Heading)
	if !ok || h.Level != 1 || materialHeadingLinesText(h, doc.src) == "" {
		return materialMarkdownAST{}, fmt.Errorf("нужны метаданные YAML и заголовок")
	}
	if err := decode(doc.yaml, out); err != nil {
		return materialMarkdownAST{}, err
	}
	return doc, nil
}

func materialParseADRBody(id, body string) (ADR, error) {
	var a ADR
	doc, err := materialParseFrontmatter(body, &a)
	if err != nil {
		return a, err
	}
	h := doc.root.FirstChild().(*ast.Heading)
	title, ok := strings.CutPrefix(materialHeadingLinesText(h, doc.src), id+": ")
	title = strings.TrimSpace(title)
	if !ok || title == "" || len(a.Affects) == 0 || len(a.Capabilities) == 0 || !isValidADRStatus(a.Status) {
		return a, fmt.Errorf("проверьте номер, заголовок, статус и связи с C4 и OpenSpec")
	}
	a.ID = id
	a.Title = title
	return a, nil
}

func materialParseADR(f File) (ADR, error) {
	var a ADR
	m := decisionPath.FindStringSubmatch(f.Path)
	if m == nil {
		return a, fmt.Errorf("некорректное имя ADR %q", f.Path)
	}
	a, err := materialParseADRBody(m[1], f.Body)
	if err != nil {
		return ADR{}, fmt.Errorf("%s: %w", f.Path, err)
	}
	a.Path = f.Path
	return a, nil
}
