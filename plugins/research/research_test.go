package research

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"go/parser"
	"go/token"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"vernier/pkg/pluginapi"
)

const sampleArxivAtom = `<?xml version="1.0" encoding="UTF-8"?>
<feed xmlns="http://www.w3.org/2005/Atom" xmlns:arxiv="http://arxiv.org/schemas/atom">
  <entry>
    <id>http://arxiv.org/abs/2401.12345v1</id>
    <published>2024-01-22T18:00:00Z</published>
    <title>  Information Flow Control for <b>LLM</b> Agents (p&lt;0.05)  </title>
    <summary>We formalize <i>two-dimensional</i> IFC at Smith&amp;notable Co. with p&lt;0.05 and n&gt;10.</summary>
    <author><name>Alice Researcher</name></author>
    <author><name>Bob Engineer</name></author>
    <arxiv:doi>10.1145/3613904.3642596</arxiv:doi>
    <arxiv:journal_ref>CCS 2024</arxiv:journal_ref>
    <arxiv:primary_category term="cs.CR"/>
    <link rel="alternate" href="https://arxiv.org/abs/2401.12345v1" type="text/html"/>
  </entry>
  <entry>
    <id>http://arxiv.org/abs/2402.54321v2</id>
    <published>2024-02-10T10:00:00Z</published>
    <title>Grounded Scientific Retrieval</title>
    <summary>Citation grounding verifies every scientific reference against cached metadata.</summary>
    <author><name>Carol Scientist</name></author>
    <arxiv:primary_category term="cs.IR"/>
    <link rel="alternate" href="https://arxiv.org/abs/2402.54321v2" type="text/html"/>
  </entry>
</feed>`

func TestManifestValidAndNoInternalImports(t *testing.T) {
	diskBytes, err := os.ReadFile("manifest.json")
	if err != nil {
		t.Fatalf("read manifest.json: %v", err)
	}
	m, err := pluginapi.ParseManifest(diskBytes)
	if err != nil {
		t.Fatalf("ParseManifest(manifest.json): %v", err)
	}
	if err := m.Validate(); err != nil {
		t.Fatalf("Manifest.Validate: %v", err)
	}
	if m.ID != "vernier.research" || m.Version != "1.0.0" {
		t.Fatalf("unexpected manifest identity: id=%q version=%q", m.ID, m.Version)
	}
	if !slices.Contains(m.Capabilities, pluginapi.CapabilityResearchSearch) {
		t.Fatalf("manifest missing capability %q: %v", pluginapi.CapabilityResearchSearch, m.Capabilities)
	}
	if !slices.Equal(m.Permissions.Network, []string{"export.arxiv.org", "api.openalex.org"}) {
		t.Fatalf("unexpected network permissions: %v", m.Permissions.Network)
	}
	if err := m.ConfigSchema.ValidateConfig(map[string]any{
		"mailto":                  "research@example.org",
		"request_timeout_seconds": 15,
		"rate_limit_ms":           100,
	}, nil); err != nil {
		t.Fatalf("ValidateConfig valid: %v", err)
	}
	if err := m.ConfigSchema.ValidateConfig(map[string]any{"unknown_flag": true}, nil); !errors.Is(err, pluginapi.ErrInvalidConfig) {
		t.Fatalf("ValidateConfig unknown key = %v, want ErrInvalidConfig", err)
	}

	embedded, err := Manifest()
	if err != nil || embedded.ID != m.ID {
		t.Fatalf("embedded Manifest mismatch: %+v err=%v", embedded, err)
	}

	// Ensure zero vernier/internal/* imports anywhere in plugins/research.
	fset := token.NewFileSet()
	for _, dir := range []string{".", filepath.Join("cmd", "vrn-plugin-research")} {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatalf("ReadDir(%s): %v", dir, err)
		}
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") {
				continue
			}
			fullPath := filepath.Join(dir, entry.Name())
			f, err := parser.ParseFile(fset, fullPath, nil, parser.ImportsOnly)
			if err != nil {
				t.Fatalf("ParseFile(%s): %v", fullPath, err)
			}
			for _, imp := range f.Imports {
				path := strings.Trim(imp.Path.Value, `"`)
				if strings.HasPrefix(path, "vernier/internal/") {
					t.Fatalf("%s must not import vernier/internal/*: found %q", fullPath, path)
				}
			}
		}
	}
}

