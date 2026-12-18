package openspec

import (
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestExtractDeterministicTiers(t *testing.T) {
	body := `---
status: accepted
affects_c4: [desk]
---
# ADR-0009: Бюджет контекста

` + "```go\n# not a heading\nfunc ignored() {}\n```" + `

| Col A | Col B |
| --- | --- |
| val | val |

---

Детерминированный генератор извлекает краткую сводку для первого уровня и структуру разделов для второго.

## Мотивация
Подробности мотивации.

### Ограничения
- Пункт 1

## Последствия
` + "~~~\n# fenced tilde heading\n~~~" + `
`
	l0, l1 := ExtractDeterministicTiers("ADR-0009: Бюджет контекста", body)
	if !utf8.ValidString(l0) || !utf8.ValidString(l1) {
		t.Fatalf("invalid UTF-8 in tiers: l0=%q l1=%q", l0, l1)
	}
	if utf8.RuneCountInString(l0) > 240 {
		t.Fatalf("L0 exceeded 240 runes: %d (%q)", utf8.RuneCountInString(l0), l0)
	}
	if !strings.Contains(l0, "ADR-0009: Бюджет контекста") || !strings.Contains(l0, "Детерминированный генератор") {
		t.Fatalf("unexpected L0: %q", l0)
	}
	for _, forbidden := range []string{"status: accepted", "affects_c4", "func ignored", "Col A", "not a heading", "fenced tilde"} {
		if strings.Contains(l0, forbidden) || strings.Contains(l1, forbidden) {
			t.Fatalf("tiers leaked skipped syntax %q: l0=%q l1=%q", forbidden, l0, l1)
		}
	}
	if !strings.HasPrefix(l1, "# ADR-0009: Бюджет контекста\n\n") {
		t.Fatalf("L1 must start with title heading, got: %q", l1)
	}
	for _, want := range []string{"## Разделы", "- Мотивация", "- Ограничения", "- Последствия"} {
		if !strings.Contains(l1, want) {
			t.Fatalf("L1 missing %q:\n%s", want, l1)
		}
	}
}

func TestExtractDeterministicTiersLimitsAndFallbacks(t *testing.T) {
	longPara := strings.Repeat("Слово ", 80)
	var b strings.Builder
	b.WriteString(longPara)
	b.WriteString("\n\n")
	for i := 1; i <= 20; i++ {
		fmt.Fprintf(&b, "## Раздел %02d %s\nТекст.\n", i, strings.Repeat("описание ", 15))
	}
	l0, l1 := ExtractDeterministicTiers("Заголовок", b.String())
	if rc := utf8.RuneCountInString(l0); rc > 240 || !strings.HasSuffix(l0, "...") {
		t.Fatalf("expected L0 <= 240 runes with ellipsis, got %d: %q", rc, l0)
	}
	if rc := utf8.RuneCountInString(l1); rc > 1600 {
		t.Fatalf("expected L1 <= 1600 runes, got %d", rc)
	}
	if strings.Contains(l1, "Раздел 13") {
		t.Fatalf("expected at most 12 headings in L1, got:\n%s", l1)
	}

	onlyFrontmatter := "---\nstatus: accepted\n---\n# Only Title\n"
	f0, f1 := ExtractDeterministicTiers("Only Title", onlyFrontmatter)
	if f0 != "Only Title" || !strings.Contains(f1, "# Only Title") {
		t.Fatalf("unexpected fallback tiers: l0=%q l1=%q", f0, f1)
	}
	e0, e1 := ExtractDeterministicTiers("", "")
	if e0 != "" || e1 != "" {
		t.Fatalf("expected empty tiers for empty input, got l0=%q l1=%q", e0, e1)
	}
}

func TestClassifyFreshness(t *testing.T) {
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		name string
		ts   time.Time
		want string
	}{
		{"zero", time.Time{}, FreshnessStale},
		{"future", now.Add(time.Hour), FreshnessFresh},
		{"now", now, FreshnessFresh},
		{"3d", now.Add(-3 * 24 * time.Hour), FreshnessFresh},
		{"7d exact", now.Add(-7 * 24 * time.Hour), FreshnessFresh},
		{"7d plus 1m", now.Add(-7*24*time.Hour - time.Minute), FreshnessAging},
		{"15d", now.Add(-15 * 24 * time.Hour), FreshnessAging},
		{"30d exact", now.Add(-30 * 24 * time.Hour), FreshnessAging},
		{"30d plus 1m", now.Add(-30*24*time.Hour - time.Minute), FreshnessStale},
		{"90d", now.Add(-90 * 24 * time.Hour), FreshnessStale},
	}
	for _, tc := range cases {
		if got := ClassifyFreshness(tc.ts, now); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestParseAndNormalizeTier(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want string
	}{
		{"", TierAuto},
		{"auto", TierAuto},
		{" AUTO ", TierAuto},
		{"l0", TierL0},
		{"L1", TierL1},
		{" l2 ", TierL2},
	} {
		got, err := ParseTier(tc.in)
		if err != nil || got != tc.want {
			t.Fatalf("ParseTier(%q) = (%q, %v), want (%q, nil)", tc.in, got, err, tc.want)
		}
		if norm := NormalizeTier(tc.in); norm != tc.want {
			t.Fatalf("NormalizeTier(%q) = %q, want %q", tc.in, norm, tc.want)
		}
	}
	if _, err := ParseTier("l3"); err == nil {
		t.Fatal("expected error for invalid tier l3")
	}
	if norm := NormalizeTier("unknown"); norm != TierAuto {
		t.Fatalf("expected auto fallback, got %q", norm)
	}
}

func TestSelectTieredBodyDegradationAndSoftCap(t *testing.T) {
	largeBody := "# Big Spec\n\nКороткое описание спецификации.\n\n## Раздел 1: Архитектура\n## Раздел 2: Ограничения безопасности\n## Раздел 3: Деградация бюджета\n## Раздел 4: Маркеры свежести\n" +
		strings.Repeat("Подробный текст требований. ", 120)

	// First item (existingCount=0) can exceed 40% soft-cap and keep L2 when it fits remaining.
	first := SelectTieredBody("Big Spec", largeBody, TierAuto, 8000, 8000, 0, false)
	if !first.OK || first.Tier != TierL2 || first.Truncated {
		t.Fatalf("first item should keep L2 within remaining, got %+v", first)
	}

	// Second non-pinned item hits 40% soft-cap (40% of 8000 = 3200 < len(largeBody)) -> degrades to L1.
	second := SelectTieredBody("Big Spec", largeBody, TierAuto, 4000, 8000, 1, false)
	if !second.OK || second.Tier != TierL1 || second.Truncated {
		t.Fatalf("second non-pinned item should degrade L2->L1 under 40%% cap, got %+v", second)
	}

	// Pinned second item bypasses 40% soft-cap and keeps L2 when remaining allows it.
	pinned := SelectTieredBody("Big Spec", largeBody, TierAuto, len(largeBody)+100, 8000, 1, true)
	if !pinned.OK || pinned.Tier != TierL2 || pinned.Truncated {
		t.Fatalf("pinned item should bypass 40%% soft-cap, got %+v", pinned)
	}

	// Tight remaining budget (smaller than L1, larger than L0) forces L1 -> L0 degradation.
	tight := SelectTieredBody("Big Spec", largeBody, TierAuto, 150, 8000, 1, false)
	if !tight.OK || tight.Tier != TierL0 {
		t.Fatalf("tight budget should degrade to L0, got %+v", tight)
	}

	// Remaining below minimum threshold skips item cleanly.
	exhausted := SelectTieredBody("Big Spec", largeBody, TierAuto, 64, 8000, 1, false)
	if exhausted.OK {
		t.Fatalf("expected skip when remaining < 128 and L0 does not fit, got %+v", exhausted)
	}

	// Explicit tiers.
	onlyL0 := SelectTieredBody("Big Spec", largeBody, TierL0, 8000, 8000, 0, false)
	if !onlyL0.OK || onlyL0.Tier != TierL0 || utf8.RuneCountInString(onlyL0.Body) > 240 {
		t.Fatalf("explicit l0 failed: %+v", onlyL0)
	}
	onlyL1 := SelectTieredBody("Big Spec", largeBody, TierL1, 8000, 8000, 0, false)
	if !onlyL1.OK || onlyL1.Tier != TierL1 || !strings.Contains(onlyL1.Body, "## Разделы") {
		t.Fatalf("explicit l1 failed: %+v", onlyL1)
	}
	truncL2 := SelectTieredBody("Big Spec", largeBody, TierL2, 300, 8000, 0, false)
	if !truncL2.OK || truncL2.Tier != TierL2 || !truncL2.Truncated || len(truncL2.Body) > 300 || !utf8.ValidString(truncL2.Body) {
		t.Fatalf("explicit truncated l2 failed: %+v", truncL2)
	}
}

func TestOrderUShaped(t *testing.T) {
	if got := OrderUShaped(nil); got != nil {
		t.Fatalf("expected nil for empty input, got %+v", got)
	}
	two := []Material{{ID: "a", Tier: TierL0}, {ID: "b", Tier: TierL2}}
	gotTwo := OrderUShaped(two)
	if len(gotTwo) != 2 || gotTwo[0].ID != "a" || gotTwo[1].ID != "b" {
		t.Fatalf("expected <=2 items unchanged, got %+v", gotTwo)
	}

	items := []Material{
		{Kind: "adr", ID: "adr-l0", Tier: TierL0},
		{Kind: "spec", ID: "spec-l0", Tier: TierL0},
		{Kind: "adr", ID: "adr-l1", Tier: TierL1},
		{Kind: "spec", ID: "spec-l2", Tier: TierL2},
		{Kind: "criterion", ID: "R1", Tier: TierL2, Pinned: true},
	}
	ordered := OrderUShaped(items)
	if len(ordered) != 5 {
		t.Fatalf("expected 5 items, got %d", len(ordered))
	}
	// Edges must hold the highest priority / pinned / L2 items.
	if ordered[0].ID != "R1" || ordered[4].ID != "spec-l2" {
		t.Fatalf("expected pinned R1 and spec-l2 at edges, got start=%s end=%s (full=%v)", ordered[0].ID, ordered[4].ID, idsOf(ordered))
	}
	// Middle must hold compact L0 summaries.
	if ordered[2].Tier != TierL0 {
		t.Fatalf("expected L0 summary in middle, got %+v (full=%v)", ordered[2], idsOf(ordered))
	}
}

func TestApplyMaterialTiersEndToEnd(t *testing.T) {
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	bigSpecBody := "# Spec\n\nКраткое описание спеки.\n\n## Requirements\n" + strings.Repeat("Детали требования. ", 90)
	items := []Material{
		{Kind: "criterion", ID: "R1", Title: "Критерий R1", Body: "Сделать фичу", Pinned: true},
		{Kind: "spec", ID: "big", Title: "Большая спека", Path: "openspec/specs/big/spec.md", Body: bigSpecBody},
		{Kind: "adr", ID: "ADR-0001", Title: "ADR-0001", Path: "docs/adr/ADR-0001.md", Body: "# ADR-0001\n\nКороткое решение."},
		{Kind: "spec", ID: "tiny", Title: "Маленькая спека", Path: "openspec/specs/tiny/spec.md", Body: "# Tiny\n\nКраткий контракт."},
	}
	updatedAt := map[string]time.Time{
		"openspec/specs/big/spec.md":  now.Add(-2 * 24 * time.Hour),
		"docs/adr/ADR-0001.md":        now.Add(-14 * 24 * time.Hour),
		"openspec/specs/tiny/spec.md": now.Add(-60 * 24 * time.Hour),
	}
	out, used := ApplyMaterialTiers(items, MaterialTierOptions{
		Tier:        TierAuto,
		BudgetBytes: 3000, // 40% cap = 1200 bytes -> bigSpecBody (>3000B) degrades to L1
		UpdatedAt:   updatedAt,
		Now:         now,
		UShaped:     true,
	})
	if len(out) != 4 || used <= 0 || used > 3000 {
		t.Fatalf("unexpected ApplyMaterialTiers result: len=%d used=%d", len(out), used)
	}
	byID := map[string]Material{}
	for _, m := range out {
		byID[m.ID] = m
	}
	if byID["big"].Tier != TierL1 || byID["big"].Freshness != FreshnessFresh {
		t.Fatalf("expected big spec degraded to L1 and fresh, got %+v", byID["big"])
	}
	if byID["ADR-0001"].Tier != TierL2 || byID["ADR-0001"].Freshness != FreshnessAging {
		t.Fatalf("expected ADR-0001 L2 and aging, got %+v", byID["ADR-0001"])
	}
	if byID["tiny"].Tier != TierL2 || byID["tiny"].Freshness != FreshnessStale {
		t.Fatalf("expected tiny L2 and stale, got %+v", byID["tiny"])
	}
	// Pinned R1 must be at edge, degraded L1 big spec must not displace edge L2 items.
	if out[0].ID != "R1" {
		t.Fatalf("expected pinned R1 at index 0, got %v", idsOf(out))
	}
	if out[3].Tier != TierL2 {
		t.Fatalf("expected L2 item at far edge, got %+v (%v)", out[3], idsOf(out))
	}
}

func idsOf(items []Material) []string {
	out := make([]string, len(items))
	for i, m := range items {
		out[i] = fmt.Sprintf("%s(%s)", m.ID, m.Tier)
	}
	return out
}
