package artifacts

import (
	"context"
	"fmt"
	"regexp"
	"strings"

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

// Scrubbed prepares both fields before hashing or starting a transaction.
// On failure no partially scrubbed content is returned.
func (in Input) Scrubbed(ctx context.Context) (Input, error) {
	if isText(in.MediaType) {
		text, err := scrubText(ctx, string(in.Data), in.MediaType == "application/json")
		if err != nil {
			return Input{}, err
		}
		in.Data = []byte(text)
	}
	caption, err := scrubText(ctx, in.Caption, false)
	if err != nil {
		return Input{}, err
	}
	if in.ApplyMergeLimits != nil {
		log, limitedCaption := in.ApplyMergeLimits(string(in.Data), caption)
		in.Data, caption = []byte(log), limitedCaption
	}
	in.Caption = caption
	return in, nil
}

func scrubText(ctx context.Context, raw string, isJSON bool) (string, error) {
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
