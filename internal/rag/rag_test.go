package rag

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestScanDirSafetyAndExclusions(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	outerDir := t.TempDir()
	outsideSecret := filepath.Join(outerDir, "outside.md")
	mustWriteFile(t, outsideSecret, "# Top Secret Outside\n")
	outsideSub := filepath.Join(outerDir, "outside_sub")
	mustWriteFile(t, filepath.Join(outsideSub, "leak.md"), "# Leak\n")

	rootDir := t.TempDir()
	mustWriteFile(t, filepath.Join(rootDir, "docs", "arch.md"), "# Architecture\nDetails\n")
	mustWriteFile(t, filepath.Join(rootDir, "schema", "types.xsd"), `<xs:schema/>`)
	mustWriteFile(t, filepath.Join(rootDir, "big.txt"), strings.Repeat("a", 512))

	for _, rel := range []string{
		".env", ".env.prod", "id_rsa.key", "tls.pem", "keystore.p12", "trust.jks",
		"api_token.txt", ".DS_Store", ".git/config.yaml", ".worktrees/tmp.md",
		"node_modules/pkg/readme.md", "build/out.json", "target/out.xml", "ignore.bin",
	} {
		mustWriteFile(t, filepath.Join(rootDir, rel), "ignored")
	}

	mustSymlink(t, outsideSecret, filepath.Join(rootDir, "escape.md"))
	mustSymlink(t, outsideSub, filepath.Join(rootDir, "escape_dir"))
	mustSymlink(t, filepath.Join(rootDir, "docs", "arch.md"), filepath.Join(rootDir, "link_inside.md"))

	res, err := ScanDir(ctx, rootDir, ScanOptions{MaxFileSize: 256})
	if err != nil {
		t.Fatalf("ScanDir: %v", err)
	}
	if len(res.Files) != 2 || res.Files[0].RelPath != "docs/arch.md" || res.Files[1].RelPath != "schema/types.xsd" {
		t.Fatalf("unexpected files: %+v", res.Files)
	}
	sum := sha256.Sum256([]byte("# Architecture\nDetails\n"))
	if res.Files[0].ContentSHA256 != hex.EncodeToString(sum[:]) {
		t.Fatalf("sha256 mismatch: got %s", res.Files[0].ContentSHA256)
	}

	globRes, err := ScanDir(ctx, rootDir, ScanOptions{IncludeGlobs: []string{"docs/**/*.md"}, MaxFileSize: 256})
	if err != nil || len(globRes.Files) != 1 || globRes.Files[0].RelPath != "docs/arch.md" {
		t.Fatalf("unexpected glob result: err=%v files=%+v", err, globRes.Files)
	}

	for _, bad := range []string{"../outside.md", "escape.md", "link_inside.md", ".env", "id_rsa.key"} {
		if _, err := ReadFileSafe(rootDir, bad, 1024); err == nil {
			t.Fatalf("expected ReadFileSafe to reject %q", bad)
		}
	}
	if raw, err := ReadFileSafe(rootDir, "docs/arch.md", 1024); err != nil || !strings.Contains(string(raw), "# Architecture") {
		t.Fatalf("ReadFileSafe valid file failed: %v", err)
	}
}

