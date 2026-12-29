package schedule

import "vernier/internal/errx"

var (
	// ErrLocalBranchCommitRequired indicates that scheduling verification requires a local Git branch pointing to a commit.
	ErrLocalBranchCommitRequired = errx.PreconditionFailed(
		"schedule.error.local_branch_commit_required",
		"требуется локальная ветка с коммитом",
	)

	// ErrMissingRepoPath indicates that the snapshot does not provide a local filesystem path for the task repository.
	ErrMissingRepoPath = errx.NotFound(
		"schedule.error.missing_repo_path",
		"не найден локальный путь репозитория",
	)

	// ErrBranchesChanged indicates that Git branch heads moved while pending commits were being verified.
	ErrBranchesChanged = errx.Conflict(
		"schedule.error.branches_changed",
		"ветки изменились во время проверки",
	)
)
