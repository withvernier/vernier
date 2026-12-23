package research

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"pgregory.net/rapid"
)

func FuzzExtractCitations(f *testing.F) {
	seeds := []string{
		"",
		"   \t\r\n",
		"Our paper: A new study.",
		"See doi:10.1234/abc\r\nand arXiv:2401.12345v1.\r\n",
		"paper:\r\n2401.12345",
		"См. «doi:10.1234/abc» и arXiv:2401.12345.",
		"doi:10.1234/abc\u00a0(2020) \u200b arxiv:2401.12345",
		"引用：doi:10.1234/test、arxiv:2401.12345。",
		`\cite{arxiv:2401.12345} \href{https://doi.org/10.1234/a(b)c}{paper}`,
		`\texttt{arXiv:math.AG/0301234} paper:doi:10.1000/foo(bar)baz\\%`,
		"$p<0.05$ doi:10.1234/vol:2a",
		"**doi:10.1234/abc** and _doi:10.1234/foo_bar_",
		"[ref](https://arxiv.org/abs/2401.12345) and `openalex:W2741809807`",
		"> paper_id = doi: 10.1234/vol:2a",
		"(((doi:10.1234/a(b(c))))",
		"doi:10.1234/a(((b",
		"doi:10.1234/a)))",
		"(see doi:10.1234/part(2)).",
		"[[[arxiv:2401.12345]]]",
		"paper:arxiv: 2401.12345",
		"paper:https://doi.org/10.1234/part%282%29?ref=1#frag",
		"arXiv:2401.123456 vs arXiv:2401.12345",
		"arXiv:math.ag/0301234 arXiv:math.AG/0301234",
		strings.Repeat("doi:", 32),
		strings.Repeat("(", 64) + "doi:10.1234/nested(1)" + strings.Repeat(")", 64),
	}
	for _, s := range seeds {
		f.Add(s)
	}

	f.Fuzz(func(t *testing.T, text string) {
		first := ExtractCitations(text)
		second := ExtractCitations(text)
		if !slices.Equal(first, second) {
			t.Fatalf("ExtractCitations non-deterministic for %q:\nfirst=%+v\nsecond=%+v", text, first, second)
		}

		dup := ExtractCitations(text, text)
		if !slices.Equal(first, dup) {
			t.Fatalf("ExtractCitations not idempotent on duplicate blocks for %q:\nfirst=%+v\ndup=%+v", text, first, dup)
		}

		assertCitationRefsWellFormed(t, text, first)

		norm1 := NormalizeDOI(text)
		norm2 := NormalizeDOI(text)
		if norm1 != norm2 {
			t.Fatalf("NormalizeDOI non-deterministic for %q: %q != %q", text, norm1, norm2)
		}
		can1, src1, up1, err1 := NormalizePaperID(text)
		can2, src2, up2, err2 := NormalizePaperID(text)
		if (err1 == nil) != (err2 == nil) || can1 != can2 || src1 != src2 || up1 != up2 {
			t.Fatalf("NormalizePaperID non-deterministic for %q", text)
		}
	})
}

