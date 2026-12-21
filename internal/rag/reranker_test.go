package rag

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type mockPDFConverter struct {
	out   string
	err   error
	calls *atomic.Int32
}

func (s mockPDFConverter) ConvertPDF(_ context.Context, _ string) (string, error) {
	if s.calls != nil {
		s.calls.Add(1)
	}
	return s.out, s.err
}

func sampleRRFHits() []SearchHit {
	return []SearchHit{
		{ChunkID: "c1", DocURI: "doc://1", Authority: AuthorityProduct, SectionPath: "Intro", Content: "first rrf hit", Score: 0.032},
		{ChunkID: "c2", DocURI: "doc://2", Authority: AuthorityProduct, SectionPath: "Spec", Content: "second rrf hit", Score: 0.029},
		{ChunkID: "c3", DocURI: "doc://3", Authority: AuthorityProduct, SectionPath: "API", Content: "third rrf hit", Score: 0.025},
		{ChunkID: "c4", DocURI: "doc://4", Authority: AuthorityProduct, SectionPath: "Notes", Content: "fourth rrf hit", Score: 0.020},
	}
}

func TestRerankerLlamaReordersAndTrimsTopK(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	var gotAuth, gotModel, gotQuery string
	var gotTopN, gotDocs int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/health":
			w.WriteHeader(http.StatusOK)
		case "/v1/rerank":
			gotAuth = r.Header.Get("Authorization")
			var req struct {
				Model     string   `json:"model"`
				Query     string   `json:"query"`
				Documents []string `json:"documents"`
				TopN      int      `json:"top_n"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			gotModel, gotQuery, gotTopN, gotDocs = req.Model, req.Query, req.TopN, len(req.Documents)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"results":[{"index":2,"relevance_score":0.94},{"index":0,"relevance_score":0.42},{"index":1,"relevance_score":0.78}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	var status RerankStatus
	rr := NewLlamaReranker(LlamaRerankerConfig{
		BaseURL:       srv.URL,
		Model:         "qwen3-reranker:0.6b",
		APIKey:        "local-rerank-token",
		MaxCandidates: 3,
		OnStatus:      func(st RerankStatus) { status = st },
	})
	if !rr.Available(ctx) || rr.Provider() != "llama" || rr.Model() != "qwen3-reranker:0.6b" {
		t.Fatalf("unexpected metadata or health probe: avail=%v provider=%s model=%s", rr.Available(ctx), rr.Provider(), rr.Model())
	}

	out, err := rr.Rerank(ctx, "kafka contract", sampleRRFHits(), 2)
	if err != nil {
		t.Fatalf("Rerank: %v", err)
	}
	if gotAuth != "Bearer local-rerank-token" || gotModel != "qwen3-reranker:0.6b" || gotQuery != "kafka contract" || gotDocs != 3 || gotTopN != 2 {
		t.Fatalf("unexpected request: auth=%q model=%q query=%q docs=%d topN=%d", gotAuth, gotModel, gotQuery, gotDocs, gotTopN)
	}
	if len(out) != 2 || out[0].ChunkID != "c3" || out[1].ChunkID != "c2" {
		t.Fatalf("unexpected reranked order: %+v", out)
	}
	if math.Abs(out[0].Score-0.94) > 1e-6 || math.Abs(out[1].Score-0.78) > 1e-6 {
		t.Fatalf("unexpected scores: %v, %v", out[0].Score, out[1].Score)
	}
	if status.Fallback || status.Candidates != 3 || status.Returned != 2 || status.Provider != "llama" {
		t.Fatalf("unexpected status callback: %+v", status)
	}

	// Verify authority boost preserves normative priority on both positive and negative logits.
	authHits := []SearchHit{
		{ChunkID: "hist", DocURI: "doc://h", Authority: AuthorityHistorical, Content: "old"},
		{ChunkID: "norm", DocURI: "doc://n", Authority: AuthorityNormative, Content: "spec"},
	}
	neg := -2.0
	resNeg, err := applyRerankResults(authHits, []llamaRerankItem{{Index: 0, RelevanceScore: &neg}, {Index: 1, RelevanceScore: &neg}}, 2, false)
	if err != nil || len(resNeg) != 2 || resNeg[0].ChunkID != "norm" || resNeg[0].Score <= resNeg[1].Score {
		t.Fatalf("negative logit authority boost inverted: err=%v res=%+v", err, resNeg)
	}
}

func TestRerankerGracefulFallback(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	const secret = "super-secret-bearer-token-999"

	closedSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {}))
	closedURL := closedSrv.URL
	closedSrv.Close()

	http500Srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "upstream failure echoing "+secret, http.StatusInternalServerError)
	}))
	defer http500Srv.Close()

	slowSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(500 * time.Millisecond):
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer slowSrv.Close()

	badJSONSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"results": [broken`))
	}))
	defer badJSONSrv.Close()

	oversizedSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"results": "` + strings.Repeat("x", 2048) + `"}`))
	}))
	defer oversizedSrv.Close()

	cases := []struct {
		name     string
		url      string
		timeout  time.Duration
		maxBytes int64
	}{
		{name: "http_500", url: http500Srv.URL, timeout: time.Second},
		{name: "connection_refused", url: closedURL, timeout: time.Second},
		{name: "timeout", url: slowSrv.URL, timeout: 40 * time.Millisecond},
		{name: "malformed_json", url: badJSONSrv.URL, timeout: time.Second},
		{name: "oversized_body", url: oversizedSrv.URL, timeout: time.Second, maxBytes: 256},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var st RerankStatus
			rr := NewLlamaReranker(LlamaRerankerConfig{
				BaseURL:          tc.url,
				APIKey:           secret,
				Timeout:          tc.timeout,
				MaxResponseBytes: tc.maxBytes,
				OnStatus:         func(s RerankStatus) { st = s },
			})
			out, err := rr.Rerank(ctx, "query", sampleRRFHits(), 2)
			if err != nil {
				t.Fatalf("expected graceful fallback without error, got %v", err)
			}
			if len(out) != 2 || out[0].ChunkID != "c1" || out[1].ChunkID != "c2" {
				t.Fatalf("expected original RRF order [c1 c2], got %+v", out)
			}
			if !st.Fallback || st.Reason == "" || strings.Contains(st.Reason, secret) {
				t.Fatalf("unexpected fallback status or secret leak: %+v", st)
			}

			// Verify StrictErrors returns an error without leaking APIKey, and FallbackReranker catches it.
			strict := NewLlamaReranker(LlamaRerankerConfig{
				BaseURL: tc.url, APIKey: secret, Timeout: tc.timeout, MaxResponseBytes: tc.maxBytes, StrictErrors: true,
			})
			if _, sErr := strict.Rerank(ctx, "query", sampleRRFHits(), 2); sErr == nil || strings.Contains(sErr.Error(), secret) {
				t.Fatalf("strict mode must fail without leaking secret: %v", sErr)
			}
			var wrapStatus RerankStatus
			wrapped := NewFallbackReranker(strict, func(s RerankStatus) { wrapStatus = s })
			wOut, wErr := wrapped.Rerank(ctx, "query", sampleRRFHits(), 2)
			if wErr != nil || len(wOut) != 2 || wOut[0].ChunkID != "c1" || !wrapStatus.Fallback {
				t.Fatalf("FallbackReranker failed: err=%v out=%+v status=%+v", wErr, wOut, wrapStatus)
			}
		})
	}

	// Nil primary in FallbackReranker must also degrade cleanly.
	nilWrapped := NewFallbackReranker(nil, nil)
	out, err := nilWrapped.Rerank(ctx, "q", sampleRRFHits(), 2)
	if err != nil || len(out) != 2 || out[0].ChunkID != "c1" {
		t.Fatalf("nil primary fallback failed: err=%v out=%+v", err, out)
	}
}

func TestRerankerIndexDefenseAndNonFiniteRejection(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	hits := sampleRRFHits()[:3]

	// Out-of-bounds and duplicate indices are safely skipped/deduplicated.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"results":[
			{"index":-1,"relevance_score":0.99},
			{"index":99,"relevance_score":0.98},
			{"index":1,"relevance_score":0.85},
			{"index":1,"relevance_score":0.10},
			{"index":0,"relevance_score":0.70}
		]}`))
	}))
	defer srv.Close()

	rr := NewLlamaReranker(LlamaRerankerConfig{BaseURL: srv.URL, StrictErrors: true})
	out, err := rr.Rerank(ctx, "query", hits, 3)
	if err != nil {
		t.Fatalf("expected valid entries to survive bad/dup indices, got %v", err)
	}
	if len(out) != 2 || out[0].ChunkID != "c2" || out[1].ChunkID != "c1" {
		t.Fatalf("unexpected deduped/filtered output: %+v", out)
	}

	// Direct unit check for NaN, +Inf, -Inf, missing score, and all-out-of-bounds rejection.
	nanScore, posInf, negInf, okScore := math.NaN(), math.Inf(1), math.Inf(-1), 0.5
	badPayloads := [][]llamaRerankItem{
		{{Index: 0, RelevanceScore: &nanScore}},
		{{Index: 0, RelevanceScore: &posInf}},
		{{Index: 0, RelevanceScore: &negInf}},
		{{Index: 0, RelevanceScore: nil}},
		{{Index: -5, RelevanceScore: &okScore}, {Index: 42, RelevanceScore: &okScore}},
		{},
	}
	for i, items := range badPayloads {
		if _, err := applyRerankResults(hits, items, 2, false); !errors.Is(err, ErrInvalidRerankResponse) {
			t.Fatalf("case %d: expected ErrInvalidRerankResponse, got %v", i, err)
		}
	}

	// HTTP response with literal NaN or missing relevance_score falls back cleanly in default mode.
	for _, rawBody := range []string{
		`{"results":[{"index":0,"relevance_score":NaN}]}`,
		`{"results":[{"index":0}]}`,
		`{"results":[{"index":99,"relevance_score":0.9}]}`,
	} {
		nanSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(rawBody))
		}))
		strict := NewLlamaReranker(LlamaRerankerConfig{BaseURL: nanSrv.URL, StrictErrors: true})
		if _, err := strict.Rerank(ctx, "q", hits, 2); !errors.Is(err, ErrInvalidRerankResponse) {
			nanSrv.Close()
			t.Fatalf("strict mode expected ErrInvalidRerankResponse for %s, got %v", rawBody, err)
		}
		graceful := NewLlamaReranker(LlamaRerankerConfig{BaseURL: nanSrv.URL})
		fbOut, fbErr := graceful.Rerank(ctx, "q", hits, 2)
		nanSrv.Close()
		if fbErr != nil || len(fbOut) != 2 || fbOut[0].ChunkID != "c1" {
			t.Fatalf("graceful fallback failed for %s: err=%v out=%+v", rawBody, fbErr, fbOut)
		}
	}
}

