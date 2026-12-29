package schedule

import "errors"

var (
	// ErrLocalBranchCommitRequired indicates that scheduling verification requires a local Git branch pointing to a commit.
	ErrLocalBranchCommitRequired = errors.New("требуется локальная ветка с коммитом")

	// ErrMissingRepoPath indicates that the snapshot does not provide a local filesystem path for the task repository.
	ErrMissingRepoPath = errors.New("не найден локальный путь репозитория")

	// ErrBranchesChanged indicates that Git branch heads moved while pending commits were being verified.
	ErrBranchesChanged = errors.New("ветки изменились во время проверки")
)
