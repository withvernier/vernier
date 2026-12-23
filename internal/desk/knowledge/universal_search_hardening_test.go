package knowledge

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"pgregory.net/rapid"

	"vernier/internal/desk/dbgen"
	"vernier/internal/rag"
)

func TestSnippetPreservesTailMatchInLongLine(t *testing.T) {
	const query = "Маяк"
	body := strings.Repeat("фон ", 85) + query
	got := buildInformativeChunkSnippet(rag.DocChunk{Body: body, Path: "docs/a.md"}, query)
	if !utf8.ValidString(got) || utf8.RuneCountInString(got) > maxChunkSnippetRunes {
		t.Fatalf("invalid snippet length or UTF-8: runes=%d got=%q", utf8.RuneCountInString(got), got)
	}
	if !strings.Contains(got, query) {
		t.Fatalf("expected long-line tail match %q to remain visible, got %q", query, got)
	}
	if !strings.HasPrefix(got, "…") {
		t.Fatalf("expected leading ellipsis when windowing toward line tail, got %q", got)
	}
}

func TestSnippetPrefersExactMatchOverPrefix(t *testing.T) {
	const query = "catalog"
	body := "catapult: general information about the project\n" +
		strings.Repeat("абзац ", 47) + "\n" + query
	cands := HybridCandidates{
		Lexical: []rag.RankedCandidate{{
			Chunk:       rag.DocChunk{Body: body, Path: "docs/a.md", URI: "vernier://resources/local/docs/a.md"},
			LexicalRank: 1,
		}},
	}
	hits := cands.Hits(query, 1, 1)
	if len(hits) != 1 || !strings.Contains(hits[0].Abstract, query) {
		t.Fatalf("expected exact %q match to outrank prefix match, got %+v", query, hits)
	}
}

func TestSnippetPreservesIssueHashAndStripsATXHeading(t *testing.T) {
	refGot := buildInformativeChunkSnippet(rag.DocChunk{Body: "#123 issue closed"}, "123")
	if !strings.Contains(refGot, "#123") {
		t.Fatalf("expected issue number hash to stay intact, got %q", refGot)
	}
	headGot := buildInformativeChunkSnippet(rag.DocChunk{Body: "# 123 issue closed"}, "123")
	if strings.HasPrefix(headGot, "#") || headGot != "123 issue closed" {
		t.Fatalf("expected ATX heading marker to be stripped, got %q", headGot)
	}
}

func TestSnippetStopsTestContextAtH5HeadingBoundary(t *testing.T) {
	body := "##### Old route\n- **THEN** closed\n##### New route\n- Test: harbor"
	chunks := rag.ChunkMarkdown(body, rag.ChunkOptions{})
	if len(chunks) != 1 {
		t.Fatalf("expected single chunk for H5 sections, got %d", len(chunks))
	}
	cands := HybridCandidates{
		Lexical: []rag.RankedCandidate{{
			Chunk:       rag.DocChunk{Body: chunks[0].Content, Path: "docs/spec.md", URI: "vernier://resources/local/docs/spec.md"},
			LexicalRank: 1,
		}},
	}
	got := cands.Hits("harbor", 1, 1)[0].Abstract
	if strings.Contains(got, "THEN") || strings.Contains(got, "closed") {
		t.Fatalf("test bullet inherited condition across H5 heading: %q", got)
	}
	if !strings.Contains(got, "- Test: harbor") {
		t.Fatalf("expected matching test bullet in snippet, got %q", got)
	}

	withOwn := "##### Old route\n- **THEN** closed\n##### New route\n- **WHEN** ready\n- **THEN** open\n- Test: harbor"
	gotOwn := buildInformativeChunkSnippet(rag.DocChunk{Body: withOwn}, "harbor")
	if strings.Contains(gotOwn, "closed") || !strings.Contains(gotOwn, "open") || !strings.Contains(gotOwn, "ready") {
		t.Fatalf("expected only current H5 section context, got %q", gotOwn)
	}
}

