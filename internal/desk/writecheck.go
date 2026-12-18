package desk

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/jackc/pgx/v5"

	"vernier/internal/gitcheck"
	"vernier/internal/openspec"
	"vernier/internal/security"
)

type writeRequest struct {
	Rev    int64    `json:"rev" required:"false"`
	Run    int64    `json:"run" required:"false"`
	Plan   int      `json:"plan" required:"false"`
	Task   string   `json:"task" required:"false"`
	Part   string   `json:"part" required:"false"`
	Repo   string   `json:"repo" required:"false"`
	Root   string   `json:"root" required:"false"`
	Branch string   `json:"branch" required:"false"`
	SHA    string   `json:"sha" required:"false"`
	Holder string   `json:"holder,omitempty"`
	Paths  []string `json:"paths" required:"false"`
}

type checkWriteResponse struct {
	Allowed   bool                `json:"allowed"`
	Rev       int64               `json:"rev"`
	Part      string              `json:"part"`
	Run       int64               `json:"run"`
	Holder    string              `json:"holder"`
	PathHints []openspec.PathHint `json:"path_hints,omitempty"`
}

type writeScopeProblemError struct {
	Status    int                 `json:"status"`
	Title     string              `json:"title"`
	Detail    string              `json:"detail"`
	PathHints []openspec.PathHint `json:"path_hints,omitempty"`
}

func (e *writeScopeProblemError) Error() string  { return e.Detail }
func (e *writeScopeProblemError) GetStatus() int { return e.Status }
func (e *writeScopeProblemError) ContentType(string) string {
	return "application/problem+json"
}

// A check is a point-in-time answer to the connected tool. It never advances the desk revision
// and never acquires a lock on global desk_meta, checking only per-task freshness and run validity.
func (a *App) checkWrite(ctx context.Context, in writeRequest) (checkWriteResponse, error) {
	if in.Rev < 1 || in.Run < 1 ||
		in.Task == "" || in.Part == "" || in.Plan < 1 || in.Repo != a.project || len(in.Paths) == 0 {
		return checkWriteResponse{}, huma.Error400BadRequest("Проверьте проект, запуск, версию плана и все пути операции.")
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var scope runScope
	err := pgx.BeginTxFunc(ctx, a.db, pgx.TxOptions{AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		wtx := work{ctx, tx, a}
		b, err := wtx.activeRunBinding(Command{
			Task: in.Task, Run: in.Run, Part: in.Part,
			Root: in.Root, Branch: in.Branch, SHA: in.SHA, Holder: in.Holder,
		})
		if err != nil {
			return err
		}
		if b.plan != in.Plan || b.updatedRev > in.Rev {
			return stale
		}
		if err := wtx.checkCritical(in.Task, in.Part); err != nil {
			return err
		}
		if err := wtx.checkRunTaint(in.Run, in.Task, security.ActionCheckWrite); err != nil {
			return err
		}
		scope = b
		return nil
	})
	if err == nil {
		err = a.verifyRunWorktreeHead(ctx, scope, in.Part, in.SHA)
	}
	if errors.Is(err, ErrTaintBlocked) {
		return checkWriteResponse{}, huma.Error403Forbidden(err.Error())
	}
	if errors.Is(err, pgx.ErrNoRows) || errors.Is(err, stale) {
		return checkWriteResponse{}, huma.Error409Conflict("Проверка " + in.Part + " устарела. Сверьте запуск и план через next.")
	}
	if err != nil {
		return checkWriteResponse{}, err
	}
	scopeErr := gitcheck.CheckWritePaths(scope.root, scope.paths, in.Paths)
	hints := openspec.ResolvePathHintsFromDir(scope.root, in.Paths)
	if scopeErr != nil {
		detail := in.Part + ": " + scopeErr.Error() + ". Проверьте пути, зафиксируйте находку через vrn agent discover или согласуйте новый план."
		if summary := openspec.FormatPathHintsSummary(hints); summary != "" {
			detail += " " + summary + "."
		}
		return checkWriteResponse{}, &writeScopeProblemError{
			Status:    http.StatusBadRequest,
			Title:     http.StatusText(http.StatusBadRequest),
			Detail:    detail,
			PathHints: hints,
		}
	}
	return checkWriteResponse{
		Allowed:   true,
		Rev:       in.Rev,
		Part:      in.Part,
		Run:       in.Run,
		Holder:    scope.holder,
		PathHints: hints,
	}, nil
}