func TestSSRFDisallowedIPRedirectXXEAndBodyLimit(t *testing.T) {
	blockedURLs := []string{
		"",
		"http://export.arxiv.org/api/query",
		"https://export.arxiv.org:8443/api/query",
		"https://user:pass@export.arxiv.org/api/query",
		"https://evil.example.com/api/query",
		"https://127.0.0.1/api/query",
		"https://169.254.169.254/latest/meta-data/",
		"file:///etc/passwd",
	}
	for _, raw := range blockedURLs {
		if _, err := ValidateTargetURL(raw, false); !errors.Is(err, ErrSSRFBlocked) {
			t.Errorf("ValidateTargetURL(%q, false) = %v, want ErrSSRFBlocked", raw, err)
		}
	}
	for _, raw := range []string{
		"https://export.arxiv.org/api/query?search_query=all:ifc",
		"https://api.openalex.org/works?search=ifc",
	} {
		if _, err := ValidateTargetURL(raw, false); err != nil {
			t.Errorf("ValidateTargetURL(%q, false) unexpected err: %v", raw, err)
		}
	}

	for _, ipStr := range []string{
		"127.0.0.1", "10.0.0.1", "172.16.0.5", "192.168.1.1",
		"169.254.169.254", "100.64.0.1", "198.18.0.1", "0.0.0.0",
		"::1", "fc00::1", "fe80::1", "::ffff:127.0.0.1",
	} {
		if !IsDisallowedIP(netip.MustParseAddr(ipStr)) {
			t.Errorf("IsDisallowedIP(%s) = false, want true", ipStr)
		}
	}
	if IsDisallowedIP(netip.MustParseAddr("93.184.216.34")) {
		t.Error("public IP 93.184.216.34 must not be disallowed")
	}

	// Dial guard refuses non-allowlisted host/port directly.
	dial := safeDialContext(false, time.Second)
	if _, err := dial(t.Context(), "tcp", "evil.example.com:443"); !errors.Is(err, ErrSSRFBlocked) {
		t.Fatalf("safeDialContext(evil host) = %v, want ErrSSRFBlocked", err)
	}
	if _, err := dial(t.Context(), "tcp", "export.arxiv.org:80"); !errors.Is(err, ErrSSRFBlocked) {
		t.Fatalf("safeDialContext(non-443 port) = %v, want ErrSSRFBlocked", err)
	}

	// Redirect blocking must never follow redirects.
	targetHit := false
	targetSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		targetHit = true
		_, _ = w.Write([]byte("should-not-be-reached"))
	}))
	t.Cleanup(targetSrv.Close)

	redirSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, targetSrv.URL, http.StatusFound)
	}))
	t.Cleanup(redirSrv.Close)

	cli, err := newClientWithEndpoints(Config{RateLimit: 0, rateLimitSet: true}, redirSrv.URL, redirSrv.URL, true)
	if err != nil {
		t.Fatalf("newClientWithEndpoints: %v", err)
	}
	if _, err := cli.Search(t.Context(), pluginapi.ResearchSearchParams{Query: "redir", Sources: []string{SourceArxiv}}); !errors.Is(err, ErrRedirectBlocked) {
		t.Fatalf("redirect search err = %v, want ErrRedirectBlocked", err)
	}
	if targetHit {
		t.Fatal("redirect target was contacted despite ErrUseLastResponse guard")
	}

	// XXE rejection.
	xxeSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`<?xml version="1.0"?><!DOCTYPE feed [<!ENTITY xxe SYSTEM "file:///etc/passwd">]><feed><entry><id>http://arxiv.org/abs/2401.12345</id><title>&xxe;</title></entry></feed>`))
	}))
	t.Cleanup(xxeSrv.Close)

	xxeCli, _ := newClientWithEndpoints(Config{RateLimit: 0, rateLimitSet: true}, xxeSrv.URL, xxeSrv.URL, true)
	if _, err := xxeCli.Search(t.Context(), pluginapi.ResearchSearchParams{Query: "xxe", Sources: []string{SourceArxiv}}); !errors.Is(err, ErrUnsafeXML) {
		t.Fatalf("xxe search err = %v, want ErrUnsafeXML", err)
	}

	// 2 MiB body cap rejection.
	bigSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(bytes.Repeat([]byte("a"), int(MaxResponseBytes)+16))
	}))
	t.Cleanup(bigSrv.Close)

	bigCli, _ := newClientWithEndpoints(Config{RateLimit: 0, rateLimitSet: true}, bigSrv.URL, bigSrv.URL, true)
	if _, err := bigCli.Search(t.Context(), pluginapi.ResearchSearchParams{Query: "big", Sources: []string{SourceOpenAlex}}); !errors.Is(err, ErrResponseTooLarge) {
		t.Fatalf("oversized body err = %v, want ErrResponseTooLarge", err)
	}
}

