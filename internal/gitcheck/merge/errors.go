package merge

import "errors"

// ErrBranchHeadsChanged indicates that Git branch heads changed during candidate
// verification and the check must be retried against current refs.
var ErrBranchHeadsChanged = errors.New("вершины веток изменились. Повторите проверку")
