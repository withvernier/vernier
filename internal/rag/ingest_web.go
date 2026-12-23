package rag

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/html"
	"golang.org/x/net/idna"
)

const (
	ingestPageBytes  = 2 << 20
	ingestTotalBytes = 32 << 20
)

// WebIngestOptions specifies the destination and crawl limits. Zero limits use
// defaults of 100 pages, depth 3, 2 MiB per response, and 32 MiB per run.
type WebIngestOptions struct {
	OutputDir, Prefix                               string
	MaxPages, MaxDepth, MaxPageBytes, MaxTotalBytes int
}

// WebManifest indexes the Markdown files for a single entry URL and scope.
type WebManifest struct {
	EntryURL string             `json:"entry_url"`
	Prefix   string             `json:"prefix"`
	Pages    map[string]WebPage `json:"pages"`
}

type WebPage struct {
	File         string   `json:"file"`
	Title        string   `json:"title"`
	SourceURL    string   `json:"source_url"`
	FetchedAt    string   `json:"fetched_at"`
	ETag         string   `json:"etag,omitempty"`
	LastModified string   `json:"last_modified,omitempty"`
	SHA256       string   `json:"sha256"`
	MarkdownHash string   `json:"markdown_sha256"`
	Links        []string `json:"links,omitempty"`
}

var webIngestLocks [32]sync.Mutex

// IngestWeb writes documentation from one entry URL and scope to OutputDir.
func IngestWeb(ctx context.Context, entryURL string, opts WebIngestOptions) (*WebManifest, error) {
	transport := &http.Transport{DialContext: ingestWebDial, ForceAttemptHTTP2: true}
	defer transport.CloseIdleConnections()
	return ingestWeb(ctx, entryURL, opts, transport)
}

func ingestWeb(ctx context.Context, raw string, opts WebIngestOptions, transport http.RoundTripper) (*WebManifest, error) {
	entry := ingestURL(nil, raw)
	if entry == nil || opts.OutputDir == "" {
		return nil, errors.New("rag: web ingest requires an HTTP(S) entry URL and output directory")
	}
	if opts.Prefix != "" && (!strings.HasPrefix(opts.Prefix, "/") || strings.ContainsAny(opts.Prefix, "?#\\%")) {
		return nil, errors.New("rag: web ingest prefix must be an absolute URL path")
	}
	dir, err := filepath.Abs(opts.OutputDir)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	dir, err = filepath.EvalSymlinks(dir)
	if err != nil {
		return nil, err
	}
	lock := &webIngestLocks[int(sha256.Sum256([]byte(dir))[0])%len(webIngestLocks)]
	lock.Lock()
	defer lock.Unlock()

	c := webCrawl{entry: entry, dir: dir, prefix: path.Clean("/" + opts.Prefix),
		pages: ingestLimit(opts.MaxPages, 100, 300), depth: ingestLimit(opts.MaxDepth, 3, 3),
		pageBytes: ingestLimit(opts.MaxPageBytes, ingestPageBytes, ingestPageBytes),
		remaining: ingestLimit(opts.MaxTotalBytes, ingestTotalBytes, ingestTotalBytes)}
	if !c.inScope(entry) {
		return nil, errors.New("rag: entry URL is outside the crawl prefix")
	}
	c.client = http.Client{Transport: transport, Timeout: 20 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			next := ingestURL(nil, req.URL.String())
			if len(via) >= 5 || !c.inScope(next) {
				return errors.New("rag: web ingest redirect outside scope or redirect limit reached")
			}
			req.Header.Del("If-None-Match")
			req.Header.Del("If-Modified-Since")
			req.URL = next
			return nil
		}}
	return c.run(ctx)
}

type webCrawl struct {
	entry                              *url.URL
	dir, prefix                        string
	client                             http.Client
	pages, depth, pageBytes, remaining int
	manifest                           WebManifest
}

