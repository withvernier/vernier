package desk

import "vernier/internal/schedule"

func hasOccupiedScopeConflict(occupied []occupiedPartScope, repo string, paths []string, derived ...string) bool {
	for _, occ := range occupied {
		switch {
		case occ.repo == "" || repo == "":
			if len(schedule.NonDerivedOverlappingPaths(paths, occ.paths, nil)) > 0 {
				return true
			}
		case occ.repo == repo:
			if len(schedule.NonDerivedOverlappingPaths(paths, occ.paths, derived)) > 0 {
				return true
			}
		}
	}
	return false
}
