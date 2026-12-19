//go:build pagesgen

package pagesgen

import (
	"fmt"
	stdhtml "html"
	"net/url"
	"path"
	"strings"
	"unicode"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	extast "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/renderer"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

// RenderMarkdown converts Markdown to semantic HTML with repo-aware links.
func RenderMarkdown(md, srcRepoRel, rootPrefix string, lctx LinkContext) string {
	return portalRenderer{srcRepoRel, rootPrefix, lctx, false}.render(md)
}

// RenderInline parses inline markup without interpreting a leading # or - as a block.
func RenderInline(md, srcRepoRel, rootPrefix string, lctx LinkContext) string {
	return portalRenderer{srcRepoRel, rootPrefix, lctx, true}.render(md)
}

type portalRenderer struct {
	src, root string
	links     LinkContext
	inline    bool
}

func (r portalRenderer) render(md string) string {
	opts := []goldmark.Option{goldmark.WithRendererOptions(renderer.WithNodeRenderers(util.Prioritized(r, 100)))}
	if r.inline {
		opts = append(opts, goldmark.WithParser(parser.NewParser(
			parser.WithBlockParsers(util.Prioritized(parser.NewParagraphParser(), 1000)),
			parser.WithInlineParsers(parser.DefaultInlineParsers()...),
		)), goldmark.WithExtensions(extension.Strikethrough))
	} else {
		opts = append(opts, goldmark.WithExtensions(extension.Table, extension.TaskList, extension.Strikethrough),
			goldmark.WithParserOptions(parser.WithParagraphTransformers(util.Prioritized(calloutMarker{}, 50))))
	}
	opts = append(opts, goldmark.WithParserOptions(parser.WithASTTransformers(util.Prioritized(r, 100))))
	var out strings.Builder
	source := []byte(strings.ReplaceAll(md, "\r\n", "\n"))
	if err := goldmark.New(opts...).Convert(source, &out); err != nil {
		return stdhtml.EscapeString(md)
	}
	return out.String()
}

// Strip just the alert marker before Goldmark parses the paragraph's inline nodes.
type calloutMarker struct{}

func (calloutMarker) Transform(p *ast.Paragraph, reader text.Reader, _ parser.Context) {
	q, ok := p.Parent().(*ast.Blockquote)
	if !ok || q.FirstChild() != p || p.Lines().Len() == 0 {
		return
	}
	lines := p.Lines()
	first := lines.At(0)
	match := alertPrefixRe.FindSubmatch(first.Value(reader.Source()))
	if match == nil {
		return
	}
	q.SetAttributeString("callout", string(match[1]))
	first.Start += len(match[0])
	if first.Start >= first.Stop && lines.Len() > 1 {
		lines.SetSliced(1, lines.Len())
	} else {
		lines.Set(0, first)
	}
}

func (r portalRenderer) RegisterFuncs(reg renderer.NodeRendererFuncRegisterer) {
	reg.Register(ast.KindLink, r.renderLink)
	reg.Register(ast.KindAutoLink, r.renderLink)
	reg.Register(ast.KindRawHTML, escapeHTML)
	if r.inline {
		reg.Register(ast.KindParagraph, func(w util.BufWriter, _ []byte, n ast.Node, enter bool) (ast.WalkStatus, error) {
			if enter && n.PreviousSibling() != nil {
				w.WriteString("\n\n")
			}
			return ast.WalkContinue, nil
		})
		return
	}
	reg.Register(ast.KindHTMLBlock, escapeHTML)

	reg.Register(ast.KindBlockquote, renderQuote)
	reg.Register(ast.KindFencedCodeBlock, renderFence)
	reg.Register(extast.KindTable, renderTable)
	reg.Register(extast.KindTaskCheckBox, renderCheckBox)
}

// Keep Goldmark's heading and image renderers, including HTML escaping of
// attributes and alt text. Repository images need raw content, not a blob viewer.
func (r portalRenderer) Transform(doc *ast.Document, reader text.Reader, _ parser.Context) {
	_ = ast.Walk(doc, func(n ast.Node, enter bool) (ast.WalkStatus, error) {
		if !enter {
			return ast.WalkContinue, nil
		}
		switch node := n.(type) {
		case *ast.Heading:
			heading := cleanInlineMarkdown(string(node.Lines().Value(reader.Source())))
			node.SetAttributeString("id", slugifyHeading(heading))
		case *ast.Image:
			raw := markdownDestination(node.Destination)
			href, _ := RewriteLink(raw, r.src, r.root, r.links)
			blob := "https://github.com/" + r.links.GitHubRepo + "/blob/main/"
			if path, ok := strings.CutPrefix(href, blob); ok {
				href = "https://raw.githubusercontent.com/" + r.links.GitHubRepo + "/main/" + path
			}
			node.Destination = []byte(href)
		}
		return ast.WalkContinue, nil
	})
}

func markdownDestination(dest []byte) string {
	return string(util.ResolveEntityNames(util.ResolveNumericReferences(util.UnescapePunctuations(dest))))
}

func renderQuote(w util.BufWriter, _ []byte, n ast.Node, enter bool) (ast.WalkStatus, error) {
	if kind, ok := n.AttributeString("callout"); ok {
		if enter {
			fmt.Fprintf(w, `<div class="callout callout-%s"><div class="callout-title">%s</div>`, strings.ToLower(kind.(string)), kind)
		} else {
			w.WriteString("</div>\n")
		}
	} else if enter {
		w.WriteString("<blockquote>\n")
	} else {
		w.WriteString("</blockquote>\n")
	}
	return ast.WalkContinue, nil
}

func renderTable(w util.BufWriter, _ []byte, _ ast.Node, enter bool) (ast.WalkStatus, error) {
	if enter {
		w.WriteString(`<div class="table-wrap"><table>`)
	} else {
		w.WriteString("</table></div>\n")
	}
	return ast.WalkContinue, nil
}

func renderCheckBox(w util.BufWriter, _ []byte, n ast.Node, enter bool) (ast.WalkStatus, error) {
	if enter {
		if n.(*extast.TaskCheckBox).IsChecked {
			w.WriteString(`<span class="task-done" aria-label="выполнено">✓</span> `)
		} else {
			w.WriteString(`<span class="task-todo" aria-label="в плане">○</span> `)
		}
	}
	return ast.WalkContinue, nil
}

func renderFence(w util.BufWriter, source []byte, n ast.Node, enter bool) (ast.WalkStatus, error) {
	if enter {
		fence := n.(*ast.FencedCodeBlock)
		code := strings.TrimSuffix(string(fence.Lines().Value(source)), "\n")
		w.WriteString(renderCodeBlock(string(fence.Language(source)), code))
	}
	return ast.WalkContinue, nil
}

// Display HTML examples literally, including the closing line of a block.
func escapeHTML(w util.BufWriter, source []byte, n ast.Node, enter bool) (ast.WalkStatus, error) {
	if enter {
		switch node := n.(type) {
		case *ast.RawHTML:
			w.Write(util.EscapeHTML(node.Segments.Value(source)))
		case *ast.HTMLBlock:
			w.Write(util.EscapeHTML(node.Lines().Value(source)))
			if node.HasClosure() {
				w.Write(util.EscapeHTML(node.ClosureLine.Value(source)))
			}
		}
	}
	return ast.WalkContinue, nil
}

func (r portalRenderer) renderLink(w util.BufWriter, source []byte, n ast.Node, enter bool) (ast.WalkStatus, error) {
	if !enter {
		w.WriteString("</a>")
		return ast.WalkContinue, nil
	}
	var raw, title, label string
	switch link := n.(type) {
	case *ast.Link:
		raw = markdownDestination(link.Destination)
		title = string(link.Title)
	case *ast.AutoLink:
		raw = string(link.URL(source))
		label = string(link.Label(source))
		if link.AutoLinkType == ast.AutoLinkEmail && !strings.HasPrefix(strings.ToLower(raw), "mailto:") {
			raw = "mailto:" + raw
		}
	}
	href, ext := RewriteLink(raw, r.src, r.root, r.links)
	fmt.Fprintf(w, `<a href="%s"`, stdhtml.EscapeString(href))
	if ext {
		w.WriteString(` target="_blank" rel="noopener"`)
	}
	if title != "" {
		fmt.Fprintf(w, ` title="%s"`, stdhtml.EscapeString(title))
	}
	w.WriteByte('>')
	w.WriteString(stdhtml.EscapeString(label))
	return ast.WalkContinue, nil
}

func renderCodeBlock(lang, code string) string {
	label := strings.TrimSpace(lang)
	if label == "" {
		label = "text"
	}
	var b strings.Builder
	b.WriteString(`<div class="code-block">`)
	b.WriteString(`<div class="code-head"><span>` + stdhtml.EscapeString(label) + `</span><button type="button" class="copy-btn" data-copy>Копировать</button></div>`)
	b.WriteString(`<pre><code class="language-` + stdhtml.EscapeString(label) + `">` + stdhtml.EscapeString(code) + `</code></pre>`)
	b.WriteString(`</div>` + "\n")
	return b.String()
}

func RewriteLink(rawURL, srcRepoRel, rootPrefix string, lctx LinkContext) (href string, external bool) {
	u := strings.TrimSpace(rawURL)
	if u == "" || strings.HasPrefix(u, "#") {
		return u, false
	}
	parsed, err := url.Parse(u)
	if err != nil || strings.HasPrefix(u, "//") || strings.Contains(u, `\`) {
		return "", false
	}
	switch parsed.Scheme {
	case "mailto":
		return u, false
	case "http", "https":
		return u, true
	case "":
	default:
		return "", false
	}
	target := u
	frag := ""
	if hash := strings.IndexByte(u, '#'); hash >= 0 {
		target = u[:hash]
		frag = u[hash:]
	}

	srcDir := path.Dir(srcRepoRel)
	if srcDir == "." {
		srcDir = ""
	}
	resolved := path.Clean(path.Join(srcDir, target))
	resolved = strings.TrimPrefix(resolved, "./")

	switch resolved {
	case "README.md":
		return rootPrefix + "index.html" + frag, false
	case "docs/adr/README.md":
		return rootPrefix + "adr/index.html" + frag, false
	case "openspec/architecture.yaml", "docs/c4.md", "docs/architecture/c4.md":
		return rootPrefix + "architecture/index.html" + frag, false
	case "openspec/README.md":
		return rootPrefix + "specs/index.html" + frag, false
	case "docs/agent.md":
		return rootPrefix + "cli/index.html" + frag, false
	}

	if strings.HasPrefix(resolved, "docs/adr/") {
		base := path.Base(resolved)
		if id, ok := lctx.ADRByFile[base]; ok {
			return rootPrefix + "adr/" + id + "/index.html" + frag, false
		}
	}

	if strings.HasPrefix(resolved, "openspec/specs/") && strings.HasSuffix(resolved, "/spec.md") {
		parts := strings.Split(resolved, "/")
		if len(parts) == 4 && lctx.SpecSet[parts[2]] {
			return rootPrefix + "specs/" + parts[2] + "/index.html" + frag, false
		}
	}

	cleanRepoPath := strings.TrimPrefix(resolved, "/")
	for strings.HasPrefix(cleanRepoPath, "../") {
		cleanRepoPath = strings.TrimPrefix(cleanRepoPath, "../")
	}
	return fmt.Sprintf("https://github.com/%s/blob/main/%s%s", lctx.GitHubRepo, cleanRepoPath, frag), true
}

func slugifyHeading(s string) string {
	var b strings.Builder
	prevDash := false
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
			prevDash = false
		} else if r == ' ' || r == '-' || r == '_' || r == '/' {
			if !prevDash && b.Len() > 0 {
				b.WriteByte('-')
				prevDash = true
			}
		}
	}
	res := strings.Trim(b.String(), "-")
	if res == "" {
		return "section"
	}
	return res
}
