package openspec

import (
	"crypto/sha256"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
	"go.abhg.dev/goldmark/frontmatter"
)

// FileDrift describes one contract file whose worktree state differs from the frozen snapshot.
type FileDrift struct {
	Path         string   `json:"path"`
	Kind         string   `json:"kind"`
	BeforeSHA256 string   `json:"before_sha256,omitempty"`
	AfterSHA256  string   `json:"after_sha256,omitempty"`
	Capabilities []string `json:"capabilities,omitempty"`
	Components   []string `json:"components,omitempty"`
	CodePaths    []string `json:"code_paths,omitempty"`
	Changes      []string `json:"changes,omitempty"`
	AllParts     bool     `json:"all_parts,omitempty"`
}

// Drift summarizes differences between a frozen OpenSpec bundle and a worktree.
type Drift struct {
	Change       string      `json:"change,omitempty"`
	Drifted      bool        `json:"drifted"`
	Differences  []FileDrift `json:"differences,omitempty"`
	Capabilities []string    `json:"capabilities,omitempty"`
	Components   []string    `json:"components,omitempty"`
	CodePaths    []string    `json:"code_paths,omitempty"`
	AllParts     bool        `json:"all_parts,omitempty"`
}

// PartScope identifies a task part and its approved write paths for C4 impact mapping.
type PartScope struct {
	Key   string   `json:"key"`
	Paths []string `json:"paths,omitempty"`
}

// PartDrift describes whether a specific task part is affected by contract drift.
type PartDrift struct {
	Key          string   `json:"key"`
	Drifted      bool     `json:"drifted"`
	Files        []string `json:"files,omitempty"`
	Capabilities []string `json:"capabilities,omitempty"`
	Components   []string `json:"components,omitempty"`
}

var shaHeader = regexp.MustCompile(`^SHA-256 ([0-9a-f]{64})$`)

func sha256Hex(body string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(body)))
}

// isNonContractFile returns true for working change files that are never part of the frozen contract.
func isNonContractFile(name, change string) bool {
	clean := path.Clean(name)
	if change != "" {
		prefix := "openspec/changes/" + change + "/"
		if clean == prefix+"tasks.md" || clean == prefix+"design.md" {
			return true
		}
	}
	base := path.Base(clean)
	if base != "tasks.md" && base != "design.md" {
		return false
	}
	rest, ok := strings.CutPrefix(clean, "openspec/changes/")
	if !ok {
		return false
	}
	// Only direct children openspec/changes/<slug>/{tasks,design}.md are working files.
	return strings.Count(rest, "/") == 1
}

type driftMarkdownHeader struct {
	path   string
	digest string
	start  int
	bodyAt int
}

// ParseBundleMarkdown reconstructs a Bundle from the combined text produced by Bundle.Markdown.
func ParseBundleMarkdown(text string) (Bundle, error) {
	first, rest, ok := strings.Cut(text, "\n")
	change, hasPrefix := strings.CutPrefix(first, "# OpenSpec ")
	if !ok || !hasPrefix || !slug.MatchString(change) || change == "archive" {
		return Bundle{}, fmt.Errorf("некорректный заголовок снимка OpenSpec")
	}
	headers := driftScanBundleHeaders(rest)
	if len(headers) == 0 {
		return Bundle{}, fmt.Errorf("в снимке OpenSpec нет файлов")
	}
	files := make([]File, 0, len(headers))
	for idx := 0; idx < len(headers); {
		body, nextIdx, err := driftMatchFileBody(rest, headers, idx)
		if err != nil {
			return Bundle{}, err
		}
		files = append(files, File{Path: headers[idx].path, Body: body})
		idx = nextIdx
	}
	return Bundle{Change: change, Files: files}, nil
}

