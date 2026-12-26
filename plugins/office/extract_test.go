package office

import (
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go/parser"
	"go/token"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/xuri/excelize/v2"
	"vernier/pkg/pluginapi"
)

type rpcPipeHarness struct {
	t        *testing.T
	inW      *io.PipeWriter
	reader   *bufio.Reader
	serveErr chan error
}

func startRPCHarness(t *testing.T, srv *pluginapi.Server) *rpcPipeHarness {
	t.Helper()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	serveErr := make(chan error, 1)
	go func() {
		serveErr <- srv.Serve(context.Background(), inR, outW)
		_ = outW.Close()
	}()
	return &rpcPipeHarness{t: t, inW: inW, reader: bufio.NewReader(outR), serveErr: serveErr}
}

func (h *rpcPipeHarness) call(id int, method string, params any) pluginapi.Response {
	h.t.Helper()
	req := map[string]any{"jsonrpc": "2.0", "id": id, "method": method}
	if params != nil {
		req["params"] = params
	}
	if err := pluginapi.WriteFrame(h.inW, req, pluginapi.DefaultMaxFrameBytes); err != nil {
		h.t.Fatalf("WriteFrame(%s): %v", method, err)
	}
	raw, err := pluginapi.ReadFrame(h.reader, pluginapi.DefaultMaxFrameBytes)
	if err != nil {
		h.t.Fatalf("ReadFrame(%s): %v", method, err)
	}
	var resp pluginapi.Response
	if err := json.Unmarshal(raw, &resp); err != nil {
		h.t.Fatalf("Unmarshal(%s): %v", method, err)
	}
	return resp
}

func (h *rpcPipeHarness) closeAndWait() {
	h.t.Helper()
	_ = h.inW.Close()
	select {
	case err := <-h.serveErr:
		if err != nil {
			h.t.Fatalf("Serve error: %v", err)
		}
	case <-time.After(3 * time.Second):
		h.t.Fatal("Serve did not exit")
	}
}

func TestManifestValidationAndIsolation(t *testing.T) {
	t.Parallel()
	m, err := LoadManifest()
	if err != nil {
		t.Fatalf("LoadManifest: %v", err)
	}
	if err := m.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if m.ID != "vernier.office" || m.ManifestVersion != pluginapi.ManifestVersionV1 {
		t.Fatalf("unexpected manifest identity: %+v", m)
	}
	if len(m.Capabilities) != 1 || m.Capabilities[0] != pluginapi.CapabilityDocumentExtract {
		t.Fatalf("unexpected capabilities: %+v", m.Capabilities)
	}
	if len(m.Permissions.Network) != 0 || len(m.Permissions.Secrets) != 0 {
		t.Fatalf("office plugin must request zero network and secret permissions: %+v", m.Permissions)
	}

	srv, err := NewServer(NewExtractor())
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	var buf bytes.Buffer
	if err := srv.WriteManifestJSON(&buf); err != nil {
		t.Fatalf("WriteManifestJSON: %v", err)
	}
	if _, err := pluginapi.ParseManifest(buf.Bytes()); err != nil {
		t.Fatalf("ParseManifest(WriteManifestJSON): %v", err)
	}

	// Verify zero static imports of vernier/internal/*.
	fset := token.NewFileSet()
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") {
			continue
		}
		f, err := parser.ParseFile(fset, entry.Name(), nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("ParseFile(%s): %v", entry.Name(), err)
		}
		for _, imp := range f.Imports {
			p := strings.Trim(imp.Path.Value, `"`)
			if strings.HasPrefix(p, "vernier/internal/") {
				t.Fatalf("%s imports forbidden internal package %q", entry.Name(), p)
			}
		}
	}
}

