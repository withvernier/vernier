package rag

import (
	"crypto/sha256"
	"encoding/hex"
	"maps"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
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
		body := strings.TrimPrefix(files[p], "\ufeff")
		chunks := ChunkDocument(Document{
			Path:    cleanPath,
			URI:     prefix + cleanPath,
			Title:   extractDocumentTitle(cleanPath, body),
			Body:    body,
			Version: version,
		})
		out = append(out, chunks...)
	}
	return out
}

// ChunkDocument splits a Markdown/YAML document by headings (##, ###, ####) and paragraph bounds.
func ChunkDocument(doc Document) []DocChunk {
	body := strings.TrimPrefix(doc.Body, "\ufeff")
	if strings.TrimSpace(body) == "" || !utf8.ValidString(body) || strings.IndexByte(body, 0) >= 0 {
		return nil
	}
	cleanPath := strings.TrimPrefix(strings.TrimSpace(doc.Path), "/")
	if cleanPath == "" {
		return nil
	}
	title := strings.TrimSpace(strings.TrimPrefix(doc.Title, "\ufeff"))
	if title == "" {
		title = extractDocumentTitle(cleanPath, body)
	}
	uri := strings.TrimSpace(doc.URI)
	if uri == "" {
		uri = defaultDocumentURI(cleanPath)
	}
	tier := ClassifyDocTier(cleanPath)

	sections := splitMarkdownSections(body, title)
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

func splitMarkdownSections(body, fallbackTitle string) []markdownSection {
	normalized := strings.ReplaceAll(strings.TrimPrefix(body, "\ufeff"), "\r\n", "\n")
	lines := strings.Split(normalized, "\n")

	var (
		sections      []markdownSection
		stack         [4]string
		fence         byte
		fenceLen      int
		inHTMLComment bool
		curHeading    = fallbackTitle
		curLeaf       = fallbackTitle
		buf           strings.Builder
	)
	flush := func() {
		text := strings.TrimSpace(buf.String())
		if text != "" {
			sections = append(sections, markdownSection{
				heading:     curHeading,
				leafHeading: curLeaf,
				body:        text,
			})
		}
		buf.Reset()
	}

	for _, line := range lines {
		switch {
		case fence != 0:
			if isFenceClose(line, fence, fenceLen) {
				fence, fenceLen = 0, 0
			}
		case inHTMLComment:
			inHTMLComment = updateHTMLCommentState(line, true)
		default:
			if ch, n, ok := parseFenceOpen(line); ok {
				fence, fenceLen = ch, n
			} else {
				if level, text, ok := parseHeading(line); ok {
					if level >= 2 {
						flush()
					}
					stack[level-1] = text
					for i := level; i < len(stack); i++ {
						stack[i] = ""
					}
					curHeading = joinHeadingBreadcrumb(stack[:], fallbackTitle)
					curLeaf = text
				}
				inHTMLComment = updateHTMLCommentState(line, false)
			}
		}
		buf.WriteString(line)
		buf.WriteByte('\n')
	}
	flush()
	return sections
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

func updateHTMLCommentState(line string, inComment bool) bool {
	if !inComment && leadingIndent(line) >= 4 {
		return false
	}
	for i := 0; i < len(line); {
		if inComment {
			end := strings.Index(line[i:], "-->")
			if end < 0 {
				return true
			}
			inComment = false
			i += end + 3
			continue
		}
		if line[i] == '`' {
			ticks := 0
			for i+ticks < len(line) && line[i+ticks] == '`' {
				ticks++
			}
			if closeIdx := strings.Index(line[i+ticks:], strings.Repeat("`", ticks)); closeIdx >= 0 {
				i += ticks + closeIdx + ticks
			} else {
				i += ticks
			}
			continue
		}
		if strings.HasPrefix(line[i:], "<!--") {
			if end := strings.Index(line[i+2:], "-->"); end >= 0 {
				i += 2 + end + 3
				continue
			}
			return true
		}
		i++
	}
	return inComment
}

func parseHeading(line string) (int, string, bool) {
	if leadingIndent(line) >= 4 {
		return 0, "", false
	}
	trimmed := strings.TrimSpace(line)
	level := 0
	for level < len(trimmed) && trimmed[level] == '#' {
		level++
	}
	if level < 1 || level > 4 || level >= len(trimmed) || (trimmed[level] != ' ' && trimmed[level] != '\t') {
		return 0, "", false
	}
	text := strings.TrimSpace(trimmed[level+1:])
	text = strings.TrimSpace(strings.TrimRight(text, "# \t"))
	if text == "" {
		return 0, "", false
	}
	return level, text, true
}

func joinHeadingBreadcrumb(stack []string, fallback string) string {
	var parts []string
	for _, s := range stack {
		if s != "" {
			parts = append(parts, s)
		}
	}
	if len(parts) == 0 {
		return fallback
	}
	return strings.Join(parts, " > ")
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