func newSyntheticUpstreams(t *testing.T, failOpenAlex bool, uaCapture *string) (string, string) {
	t.Helper()
	var mu sync.Mutex

	arxivSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/atom+xml")
		switch r.URL.Query().Get("id_list") {
		case "9999.99999":
			_, _ = w.Write([]byte(`<?xml version="1.0"?><feed xmlns="http://www.w3.org/2005/Atom"></feed>`))
		case "2401.00000":
			_, _ = w.Write([]byte(`<?xml version="1.0"?><feed xmlns="http://www.w3.org/2005/Atom"><entry><id>https://arxiv.org/api/errors#bad_id</id><title>Error</title></entry></feed>`))
		default:
			_, _ = w.Write([]byte(sampleArxivAtom))
		}
	}))
	t.Cleanup(arxivSrv.Close)

	openAlexSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if uaCapture != nil {
			mu.Lock()
			*uaCapture = r.Header.Get("User-Agent")
			mu.Unlock()
		}
		if failOpenAlex {
			http.Error(w, "upstream down", http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/works" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"results": []map[string]any{
					{
						"id":               "https://openalex.org/W2741809807",
						"doi":              "https://doi.org/10.1145/3613904.3642596",
						"display_name":     "Information Flow Control for LLM Agents",
						"publication_year": 2024,
						"cited_by_count":   42,
						"authorships":      []map[string]any{{"author": map[string]any{"display_name": "Alice Researcher"}}},
						"primary_location": map[string]any{
							"landing_page_url": "https://dl.acm.org/doi/10.1145/3613904.3642596",
							"source":           map[string]any{"display_name": "ACM CCS"},
						},
						"abstract_inverted_index": map[string][]int{
							"Formal": {0}, "IFC": {1}, "guarantees": {2}, "for": {3}, "agents.": {4},
						},
					},
					{
						"id":               "https://openalex.org/W4390001112",
						"doi":              "https://doi.org/10.1000/test-oa",
						"display_name":     "Offline Full-Text Search in <i>Postgres</i>",
						"publication_year": 2025,
						"cited_by_count":   17,
						"authorships":      []map[string]any{{"author": map[string]any{"display_name": "Dave Systems"}}},
						"primary_location": map[string]any{
							"landing_page_url": "https://example.org/pg-fts",
							"source":           map[string]any{"display_name": "VLDB"},
						},
						"abstract_inverted_index": map[string][]int{
							"Postgres": {0}, "tsvector": {1}, "ranking.": {2}, "ignored": {5000, -1},
						},
					},
				},
			})
			return
		}
		if strings.HasPrefix(r.URL.Path, "/works/W2741809807") || strings.Contains(r.URL.Path, "10.1145") {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":               "https://openalex.org/W2741809807",
				"doi":              "https://doi.org/10.1145/3613904.3642596",
				"display_name":     "Information Flow Control for LLM Agents",
				"publication_year": 2024,
				"cited_by_count":   42,
				"authorships":      []map[string]any{{"author": map[string]any{"display_name": "Alice Researcher"}}},
				"primary_location": map[string]any{
					"landing_page_url": "https://dl.acm.org/doi/10.1145/3613904.3642596",
					"source":           map[string]any{"display_name": "ACM CCS"},
				},
				"abstract_inverted_index": map[string][]int{"Formal": {0}, "IFC": {1}, "guarantees.": {2}},
			})
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(openAlexSrv.Close)

	return arxivSrv.URL, openAlexSrv.URL
}