func TestExtractCitationsRapidIdempotentDedup(t *testing.T) {
	runs := 0
	rapid.Check(t, func(rt *rapid.T) {
		runs++
		arxivCount := rapid.IntRange(0, 4).Draw(rt, "arxivCount")
		doiCount := rapid.IntRange(0, 4).Draw(rt, "doiCount")
		if arxivCount == 0 && doiCount == 0 {
			arxivCount = 1
		}

		var blocks []string
		expected := map[string]bool{}

		for i := 0; i < arxivCount; i++ {
			id := drawArxivID(rt, fmt.Sprintf("arxiv_%d", i))
			canonical := "arxiv:" + id
			expected[strings.ToLower(canonical)] = true

			forms := []string{
				"arxiv:" + id,
				"ArXiv: " + id,
				"ARXIV:" + id,
				"paper:arxiv:" + id,
				"paper: https://arxiv.org/abs/" + id,
			}
			repeats := rapid.IntRange(1, 3).Draw(rt, fmt.Sprintf("arxiv_rep_%d", i))
			for r := 0; r < repeats; r++ {
				form := rapid.SampledFrom(forms).Draw(rt, fmt.Sprintf("arxiv_form_%d_%d", i, r))
				blocks = append(blocks, "Ref "+form+".")
			}
		}

		for i := 0; i < doiCount; i++ {
			doi := drawCleanDOI(rt, fmt.Sprintf("doi_%d", i))
			lowerDOI := strings.ToLower(doi)
			expected["doi:"+lowerDOI] = true

			forms := []string{
				"doi:" + doi,
				"DOI: " + strings.ToUpper(doi),
				"paper:doi:" + doi,
				"paper:https://doi.org/" + doi,
				"paper_id = https://dx.doi.org/" + strings.ToUpper(doi),
			}
			repeats := rapid.IntRange(1, 3).Draw(rt, fmt.Sprintf("doi_rep_%d", i))
			for r := 0; r < repeats; r++ {
				form := rapid.SampledFrom(forms).Draw(rt, fmt.Sprintf("doi_form_%d_%d", i, r))
				blocks = append(blocks, "See "+form+";")
			}
		}

		got := ExtractCitations(blocks...)
		assertCitationRefsWellFormed(rt, strings.Join(blocks, "\n"), got)

		if len(got) != len(expected) {
			rt.Fatalf("dedup count = %d (%+v), want %d (%v)", len(got), got, len(expected), expected)
		}
		for _, ref := range got {
			key := citationDedupKey(ref)
			if !expected[key] {
				rt.Fatalf("unexpected dedup key %q in %+v", key, got)
			}
		}

		// Appending duplicate blocks must produce the exact same slice.
		doubled := append(slices.Clone(blocks), blocks...)
		gotDoubled := ExtractCitations(doubled...)
		if !slices.Equal(got, gotDoubled) {
			rt.Fatalf("duplicate blocks changed output:\ngot=%+v\ndoubled=%+v", got, gotDoubled)
		}

		// Re-extracting from emitted canonical IDs must preserve the canonical sequence.
		canonicalInputs := make([]string, len(got))
		for i, ref := range got {
			canonicalInputs[i] = ref.CanonicalID
		}
		reextracted := ExtractCitations(canonicalInputs...)
		if len(reextracted) != len(got) {
			rt.Fatalf("re-extracted count = %d, want %d", len(reextracted), len(got))
		}
		for i := range got {
			if reextracted[i].CanonicalID != got[i].CanonicalID || reextracted[i].DOI != got[i].DOI {
				rt.Fatalf("re-extracted[%d] = %+v, want canonical=%q doi=%q", i, reextracted[i], got[i].CanonicalID, got[i].DOI)
			}
		}
	})
	if runs == 0 {
		t.Fatal("rapid property did not execute")
	}
	anchor := ExtractCitations(
		"arXiv:2401.12345",
		"paper:https://arxiv.org/abs/2401.12345",
		"DOI:10.1234/AbC",
		"paper:https://doi.org/10.1234/abc",
	)
	if len(anchor) != 2 || anchor[0].CanonicalID != "arxiv:2401.12345" || anchor[1].CanonicalID != "doi:10.1234/abc" {
		t.Fatalf("unexpected dedup anchor result: %+v", anchor)
	}
}

func TestExtractCitationsRapidBalancedParensInDOI(t *testing.T) {
	runs := 0
	rapid.Check(t, func(rt *rapid.T) {
		runs++
		reg := rapid.StringMatching(`[0-9]{4,6}`).Draw(rt, "reg")
		head := rapid.StringMatching(`[a-zA-Z0-9]{1,6}`).Draw(rt, "head")
		inner1 := rapid.StringMatching(`[a-zA-Z0-9_-]{1,5}`).Draw(rt, "inner1")
		inner2 := rapid.StringMatching(`[a-zA-Z0-9_-]{1,5}`).Draw(rt, "inner2")
		tail := rapid.StringMatching(`[a-zA-Z0-9]{1,5}`).Draw(rt, "tail")

		pattern := rapid.IntRange(0, 3).Draw(rt, "pattern")
		var suffix string
		switch pattern {
		case 0:
			suffix = fmt.Sprintf("%s(%s)%s", head, inner1, tail)
		case 1:
			suffix = fmt.Sprintf("%s(%s)", head, inner1)
		case 2:
			suffix = fmt.Sprintf("%s(%s)(%s)", head, inner1, inner2)
		case 3:
			suffix = fmt.Sprintf("%s(%s(%s)%s)%s", head, inner1, inner2, head, tail)
		}
		doi := "10." + reg + "/" + suffix
		wantDOI := strings.ToLower(doi)

		wrapKind := rapid.IntRange(0, 4).Draw(rt, "wrap")
		var text string
		switch wrapKind {
		case 0:
			text = "doi:" + doi
		case 1:
			text = "(see doi:" + doi + ")"
		case 2:
			text = "(doi:" + doi + ")."
		case 3:
			text = "paper:doi:" + doi + ", next"
		case 4:
			text = "See (paper:https://doi.org/" + doi + ");"
		}

		got := ExtractCitations(text)
		if len(got) != 1 {
			rt.Fatalf("ExtractCitations(%q) = %+v, want 1 ref for %q", text, got, wantDOI)
		}
		if got[0].DOI != wantDOI || got[0].CanonicalID != "doi:"+wantDOI {
			rt.Fatalf("ExtractCitations(%q) = %+v, want DOI=%q", text, got[0], wantDOI)
		}

		if norm := NormalizeDOI(doi); norm != wantDOI {
			rt.Fatalf("NormalizeDOI(%q) = %q, want %q", doi, norm, wantDOI)
		}
		if normOuter := NormalizeDOI(doi + ")"); normOuter != wantDOI {
			rt.Fatalf("NormalizeDOI(%q) = %q, want %q", doi+")", normOuter, wantDOI)
		}
	})
	if runs == 0 {
		t.Fatal("rapid property did not execute")
	}
	anchor := ExtractCitations("(see doi:10.1000/a(b(c)d)e).")
	if len(anchor) != 1 || anchor[0].DOI != "10.1000/a(b(c)d)e" {
		t.Fatalf("unexpected balanced-parens anchor result: %+v", anchor)
	}
}

