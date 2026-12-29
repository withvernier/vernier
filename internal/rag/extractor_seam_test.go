package rag

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type stubBinaryExtractor struct {
	exts    map[string]bool
	calls   int
	lastRel string
	doc     *ExtractedDoc
	err     error
}

func (s *stubBinaryExtractor) SupportsExt(ext string) bool {
	return s.exts[strings.ToLower(strings.TrimSpace(ext))]
}

func (s *stubBinaryExtractor) ExtractBinary(_ context.Context, relPath string, _ []byte, _ ExtractOptions) (*ExtractedDoc, error) {
	s.calls++
	s.lastRel = relPath
	return s.doc, s.err
}

func TestNormalizeAndHasBinaryExtractor(t *testing.T) {
	t.Run("nil interface", func(t *testing.T) {
		var e BinaryExtractor
		if got := NormalizeBinaryExtractor(e); got != nil {
			t.Fatalf("NormalizeBinaryExtractor(nil) = %#v, want nil", got)
		}
		if HasBinaryExtractor(e) {
			t.Fatal("HasBinaryExtractor(nil) = true, want false")
		}
	})

	t.Run("typed nil pointer", func(t *testing.T) {
		var typedNil *stubBinaryExtractor
		var e BinaryExtractor = typedNil
		if e == nil {
			t.Fatal("precondition failed: expected non-nil interface holding typed nil")
		}
		if got := NormalizeBinaryExtractor(e); got != nil {
			t.Fatalf("NormalizeBinaryExtractor(typedNil) = %#v, want nil", got)
		}
		if HasBinaryExtractor(e) {
			t.Fatal("HasBinaryExtractor(typedNil) = true, want false")
		}
	})

	t.Run("default value implementation", func(t *testing.T) {
		def := DefaultBinaryExtractor()
		if got := NormalizeBinaryExtractor(def); got == nil || !HasBinaryExtractor(def) {
			t.Fatalf("expected default extractor to be non-nil, got %#v", got)
		}
	})

	t.Run("pointer implementation", func(t *testing.T) {
		impl := &stubBinaryExtractor{exts: map[string]bool{".pdf": true}}
		if got := NormalizeBinaryExtractor(impl); got == nil || !HasBinaryExtractor(impl) {
			t.Fatalf("expected pointer extractor to be non-nil, got %#v", got)
		}
	})
}

func TestIsBinaryExtAndBuiltinSupportsExt(t *testing.T) {
	def := DefaultBinaryExtractor()
	for _, ext := range []string{".pdf", ".PDF", " .docx ", ".xlsx"} {
		if !IsBinaryExt(ext) || !def.SupportsExt(ext) {
			t.Fatalf("expected %q to be supported binary ext", ext)
		}
	}
	for _, ext := range []string{".md", ".yaml", ".json", ".txt", ".pptx", ".exe", ""} {
		if IsBinaryExt(ext) || def.SupportsExt(ext) {
			t.Fatalf("expected %q NOT to be built-in binary ext", ext)
		}
	}
}

func TestExtractDelegatesBinaryFormatsToInjectedSeam(t *testing.T) {
	stub := &stubBinaryExtractor{
		exts: map[string]bool{".pdf": true, ".docx": true, ".xlsx": true, ".pptx": true},
		doc:  finalizeDoc("remote", "# Remote\n\nExtracted via plugin seam.\n"),
	}

	// Text formats stay in Core and do not invoke BinaryExtractor.
	mdDoc, err := Extract(t.Context(), "docs/readme.md", []byte("# Core\n\nText"), ExtractOptions{BinaryExtractor: stub})
	if err != nil {
		t.Fatalf("Extract(.md) error = %v", err)
	}
	if mdDoc.Title != "Core" || stub.calls != 0 {
		t.Fatalf("expected .md to stay in Core without calling BinaryExtractor: title=%q calls=%d", mdDoc.Title, stub.calls)
	}

	// Binary formats (including future .pptx) delegate to injected BinaryExtractor.
	for _, rel := range []string{"docs/report.pdf", "docs/spec.docx", "data/sheet.xlsx", "slides/deck.pptx"} {
		doc, err := Extract(t.Context(), rel, []byte("payload"), ExtractOptions{BinaryExtractor: stub})
		if err != nil {
			t.Fatalf("Extract(%s) error = %v", rel, err)
		}
		if doc.Title != "remote" || stub.lastRel != rel {
			t.Fatalf("Extract(%s) = title %q lastRel %q, want remote / %s", rel, doc.Title, stub.lastRel, rel)
		}
	}
	if stub.calls != 4 {
		t.Fatalf("stub.calls = %d, want 4", stub.calls)
	}

	// ExtractFile also threads ExtractOptions.BinaryExtractor cleanly.
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "deck.pptx"), []byte("pptx-bytes"), 0o600); err != nil {
		t.Fatalf("write temp pptx: %v", err)
	}
	doc, err := ExtractFile(t.Context(), dir, "deck.pptx", ExtractOptions{BinaryExtractor: stub})
	if err != nil || doc.Title != "remote" || stub.calls != 5 {
		t.Fatalf("ExtractFile(.pptx) = (%+v, %v, calls=%d)", doc, err, stub.calls)
	}
}