func TestADRFrontmatterParsesQuotedStatusKey(t *testing.T) {
	const adrPath = "docs/adr/ADR-0001-lake.md"
	const scope = "vernier://resources/local/"
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)

	for _, key := range []string{"'status'", `"status"`, "status", "'Status'"} {
		body := "---\n" + key + ": deprecated # replaced\naffects_c4: [lake]\ncapabilities: [lake]\n---\n# ADR-0001: Lake"
		search := NewOperatorSearch("Lake")
		search.AddDocuments(map[string]string{adrPath: body}, scope, nil, false)
		hits, _ := search.Hits(t.Context(), 10, now)
		if len(hits) != 1 || hits[0].Status != "deprecated" || !hits[0].Stale {
			t.Fatalf("key %s: expected deprecated stale ADR, got %+v", key, hits)
		}
	}
}

func TestRAGFragmentDoesNotPromoteADRStatus(t *testing.T) {
	const adrPath = "docs/adr/ADR-0001-lake.md"
	const scope = "vernier://resources/local/"
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	body := "---\nstatus: proposed\naffects_c4: [lake]\ncapabilities: [lake]\n---\n# ADR-0001: Lake\n\n## Channel\nharbor"
	chunks := rag.ChunkMarkdown(body, rag.ChunkOptions{})
	fragment := chunks[len(chunks)-1].Content

	for _, lexScore := range []float64{0.1, 5.0} {
		search := NewOperatorSearch("harbor")
		search.AddDocuments(map[string]string{adrPath: body}, scope, nil, false)
		search.AddRAG([]dbgen.RagSearchLexicalRow{{
			SourceKey: "demo",
			Uri:       "rag://demo/" + adrPath,
			Content:   fragment,
			LexScore:  lexScore,
		}})
		hits, total := search.Hits(t.Context(), 10, now)
		if total != 1 || len(hits) != 1 {
			t.Fatalf("lexScore=%.1f: expected single merged ADR hit, got %+v", lexScore, hits)
		}
		if hits[0].Status != "proposed" || hits[0].Stale {
			t.Fatalf("lexScore=%.1f: fragment altered ADR status: %+v", lexScore, hits[0])
		}
		if hits[0].Title != "ADR-0001: Lake" {
			t.Fatalf("lexScore=%.1f: fragment overwrote ADR title: %+v", lexScore, hits[0])
		}
	}
}

func TestRAGDocumentsFromDistinctSourcesStayIsolated(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	east := dbgen.RagSearchLexicalRow{SourceKey: "east", Uri: "rag://east/README.md", Content: "# East\nharbor A", LexScore: 0.1}
	west := dbgen.RagSearchLexicalRow{SourceKey: "west", Uri: "rag://west/README.md", Content: "# West\nharbor B", LexScore: 0.1}

	for _, rows := range [][]dbgen.RagSearchLexicalRow{{east, west}, {west, east}} {
		search := NewOperatorSearch("harbor")
		search.AddRAG(rows)
		hits, total := search.Hits(t.Context(), 10, now)
		if total != 2 || len(hits) != 2 {
			t.Fatalf("expected 2 isolated hits from distinct RAG sources, got total=%d hits=%+v", total, hits)
		}
		if hits[0].ID == hits[1].ID || hits[0].TargetID == hits[1].TargetID {
			t.Fatalf("distinct RAG sources collided on ID/TargetID: %+v", hits)
		}
		titles := []string{hits[0].Title, hits[1].Title}
		slices.Sort(titles)
		if !slices.Equal(titles, []string{"East", "West"}) {
			t.Fatalf("unexpected titles after permutation: %v", titles)
		}
	}
}