func (c *webCrawl) run(ctx context.Context) (*WebManifest, error) {
	c.manifest = WebManifest{EntryURL: c.entry.String(), Prefix: c.prefix, Pages: make(map[string]WebPage)}
	file := filepath.Join(c.dir, "manifest.json")
	if data, err := os.ReadFile(file); err == nil {
		if err := json.Unmarshal(data, &c.manifest); err != nil {
			return nil, fmt.Errorf("rag: read web manifest: %w", err)
		}
		if c.manifest.EntryURL != c.entry.String() || c.manifest.Prefix != c.prefix || c.manifest.Pages == nil {
			return nil, errors.New("rag: web manifest belongs to a different crawl or is invalid")
		}
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	full := c.entry.ResolveReference(&url.URL{Path: path.Join(c.prefix, "llms-full.txt")})
	ok, crawlErr := c.collect(ctx, full)
	if !ok && ctx.Err() == nil && !errors.Is(crawlErr, errIngestWrite) {
		crawlErr = c.bfs(ctx, c.discover(ctx))
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if crawlErr != nil {
		return nil, crawlErr
	}
	data, err := json.MarshalIndent(c.manifest, "", "  ")
	if err == nil {
		err = writeIngestFile(file, append(data, '\n'))
	}
	return &c.manifest, err
}

var errIngestWrite = errors.New("rag: write web document")

func (c *webCrawl) bfs(ctx context.Context, seeds []*url.URL) error {
	type pending struct {
		u     *url.URL
		depth int
	}
	var queue []pending
	seen := make(map[string]bool)
	enqueue := func(u *url.URL, depth int) {
		if len(queue) < c.pages && c.inScope(u) && !seen[u.String()] {
			seen[u.String()] = true
			queue = append(queue, pending{u, depth})
		}
	}
	for _, u := range seeds {
		enqueue(u, 0)
	}
	succeeded := false
	var lastErr error
	for i := 0; i < len(queue) && c.remaining > 0 && ctx.Err() == nil; i++ {
		p := queue[i]
		ok, err := c.collect(ctx, p.u)
		if errors.Is(err, errIngestWrite) {
			return err
		}
		if !ok {
			lastErr = err
			continue
		}
		succeeded = true
		if p.depth < c.depth {
			for _, link := range c.manifest.Pages[p.u.String()].Links {
				enqueue(ingestURL(p.u, link), p.depth+1)
			}
		}
	}
	if !succeeded {
		return fmt.Errorf("rag: no web documents collected: %w", errors.Join(lastErr, errors.New("crawl produced no pages")))
	}
	return nil
}

var llmsIngestLink = regexp.MustCompile(`\[[^\]\n]+\]\(<?([^\s)>]+)>?[^\n)]*\)`)

func (c *webCrawl) discover(ctx context.Context) []*url.URL {
	var seeds []*url.URL
	seen := make(map[string]bool)
	add := func(base *url.URL, raw string) {
		if u := ingestURL(base, raw); c.inScope(u) && len(seeds) < c.pages && !seen[u.String()] {
			seen[u.String()] = true
			seeds = append(seeds, u)
		}
	}
	for _, base := range slices.Compact([]string{c.prefix, "/"}) {
		for _, name := range []string{"llms.txt", "sitemap.xml"} {
			u := c.entry.ResolveReference(&url.URL{Path: path.Join(base, name)})
			data, resp, err := c.fetch(ctx, u, WebPage{})
			if err != nil {
				continue
			}
			if name == "llms.txt" {
				for _, match := range llmsIngestLink.FindAllSubmatch(data, -1) {
					add(resp.Request.URL, string(match[1]))
				}
			} else {
				c.readSitemap(ctx, data, resp.Request.URL, add)
			}
			if len(seeds) > 0 {
				return append(seeds, c.entry)
			}
		}
	}
	return []*url.URL{c.entry}
}

func (c *webCrawl) readSitemap(ctx context.Context, data []byte, base *url.URL, add func(*url.URL, string)) {
	type sitemap struct {
		XMLName  xml.Name
		URLs     []string `xml:"url>loc"`
		Children []string `xml:"sitemap>loc"`
	}
	var index sitemap
	if xml.Unmarshal(data, &index) != nil {
		return
	}
	for _, raw := range index.URLs {
		add(base, raw)
	}
	if index.XMLName.Local != "sitemapindex" {
		return
	}
	for _, raw := range index.Children[:min(len(index.Children), 8)] {
		u := ingestURL(base, raw)
		if !c.inScope(u) {
			continue
		}
		data, resp, err := c.fetch(ctx, u, WebPage{})
		var child sitemap
		if err == nil && xml.Unmarshal(data, &child) == nil {
			for _, loc := range child.URLs {
				add(resp.Request.URL, loc)
			}
		}
	}
}

func (c *webCrawl) collect(ctx context.Context, u *url.URL) (bool, error) {
	key := u.String()
	old := c.manifest.Pages[key]
	name := ingestHash([]byte(key)) + ".md"
	if old.File != name {
		old = WebPage{}
	} else if data, err := os.ReadFile(filepath.Join(c.dir, name)); err != nil || ingestHash(data) != old.MarkdownHash {
		old = WebPage{}
	}
	data, resp, err := c.fetch(ctx, u, old)
	if err != nil {
		return false, err
	}
	page := old
	if resp.StatusCode != http.StatusNotModified {
		page.ETag, page.LastModified = resp.Header.Get("ETag"), resp.Header.Get("Last-Modified")
		digest := ingestHash(data)
		if old.SHA256 != digest || old.SourceURL != resp.Request.URL.String() {
			title, body, links := ingestWebMarkdown(resp.Request.URL, resp.Header.Get("Content-Type"), data, c.inScope, c.pages)
			if strings.TrimSpace(body) == "" {
				return false, errors.New("rag: empty web document")
			}
			page.File, page.SHA256, page.Title, page.Links = name, digest, title, links
			page.SourceURL = resp.Request.URL.String()
			page.FetchedAt = time.Now().UTC().Format(time.RFC3339Nano)
			doc := []byte(ingestMarkdown(body, "source_url", resp.Request.URL.String(), "title", title, "fetched_at", page.FetchedAt))
			page.MarkdownHash = ingestHash(doc)
			if err := writeIngestFile(filepath.Join(c.dir, name), doc); err != nil {
				return false, fmt.Errorf("%w: %w", errIngestWrite, err)
			}
		}
	}
	c.manifest.Pages[key] = page
	return true, nil
}

func (c *webCrawl) fetch(ctx context.Context, u *url.URL, prior WebPage) ([]byte, *http.Response, error) {
	if c.remaining <= 0 {
		return nil, nil, errors.New("rag: web ingest byte budget exhausted")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, nil, err
	}
	if prior.SourceURL == u.String() && prior.ETag != "" {
		req.Header.Set("If-None-Match", prior.ETag)
	}
	if prior.SourceURL == u.String() && prior.LastModified != "" {
		req.Header.Set("If-Modified-Since", prior.LastModified)
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotModified && prior.SourceURL == resp.Request.URL.String() &&
		(resp.Request.Header.Get("If-None-Match") != "" || resp.Request.Header.Get("If-Modified-Since") != "") {
		return nil, resp, nil
	}
	if resp.StatusCode != http.StatusOK {
		return nil, nil, fmt.Errorf("rag: fetch %s: HTTP %d", u, resp.StatusCode)
	}
	limit := min(c.remaining, c.pageBytes)
	if resp.ContentLength > int64(limit) {
		return nil, nil, fmt.Errorf("rag: response exceeds byte limit: %s", u)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, int64(min(c.remaining, limit+1))))
	c.remaining -= len(data)
	if len(data) > limit || c.remaining == 0 && resp.ContentLength != int64(limit) {
		return nil, nil, fmt.Errorf("rag: response exceeds byte limit or is incomplete: %s", u)
	}
	return data, resp, err
}

func (c *webCrawl) inScope(u *url.URL) bool {
	return u != nil && u.Hostname() == c.entry.Hostname() &&
		(c.prefix == "/" || u.Path == c.prefix || strings.HasPrefix(u.Path, c.prefix+"/"))
}

func ingestURL(base *url.URL, raw string) *url.URL {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return nil
	}
	if base != nil {
		u = base.ResolveReference(u)
	}
	if u.User != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return nil
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if ip := net.ParseIP(host); ip != nil {
		if !ip.IsGlobalUnicast() || isBlockedDownloadIP(ip) {
			return nil
		}
		host = ip.String()
	} else if host, err = idna.Lookup.ToASCII(host); err != nil || host == "" {
		return nil
	}
	port := u.Port()
	if port == "80" && u.Scheme == "http" || port == "443" && u.Scheme == "https" {
		port = ""
	}
	u.Host = host
	if port != "" {
		u.Host = net.JoinHostPort(host, port)
	} else if strings.Contains(host, ":") {
		u.Host = "[" + host + "]"
	}
	escaped := strings.ToLower(u.EscapedPath())
	if strings.Contains(escaped, "%2f") || strings.ContainsAny(u.Path, "\\%\x00\r\n") {
		return nil
	}
	clean := path.Clean("/" + u.Path)
	if clean != "/" && strings.HasSuffix(u.Path, "/") {
		clean += "/"
	}
	query, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return nil
	}
	u.Path, u.RawPath, u.Fragment, u.RawFragment = clean, "", "", ""
	u.RawQuery, u.ForceQuery = query.Encode(), false
	return u
}

