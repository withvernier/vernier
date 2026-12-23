package knowledge

import (
	"cmp"
	"context"
	"math"
	"path"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"vernier/internal/security"
)

const (
	minUniversalScore  = 1.5
	universalTopTenCap = 4
)

func finalizeUniversalHits(ctx context.Context, cands []universalCandidate, tokens []string, limit int, now time.Time) ([]UniversalSearchHit, int) {
	dedup, order := make(map[string]universalCandidate, len(cands)), make([]string, 0, len(cands))
	for _, c := range cands {
		if c.hit.Path != "" && IsUniversalNoisePath(c.hit.Path) {
			continue
		}
		key := c.hit.ID
		if key == "" {
			key = c.hit.TargetKind + ":" + c.hit.TargetID
		}
		if prev, exists := dedup[key]; exists {
			dedup[key] = mergeUniversalCandidate(prev, c, tokens, now)
		} else {
			dedup[key], order = c, append(order, key)
		}
	}
	scored := make([]scoredUniversalHit, 0, len(order))
	for _, key := range order {
		c := dedup[key]
		if s := scoreUniversalCandidate(&c, tokens, now); s >= minUniversalScore {
			c.hit.Score = math.Round(s*1000) / 1000
			scored = append(scored, scoredUniversalHit{cand: c, score: s})
		}
	}
	slices.SortFunc(scored, func(a, b scoredUniversalHit) int {
		if c := cmp.Compare(b.score, a.score); c != 0 {
			return c
		}
		if c := cmp.Compare(a.cand.hit.Kind, b.cand.hit.Kind); c != 0 {
			return c
		}
		return cmp.Compare(a.cand.hit.ID, b.cand.hit.ID)
	})
	diversified := applyTopTenDiversity(scored)
	total := len(diversified)
	if len(diversified) > limit {
		diversified = diversified[:limit]
	}
	hits := make([]UniversalSearchHit, 0, len(diversified))
	for _, item := range diversified {
		h := item.cand.hit
		redactUniversalHit(ctx, &h)
		hits = append(hits, h)
	}
	return hits, total
}

func mergeUniversalCandidate(a, b universalCandidate, tokens []string, now time.Time) universalCandidate {
	sa, sb := scoreUniversalCandidate(&a, tokens, now), scoreUniversalCandidate(&b, tokens, now)
	win, lose := a, b
	if sb > sa || (sb == sa && b.hit.Line > 0 && a.hit.Line == 0) {
		win, lose = b, a
	}
	win.exactCode = win.exactCode || lose.exactCode
	win.titleScore, win.bodyScore = max(win.titleScore, lose.titleScore), max(win.bodyScore, lose.bodyScore)
	win.tokensMatched = max(win.tokensMatched, lose.tokensMatched)
	if lose.updatedAt.After(win.updatedAt) {
		win.updatedAt = lose.updatedAt
	}
	win.hit.Private = win.hit.Private || lose.hit.Private
	if lose.hit.Stale {
		win.hit.Stale = true
		if lose.hit.Status != "" {
			win.hit.Status = lose.hit.Status
		}
	} else if win.hit.Status == "" && lose.hit.Status != "" {
		win.hit.Status = lose.hit.Status
	}
	if lose.hit.Title != "" && (win.hit.Title == "" || win.hit.Title == win.hit.Code || win.hit.Title == win.hit.Path) &&
		lose.hit.Title != lose.hit.Code && lose.hit.Title != lose.hit.Path {
		win.hit.Title = lose.hit.Title
	}
	if win.hit.Snippet == "" || (!win.hasBodySnippet && lose.hasBodySnippet && lose.hit.Snippet != "") {
		win.hit.Snippet = lose.hit.Snippet
		win.hit.Line = lose.hit.Line
		win.hasBodySnippet = lose.hasBodySnippet
	} else if win.hit.Line == 0 && lose.hit.Line > 0 && win.hit.Snippet == lose.hit.Snippet {
		win.hit.Line = lose.hit.Line
	}
	return win
}

func scoreUniversalCandidate(c *universalCandidate, tokens []string, now time.Time) float64 {
	body := min(c.bodyScore, 15.0)
	base := max(c.titleScore, body) + 0.3*min(c.titleScore, body)
	coverageMult := 1.0
	if c.exactCode || (len(tokens) > 1 && c.tokensMatched >= len(tokens)) {
		coverageMult = 1.25
	} else if len(tokens) > 1 || (len(tokens) == 1 && c.tokensMatched == 0) {
		coverageMult = 0.65
	}
	exactBonus, recency := 0.0, 0.0
	if c.exactCode {
		exactBonus = 100.0
	}
	if c.isTemporal && !c.updatedAt.IsZero() {
		if age := now.Sub(c.updatedAt); age <= 7*24*time.Hour {
			recency = 0.15
		} else if age <= 30*24*time.Hour {
			recency = 0.08
		}
	}
	return base*coverageMult*universalAuthorityMultiplier(c, now) + exactBonus + recency
}

