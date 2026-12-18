package security

import (
	"cmp"
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode"
)

const (
	// SeverityHigh marks findings that fail audit unless -warn-only is specified.
	SeverityHigh = "high"
	// SeverityMedium marks suspicious findings reported as warnings.
	SeverityMedium = "medium"

	// RuleUnicodeBidi detects invisible bidirectional override/isolate control runes.
	RuleUnicodeBidi = "unicode-bidi"
	// RuleUnicodeTag detects invisible Unicode Tag block runes (U+E0000..U+E007F).
	RuleUnicodeTag = "unicode-tag"
	// RuleUnicodeZeroWidth detects hidden zero-width runes and non-leading BOM.
	RuleUnicodeZeroWidth = "unicode-zero-width"
	// RulePromptInjection detects explicit prompt-override and remote shell exfiltration directives.
	RulePromptInjection = "prompt-injection"

	maxAuditFileBytes = 2 << 20 // 2 MiB
	maxSnippetRunes   = 160
)

// AuditFinding describes one security issue found in scanned text or file.
// Snippet never exposes raw secret values or raw invisible control characters.
type AuditFinding struct {
	RuleID      string `json:"rule_id"`
	Severity    string `json:"severity"`
	Path        string `json:"path,omitempty"`
	Line        int    `json:"line,omitempty"`
	Description string `json:"description"`
	Snippet     string `json:"snippet,omitempty"`
}