func TestRAGTextGuideClassifiesAsDocumentNotCode(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		rel      string
		wantKind string
	}{
		{"docs/guide.txt", "doc"},
		{"docs/guide.md", "doc"},
		{"docs/guide.sql", "code"},
	} {
		search := NewOperatorSearch("harbor")
		search.AddRAG([]dbgen.RagSearchLexicalRow{{
			SourceKey: "demo",
			Uri:       "rag://demo/" + tc.rel,
			Title:     "Guide",
			Content:   "# Guide\nharbor",
			LexScore:  0.1,
		}})
		hits, _ := search.Hits(t.Context(), 10, now)
		if len(hits) != 1 || hits[0].Kind != tc.wantKind || hits[0].TargetKind != tc.wantKind {
			t.Fatalf("%s: expected kind/target_kind=%q, got %+v", tc.rel, tc.wantKind, hits)
		}
	}
}

func TestSwiftTestPenaltyUsesWordBoundaries(t *testing.T) {
	for _, nonTest := range []string{"Sources/Contest.swift", "Sources/Latest.swift", "Sources/Contests.swift", "Sources/ContestView.swift", "Sources/CONTEST.swift"} {
		if isUniversalTestPath(nonTest) {
			t.Errorf("ordinary Swift file %q must not be classified as test", nonTest)
		}
	}
	for _, testFile := range []string{
		"Tests/ContestTests.swift", "Tests/ContestTest.swift", "Tests/HTTPTests.swift",
		"Tests/contest_test.swift", "Tests/contest.tests.swift", "Tests/contest-test.swift",
		"Tests/Tests.swift", "Tests/test.swift",
	} {
		if !isUniversalTestPath(testFile) {
			t.Errorf("Swift test file %q must be classified as test", testFile)
		}
	}

	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	search := NewOperatorSearch("harbor")
	search.addGitGrepOutput("s", strings.Join([]string{
		"s:Sources/Contest.swift:7:harbor",
		"s:Sources/ContestView.swift:7:harbor",
		"s:Sources/ContestTests.swift:7:harbor",
	}, "\n")+"\n")
	hits, _ := search.Hits(t.Context(), 10, now)
	scores := map[string]float64{}
	for _, h := range hits {
		scores[h.Path] = h.Score
	}
	if scores["Sources/Contest.swift"] != scores["Sources/ContestView.swift"] {
		t.Fatalf("Contest.swift should score identically to ContestView.swift: %v", scores)
	}
	if !(scores["Sources/Contest.swift"] > scores["Sources/ContestTests.swift"]) {
		t.Fatalf("Contest.swift must outscore ContestTests.swift: %v", scores)
	}
}

func TestCodeFileListPreservesLeadingSpacePaths(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	files := parseUniversalCodeFiles(" agent.go\x00agent.go\x00")
	if len(files) != 2 || files[0].rel != " agent.go" || files[1].rel != "agent.go" {
		t.Fatalf("leading space stripped from file list: %+v", files)
	}
	search := NewOperatorSearch("agent.go")
	search.AddCodeFiles(files)
	hits, total := search.Hits(t.Context(), 10, now)
	if total != 2 || len(hits) != 2 {
		t.Fatalf("expected 2 distinct hits, got total=%d hits=%+v", total, hits)
	}
	if hits[0].ID == hits[1].ID || hits[0].TargetID == hits[1].TargetID {
		t.Fatalf("leading-space path merged with plain path: %+v", hits)
	}
}

func TestGitGrepAtFileCapKeepsCompleteLastFile(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	var raw strings.Builder
	for i := 1; i <= 119; i++ {
		fmt.Fprintf(&raw, "s:f%03d.go:1:alpha\n", i)
	}
	raw.WriteString("s:last.go:1:alpha\ns:last.go:2:beta\ns:overflow.go:1:alpha\n")

	search := NewOperatorSearch("alpha beta")
	search.addGitGrepOutput("s", raw.String())
	hits, total := search.Hits(t.Context(), 130, now)
	if total != maxGitGrepFiles {
		t.Fatalf("expected %d capped files, got %d", maxGitGrepFiles, total)
	}
	if len(hits) == 0 || hits[0].Path != "last.go" {
		t.Fatalf("expected complete 120th file last.go to rank #1, got first=%+v", hits[0])
	}
}