func universalAuthorityMultiplier(c *universalCandidate, now time.Time) float64 {
	if c.hit.Stale {
		return 0.35
	}
	switch c.hit.Kind {
	case "spec":
		return 1.35
	case "adr":
		switch c.hit.Status {
		case "accepted":
			return 1.35
		case "proposed":
			return 1.20
		case "":
			return 1.00
		default:
			return 0.35
		}
	case "c4":
		return 1.20
	case "task":
		if c.hit.Status != "closed" {
			return 1.20
		}
		if !c.updatedAt.IsZero() && now.Sub(c.updatedAt) > 30*24*time.Hour {
			return 0.65
		}
		return 0.85
	case "doc":
		if c.isActiveChange {
			return 1.20
		}
		return 1.00
	case "code":
		if c.isTestCode {
			return 0.85
		}
		return 1.00
	case "note":
		if c.hit.Status == ZoneDerived {
			return 0.65
		}
		if c.hit.Status == ZonePrivate || c.hit.Private {
			return 0.85
		}
	}
	return 1.00
}

func applyTopTenDiversity(ranked []scoredUniversalHit) []scoredUniversalHit {
	if len(ranked) <= universalTopTenCap {
		return ranked
	}
	top10 := make([]scoredUniversalHit, 0, min(10, len(ranked)))
	var deferred, tail []scoredUniversalHit
	counts := make(map[string]int, 7)
	for _, item := range ranked {
		if len(top10) < 10 {
			if !item.cand.exactCode && counts[item.cand.hit.Kind] >= universalTopTenCap {
				deferred = append(deferred, item)
				continue
			}
			top10 = append(top10, item)
			counts[item.cand.hit.Kind]++
		} else {
			tail = append(tail, item)
		}
	}
	for len(top10) < 10 && len(deferred) > 0 {
		top10, deferred = append(top10, deferred[0]), deferred[1:]
	}
	return append(append(top10, deferred...), tail...)
}

func tokenizeUniversalQuery(queryLower string) []string {
	raw := strings.FieldsFunc(queryLower, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '-' && r != '_' && r != '.'
	})
	seen, out := make(map[string]struct{}, len(raw)), make([]string, 0, len(raw))
	for _, tok := range raw {
		if tok = strings.Trim(tok, "-_."); tok != "" {
			if _, dup := seen[tok]; !dup {
				seen[tok] = struct{}{}
				out = append(out, tok)
			}
		}
	}
	return out
}

func IsUniversalNoisePath(p string) bool {
	norm := strings.TrimPrefix(path.Clean(strings.ReplaceAll(strings.TrimSpace(p), "\\", "/")), "./")
	if norm == "" || norm == "." || strings.HasPrefix(norm, "../") {
		return true
	}
	low := strings.ToLower(norm)
	for _, prefix := range []string{"web/src/api/generated/", "internal/desk/dbgen/", "web/src/lib/i18n/locales/", "internal/i18n/locales/"} {
		if strings.HasPrefix(low, prefix) {
			return true
		}
	}
	if low == "web/openapi.json" {
		return true
	}
	for seg := range strings.SplitSeq(low, "/") {
		switch seg {
		case "node_modules", "dist", "build", ".worktrees", "vendor", ".git":
			return true
		}
	}
	base := path.Base(low)
	if base == "package-lock.json" || base == "go.sum" || strings.HasPrefix(base, "bun.lock") {
		return true
	}
	for _, suffix := range []string{".lock", ".xcstrings", ".min.js", ".min.css", ".png", ".jpg", ".jpeg", ".gif", ".ico", ".pdf", ".woff", ".woff2", ".ttf", ".zip", ".gz", ".tar", ".dmg", ".exe", ".so", ".dylib", ".wasm", ".db", ".sqlite"} {
		if strings.HasSuffix(base, suffix) {
			return true
		}
	}
	return false
}

func redactUniversalHit(ctx context.Context, h *UniversalSearchHit) {
	if h.Title != "" {
		if red, _, err := security.Redact(ctx, h.Title); err != nil {
			h.Title = "[REDACTED]"
		} else {
			h.Title, _ = security.StripDangerousUnicode(red)
		}
	}
	if h.Snippet != "" {
		if red, _, err := security.Redact(ctx, h.Snippet); err != nil {
			h.Snippet = "[REDACTED]"
		} else {
			h.Snippet, _ = security.StripDangerousUnicode(red)
		}
	}
}

func clampUniversalText(s string, maxRunes int) string {
	if utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	return string([]rune(s)[:maxRunes]) + "..."
}