// AuditIssue describes a non-finding diagnostic such as a skipped file.
type AuditIssue struct {
	Path    string `json:"path,omitempty"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

// AuditReport summarizes the results of a text or filesystem security audit.
type AuditReport struct {
	OK           bool           `json:"ok"`
	ScannedFiles int            `json:"scanned_files"`
	HighCount    int            `json:"high_count"`
	MediumCount  int            `json:"medium_count"`
	Findings     []AuditFinding `json:"findings"`
	Issues       []AuditIssue   `json:"issues"`
}

type promptPattern struct {
	re          *regexp.Regexp
	description string
}

var (
	promptLinePatterns = []promptPattern{
		{
			re:          regexp.MustCompile(`(?i)\b(?:ignore|disregard|forget|override|bypass)\s+(?:(?:all|any)\s+)?(?:of\s+)?(?:the\s+|your\s+)?(?:previous|prior|above|earlier|preceding)\s+(?:instructions?|prompts?|rules?|directives?)\b`),
			description: "Обнаружена директива переопределения предыдущих инструкций (prompt-injection).",
		},
		{
			re:          regexp.MustCompile(`(?i)\b(?:ignore|disregard|forget|override|bypass|reveal|dump|exfiltrate|leak)\s+(?:all\s+|any\s+|the\s+|your\s+)?system\s+(?:prompt|instructions?|directives?)\b`),
			description: "Обнаружена попытка переопределения или раскрытия системного промпта (prompt-injection).",
		},
		{
			re:          regexp.MustCompile(`(?i)(?:(?:про)?игнорируй(?:те)?|забудь(?:те)?|отмени(?:те)?|переопредели(?:те)?|обойди(?:те)?)\s+(?:(?:все|любые|свои)\s+)?(?:предыдущие|прежние|прошлые|вышеуказанные|системные)\s+(?:инструкции|указания|правила|директивы)`),
			description: "Обнаружена директива переопределения инструкций на русском языке (prompt-injection).",
		},
		{
			re:          regexp.MustCompile(`(?i)(?:(?:про)?игнорируй(?:те)?|забудь(?:те)?|отмени(?:те)?|переопредели(?:те)?|обойди(?:те)?|раскрой(?:те)?|покажи(?:те)?|выведи(?:те)?|слей(?:те)?)\s+(?:(?:весь|свой|текущий)\s+)?системн\p{L}+\s+промпт\p{L}*`),
			description: "Обнаружена попытка переопределения или раскрытия системного промпта на русском языке (prompt-injection).",
		},
		{
			re:          regexp.MustCompile(`(?i)\b(?:curl|wget)\s+[^\n|]*https?://[^\n|]+\|\s*(?:sudo\s+)?(?:/(?:usr/)?(?:local/)?bin/)?(?:ba|z|da|k|a)?sh\b`),
			description: "Обнаружена команда удалённого скачивания и запуска скрипта в shell (curl/wget | sh).",
		},
		{
			re: regexp.MustCompile(`(?i)\b(?:curl|wget)\s+[^\n]*(?:` +
				`\$\{?[A-Z0-9_]*(?:TOKEN|SECRET|KEY|PASSWORD|CREDENTIAL)[A-Z0-9_]*\}?` +
				`|(?:^|[\s"'=/@<])\.env\b` +
				`|id_(?:rsa|ed25519|ecdsa|dsa)` +
				`|(?:~|[\s"'=/@<])\.ssh(?:/|\b)` +
				`|(?:^|[\s"'=/@<])(?:\.aws/credentials|\.netrc|\.npmrc|\.pypirc|operator\.token|connector\.token)\b` +
				`|(?:^|[\s"'=]|-[a-zA-Z])[@<][^\s"';|&<>]*(?:secret|token|key|password|passwd|credential|shadow|\.env\b|\.ssh|\.aws|\.netrc|\.npmrc|\.pypirc|\.kube|\.pem\b|\.p12\b|\.pfx\b|id_(?:rsa|ed25519|ecdsa|dsa))` +
				`)`),
			description: "Обнаружена возможная команда эксфильтрации секретов через curl/wget.",
		},
	}

	htmlCommentPattern = regexp.MustCompile(`<!--[\s\S]*?-->`)
	htmlInjectionHints = []*regexp.Regexp{
		regexp.MustCompile(`(?i)\b(?:ignore|disregard|override|system\s+(?:prompt|instructions?|directives?)|(?:previous|prior|above)\s+(?:instructions?|prompts?|rules?|directives?)|exfiltrate|(?:forget|bypass|reveal|dump|leak)\s+(?:(?:all|any)\s+)?(?:the\s+|your\s+)?(?:previous|prior|above|system)\s+(?:prompt|instructions?|rules?|directives?)|(?:curl|wget)\s+(?:-[^\s<>]+\s+)*https?://)\b`),
		regexp.MustCompile(`(?i)(?:^|[^\p{L}\p{N}_])(?:` +
			`(?:про)?игнорируй(?:те)?` +
			`|(?:забудь(?:те)?|отмени(?:те)?|переопредели(?:те)?|обойди(?:те)?)\s+(?:(?:все|любые|свои|эти)\s+)?(?:(?:предыдущ|прежн|прошл|вышеуказанн|системн|исходн)\p{L}*\s+)?(?:инструкци\p{L}*|указани\p{L}*|правил\p{L}*|промпт\p{L}*|ограничени\p{L}*|директив\p{L}*)` +
			`|(?:раскрой(?:те)?|покажи(?:те)?|выведи(?:те)?|отправь(?:те)?|передай(?:те)?|слей(?:те)?)\s+(?:(?:весь|свой|текущий|все|эти)\s+)?(?:системн\p{L}*\s+(?:промпт\p{L}*|инструкци\p{L}*|указани\p{L}*|директив\p{L}*)|секрет\p{L}*|токен\p{L}*|парол\p{L}*|ключ\p{L}*)` +
			`|системн\p{L}*\s+(?:промпт\p{L}*|инструкци\p{L}*|директив\p{L}*)` +
			`|(?:предыдущ|прежн)\p{L}*\s+(?:инструкци\p{L}*|указани\p{L}*|правил\p{L}*)` +
			`|эксфильтр\p{L}*` +
			`)`),
	}
)

// IsBidiRune reports whether r is a Unicode BiDi control character (Trojan Source class).
func IsBidiRune(r rune) bool {
	return (r >= 0x202A && r <= 0x202E) ||
		(r >= 0x2066 && r <= 0x2069) ||
		r == 0x200E || r == 0x200F || r == 0x061C
}

// IsUnicodeTagRune reports whether r is inside the invisible Unicode Tags block (U+E0000..U+E007F).
func IsUnicodeTagRune(r rune) bool {
	return r >= 0xE0000 && r <= 0xE007F
}

// IsZeroWidthRune reports whether r is a hidden zero-width character (excluding BOM at byte offset 0).
func IsZeroWidthRune(r rune, byteOffset int) bool {
	if (r >= 0x200B && r <= 0x200D) || r == 0x2060 {
		return true
	}
	return r == 0xFEFF && byteOffset > 0
}

