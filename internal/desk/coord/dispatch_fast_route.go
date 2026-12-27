package coord

import (
	"os"
	"path"
	"strings"

	"vernier/internal/coordinator"
	"vernier/internal/schedule"
)

// FastRouteEnvKey controls automatic routing of small, low-risk dispatches to a fast runner profile.
// Enabled by default; set to "0", "false", or "off" to disable.
const FastRouteEnvKey = "VRN_COORDINATOR_FAST_ROUTE"

const (
	fastRouteMinPaths = 1
	fastRouteMaxPaths = 3
)

var fastRouteRiskyExactFiles = []string{
	"go.mod",
	"go.sum",
	"sqlc.yaml",
	"hooks.json",
	"policy.yaml",
	"architecture.yaml",
	"makefile",
}

var fastRouteRiskyDirSegments = []string{
	"/migrations/",
	"/schema/",
	"/security/",
	"/auth/",
	"/hooks/",
	"/transaction/",
}

func fastRouteEnabled(lookupEnv func(string) (string, bool)) bool {
	if lookupEnv == nil {
		lookupEnv = os.LookupEnv
	}
	raw, ok := lookupEnv(FastRouteEnvKey)
	if !ok {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "0", "false", "off":
		return false
	default:
		return true
	}
}

// IsSmallLowRiskDispatchPart reports whether a schedule part is a small, bounded, low-risk
// implementation part (1-3 exact non-risky files) eligible for automatic fast-profile routing.
func IsSmallLowRiskDispatchPart(part schedule.Part) bool {
	if coordinator.IsPlanDispatch(part.Part) {
		return false
	}
	if len(part.Paths) < fastRouteMinPaths || len(part.Paths) > fastRouteMaxPaths {
		return false
	}
	for _, raw := range part.Paths {
		if isRiskyFastRoutePath(raw) {
			return false
		}
	}
	return true
}

func isRiskyFastRoutePath(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return true
	}
	norm := strings.ReplaceAll(trimmed, "\\", "/")
	if strings.HasSuffix(norm, "/") || norm == "." || norm == ".." {
		return true
	}
	lower := strings.ToLower(norm)
	if strings.HasSuffix(lower, ".sql") {
		return true
	}
	base := path.Base(lower)
	for _, risky := range fastRouteRiskyExactFiles {
		if base == risky {
			return true
		}
	}
	wrapped := "/" + strings.TrimPrefix(lower, "/")
	for _, seg := range fastRouteRiskyDirSegments {
		if strings.Contains(wrapped, seg) {
			return true
		}
	}
	return false
}

// SelectFastDispatchProfile switches eligible small, low-risk parts to a faster runner profile
// within the same provider family when enabled and available; otherwise it preserves the current profile.
func SelectFastDispatchProfile(
	cfg coordinator.RunnersConfig,
	currentID string,
	currentProfile coordinator.RunnerProfile,
	hasCurrent bool,
	part schedule.Part,
	lookPath func(string) (string, error),
	lookupEnv func(string) (string, bool),
) (string, coordinator.RunnerProfile, bool) {
	if !hasCurrent || !fastRouteEnabled(lookupEnv) || !IsSmallLowRiskDispatchPart(part) {
		return currentID, currentProfile, hasCurrent
	}
	fastID, fastProfile, ok := coordinator.ResolveFastChatProfile(cfg, currentID, lookPath)
	if !ok || strings.TrimSpace(fastID) == "" || fastID == currentID {
		return currentID, currentProfile, hasCurrent
	}
	if strings.TrimSpace(fastProfile.Binary) == "" {
		return currentID, currentProfile, hasCurrent
	}
	if lookPath != nil {
		if _, err := lookPath(fastProfile.Binary); err != nil {
			return currentID, currentProfile, hasCurrent
		}
	}
	return fastID, fastProfile, true
}
