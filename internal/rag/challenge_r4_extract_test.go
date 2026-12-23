package rag

import (
	"strings"
	"testing"
)

func extractDocForR4(t *testing.T, relPath, body string) *ExtractedDoc {
	t.Helper()
	doc, err := Extract(t.Context(), relPath, []byte(body), ExtractOptions{})
	if err != nil {
		t.Fatalf("Extract(%s): %v", relPath, err)
	}
	return doc
}

func tocHeadingsPath(doc *ExtractedDoc) string {
	parts := make([]string, 0, len(doc.TOC))
	for _, entry := range doc.TOC {
		parts = append(parts, entry.Heading)
	}
	return strings.Join(parts, "/")
}

func TestChallengeR4PDFPageNumberingA11(t *testing.T) {
	t.Parallel()

	extractPDF := func(raw string) *ExtractedDoc {
		doc, err := Extract(t.Context(), "guide.pdf", []byte("%PDF-1.4"), ExtractOptions{
			PDFConverter: stubPDFConverter{text: raw},
		})
		if err != nil {
			t.Fatalf("Extract pdf: %v", err)
		}
		return doc
	}

	blankMid := extractPDF("start\f\fend")
	fullDoc := extractPDF("start\fmiddle\fend")

	if got := tocHeadingsPath(blankMid); got != "guide/Page 1/Page 3" {
		t.Fatalf("A11 blank middle page TOC: got %q, want %q", got, "guide/Page 1/Page 3")
	}
	if got := tocHeadingsPath(fullDoc); got != "guide/Page 1/Page 2/Page 3" {
		t.Fatalf("A11 control TOC: got %q, want %q", got, "guide/Page 1/Page 2/Page 3")
	}

	sec, entry, ok := ReadSection(blankMid.Markdown, "Page 3", 0)
	if !ok || entry == nil || entry.Heading != "Page 3" || !strings.Contains(sec, "end") {
		t.Fatalf("A11 ReadSection(Page 3) failed: ok=%v entry=%+v sec=%q", ok, entry, sec)
	}

	wsBlank := extractPDF("first\f   \n\t \fthird\f")
	if got := tocHeadingsPath(wsBlank); got != "guide/Page 1/Page 3" {
		t.Fatalf("A11 whitespace blank & trailing formfeed TOC: got %q, want %q", got, "guide/Page 1/Page 3")
	}

	leadingBlank := extractPDF("\fsecond")
	if got := tocHeadingsPath(leadingBlank); got != "guide/Page 2" {
		t.Fatalf("A11 leading blank page TOC: got %q, want %q", got, "guide/Page 2")
	}
}

func TestChallengeR4HTMLHeadingsAndEntitiesA8A10A27A35(t *testing.T) {
	t.Parallel()

	// A8: escaped HTML entities in heading must not be re-stripped or double-unescaped.
	a8 := extractDocForR4(t, "guide.html", "<h1>Use &lt;code&gt; here</h1>")
	if a8.Title != "Use <code> here" || tocHeadingsPath(a8) != "Use <code> here" {
		t.Fatalf("A8 heading mismatch: title=%q toc=%q md=%q", a8.Title, tocHeadingsPath(a8), a8.Markdown)
	}
	a8Ctrl := extractDocForR4(t, "guide.html", "<p>Use &lt;code&gt; here</p>")
	if a8Ctrl.Markdown != "# guide\n\nUse <code> here" {
		t.Fatalf("A8 control mismatch: got %q", a8Ctrl.Markdown)
	}
	a8Double := extractDocForR4(t, "guide.html", "<h1>Use &amp;lt;code&amp;gt; here</h1>")
	if a8Double.Title != "Use &lt;code&gt; here" {
		t.Fatalf("A8 double-escaped entity mismatch: got %q", a8Double.Title)
	}

	// A10: '>' inside quoted attribute values must not close the tag early.
	for _, input := range []string{
		`<h1 data-limit="a > b">Title</h1>`,
		`<h1 data-limit='a > b'>Title</h1>`,
		`<h1 title="it's > ok">Title</h1>`,
		`<h1 data-limit="a">Title</h1>`,
	} {
		doc := extractDocForR4(t, "guide.html", input)
		if doc.Title != "Title" || tocHeadingsPath(doc) != "Title" {
			t.Fatalf("A10 (%s): title=%q toc=%q", input, doc.Title, tocHeadingsPath(doc))
		}
	}

	// A27: <br> inside heading separates words instead of gluing them.
	for _, input := range []string{
		"<h1>Red<br>Green</h1>",
		"<h1>Red<br/>Green</h1>",
		"<h1>Red<BR />Green</h1>",
		"<h1>Red Green</h1>",
	} {
		doc := extractDocForR4(t, "guide.html", input)
		if doc.Title != "Red Green" || tocHeadingsPath(doc) != "Red Green" {
			t.Fatalf("A27 (%s): title=%q toc=%q", input, doc.Title, tocHeadingsPath(doc))
		}
	}

	// A35: literal newline inside heading collapses to space without truncating title/TOC.
	for _, input := range []string{
		"<h1>Red\nGreen</h1>",
		"<h1>Red\r\n  Green</h1>",
		"<h1>Red\t\nGreen</h1>",
	} {
		doc := extractDocForR4(t, "guide.html", input)
		if doc.Title != "Red Green" || tocHeadingsPath(doc) != "Red Green" {
			t.Fatalf("A35 (%s): title=%q toc=%q", input, doc.Title, tocHeadingsPath(doc))
		}
	}
}