func TestGitGrepSeparateLinesDoNotGetPhraseBonus(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	separate := NewOperatorSearch("alpha beta")
	separate.addGitGrepOutput("s", "s:worker.sh:1:echo alpha\ns:worker.sh:50:beta run\n")
	sepHits, _ := separate.Hits(t.Context(), 5, now)

	adjacent := NewOperatorSearch("alpha beta")
	adjacent.addGitGrepOutput("s", "s:worker.sh:1:echo alpha beta run\n")
	adjHits, _ := adjacent.Hits(t.Context(), 5, now)

	if len(sepHits) != 1 || len(adjHits) != 1 {
		t.Fatalf("unexpected hit counts: sep=%+v adj=%+v", sepHits, adjHits)
	}
	if !(adjHits[0].Score > sepHits[0].Score) {
		t.Fatalf("adjacent phrase (%.3f) must outscore separate lines (%.3f)", adjHits[0].Score, sepHits[0].Score)
	}
}

func TestGitGrepFindsCyrillicFilename(t *testing.T) {
	dir := t.TempDir()
	runGit := func(args ...string) string {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "LC_ALL=C", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1"}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	runGit("init", "-q", "--template=")
	if err := os.WriteFile(filepath.Join(dir, "я.go"), []byte("package demo\n// harbor\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGit("add", "--all", "--", ".")
	tree := runGit("write-tree")

	search := NewOperatorSearch("harbor")
	search.AddGitCode(t.Context(), dir, tree, func(ctx context.Context, d string, args ...string) (string, error) {
		cmd := exec.CommandContext(ctx, "git", append([]string{"-C", d}, args...)...)
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "LC_ALL=C", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1"}
		out, err := cmd.Output()
		return string(out), err
	})
	hits, _ := search.Hits(t.Context(), 10, time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC))
	if len(hits) != 1 || hits[0].Path != "я.go" || hits[0].Line != 2 {
		t.Fatalf("expected Cyrillic file match on line 2, got %+v", hits)
	}

	// Parser also handles Git octal-quoted colon lines directly.
	for _, quoted := range []string{`"s:\321\217.go":7:harbor`, `s:"\321\217.go":7:harbor`} {
		u := NewOperatorSearch("harbor")
		u.addGitGrepOutput("s", quoted+"\n")
		qh, _ := u.Hits(t.Context(), 5, time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC))
		if len(qh) != 1 || qh[0].Path != "я.go" || qh[0].Line != 7 {
			t.Fatalf("quoted line %s failed to parse: %+v", quoted, qh)
		}
	}
}

func TestTitleMatchIsMonotonicWithStrongBody(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	search := NewOperatorSearch("alpha beta gamma")
	search.AddState([]byte(`{"sources":[
		{"id":1,"title":"overview","body":"alpha beta gamma"},
		{"id":2,"title":"alpha overview","body":"alpha beta gamma"}
	]}`))
	hits, _ := search.Hits(t.Context(), 10, now)
	if len(hits) != 2 {
		t.Fatalf("expected 2 hits, got %+v", hits)
	}
	if hits[0].Title != "alpha overview" || !(hits[0].Score > hits[1].Score) {
		t.Fatalf("adding query word to title must strictly increase score: %+v", hits)
	}
}

func TestMergeKeepsLineNumberAlignedWithSnippet(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	for _, lexScore := range []float64{0.1, 4.0} {
		search := NewOperatorSearch("harbor")
		search.AddRAG([]dbgen.RagSearchLexicalRow{{
			SourceKey: "demo",
			Uri:       "rag://demo/src/worker.sql",
			Title:     "Worker",
			Content:   "SELECT 'harbor second';",
			LexScore:  lexScore,
		}})
		search.addGitGrepOutput("s", "s:src/worker.sql:1:SELECT 'harbor first';\ns:src/worker.sql:80:SELECT 'harbor second';\n")
		hits, _ := search.Hits(t.Context(), 10, now)
		if len(hits) != 1 {
			t.Fatalf("lexScore=%.1f: expected 1 merged hit, got %+v", lexScore, hits)
		}
		h := hits[0]
		if h.Line == 1 && !strings.Contains(h.Snippet, "harbor first") {
			t.Fatalf("lexScore=%.1f: line 1 paired with wrong snippet: %+v", lexScore, h)
		}
		if h.Line == 80 && !strings.Contains(h.Snippet, "harbor second") {
			t.Fatalf("lexScore=%.1f: line 80 paired with wrong snippet: %+v", lexScore, h)
		}
	}
}

func FuzzUniversalSnippetAndFrontmatter(f *testing.F) {
	f.Add("---\n'status': deprecated\n---\n# ADR-0001: Lake\n"+strings.Repeat("фон ", 90)+"Маяк", "Маяк")
	f.Add("##### Old\n- **THEN** closed\n##### New\n- Test: harbor", "harbor")
	f.Add("#123 issue closed\n# 123 heading", "123")
	f.Add("---\n\"status\": \"proposed\"\n---\nbody", "body")
	f.Add("---\nstatus: [not, scalar]\n---\ntext", "text")
	f.Add("catapult overview\ncatalog", "catalog")

	validStatuses := map[string]bool{
		"": true, "accepted": true, "proposed": true,
		"deprecated": true, "rejected": true, "superseded": true,
	}
	f.Fuzz(func(t *testing.T, body, query string) {
		if !utf8.ValidString(body) || !utf8.ValidString(query) {
			return
		}
		snip := buildInformativeChunkSnippet(rag.DocChunk{Body: body, Heading: "Section > Sub"}, query)
		if !utf8.ValidString(snip) {
			t.Fatalf("snippet is invalid UTF-8: %q", snip)
		}
		if utf8.RuneCountInString(snip) > maxChunkSnippetRunes {
			t.Fatalf("snippet exceeded %d runes: %d", maxChunkSnippetRunes, utf8.RuneCountInString(snip))
		}
		status, _, _ := parseADRFrontmatterStatus(body)
		if !validStatuses[status] {
			t.Fatalf("unexpected parsed ADR status %q", status)
		}
		extStatus, _ := extractADRFrontmatterStatus(body)
		if !validStatuses[extStatus] || extStatus == "" {
			t.Fatalf("unexpected extracted ADR status %q", extStatus)
		}
	})
}

func TestPropertyQuotedDeprecatedADRNeverAccepted(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		keyStyle := rapid.SampledFrom([]string{"status", "'status'", `"status"`, "Status", "'Status'", `"STATUS"`}).Draw(rt, "keyStyle")
		valWord := rapid.SampledFrom([]string{"deprecated", "superseded", "rejected", "устаревший", "отклонен", "deprecated by ADR-0099"}).Draw(rt, "valWord")
		valStyle := rapid.SampledFrom([]string{valWord, "'" + valWord + "'", `"` + valWord + `"`}).Draw(rt, "valStyle")
		comment := rapid.SampledFrom([]string{"", " # legacy", " # replaced"}).Draw(rt, "comment")
		eol := rapid.SampledFrom([]string{"\n", "\r\n"}).Draw(rt, "eol")

		body := strings.Join([]string{
			"---",
			keyStyle + ": " + valStyle + comment,
			"affects_c4: [lake]",
			"capabilities: [lake]",
			"---",
			"# ADR-0001: Lake",
			"harbor details",
		}, eol)

		status, stale := extractADRFrontmatterStatus(body)
		if status == "accepted" || !stale {
			rt.Fatalf("stale ADR %q parsed as status=%q stale=%v", body, status, stale)
		}
		search := NewOperatorSearch("Lake")
		search.AddDocuments(map[string]string{"docs/adr/ADR-0001-lake.md": body}, "vernier://resources/local/", nil, false)
		hits, _ := search.Hits(context.Background(), 10, time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC))
		if len(hits) != 1 || hits[0].Status == "accepted" || !hits[0].Stale {
			rt.Fatalf("search promoted stale ADR: %+v", hits)
		}
	})
}