func driftScanBundleHeaders(rest string) []driftMarkdownHeader {
	// Bundle.Markdown frames opaque file bytes. A file's Markdown blocks can
	// extend past its body, so candidate boundaries are verified by checksum.
	var headers []driftMarkdownHeader
	pos := 0
	for pos < len(rest) {
		if strings.HasPrefix(rest[pos:], "\n## ") {
			if h, nextPos, ok := driftParseHeaderAt(rest, pos); ok {
				headers = append(headers, h)
				pos = nextPos
				continue
			}
		}
		nl := strings.IndexByte(rest[pos:], '\n')
		if nl < 0 {
			break
		}
		pos += nl + 1
	}
	return headers
}

func driftParseHeaderAt(rest string, pos int) (driftMarkdownHeader, int, bool) {
	lineEnd := strings.IndexByte(rest[pos+1:], '\n')
	if lineEnd <= 0 {
		return driftMarkdownHeader{}, 0, false
	}
	pathLine := rest[pos+1 : pos+1+lineEnd]
	nextPos := pos + 1 + lineEnd + 1
	shaEnd := strings.IndexByte(rest[nextPos:], '\n')
	if shaEnd <= 0 {
		return driftMarkdownHeader{}, 0, false
	}
	shaLine := rest[nextPos : nextPos+shaEnd]
	afterSHA := nextPos + shaEnd + 1
	m := shaHeader.FindStringSubmatch(shaLine)
	if m == nil || !strings.HasPrefix(rest[afterSHA:], "\n") {
		return driftMarkdownHeader{}, 0, false
	}
	return driftMarkdownHeader{
		path:   strings.TrimPrefix(pathLine, "## "),
		digest: m[1],
		start:  pos,
		bodyAt: afterSHA + 1,
	}, afterSHA, true
}

func driftMatchFileBody(rest string, headers []driftMarkdownHeader, idx int) (string, int, error) {
	h := headers[idx]
	hasher := sha256.New()
	cursor := h.bodyAt
	validBoundary := false
	for j := idx + 1; j <= len(headers); j++ {
		end := len(rest)
		if j < len(headers) {
			end = headers[j].start
		}
		if end <= h.bodyAt || rest[end-1] != '\n' {
			continue
		}
		validBoundary = true
		bodyEnd := end - 1
		if bodyEnd > cursor {
			_, _ = hasher.Write([]byte(rest[cursor:bodyEnd]))
			cursor = bodyEnd
		}
		if fmt.Sprintf("%x", hasher.Sum(nil)) == h.digest {
			return rest[h.bodyAt:bodyEnd], j, nil
		}
	}
	if !validBoundary {
		return "", 0, fmt.Errorf("некорректный блок файла %q в снимке OpenSpec", h.path)
	}
	return "", 0, fmt.Errorf("контрольная сумма файла %q не совпадает", h.path)
}

// MapParts maps file-level C4 drift onto task parts using each part's approved write paths.
func (d Drift) MapParts(parts []PartScope) []PartDrift {
	res := make([]PartDrift, len(parts))
	for i, p := range parts {
		res[i] = PartDrift{Key: p.Key}
	}
	if !d.Drifted || len(parts) == 0 {
		return res
	}
	for _, fd := range d.Differences {
		matched := matchPartsForFile(fd, d.Change, parts)
		for _, idx := range matched {
			res[idx].Drifted = true
			res[idx].Files = appendUnique(res[idx].Files, fd.Path)
			res[idx].Capabilities = appendUnique(res[idx].Capabilities, fd.Capabilities...)
			res[idx].Components = appendUnique(res[idx].Components, fd.Components...)
		}
	}
	for i := range res {
		slices.Sort(res[i].Files)
		slices.Sort(res[i].Capabilities)
		slices.Sort(res[i].Components)
	}
	return res
}

// AffectedParts returns the keys of parts affected by drift in their original order.
func (d Drift) AffectedParts(parts []PartScope) []string {
	mapped := d.MapParts(parts)
	var keys []string
	for _, p := range mapped {
		if p.Drifted {
			keys = append(keys, p.Key)
		}
	}
	return keys
}