func TestExtractBinarySeamEdgeCases(t *testing.T) {
	t.Run("unsupported ext on custom extractor does not fall back to builtin", func(t *testing.T) {
		pdfOnly := &stubBinaryExtractor{
			exts: map[string]bool{".pdf": true},
			doc:  finalizeDoc("ok", "# ok\n"),
		}
		_, err := Extract(t.Context(), "sheet.xlsx", []byte("not-a-zip"), ExtractOptions{BinaryExtractor: pdfOnly})
		if !errors.Is(err, ErrUnsupportedFormat) {
			t.Fatalf("expected ErrUnsupportedFormat, got %v", err)
		}
		if pdfOnly.calls != 0 {
			t.Fatalf("expected extractor not to be called for unsupported ext, calls=%d", pdfOnly.calls)
		}
	})

	t.Run("typed nil extractor falls back to builtin", func(t *testing.T) {
		var typedNil *stubBinaryExtractor
		doc, err := Extract(t.Context(), "manual.pdf", []byte("%PDF-1.4"), ExtractOptions{
			BinaryExtractor: typedNil,
			PDFConverter:    stubPDFConverter{text: "Fallback Page"},
		})
		if err != nil {
			t.Fatalf("Extract with typed-nil BinaryExtractor failed: %v", err)
		}
		if !strings.Contains(doc.Markdown, "Fallback Page") {
			t.Fatalf("unexpected markdown: %q", doc.Markdown)
		}
	})

	t.Run("nil doc from custom extractor returns error", func(t *testing.T) {
		nilDoc := &stubBinaryExtractor{exts: map[string]bool{".pdf": true}, doc: nil}
		if _, err := Extract(t.Context(), "manual.pdf", []byte("%PDF-1.4"), ExtractOptions{BinaryExtractor: nilDoc}); err == nil {
			t.Fatal("expected error when BinaryExtractor returns (nil, nil)")
		}
	})

	t.Run("error propagation and canceled context", func(t *testing.T) {
		boom := errors.New("plugin crashed")
		failing := &stubBinaryExtractor{exts: map[string]bool{".pdf": true}, err: boom}
		if _, err := Extract(t.Context(), "manual.pdf", []byte("%PDF-1.4"), ExtractOptions{BinaryExtractor: failing}); !errors.Is(err, boom) {
			t.Fatalf("expected %v, got %v", boom, err)
		}

		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if _, err := DefaultBinaryExtractor().ExtractBinary(ctx, "manual.pdf", []byte("%PDF-1.4"), ExtractOptions{}); !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
	})
}

func TestBuiltinBinaryExtractorParityWithExtract(t *testing.T) {
	ctx := t.Context()
	pdfOpts := ExtractOptions{PDFConverter: stubPDFConverter{text: "One\fTwo"}}
	wantPDF, err := Extract(ctx, "docs/a.pdf", []byte("%PDF-1.4"), pdfOpts)
	if err != nil {
		t.Fatalf("Extract(.pdf) error = %v", err)
	}
	gotPDF, err := DefaultBinaryExtractor().ExtractBinary(ctx, "docs/a.pdf", []byte("%PDF-1.4"), pdfOpts)
	if err != nil {
		t.Fatalf("BuiltinBinaryExtractor(.pdf) error = %v", err)
	}
	if gotPDF.Title != wantPDF.Title || gotPDF.Markdown != wantPDF.Markdown {
		t.Fatalf("PDF parity mismatch:\ngot:  %+v\nwant: %+v", gotPDF, wantPDF)
	}

	docxBytes := buildSyntheticDOCX(t)
	if _, err := Extract(ctx, "docs/b.docx", docxBytes, ExtractOptions{}); !errors.Is(err, ErrBinaryExtractorUnavailable) {
		t.Fatalf("Extract(.docx) without plugin = %v, want ErrBinaryExtractorUnavailable", err)
	}
	if _, err := DefaultBinaryExtractor().ExtractBinary(ctx, "docs/b.docx", docxBytes, ExtractOptions{}); !errors.Is(err, ErrBinaryExtractorUnavailable) {
		t.Fatalf("BuiltinBinaryExtractor(.docx) without plugin = %v, want ErrBinaryExtractorUnavailable", err)
	}
	docxPlugin := &stubBinaryExtractor{
		exts: map[string]bool{".docx": true},
		doc:  finalizeDoc("b", "# b\n\nPlugin DOCX\n"),
	}
	gotDOCX, err := Extract(ctx, "docs/b.docx", docxBytes, ExtractOptions{BinaryExtractor: docxPlugin})
	if err != nil || gotDOCX.Title != "b" || !strings.Contains(gotDOCX.Markdown, "Plugin DOCX") {
		t.Fatalf("Extract(.docx) via plugin seam = (%+v, %v)", gotDOCX, err)
	}

	if _, err := DefaultBinaryExtractor().ExtractBinary(ctx, "docs/c.bin", []byte("x"), ExtractOptions{}); !errors.Is(err, ErrUnsupportedFormat) {
		t.Fatalf("expected ErrUnsupportedFormat for .bin, got %v", err)
	}
}