func TestPropertyGitGrepCapStabilityWithIrrelevantFile(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		nBefore := rapid.IntRange(115, maxGitGrepFiles-2).Draw(rt, "nBefore")
		extraAfter := rapid.IntRange(0, 5).Draw(rt, "extraAfter")
		extraFile := rapid.SampledFrom([]string{"s:irrelevant.txt:1:unrelated\n", "s:b_filler.go:1:alpha\n"}).Draw(rt, "extraFile")
		now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)

		buildGrep := func(prefixCount int, extra string) string {
			var b strings.Builder
			for i := 0; i < prefixCount; i++ {
				fmt.Fprintf(&b, "s:a%03d.go:1:alpha\n", i)
			}
			b.WriteString(extra)
			b.WriteString("s:z_best.go:1:alpha\ns:z_best.go:2:beta\n")
			for i := 0; i < extraAfter; i++ {
				fmt.Fprintf(&b, "s:z_tail_%02d.go:1:alpha\n", i)
			}
			return b.String()
		}

		baseSearch := NewOperatorSearch("alpha beta")
		baseSearch.addGitGrepOutput("s", buildGrep(nBefore, ""))
		baseHits, _ := baseSearch.Hits(context.Background(), maxGitGrepFiles+10, now)

		withExtra := NewOperatorSearch("alpha beta")
		withExtra.addGitGrepOutput("s", buildGrep(nBefore, extraFile))
		extraHits, _ := withExtra.Hits(context.Background(), maxGitGrepFiles+10, now)

		if len(baseHits) == 0 || baseHits[0].Path != "z_best.go" {
			rt.Fatalf("base search lost best file at nBefore=%d: first=%+v", nBefore, baseHits)
		}
		if len(extraHits) == 0 || extraHits[0].Path != "z_best.go" {
			rt.Fatalf("adding extra file degraded best file at nBefore=%d: first=%+v", nBefore, extraHits)
		}
		if extraHits[0].Score < baseHits[0].Score {
			rt.Fatalf("best score dropped from %.3f to %.3f", baseHits[0].Score, extraHits[0].Score)
		}
	})
}

