package research

import (
	"context"
	"testing"
)

func TestExtractCitations_A11_ProsePaperColonIgnored(t *testing.T) {
	tests := []struct {
		name string
		text string
		want []CitationRef
	}{
		{
			name: "title prose after paper colon",
			text: "Our paper: A new study.",
			want: nil,
		},
		{
			name: "control without colon",
			text: "Our paper presents a new study.",
			want: nil,
		},
		{
			name: "paper colon followed by prose and later real citation",
			text: "Our paper: see arxiv:2401.12345 for details.",
			want: []CitationRef{
				{Raw: "arxiv:2401.12345", CanonicalID: "arxiv:2401.12345"},
			},
		},
		{
			name: "valid bare arxiv id after paper colon",
			text: "paper:2401.12345",
			want: []CitationRef{
				{Raw: "paper:2401.12345", CanonicalID: "arxiv:2401.12345"},
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := ExtractCitations(tc.text)
			assertCitationRefsEqual(t, got, tc.want)
		})
	}

	if err := CheckCitations(t.Context(), []string{"Our paper: A new study."}, func(_ context.Context, _ CitationRef) (bool, error) {
		t.Fatal("lookup must not be invoked when no valid citation exists")
		return false, nil
	}); err != nil {
		t.Fatalf("CheckCitations returned unexpected error on prose: %v", err)
	}
}

func TestExtractCitations_A12_PaperPrefixNestedLinksAndColons(t *testing.T) {
	tests := []struct {
		name string
		text string
		want []CitationRef
	}{
		{
			name: "paper arxiv with space after inner colon",
			text: "paper:arxiv: 2401.12345",
			want: []CitationRef{
				{Raw: "paper:arxiv: 2401.12345", CanonicalID: "arxiv:2401.12345"},
			},
		},
		{
			name: "paper arxiv without space control",
			text: "paper:arxiv:2401.12345",
			want: []CitationRef{
				{Raw: "paper:arxiv:2401.12345", CanonicalID: "arxiv:2401.12345"},
			},
		},
		{
			name: "direct arxiv with space control",
			text: "arxiv: 2401.12345",
			want: []CitationRef{
				{Raw: "arxiv: 2401.12345", CanonicalID: "arxiv:2401.12345"},
			},
		},
		{
			name: "paper_id equals doi with space",
			text: "paper_id = doi: 10.1234/abc",
			want: []CitationRef{
				{Raw: "paper_id = doi: 10.1234/abc", CanonicalID: "doi:10.1234/abc", DOI: "10.1234/abc"},
			},
		},
		{
			name: "paper nested https arxiv URL (A13)",
			text: "paper:https://arxiv.org/abs/2401.12345",
			want: []CitationRef{
				{Raw: "paper:https://arxiv.org/abs/2401.12345", CanonicalID: "arxiv:2401.12345"},
			},
		},
		{
			name: "paper nested https doi URL",
			text: "paper: https://doi.org/10.1234/vol(2)abc",
			want: []CitationRef{
				{Raw: "paper: https://doi.org/10.1234/vol(2)abc", CanonicalID: "doi:10.1234/vol(2)abc", DOI: "10.1234/vol(2)abc"},
			},
		},
		{
			name: "paper nested https openalex URL",
			text: "paper_id: https://openalex.org/W2741809807",
			want: []CitationRef{
				{Raw: "paper_id: https://openalex.org/W2741809807", CanonicalID: "openalex:W2741809807"},
			},
		},
		{
			name: "paper nested doi with internal colon (A15)",
			text: "paper:doi:10.1234/vol:2a",
			want: []CitationRef{
				{Raw: "paper:doi:10.1234/vol:2a", CanonicalID: "doi:10.1234/vol:2a", DOI: "10.1234/vol:2a"},
			},
		},
		{
			name: "direct doi with internal colon control",
			text: "doi:10.1234/vol:2a",
			want: []CitationRef{
				{Raw: "doi:10.1234/vol:2a", CanonicalID: "doi:10.1234/vol:2a", DOI: "10.1234/vol:2a"},
			},
		},
		{
			name: "paper nested openalex with space",
			text: "paper: openalex: W2741809807",
			want: []CitationRef{
				{Raw: "paper: openalex: W2741809807", CanonicalID: "openalex:W2741809807"},
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := ExtractCitations(tc.text)
			assertCitationRefsEqual(t, got, tc.want)
		})
	}
}