func matchPartsForFile(fd FileDrift, change string, parts []PartScope) []int {
	if fd.AllParts {
		all := make([]int, len(parts))
		for i := range parts {
			all[i] = i
		}
		return all
	}
	var matched []int
	if len(fd.CodePaths) > 0 {
		for i, part := range parts {
			if anyPathOverlaps(part.Paths, fd.CodePaths) {
				matched = append(matched, i)
			}
		}
		if len(matched) > 0 {
			return matched
		}
	}
	// Fallback when no part matched C4 code paths: check specific file overlap (ignoring generic change root)
	// and unscoped parts without path bounds.
	changeRoot := ""
	if change != "" {
		changeRoot = "openspec/changes/" + change
	}
	for i, part := range parts {
		for _, p := range part.Paths {
			norm := normalizePath(p)
			if norm == "" || norm == changeRoot {
				continue
			}
			if pathsOverlap(norm, fd.Path) {
				matched = append(matched, i)
				break
			}
		}
	}
	if len(matched) > 0 {
		return matched
	}
	for i, part := range parts {
		if len(part.Paths) == 0 {
			matched = append(matched, i)
		}
	}
	return matched
}

func anyPathOverlaps(a, b []string) bool {
	for _, x := range a {
		for _, y := range b {
			if pathsOverlap(x, y) {
				return true
			}
		}
	}
	return false
}

func normalizePath(p string) string {
	p = strings.TrimSpace(p)
	p = strings.TrimSuffix(p, "/")
	if p == "" {
		return ""
	}
	clean := path.Clean(p)
	if clean == "." {
		return ""
	}
	return clean
}

func pathsOverlap(a, b string) bool {
	na, nb := normalizePath(a), normalizePath(b)
	if na == "" || nb == "" {
		return false
	}
	return na == nb || strings.HasPrefix(na, nb+"/") || strings.HasPrefix(nb, na+"/")
}

func appendUnique(dst []string, items ...string) []string {
	for _, item := range items {
		if item == "" || slices.Contains(dst, item) {
			continue
		}
		dst = append(dst, item)
	}
	return dst
}

// DiffSummary returns a compact list of line-level changes between two texts.
func DiffSummary(before, after string) []string {
	return diffSummary("", before, after)
}

func missingSummary(filePath, want string) []string {
	out := []string{"файл отсутствует в рабочей копии"}
	for _, h := range markdownHeadings(want) {
		if len(out) >= 5 {
			break
		}
		out = append(out, "- "+truncateRunes(h, 160))
	}
	return out
}

func addedSummary(filePath, got string) []string {
	out := []string{"добавлен несогласованный файл спецификации"}
	for _, h := range markdownHeadings(got) {
		if len(out) >= 5 {
			break
		}
		out = append(out, "+ "+truncateRunes(h, 160))
	}
	return out
}

func markdownHeadings(text string) []string {
	var headings []string
	for _, h := range parseContractMarkdown(text).headings {
		switch {
		case h.Level == 1 && h.Text != "",
			h.Level == 3 && (strings.HasPrefix(h.Text, "Requirement:") || strings.HasPrefix(h.Text, "Invariant:")),
			h.Level == 4 && strings.HasPrefix(h.Text, "Scenario:"):
			headings = appendUnique(headings, h.label())
		}
	}
	return headings
}

func splitLines(s string) []string {
	norm := strings.ReplaceAll(s, "\r\n", "\n")
	norm = strings.TrimSuffix(norm, "\n")
	if norm == "" {
		return nil
	}
	return strings.Split(norm, "\n")
}

