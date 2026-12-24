package rag

import (
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestExtractReadabilityArticle(t *testing.T) {
	t.Parallel()

	const entry = "https://docs.example.test/guide/start"
	base, err := url.Parse(entry)
	if err != nil {
		t.Fatal(err)
	}
	inScope := func(u *url.URL) bool {
		return u.Host == base.Host && strings.HasPrefix(u.Path, "/guide/")
	}
	paragraph := strings.Repeat("The guide explains how to configure a local index and verify that document search is working. ", 7)
	body := `<!doctype html><title>Index guide</title>
		<nav><a href="next#first">Navigation link</a><a href="/elsewhere">Outside prefix</a></nav>
		<div class="sidebar"><p>Unrelated sidebar content.</p></div>
		<article><h1>Configure the index</h1><p>` + paragraph + `</p>
		<h2>Verify the results</h2><p>Read the <a href="next#second">next chapter</a> and visit
		the <a href="https://elsewhere.test/guide/outside">external reference</a>.</p></article>`
	title, md, links := ingestWebMarkdown(base, "text/html; charset=utf-8", []byte(body), inScope, 10)
	if title != "Index guide" {
		t.Errorf("title = %q, want Index guide", title)
	}
	for _, want := range []string{
		"# Configure the index", "## Verify the results", strings.TrimSpace(paragraph),
		"[next chapter](https://docs.example.test/guide/next#second)",
	} {
		if !strings.Contains(md, want) {
			t.Errorf("Markdown is missing %q in %q", want, md)
		}
	}
	for _, unwanted := range []string{"Navigation link", "Unrelated sidebar content", "Outside prefix"} {
		if strings.Contains(md, unwanted) {
			t.Errorf("Markdown contains %q in %q", unwanted, md)
		}
	}
	if want := []string{"https://docs.example.test/guide/next"}; !slices.Equal(links, want) {
		t.Errorf("crawl links = %v, want %v", links, want)
	}
}

func TestExtractReadabilityShortReference(t *testing.T) {
	t.Parallel()

	data := []byte(`<h1>Short reference</h1><pre><code class="language-text">|---|---|
  keep this indentation</code></pre>
		<table><tr><th>Setting</th><th>Value</th></tr><tr><td>mode</td><td>1|2</td></tr></table>
		<p><a href="javascript:invalid">Unsafe target</a></p><footer>Omit footer</footer>`)
	title, md, links := ingestHTML(data, "fallback", nil, nil, 0)
	if title != "Short reference" || len(links) != 0 {
		t.Errorf("title = %q, links = %v", title, links)
	}
	for _, want := range []string{
		"# Short reference", "```text\n|---|---|\n  keep this indentation\n```",
		"| Setting | Value |\n| --- | --- |\n| mode | 1\\|2 |", "Unsafe target",
	} {
		if !strings.Contains(md, want) {
			t.Errorf("Markdown is missing %q in %q", want, md)
		}
	}
	if strings.Contains(md, "Omit footer") || strings.Contains(md, "javascript:") {
		t.Errorf("unexpected reference Markdown %q", md)
	}

	localData := "\ufeff" + strings.ReplaceAll(string(data), "\n", "\r\n")
	doc, err := Extract(t.Context(), "reference.htm", []byte(localData), ExtractOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if doc.Title != "Short reference" || len(doc.TOC) != 1 ||
		!strings.Contains(doc.Markdown, "```text\n|---|---|\n  keep this indentation\n```") {
		t.Errorf("unexpected local extraction %+v", doc)
	}
}

func TestExtractReadabilityRefreshesLegacyWebCache(t *testing.T) {
	t.Parallel()

	const entry = "https://docs.example.test/"
	const html = `<h1>Reference</h1><p><a href="/guide">Guide</a></p>`
	const oldMarkdown = "# Reference\n\nGuide\n"
	dir := t.TempDir()
	name := ingestHash([]byte(entry)) + ".md"
	manifest := WebManifest{EntryURL: entry, Prefix: "/", Pages: map[string]WebPage{
		entry: {File: name, SourceURL: entry, ETag: `"old"`, SHA256: ingestHash([]byte(html)), MarkdownHash: ingestHash([]byte(oldMarkdown))},
	}}
	raw, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	for file, data := range map[string][]byte{"manifest.json": raw, name: []byte(oldMarkdown)} {
		if err := os.WriteFile(filepath.Join(dir, file), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	transport := ingestTestTransport(func(req *http.Request) (*http.Response, error) {
		if req.URL.String() != entry {
			return ingestTestResponse(req, http.StatusNotFound, "", ""), nil
		}
		if etag := req.Header.Get("If-None-Match"); etag != "" {
			t.Errorf("legacy cache sent conditional validator %s", etag)
		}
		return ingestTestResponse(req, http.StatusOK, "text/html", html), nil
	})
	got, err := ingestWeb(t.Context(), entry, WebIngestOptions{OutputDir: dir, MaxPages: 1}, transport)
	if err != nil {
		t.Fatal(err)
	}
	page := got.Pages[entry]
	if md := readIngestTestMarkdown(t, dir, page); !strings.Contains(md, "[Guide](https://docs.example.test/guide)") {
		t.Errorf("legacy Markdown was not refreshed: %q", md)
	}
}