func TestRPCRoundTripXLSXDOCXPDFAndErrors(t *testing.T) {
	dir := t.TempDir()
	xlsxRef := writeSampleXLSXFileRef(t, dir)
	docxRef := writeSampleDOCXFileRef(t, dir)
	pdfRef := writeSamplePDFFileRef(t, dir)
	badExtPath := filepath.Join(dir, "notes.txt")
	if err := os.WriteFile(badExtPath, []byte("plain text"), 0o600); err != nil {
		t.Fatalf("write txt: %v", err)
	}
	txtRef, err := pluginapi.NewFileRef(badExtPath, "text/plain")
	if err != nil {
		t.Fatalf("NewFileRef txt: %v", err)
	}

	srv, err := NewServer(NewExtractor())
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	h := startRPCHarness(t, srv)

	// 1. plugin/initialize with deterministic pdftotext_binary override so PDF uses pure-Go fallback.
	initResp := h.call(1, pluginapi.MethodInitialize, pluginapi.InitializeParams{
		ProtocolVersion: pluginapi.ProtocolVersion,
		PluginID:        "vernier.office",
		TempDir:         dir,
		Config: map[string]any{
			"max_entry_bytes":      32 * 1024 * 1024,
			"pdf_timeout_seconds":  10,
			"pdf_max_output_bytes": 4 * 1024 * 1024,
			"pdftotext_binary":     "nonexistent-pdftotext-for-test",
		},
	})
	if initResp.Error != nil {
		t.Fatalf("initialize error: %+v", initResp.Error)
	}

	// 2. plugin/health
	healthResp := h.call(2, pluginapi.MethodHealth, nil)
	if healthResp.Error != nil {
		t.Fatalf("health error: %+v", healthResp.Error)
	}
	var health pluginapi.HealthResult
	if err := json.Unmarshal(healthResp.Result, &health); err != nil || health.Status != pluginapi.HealthStatusOK {
		t.Fatalf("unexpected health result: %+v, err=%v", health, err)
	}

	// 3. document/extract XLSX
	xlsxRes := mustExtractRPC(t, h, 3, xlsxRef)
	if xlsxRes.Title != "budget" || !strings.Contains(xlsxRes.Markdown, "## Sheet: Summary") ||
		!strings.Contains(xlsxRes.Markdown, "| Metric | Value |") || !strings.Contains(xlsxRes.Markdown, "| Revenue | 4200 |") {
		t.Fatalf("unexpected XLSX result: %+v", xlsxRes)
	}

	// 4. document/extract DOCX (headings + list + table with gridSpan)
	docxRes := mustExtractRPC(t, h, 4, docxRef)
	if docxRes.Title != "Project Brief" || !strings.Contains(docxRes.Markdown, "# Project Brief") ||
		!strings.Contains(docxRes.Markdown, "- First item") || !strings.Contains(docxRes.Markdown, "| Merged |  |") ||
		!strings.Contains(docxRes.Markdown, "| Left | Right |") {
		t.Fatalf("unexpected DOCX result: %+v", docxRes)
	}

	// 5. document/extract PDF via pure-Go dslipak/pdf fallback
	pdfRes := mustExtractRPC(t, h, 5, pdfRef)
	if pdfRes.Title != "manual" || !strings.Contains(pdfRes.Markdown, "## Page 1") ||
		!strings.Contains(pdfRes.Markdown, "First page") || !strings.Contains(pdfRes.Markdown, "## Page 3") ||
		!strings.Contains(pdfRes.Markdown, "Third page") || !strings.Contains(pdfRes.Markdown, "Second stream") {
		t.Fatalf("unexpected PDF result: %+v", pdfRes)
	}
	if len(pdfRes.Warnings) == 0 {
		t.Fatalf("expected fallback warning in PDF result, got none")
	}

	// 6. Unsupported format returns -32101
	badExtResp := h.call(6, pluginapi.MethodDocumentExtract, pluginapi.DocumentExtractParams{File: txtRef})
	if badExtResp.Error == nil || badExtResp.Error.Code != ErrCodeUnsupportedFormat {
		t.Fatalf("unsupported format = %+v, want code %d", badExtResp.Error, ErrCodeUnsupportedFormat)
	}

	// 7. Corrupted SHA-256 rejected by ReadAllVerified
	tampered := xlsxRef
	tampered.SHA256 = strings.Repeat("0", 64)
	tamperResp := h.call(7, pluginapi.MethodDocumentExtract, pluginapi.DocumentExtractParams{File: tampered})
	if tamperResp.Error == nil || tamperResp.Error.Code != pluginapi.ErrCodeInvalidParams {
		t.Fatalf("tampered FileRef = %+v, want ErrCodeInvalidParams", tamperResp.Error)
	}

	// 8. plugin/shutdown
	shutResp := h.call(8, pluginapi.MethodShutdown, nil)
	if shutResp.Error != nil || !strings.Contains(string(shutResp.Result), `"ok":true`) {
		t.Fatalf("shutdown resp = %+v", shutResp)
	}
	h.closeAndWait()
}