func TestExtractTextFormats(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	mdInput := "# Главный заголовок\n\nIntro\n\n## Раздел\n\n```bash\n# not a heading\necho ok\n```\n"
	doc, err := Extract(ctx, "docs/guide.md", []byte(mdInput), ExtractOptions{})
	if err != nil || doc.Title != "Главный заголовок" || len(doc.TOC) != 2 {
		t.Fatalf("extract md: err=%v title=%q toc=%+v", err, doc.Title, doc.TOC)
	}

	yamlDoc, err := Extract(ctx, "cfg/service.yaml", []byte("server:\n  port: 8080\nkafka:\n  topic: events\n"), ExtractOptions{})
	if err != nil || !strings.Contains(yamlDoc.Markdown, "## kafka") {
		t.Fatalf("extract yaml: %v md=%s", err, yamlDoc.Markdown)
	}

	jsonDoc, err := Extract(ctx, "api/spec.json", []byte(`{"info":{"v":1},"paths":{"/a":{}}}`), ExtractOptions{})
	if err != nil || !strings.Contains(jsonDoc.Markdown, "## paths") {
		t.Fatalf("extract json: %v md=%s", err, jsonDoc.Markdown)
	}

	sqlDoc, err := Extract(ctx, "db/init.sql", []byte("-- name: ListDocs :many\nSELECT 1;\nCREATE TABLE rag_docs (id int);\n"), ExtractOptions{})
	if err != nil || !strings.Contains(sqlDoc.Markdown, "## ListDocs") || !strings.Contains(sqlDoc.Markdown, "## rag_docs") {
		t.Fatalf("extract sql: %v md=%s", err, sqlDoc.Markdown)
	}

	pumlDoc, err := Extract(ctx, "diag/flow.puml", []byte("@startuml Kafka Flow\nA -> B: msg\n@enduml\n"), ExtractOptions{})
	if err != nil || pumlDoc.Title != "Kafka Flow" {
		t.Fatalf("extract puml: %v title=%q", err, pumlDoc.Title)
	}

	xsdInput := `<?xml version="1.0"?><xs:schema xmlns:xs="http://www.w3.org/2001/XMLSchema">
  <xs:complexType name="OrderReport"><xs:annotation><xs:documentation>Order schema report</xs:documentation></xs:annotation>
    <xs:sequence><xs:element name="score" type="xs:int"/></xs:sequence></xs:complexType></xs:schema>`
	xsdDoc, err := Extract(ctx, "orders/report.xsd", []byte(xsdInput), ExtractOptions{})
	if err != nil || !strings.Contains(xsdDoc.Markdown, "## complexType: OrderReport") || !strings.Contains(xsdDoc.Markdown, "`score`: `xs:int`") {
		t.Fatalf("extract xsd: %v md=%s", err, xsdDoc.Markdown)
	}

	csvDoc, err := Extract(ctx, "data/rates.csv", []byte("code,rate\nUSD,90.5\nEUR,98.2\n"), ExtractOptions{})
	if err != nil || !strings.Contains(csvDoc.Markdown, "| code | rate |") || !strings.Contains(csvDoc.Markdown, "| --- | --- |") {
		t.Fatalf("extract csv: %v md=%s", err, csvDoc.Markdown)
	}

	htmlInput := `<html><head><style>.x{color:red}</style><script>alert("xss")</script></head>
<body><h1>Спецификация</h1><p>Основной текст &amp; детали.</p></body></html>`
	htmlDoc, err := Extract(ctx, "web/page.html", []byte(htmlInput), ExtractOptions{})
	if err != nil || strings.Contains(htmlDoc.Markdown, "alert") || strings.Contains(htmlDoc.Markdown, "color:red") {
		t.Fatalf("extract html unsafe: err=%v md=%s", err, htmlDoc.Markdown)
	}
	if !strings.Contains(htmlDoc.Markdown, "# Спецификация") || !strings.Contains(htmlDoc.Markdown, "Основной текст & детали.") {
		t.Fatalf("extract html content missing: %s", htmlDoc.Markdown)
	}
}

type stubPDFConverter struct {
	text string
	err  error
}

func (s stubPDFConverter) ConvertPDF(_ context.Context, _ string) (string, error) {
	return s.text, s.err
}

func TestExtractPDF(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	doc, err := Extract(ctx, "docs/manual.pdf", []byte("%PDF-1.4"), ExtractOptions{
		PDFConverter: stubPDFConverter{text: "Page one text\fPage two text"},
	})
	if err != nil || !strings.Contains(doc.Markdown, "## Page 1") || !strings.Contains(doc.Markdown, "## Page 2") {
		t.Fatalf("extract pdf stub: err=%v md=%s", err, doc.Markdown)
	}

	_, err = Extract(ctx, "docs/manual.pdf", []byte("%PDF-1.4"), ExtractOptions{
		PDFConverter: &PDFToTextConverter{Binary: "nonexistent-pdftotext-binary-xyz"},
	})
	if !errors.Is(err, ErrPDFConverterUnavailable) {
		t.Fatalf("expected ErrPDFConverterUnavailable, got %v", err)
	}
}

