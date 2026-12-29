package gitcheck

import "errors"

var (
	// ErrWorktreeRootUnverified indicates that the worktree root path is not a clean absolute directory.
	ErrWorktreeRootUnverified = errors.New("не удалось подтвердить корень рабочего дерева")
	// ErrWorktreeRootOpen indicates that opening the worktree root via os.OpenRoot failed.
	ErrWorktreeRootOpen = errors.New("не удалось открыть корень рабочего дерева")
	// ErrNotGitRepo indicates that the target directory is not a Git repository.
	ErrNotGitRepo = errors.New("каталог не является Git-репозиторием")
	// ErrMissingWorktreePath indicates that no worktree or repository directory path was provided.
	ErrMissingWorktreePath = errors.New("не указан каталог рабочего дерева")
	// ErrDuplicateExtraMigrationVersion indicates conflicting numeric versions among extra migrations.
	ErrDuplicateExtraMigrationVersion = errors.New("duplicate extra migration version")

	// ErrSnapshotInvalidRunID indicates a non-positive run identifier for a live snapshot ref.
	ErrSnapshotInvalidRunID = errors.New("некорректный идентификатор запуска для live-снимка")
	// ErrSnapshotInvalidPath indicates a path outside the worktree, a .git path, or a non-regular file.
	ErrSnapshotInvalidPath = errors.New("недопустимый путь файла для снимка")
	// ErrSnapshotSymlink indicates that the target path or one of its ancestors is a symbolic link.
	ErrSnapshotSymlink = errors.New("символические ссылки запрещены для blob-снимка")
)