func ingestWebDial(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, err
	}
	for _, ip := range ips {
		if !ip.IP.IsGlobalUnicast() || isBlockedDownloadIP(ip.IP) {
			return nil, fmt.Errorf("rag: web ingest blocks non-public address for %s", host)
		}
	}
	dialer := net.Dialer{Timeout: 10 * time.Second}
	err = fmt.Errorf("rag: no address for %s", host)
	for _, ip := range ips {
		var conn net.Conn
		if conn, err = dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port)); err == nil {
			return conn, nil
		}
	}
	return nil, err
}

func ingestWebMarkdown(u *url.URL, contentType string, data []byte, inScope func(*url.URL) bool, maxLinks int) (string, string, []string) {
	title := path.Base(strings.TrimSuffix(u.Path, "/"))
	if title == "." || title == "/" {
		title = u.Hostname()
	}
	kind, _, _ := strings.Cut(contentType, ";")
	if kind == "" || kind == "application/octet-stream" {
		kind, _, _ = strings.Cut(http.DetectContentType(data), ";")
	}
	switch strings.ToLower(kind) {
	case "text/html", "application/xhtml+xml":
		if path.Base(u.Path) == "llms-full.txt" {
			return title, "", nil
		}
		return ingestHTML(data, title, u, inScope, maxLinks)
	case "text/plain", "text/markdown", "text/x-markdown":
		if first, _, _ := strings.Cut(strings.TrimSpace(string(data)), "\n"); strings.HasPrefix(first, "# ") {
			title = strings.TrimSpace(first[2:])
		}
		return title, string(data), nil
	default:
		return title, "", nil
	}
}

