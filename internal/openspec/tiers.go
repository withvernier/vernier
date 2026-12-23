package openspec

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/yuin/goldmark/ast"
)

const (
	// TierAuto degrades materials L2 -> L1 -> L0 within budget and soft-cap.
	TierAuto = "auto"
	// TierL0 returns compact deterministic abstracts (<= 240 runes).
	TierL0 = "l0"
	// TierL1 returns structured overviews with headings (<= 1600 runes).
	TierL1 = "l1"
	// TierL2 returns full content within remaining budget.
	TierL2 = "l2"

	// FreshnessFresh marks recently updated materials (<= 7 days).
	FreshnessFresh = "fresh"
	// FreshnessAging marks moderately aged materials (> 7 days and <= 30 days).
	FreshnessAging = "aging"
	// FreshnessStale marks outdated materials (> 30 days or missing timestamp).
	FreshnessStale = "stale"

	// DefaultMaterialBudgetBytes is the default byte budget for tiered material assembly.
	DefaultMaterialBudgetBytes = 16384

	maxAbstractL0Runes     = 240
	maxOverviewL1Runes     = 1600
	maxOverviewHeadings    = 12
	minTieredBodyRemaining = 128
)

// TieredBodyResult describes the body selected for a material under tier and budget constraints.
type TieredBodyResult struct {
	Body      string
	Tier      string
	L0        string
	L1        string
	Truncated bool
	OK        bool
}

// MaterialTierOptions configures tier selection, byte budgeting, freshness, and U-shaped ordering.
type MaterialTierOptions struct {
	Tier        string
	BudgetBytes int
	UpdatedAt   map[string]time.Time
	Now         time.Time
	UShaped     bool
}

// NormalizeTier maps raw tier input to auto, l0, l1, or l2.
func NormalizeTier(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case TierL0:
		return TierL0
	case TierL1:
		return TierL1
	case TierL2:
		return TierL2
	default:
		return TierAuto
	}
}

// ParseTier strictly validates a CLI tier flag value (empty defaults to auto).
func ParseTier(raw string) (string, error) {
	clean := strings.ToLower(strings.TrimSpace(raw))
	switch clean {
	case "", TierAuto:
		return TierAuto, nil
	case TierL0, TierL1, TierL2:
		return clean, nil
	default:
		return "", fmt.Errorf("некорректный tier %q: допустимы auto, l0, l1, l2", raw)
	}
}

// ExtractDeterministicTiers builds deterministic L0 (abstract, <=240 runes) and
// L1 (overview with title, L0, and section headings, <=1600 runes) from Markdown text.
func ExtractDeterministicTiers(title, body string) (abstractL0, overviewL1 string) {
	cleanTitle := strings.TrimSpace(title)
	doc := materialParseMarkdown(body, true)

	var firstPara strings.Builder
	var headings []string
	paraDone := false
	for node := doc.root.FirstChild(); node != nil; node = node.NextSibling() {
		switch n := node.(type) {
		case *ast.Heading:
			if firstPara.Len() > 0 {
				paraDone = true
			}
			h := tierInlineText(n, doc.src)
			if h != "" && !strings.EqualFold(h, cleanTitle) && len(headings) < maxOverviewHeadings {
				headings = append(headings, h)
			}
		case *ast.Paragraph, *ast.List:
			if paraDone {
				continue
			}
			tierExtractProse(n, doc.src, &firstPara, 0)
			if firstPara.Len() > 0 {
				paraDone = true
			}
		default:
			if firstPara.Len() > 0 {
				paraDone = true
			}
		}
	}

	summary := strings.TrimSpace(firstPara.String())
	if summary == "" {
		summary = cleanTitle
	} else if cleanTitle != "" && !strings.HasPrefix(strings.ToLower(summary), strings.ToLower(cleanTitle)) &&
		!strings.Contains(strings.ToLower(cleanTitle), strings.ToLower(summary)) {
		summary = cleanTitle + ": " + summary
	}
	abstractL0 = truncateTierRunes(summary, maxAbstractL0Runes)

	var l1 strings.Builder
	if cleanTitle != "" {
		l1.WriteString("# ")
		l1.WriteString(cleanTitle)
		l1.WriteString("\n\n")
	}
	if abstractL0 != "" {
		l1.WriteString(abstractL0)
		l1.WriteByte('\n')
	}
	if len(headings) > 0 {
		l1.WriteString("\n## Разделы\n")
		for _, h := range headings {
			l1.WriteString("- ")
			l1.WriteString(h)
			l1.WriteByte('\n')
		}
	}
	overviewL1 = truncateTierRunes(strings.TrimSpace(l1.String()), maxOverviewL1Runes)
	return abstractL0, overviewL1
}

