package coordinator

import (
	"strings"
	"unicode"
)

func sanitizeSlice(items []string) []string {
	out := make([]string, 0, len(items))
	for _, item := range items {
		if clean := sanitizeInline(item); clean != "" {
			out = append(out, clean)
		}
	}
	return out
}

func truncateRunes(s string, maxRunes int) string {
	if runes := []rune(s); maxRunes > 0 && len(runes) > maxRunes {
		return string(runes[:maxRunes]) + "..."
	}
	return s
}

func finalizePrompt(raw string, secretLiterals []string) string {
	rendered := redactPromptSecrets(raw, secretLiterals)
	if len(rendered) > MaxDispatchPromptBytes {
		rendered = rendered[:MaxDispatchPromptBytes]
	}
	return rendered
}

func sanitizeInline(s string) string { return sanitizePromptText(s, false) }

func sanitizeMultiline(s string) string { return sanitizePromptText(s, true) }

func sanitizePromptText(s string, multiline bool) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range strings.TrimSpace(s) {
		switch {
		case r == '\r':
			if !multiline {
				b.WriteByte(' ')
			}
		case r == '\n' || r == '\t':
			if multiline {
				b.WriteRune(r)
			} else {
				b.WriteByte(' ')
			}
		case r != 0 && !unicode.IsControl(r):
			b.WriteRune(r)
		}
	}
	return strings.TrimSpace(b.String())
}

func redactPromptSecrets(text string, secretLiterals []string) string {
	out := text
	for _, secret := range secretLiterals {
		s := strings.TrimSpace(secret)
		if len(s) >= 6 {
			out = strings.ReplaceAll(out, s, "[REDACTED]")
		}
	}
	// Strip any inline KEY=VALUE assignment for forbidden operator/connector env vars.
	lines := strings.Split(out, "\n")
	for i, line := range lines {
		for key := range alwaysStrippedEnvKeys {
			if idx := strings.Index(line, key+"="); idx >= 0 {
				lines[i] = line[:idx] + key + "=[REDACTED]"
				line = lines[i]
			}
		}
	}
	return strings.Join(lines, "\n")
}
