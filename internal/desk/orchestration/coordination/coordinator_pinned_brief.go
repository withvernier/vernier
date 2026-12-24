package coordination

import (
	"context"
	"crypto/sha256"
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"vernier/internal/coordinator"
	"vernier/internal/desk/knowledge"
)

// Keep the rendered core within the ADR-0054 line budget and the byte budget
// used by knowledge.PinnedBrief (approximately 1,500 tokens).
const (
	pinnedBriefMaxLines = 200
	pinnedBriefMaxBytes = 6000
)

// CoordinatorPinnedBrief is the bounded, versioned block for a stable prompt prefix.
type CoordinatorPinnedBrief struct {
	Text       string
	SHA256     string
	StaleInput bool
	Truncated  bool // At least one whole section was omitted to fit the budget.
}

// BuildCoordinatorPinnedBrief assembles the global and requested role slices,
// followed by the canonical WaveConventions text supplied by the coordinator.
// The query and context must describe the recipient. The caller supplies brief
// revisions from a server-resolved snapshot, including stale head revisions.
func BuildCoordinatorPinnedBrief(
	ctx context.Context,
	query knowledge.SharedContextQuery,
	briefs []knowledge.PinnedBrief,
	waveConventions string,
) (CoordinatorPinnedBrief, error) {
	if err := query.Validate(ctx); err != nil {
		return CoordinatorPinnedBrief{}, err
	}

	var global, scoped *knowledge.PinnedBrief
	for i := range briefs {
		brief := &briefs[i]
		if brief.Revision < 1 || !query.CanReadPinnedBriefSnapshot(ctx, *brief) ||
			(brief.Status == knowledge.SharedContextActive && strings.TrimSpace(brief.Body) == "") {
			continue
		}
		if brief.Scope == knowledge.SharedContextGlobal {
			global = latestPinnedBriefSlice(global, brief)
		} else {
			scoped = latestPinnedBriefSlice(scoped, brief)
		}
	}

	var result CoordinatorPinnedBrief
	var text strings.Builder
	var lines int
	appendSection := func(section string) {
		sectionLines := strings.Count(section, "\n") + 1
		separator := ""
		if text.Len() > 0 {
			separator = "\n\n"
			sectionLines++ // Blank line between sections.
		}
		if text.Len()+len(separator)+len(section) > pinnedBriefMaxBytes ||
			lines+sectionLines > pinnedBriefMaxLines {
			result.Truncated = true
			return
		}
		text.WriteString(separator)
		text.WriteString(section)
		lines += sectionLines
	}

	// Reserve space for invalidation markers before considering any bodies.
	selected := []*knowledge.PinnedBrief{global, scoped}
	for _, brief := range selected {
		if brief != nil && brief.Status == knowledge.SharedContextStaleInput {
			result.StaleInput = true
			appendSection(fmt.Sprintf("Pinned Brief (%s, revision %d): stale_input", brief.Scope, brief.Revision))
		}
	}
	for _, brief := range selected {
		if brief != nil && brief.Status == knowledge.SharedContextActive {
			title := fmt.Sprintf("## Pinned Brief (%s, revision %d)\n\n", brief.Scope, brief.Revision)
			appendSection(title + normalizePinnedBriefText(brief.Body))
		}
	}
	if wave := normalizePinnedBriefText(waveConventions); strings.TrimSpace(wave) != "" {
		appendSection(wave)
	}
	if text.Len() > 0 {
		result.Text = text.String()
		result.SHA256 = fmt.Sprintf("%x", sha256.Sum256([]byte(result.Text)))
	}
	return result, nil
}

func latestPinnedBriefSlice(current, candidate *knowledge.PinnedBrief) *knowledge.PinnedBrief {
	if current == nil || candidate.Revision > current.Revision {
		return candidate
	}
	if candidate.Revision == current.Revision && current.Status != knowledge.SharedContextStaleInput &&
		(candidate.Status == knowledge.SharedContextStaleInput || candidate.Body < current.Body) {
		return candidate
	}
	return current
}

func normalizePinnedBriefText(text string) string {
	text = strings.ToValidUTF8(text, "\uFFFD")
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	return strings.Trim(text, "\n")
}

var promptEnvAssignment = regexp.MustCompile(`\b[A-Za-z_][A-Za-z0-9_]*=`)

// Native resume has no WaveConventionBlock template slot. Apply prompt
// redactions to its prefix before joining it to the rendered resume body.
func prependNativeResumeBrief(brief, prompt string, secrets []string) string {
	if brief == "" {
		return prompt
	}
	brief = strings.Map(func(r rune) rune {
		if r != '\n' && r != '\t' && unicode.IsControl(r) {
			return -1
		}
		return r
	}, brief)
	for _, secret := range secrets {
		if secret = strings.TrimSpace(secret); len(secret) >= 6 {
			brief = strings.ReplaceAll(brief, secret, "[REDACTED]")
		}
	}
	lines := strings.Split(brief, "\n")
	for i, line := range lines {
		for _, loc := range promptEnvAssignment.FindAllStringIndex(line, -1) {
			if coordinator.IsForbiddenAgentEnvKey(line[loc[0] : loc[1]-1]) {
				lines[i] = line[:loc[1]] + "[REDACTED]"
				break
			}
		}
	}
	prefix := strings.TrimSpace(strings.Join(lines, "\n")) + "\n\n"
	limit := min(len(prompt), coordinator.MaxDispatchPromptBytes-len(prefix))
	for limit < len(prompt) && !utf8.RuneStart(prompt[limit]) {
		limit--
	}
	return prefix + prompt[:limit]
}