func TestExtractCitations_A14_BalancedParensInsideDOI(t *testing.T) {
	tests := []struct {
		name string
		text string
		want []CitationRef
	}{
		{
			name: "balanced parens mid-DOI vol(2)abc",
			text: "doi:10.1234/vol(2)abc",
			want: []CitationRef{
				{Raw: "doi:10.1234/vol(2)abc", CanonicalID: "doi:10.1234/vol(2)abc", DOI: "10.1234/vol(2)abc"},
			},
		},
		{
			name: "balanced parens mid-DOI foo(bar)baz",
			text: "See doi:10.1000/foo(bar)baz.",
			want: []CitationRef{
				{Raw: "doi:10.1000/foo(bar)baz", CanonicalID: "doi:10.1000/foo(bar)baz", DOI: "10.1000/foo(bar)baz"},
			},
		},
		{
			name: "balanced parens DOI wrapped in outer parens",
			text: "(see doi:10.1234/vol(2)abc).",
			want: []CitationRef{
				{Raw: "doi:10.1234/vol(2)abc", CanonicalID: "doi:10.1234/vol(2)abc", DOI: "10.1234/vol(2)abc"},
			},
		},
		{
			name: "nested balanced parens inside DOI",
			text: "Ref (doi:10.1000/a(b(c)d)e) end.",
			want: []CitationRef{
				{Raw: "doi:10.1000/a(b(c)d)e", CanonicalID: "doi:10.1000/a(b(c)d)e", DOI: "10.1000/a(b(c)d)e"},
			},
		},
		{
			name: "outer closing paren without inner open paren excluded",
			text: "(see doi:10.1234/abc) next",
			want: []CitationRef{
				{Raw: "doi:10.1234/abc", CanonicalID: "doi:10.1234/abc", DOI: "10.1234/abc"},
			},
		},
		{
			name: "paper prefix with balanced parens DOI",
			text: "paper:doi:10.1000/foo(bar)baz",
			want: []CitationRef{
				{Raw: "paper:doi:10.1000/foo(bar)baz", CanonicalID: "doi:10.1000/foo(bar)baz", DOI: "10.1000/foo(bar)baz"},
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := ExtractCitations(tc.text)
			assertCitationRefsEqual(t, got, tc.want)
		})
	}

	// Verify scanner preserves a balanced trailing ')' while stopping before an outer ')'.
	const wrapped = "(doi:10.1234/part(2))"
	bodyStart := len("(doi:")
	gotEnd := scanCitationTokenEnd(wrapped, bodyStart)
	if got := wrapped[bodyStart:gotEnd]; got != "10.1234/part(2)" {
		t.Fatalf("scanCitationTokenEnd(%q) = %q, want %q", wrapped, got, "10.1234/part(2)")
	}
}

func TestExtractCitations_A16_StrictArxivAndOpenAlexBoundaries(t *testing.T) {
	tests := []struct {
		name string
		text string
		want []CitationRef
	}{
		{
			name: "6-digit typo must not truncate to 5-digit arxiv",
			text: "arXiv:2401.123456",
			want: nil,
		},
		{
			name: "5-digit valid arxiv control",
			text: "arXiv:2401.12345",
			want: []CitationRef{
				{Raw: "arXiv:2401.12345", CanonicalID: "arxiv:2401.12345"},
			},
		},
		{
			name: "trailing letters after arxiv version rejected",
			text: "arXiv:2401.12345v1abc",
			want: nil,
		},
		{
			name: "old-style arxiv with 8 digits rejected",
			text: "arXiv:math.AG/03012345",
			want: nil,
		},
		{
			name: "trailing letters after OpenAlex digits rejected",
			text: "OpenAlex:W123abc",
			want: nil,
		},
		{
			name: "valid mixed-case OpenAlex control",
			text: "OpenAlex:W123",
			want: []CitationRef{
				{Raw: "OpenAlex:W123", CanonicalID: "openalex:W123"},
			},
		},
		{
			name: "paper prefix with 6-digit arxiv typo rejected",
			text: "paper:2401.123456",
			want: nil,
		},
		{
			name: "valid arxiv followed by sentence period accepted",
			text: "See arXiv:2401.12345.",
			want: []CitationRef{
				{Raw: "arXiv:2401.12345", CanonicalID: "arxiv:2401.12345"},
			},
		},
		{
			name: "typo glued to valid citation does not mask valid one",
			text: "Typo arXiv:2401.123456 vs real arXiv:2401.12345.",
			want: []CitationRef{
				{Raw: "arXiv:2401.12345", CanonicalID: "arxiv:2401.12345"},
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := ExtractCitations(tc.text)
			assertCitationRefsEqual(t, got, tc.want)
		})
	}
}

