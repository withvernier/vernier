package deskclient

import "errors"

var (
	// ErrProjectIsolationMismatch indicates that the contacted vrn-desk server serves
	// a different git repository than the caller's current working directory.
	ErrProjectIsolationMismatch = errors.New("ошибка изоляции проектов")

	// ErrAmbiguousDeskTarget indicates that multiple live vrn-desk instances matched
	// the requested checkout or selector without an explicit disambiguating target.
	ErrAmbiguousDeskTarget = errors.New("ambiguous Desk target, specify --project, --repo or --port")

	// ErrNoMatchingDesk indicates that no live vrn-desk instance matched the explicit
	// --project/--repo selector.
	ErrNoMatchingDesk = errors.New("no live Desk matches")
)