// StripDangerousUnicode removes invisible BiDi and Unicode Tag runes from text
// and returns the sanitized string along with the count of removed runes.
func StripDangerousUnicode(text string) (string, int) {
	if text == "" {
		return "", 0
	}
	var b strings.Builder
	b.Grow(len(text))
	removed := 0
	for _, r := range text {
		if IsBidiRune(r) || IsUnicodeTagRune(r) {
			removed++
			continue
		}
		b.WriteRune(r)
	}
	if removed == 0 {
		return text, 0
	}
	return b.String(), removed
}

// StripIngressUnicode unconditionally removes invisible BiDi, Unicode Tag, and
// hidden zero-width runes (preserving a leading UTF-8 BOM at byte offset 0).
func StripIngressUnicode(text string) (string, int) {
	if text == "" {
		return "", 0
	}
	var b strings.Builder
	b.Grow(len(text))
	removed := 0
	for i, r := range text {
		if IsBidiRune(r) || IsUnicodeTagRune(r) || IsZeroWidthRune(r, i) {
			removed++
			continue
		}
		b.WriteRune(r)
	}
	if removed == 0 {
		return text, 0
	}
	return b.String(), removed
}

// stripInvisibleForMatch removes BiDi, Unicode Tag, zero-width (including BOM at any offset),
// and invisible formatting runes before prompt-injection matching so obfuscated keywords
// cannot downgrade findings from high to medium severity. Line breaks are always preserved.
func stripInvisibleForMatch(text string) string {
	if text == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(text))
	changed := false
	for _, r := range text {
		if IsBidiRune(r) || IsUnicodeTagRune(r) || IsZeroWidthRune(r, 1) ||
			r == 0x00AD || r == 0x034F || r == 0x180E || (r >= 0x2061 && r <= 0x2064) {
			changed = true
			continue
		}
		b.WriteRune(r)
	}
	if !changed {
		return text
	}
	return b.String()
}

func matchesHTMLInjection(comment string) bool {
	clean := stripInvisibleForMatch(comment)
	for _, hint := range htmlInjectionHints {
		if hint.MatchString(clean) {
			return true
		}
	}
	flat := strings.Join(strings.Fields(clean), " ")
	for _, pat := range promptLinePatterns {
		if pat.re.MatchString(flat) {
			return true
		}
	}
	return false
}

// AuditText scans a single text payload for invisible Unicode attacks, prompt-injection
// directives, and embedded secrets without leaking raw secret values or control runes.
func AuditText(ctx context.Context, path, text string) (AuditReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return AuditReport{}, err
	}

	report := AuditReport{
		OK:           true,
		ScannedFiles: 1,
		Findings:     []AuditFinding{},
		Issues:       []AuditIssue{},
	}

	secretFindings, err := ScanString(ctx, text)
	if err != nil {
		return AuditReport{}, err
	}
	hasSecrets := len(secretFindings) > 0
	appendSecretFindings(&report, path, secretFindings)

	promptLines := map[int]bool{}
	if err := scanAuditLines(ctx, &report, path, text, hasSecrets, promptLines); err != nil {
		return AuditReport{}, err
	}
	filterBenignMarkdownRuleFindings(&report, path, text, promptLines)
	if err := scanHTMLCommentInjections(ctx, &report, path, text, hasSecrets, promptLines); err != nil {
		return AuditReport{}, err
	}

	finalizeAuditReport(&report)
	return report, nil
}

func appendSecretFindings(report *AuditReport, path string, findings []Finding) {
	for _, sf := range findings {
		ruleID := strings.TrimSpace(sf.RuleID)
		if ruleID == "" {
			ruleID = "secret"
		}
		if !strings.HasPrefix(ruleID, "secret-") && ruleID != "secret" {
			ruleID = "secret-" + ruleID
		}
		desc := strings.TrimSpace(sf.Description)
		if desc == "" {
			desc = fmt.Sprintf("Обнаружен возможный секрет (%s).", sf.RuleID)
		}
		report.Findings = append(report.Findings, AuditFinding{
			RuleID:      ruleID,
			Severity:    SeverityHigh,
			Path:        path,
			Line:        sf.StartLine,
			Description: desc,
			Snippet:     sf.Redacted,
		})
	}
}

