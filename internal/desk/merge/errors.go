package merge

import "errors"

var (
	// ErrDerivedMaterializationTimeout indicates that a derived_artifacts command exceeded its timeout.
	ErrDerivedMaterializationTimeout = errors.New("материализация derived_artifacts превысила таймаут")
	// ErrDerivedMaterializationFailed indicates that a derived_artifacts command exited with an error.
	ErrDerivedMaterializationFailed = errors.New("команда материализации derived_artifacts завершилась с ошибкой")
	// ErrDerivedVerifyOnlyDrift indicates that a verify_only derived_artifacts rule produced tree differences.
	ErrDerivedVerifyOnlyDrift = errors.New("derived_artifacts verify_only: генерация расходится с деревом слияния")
	// ErrDerivedGitForbidden indicates that derived_artifacts created or touched a forbidden .git path.
	ErrDerivedGitForbidden = errors.New("материализация derived_artifacts создала запрещённый путь .git")
	// ErrDerivedSymlinkForbidden indicates that derived_artifacts created a forbidden symbolic link.
	ErrDerivedSymlinkForbidden = errors.New("материализация derived_artifacts создала запрещённую символическую ссылку")
	// ErrDerivedUnsupportedObject indicates that derived_artifacts created an unsupported Git object type.
	ErrDerivedUnsupportedObject = errors.New("материализация derived_artifacts создала неподдерживаемый тип объекта")
	// ErrDerivedInvalidPath indicates that derived_artifacts touched a disallowed or invalid path.
	ErrDerivedInvalidPath = errors.New("материализация derived_artifacts затронула недопустимый путь")
	// ErrDerivedOutsideOutputs indicates that derived_artifacts modified a path outside allowed outputs.
	ErrDerivedOutsideOutputs = errors.New("материализация derived_artifacts изменила путь вне разрешённых outputs")
	// ErrDerivedDiffParse indicates that the raw diff-tree output of materialization could not be parsed.
	ErrDerivedDiffParse = errors.New("не удалось разобрать список изменений материализации")
)
