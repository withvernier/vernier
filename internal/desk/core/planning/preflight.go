package planning

import (
	"fmt"
	"path"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"vernier/internal/desk/core/action"
	"vernier/internal/openspec"
)

const (
	SharedCheckScenarioCode        = "shared_check_scenario"
	SharedDirectoryReservationCode = "shared_directory_reservation"
	SpecQualityGapCode             = "spec_quality_gap"
)

type CheckEntry struct {
	TaskID string
	Label  string
	Repo   string
	Branch string
	Part   string
	Checks []string
}

func IsActiveTask(state, closedStatus string) bool {
	if strings.TrimSpace(closedStatus) != "" {
		return false
	}
	switch strings.TrimSpace(state) {
	case "evidence_complete", "cancelled", "superseded", "closed", "done", "merged":
		return false
	default:
		return true
	}
}

func SharedCheckWarnings(branch, excludeTaskID string, rows []action.Criteria, existing []CheckEntry) []openspec.PlanPreflightWarning {
	branch = strings.TrimSpace(branch)
	if branch == "" || len(rows) == 0 || len(existing) == 0 {
		return nil
	}
	byCheck := make(map[string][]string)
	for _, entry := range existing {
		if strings.TrimSpace(entry.Branch) != branch {
			continue
		}
		if excludeTaskID != "" && entry.TaskID == excludeTaskID {
			continue
		}
		label := strings.TrimSpace(entry.Label)
		if label == "" {
			label = strings.TrimSpace(entry.TaskID)
		}
		for _, raw := range entry.Checks {
			check := strings.TrimSpace(raw)
			if check == "" {
				continue
			}
			if !slices.Contains(byCheck[check], label) {
				byCheck[check] = append(byCheck[check], label)
			}
		}
	}
	if len(byCheck) == 0 {
		return nil
	}
	for check := range byCheck {
		slices.Sort(byCheck[check])
	}
	var warnings []openspec.PlanPreflightWarning
	for i, row := range rows {
		partKey := "R" + strconv.Itoa(i+1)
		seen := make(map[string]bool, len(row.RequiredChecks))
		for _, raw := range row.RequiredChecks {
			check := strings.TrimSpace(raw)
			if check == "" || seen[check] {
				continue
			}
			seen[check] = true
			peers := byCheck[check]
			if len(peers) == 0 {
				continue
			}
			warnings = append(warnings, openspec.PlanPreflightWarning{
				Code:       SharedCheckScenarioCode,
				Part:       partKey,
				Path:       check,
				Overlaps:   slices.Clone(peers),
				Message:    fmt.Sprintf("Сценарий -check «%s» на ветке %s уже используется в активных/запланированных задачах: %s", check, branch, strings.Join(peers, ", ")),
				Suggestion: "Разведите имена сценариев -check или выполняйте задачи последовательно, чтобы избежать коллизий проверок на ветке.",
			})
		}
	}
	return warnings
}

func FormatBlockError(warnings []openspec.PlanPreflightWarning) string {
	var b strings.Builder
	b.WriteString("Plan Preflight (режим block) отклонил план:")
	for _, w := range warnings {
		fmt.Fprintf(&b, "\n- [%s] %s (%s): %s", w.Code, w.Part, w.Path, w.Message)
	}
	return b.String()
}

// AdvisoryWarnings collects non-blocking planning preflight diagnostics:
// branch-level check-scenario collisions and spec-quality gaps for high-risk
// or large plan parts.
func AdvisoryWarnings(branch, excludeTaskID string, rows []action.Criteria, existing []CheckEntry) []openspec.PlanPreflightWarning {
	warnings := SharedCheckWarnings(branch, excludeTaskID, rows, existing)
	return append(warnings, SpecQualityPreflightWarnings(rows)...)
}

