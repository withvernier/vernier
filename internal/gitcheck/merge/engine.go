// Package merge implements branch divergence analysis, integration planning,
// fast-forward and three-way merging, contactless batch merge verification, and patch-ID matching.
package merge

import "vernier/internal/gitcheck/gitcmd"

// Engine binds low-level Git command execution to merge and integration operations.
type Engine struct {
	gitcmd.Repo
}
