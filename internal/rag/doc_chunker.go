package rag

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"maps"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
	"go.abhg.dev/goldmark/frontmatter"
)

const (
	// TrustZoneConfirmed marks repository-verified confirmed knowledge eligible for indexing.
	TrustZoneConfirmed = "confirmed"

	// Document priority tiers for hybrid ranking.
	TierActiveSpec = "active_spec"
	TierADR        = "adr"
	TierDoc        = "doc"
	TierChange     = "change"
	TierArchive    = "archive"

	maxChunkRunes = 1600
)

// DocChunk is a section-level, content-addressed piece of a confirmed repository document.
type DocChunk struct {
	Path          string
	URI           string
	Title         string
	Heading       string
	SectionAnchor string
	Body          string
	ContentSHA256 string
	TrustZone     string
	DocTier       string
	Version       string
	ChunkIndex    int
}

// ClassifyDocTier assigns a freshness/authority tier from a repository-relative path.
func ClassifyDocTier(docPath string) string {
	p := strings.TrimPrefix(strings.ReplaceAll(strings.TrimSpace(docPath), "\\", "/"), "/")
	switch {
	case strings.HasPrefix(p, "openspec/specs/") || p == "openspec/architecture.yaml":
		return TierActiveSpec
	case strings.HasPrefix(p, "docs/adr/"):
		return TierADR
	case strings.HasPrefix(p, "openspec/changes/archive/"):
		return TierArchive
	case strings.HasPrefix(p, "openspec/changes/"):
		return TierChange
	default:
		return TierDoc
	}
}

// TierWeight returns the ranking multiplier favoring current specifications and ADRs over archives.
func TierWeight(tier string) float64 {
	switch tier {
	case TierActiveSpec:
		return 1.20
	case TierADR:
		return 1.12
	case TierDoc:
		return 1.00
	case TierChange:
		return 0.85
	case TierArchive:
		return 0.65
	default:
		return 1.00
	}
}

// ChunkFiles deterministically splits repository documents into content-addressed chunks.
func ChunkFiles(files map[string]string, scope, version string) []DocChunk {
	prefix := normalizeFallbackScope(scope)
	keys := slices.Sorted(maps.Keys(files))
	var out []DocChunk
	for _, p := range keys {
		cleanPath := strings.TrimPrefix(p, "/")
		chunks := ChunkDocument(Document{
			Path:    cleanPath,
			URI:     prefix + cleanPath,
			Body:    files[p],
			Version: version,
		})
		out = append(out, chunks...)
	}
	return out
}

// ChunkDocument splits a Markdown/YAML document by headings (##, ###, ####) and paragraph bounds.
func ChunkDocument(doc Document) []DocChunk {
	body := normalizeText(doc.Body)
	if strings.TrimSpace(body) == "" || !utf8.ValidString(body) || strings.IndexByte(body, 0) >= 0 {
		return nil
	}
	cleanPath := strings.TrimPrefix(strings.TrimSpace(doc.Path), "/")
	if cleanPath == "" {
		return nil
	}
	headings := scanHeadings(body)
	title := strings.TrimSpace(strings.TrimPrefix(doc.Title, "\ufeff"))
	if title == "" {
		title = firstMarkdownTitle(body, cleanPath, headings)
	}
	uri := strings.TrimSpace(doc.URI)
	if uri == "" {
		uri = defaultDocumentURI(cleanPath)
	}
	tier := ClassifyDocTier(cleanPath)

	sections := splitMarkdownSections(body, title, headings)
	if len(sections) == 0 {
		return nil
	}

	var chunks []DocChunk
	idx := 0
	for _, sec := range sections {
		for _, piece := range splitOversizedText(sec.body, maxChunkRunes) {
			trimmed := strings.TrimSpace(piece)
			if trimmed == "" {
				continue
			}
			heading := strings.TrimSpace(sec.heading)
			if heading == "" {
				heading = title
			}
			chunks = append(chunks, DocChunk{
				Path:          cleanPath,
				URI:           uri,
				Title:         title,
				Heading:       heading,
				SectionAnchor: slugifyAnchor(sec.leafHeading),
				Body:          trimmed,
				ContentSHA256: chunkContentHash(cleanPath, heading, trimmed),
				TrustZone:     TrustZoneConfirmed,
				DocTier:       tier,
				Version:       doc.Version,
				ChunkIndex:    idx,
			})
			idx++
		}
	}
	return chunks
}

type markdownSection struct {
	heading     string
	leafHeading string
	body        string
}

func splitMarkdownSections(body, fallbackTitle string, headings []headingHit) []markdownSection {
	var sections []markdownSection
	start := 0
	heading, leaf := fallbackTitle, fallbackTitle
	flush := func(end int) {
		if content := strings.TrimSpace(body[start:end]); content != "" {
			sections = append(sections, markdownSection{heading: heading, leafHeading: leaf, body: content})
		}
	}
	for _, hit := range headings {
		if hit.level > 4 {
			continue
		}
		if hit.level >= 2 {
			flush(hit.offset)
			start = hit.offset
		}
		heading, leaf = hit.sectionPath, hit.heading
	}
	flush(len(body))
	return sections
}

