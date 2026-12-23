package rag

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

type ingestTestTransport func(*http.Request) (*http.Response, error)

func (fn ingestTestTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return fn(req)
}

func ingestTestResponse(req *http.Request, code int, contentType, body string) *http.Response {
	return &http.Response{StatusCode: code, Header: http.Header{"Content-Type": {contentType}},
		Body: io.NopCloser(strings.NewReader(body)), ContentLength: int64(len(body)), Request: req}
}

func TestWebIngestCrawl(t *testing.T) {
	const home = `<!doctype html><title>API reference</title><body>
		<nav>Navigation hidden <a href="/docs/two?b=1&amp;a=1#other">Next page</a></nav>
		<header>Header hidden</header><h1>Introduction</h1><p>Hello <b>wide</b> world</p>
		<pre><code>if true {
    run()
}</code></pre>
		<table><thead><tr><th>Key</th><th>Value</th></tr></thead><tbody><tr><td>status</td><td>1|2</td></tr></tbody></table>
		<aside>Aside hidden</aside><footer>Footer hidden</footer><style>Style hidden</style><script>Script hidden</script>
		<a href="/docs/./two?a=1&amp;b=1#fragment">Duplicate</a><a href="/docs-other">Out of scope</a>
		<a href="/docs/%2e%2e/private">Out of scope too</a><a href="https://elsewhere.test/docs">External</a></body>`
	var requested []string
	transport := ingestTestTransport(func(req *http.Request) (*http.Response, error) {
		requested = append(requested, req.URL.RequestURI())
		switch req.URL.RequestURI() {
		case "/docs/":
			return ingestTestResponse(req, 200, "text/html", home), nil
		case "/docs/two?a=1&b=1":
			return ingestTestResponse(req, 200, "text/html", `<h2>Second</h2><a href="three">Deep</a>`), nil
		default:
			return ingestTestResponse(req, 404, "", ""), nil
		}
	})
	opts := WebIngestOptions{OutputDir: t.TempDir(), Prefix: "/docs", MaxDepth: 1}
	manifest, err := ingestWeb(t.Context(), "HTTPS://DOCS.EXAMPLE.TEST.:443/docs/#intro", opts, transport)
	if err != nil {
		t.Fatal(err)
	}
	if len(manifest.Pages) != 2 || slices.Contains(requested, "/docs/three") {
		t.Fatalf("pages=%v requests=%v", manifest.Pages, requested)
	}
	want := []string{"/docs/llms-full.txt", "/docs/llms.txt", "/docs/sitemap.xml", "/llms.txt", "/sitemap.xml", "/docs/", "/docs/two?a=1&b=1"}
	if !slices.Equal(requested, want) {
		t.Fatalf("requests=%v, want %v", requested, want)
	}
	page := manifest.Pages["https://docs.example.test/docs/"]
	md := readIngestTestMarkdown(t, opts.OutputDir, page)
	for _, want := range []string{
		`source_url: "https://docs.example.test/docs/"`, `title: "API reference"`, "fetched_at:",
		"# Introduction", "Hello wide world", "```\nif true {\n    run()\n}\n```", "| Key | Value |", "| --- | --- |", "| status | 1\\|2 |",
	} {
		if !strings.Contains(md, want) {
			t.Errorf("missing %q in %s", want, md)
		}
	}
	if strings.Contains(md, "hidden") {
		t.Fatalf("chrome leaked into Markdown: %s", md)
	}
	raw, err := os.ReadFile(filepath.Join(opts.OutputDir, "manifest.json"))
	var disk WebManifest
	if err != nil || json.Unmarshal(raw, &disk) != nil || disk.Pages[manifest.EntryURL].SHA256 != page.SHA256 {
		t.Fatalf("manifest on disk: %s (%v)", raw, err)
	}
}

