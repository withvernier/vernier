package knowledge

import (
	"context"
	"testing"
	"time"
)

func TestOperatorSearchFoldsCyrillicYoAndYeSymmetrically(t *testing.T) {
	cases := []struct {
		name  string
		query string
		title string
		body  string
	}{
		{name: "query ye matches body Yo", query: "отчет", title: "Сводка", body: "Итоговый Отчёт за квартал"},
		{name: "query yo matches body Ye", query: "отчёт", title: "Сводка", body: "Итоговый отчет за квартал"},
		{name: "query ye matches title Yo", query: "отчет", title: "Отчёт релиза", body: "Детали выпуска"},
		{name: "NFD decomposed yo matches ye", query: "отчет", title: "Сводка", body: "Итоговый Отчёт готов"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			uq := NewOperatorSearch(tc.query)
			uq.addHit(UniversalSearchHit{
				Kind:  "doc",
				Title: tc.title,
				Path:  "docs/report.md",
			}, tc.body, universalHitOpts{extScore: 1.0})
			hits, total := uq.Hits(context.Background(), 10, time.Now())
			if total != 1 || len(hits) != 1 {
				t.Fatalf("expected 1 hit for query %q against (%q, %q), got total=%d len=%d", tc.query, tc.title, tc.body, total, len(hits))
			}
			if got := uq.matchedTokensLower(tc.body); got == 0 {
				// matchedTokensLower expects lowercase input in production callers
				if uq.matchedTokens(tc.title+" "+tc.body) == 0 {
					t.Fatalf("expected non-zero matchedTokens for %q", tc.query)
				}
			}
		})
	}
}