// IsInformationalWarning reports whether a preflight warning code is advisory
// and should not block plan submission or A1/A2 autonomy gates.
func IsInformationalWarning(code string) bool {
	switch code {
	case SharedCheckScenarioCode,
		SharedDirectoryReservationCode,
		DuplicateMigrationVersionCode,
		SpecQualityGapCode,
		IntentDriftCompanionPathCode,
		IntentDriftCheckGapCode,
		IntentDriftRiskCode,
		openspec.OversizedPlanPartCode,
		openspec.MixedPartConcernsCode:
		return true
	default:
		return false
	}
}

func CountBlockingWarnings(warnings []openspec.PlanPreflightWarning) int {
	n := 0
	for _, w := range warnings {
		if !IsInformationalWarning(w.Code) {
			n++
		}
	}
	return n
}

func partNumber(part string) int {
	if len(part) >= 2 && (part[0] == 'R' || part[0] == 'r') {
		if n, err := strconv.Atoi(part[1:]); err == nil {
			return n
		}
	}
	return 1 << 30
}

func extractCoveredCouplingByPart(warnings []openspec.PlanPreflightWarning) map[string][]string {
	out := make(map[string][]string)
	for _, w := range warnings {
		if w.Code != "missing_coupled_paths" || len(w.Candidates) == 0 {
			continue
		}
		part := strings.TrimSpace(w.Part)
		for _, raw := range w.Candidates {
			if norm := normalizeIntentPath(raw); norm != "" {
				out[part] = append(out[part], norm)
			}
		}
	}
	for part := range out {
		slices.Sort(out[part])
		out[part] = slices.Compact(out[part])
	}
	return out
}

func normalizeIntentPaths(raw []string) []string {
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		if norm := normalizeIntentPath(item); norm != "" {
			out = append(out, norm)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

func normalizeIntentPath(raw string) string {
	norm := strings.TrimSpace(strings.ReplaceAll(raw, "\\", "/"))
	if norm == "" {
		return ""
	}
	isDir := strings.HasSuffix(norm, "/")
	clean := strings.TrimPrefix(path.Clean(strings.TrimSuffix(norm, "/")), "./")
	if clean == "" || clean == "." || clean == "/" || clean == ".." || strings.HasPrefix(clean, "../") {
		return ""
	}
	if isDir {
		return clean + "/"
	}
	return clean
}

func normalizeIntentStrings(raw []string) []string {
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		if trimmed := strings.TrimSpace(item); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

func pathCoveredByScope(scope []string, target string) bool {
	target = normalizeIntentPath(target)
	if target == "" {
		return false
	}
	targetLower := strings.ToLower(strings.TrimSuffix(target, "/"))
	targetIsDir := strings.HasSuffix(target, "/")
	for _, entry := range scope {
		entryLower := strings.ToLower(strings.TrimSuffix(entry, "/"))
		entryIsDir := strings.HasSuffix(entry, "/")
		if entryLower == targetLower ||
			(entryIsDir && strings.HasPrefix(targetLower, entryLower+"/")) ||
			(targetIsDir && strings.HasPrefix(entryLower, targetLower+"/")) {
			return true
		}
		if strings.ContainsAny(entry, "*?[") {
			if ok, err := path.Match(entryLower, targetLower); err == nil && ok {
				return true
			}
		}
	}
	return false
}

func checkCoveredByRequired(candidate string, required []string) bool {
	cand := strings.ToLower(strings.TrimSpace(candidate))
	if cand == "" || len(required) == 0 {
		return false
	}
	candDir, candBase := "", ""
	if strings.Contains(cand, "/") {
		trimmed := strings.TrimSuffix(cand, "/")
		candDir, candBase = path.Dir(trimmed), path.Base(trimmed)
	}
	for _, raw := range required {
		req := strings.ToLower(strings.TrimSpace(raw))
		if req == "" {
			continue
		}
		if req == cand || strings.Contains(req, cand) ||
			(candDir != "" && candDir != "." && strings.Contains(req, candDir)) ||
			(candBase != "" && strings.Contains(req, candBase)) {
			return true
		}
		if candDir == "" && containsToken(req, cand) {
			return true
		}
	}
	return false
}

func containsToken(text, token string) bool {
	fields := strings.FieldsFunc(text, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '-' && r != '_'
	})
	return slices.Contains(fields, token)
}