func tierExtractProse(node ast.Node, src []byte, out *strings.Builder, depth int) {
	if depth > 16 || utf8.RuneCountInString(out.String()) >= 220 {
		return
	}
	switch n := node.(type) {
	case *ast.Paragraph, *ast.TextBlock:
		clean := tierInlineText(n, src)
		if clean == "" {
			return
		}
		if out.Len() > 0 {
			out.WriteByte(' ')
		}
		out.WriteString(clean)
	case *ast.List:
		for item := n.FirstChild(); item != nil && utf8.RuneCountInString(out.String()) < 220; item = item.NextSibling() {
			for child := item.FirstChild(); child != nil && utf8.RuneCountInString(out.String()) < 220; child = child.NextSibling() {
				tierExtractProse(child, src, out, depth+1)
			}
		}
	}
}

func tierInlineText(node ast.Node, src []byte) string {
	var b strings.Builder
	_ = ast.Walk(node, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		switch v := n.(type) {
		case *ast.Text:
			b.Write(v.Segment.Value(src))
			if v.SoftLineBreak() || v.HardLineBreak() {
				b.WriteByte(' ')
			}
		case *ast.String:
			b.Write(v.Value)
		case *ast.AutoLink:
			b.Write(v.Label(src))
			return ast.WalkSkipChildren, nil
		case *ast.RawHTML:
			b.WriteByte(' ')
			return ast.WalkSkipChildren, nil
		}
		return ast.WalkContinue, nil
	})
	return strings.Join(strings.Fields(b.String()), " ")
}

func tierPreserveIndentedBody(s string) string {
	if strings.TrimSpace(s) == "" {
		return ""
	}
	s = strings.TrimRight(s, " \t\r\n")
	for {
		idx := strings.IndexByte(s, '\n')
		if idx < 0 || strings.TrimSpace(s[:idx]) != "" {
			break
		}
		s = s[idx+1:]
	}
	return s
}

// ClassifyFreshness classifies a timestamp relative to now:
// fresh (<= 7d), aging (<= 30d), or stale (> 30d or zero updatedAt).
func ClassifyFreshness(updatedAt, now time.Time) string {
	if updatedAt.IsZero() {
		return FreshnessStale
	}
	if now.IsZero() {
		now = time.Now()
	}
	age := now.Sub(updatedAt)
	if age <= 7*24*time.Hour {
		return FreshnessFresh
	}
	if age <= 30*24*time.Hour {
		return FreshnessAging
	}
	return FreshnessStale
}

// SelectTieredBody selects L2/L1/L0 body text for a material under requested tier,
// remaining byte budget, and 40% soft-cap for non-pinned items after the first item.
func SelectTieredBody(
	title, bodyText, requestedTier string,
	remaining, maxBytes, existingCount int,
	isPinned bool,
) TieredBodyResult {
	req := NormalizeTier(requestedTier)
	l0, l1 := ExtractDeterministicTiers(title, bodyText)
	l2 := tierPreserveIndentedBody(bodyText)
	if l2 == "" {
		l2 = l0
	}

	if maxBytes <= 0 {
		return selectUnboundedTier(req, l0, l1, l2)
	}
	if remaining <= 0 {
		return TieredBodyResult{L0: l0, L1: l1, OK: false}
	}

	switch req {
	case TierL0:
		return selectFixedTier(TierL0, l0, "", l0, l1, remaining)
	case TierL1:
		return selectFixedTier(TierL1, l1, l0, l0, l1, remaining)
	case TierL2:
		return selectFixedTier(TierL2, l2, "", l0, l1, remaining)
	default:
		return selectAutoTier(l0, l1, l2, remaining, maxBytes, existingCount, isPinned)
	}
}

func selectUnboundedTier(req, l0, l1, l2 string) TieredBodyResult {
	switch req {
	case TierL0:
		return TieredBodyResult{Body: l0, Tier: TierL0, L0: l0, L1: l1, OK: true}
	case TierL1:
		if l1 != "" {
			return TieredBodyResult{Body: l1, Tier: TierL1, L0: l0, L1: l1, OK: true}
		}
		return TieredBodyResult{Body: l0, Tier: TierL0, L0: l0, L1: l1, OK: true}
	default:
		return TieredBodyResult{Body: l2, Tier: TierL2, L0: l0, L1: l1, OK: true}
	}
}

