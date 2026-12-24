package routes

import (
	"net/http"
	"strings"
)

func StripProjectAPIPrefix(path string) string {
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

// IsCoordinatorRunnerDryRunRoute reports whether path matches /api/coordinator/runners/{id}/dry-run.
func IsCoordinatorRunnerDryRunRoute(path string) bool {
	rest, ok := strings.CutPrefix(path, "/api/coordinator/runners/")
	if !ok {
		return false
	}
	id, ok := strings.CutSuffix(rest, "/dry-run")
	return ok && id != "" && !strings.Contains(id, "/")
}

func IsLongRunningWriteRoute(method, path string) bool {
	if method != http.MethodPost {
		return false
	}
	normalized := StripProjectAPIPrefix(path)
	switch normalized {
	case "/api/coordinator/chief/wake",
		"/api/coordinator/journal/digest",
		"/api/coordinator/intake",
		"/api/coordinator/intake/enqueue",
		"/api/git/merge",
		"/api/git/merge-batch",
		"/api/rag/reindex",
		"/api/rag/sync/docs":
		return true
	default:
		return isCoordinatorCardDecideRoute(normalized) || IsCoordinatorRunnerDryRunRoute(normalized)
	}
}