func TestExtractCitationsRapidTrailingPunctuationTrimmed(t *testing.T) {
	punctChoices := []string{".", ",", ";", ":", "!", "?", "*", "~", ")", "]", "}", `"`, "'", "»", "”", "’"}
	runs := 0
	rapid.Check(t, func(rt *rapid.T) {
		runs++
		doi := drawCleanDOI(rt, "doi")
		wantDOI := strings.ToLower(doi)

		punctLen := rapid.IntRange(1, 5).Draw(rt, "punctLen")
		var punct strings.Builder
		for i := 0; i < punctLen; i++ {
			punct.WriteString(rapid.SampledFrom(punctChoices).Draw(rt, fmt.Sprintf("p_%d", i)))
		}

		after := rapid.SampledFrom([]string{"", " following text", "\u00a0following text", "\nfollowing text", "\r\nfollowing text"}).Draw(rt, "after")
		prefix := rapid.SampledFrom([]string{"See ", "(", "«", "**", "_"}).Draw(rt, "prefix")
		closing := ""
		switch prefix {
		case "(":
			closing = ")"
		case "«":
			closing = "»"
		case "**":
			closing = "**"
		case "_":
			closing = "_"
		}
		text := prefix + "doi:" + doi + closing + punct.String() + after

		got := ExtractCitations(text)
		if len(got) != 1 {
			rt.Fatalf("ExtractCitations(%q) = %+v, want 1 ref for %q", text, got, wantDOI)
		}
		if got[0].DOI != wantDOI || got[0].CanonicalID != "doi:"+wantDOI {
			rt.Fatalf("ExtractCitations(%q) = %+v, want DOI=%q", text, got[0], wantDOI)
		}
		for _, p := range punctChoices {
			if strings.HasSuffix(got[0].DOI, p) {
				rt.Fatalf("trailing punctuation %q stuck to DOI %q in %q", p, got[0].DOI, text)
			}
		}
	})
	if runs == 0 {
		t.Fatal("rapid property did not execute")
	}
	anchor := ExtractCitations("«doi:10.1234/abc».,;!?")
	if len(anchor) != 1 || anchor[0].DOI != "10.1234/abc" {
		t.Fatalf("unexpected trailing-punctuation anchor result: %+v", anchor)
	}
}