func TestWebIngestDiscovery(t *testing.T) {
	const origin = "https://docs.example.test"
	for _, tc := range []struct {
		name, index, mime, body, page string
	}{
		{"llms-full", "/docs/llms-full.txt", "text/plain", "# Full guide\n\nAll docs", "/docs/llms-full.txt"},
		{"llms", "/docs/llms.txt", "text/plain", "# Index\n- [Guide](guide.md)", "/docs/guide.md"},
		{"sitemap", "/sitemap.xml", "application/xml", `<urlset><url><loc>/docs/guide.md</loc></url><url><loc>/docs/guide.md#duplicate</loc></url><url><loc>/other/guide.md</loc></url></urlset>`, "/docs/guide.md"},
		{"sitemap-index", "/sitemap.xml", "application/xml", `<sitemapindex><sitemap><loc>/docs/sub.xml</loc></sitemap></sitemapindex>`, "/docs/guide.md"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			transport := ingestTestTransport(func(req *http.Request) (*http.Response, error) {
				switch req.URL.Path {
				case tc.index:
					return ingestTestResponse(req, 200, tc.mime, tc.body), nil
				case "/docs/sub.xml":
					return ingestTestResponse(req, 200, "application/xml", `<urlset><url><loc>guide.md</loc></url></urlset>`), nil
				case tc.page:
					return ingestTestResponse(req, 200, "text/markdown", "# Setup\n\nInstall it."), nil
				case "/docs/":
					t.Error("crawl visited entry instead of honoring discovery and page cap")
				}
				return ingestTestResponse(req, 404, "", ""), nil
			})
			opts := WebIngestOptions{OutputDir: t.TempDir(), Prefix: "/docs/", MaxPages: 1}
			manifest, err := ingestWeb(t.Context(), origin+"/docs/", opts, transport)
			if err != nil {
				t.Fatal(err)
			}
			if _, ok := manifest.Pages[origin+tc.page]; !ok || len(manifest.Pages) != 1 {
				t.Fatalf("unexpected discovered pages: %v", manifest.Pages)
			}
		})
	}
}

func TestWebIngestIncremental(t *testing.T) {
	const entry = "https://docs.example.test/"
	const modified = "Wed, 21 Oct 2015 07:28:00 GMT"
	opts := WebIngestOptions{OutputDir: t.TempDir()}
	phase, childRequests := 0, 0
	transport := ingestTestTransport(func(req *http.Request) (*http.Response, error) {
		switch req.URL.Path {
		case "/":
			wantETag := `"old"`
			if phase == 0 || phase == 4 {
				wantETag = ""
			} else if phase == 3 {
				wantETag = `"new"`
			}
			if got := req.Header.Get("If-None-Match"); got != wantETag {
				t.Errorf("phase %d: ETag = %q, want %q", phase, got, wantETag)
			}
			if got := req.Header.Get("If-Modified-Since"); wantETag != "" && got != modified {
				t.Errorf("Last-Modified = %q", got)
			}
			if phase == 1 {
				return ingestTestResponse(req, 304, "", ""), nil
			}
			body, tag := `<h1>Original</h1><a href="/guide">Guide</a>`, `"old"`
			if phase >= 2 {
				tag = `"new"`
			}
			if phase >= 3 {
				body = `<h1>Updated</h1><a href="/guide">Guide</a>`
			}
			resp := ingestTestResponse(req, 200, "text/html", body)
			resp.Header.Set("ETag", tag)
			resp.Header.Set("Last-Modified", modified)
			return resp, nil
		case "/guide":
			childRequests++
			return ingestTestResponse(req, 200, "text/plain", "# Guide"), nil
		default:
			return ingestTestResponse(req, 404, "", ""), nil
		}
	})
	run := func() WebPage {
		t.Helper()
		manifest, err := ingestWeb(t.Context(), entry, opts, transport)
		if err != nil {
			t.Fatal(err)
		}
		return manifest.Pages[entry]
	}
	first := run()
	for _, phase = range []int{1, 2} {
		current := run()
		if current.SHA256 != first.SHA256 || current.FetchedAt != first.FetchedAt {
			t.Errorf("unchanged page rewritten in phase %d", phase)
		}
	}
	phase = 3
	updated := run()
	if updated.SHA256 == first.SHA256 || !strings.Contains(readIngestTestMarkdown(t, opts.OutputDir, updated), "# Updated") {
		t.Fatalf("changed body not written: %+v", updated)
	}
	if err := os.Remove(filepath.Join(opts.OutputDir, updated.File)); err != nil {
		t.Fatal(err)
	}
	phase = 4
	repaired := run()
	if repaired.SHA256 != updated.SHA256 || childRequests != 5 {
		t.Fatalf("page repair or cached links failed: %+v, child requests=%d", repaired, childRequests)
	}
}

