package desk

import "errors"

// ErrDataDirProjectMismatch indicates that the Desk data directory is already
// bound to a different project or runtime mode.
var ErrDataDirProjectMismatch = errors.New("каталог привязан к другому проекту или режиму. Проверьте -data, -project, -repo и -branch")