func TestDOCXZipBombAndInvalidArchiveErrorCodes(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()

	// Build a DOCX whose word/document.xml exceeds the configured max_entry_bytes (2048 bytes).
	bigXML := `<document><body><p><r><t>` + strings.Repeat("A", 4096) + `</t></r></p></body></document>`
	bombPath := filepath.Join(dir, "bomb.docx")
	if err := os.WriteFile(bombPath, buildTestZip(t, map[string]string{"word/document.xml": bigXML}), 0o600); err != nil {
		t.Fatalf("write bomb.docx: %v", err)
	}
	bombRef, err := pluginapi.NewFileRef(bombPath, "application/vnd.openxmlformats-officedocument.wordprocessingml.document")
	if err != nil {
		t.Fatalf("NewFileRef bomb: %v", err)
	}

	// Invalid ZIP archive.
	corruptPath := filepath.Join(dir, "corrupt.xlsx")
	if err := os.WriteFile(corruptPath, []byte("not-a-zip"), 0o600); err != nil {
		t.Fatalf("write corrupt.xlsx: %v", err)
	}
	corruptRef, err := pluginapi.NewFileRef(corruptPath, "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet")
	if err != nil {
		t.Fatalf("NewFileRef corrupt: %v", err)
	}

	// Invalid PDF with unavailable pdftotext -> -32104.
	invalidPDFPath := filepath.Join(dir, "broken.pdf")
	if err := os.WriteFile(invalidPDFPath, []byte("not-a-pdf"), 0o600); err != nil {
		t.Fatalf("write broken.pdf: %v", err)
	}
	invalidPDFRef, err := pluginapi.NewFileRef(invalidPDFPath, "application/pdf")
	if err != nil {
		t.Fatalf("NewFileRef broken.pdf: %v", err)
	}

	srv, err := NewServer(NewExtractor())
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	h := startRPCHarness(t, srv)

	initResp := h.call(1, pluginapi.MethodInitialize, pluginapi.InitializeParams{
		ProtocolVersion: pluginapi.ProtocolVersion,
		PluginID:        "vernier.office",
		Config: map[string]any{
			"max_entry_bytes":  2048,
			"pdftotext_binary": "nonexistent-pdftotext-for-test",
		},
	})
	if initResp.Error != nil {
		t.Fatalf("initialize: %+v", initResp.Error)
	}

	bombResp := h.call(2, pluginapi.MethodDocumentExtract, pluginapi.DocumentExtractParams{File: bombRef})
	if bombResp.Error == nil || bombResp.Error.Code != ErrCodeOfficeEntryTooLarge {
		t.Fatalf("zip bomb resp = %+v, want code %d", bombResp.Error, ErrCodeOfficeEntryTooLarge)
	}

	corruptResp := h.call(3, pluginapi.MethodDocumentExtract, pluginapi.DocumentExtractParams{File: corruptRef})
	if corruptResp.Error == nil || corruptResp.Error.Code != ErrCodeInvalidOfficeArchive {
		t.Fatalf("corrupt archive resp = %+v, want code %d", corruptResp.Error, ErrCodeInvalidOfficeArchive)
	}

	pdfErrResp := h.call(4, pluginapi.MethodDocumentExtract, pluginapi.DocumentExtractParams{File: invalidPDFRef})
	if pdfErrResp.Error == nil || pdfErrResp.Error.Code != ErrCodePDFConverterUnavailable {
		t.Fatalf("invalid PDF resp = %+v, want code %d", pdfErrResp.Error, ErrCodePDFConverterUnavailable)
	}

	_ = h.call(5, pluginapi.MethodShutdown, nil)
	h.closeAndWait()
}