func TestExtractCitations_A17_UnicodeQuotesMarkupAndSpaces(t *testing.T) {
	tests := []struct {
		name string
		text string
		want []CitationRef
	}{
		{
			name: "guillemets quotes around DOI",
			text: "См. «doi:10.1234/abc».",
			want: []CitationRef{
				{Raw: "doi:10.1234/abc", CanonicalID: "doi:10.1234/abc", DOI: "10.1234/abc"},
			},
		},
		{
			name: "straight double quotes control",
			text: `См. "doi:10.1234/abc".`,
			want: []CitationRef{
				{Raw: "doi:10.1234/abc", CanonicalID: "doi:10.1234/abc", DOI: "10.1234/abc"},
			},
		},
		{
			name: "curly double quotes around DOI",
			text: "See “doi:10.1234/abc”.",
			want: []CitationRef{
				{Raw: "doi:10.1234/abc", CanonicalID: "doi:10.1234/abc", DOI: "10.1234/abc"},
			},
		},
		{
			name: "curly single quotes around DOI",
			text: "See ‘doi:10.1234/abc’.",
			want: []CitationRef{
				{Raw: "doi:10.1234/abc", CanonicalID: "doi:10.1234/abc", DOI: "10.1234/abc"},
			},
		},
		{
			name: "markdown bold around DOI",
			text: "**doi:10.1234/abc**",
			want: []CitationRef{
				{Raw: "doi:10.1234/abc", CanonicalID: "doi:10.1234/abc", DOI: "10.1234/abc"},
			},
		},
		{
			name: "markdown italics with underscores around DOI",
			text: "See _doi:10.1234/foo_bar_.",
			want: []CitationRef{
				{Raw: "doi:10.1234/foo_bar", CanonicalID: "doi:10.1234/foo_bar", DOI: "10.1234/foo_bar"},
			},
		},
		{
			name: "NBSP before parenthesized year (A19)",
			text: "doi:10.1234/abc\u00a0(2020)",
			want: []CitationRef{
				{Raw: "doi:10.1234/abc", CanonicalID: "doi:10.1234/abc", DOI: "10.1234/abc"},
			},
		},
		{
			name: "NBSP separating two DOIs (A19)",
			text: "doi:10.1234/abc\u00a0and doi:10.1234/def",
			want: []CitationRef{
				{Raw: "doi:10.1234/abc", CanonicalID: "doi:10.1234/abc", DOI: "10.1234/abc"},
				{Raw: "doi:10.1234/def", CanonicalID: "doi:10.1234/def", DOI: "10.1234/def"},
			},
		},
		{
			name: "narrow NBSP and thin space stop DOI",
			text: "doi:10.1234/abc\u202ftext and doi:10.1234/def\u2009more",
			want: []CitationRef{
				{Raw: "doi:10.1234/abc", CanonicalID: "doi:10.1234/abc", DOI: "10.1234/abc"},
				{Raw: "doi:10.1234/def", CanonicalID: "doi:10.1234/def", DOI: "10.1234/def"},
			},
		},
		{
			name: "unicode leading word glued to arxiv rejected",
			text: "артикулarXiv:2401.12345",
			want: nil,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := ExtractCitations(tc.text)
			assertCitationRefsEqual(t, got, tc.want)
		})
	}
}

func TestExtractCitations_A32_InvalidArxivCaseDoesNotShadowValid(t *testing.T) {
	wantValid := []CitationRef{
		{Raw: "arXiv:math.AG/0301234", CanonicalID: "arxiv:math.AG/0301234"},
	}

	t.Run("invalid lowercase before valid uppercase in separate blocks", func(t *testing.T) {
		got := ExtractCitations("arXiv:math.ag/0301234", "arXiv:math.AG/0301234")
		assertCitationRefsEqual(t, got, wantValid)
	})

	t.Run("invalid lowercase before valid uppercase in same block", func(t *testing.T) {
		got := ExtractCitations("Compare arXiv:math.ag/0301234 and arXiv:math.AG/0301234.")
		assertCitationRefsEqual(t, got, wantValid)
	})

	t.Run("valid uppercase before invalid lowercase", func(t *testing.T) {
		got := ExtractCitations("arXiv:math.AG/0301234", "arXiv:math.ag/0301234")
		assertCitationRefsEqual(t, got, wantValid)
	})

	t.Run("duplicate valid uppercase deduplicated to one", func(t *testing.T) {
		got := ExtractCitations("arXiv:math.AG/0301234", "arXiv:math.AG/0301234")
		assertCitationRefsEqual(t, got, wantValid)
	})

	t.Run("invalid lowercase alone is not extracted", func(t *testing.T) {
		got := ExtractCitations("arXiv:math.ag/0301234")
		assertCitationRefsEqual(t, got, nil)
	})
}

func assertCitationRefsEqual(t *testing.T, got, want []CitationRef) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("ExtractCitations() len = %d (%+v), want %d (%+v)", len(got), got, len(want), want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("ExtractCitations()[%d] = %+v, want %+v", i, got[i], want[i])
		}
	}
}
