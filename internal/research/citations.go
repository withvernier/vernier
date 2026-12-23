package research

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// ErrUngroundedCitation indicates a scientific citation is not backed by cached research metadata.
var ErrUngroundedCitation = errors.New("citation grounding gate: ungrounded scientific citation")

var (
	citationPrefixRe = regexp.MustCompile(`(?i)(?:paper(?:_id)?[\t \p{Zs}]*[:=]|(?:arxiv|openalex|doi)[\t \p{Zs}]*:)`)
	nestedSchemeRe   = regexp.MustCompile(`(?i)^(?:arxiv|openalex|doi)[\t \p{Zs}]*:`)
)

// CitationRef represents one normalized scientific citation extracted from text.
type CitationRef struct {
	Raw         string
	CanonicalID string
	DOI         string
}

// ExtractCitations finds all scientific citations (arxiv:ID, doi:DOI, openalex:W..., paper:ID)
// across the given text blocks and normalizes them deterministically.
func ExtractCitations(texts ...string) []CitationRef {
	seen := map[string]bool{}
	var refs []CitationRef
	for _, text := range texts {
		refs = extractCitationsFromText(text, seen, refs)
	}
	return refs
}

func extractCitationsFromText(text string, seen map[string]bool, refs []CitationRef) []CitationRef {
	for pos := 0; pos < len(text); {
		loc := citationPrefixRe.FindStringIndex(text[pos:])
		if loc == nil {
			break
		}
		matchStart := pos + loc[0]
		prefixEnd := pos + loc[1]
		if !hasLeadingCitationBoundary(text, matchStart) {
			pos = prefixEnd
			continue
		}
		ref, end, ok := parseCitationAt(text, matchStart, prefixEnd)
		if !ok {
			pos = prefixEnd
			continue
		}
		key := citationDedupKey(ref)
		if !seen[key] {
			seen[key] = true
			refs = append(refs, ref)
		}
		pos = end
	}
	return refs
}

func parseCitationAt(text string, matchStart, prefixEnd int) (CitationRef, int, bool) {
	prefix := strings.ToLower(strings.TrimSpace(text[matchStart:prefixEnd]))
	scheme := prefixScheme(prefix)
	bodyStart := skipHorizontalSpaces(text, prefixEnd)
	if bodyStart >= len(text) {
		return CitationRef{}, prefixEnd, false
	}

	if scheme == "" {
		if loc := nestedSchemeRe.FindStringIndex(text[bodyStart:]); loc != nil {
			nested := strings.ToLower(text[bodyStart : bodyStart+loc[1]])
			scheme = prefixScheme(nested)
			bodyStart = skipHorizontalSpaces(text, bodyStart+loc[1])
			if bodyStart >= len(text) {
				return CitationRef{}, prefixEnd, false
			}
		}
	}

	tokenEnd := scanCitationTokenEnd(text, bodyStart)
	tokenEnd = trimTrailingCitationMarkup(text, matchStart, bodyStart, tokenEnd)
	if tokenEnd <= bodyStart {
		return CitationRef{}, prefixEnd, false
	}

	token := text[bodyStart:tokenEnd]
	candidate := token
	if scheme != "" {
		candidate = scheme + ":" + token
	}

	canonical, _, upstream, err := NormalizePaperID(candidate)
	if err != nil {
		return CitationRef{}, prefixEnd, false
	}
	ref := CitationRef{
		Raw:         strings.TrimSpace(text[matchStart:tokenEnd]),
		CanonicalID: canonical,
	}
	if strings.HasPrefix(canonical, "doi:") {
		ref.DOI = upstream
	}
	return ref, tokenEnd, true
}

func citationDedupKey(ref CitationRef) string {
	if ref.DOI != "" {
		return "doi:" + strings.ToLower(ref.DOI)
	}
	return strings.ToLower(ref.CanonicalID)
}