func TestChallengeR4HTMLBodyAndRawTextA9A28A29(t *testing.T) {
	t.Parallel()

	// A9: mathematical comparisons in text must not be eaten as HTML tags.
	a9Raw := extractDocForR4(t, "guide.html", "<p>2 < 3 and 5 > 4</p>")
	a9Esc := extractDocForR4(t, "guide.html", "<p>2 &lt; 3 and 5 &gt; 4</p>")
	wantA9 := "# guide\n\n2 < 3 and 5 > 4"
	if a9Raw.Markdown != wantA9 || a9Esc.Markdown != wantA9 {
		t.Fatalf("A9 mismatch: raw=%q esc=%q want=%q", a9Raw.Markdown, a9Esc.Markdown, wantA9)
	}
	a9NoSpace := extractDocForR4(t, "guide.html", "<p>x<5 and y>2</p>")
	if a9NoSpace.Markdown != "# guide\n\nx<5 and y>2" {
		t.Fatalf("A9 tight comparison mismatch: got %q", a9NoSpace.Markdown)
	}

	// A28: inline formatting inside words must not insert spaces while keeping real spaces.
	a28Bold := extractDocForR4(t, "guide.html", "<p>auto<b>mobile</b></p>")
	a28Plain := extractDocForR4(t, "guide.html", "<p>automobile</p>")
	if a28Bold.Markdown != "# guide\n\nautomobile" || a28Plain.Markdown != "# guide\n\nautomobile" {
		t.Fatalf("A28 word mismatch: bold=%q plain=%q", a28Bold.Markdown, a28Plain.Markdown)
	}
	a28Spaced := extractDocForR4(t, "guide.html", "<p>foo<b>bar</b> <span>baz</span></p>")
	if a28Spaced.Markdown != "# guide\n\nfoobar baz" {
		t.Fatalf("A28 spacing mismatch: got %q", a28Spaced.Markdown)
	}

	// A29: rawtext blocks close only on their own matching end tag.
	a29Script := extractDocForR4(t, "guide.html", "<script>let closing='</style>'; let count=3;</script><h1>Good</h1>")
	a29Ctrl := extractDocForR4(t, "guide.html", "<script>let closing='style'; let count=3;</script><h1>Good</h1>")
	if tocHeadingsPath(a29Script) != "Good" || tocHeadingsPath(a29Ctrl) != "Good" {
		t.Fatalf("A29 script TOC mismatch: script=%q ctrl=%q", tocHeadingsPath(a29Script), tocHeadingsPath(a29Ctrl))
	}
	if strings.Contains(a29Script.Markdown, "let count") {
		t.Fatalf("A29 script body leaked into markdown: %q", a29Script.Markdown)
	}

	a29Style := extractDocForR4(t, "guide.html", "<style>/* </script> */ body { color: red; }</style><h1>Good</h1>")
	if tocHeadingsPath(a29Style) != "Good" || strings.Contains(a29Style.Markdown, "color: red") {
		t.Fatalf("A29 style mismatch: toc=%q md=%q", tocHeadingsPath(a29Style), a29Style.Markdown)
	}

	a29NoScript := extractDocForR4(t, "guide.html", "<noscript>fallback </script> text</noscript><h1>Good</h1>")
	if tocHeadingsPath(a29NoScript) != "Good" || strings.Contains(a29NoScript.Markdown, "fallback") {
		t.Fatalf("A29 noscript mismatch: toc=%q md=%q", tocHeadingsPath(a29NoScript), a29NoScript.Markdown)
	}
}