func TestExtractXLSXAndTableChunking(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	xlsxBytes := buildSyntheticXLSX(t)
	if _, err := Extract(ctx, "mapping/fields.xlsx", xlsxBytes, ExtractOptions{}); !errors.Is(err, ErrBinaryExtractorUnavailable) {
		t.Fatalf("expected ErrBinaryExtractorUnavailable without plugin, got %v", err)
	}

	var md strings.Builder
	md.WriteString("# fields\n\n## Sheet: Сводка\n\n| A1 |  | C1_val |\n| --- | --- | --- |\n\n## Sheet: Тарифы\n\n| Код | Поле | Описание |\n| --- | --- | --- |\n")
	for i := 2; i <= 11; i++ {
		fmt.Fprintf(&md, "| K%02d | field_%02d | Описание правила расчёта тарифа строка %02d |\n", i, i, i)
	}
	plugin := &boundedOfficePluginStub{doc: finalizeDoc("fields", md.String())}
	doc, err := Extract(ctx, "mapping/fields.xlsx", xlsxBytes, ExtractOptions{BinaryExtractor: plugin})
	if err != nil {
		t.Fatalf("extract xlsx: %v", err)
	}
	for _, want := range []string{"## Sheet: Сводка", "## Sheet: Тарифы", "| Код | Поле | Описание |", "| A1 |  | C1_val |"} {
		if !strings.Contains(doc.Markdown, want) {
			t.Fatalf("xlsx markdown missing %q:\n%s", want, doc.Markdown)
		}
	}

	chunks := ChunkMarkdown(doc.Markdown, ChunkOptions{
		SourceKey:      "acme-analytics",
		AuthorityLabel: AuthorityLabel(AuthorityFunctional),
		RelPath:        "mapping/fields.xlsx",
		TargetRunes:    220,
		OverlapRunes:   40,
	})
	var tariffChunks []Chunk
	for _, ch := range chunks {
		if strings.Contains(ch.SectionPath, "Тарифы") {
			tariffChunks = append(tariffChunks, ch)
		}
	}
	if len(tariffChunks) < 2 {
		t.Fatalf("expected Тарифы table to split into >= 2 chunks, got %d", len(tariffChunks))
	}
	wantPrefix := "[source: acme-analytics | authority: functional | file: mapping/fields.xlsx | section: fields > Sheet: Тарифы]\n"
	for i, ch := range tariffChunks {
		if !strings.Contains(ch.Content, "| Код | Поле | Описание |\n| --- | --- | --- |") {
			t.Fatalf("chunk %d missing repeated table header:\n%s", i, ch.Content)
		}
		if !strings.HasPrefix(ch.EmbedText, wantPrefix) {
			t.Fatalf("chunk %d bad EmbedText prefix:\n%s", i, ch.EmbedText)
		}
	}

	if _, err := Extract(ctx, "mapping/fields.xlsx", xlsxBytes, ExtractOptions{BinaryExtractor: plugin, MaxOfficeEntryBytes: 64}); !errors.Is(err, ErrOfficeEntryTooLarge) {
		t.Fatalf("expected ErrOfficeEntryTooLarge, got %v", err)
	}
}

func TestExtractXLSXWithoutWorkbook(t *testing.T) {
	t.Parallel()
	const sheet = `<worksheet><sheetData><row>
		<c r="A1" t="inlineStr"><is><r><t>Тест</t></r><r><t>овый</t></r></is></c>
		<c r="C1" t="b"><v>1</v></c><c r="D1" t="b"><v>0</v></c><c r="E1"/>
	</row></sheetData></worksheet>`
	data := buildZipArchive(t, map[string]string{"xl/worksheets/sheet1.xml": sheet})
	if _, err := Extract(t.Context(), "data.xlsx", data, ExtractOptions{}); !errors.Is(err, ErrBinaryExtractorUnavailable) {
		t.Fatalf("expected ErrBinaryExtractorUnavailable without plugin, got %v", err)
	}
	const want = "# data\n\n## Sheet: Sheet1\n\n| Тестовый |  | TRUE | FALSE |  |\n| --- | --- | --- | --- | --- |\n"
	plugin := &boundedOfficePluginStub{doc: finalizeDoc("data", want)}
	doc, err := Extract(t.Context(), "data.xlsx", data, ExtractOptions{BinaryExtractor: plugin, MaxOfficeEntryBytes: int64(len(data))})
	if err != nil {
		t.Fatal(err)
	}
	if doc.Markdown != want {
		t.Fatalf("unexpected worksheet Markdown: %q", doc.Markdown)
	}
	_, err = Extract(t.Context(), "data.xlsx", data, ExtractOptions{BinaryExtractor: plugin, MaxOfficeEntryBytes: int64(len(data) - 1)})
	if !errors.Is(err, ErrOfficeEntryTooLarge) {
		t.Fatalf("over limit by one byte: got %v, want ErrOfficeEntryTooLarge", err)
	}
}