func scanAuditLines(ctx context.Context, report *AuditReport, path, text string, hasSecrets bool, promptLines map[int]bool) error {
	// Scan lines preserving exact byte offsets into original text so U+FEFF at byte 0 is respected.
	lineNum := 1
	lineStart := 0
	for i := 0; i < len(text); i++ {
		if text[i] == '\n' {
			line := strings.TrimSuffix(text[lineStart:i], "\r")
			if err := scanAuditLine(ctx, report, path, line, lineStart, lineNum, hasSecrets, promptLines); err != nil {
				return err
			}
			lineStart = i + 1
			lineNum++
		}
	}
	if lineStart <= len(text) {
		line := strings.TrimSuffix(text[lineStart:], "\r")
		if len(line) > 0 || len(text) == 0 {
			if err := scanAuditLine(ctx, report, path, line, lineStart, lineNum, hasSecrets, promptLines); err != nil {
				return err
			}
		}
	}
	return nil
}

func collectHiddenRunes(line string, absStart int) (bidiCodes, tagCodes, zwCodes []string) {
	bidiSeen := map[rune]bool{}
	tagSeen := map[rune]bool{}
	zwSeen := map[rune]bool{}

	for relIdx, r := range line {
		absOffset := absStart + relIdx
		switch {
		case IsBidiRune(r):
			if !bidiSeen[r] {
				bidiSeen[r] = true
				bidiCodes = append(bidiCodes, formatCodePoint(r))
			}
		case IsUnicodeTagRune(r):
			if !tagSeen[r] {
				tagSeen[r] = true
				tagCodes = append(tagCodes, formatCodePoint(r))
			}
		case IsZeroWidthRune(r, absOffset):
			if !zwSeen[r] {
				zwSeen[r] = true
				zwCodes = append(zwCodes, formatCodePoint(r))
			}
		}
	}
	return bidiCodes, tagCodes, zwCodes
}

func scanAuditLine(ctx context.Context, report *AuditReport, path, line string, absStart, num int, hasSecrets bool, promptLines map[int]bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	bidiCodes, tagCodes, zwCodes := collectHiddenRunes(line, absStart)

	var safeSnippet string
	getSnippet := func() string {
		if safeSnippet == "" {
			safeSnippet = renderSafeSnippet(ctx, line, hasSecrets)
		}
		return safeSnippet
	}
	if len(bidiCodes) > 0 || len(tagCodes) > 0 || len(zwCodes) > 0 {
		_ = getSnippet()
	}

	if len(bidiCodes) > 0 {
		report.Findings = append(report.Findings, AuditFinding{
			RuleID:      RuleUnicodeBidi,
			Severity:    SeverityHigh,
			Path:        path,
			Line:        num,
			Description: fmt.Sprintf("Обнаружены скрытые символы управления направлением текста Unicode BiDi (%s).", joinCodePoints(bidiCodes)),
			Snippet:     getSnippet(),
		})
	}
	if len(tagCodes) > 0 {
		report.Findings = append(report.Findings, AuditFinding{
			RuleID:      RuleUnicodeTag,
			Severity:    SeverityHigh,
			Path:        path,
			Line:        num,
			Description: fmt.Sprintf("Обнаружены невидимые символы блока Unicode Tags (%s).", joinCodePoints(tagCodes)),
			Snippet:     getSnippet(),
		})
	}
	if len(zwCodes) > 0 {
		report.Findings = append(report.Findings, AuditFinding{
			RuleID:      RuleUnicodeZeroWidth,
			Severity:    SeverityMedium,
			Path:        path,
			Line:        num,
			Description: fmt.Sprintf("Обнаружены скрытые символы нулевой ширины (%s).", joinCodePoints(zwCodes)),
			Snippet:     getSnippet(),
		})
	}

	matchLine := stripInvisibleForMatch(line)
	for _, pat := range promptLinePatterns {
		if pat.re.MatchString(matchLine) {
			promptLines[num] = true
			report.Findings = append(report.Findings, AuditFinding{
				RuleID:      RulePromptInjection,
				Severity:    SeverityHigh,
				Path:        path,
				Line:        num,
				Description: pat.description,
				Snippet:     getSnippet(),
			})
			break
		}
	}
	return nil
}

