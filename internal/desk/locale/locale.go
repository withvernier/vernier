// Package locale resolves Desk request languages and renders localized messages.
package locale

import (
	"context"
	"net/http"
	"os"
	"strconv"
	"strings"

	"vernier/internal/i18n"
)

type deskLocaleCtxKey struct{}

// WithLocale stores a resolved canonical locale in ctx.
func WithLocale(ctx context.Context, loc i18n.Locale) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, deskLocaleCtxKey{}, i18n.NormalizeLocale(loc))
}

// FromContext returns the request-scoped locale if set, or resolves it from environment variables.
func FromContext(ctx context.Context) i18n.Locale {
	if ctx != nil {
		if loc, ok := ctx.Value(deskLocaleCtxKey{}).(i18n.Locale); ok && loc != "" {
			return i18n.NormalizeLocale(loc)
		}
	}
	return i18n.FromEnv()
}

// Middleware resolves Accept-Language / VRN_LANG and attaches the canonical locale to the request context.
func Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		loc := Resolve(r)
		next.ServeHTTP(w, r.WithContext(WithLocale(r.Context(), loc)))
	})
}

// Resolve resolves the active locale from the HTTP Accept-Language header,
// falling back to environment variables (VRN_LANG -> LC_ALL -> LC_MESSAGES -> LANG -> default).
func Resolve(r *http.Request) i18n.Locale {
	return ResolveWithLookup(r, os.LookupEnv)
}

func ResolveWithLookup(r *http.Request, lookup func(string) (string, bool)) i18n.Locale {
	if r != nil {
		if header := strings.TrimSpace(r.Header.Get("Accept-Language")); header != "" && acceptLanguageHasMatch(header) {
			return i18n.FromAcceptLanguage(header)
		}
	}
	return i18n.FromLookupEnv(lookup)
}

func acceptLanguageHasMatch(header string) bool {
	for part := range strings.SplitSeq(header, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		segments := strings.Split(part, ";")
		tag := strings.TrimSpace(segments[0])
		if tag == "" || tag == "*" {
			continue
		}
		if hasInvalidOrZeroQuality(segments[1:]) {
			continue
		}
		if _, ok := i18n.MatchLocale(tag); ok {
			return true
		}
	}
	return false
}

func hasInvalidOrZeroQuality(params []string) bool {
	for _, param := range params {
		k, v, ok := strings.Cut(param, "=")
		if !ok || !strings.EqualFold(strings.TrimSpace(k), "q") {
			continue
		}
		parsed, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
		if err != nil || parsed <= 0 || parsed > 1 {
			return true
		}
	}
	return false
}

// Message renders a localized Desk catalog message while leaving machine JSON fields untouched.
func Message(loc i18n.Locale, key string, args ...any) string {
	if strings.TrimSpace(loc) == "" {
		loc = i18n.FromEnv()
	}
	return i18n.T(loc, key, args...)
}

// ErrorMessage returns a localized Desk error message for a desk.error.* catalog key.
func ErrorMessage(loc i18n.Locale, key string, args ...any) string {
	return Message(loc, key, args...)
}

// StatusMessage returns a localized Desk status message for a desk.status.* catalog key.
func StatusMessage(loc i18n.Locale, key string, args ...any) string {
	return Message(loc, key, args...)
}

// NotifyTitle builds a localized desktop notification title for a Desk action.
func NotifyTitle(loc i18n.Locale, action, taskLabel, part string) string {
	switch action {
	case "ask":
		return Message(loc, "desk.notify.ask", "task", taskLabel)
	case "critical":
		if strings.TrimSpace(part) != "" {
			return Message(loc, "desk.notify.critical_part", "task", taskLabel, "part", part)
		}
		return Message(loc, "desk.notify.critical", "task", taskLabel)
	case "plan":
		return Message(loc, "desk.notify.plan", "task", taskLabel)
	case "submit":
		if strings.TrimSpace(part) != "" {
			return Message(loc, "desk.notify.submit_part", "task", taskLabel, "part", part)
		}
		return Message(loc, "desk.notify.submit", "task", taskLabel)
	case "receive":
		return Message(loc, "desk.notify.proposal")
	default:
		return ""
	}
}