func TestSearchFetchDeduplicationPartialFailureAndRateLimit(t *testing.T) {
	var seenUA string
	arxivURL, openAlexURL := newSyntheticUpstreams(t, false, &seenUA)

	cli, err := newClientWithEndpoints(Config{
		Mailto:       "polite@example.org",
		RateLimit:    0,
		rateLimitSet: true,
	}, arxivURL, openAlexURL, true)
	if err != nil {
		t.Fatalf("newClientWithEndpoints: %v", err)
	}

	res, err := cli.Search(t.Context(), pluginapi.ResearchSearchParams{Query: "ifc agents", Limit: 5})
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if !strings.Contains(seenUA, "mailto:polite@example.org") {
		t.Fatalf("expected polite mailto User-Agent, got %q", seenUA)
	}
	if len(res.Papers) != 3 {
		t.Fatalf("expected 3 deduplicated papers, got %d: %+v", len(res.Papers), res.Papers)
	}
	first := res.Papers[0]
	if first.PaperID != "arxiv:2401.12345v1" || first.Citations != 42 {
		t.Fatalf("unexpected merged first paper: %+v", first)
	}
	if strings.Contains(first.Title, "<b>") || !strings.Contains(first.Title, "p<0.05") {
		t.Fatalf("title HTML/math handling failed: %q", first.Title)
	}
	if !strings.Contains(first.Abstract, "Smith&notable") || !strings.Contains(first.Abstract, "p<0.05 and n>10") {
		t.Fatalf("abstract XML entity/math handling failed: %q", first.Abstract)
	}
	third := res.Papers[2]
	if third.Abstract != "Postgres tsvector ranking." || strings.Contains(third.Title, "<i>") {
		t.Fatalf("unexpected OpenAlex paper normalization: %+v", third)
	}

	// Fetch across arXiv, OpenAlex, DOI, missing, error-entry, invalid, offline.
	if f1, err := cli.Fetch(t.Context(), pluginapi.ResearchFetchParams{PaperID: "arxiv:2401.12345v1"}); err != nil || f1.Paper.PaperID != "arxiv:2401.12345v1" {
		t.Fatalf("Fetch arXiv = (%+v, %v)", f1, err)
	}
	if f2, err := cli.Fetch(t.Context(), pluginapi.ResearchFetchParams{PaperID: "W2741809807"}); err != nil || f2.Paper.Abstract != "Formal IFC guarantees." {
		t.Fatalf("Fetch OpenAlex = (%+v, %v)", f2, err)
	}
	if f3, err := cli.Fetch(t.Context(), pluginapi.ResearchFetchParams{PaperID: "https://doi.org/10.1145/3613904.3642596?ref=x"}); err != nil || f3.Paper.DOI != "10.1145/3613904.3642596" {
		t.Fatalf("Fetch DOI = (%+v, %v)", f3, err)
	}
	if _, err := cli.Fetch(t.Context(), pluginapi.ResearchFetchParams{PaperID: "arxiv:9999.99999"}); !errors.Is(err, ErrPaperNotFound) {
		t.Fatalf("Fetch missing = %v, want ErrPaperNotFound", err)
	}
	if _, err := cli.Fetch(t.Context(), pluginapi.ResearchFetchParams{PaperID: "arxiv:2401.00000"}); !errors.Is(err, ErrPaperNotFound) {
		t.Fatalf("Fetch error-entry = %v, want ErrPaperNotFound", err)
	}
	if _, err := cli.Fetch(t.Context(), pluginapi.ResearchFetchParams{PaperID: "bad!!id"}); !errors.Is(err, ErrInvalidPaperID) {
		t.Fatalf("Fetch invalid = %v, want ErrInvalidPaperID", err)
	}
	if _, err := cli.Search(t.Context(), pluginapi.ResearchSearchParams{Query: "ifc", Offline: true}); !errors.Is(err, ErrOfflineMode) {
		t.Fatalf("Search offline = %v, want ErrOfflineMode", err)
	}

	// Partial degradation: OpenAlex fails -> arXiv papers returned + warning.
	arxiv2, failingOA := newSyntheticUpstreams(t, true, nil)
	partialCli, _ := newClientWithEndpoints(Config{RateLimit: 0, rateLimitSet: true}, arxiv2, failingOA, true)
	partialRes, err := partialCli.Search(t.Context(), pluginapi.ResearchSearchParams{Query: "ifc", Limit: 5})
	if err != nil {
		t.Fatalf("partial degradation should succeed, got %v", err)
	}
	if len(partialRes.Papers) != 2 || len(partialRes.Warnings) != 1 || !strings.Contains(partialRes.Warnings[0], "openalex unavailable") {
		t.Fatalf("unexpected partial result: papers=%d warnings=%v", len(partialRes.Papers), partialRes.Warnings)
	}

	// Polite rate limiting spaces back-to-back calls to the same source.
	rlCli, _ := newClientWithEndpoints(Config{RateLimit: 30 * time.Millisecond, rateLimitSet: true}, arxivURL, openAlexURL, true)
	start := time.Now()
	_, _ = rlCli.Search(t.Context(), pluginapi.ResearchSearchParams{Query: "a", Sources: []string{SourceArxiv}})
	_, _ = rlCli.Search(t.Context(), pluginapi.ResearchSearchParams{Query: "b", Sources: []string{SourceArxiv}})
	if elapsed := time.Since(start); elapsed < 25*time.Millisecond {
		t.Fatalf("rate limiter did not space requests: elapsed=%v", elapsed)
	}
}