func TestPDFOutputLimitErrorCode(t *testing.T) {
	t.Parallel()
	data := makeSamplePDF()
	_, err := readPDFText(context.Background(), data, 4)
	if !errors.Is(err, ErrPDFOutputTooLarge) {
		t.Fatalf("readPDFText limit err = %v, want ErrPDFOutputTooLarge", err)
	}
	mapped := mapExtractError(errors.Join(ErrPDFConverterUnavailable, err))
	var rpcErr *pluginapi.RPCError
	if !errors.As(mapped, &rpcErr) || rpcErr.Code != ErrCodePDFOutputTooLarge {
		t.Fatalf("mapped error = %v, want RPC code %d", mapped, ErrCodePDFOutputTooLarge)
	}
}

func TestOfficeParityEdgeCasesAndRedaction(t *testing.T) {
	t.Parallel()

	// XLSX chartsheet + sparse boolean cells + OpenXML _xHHHH_ escapes + redacted syntax error.
	chartAndTable := buildTestZip(t, map[string]string{
		"xl/workbook.xml":            `<workbook xmlns:r="rels"><sheets><sheet name="Chart" r:id="r1"/><sheet name="Data" r:id="r2"/></sheets></workbook>`,
		"xl/_rels/workbook.xml.rels": `<Relationships><Relationship Id="r1" Target="chartsheets/sheet1.xml"/><Relationship Id="r2" Target="/xl/worksheets/sheet1.xml"/></Relationships>`,
		"xl/chartsheets/sheet1.xml":  `<chartsheet/>`,
		"xl/sharedStrings.xml":       `<sst><si><t>A_x005F_B</t></si></sst>`,
		"xl/worksheets/sheet1.xml":   `<worksheet><sheetData><row><c t="s"><v>0</v></c><c r="C1" t="b"><v>true</v></c></row></sheetData></worksheet>`,
	})
	res, err := extractXLSX("report", chartAndTable, DefaultMaxOfficeEntryBytes)
	if err != nil {
		t.Fatalf("extractXLSX chart+table: %v", err)
	}
	if !strings.Contains(res.Markdown, "## Sheet: Data") || !strings.Contains(res.Markdown, "| A_B |  | TRUE |") {
		t.Fatalf("unexpected XLSX parity output: %q", res.Markdown)
	}

	// Malformed XML must identify part without leaking document text.
	badXML := buildTestZip(t, map[string]string{
		"word/document.xml": `<document><secret-doc-text></document>`,
	})
	if _, err := extractDOCX("leak", badXML, DefaultMaxOfficeEntryBytes); !errors.Is(err, ErrInvalidOfficeArchive) || strings.Contains(err.Error(), "secret-doc-text") {
		t.Fatalf("expected redacted ErrInvalidOfficeArchive, got %v", err)
	}
}

func mustExtractRPC(t *testing.T, h *rpcPipeHarness, id int, ref pluginapi.FileRef) pluginapi.DocumentExtractResult {
	t.Helper()
	resp := h.call(id, pluginapi.MethodDocumentExtract, pluginapi.DocumentExtractParams{File: ref})
	if resp.Error != nil {
		t.Fatalf("document/extract(%s) failed: %+v", ref.Filename, resp.Error)
	}
	var res pluginapi.DocumentExtractResult
	if err := json.Unmarshal(resp.Result, &res); err != nil {
		t.Fatalf("unmarshal DocumentExtractResult: %v", err)
	}
	return res
}