func init() {
	headingASTParser.AddOptions(parser.WithBlockParsers(util.Prioritized(
		closedFrontmatterParser{BlockParser: &frontmatter.Parser{}}, 0,
	)))
}

type closedFrontmatterParser struct{ parser.BlockParser }

func (p closedFrontmatterParser) Open(parent ast.Node, r text.Reader, pc parser.Context) (ast.Node, parser.State) {
	line, _ := r.Position()
	if line != 0 || parent.Kind() != ast.KindDocument || !hasClosedFrontmatter(r.Source()) {
		return nil, parser.NoChildren
	}
	return p.BlockParser.Open(parent, r, pc)
}

// Require a closing delimiter so a leading thematic break cannot consume the document.
func hasClosedFrontmatter(src []byte) bool {
	opening, rest, ok := bytes.Cut(src, []byte("\n"))
	if !ok || len(opening) < 3 || (opening[0] != '-' && opening[0] != '+') ||
		len(bytes.Trim(opening, string(opening[0]))) != 0 {
		return false
	}
	for line := range bytes.Lines(rest) {
		if bytes.Equal(bytes.TrimSuffix(line, []byte("\n")), opening) {
			return true
		}
	}
	return false
}

func firstMarkdownTitle(body, fallback string, headings []headingHit) string {
	for _, hit := range headings {
		if hit.level == 1 {
			return hit.heading
		}
	}
	return markdownFrontmatterTitle(body, fallback)
}

func markdownFrontmatterTitle(body, fallback string) string {
	src := []byte(body)
	if !hasClosedFrontmatter(src) {
		return fallback
	}
	pc := parser.NewContext()
	headingASTParser.Parse(text.NewReader(src), parser.WithContext(pc))
	var metadata struct {
		Title string `yaml:"title" toml:"title"`
	}
	if fm := frontmatter.Get(pc); fm != nil && fm.Decode(&metadata) == nil {
		if title := strings.TrimSpace(metadata.Title); title != "" {
			return title
		}
	}
	return fallback
}

func leadingIndent(line string) int {
	cols := 0
	for i := 0; i < len(line); i++ {
		switch line[i] {
		case ' ':
			cols++
		case '\t':
			cols += 4 - (cols % 4)
		default:
			return cols
		}
	}
	return cols
}

func parseFenceOpen(line string) (byte, int, bool) {
	if leadingIndent(line) >= 4 {
		return 0, 0, false
	}
	t := strings.TrimSpace(line)
	if len(t) < 3 || (t[0] != '`' && t[0] != '~') {
		return 0, 0, false
	}
	ch := t[0]
	n := 0
	for n < len(t) && t[n] == ch {
		n++
	}
	if n < 3 {
		return 0, 0, false
	}
	if ch == '`' && strings.IndexByte(t[n:], '`') >= 0 {
		return 0, 0, false
	}
	return ch, n, true
}

func isFenceClose(line string, ch byte, minLen int) bool {
	if ch == 0 || leadingIndent(line) >= 4 {
		return false
	}
	t := strings.TrimSpace(line)
	n := 0
	for n < len(t) && t[n] == ch {
		n++
	}
	return n >= minLen && n == len(t)
}

func splitOversizedText(text string, limit int) []string {
	if utf8.RuneCountInString(text) <= limit {
		return []string{text}
	}
	paragraphs := strings.Split(text, "\n\n")
	var out []string
	var cur strings.Builder
	curRunes := 0
	flush := func() {
		if cur.Len() > 0 {
			out = append(out, strings.TrimSpace(cur.String()))
			cur.Reset()
			curRunes = 0
		}
	}
	for _, p := range paragraphs {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		pRunes := utf8.RuneCountInString(p)
		if pRunes > limit {
			flush()
			runes := []rune(p)
			for start := 0; start < len(runes); start += limit {
				end := min(start+limit, len(runes))
				out = append(out, strings.TrimSpace(string(runes[start:end])))
			}
			continue
		}
		if curRunes > 0 && curRunes+2+pRunes > limit {
			flush()
		}
		if curRunes > 0 {
			cur.WriteString("\n\n")
			curRunes += 2
		}
		cur.WriteString(p)
		curRunes += pRunes
	}
	flush()
	return out
}

func slugifyAnchor(heading string) string {
	var b strings.Builder
	prevDash := false
	for _, r := range strings.ToLower(strings.TrimSpace(heading)) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
			prevDash = false
		} else if (r == ' ' || r == '-' || r == '_' || r == ':' || r == '/') && b.Len() > 0 && !prevDash {
			b.WriteByte('-')
			prevDash = true
		}
	}
	return strings.Trim(b.String(), "-")
}

func chunkContentHash(docPath, heading, body string) string {
	h := sha256.New()
	h.Write([]byte(docPath))
	h.Write([]byte{0})
	h.Write([]byte(heading))
	h.Write([]byte{0})
	h.Write([]byte(body))
	return hex.EncodeToString(h.Sum(nil))
}