func TestTextCleaningDOINormalizationAndRuneClamp(t *testing.T) {
	if got := NormalizeDOI("https://doi.org/10.1234/part%28A%29b?ref=news#top"); got != "10.1234/part(a)b" {
		t.Fatalf("NormalizeDOI encoded URL = %q", got)
	}
	if got := NormalizeDOI("10.1234/part(2))."); got != "10.1234/part(2)" {
		t.Fatalf("NormalizeDOI balanced paren = %q", got)
	}
	if got := CleanText(`<a href="https://example.org/a>b">Title</a> p<0.05`+"\u200b", 0, true); got != "Title p<0.05" {
		t.Fatalf("CleanText = %q, want %q", got, "Title p<0.05")
	}
	long := strings.Repeat("Научный анализ ", 150)
	clamped := ClampRunes(long, MaxAbstractRunes)
	if n := utf8.RuneCountInString(clamped); n == 0 || n > MaxAbstractRunes || !utf8.ValidString(clamped) {
		t.Fatalf("ClampRunes produced invalid result: runes=%d valid=%v", n, utf8.ValidString(clamped))
	}
	if got := ReconstructAbstract(map[string][]int{"hello": {0}, "world": {2}, "skip": {maxInvertedIndexPositions + 5}}); got != "hello world" {
		t.Fatalf("ReconstructAbstract = %q, want %q", got, "hello world")
	}
}

