package coordinator

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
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

func truncateRunesWithin(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	if maxRunes <= 3 {
		return string(runes[:maxRunes])
	}
	return string(runes[:maxRunes-3]) + "..."
}

func truncatePromptUTF8Bytes(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if !utf8.ValidString(s) {
		s = strings.ToValidUTF8(s, "")
	}
	return truncateUTF8Bytes(s, maxBytes)
}

func truncateUTF8BytesWithEllipsis(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if !utf8.ValidString(s) {
		s = strings.ToValidUTF8(s, "")
	}
	if len(s) <= maxBytes {
		return s
	}
	if maxBytes <= 3 {
		return truncatePromptUTF8Bytes(s, maxBytes)
	}
	return truncatePromptUTF8Bytes(s, maxBytes-3) + "..."
}

func finalizePrompt(raw string, secretLiterals []string) string {
	rendered := redactPromptSecrets(raw, secretLiterals)
	return truncatePromptUTF8Bytes(rendered, MaxDispatchPromptBytes)
}

func formatExpectedDiffSummary(comments []DiffCommentContext, includeSHA bool) string {
	lines := make([]string, 0, len(comments))
	for _, c := range comments {
		fp := strings.TrimSpace(c.FilePath)
		body := strings.TrimSpace(c.Body)
		if fp == "" && body == "" {
			continue
		}
		anchor := fmt.Sprintf("`%s:%d`", fp, c.LineNumber)
		if includeSHA {
			if sha := strings.TrimSpace(c.CommitSHA); len(sha) >= 7 {
				anchor += fmt.Sprintf(" (`%s`)", sha[:7])
			}
		}
		lines = append(lines, fmt.Sprintf("- %s: %s", anchor, body))
	}
	return sanitizeMultiline(strings.Join(lines, "\n"))
}

func stripDiffSummarySHAs(s string) string {
	lines := strings.Split(s, "\n")
	for i, line := range lines {
		if !strings.HasPrefix(line, "- `") {
			continue
		}
		idx := strings.Index(line, "` (`")
		if idx < 0 || idx+14 > len(line) {
			continue
		}
		sha := line[idx+4 : idx+11]
		if !isHex7(sha) || line[idx+11:idx+14] != "`):" {
			continue
		}
		lines[i] = line[:idx+1] + line[idx+13:]
	}
	return strings.Join(lines, "\n")
}

func isHex7(s string) bool {
	if len(s) != 7 {
		return false
	}
	for i := 0; i < 7; i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

func isDiffCommentsAutoSummary(cleanReason string, comments []DiffCommentContext) bool {
	if cleanReason == "" || len(comments) == 0 {
		return false
	}
	withSHA := formatExpectedDiffSummary(comments, true)
	noSHA := formatExpectedDiffSummary(comments, false)
	if withSHA == "" && noSHA == "" {
		return false
	}
	if cleanReason == withSHA || cleanReason == noSHA {
		return true
	}
	normalized := stripDiffSummarySHAs(cleanReason)
	if normalized == noSHA {
		return true
	}
	if prefix, ok := strings.CutSuffix(cleanReason, "..."); ok && len(prefix) >= 16 {
		if strings.HasPrefix(withSHA, prefix) || strings.HasPrefix(noSHA, prefix) {
			return true
		}
		if normPrefix, ok := strings.CutSuffix(normalized, "..."); ok && len(normPrefix) >= 16 && strings.HasPrefix(noSHA, normPrefix) {
			return true
		}
	}
	return false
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