func TestExtractXLSXRejectsBrokenXML(t *testing.T) {
	t.Parallel()
	for name, broken := range map[string]string{
		"xl/worksheets/sheet1.xml": `<worksheet><row><c><v>42</v></row></worksheet>`,
		"xl/sharedStrings.xml":     `<sst><si><t>unfinished`,
	} {
		data := buildZipArchive(t, map[string]string{name: broken})
		if _, err := Extract(t.Context(), "data.xlsx", data, ExtractOptions{}); !errors.Is(err, ErrBinaryExtractorUnavailable) {
			t.Errorf("%s default: got %v, want ErrBinaryExtractorUnavailable", name, err)
		}
		plugin := &stubBinaryExtractor{exts: map[string]bool{".xlsx": true}, err: ErrInvalidOfficeArchive}
		_, err := Extract(t.Context(), "data.xlsx", data, ExtractOptions{BinaryExtractor: plugin})
		if !errors.Is(err, ErrInvalidOfficeArchive) {
			t.Errorf("%s: got %v, want ErrInvalidOfficeArchive", name, err)
		}
	}
}

func TestExtractDOCX(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	docxBytes := buildSyntheticDOCX(t)
	if _, err := Extract(ctx, "specs/contract.docx", docxBytes, ExtractOptions{}); !errors.Is(err, ErrBinaryExtractorUnavailable) {
		t.Fatalf("expected ErrBinaryExtractorUnavailable without plugin, got %v", err)
	}
	const wantMD = "# Контракт интеграции\n\n## Требования SLA\n\nВремя ответа сервиса не превышает 500ms.\n\n| Параметр | Значение |\n| --- | --- |\n| timeout | 15s |\n"
	plugin := &stubBinaryExtractor{
		exts: map[string]bool{".docx": true},
		doc:  extractMarkdown("contract", wantMD),
	}
	doc, err := Extract(ctx, "specs/contract.docx", docxBytes, ExtractOptions{BinaryExtractor: plugin})
	if err != nil || doc.Title != "Контракт интеграции" {
		t.Fatalf("extract docx: err=%v title=%q", err, doc.Title)
	}
	for _, want := range []string{
		"# Контракт интеграции", "## Требования SLA",
		"Время ответа сервиса не превышает 500ms.", "| Параметр | Значение |", "| timeout | 15s |",
	} {
		if !strings.Contains(doc.Markdown, want) {
			t.Fatalf("docx markdown missing %q:\n%s", want, doc.Markdown)
		}
	}
}

func TestChunkerTOCAndReadSection(t *testing.T) {
	t.Parallel()
	md := strings.Join([]string{
		"# Архитектура", "", "Общее описание платформы.", "",
		"## Топология Kafka", "", "Топики команд и событий.", "",
		"### DLQ", "", "Политика ретраев и деградации.", "",
		"```go", "// # fake heading inside code fence", "func handleDLQ() {}", "```", "",
		"## Безопасность", "", "Шифрование и аудит.",
	}, "\n")

	sections, toc := BuildSectionsAndTOC(md)
	if len(toc) != 4 || len(sections) != 4 || toc[2].SectionPath != "Архитектура > Топология Kafka > DLQ" {
		t.Fatalf("unexpected toc/sections: toc=%+v", toc)
	}
	sliced := md[toc[2].ByteOffset : toc[2].ByteOffset+toc[2].ByteLen]
	if !strings.HasPrefix(sliced, "### DLQ") || strings.Contains(sliced, "## Безопасность") {
		t.Fatalf("bad TOC byte slice:\n%s", sliced)
	}

	secText, entry, ok := ReadSection(md, "Топология Kafka > DLQ", 0)
	if !ok || entry.Heading != "DLQ" || !strings.Contains(secText, "handleDLQ") {
		t.Fatalf("ReadSection failed: ok=%v entry=%+v text=%q", ok, entry, secText)
	}
	trunc, _, ok := ReadSection(md, "Топология Kafka", 60)
	if !ok || len(trunc) > 60 || !strings.HasSuffix(trunc, "[truncated]") {
		t.Fatalf("ReadSection truncation failed: len=%d text=%q", len(trunc), trunc)
	}
}