func TestRerankerChainPDFConverterAndCLIs(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	var calls1, calls2 atomic.Int32
	chain := ChainPDFConverter(
		mockPDFConverter{err: ErrPDFConverterUnavailable, calls: &calls1},
		mockPDFConverter{out: "   \n\t  "},
		mockPDFConverter{out: "# Extracted Markdown\nBody", calls: &calls2},
	)
	got, err := chain.ConvertPDF(ctx, "doc.pdf")
	if err != nil || got != "# Extracted Markdown\nBody" || calls1.Load() != 1 || calls2.Load() != 1 {
		t.Fatalf("chain fallback failed: err=%v got=%q c1=%d c2=%d", err, got, calls1.Load(), calls2.Load())
	}

	if _, err := ChainPDFConverter(mockPDFConverter{out: " \n "}).ConvertPDF(ctx, "doc.pdf"); !errors.Is(err, ErrPDFEmptyOutput) {
		t.Fatalf("expected ErrPDFEmptyOutput, got %v", err)
	}
	smallChain := ChainPDFConverter(mockPDFConverter{out: strings.Repeat("A", 128)})
	smallChain.MaxOutputBytes = 64
	if _, err := smallChain.ConvertPDF(ctx, "doc.pdf"); !errors.Is(err, ErrPDFOutputTooLarge) {
		t.Fatalf("expected ErrPDFOutputTooLarge, got %v", err)
	}

	// Missing binaries without AllowUVX return ErrPDFConverterUnavailable.
	missingDocling := &DoclingPDFConverter{Binary: "nonexistent-docling-bin-xyz"}
	if _, err := missingDocling.ConvertPDF(ctx, "doc.pdf"); !errors.Is(err, ErrPDFConverterUnavailable) {
		t.Fatalf("expected ErrPDFConverterUnavailable for missing docling, got %v", err)
	}
	missingMark := &MarkItDownPDFConverter{Binary: "nonexistent-markitdown-bin-xyz"}
	if _, err := missingMark.ConvertPDF(ctx, "doc.pdf"); !errors.Is(err, ErrPDFConverterUnavailable) {
		t.Fatalf("expected ErrPDFConverterUnavailable for missing markitdown, got %v", err)
	}

	if runtime.GOOS == "windows" {
		return
	}
	dir := t.TempDir()
	// Include shell metacharacters in filename to prove zero shell interpolation.
	pdfPath := filepath.Join(dir, "spec;touch_pwned.pdf")
	if err := os.WriteFile(pdfPath, []byte("%PDF-1.4"), 0o600); err != nil {
		t.Fatalf("write pdf: %v", err)
	}

	fakeDocling := filepath.Join(dir, "fake-docling.sh")
	doclingScript := "#!/bin/sh\noutdir=\"\"\nwhile [ $# -gt 0 ]; do\n  if [ \"$1\" = \"--output\" ]; then outdir=\"$2\"; shift 2; continue; fi\n  shift\ndone\nprintf '# Docling Title\\nConverted safely\\n' > \"$outdir/spec;touch_pwned.md\"\n"
	if err := os.WriteFile(fakeDocling, []byte(doclingScript), 0o700); err != nil {
		t.Fatalf("write fake docling: %v", err)
	}
	doclingConv := &DoclingPDFConverter{Binary: fakeDocling, Timeout: 15 * time.Second, MaxOutputBytes: 1024}
	md, err := doclingConv.ConvertPDF(ctx, pdfPath)
	if err != nil || !strings.Contains(md, "# Docling Title") {
		t.Fatalf("DoclingPDFConverter failed: err=%v md=%q", err, md)
	}
	// Verify oversized file written by docling is rejected.
	smallDocling := &DoclingPDFConverter{Binary: fakeDocling, Timeout: 15 * time.Second, MaxOutputBytes: 8}
	if _, err := smallDocling.ConvertPDF(ctx, pdfPath); !errors.Is(err, ErrPDFOutputTooLarge) {
		t.Fatalf("expected ErrPDFOutputTooLarge from docling, got %v", err)
	}

	fakeMark := filepath.Join(dir, "fake-markitdown.sh")
	markScript := "#!/bin/sh\nprintf '# MarkItDown\\nInput=%s\\n' \"$1\"\n"
	if err := os.WriteFile(fakeMark, []byte(markScript), 0o700); err != nil {
		t.Fatalf("write fake markitdown: %v", err)
	}
	markConv := &MarkItDownPDFConverter{Binary: fakeMark, Timeout: 15 * time.Second, MaxOutputBytes: 1024}
	out, err := ChainPDFConverter(missingDocling, markConv, DefaultPDFToTextConverter()).ConvertPDF(ctx, pdfPath)
	if err != nil || !strings.Contains(out, "# MarkItDown") || !strings.Contains(out, "spec;touch_pwned.pdf") {
		t.Fatalf("ChainPDFConverter -> MarkItDown failed: err=%v out=%q", err, out)
	}
	smallMark := &MarkItDownPDFConverter{Binary: fakeMark, Timeout: 15 * time.Second, MaxOutputBytes: 8}
	if _, err := smallMark.ConvertPDF(ctx, pdfPath); !errors.Is(err, ErrPDFOutputTooLarge) {
		t.Fatalf("expected ErrPDFOutputTooLarge from markitdown, got %v", err)
	}

	// Verify strict timeout kills slow external PDF converter.
	slowMark := filepath.Join(dir, "slow-markitdown.sh")
	if err := os.WriteFile(slowMark, []byte("#!/bin/sh\nsleep 2\n"), 0o700); err != nil {
		t.Fatalf("write slow markitdown: %v", err)
	}
	if _, err := (&MarkItDownPDFConverter{Binary: slowMark, Timeout: 50 * time.Millisecond}).ConvertPDF(ctx, pdfPath); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected DeadlineExceeded on slow converter, got %v", err)
	}
}