func selectFixedTier(primaryTier, primary, fallbackL0, l0, l1 string, remaining int) TieredBodyResult {
	if primary == "" && fallbackL0 != "" {
		primary = fallbackL0
		primaryTier = TierL0
	}
	if len(primary) <= remaining {
		return TieredBodyResult{Body: primary, Tier: primaryTier, L0: l0, L1: l1, OK: true}
	}
	if fallbackL0 != "" && len(fallbackL0) <= remaining {
		return TieredBodyResult{Body: fallbackL0, Tier: TierL0, L0: l0, L1: l1, OK: true}
	}
	if remaining < minTieredBodyRemaining {
		return TieredBodyResult{L0: l0, L1: l1, OK: false}
	}
	return TieredBodyResult{
		Body:      truncateUTF8(primary, remaining),
		Tier:      primaryTier,
		L0:        l0,
		L1:        l1,
		Truncated: true,
		OK:        true,
	}
}

func selectAutoTier(l0, l1, l2 string, remaining, maxBytes, existingCount int, isPinned bool) TieredBodyResult {
	softCap := remaining
	if !isPinned && existingCount > 0 {
		if cap40 := (maxBytes * 2) / 5; cap40 > 0 && cap40 < softCap {
			softCap = cap40
		}
	}
	if len(l2) <= softCap {
		return TieredBodyResult{Body: l2, Tier: TierL2, L0: l0, L1: l1, OK: true}
	}
	if l1 != "" && len(l1) <= softCap {
		return TieredBodyResult{Body: l1, Tier: TierL1, L0: l0, L1: l1, OK: true}
	}
	if l0 != "" && len(l0) <= softCap {
		return TieredBodyResult{Body: l0, Tier: TierL0, L0: l0, L1: l1, OK: true}
	}
	if l0 != "" && len(l0) <= remaining {
		return TieredBodyResult{Body: l0, Tier: TierL0, L0: l0, L1: l1, OK: true}
	}
	if (isPinned || existingCount == 0) && l1 != "" && len(l1) <= remaining {
		return TieredBodyResult{Body: l1, Tier: TierL1, L0: l0, L1: l1, OK: true}
	}
	if isPinned && remaining >= minTieredBodyRemaining {
		return TieredBodyResult{Body: truncateUTF8(l2, remaining), Tier: TierL2, L0: l0, L1: l1, Truncated: true, OK: true}
	}
	if remaining >= minTieredBodyRemaining && l0 != "" {
		return TieredBodyResult{Body: truncateUTF8(l0, remaining), Tier: TierL0, L0: l0, L1: l1, Truncated: true, OK: true}
	}
	if remaining >= minTieredBodyRemaining && l2 != "" {
		return TieredBodyResult{Body: truncateUTF8(l2, remaining), Tier: TierL0, L0: l0, L1: l1, Truncated: true, OK: true}
	}
	return TieredBodyResult{L0: l0, L1: l1, OK: false}
}

// OrderUShaped arranges materials so high-priority and L2 items sit at the start and end,
// while compact L0 summaries sit in the middle (mitigating lost-in-the-middle effects).
func OrderUShaped(items []Material) []Material {
	n := len(items)
	if n == 0 {
		return nil
	}
	ranked := make([]Material, n)
	copy(ranked, items)
	if n <= 2 {
		return ranked
	}

	slices.SortStableFunc(ranked, func(a, b Material) int {
		return cmp.Compare(materialUShapePriority(b), materialUShapePriority(a))
	})

	out := make([]Material, n)
	left, right := 0, n-1
	for i, item := range ranked {
		if i%2 == 0 {
			out[left] = item
			left++
		} else {
			out[right] = item
			right--
		}
	}
	return out
}

func materialKindWeight(kind string) int {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "criterion", "source":
		return 40
	case "spec":
		return 30
	case "adr":
		return 25
	case "component":
		return 20
	case "symbol":
		return 15
	case "test", "evidence":
		return 10
	default:
		return 0
	}
}

