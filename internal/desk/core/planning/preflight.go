package planning

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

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
		SpecQualityGapCode,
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
