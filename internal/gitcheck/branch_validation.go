package gitcheck

import (
	"context"
	"errors"
	"os/exec"
	"strings"
)

var (
	errMissingLocalBranch = errors.New("не указана локальная ветка")
	errInvalidLocalBranch = errors.New("некорректное имя локальной ветки")
)

func (r Repository) validateLocalBranch(ctx context.Context, branch string) error {
	if strings.TrimSpace(branch) == "" {
		return errMissingLocalBranch
	}
	if branch == "@" || branch == "HEAD" || strings.ContainsRune(branch, 0) || strings.HasPrefix(branch, "-") || strings.HasPrefix(branch, "refs/") {
		return errInvalidLocalBranch
	}

	// In this form check-ref-format returns 1 for an invalid ref. The
	// --branch form expands checkout shorthand and diagnoses invalid input
	// with a fatal exit, indistinguishable from other fatal errors.
	if _, err := r.git(ctx, "check-ref-format", "refs/heads/"+branch); err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
			return errInvalidLocalBranch
		}
		return gitOperationError{"не удалось проверить имя локальной ветки", err}
	}
	return nil
}