func materialUShapePriority(m Material) int {
	kindW := materialKindWeight(m.Kind)
	tier := strings.ToLower(strings.TrimSpace(m.Tier))
	tierW := 3
	switch tier {
	case TierL2:
		tierW = 3
	case TierL1:
		tierW = 2
	case TierL0:
		tierW = 1
	}
	if m.Pinned {
		return 400 + kindW + tierW
	}
	if tier == TierL0 {
		return 100 + kindW
	}
	if tier == TierL1 {
		return 200 + kindW + tierW
	}
	return 300 + kindW + tierW
}

// ApplyMaterialTiers applies freshness classification, tiered body selection (with 40% soft-cap),
// and optional U-shaped ordering (>2 items) to a slice of materials.
func ApplyMaterialTiers(items []Material, opts MaterialTierOptions) ([]Material, int) {
	if len(items) == 0 {
		return []Material{}, 0
	}
	reqTier := NormalizeTier(opts.Tier)
	maxBytes := opts.BudgetBytes
	if maxBytes == 0 && (strings.TrimSpace(opts.Tier) != "" || opts.UShaped) {
		maxBytes = DefaultMaterialBudgetBytes
	}
	now := opts.Now
	if now.IsZero() {
		now = time.Now()
	}

	out := make([]Material, 0, len(items))
	used := 0
	for _, m := range items {
		if opts.UpdatedAt != nil {
			if ts, ok := lookupMaterialTime(m, opts.UpdatedAt); ok {
				m.Freshness = ClassifyFreshness(ts, now)
			} else if m.Path != "" || m.Kind == "component" {
				m.Freshness = ClassifyFreshness(time.Time{}, now)
			}
		}
		bodyText := m.Body
		if strings.TrimSpace(bodyText) == "" {
			bodyText = materialFallbackBody(m)
		}
		remaining := 0
		if maxBytes > 0 {
			remaining = maxBytes - used
		}
		res := SelectTieredBody(m.Title, bodyText, reqTier, remaining, maxBytes, len(out), m.Pinned)
		if !res.OK {
			continue
		}
		m.Tier = res.Tier
		m.Content = res.Body
		m.Truncated = res.Truncated
		used += len(res.Body)
		out = append(out, m)
	}

	if opts.UShaped && len(out) > 2 {
		out = OrderUShaped(out)
	}
	return out, used
}

func lookupMaterialTime(m Material, updatedAt map[string]time.Time) (time.Time, bool) {
	if len(updatedAt) == 0 {
		return time.Time{}, false
	}
	if m.Path != "" {
		if ts, ok := updatedAt[m.Path]; ok {
			return ts, true
		}
	}
	if m.Kind == "component" {
		for _, c := range m.Code {
			if ts, ok := updatedAt[cleanRelPath(c)]; ok {
				return ts, true
			}
		}
		if ts, ok := updatedAt[manifest]; ok {
			return ts, true
		}
	}
	return time.Time{}, false
}

func materialFallbackBody(m Material) string {
	var b strings.Builder
	if r := strings.TrimSpace(m.Reason); r != "" {
		b.WriteString(r)
	}
	if len(m.Requirements) > 0 {
		b.WriteString("\n\n## Требования\n")
		for _, req := range m.Requirements {
			b.WriteString("- ")
			b.WriteString(req)
			b.WriteByte('\n')
		}
	}
	if len(m.Capabilities) > 0 {
		b.WriteString("\n\n## Возможности\n")
		for _, c := range m.Capabilities {
			b.WriteString("- ")
			b.WriteString(c)
			b.WriteByte('\n')
		}
	}
	if len(m.Relations) > 0 {
		b.WriteString("\n\n## Связи\n")
		for _, rel := range m.Relations {
			b.WriteString("- ")
			b.WriteString(rel)
			b.WriteByte('\n')
		}
	}
	return strings.TrimSpace(b.String())
}

func truncateTierRunes(s string, maxRunes int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= maxRunes {
		return string(r)
	}
	if maxRunes <= 3 {
		return string(r[:maxRunes])
	}
	return strings.TrimSpace(string(r[:maxRunes-3])) + "..."
}

func truncateUTF8(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	const suffix = "\n\n... (truncated to context budget)\n"
	limit := maxBytes - len(suffix)
	withSuffix := true
	if limit <= 0 {
		limit = maxBytes
		withSuffix = false
	}
	if limit > len(s) {
		limit = len(s)
	}
	for limit > 0 && !utf8.RuneStart(s[limit]) {
		limit--
	}
	if withSuffix {
		return s[:limit] + suffix
	}
	return s[:limit]
}
