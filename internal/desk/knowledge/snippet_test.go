package knowledge

import (
	"strings"
	"testing"
	"unicode/utf8"

	"vernier/internal/rag"
)

func TestHybridSnippetReservesSpaceForMatchingLine(t *testing.T) {
	const query = "ИскомаяСтрока"
	long := strings.Repeat("ф", 315)
	for _, tc := range []struct {
		name, heading, body, match string
		truncated                  bool
	}{
		{"previous paragraph", "", long + "\n" + query, query, true},
		{"scenario", "", long + "\n- **THEN** готово\n- Test: " + query, "- **THEN** готово - Test: " + query, true},
		{"long heading", "Каталог > " + long, query, query, true},
		{"exact boundary", "", strings.Repeat("я", maxChunkSnippetRunes-1-utf8.RuneCountInString(query)) + "\n" + query, query, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := buildInformativeChunkSnippet(rag.DocChunk{Heading: tc.heading, Body: tc.body}, query)
			if !strings.HasSuffix(got, tc.match) || !utf8.ValidString(got) || utf8.RuneCountInString(got) != maxChunkSnippetRunes {
				t.Fatalf("expected context and %q within %d runes, got %q", tc.match, maxChunkSnippetRunes, got)
			}
			if strings.Contains(got, "…") != tc.truncated {
				t.Fatalf("ellipsis must only mark truncated context: %q", got)
			}
		})
	}
}