func TestChallengeR4YAMLOutlineAndUnicodeA19A20(t *testing.T) {
	t.Parallel()

	// A19: comments inside YAML must not become Markdown headings while text is preserved.
	a19 := extractDocForR4(t, "guide.yaml", "server:\n  # description\n  port: 80\n")
	a19Ctrl := extractDocForR4(t, "guide.yaml", "server:\n  port: 80 # description\n")
	if tocHeadingsPath(a19) != "guide/server" || tocHeadingsPath(a19Ctrl) != "guide/server" {
		t.Fatalf("A19 comment TOC mismatch: got=%q ctrl=%q", tocHeadingsPath(a19), tocHeadingsPath(a19Ctrl))
	}
	if !strings.Contains(a19.Markdown, "# description") || !strings.Contains(a19.Markdown, "port: 80") {
		t.Fatalf("A19 content lost: %q", a19.Markdown)
	}

	// A19/A38: fence-like strings (tildes, backticks, or both) inside YAML values must not hide subsequent keys.
	a38 := extractDocForR4(t, "guide.yaml", "server:\n  note: |\n    ~~~\nother: 3\n")
	if tocHeadingsPath(a38) != "guide/server/other" || !strings.Contains(a38.Markdown, "~~~") {
		t.Fatalf("A38 tilde TOC/content mismatch: toc=%q md=%q", tocHeadingsPath(a38), a38.Markdown)
	}
	bothFences := extractDocForR4(t, "guide.yaml", "server:\n  a: |\n    ```\n    # fake1\n  b: |\n    ~~~\n    # fake2\nother: 3\n")
	if tocHeadingsPath(bothFences) != "guide/server/other" {
		t.Fatalf("A19 both fences TOC mismatch: got=%q md=%q", tocHeadingsPath(bothFences), bothFences.Markdown)
	}
	leadingComment := extractDocForR4(t, "guide.yaml", "# file header comment\nserver:\n  port: 80\n")
	if tocHeadingsPath(leadingComment) != "guide/server" {
		t.Fatalf("A19 leading comment TOC mismatch: got=%q", tocHeadingsPath(leadingComment))
	}

	// A20: Cyrillic / Unicode top-level YAML keys appear in TOC and keep nested keys inside section.
	a20 := extractDocForR4(t, "guide.yaml", "отдел:\n  порт: 80\n")
	a20Ctrl := extractDocForR4(t, "guide.yaml", "server:\n  порт: 80\n")
	if tocHeadingsPath(a20) != "guide/отдел" || tocHeadingsPath(a20Ctrl) != "guide/server" {
		t.Fatalf("A20 TOC mismatch: cyr=%q ctrl=%q", tocHeadingsPath(a20), tocHeadingsPath(a20Ctrl))
	}
	sec, _, ok := ReadSection(a20.Markdown, "отдел", 0)
	if !ok || !strings.Contains(sec, "порт: 80") {
		t.Fatalf("A20 ReadSection(отдел) failed: ok=%v sec=%q", ok, sec)
	}

	// Fallback path (tab-indented invalid YAML) must also support Cyrillic top-level keys safely.
	a20Fallback := extractDocForR4(t, "guide.yaml", "отдел:\n\t# comment\n\tпорт: 80\nкафка:\n\tтопик: события\n")
	if tocHeadingsPath(a20Fallback) != "guide/отдел/кафка" {
		t.Fatalf("A20 fallback TOC mismatch: got=%q", tocHeadingsPath(a20Fallback))
	}
}

