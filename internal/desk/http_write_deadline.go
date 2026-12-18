package desk

import (
	"net/http"
	"strings"
	"time"
)

const longRunningWriteTimeout = 6 * time.Minute

func stripProjectAPIPrefix(path string) string {
	rest, ok := strings.CutPrefix(path, "/p/")
	if !ok {
		return path
	}
	idx := strings.IndexByte(rest, '/')
	if idx <= 0 {
		return path
	}
	return rest[idx:]
}

func isCoordinatorCardDecideRoute(path string) bool {
	rest, ok := strings.CutPrefix(path, "/api/coordinator/cards/")
	if !ok {
		return false
	}
	id, ok := strings.CutSuffix(rest, "/decide")
	return ok && id != "" && !strings.Contains(id, "/")
}

func isLongRunningWriteRoute(method, path string) bool {
	if method != http.MethodPost {
		return false
	}
	normalized := stripProjectAPIPrefix(path)
	switch normalized {
	case "/api/coordinator/chief/wake",
		"/api/coordinator/intake",
		"/api/coordinator/intake/enqueue",
		"/api/git/merge",
		"/api/git/merge-batch":
		return true
	default:
		return isCoordinatorCardDecideRoute(normalized)
	}
}

func extendLongRunningWriteDeadline(w http.ResponseWriter, r *http.Request) {
	if !isLongRunningWriteRoute(r.Method, r.URL.Path) {
		return
	}
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(longRunningWriteTimeout))
}

func longRunningWriteDeadlineMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		extendLongRunningWriteDeadline(w, r)
		next.ServeHTTP(w, r)
	})
}