func TestWebIngestBoundsAndSSRF(t *testing.T) {
	for _, raw := range []string{
		"file:///tmp/docs", "http://127.0.0.1/docs", "http://[::1]/docs", "http://10.1.2.3/docs",
		"http://169.254.169.254/", "http://[fe80::1]/docs", "http://[::ffff:192.168.1.2]/", "https://user@docs.example.test/",
	} {
		if ingestURL(nil, raw) != nil {
			t.Errorf("accepted blocked URL %s", raw)
		}
	}
	if conn, err := ingestWebDial(context.Background(), "tcp", "127.0.0.1:80"); err == nil {
		conn.Close()
		t.Fatal("dial accepted a loopback address")
	} else if !strings.Contains(err.Error(), "blocks non-public") {
		t.Fatal(err)
	}
	t.Run("redirects", func(t *testing.T) {
		for _, target := range []string{"http://127.0.0.1/", "https://elsewhere.test/docs", "/docs-other", "file:///tmp/a"} {
			opts := WebIngestOptions{OutputDir: t.TempDir(), Prefix: "/docs"}
			transport := ingestTestTransport(func(req *http.Request) (*http.Response, error) {
				if req.URL.Hostname() != "docs.example.test" || req.URL.Path == "/docs-other" {
					t.Fatalf("out-of-scope redirect reached transport: %s", req.URL)
				}
				if req.URL.Path == "/docs/" {
					resp := ingestTestResponse(req, 302, "", "")
					resp.Header.Set("Location", target)
					return resp, nil
				}
				return ingestTestResponse(req, 404, "", ""), nil
			})
			if _, err := ingestWeb(t.Context(), "https://docs.example.test/docs/", opts, transport); err == nil {
				t.Errorf("redirect to %s was allowed", target)
			}
		}
	})
	t.Run("page and cumulative bytes", func(t *testing.T) {
		var requested []string
		const base = "https://docs.example.test"
		opts := WebIngestOptions{OutputDir: t.TempDir(), MaxPageBytes: 64, MaxTotalBytes: 100}
		transport := ingestTestTransport(func(req *http.Request) (*http.Response, error) {
			requested = append(requested, req.URL.Path)
			switch req.URL.Path {
			case "/":
				return ingestTestResponse(req, 200, "text/html", `<a href="/large">A</a><a href="/next">B</a>`), nil
			case "/large":
				resp := ingestTestResponse(req, 200, "text/plain", strings.Repeat("x", 100))
				resp.ContentLength = -1
				return resp, nil
			default:
				return ingestTestResponse(req, 404, "", ""), nil
			}
		})
		manifest, err := ingestWeb(t.Context(), base, opts, transport)
		if err != nil {
			t.Fatal(err)
		}
		if len(manifest.Pages) != 1 || !slices.Contains(requested, "/large") || slices.Contains(requested, "/next") {
			t.Fatalf("byte budgets not enforced: %v, %v", manifest.Pages, requested)
		}
	})
}

func readIngestTestMarkdown(t *testing.T, dir string, page WebPage) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, page.File))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(raw, []byte("---\n")) {
		t.Fatalf("missing frontmatter: %s", raw)
	}
	return string(raw)
}
