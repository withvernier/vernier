package coordination

import (
	"context"
	"net/http"
	"strings"

	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/locale"
)

type promptRequestLocaleKey struct{}

// OperatorLocaleMiddleware remembers the locale supplied by the authenticated Coordinator UI.
// It must run after the middleware that authenticates the request.
func (a *Services) OperatorLocaleMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		loc := requestPromptLocale(r)
		if loc != "" {
			ctx := r.Context()
			if strings.HasPrefix(r.URL.Path, "/api/coordinator/") && r.Header.Get("X-VRN-Desk") == "1" &&
				deskkit.PrincipalFromContext(ctx).IsOperator() {
				engine := a.CoordinatorEngine()
				engine.EnsureDefaultSupervisor()
				if sup, ok := engine.ResolveSupervisor().(*DeskCoordinatorSupervisor); ok {
					sup.operatorLocale.Store(&loc)
				}
			}
			r = r.WithContext(context.WithValue(ctx, promptRequestLocaleKey{}, loc))
		}
		next.ServeHTTP(w, r)
	})
}

func requestPromptLocale(r *http.Request) string {
	if r.Header.Get("Accept-Language") == "" {
		return ""
	}
	// An environment lookup means the header did not select a supported locale.
	usedFallback := false
	loc := locale.ResolveWithLookup(r, func(string) (string, bool) {
		usedFallback = true
		return "", false
	})
	if usedFallback {
		return ""
	}
	return loc
}

func (s *DeskCoordinatorSupervisor) withOperatorLocale(ctx context.Context) context.Context {
	if loc, ok := ctx.Value(promptRequestLocaleKey{}).(string); ok {
		return locale.WithLocale(ctx, loc)
	}
	if loc := s.operatorLocale.Load(); loc != nil {
		return locale.WithLocale(ctx, *loc)
	}
	return ctx
}
