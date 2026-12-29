package desk

import "vernier/internal/errx"

// ErrDataDirProjectMismatch indicates that the Desk data directory is already
// bound to a different project or runtime mode.
var ErrDataDirProjectMismatch = errx.Conflict(
	"desk.error.data_dir_project_mismatch",
	"каталог привязан к другому проекту или режиму. Проверьте -data, -project, -repo и -branch",
)