func writeSampleXLSXFileRef(t *testing.T, dir string) pluginapi.FileRef {
	t.Helper()
	f := excelize.NewFile()
	defer f.Close()
	if err := f.SetSheetName("Sheet1", "Summary"); err != nil {
		t.Fatalf("SetSheetName: %v", err)
	}
	cells := map[string]any{
		"A1": "Metric", "B1": "Value",
		"A2": "Revenue", "B2": 4200,
	}
	for coord, val := range cells {
		if err := f.SetCellValue("Summary", coord, val); err != nil {
			t.Fatalf("SetCellValue(%s): %v", coord, err)
		}
	}
	outPath := filepath.Join(dir, "budget.xlsx")
	if err := f.SaveAs(outPath); err != nil {
		t.Fatalf("SaveAs: %v", err)
	}
	ref, err := pluginapi.NewFileRef(outPath, "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet")
	if err != nil {
		t.Fatalf("NewFileRef xlsx: %v", err)
	}
	return ref
}

func writeSampleDOCXFileRef(t *testing.T, dir string) pluginapi.FileRef {
	t.Helper()
	docXML := `<?xml version="1.0" encoding="UTF-8"?>
<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">
  <w:body>
    <w:p><w:pPr><w:pStyle w:val="Heading1"/></w:pPr><w:r><w:t>Project Brief</w:t></w:r></w:p>
    <w:p><w:pPr><w:numPr/></w:pPr><w:r><w:t>First item</w:t></w:r></w:p>
    <w:tbl>
      <w:tr><w:tc><w:tcPr><w:gridSpan w:val="2"/></w:tcPr><w:p><w:r><w:t>Merged</w:t></w:r></w:p></w:tc></w:tr>
      <w:tr>
        <w:tc><w:p><w:r><w:t>Left</w:t></w:r></w:p></w:tc>
        <w:tc><w:p><w:r><w:t>Right</w:t></w:r></w:p></w:tc>
      </w:tr>
    </w:tbl>
  </w:body>
</w:document>`
	outPath := filepath.Join(dir, "brief.docx")
	if err := os.WriteFile(outPath, buildTestZip(t, map[string]string{"word/document.xml": docXML}), 0o600); err != nil {
		t.Fatalf("write brief.docx: %v", err)
	}
	ref, err := pluginapi.NewFileRef(outPath, "application/vnd.openxmlformats-officedocument.wordprocessingml.document")
	if err != nil {
		t.Fatalf("NewFileRef docx: %v", err)
	}
	return ref
}

func writeSamplePDFFileRef(t *testing.T, dir string) pluginapi.FileRef {
	t.Helper()
	outPath := filepath.Join(dir, "manual.pdf")
	if err := os.WriteFile(outPath, makeSamplePDF(), 0o600); err != nil {
		t.Fatalf("write manual.pdf: %v", err)
	}
	ref, err := pluginapi.NewFileRef(outPath, "application/pdf")
	if err != nil {
		t.Fatalf("NewFileRef pdf: %v", err)
	}
	return ref
}

func buildTestZip(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("zip.Create(%s): %v", name, err)
		}
		if _, err := io.WriteString(w, body); err != nil {
			t.Fatalf("zip write(%s): %v", name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip.Close: %v", err)
	}
	return buf.Bytes()
}

func makeSamplePDF() []byte {
	stream := func(text string) string {
		body := "BT /F1 14 Tf 50 700 Td (" + text + ") Tj ET\n"
		return fmt.Sprintf("<< /Length %d >>\nstream\n%sendstream", len(body), body)
	}
	objects := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Count 3 /Kids [3 0 R 4 0 R 5 0 R] /MediaBox [0 0 612 792] /Resources << /Font << /F1 6 0 R >> >> >>",
		"<< /Type /Page /Parent 2 0 R /Contents 7 0 R >>",
		"<< /Type /Page /Parent 2 0 R >>",
		"<< /Type /Page /Parent 2 0 R /Contents [8 0 R 9 0 R] >>",
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
		stream("First page"),
		stream("Third page "),
		stream("Second stream"),
	}
	var b strings.Builder
	b.WriteString("%PDF-1.4\n")
	offsets := make([]int, 0, len(objects))
	for i, obj := range objects {
		offsets = append(offsets, b.Len())
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, obj)
	}
	xref := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(objects)+1)
	for _, offset := range offsets {
		fmt.Fprintf(&b, "%010d 00000 n \n", offset)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objects)+1, xref)
	return []byte(b.String())
}
