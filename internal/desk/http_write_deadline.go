package desk

import (
	"net/http"
	"strings"
	"time"

	"vernier/internal/desk/coord"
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
		"/api/coordinator/journal/digest",
		"/api/coordinator/intake",
		"/api/coordinator/intake/enqueue",
		"/api/git/merge",
		"/api/git/merge-batch":
		return true
	default:
		return isCoordinatorCardDecideRoute(normalized)
	}
}

func (a *App) operationResponseTimeout(path string) time.Duration {
	switch stripProjectAPIPrefix(path) {
	case "/api/coordinator/chief/wake":
		return max(longRunningWriteTimeout, coord.ChiefRecoveryBudget(a.coordinatorEngine().executionConfig()))
	case "/api/coordinator/journal/digest":
		return max(longRunningWriteTimeout, a.coordinatorEngine().executionConfig().ChiefExecutionTimeout()+15*time.Second)
	case "/api/coordinator/intake", "/api/coordinator/intake/enqueue":
		return synchronousIntakeJobBudget(a.coordinatorEngine().executionConfig().IntakeExecutionTimeout()) + 15*time.Second
	case "/api/git/merge", "/api/git/merge-batch":
		return a.mergeResponseTimeout()
	default:
		return longRunningWriteTimeout
	}
}

func (a *App) mergeResponseTimeout() time.Duration {
	return max(longRunningWriteTimeout, a.mergeOperationBudget()+15*time.Second)
}

func (a *App) longRunningWriteDeadlineMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isLongRunningWriteRoute(r.Method, r.URL.Path) {
			var deadline time.Time
			if timeout := a.operationResponseTimeout(r.URL.Path); timeout > 0 {
				deadline = time.Now().Add(timeout)
			}
			_ = http.NewResponseController(w).SetWriteDeadline(deadline)
		}
		next.ServeHTTP(w, r)
	})
}