func TestPropertyMergedHitLineMatchesShownSnippet(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		grepLine := rapid.IntRange(1, 50).Draw(rt, "grepLine")
		ragLine := rapid.IntRange(51, 100).Draw(rt, "ragLine")
		lexScore := rapid.Float64Range(0.05, 5.0).Draw(rt, "lexScore")
		ragFirst := rapid.Bool().Draw(rt, "ragFirst")
		sameText := rapid.Bool().Draw(rt, "sameText")
		now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)

		grepText := fmt.Sprintf("SELECT 'harbor line %d';", grepLine)
		ragText := fmt.Sprintf("SELECT 'harbor line %d';", ragLine)
		if sameText {
			ragText = grepText
		}
		lines := map[int]string{grepLine: grepText, ragLine: ragText}

		addRAG := func(u *OperatorSearch) {
			u.AddRAG([]dbgen.RagSearchLexicalRow{{
				SourceKey: "demo",
				Uri:       "rag://demo/src/worker.sql",
				Title:     "Worker",
				Content:   ragText,
				LexScore:  lexScore,
			}})
		}
		addGrep := func(u *OperatorSearch) {
			u.addGitGrepOutput("s", fmt.Sprintf("s:src/worker.sql:%d:%s\ns:src/worker.sql:%d:%s\n", grepLine, grepText, ragLine, ragText))
		}

		search := NewOperatorSearch("harbor")
		if ragFirst {
			addRAG(search)
			addGrep(search)
		} else {
			addGrep(search)
			addRAG(search)
		}
		hits, _ := search.Hits(context.Background(), 10, now)
		if len(hits) != 1 {
			rt.Fatalf("expected 1 merged hit, got %+v", hits)
		}
		h := hits[0]
		if h.Line > 0 {
			wantLineText, ok := lines[h.Line]
			if !ok || h.Snippet != wantLineText {
				rt.Fatalf("line %d points to %q, but hit shows %q", h.Line, wantLineText, h.Snippet)
			}
		}
	})
}