func TestNDJSONServerRoundTrip(t *testing.T) {
	var seenUA string
	arxivURL, openAlexURL := newSyntheticUpstreams(t, false, &seenUA)

	srv, err := newPluginServer(func(cfg Config) (*Client, error) {
		return newClientWithEndpoints(cfg, arxivURL, openAlexURL, true)
	})
	if err != nil {
		t.Fatalf("newPluginServer: %v", err)
	}

	var manifestOut bytes.Buffer
	if err := srv.WriteManifestJSON(&manifestOut); err != nil {
		t.Fatalf("WriteManifestJSON: %v", err)
	}
	if _, err := pluginapi.ParseManifest(manifestOut.Bytes()); err != nil {
		t.Fatalf("ParseManifest(WriteManifestJSON): %v", err)
	}

	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	serveErr := make(chan error, 1)
	go func() {
		serveErr <- srv.Serve(context.Background(), inR, outW)
		_ = outW.Close()
	}()

	reader := bufio.NewReader(outR)
	call := func(reqLine string) pluginapi.Response {
		t.Helper()
		if _, err := io.WriteString(inW, reqLine+"\n"); err != nil {
			t.Fatalf("write rpc frame: %v", err)
		}
		raw, err := pluginapi.ReadFrame(reader, pluginapi.DefaultMaxFrameBytes)
		if err != nil {
			t.Fatalf("ReadFrame: %v", err)
		}
		var resp pluginapi.Response
		if err := json.Unmarshal(raw, &resp); err != nil {
			t.Fatalf("Unmarshal response: %v", err)
		}
		return resp
	}

	if r := call(`{"jsonrpc":"2.0","id":1,"method":"research/search","params":{"query":"ifc"}}`); r.Error == nil || r.Error.Code != pluginapi.ErrCodeNotInitialized {
		t.Fatalf("pre-init call = %+v, want ErrCodeNotInitialized", r)
	}
	if r := call(`{"jsonrpc":"2.0","id":2,"method":"plugin/initialize","params":{"protocol_version":1,"plugin_id":"vernier.research","config":{"mailto":"rpc@example.org","request_timeout_seconds":5,"rate_limit_ms":0}}}`); r.Error != nil {
		t.Fatalf("initialize error: %+v", r.Error)
	}

	rSearch := call(`{"jsonrpc":"2.0","id":3,"method":"research/search","params":{"query":"ifc","limit":5}}`)
	if rSearch.Error != nil {
		t.Fatalf("research/search error: %+v", rSearch.Error)
	}
	var searchRes pluginapi.ResearchSearchResult
	if err := json.Unmarshal(rSearch.Result, &searchRes); err != nil || len(searchRes.Papers) != 3 {
		t.Fatalf("searchRes = (%+v, %v), want 3 papers", searchRes, err)
	}
	if !strings.Contains(seenUA, "mailto:rpc@example.org") {
		t.Fatalf("RPC initialize mailto not propagated to User-Agent: %q", seenUA)
	}

	rFetch := call(`{"jsonrpc":"2.0","id":4,"method":"research/fetch","params":{"paper_id":"W2741809807"}}`)
	if rFetch.Error != nil {
		t.Fatalf("research/fetch error: %+v", rFetch.Error)
	}
	var fetchRes pluginapi.ResearchFetchResult
	if err := json.Unmarshal(rFetch.Result, &fetchRes); err != nil || fetchRes.Paper.PaperID != "openalex:W2741809807" {
		t.Fatalf("fetchRes = (%+v, %v)", fetchRes, err)
	}

	if rBad := call(`{"jsonrpc":"2.0","id":5,"method":"research/fetch","params":{"paper_id":"not-valid"}}`); rBad.Error == nil || rBad.Error.Code != pluginapi.ErrCodeInvalidParams {
		t.Fatalf("invalid paper_id resp = %+v, want ErrCodeInvalidParams", rBad)
	}
	if rHealth := call(`{"jsonrpc":"2.0","id":6,"method":"plugin/health"}`); rHealth.Error != nil || !strings.Contains(string(rHealth.Result), `"ready"`) {
		t.Fatalf("health resp = %+v", rHealth)
	}
	if rShut := call(`{"jsonrpc":"2.0","id":7,"method":"plugin/shutdown"}`); rShut.Error != nil || !strings.Contains(string(rShut.Result), `"ok":true`) {
		t.Fatalf("shutdown resp = %+v", rShut)
	}

	_ = inW.Close()
	select {
	case err := <-serveErr:
		if err != nil {
			t.Fatalf("Serve error: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Serve did not exit after shutdown")
	}
}
