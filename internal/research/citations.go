package research

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// ErrUngroundedCitation indicates a scientific citation is not backed by cached research metadata.
var ErrUngroundedCitation = errors.New("citation grounding gate: ungrounded scientific citation")

var citationRefRe = regexp.MustCompile(`(?i)\b(?:paper(?:_id)?\s*[:=]\s*(?:(?:arxiv|openalex|doi):)?[A-Za-z0-9./_-]+|arxiv\s*:\s*(?:\d{4}\.\d{4,5}(?:v\d+)?|[a-z-]+(?:\.[A-Z]{2})?/\d{7}(?:v\d+)?)|openalex\s*:\s*W\d{3,}|doi\s*:\s*10\.\d{4,9}/[^\s,;)\]"'<>]+)`)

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
		for _, match := range citationRefRe.FindAllString(text, -1) {
			ref, ok := parseCitationMatch(match)
			if !ok {
				continue
			}
			key := strings.ToLower(ref.CanonicalID)
			if ref.DOI != "" {
				key = "doi:" + strings.ToLower(ref.DOI)
			}
			if seen[key] {
				continue
			}
			seen[key] = true
			refs = append(refs, ref)
		}
	}
	return refs
}

func parseCitationMatch(raw string) (CitationRef, bool) {
	cleaned := strings.TrimSpace(strings.TrimRight(raw, ".,;:)"))
	if cleaned == "" {
		return CitationRef{}, false
	}
	candidate := cleaned
	lower := strings.ToLower(candidate)
	switch {
	case strings.HasPrefix(lower, "paper_id"):
		if idx := strings.IndexAny(candidate, ":="); idx >= 0 {
			candidate = strings.TrimSpace(candidate[idx+1:])
		}
	case strings.HasPrefix(lower, "paper"):
		if idx := strings.IndexAny(candidate, ":="); idx >= 0 {
			candidate = strings.TrimSpace(candidate[idx+1:])
		}
	}
	// Strip spaces right after colon (e.g. "arxiv: 2401.12345").
	if idx := strings.IndexByte(candidate, ':'); idx > 0 {
		candidate = strings.TrimSpace(candidate[:idx]) + ":" + strings.TrimSpace(candidate[idx+1:])
	}
	canonical, _, upstream, err := NormalizePaperID(candidate)
	if err != nil {
		return CitationRef{Raw: cleaned, CanonicalID: strings.ToLower(candidate)}, true
	}
	ref := CitationRef{
		Raw:         cleaned,
		CanonicalID: canonical,
	}
	if strings.HasPrefix(canonical, "doi:") {
		ref.DOI = upstream
	}
	return ref, true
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