func trackHeadings(lines []string, isMarkdown bool) []string {
	out := make([]string, len(lines))
	if !isMarkdown {
		return out
	}
	start, label := 0, ""
	for _, h := range parseContractMarkdown(strings.Join(lines, "\n")).headings {
		if h.Text == "" || (h.Level > 3 && !(h.Level == 4 && strings.HasPrefix(h.Text, "Scenario:"))) {
			continue
		}
		for i := start; i < h.Line; i++ {
			out[i] = label
		}
		start, label = h.Line, h.label()
	}
	for i := start; i < len(out); i++ {
		out[i] = label
	}
	return out
}

type contractHeading struct {
	markdownHeadingAST
	end        int
	firstBlock bool
}

func (h contractHeading) label() string {
	return strings.Repeat("#", h.Level) + " " + h.Text
}

type contractMarkdown struct {
	lines         []string
	headings      []contractHeading
	frontmatter   string
	yaml          string
	unclosedFence bool
}

func (doc contractMarkdown) bodyLine() int {
	if doc.frontmatter == "" {
		return 0
	}
	return strings.Count(doc.frontmatter, "\n") + 1
}

var contractFrontmatterParser = goldmark.New(
	goldmark.WithParserOptions(parser.WithBlockParsers(
		util.Prioritized(trackedBlockParser{BlockParser: parser.NewATXHeadingParser(), openAttr: attrHeadingLine}, 599),
		util.Prioritized(trackedBlockParser{BlockParser: parser.NewFencedCodeBlockParser(), openAttr: attrFenceOpen, closeAttr: attrFenceClose}, 699),
	)),
	goldmark.WithExtensions(&frontmatter.Extender{Formats: []frontmatter.Format{{
		Name:  "YAML",
		Delim: '-',
		Unmarshal: func(raw []byte, dst any) error {
			*dst.(*string) = string(raw)
			return nil
		},
	}}}),
).Parser()

func parseContractMarkdown(body string) contractMarkdown {
	body = strings.TrimSuffix(strings.ReplaceAll(body, "\r\n", "\n"), "\r")
	res := contractMarkdown{lines: strings.Split(body, "\n")}
	starts := make([]int, len(res.lines))
	for i := 1; i < len(starts); i++ {
		starts[i] = starts[i-1] + len(res.lines[i-1]) + 1
	}
	src := []byte(body)
	root := res.parseAST(body, src)
	for node := root.FirstChild(); node != nil; node = node.NextSibling() {
		switch n := node.(type) {
		case *ast.Heading:
			h := buildHeadingAST(src, starts, n)
			end := h.Line + 1
			if _, atx := n.Attribute(attrHeadingLine); !atx && n.Lines().Len() > 0 {
				// For Setext headings Lines contains the title but omits the underline.
				end = lineIndexAtOffset(starts, n.Lines().At(n.Lines().Len()-1).Start) + 2
			}
			res.headings = append(res.headings, contractHeading{h, end, node == root.FirstChild()})
		case *ast.FencedCodeBlock:
			_, closed := n.Attribute(attrFenceClose)
			res.unclosedFence = res.unclosedFence || !closed
		}
	}
	return res
}

func (doc *contractMarkdown) parseAST(body string, src []byte) ast.Node {
	const delimiter = "---"
	if strings.HasPrefix(body, delimiter+"\n") {
		ctx := parser.NewContext()
		root := contractFrontmatterParser.Parse(text.NewReader(src), parser.WithContext(ctx))
		var raw string
		if meta := frontmatter.Get(ctx); meta != nil && meta.Decode(&raw) == nil {
			end := len(delimiter) + 1 + len(raw)
			// Goldmark also returns metadata at EOF for an unclosed block.
			if end <= len(body) && (body[end:] == delimiter || strings.HasPrefix(body[end:], delimiter+"\n")) {
				doc.frontmatter = body[:end+len(delimiter)]
				doc.yaml = raw
				return root
			}
		}
	}
	return markdownASTParser.Parse(text.NewReader(src))
}

func truncateRunes(s string, limit int) string {
	if utf8.RuneCountInString(s) <= limit {
		return s
	}
	return string([]rune(s)[:limit]) + "..."
}
