package desk

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"vernier/internal/desk/mergediag"
	"vernier/internal/security"
)

var (
	artifactScrubJSONSecretRe = regexp.MustCompile(`(?i)("(?:[a-z0-9_-]*(?:password|passwd|secret|api_?key|access_token|refresh_token|client_secret|auth_token|private_key|token)|cookie|set-cookie|authorization)"\s*:\s*")([^"\\]*(?:\\.[^"\\]*)*)(")`)
	artifactScrubHeaderRe     = regexp.MustCompile(`(?im)^(\s*(?:authorization|cookie|set-cookie|x-api-key|x-auth-token|x-vrn-token)\s*:\s*)([^\r\n]+)$`)
	artifactScrubBearerRe     = regexp.MustCompile(`(?i)\b(Bearer\s+)([A-Za-z0-9._~+/=-]{8,})`)
	artifactScrubKVSecretRe   = regexp.MustCompile(`(?i)\b([A-Za-z0-9_]*(?:password|passwd|secret|api_?key|access_token|refresh_token|client_secret|auth_token|private_key|token)\s*=\s*)([^\s&"'` + "`" + `;,}\]]+)`)
	artifactScrubKnownTokenRe = regexp.MustCompile(`\b(?:gh[pousr]_[A-Za-z0-9_]{20,}|github_pat_[A-Za-z0-9_]{20,}|AKIA[0-9A-Z]{16}|sk-[A-Za-z0-9_-]{20,})\b`)
	artifactScrubURLCredsRe   = regexp.MustCompile(`([a-zA-Z][a-zA-Z0-9+.-]*://)([^/\s:@]+:[^/\s@]+@)`)
	artifactScrubEmailRe      = regexp.MustCompile(`\b[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}\b`)
)

// scrubbed prepares both fields before hashing or starting a transaction.
// On failure no partially scrubbed content is returned.
func (in validatedArtifactInput) scrubbed(ctx context.Context) (validatedArtifactInput, error) {
	if isAllowedArtifactTextMIME(in.mediaType) {
		text, err := scrubArtifactText(ctx, string(in.data), in.mediaType == "application/json")
		if err != nil {
			return validatedArtifactInput{}, err
		}
		if in.mergeLog {
			text = mergediag.LimitLog(text)
		}
		in.data = []byte(text)
	}
	caption, err := scrubArtifactText(ctx, in.caption, false)
	if err != nil {
		return validatedArtifactInput{}, err
	}
	if in.mergeLog {
		caption = mergediag.SingleLine(caption, reviewArtifactMaxCaptionRunes)
	}
	in.caption = caption
	return in, nil
}

func scrubArtifactText(ctx context.Context, raw string, isJSON bool) (string, error) {
	if strings.TrimSpace(raw) == "" {
		return raw, nil
	}
	out, _, err := security.Redact(ctx, raw)
	if err != nil {
		return "", fmt.Errorf("ошибка IFC-очистки артефакта: %w", err)
	}
	out = artifactScrubJSONSecretRe.ReplaceAllStringFunc(out, func(match string) string {
		parts := artifactScrubJSONSecretRe.FindStringSubmatch(match)
		if len(parts) != 4 || strings.HasPrefix(parts[2], "[REDACTED:") {
			return match
		}
		return parts[1] + "[REDACTED:secret]" + parts[3]
	})
	if !isJSON {
		out = artifactScrubHeaderRe.ReplaceAllStringFunc(out, func(match string) string {
			parts := artifactScrubHeaderRe.FindStringSubmatch(match)
			if len(parts) != 3 || strings.HasPrefix(strings.TrimSpace(parts[2]), "[REDACTED:") {
				return match
			}
			return parts[1] + "[REDACTED:header]"
		})
		out = artifactScrubKVSecretRe.ReplaceAllStringFunc(out, func(match string) string {
			parts := artifactScrubKVSecretRe.FindStringSubmatch(match)
			if len(parts) != 3 || strings.HasPrefix(parts[2], "[REDACTED:") {
				return match
			}
			return parts[1] + "[REDACTED:secret]"
		})
	}
	out = artifactScrubKnownTokenRe.ReplaceAllString(out, "[REDACTED:token]")
	out = artifactScrubBearerRe.ReplaceAllString(out, "${1}[REDACTED:bearer]")
	out = artifactScrubURLCredsRe.ReplaceAllString(out, "${1}[REDACTED:credentials]@")
	return artifactScrubEmailRe.ReplaceAllString(out, "[REDACTED:email]"), nil
}