func TestEmbeddersAndVectorCodec(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	var ollamaCalls int
	ollamaSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/tags":
			_, _ = w.Write([]byte(`{"models":[]}`))
		case "/api/embed":
			ollamaCalls++
			var req ollamaEmbedRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			embs := make([][]float32, len(req.Input))
			for i := range req.Input {
				embs[i] = []float32{3, 4, 0}
			}
			_ = json.NewEncoder(w).Encode(ollamaEmbedResponse{Embeddings: embs})
		default:
			http.NotFound(w, r)
		}
	}))
	defer ollamaSrv.Close()

	ollama := NewOllamaEmbedder(OllamaConfig{BaseURL: ollamaSrv.URL, Model: "qwen3-embedding:0.6b", BatchSize: 2})
	if ollama.Provider() != "ollama" || ollama.Model() != "qwen3-embedding:0.6b" || !ollama.Available(ctx) {
		t.Fatalf("ollama probe/identity failed")
	}
	vecs, err := ollama.Embed(ctx, []string{"one", "two", "three"})
	if err != nil || len(vecs) != 3 || ollamaCalls != 2 {
		t.Fatalf("ollama Embed: err=%v len=%d calls=%d", err, len(vecs), ollamaCalls)
	}
	if math.Abs(float64(vecs[0][0]-0.6)) > 1e-5 || math.Abs(float64(vecs[0][1]-0.8)) > 1e-5 {
		t.Fatalf("expected L2-normalized [0.6, 0.8, 0], got %v", vecs[0])
	}

	const secretKey = "sk-test-secret-never-log"
	openAISrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+secretKey {
			http.Error(w, "unauthorized "+secretKey, http.StatusUnauthorized)
			return
		}
		if r.URL.Path == "/v1/models" {
			return
		}
		_, _ = w.Write([]byte(`{"data":[{"index":1,"embedding":[0,5]},{"index":0,"embedding":[5,0]}]}`))
	}))
	defer openAISrv.Close()

	oai := NewOpenAIEmbedder(OpenAIConfig{BaseURL: openAISrv.URL, APIKey: secretKey})
	if !oai.Available(ctx) {
		t.Fatalf("expected openai Available == true")
	}
	oaiVecs, err := oai.Embed(ctx, []string{"a", "b"})
	if err != nil || math.Abs(float64(oaiVecs[0][0]-1.0)) > 1e-5 || math.Abs(float64(oaiVecs[1][1]-1.0)) > 1e-5 {
		t.Fatalf("openai Embed failed: err=%v vecs=%+v", err, oaiVecs)
	}
	badOAI := NewOpenAIEmbedder(OpenAIConfig{BaseURL: openAISrv.URL, APIKey: "sk-wrong-secret"})
	if _, err := badOAI.Embed(ctx, []string{"a"}); err == nil || strings.Contains(err.Error(), "sk-wrong-secret") || strings.Contains(err.Error(), secretKey) {
		t.Fatalf("unexpected openai auth error: %v", err)
	}

	closedSrv := httptest.NewServer(http.NotFoundHandler())
	closedURL := closedSrv.URL
	closedSrv.Close()
	if NewOllamaEmbedder(OllamaConfig{BaseURL: closedURL, ProbeTimeout: 200 * time.Millisecond}).Available(ctx) {
		t.Fatalf("expected closed server Available == false")
	}

	orig := []float32{0.6, -0.8, 0.0, 0.25}
	decoded, err := DecodeVector(EncodeVector(orig))
	if err != nil || len(decoded) != len(orig) {
		t.Fatalf("decode vector: err=%v len=%d", err, len(decoded))
	}
	for i := range orig {
		if decoded[i] != orig[i] {
			t.Fatalf("mismatch at %d: got %v want %v", i, decoded[i], orig[i])
		}
	}
	if _, err := DecodeVector([]byte{1, 2, 3}); !errors.Is(err, ErrInvalidVectorBytes) {
		t.Fatalf("expected ErrInvalidVectorBytes, got %v", err)
	}
	if dot := DotProduct([]float32{1, 0, 0, 0, 0}, []float32{1, 0, 0, 0, 0}); math.Abs(float64(dot-1)) > 1e-6 {
		t.Fatalf("unexpected dot product: %v", dot)
	}
}