func ingestHTML(data []byte, fallback string, base *url.URL, inScope func(*url.URL) bool, maxLinks int) (string, string, []string) {
	root, err := html.Parse(bytes.NewReader(data))
	if err != nil {
		return fallback, "", nil
	}
	title, heading := "", ""
	var body strings.Builder
	var links []string
	seen := make(map[string]bool)
	var visit func(*html.Node)
	visit = func(n *html.Node) {
		if n.Type == html.TextNode {
			body.WriteString(ingestHTMLSpace.ReplaceAllString(ingestHTMLEscape.Replace(n.Data), " "))
			return
		}
		switch n.Data {
		case "title":
			title = collapseSpaces(ingestNodeText(n))
			return
		case "pre":
			code := ingestNodeText(n)
			longest := 2
			for _, run := range ingestBackticks.FindAllString(code, -1) {
				longest = max(longest, len(run))
			}
			fence := strings.Repeat("`", longest+1)
			fmt.Fprintf(&body, "\n\n%s\n%s\n%s\n\n", fence, strings.Trim(code, "\n"), fence)
			return
		case "table":
			ingestTable(&body, n)
			return
		}
		if level := htmlHeadingLevel(n.Data); level > 0 {
			text := collapseSpaces(ingestNodeText(n))
			if level == 1 && heading == "" {
				heading = text
			}
			fmt.Fprintf(&body, "\n\n%s %s\n\n", strings.Repeat("#", level), ingestHTMLEscape.Replace(text))
			return
		}
		block := isHTMLBlockTag(n.Data)
		if block {
			body.WriteString("\n\n")
		}
		if n.Data == "li" {
			body.WriteString("- ")
		}
		for child := n.FirstChild; child != nil; child = child.NextSibling {
			visit(child)
		}
		if block {
			body.WriteString("\n\n")
		}
	}
	// Collect links before rendering so links in headings and tables are included.
	for n := range root.Descendants() {
		if base == nil || len(links) >= maxLinks {
			break
		}
		if n.DataAtom.String() != "a" {
			continue
		}
		for _, attr := range n.Attr {
			if attr.Key == "href" {
				if u := ingestURL(base, attr.Val); inScope(u) && !seen[u.String()] {
					seen[u.String()] = true
					links = append(links, u.String())
				}
			}
		}
	}
	pruneIngestHTML(root)
	visit(root)
	return cmp.Or(title, heading, fallback), strings.TrimSpace(body.String()), links
}

