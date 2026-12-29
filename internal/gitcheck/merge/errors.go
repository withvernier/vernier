package merge

import "vernier/internal/errx"

// ErrBranchHeadsChanged indicates that Git branch heads changed during candidate
// verification and the check must be retried against current refs.
var ErrBranchHeadsChanged = errx.Conflict(
	"merge.error.branch_heads_changed",
	"вершины веток изменились. Повторите проверку",
)