func hasLeadingCitationBoundary(text string, start int) bool {
	if start <= 0 {
		return true
	}
	i := start
	for i > 0 {
		prev, size := utf8.DecodeLastRuneInString(text[:i])
		if prev == '_' {
			i -= size
			continue
		}
		return !unicode.IsLetter(prev) && !unicode.IsDigit(prev)
	}
	return true
}

func prefixScheme(lowerPrefix string) string {
	switch {
	case strings.HasPrefix(lowerPrefix, "arxiv"):
		return "arxiv"
	case strings.HasPrefix(lowerPrefix, "openalex"):
		return "openalex"
	case strings.HasPrefix(lowerPrefix, "doi"):
		return "doi"
	default:
		return ""
	}
}

func skipHorizontalSpaces(text string, start int) int {
	i := start
	for i < len(text) {
		r, size := utf8.DecodeRuneInString(text[i:])
		if !isHorizontalSpace(r) {
			break
		}
		i += size
	}
	return i
}

func isHorizontalSpace(r rune) bool {
	return r == ' ' || r == '\t' || unicode.Is(unicode.Zs, r)
}

func scanCitationTokenEnd(text string, start int) int {
	parenDepth := 0
	i := start
	for i < len(text) {
		r, size := utf8.DecodeRuneInString(text[i:])
		if r == '(' {
			parenDepth++
			i += size
			continue
		}
		if r == ')' {
			if parenDepth == 0 {
				break
			}
			parenDepth--
			i += size
			continue
		}
		if isCitationStopRune(r) {
			break
		}
		i += size
	}
	return i
}

func trimTrailingCitationMarkup(text string, matchStart, bodyStart, end int) int {
	leadingUnderscores := countTrailingRunes(text[:matchStart], '_')
	trimmedUnderscores := 0
	for end > bodyStart {
		r, size := utf8.DecodeLastRuneInString(text[:end])
		if isTrailingCitationPunct(r) {
			end -= size
			continue
		}
		if r == '_' && trimmedUnderscores < leadingUnderscores {
			end -= size
			trimmedUnderscores++
			continue
		}
		break
	}
	return end
}

func countTrailingRunes(s string, target rune) int {
	count := 0
	for len(s) > 0 {
		r, size := utf8.DecodeLastRuneInString(s)
		if r != target {
			break
		}
		count++
		s = s[:len(s)-size]
	}
	return count
}

func isTrailingCitationPunct(r rune) bool {
	switch r {
	case '.', ',', ';', ':', '!', '?', '*', '~':
		return true
	default:
		return false
	}
}

func isCitationStopRune(r rune) bool {
	if unicode.IsSpace(r) {
		return true
	}
	switch r {
	case ',', ';', '"', '\'', '`', '<', '>', '[', ']', '{', '}',
		'\u200b', '\u200c', '\u200d', '\ufeff',
		'\u2014', '\u2026', '\u3001', '\u3002', '\uff0c', '\uff1a', '\uff1b':
		return true
	}
	return unicode.Is(unicode.Pi, r) ||
		unicode.Is(unicode.Pf, r) ||
		unicode.Is(unicode.Ps, r) ||
		unicode.Is(unicode.Pe, r)
}

// CheckCitations enforces the Citation Grounding Gate: every scientific citation found
// in texts must be verified by lookup (backed by local research_paper_cache).
// Lookup failures fail closed.
func CheckCitations(ctx context.Context, texts []string, lookup func(ctx context.Context, ref CitationRef) (bool, error)) error {
	refs := ExtractCitations(texts...)
	if len(refs) == 0 {
		return nil
	}
	if lookup == nil {
		return fmt.Errorf("%w: citation lookup store is unavailable", ErrUngroundedCitation)
	}
	var missing []string
	for _, ref := range refs {
		ok, err := lookup(ctx, ref)
		if err != nil {
			return fmt.Errorf("%w: failed to verify %q: %v", ErrUngroundedCitation, ref.Raw, err)
		}
		if !ok {
			missing = append(missing, ref.Raw)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("%w: %s (retrieve via `vrn agent research` first)", ErrUngroundedCitation, strings.Join(missing, ", "))
	}
	return nil
}