func TestMemoryVectorIndexAndFuseRRF(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	idx := NewMemoryVectorIndex()
	idx.Upsert(
		VectorRecord{ChunkID: "c-norm", DocURI: "rag://norm/a.md", SourceKey: "norm", Authority: AuthorityNormative, Vector: []float32{1, 0, 0}},
		VectorRecord{ChunkID: "c-hist", DocURI: "rag://hist/b.md", SourceKey: "hist", Authority: AuthorityHistorical, Vector: []float32{1, 0, 0}},
		VectorRecord{ChunkID: "c-other", DocURI: "rag://prod/c.md", SourceKey: "prod", Authority: AuthorityProduct, Vector: []float32{0, 1, 0}},
	)
	if idx.Len() != 3 {
		t.Fatalf("expected len 3, got %d", idx.Len())
	}
	filtered := idx.Search([]float32{1, 0, 0}, SearchFilter{MaxAuthority: AuthorityProduct}, 5)
	if len(filtered) != 2 || filtered[0].ChunkID != "c-norm" {
		t.Fatalf("unexpected filtered search: %+v", filtered)
	}
	idx.DeleteByDoc("rag://prod/c.md")
	if idx.Len() != 2 {
		t.Fatalf("expected len 2 after delete, got %d", idx.Len())
	}

	lexical := []SearchHit{
		{ChunkID: "lex-only", DocURI: "rag://p/1", Authority: AuthorityProduct, Score: 0.9},
		{ChunkID: "hybrid", DocURI: "rag://p/2", Authority: AuthorityProduct, Score: 0.8},
	}
	dense := []SearchHit{
		{ChunkID: "vec-only", DocURI: "rag://p/3", Authority: AuthorityProduct, Score: 0.95},
		{ChunkID: "hybrid", DocURI: "rag://p/2", Authority: AuthorityProduct, Score: 0.90},
	}
	fused := FuseRRF(lexical, dense, RRFOptions{})
	if len(fused) != 3 || fused[0].ChunkID != "hybrid" || fused[0].LexicalRank != 2 || fused[0].VectorRank != 2 {
		t.Fatalf("expected hybrid hit #1 with both ranks, got: %+v", fused)
	}

	authFused := FuseRRF(
		[]SearchHit{{ChunkID: "old", DocURI: "rag://h/1", Authority: AuthorityHistorical}},
		[]SearchHit{{ChunkID: "spec", DocURI: "rag://n/1", Authority: AuthorityNormative}},
		RRFOptions{},
	)
	if len(authFused) != 2 || authFused[0].ChunkID != "spec" || authFused[0].Score <= authFused[1].Score {
		t.Fatalf("expected normative to beat historical: %+v", authFused)
	}

	reranked, err := (NoopReranker{}).Rerank(ctx, "query", fused, 2)
	if err != nil || len(reranked) != 2 || reranked[0].ChunkID != "hybrid" {
		t.Fatalf("NoopReranker failed: err=%v out=%+v", err, reranked)
	}
}

func mustWriteFile(t *testing.T, p, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", p, err)
	}
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", p, err)
	}
}

func mustSymlink(t *testing.T, oldname, newname string) {
	t.Helper()
	if err := os.Symlink(oldname, newname); err != nil {
		t.Fatalf("symlink %s -> %s: %v", newname, oldname, err)
	}
}

