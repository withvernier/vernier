package knowledge

import (
	"context"
	"math"
	"path"
	"strings"
	"time"
	"unicode/utf8"

	"vernier/internal/rag"
)

// UniversalSearchHit describes one deduplicated, authority-ranked hit across project sources.
type UniversalSearchHit struct {
	Kind       string  `json:"kind"`
	ID         string  `json:"id"`
	Code       string  `json:"code,omitempty"`
	Title      string  `json:"title"`
	Snippet    string  `json:"snippet,omitempty"`
	Path       string  `json:"path,omitempty"`
	Line       int     `json:"line,omitempty"`
	Status     string  `json:"status,omitempty"`
	Stale      bool    `json:"stale,omitempty"`
	Private    bool    `json:"private,omitempty"`
	Score      float64 `json:"score"`
	TargetKind string  `json:"target_kind"`
	TargetID   string  `json:"target_id"`
}

const universalSnippetRunes = 240

// OperatorSearch collects candidates for one authorized operator request.
// The state and zone inputs can contain private material. Never share this
// instance or its hits with document-only consumers such as MCP.
type OperatorSearch struct {
	candidates []universalCandidate
	raw, lower string
	tokens     []string
}

type universalHitOpts struct {
	extraMatch, preferredSnippet         string
	bodyLower                            string
	updatedAt                            time.Time
	isTemporal, isTestCode, activeChange bool
	extScore, minBodyScore               float64
	forceBodySnippet                     bool
}

type universalCandidate struct {
	hit                               UniversalSearchHit
	exactCode, isTemporal, isTestCode bool
	isActiveChange, hasBodySnippet    bool
	titleScore, bodyScore             float64
	tokensMatched                     int
	updatedAt                         time.Time
}

type scoredUniversalHit struct {
	cand  universalCandidate
	score float64
}

// NewOperatorSearch expects a validated, non-empty query.
func NewOperatorSearch(raw string) *OperatorSearch {
	lower := rag.FoldCyrillicYo(strings.ToLower(raw))
	return &OperatorSearch{raw: raw, lower: lower, tokens: tokenizeUniversalQuery(lower)}
}

func (uq *OperatorSearch) Query() string { return uq.raw }

// Hits merges duplicate sources before ranking and redacting the selected hits.
func (uq *OperatorSearch) Hits(ctx context.Context, limit int, now time.Time) ([]UniversalSearchHit, int) {
	return finalizeUniversalHits(ctx, uq.candidates, uq.tokens, max(limit, 0), now)
}

func (uq *OperatorSearch) addHit(hit UniversalSearchHit, body string, opts universalHitOpts) {
	base := path.Base(hit.Path)
	exactCode := (hit.Code != "" && strings.EqualFold(hit.Code, uq.lower)) ||
		(hit.Path != "" && (strings.EqualFold(base, uq.lower) || strings.EqualFold(hit.Path, uq.lower)))
	titleScore := uq.titleScore(hit.Title, hit.Code)
	bodyScore := max(uq.scoreBody(body, opts.bodyLower), opts.extScore)
	if opts.minBodyScore > 0 && bodyScore < opts.minBodyScore {
		bodyScore = opts.minBodyScore
	}
	if !exactCode && titleScore == 0 && bodyScore == 0 {
		return
	}
	snip := strings.TrimSpace(opts.preferredSnippet)
	if snip == "" {
		snip = uq.snippet(body)
	} else {
		snip = clampUniversalText(strings.Join(strings.Fields(snip), " "), universalSnippetRunes)
	}
	hit.Snippet = snip
	uq.candidates = append(uq.candidates, universalCandidate{
		hit: hit, exactCode: exactCode, titleScore: titleScore, bodyScore: bodyScore,
		tokensMatched: uq.matchedTokens(hit.Code + " " + hit.Title + " " + hit.Path + " " + opts.extraMatch + " " + body + " " + snip),
		updatedAt:     opts.updatedAt, isTemporal: opts.isTemporal, isTestCode: opts.isTestCode,
		isActiveChange: opts.activeChange, hasBodySnippet: opts.forceBodySnippet || (bodyScore > 0 && snip != ""),
	})
}

func (uq *OperatorSearch) titleScore(title, code string) float64 {
	tl, cl := rag.FoldCyrillicYo(strings.ToLower(strings.TrimSpace(title))), rag.FoldCyrillicYo(strings.ToLower(strings.TrimSpace(code)))
	if tl == "" && cl == "" {
		return 0
	}
	if tl == uq.lower || (cl != "" && cl == uq.lower) {
		return 40.0
	}
	if len(uq.lower) >= 2 && (strings.HasPrefix(tl, uq.lower) || (cl != "" && strings.HasPrefix(cl, uq.lower))) {
		return 28.0
	}
	if m := uq.matchedTokens(cl + " " + tl); len(uq.tokens) > 0 && m == len(uq.tokens) {
		return 20.0
	} else if m > 0 {
		return 10.0 * float64(m) / float64(len(uq.tokens))
	}
	return 0
}

func (uq *OperatorSearch) scoreBody(body, bodyLower string) float64 {
	if bodyLower != "" {
		return uq.bodyScoreLower(bodyLower)
	}
	return uq.bodyScore(body)
}

func (uq *OperatorSearch) bodyScore(body string) float64 {
	return uq.bodyScoreLower(strings.ToLower(strings.TrimSpace(body)))
}

func (uq *OperatorSearch) bodyScoreLower(bl string) float64 {
	bl = rag.FoldCyrillicYo(bl)
	if bl == "" {
		return 0
	}
	if strings.Contains(bl, uq.lower) {
		return 12.0
	}
	if m := uq.matchedTokensLower(bl); len(uq.tokens) > 0 && m == len(uq.tokens) {
		return 9.0
	} else if m > 0 {
		return 6.0 * float64(m) / float64(len(uq.tokens))
	}
	return 0
}

func (uq *OperatorSearch) matchedTokens(text string) int {
	if len(uq.tokens) == 0 || text == "" {
		return 0
	}
	return uq.matchedTokensLower(strings.ToLower(text))
}

func (uq *OperatorSearch) matchedTokensLower(low string) int {
	low = rag.FoldCyrillicYo(low)
	if len(uq.tokens) == 0 || low == "" {
		return 0
	}
	n := 0
	for _, tok := range uq.tokens {
		if strings.Contains(low, tok) {
			n++
		}
	}
	return n
}

func (uq *OperatorSearch) snippet(text string) string {
	clean := strings.Join(strings.Fields(text), " ")
	if clean == "" {
		return ""
	}
	low := rag.FoldCyrillicYo(strings.ToLower(clean))
	idx := strings.Index(low, uq.lower)
	if idx < 0 {
		for _, tok := range uq.tokens {
			if idx = strings.Index(low, tok); idx >= 0 {
				break
			}
		}
	}
	// A case change can alter the UTF-8 byte width of a rune. Locate the
	// match in the original text by rune count, never by the folded byte offset.
	const contextRunes = 60
	skip := utf8.RuneCountInString(low[:max(idx, 0)]) - contextRunes
	if skip <= 0 {
		return clampUniversalText(clean, universalSnippetRunes)
	}
	for range skip {
		_, size := utf8.DecodeRuneInString(clean)
		clean = clean[size:]
	}
	return "..." + clampUniversalText(clean, universalSnippetRunes-3)
}

func normalizeExternalScore(raw float64, isRRF bool) float64 {
	if raw <= 0 {
		return 0
	}
	if isRRF {
		return math.Min(15.0, math.Max(4.0, raw*250.0))
	}
	return math.Min(15.0, math.Max(4.0, raw*4.0))
}