func TestChallengeR4SQLHeadingsAndCommentsA21A22A23(t *testing.T) {
	t.Parallel()

	// A21: double-quoted table names with spaces stay intact and consistent with unspaced quoted names.
	a21Space := extractDocForR4(t, "guide.sql", `CREATE TABLE "order items" (id int);`)
	a21Ctrl := extractDocForR4(t, "guide.sql", `CREATE TABLE "orders" (id int);`)
	if tocHeadingsPath(a21Space) != `guide/"order items"` || tocHeadingsPath(a21Ctrl) != `guide/"orders"` {
		t.Fatalf("A21 mismatch: space=%q ctrl=%q", tocHeadingsPath(a21Space), tocHeadingsPath(a21Ctrl))
	}
	a21Schema := extractDocForR4(t, "guide.sql", `CREATE TABLE public."order items"(id int);`)
	if tocHeadingsPath(a21Schema) != `guide/public."order items"` {
		t.Fatalf("A21 schema-qualified mismatch: got=%q", tocHeadingsPath(a21Schema))
	}

	// A22: CREATE [UNIQUE] INDEX [CONCURRENTLY] [IF NOT EXISTS] extracts index name, not modifier.
	for _, sqlStmt := range []string{
		"CREATE INDEX CONCURRENTLY idx_rates ON rates(id);",
		"CREATE INDEX idx_rates ON rates(id);",
		"CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS idx_rates ON rates(id);",
		"CREATE UNIQUE INDEX idx_rates ON rates(id);",
	} {
		doc := extractDocForR4(t, "guide.sql", sqlStmt)
		if tocHeadingsPath(doc) != "guide/idx_rates" {
			t.Fatalf("A22 (%s): got=%q, want=%q", sqlStmt, tocHeadingsPath(doc), "guide/idx_rates")
		}
	}
	a22Anon := extractDocForR4(t, "guide.sql", "CREATE INDEX ON rates(id);")
	if tocHeadingsPath(a22Anon) != "guide" {
		t.Fatalf("A22 anonymous index should not create ON heading: got=%q", tocHeadingsPath(a22Anon))
	}

	// A23: CREATE TABLE and annotations inside /* ... */ and -- ... comments are ignored.
	a23Block := extractDocForR4(t, "guide.sql", "/*\nCREATE TABLE draft (id int);\n*/\nCREATE TABLE real (id int);")
	a23Line := extractDocForR4(t, "guide.sql", "-- CREATE TABLE draft (id int);\nCREATE TABLE real (id int);")
	if tocHeadingsPath(a23Block) != "guide/real" || tocHeadingsPath(a23Line) != "guide/real" {
		t.Fatalf("A23 mismatch: block=%q line=%q", tocHeadingsPath(a23Block), tocHeadingsPath(a23Line))
	}
	a23Nested := extractDocForR4(t, "guide.sql", "/* outer /* inner */ CREATE TABLE draft (id int); */\nCREATE TABLE real (id int);")
	if tocHeadingsPath(a23Nested) != "guide/real" {
		t.Fatalf("A23 nested block comment mismatch: got=%q", tocHeadingsPath(a23Nested))
	}
	a23AfterInline := extractDocForR4(t, "guide.sql", "/* note */ CREATE TABLE real (id int);")
	if tocHeadingsPath(a23AfterInline) != "guide/real" {
		t.Fatalf("A23 code after inline block comment mismatch: got=%q", tocHeadingsPath(a23AfterInline))
	}
	a23StringLiteral := extractDocForR4(t, "guide.sql", "INSERT INTO logs VALUES ('/* not a comment');\nCREATE TABLE real (id int);")
	if tocHeadingsPath(a23StringLiteral) != "guide/real" {
		t.Fatalf("A23 string literal with /* mismatch: got=%q", tocHeadingsPath(a23StringLiteral))
	}
}

func TestChallengeR4JSONDuplicateTopKeysA25(t *testing.T) {
	t.Parallel()

	dup := extractDocForR4(t, "guide.json", `{"value":1,"value":2}`)
	wantDup := "# guide\n\n## value\n\n```json\n2\n```\n"
	if dup.Markdown != wantDup {
		t.Fatalf("A25 duplicate key markdown mismatch:\ngot:\n%q\nwant:\n%q", dup.Markdown, wantDup)
	}
	if tocHeadingsPath(dup) != "guide/value" {
		t.Fatalf("A25 duplicate key TOC mismatch: got=%q", tocHeadingsPath(dup))
	}

	multiDup := extractDocForR4(t, "guide.json", `{"a":1,"b":2,"a":3,"b":4}`)
	if tocHeadingsPath(multiDup) != "guide/a/b" {
		t.Fatalf("A25 multi duplicate TOC mismatch: got=%q", tocHeadingsPath(multiDup))
	}
	if strings.Count(multiDup.Markdown, "## a") != 1 || strings.Count(multiDup.Markdown, "## b") != 1 {
		t.Fatalf("A25 multi duplicate headings repeated:\n%s", multiDup.Markdown)
	}

	ctrl := extractDocForR4(t, "guide.json", `{"other":1,"value":2}`)
	wantCtrl := "# guide\n\n## other\n\n```json\n1\n```\n\n## value\n\n```json\n2\n```\n"
	if ctrl.Markdown != wantCtrl {
		t.Fatalf("A25 control mismatch:\ngot:\n%q\nwant:\n%q", ctrl.Markdown, wantCtrl)
	}
}
