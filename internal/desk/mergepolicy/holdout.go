package mergepolicy

import (
	"fmt"
	"slices"
	"strings"
)

const (
	// HoldoutKindHoldout marks a violation against a frozen holdout check's protected paths.
	HoldoutKindHoldout = "holdout"
	// HoldoutKindCanary marks a violation against a canary check's protected paths.
	HoldoutKindCanary = "canary"
)

// HoldoutViolation describes a diff path that attempts to modify a protected
// holdout or canary test path.
type HoldoutViolation struct {
	CheckName    string `json:"check_name"`
	Kind         string `json:"kind"`
	ViolatedPath string `json:"violated_path"`
	Pattern      string `json:"pattern"`
	Message      string `json:"message"`
}

// IsAlwaysRunCheck reports whether c must always run regardless of paths filtering.
func IsAlwaysRunCheck(c Check) bool {
	return c.Holdout || c.Canary
}

// ValidateHoldoutIntegrity reports any diffPaths that intersect ProtectedPaths of
// holdout or canary checks so A4 can fail closed against frozen test tampering.
func ValidateHoldoutIntegrity(checks []Check, diffPaths []string) []HoldoutViolation {
	files := dedupeNormalizedFiles(diffPaths)
	if len(files) == 0 {
		return nil
	}
	var violations []HoldoutViolation
	for i, c := range checks {
		violations = append(violations, validateCheckHoldoutIntegrity(checkLabel(c, i), c, files)...)
	}
	return violations
}

// ValidateNamedHoldoutIntegrity validates protected paths for a named check map
// in deterministic check-name order.
func ValidateNamedHoldoutIntegrity(checks map[string]Check, diffPaths []string) []HoldoutViolation {
	files := dedupeNormalizedFiles(diffPaths)
	return validateNamedHoldoutTargets(checks, files)
}

// ValidateNamedHoldoutPlanPaths validates declared plan paths (preserving trailing '/'
// on directory entries) against protected paths of holdout and canary checks.
func ValidateNamedHoldoutPlanPaths(checks map[string]Check, planPaths []string) []HoldoutViolation {
	targets := dedupeNormalizedPlanPaths(planPaths)
	return validateNamedHoldoutTargets(checks, targets)
}

func validateNamedHoldoutTargets(checks map[string]Check, targets []string) []HoldoutViolation {
	if len(targets) == 0 || len(checks) == 0 {
		return nil
	}
	names := make([]string, 0, len(checks))
	for name := range checks {
		names = append(names, name)
	}
	slices.Sort(names)

	var violations []HoldoutViolation
	for _, name := range names {
		violations = append(violations, validateCheckHoldoutIntegrity(name, checks[name], targets)...)
	}
	return violations
}

// SelectChecksWithHoldouts selects all checks matching diffPaths plus all holdout
// and canary checks unconditionally, without duplicates and in stable input order.
func SelectChecksWithHoldouts(checks []Check, diffPaths []string) (selected []Check, holdoutCount int) {
	if len(checks) == 0 {
		return nil, 0
	}
	selected = make([]Check, 0, len(checks))
	for _, c := range checks {
		if IsAlwaysRunCheck(c) {
			selected = append(selected, c)
			holdoutCount++
			continue
		}
		if c.MatchesPaths(diffPaths) {
			selected = append(selected, c)
		}
	}
	return selected, holdoutCount
}

func validateCheckHoldoutIntegrity(name string, c Check, files []string) []HoldoutViolation {
	if !IsAlwaysRunCheck(c) || len(c.ProtectedPaths) == 0 {
		return nil
	}
	kind := holdoutKind(c)
	var violations []HoldoutViolation
	for _, file := range files {
		for _, pattern := range c.ProtectedPaths {
			if !MatchProtectedPath(pattern, file) {
				continue
			}
			violations = append(violations, HoldoutViolation{
				CheckName:    name,
				Kind:         kind,
				ViolatedPath: file,
				Pattern:      pattern,
				Message:      fmt.Sprintf("%s check %q forbids modifying protected path %q (matched pattern %q)", kind, name, file, pattern),
			})
			break
		}
	}
	return violations
}

func holdoutKind(c Check) string {
	if c.Holdout {
		return HoldoutKindHoldout
	}
	return HoldoutKindCanary
}

func checkLabel(c Check, index int) string {
	if cmd := strings.TrimSpace(c.Command); cmd != "" {
		return cmd
	}
	return fmt.Sprintf("check[%d]", index)
}

func dedupeNormalizedPlanPaths(planPaths []string) []string {
	if len(planPaths) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(planPaths))
	out := make([]string, 0, len(planPaths))
	for _, raw := range planPaths {
		norm, _ := normalizePlanPath(raw)
		if norm == "" {
			continue
		}
		if _, dup := seen[norm]; dup {
			continue
		}
		seen[norm] = struct{}{}
		out = append(out, norm)
	}
	return out
}

func dedupeNormalizedFiles(diffPaths []string) []string {
	files := normalizeChangedFiles(diffPaths)
	if len(files) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(files))
	out := make([]string, 0, len(files))
	for _, f := range files {
		if _, dup := seen[f]; dup {
			continue
		}
		seen[f] = struct{}{}
		out = append(out, f)
	}
	return out
}