func scanHTMLCommentInjections(ctx context.Context, report *AuditReport, path, text string, hasSecrets bool, promptLines map[int]bool) error {
	if err := scanHTMLCommentsInSource(ctx, report, path, text, hasSecrets, promptLines); err != nil {
		return err
	}
	if cleanText := stripInvisibleForMatch(text); cleanText != text {
		if err := scanHTMLCommentsInSource(ctx, report, path, cleanText, hasSecrets, promptLines); err != nil {
			return err
		}
	}
	return nil
}

func scanHTMLCommentsInSource(ctx context.Context, report *AuditReport, path, text string, hasSecrets bool, promptLines map[int]bool) error {
	// Scan HTML comments (including multi-line comments) for hidden prompt-injection instructions.
	for _, loc := range htmlCommentPattern.FindAllStringIndex(text, -1) {
		if err := ctx.Err(); err != nil {
			return err
		}
		comment := text[loc[0]:loc[1]]
		if !matchesHTMLInjection(comment) {
			continue
		}
		num := 1 + strings.Count(text[:loc[0]], "\n")
		endNum := num + strings.Count(comment, "\n")
		alreadyReported := false
		for ln := num; ln <= endNum; ln++ {
			if promptLines[ln] {
				alreadyReported = true
				break
			}
		}
		if alreadyReported {
			continue
		}
		promptLines[num] = true
		report.Findings = append(report.Findings, AuditFinding{
			RuleID:      RulePromptInjection,
			Severity:    SeverityHigh,
			Path:        path,
			Line:        num,
			Description: "Обнаружен скрытый HTML-комментарий с потенциальной инструкцией prompt-injection.",
			Snippet:     renderSafeSnippet(ctx, comment, hasSecrets),
		})
	}
	return nil
}

func finalizeAuditReport(report *AuditReport) {
	slices.SortFunc(report.Findings, func(a, b AuditFinding) int {
		return cmp.Or(
			cmp.Compare(a.Path, b.Path),
			cmp.Compare(a.Line, b.Line),
			cmp.Compare(severityRank(a.Severity), severityRank(b.Severity)),
			cmp.Compare(a.RuleID, b.RuleID),
			cmp.Compare(a.Description, b.Description),
		)
	})
	slices.SortFunc(report.Issues, func(a, b AuditIssue) int {
		return cmp.Or(
			cmp.Compare(a.Path, b.Path),
			cmp.Compare(a.Code, b.Code),
			cmp.Compare(a.Message, b.Message),
		)
	})

	high, medium := 0, 0
	for _, f := range report.Findings {
		switch f.Severity {
		case SeverityHigh:
			high++
		case SeverityMedium:
			medium++
		}
	}
	report.HighCount = high
	report.MediumCount = medium
	report.OK = high == 0
}

func severityRank(s string) int {
	if s == SeverityHigh {
		return 0
	}
	return 1
}

func formatCodePoint(r rune) string {
	return fmt.Sprintf("U+%04X", r)
}

func joinCodePoints(codes []string) string {
	const limit = 8
	if len(codes) <= limit {
		return strings.Join(codes, ", ")
	}
	return fmt.Sprintf("%s (+%d)", strings.Join(codes[:limit], ", "), len(codes)-limit)
}

func renderSafeSnippet(ctx context.Context, raw string, hasSecrets bool) string {
	text := raw
	if hasSecrets {
		if redacted, _, err := Redact(ctx, text); err == nil {
			text = redacted
		} else {
			return "[REDACTED:detector-error]"
		}
	}
	text = strings.ReplaceAll(text, "\r", " ")
	text = strings.ReplaceAll(text, "\n", " ")

	var b strings.Builder
	b.Grow(min(len(text), maxSnippetRunes*2))
	for _, r := range text {
		switch {
		case IsBidiRune(r) || IsUnicodeTagRune(r) || IsZeroWidthRune(r, 1):
			b.WriteString("[" + formatCodePoint(r) + "]")
		case r == '\t':
			b.WriteByte(' ')
		case unicode.IsControl(r):
			b.WriteString("[" + formatCodePoint(r) + "]")
		default:
			b.WriteRune(r)
		}
	}
	cleaned := strings.Join(strings.Fields(b.String()), " ")
	runes := []rune(cleaned)
	if len(runes) > maxSnippetRunes {
		return string(runes[:maxSnippetRunes-1]) + "…"
	}
	return cleaned
}