func buildZipArchive(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("zip create %s: %v", name, err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatalf("zip write %s: %v", name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip close: %v", err)
	}
	return buf.Bytes()
}

func buildSyntheticXLSX(t *testing.T) []byte {
	t.Helper()
	var rows strings.Builder
	rows.WriteString(`<row r="1"><c r="A1" t="s"><v>0</v></c><c r="B1" t="s"><v>1</v></c><c r="C1" t="s"><v>2</v></c></row>`)
	for i := 2; i <= 11; i++ {
		rows.WriteString(fmt.Sprintf(
			`<row r="%d"><c r="A%d" t="inlineStr"><is><t>K%02d</t></is></c><c r="B%d" t="inlineStr"><is><t>field_%02d</t></is></c><c r="C%d" t="inlineStr"><is><t>Описание правила расчёта тарифа строка %02d</t></is></c></row>`,
			i, i, i, i, i, i, i,
		))
	}
	return buildZipArchive(t, map[string]string{
		"xl/workbook.xml":            `<?xml version="1.0" encoding="UTF-8"?><workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><sheets><sheet name="Сводка" sheetId="1" r:id="rId1"/><sheet name="Тарифы" sheetId="2" r:id="rId2"/></sheets></workbook>`,
		"xl/_rels/workbook.xml.rels": `<?xml version="1.0" encoding="UTF-8"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Target="worksheets/sheet1.xml"/><Relationship Id="rId2" Target="worksheets/sheet2.xml"/></Relationships>`,
		"xl/sharedStrings.xml":       `<?xml version="1.0" encoding="UTF-8"?><sst xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><si><t>Код</t></si><si><r><t>По</t></r><r><t>ле</t></r></si><si><t>Описание</t></si></sst>`,
		"xl/worksheets/sheet1.xml":   `<?xml version="1.0" encoding="UTF-8"?><worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData><row r="1"><c r="A1" t="inlineStr"><is><t>A1</t></is></c><c r="C1" t="inlineStr"><is><t>C1_val</t></is></c></row></sheetData></worksheet>`,
		"xl/worksheets/sheet2.xml":   `<?xml version="1.0" encoding="UTF-8"?><worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData>` + rows.String() + `</sheetData></worksheet>`,
	})
}

func buildSyntheticDOCX(t *testing.T) []byte {
	t.Helper()
	return buildZipArchive(t, map[string]string{
		"word/document.xml": `<?xml version="1.0" encoding="UTF-8"?><w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body><w:p><w:pPr><w:pStyle w:val="Heading1"/></w:pPr><w:r><w:t>Контракт интеграции</w:t></w:r></w:p><w:p><w:pPr><w:pStyle w:val="Heading2"/></w:pPr><w:r><w:t>Требования SLA</w:t></w:r></w:p><w:p><w:r><w:t>Время ответа сервиса не превышает 500ms.</w:t></w:r></w:p><w:tbl><w:tr><w:tc><w:p><w:r><w:t>Параметр</w:t></w:r></w:p></w:tc><w:tc><w:p><w:r><w:t>Значение</w:t></w:r></w:p></w:tc></w:tr><w:tr><w:tc><w:p><w:r><w:t>timeout</w:t></w:r></w:p></w:tc><w:tc><w:p><w:r><w:t>15s</w:t></w:r></w:p></w:tc></w:tr></w:tbl></w:body></w:document>`,
	})
}

func TestConfiguredFileLimitAppliesToScanAndExtraction(t *testing.T) {
	root := t.TempDir()
	const limit = 32
	for name, size := range map[string]int{"ready.md": limit, "too-large.md": limit + 1} {
		if err := os.WriteFile(filepath.Join(root, name), bytes.Repeat([]byte("x"), size), 0600); err != nil {
			t.Fatal(err)
		}
	}
	res, err := ScanDir(t.Context(), root, ScanOptions{MaxFileSize: limit})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Files) != 1 || res.Files[0].RelPath != "ready.md" || res.Skipped != 1 || res.SkippedTooLarge != 1 {
		t.Fatalf("expected one eligible file and one size skip, got %+v", res)
	}
	opts := ExtractOptions{MaxFileBytes: limit}
	if _, err := ExtractFile(t.Context(), root, "ready.md", opts); err != nil {
		t.Fatal(err)
	}
	if _, err := ExtractFile(t.Context(), root, "too-large.md", opts); !errors.Is(err, ErrFileTooLarge) {
		t.Fatalf("expected size rejection during extraction, got %v", err)
	}
}