func TestExtractCitationsRapidDeterminism(t *testing.T) {
	runs := 0
	rapid.Check(t, func(rt *rapid.T) {
		runs++
		nBlocks := rapid.IntRange(0, 6).Draw(rt, "nBlocks")
		blocks := make([]string, nBlocks)
		for i := 0; i < nBlocks; i++ {
			kind := rapid.IntRange(0, 4).Draw(rt, fmt.Sprintf("kind_%d", i))
			switch kind {
			case 0:
				blocks[i] = rapid.StringN(0, 80, -1).Draw(rt, fmt.Sprintf("raw_%d", i))
			case 1:
				id := drawArxivID(rt, fmt.Sprintf("ax_%d", i))
				blocks[i] = fmt.Sprintf("See \\cite{arxiv:%s}\r\n", id)
			case 2:
				doi := drawCleanDOI(rt, fmt.Sprintf("d_%d", i))
				blocks[i] = fmt.Sprintf("(**doi:%s**).", doi)
			case 3:
				noise := rapid.StringMatching(`[()\[\]{}<>.,;:!?*_~ \r\n]{0,20}`).Draw(rt, fmt.Sprintf("noise_%d", i))
				doi := drawCleanDOI(rt, fmt.Sprintf("dn_%d", i))
				blocks[i] = noise + "doi:" + doi + noise
			case 4:
				w := rapid.StringMatching(`[Ww][0-9]{3,10}`).Draw(rt, fmt.Sprintf("oa_%d", i))
				blocks[i] = "paper:openalex:" + w + "\r\n"
			}
		}

		r1 := ExtractCitations(blocks...)
		r2 := ExtractCitations(blocks...)
		r3 := ExtractCitations(blocks...)
		if !slices.Equal(r1, r2) || !slices.Equal(r2, r3) {
			rt.Fatalf("ExtractCitations not deterministic on %q:\nr1=%+v\nr2=%+v\nr3=%+v", blocks, r1, r2, r3)
		}
		assertCitationRefsWellFormed(rt, strings.Join(blocks, "\n"), r1)
	})
	if runs == 0 {
		t.Fatal("rapid property did not execute")
	}
	sample := []string{
		"\\cite{arxiv:2401.12345}\r\n(**doi:10.1234/a(b)c**).",
		"(((doi:10.1234/a(b)c))) and paper:openalex:W2741809807",
	}
	first := ExtractCitations(sample...)
	second := ExtractCitations(sample...)
	if !slices.Equal(first, second) || len(first) != 3 {
		t.Fatalf("unexpected determinism anchor: first=%+v second=%+v", first, second)
	}
}

func drawArxivID(t *rapid.T, label string) string {
	if rapid.Bool().Draw(t, label+"_old") {
		cat := rapid.SampledFrom([]string{"math.AG", "cs.CR", "hep-th", "quant-ph"}).Draw(t, label+"_cat")
		num := rapid.StringMatching(`[0-9]{7}`).Draw(t, label+"_num")
		ver := rapid.SampledFrom([]string{"", "v1", "v2", "v12"}).Draw(t, label+"_ver")
		return cat + "/" + num + ver
	}
	yymm := rapid.StringMatching(`[0-9]{4}`).Draw(t, label+"_yymm")
	seq := rapid.StringMatching(`[0-9]{4,5}`).Draw(t, label+"_seq")
	ver := rapid.SampledFrom([]string{"", "v1", "v2", "v3"}).Draw(t, label+"_ver")
	return yymm + "." + seq + ver
}

func drawCleanDOI(t *rapid.T, label string) string {
	reg := rapid.StringMatching(`[0-9]{4,6}`).Draw(t, label+"_reg")
	start := rapid.StringMatching(`[a-zA-Z0-9]{1,4}`).Draw(t, label+"_start")
	mid := rapid.StringMatching(`[a-zA-Z0-9/-]{0,10}`).Draw(t, label+"_mid")
	end := rapid.StringMatching(`[a-zA-Z0-9]{1,4}`).Draw(t, label+"_end")
	return "10." + reg + "/" + start + mid + end
}

type fatalReporter interface {
	Helper()
	Fatalf(format string, args ...any)
}

func assertCitationRefsWellFormed(t fatalReporter, input string, refs []CitationRef) {
	t.Helper()
	seen := make(map[string]bool, len(refs))
	for i, ref := range refs {
		if ref.Raw == "" {
			t.Fatalf("ref[%d] has empty Raw for input %q: %+v", i, input, ref)
		}
		if ref.CanonicalID == "" {
			t.Fatalf("ref[%d] has empty CanonicalID for input %q: %+v", i, input, ref)
		}
		key := citationDedupKey(ref)
		if seen[key] {
			t.Fatalf("duplicate dedup key %q in refs %+v for input %q", key, refs, input)
		}
		seen[key] = true

		switch {
		case strings.HasPrefix(ref.CanonicalID, "doi:"):
			if ref.DOI == "" {
				t.Fatalf("ref[%d] has doi CanonicalID %q but empty DOI", i, ref.CanonicalID)
			}
			if ref.CanonicalID != "doi:"+ref.DOI {
				t.Fatalf("ref[%d] CanonicalID %q does not match DOI %q", i, ref.CanonicalID, ref.DOI)
			}
			if ref.DOI != strings.ToLower(ref.DOI) {
				t.Fatalf("ref[%d] DOI %q is not lowercased", i, ref.DOI)
			}
		case strings.HasPrefix(ref.CanonicalID, "arxiv:"), strings.HasPrefix(ref.CanonicalID, "openalex:"):
			if ref.DOI != "" {
				t.Fatalf("ref[%d] non-DOI ref %q has unexpected DOI %q", i, ref.CanonicalID, ref.DOI)
			}
		default:
			t.Fatalf("ref[%d] has unexpected CanonicalID prefix %q", i, ref.CanonicalID)
		}
	}
}