var (
	ingestHTMLSpace  = regexp.MustCompile(`[\t\r\n\f ]+`)
	ingestHTMLEscape = strings.NewReplacer("<", "&lt;", ">", "&gt;")
	ingestBackticks  = regexp.MustCompile("`+")
)

func pruneIngestHTML(n *html.Node) {
	for child := n.FirstChild; child != nil; {
		next := child.NextSibling
		switch child.DataAtom.String() {
		case "nav", "header", "footer", "aside", "script", "style", "noscript", "template":
			n.RemoveChild(child)
		default:
			pruneIngestHTML(child)
		}
		child = next
	}
}

func ingestNodeText(n *html.Node) string {
	var out strings.Builder
	for node := range n.Descendants() {
		if node.Type == html.TextNode {
			out.WriteString(node.Data)
		}
	}
	return out.String()
}

func ingestTable(out *strings.Builder, table *html.Node) {
	out.WriteString("\n\n")
	first := true
	for tr := range table.Descendants() {
		if tr.DataAtom.String() != "tr" {
			continue
		}
		var row []string
		for cell := tr.FirstChild; cell != nil; cell = cell.NextSibling {
			if tag := cell.DataAtom.String(); tag == "td" || tag == "th" {
				row = append(row, sanitizeTableCell(ingestHTMLEscape.Replace(collapseSpaces(ingestNodeText(cell)))))
			}
		}
		if len(row) == 0 {
			continue
		}
		out.WriteString("| " + strings.Join(row, " | ") + " |\n")
		if first {
			out.WriteString("|" + strings.Repeat(" --- |", len(row)) + "\n")
			first = false
		}
	}
	out.WriteByte('\n')
}

func ingestLimit(value, fallback, ceiling int) int {
	if value <= 0 {
		return fallback
	}
	return min(value, ceiling)
}

func ingestHash(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }

func ingestMarkdown(body string, fields ...string) string {
	var doc strings.Builder
	doc.WriteString("---\n")
	for i := 0; i < len(fields); i += 2 {
		fmt.Fprintf(&doc, "%s: %s\n", fields[i], strconv.Quote(fields[i+1]))
	}
	return doc.String() + "---\n\n" + strings.TrimSpace(body) + "\n"
}

func writeIngestFile(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".ingest-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, writeErr := f.Write(data)
	if err := errors.Join(writeErr, f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
