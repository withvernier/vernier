package transaction

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/deskkit"
	"vernier/internal/gitcheck"
	"vernier/internal/openspec"
	"vernier/internal/security"
)

type WriteRequest struct {
	Rev          int64    `json:"rev" required:"false"`
	Run          int64    `json:"run" required:"false"`
	Plan         int      `json:"plan" required:"false"`
	Task         string   `json:"task" required:"false"`
	Part         string   `json:"part" required:"false"`
	Repo         string   `json:"repo" required:"false"`
	Root         string   `json:"root" required:"false"`
	Branch       string   `json:"branch" required:"false"`
	SHA          string   `json:"sha" required:"false"`
	Holder       string   `json:"holder,omitempty"`
	Paths        []string `json:"paths" required:"false"`
	RemoteClient bool     `json:"remote_client,omitempty" required:"false"`
	RemoteRef    string   `json:"remote_ref,omitempty" required:"false"`
}

type CheckWriteResponse struct {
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
func (a *Services) CheckWrite(ctx context.Context, in WriteRequest) (CheckWriteResponse, error) {
	if in.Rev < 1 || in.Run < 1 ||
		in.Task == "" || in.Part == "" || in.Plan < 1 || in.Repo != a.Project || len(in.Paths) == 0 {
		return CheckWriteResponse{}, deskkit.BadRequest("Проверьте проект, запуск, версию плана и все пути операции.")
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var scope runScope
	err := pgx.BeginTxFunc(ctx, a.DB, pgx.TxOptions{AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		wtx := Work{ctx, tx, a}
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
		if err := wtx.CheckCritical(in.Task, in.Part); err != nil {
			return err
		}
		if err := wtx.CheckRunTaint(in.Run, in.Task, security.ActionCheckWrite); err != nil {
			return err
		}
		if b.holdActive {
			return ErrRunHeld
		}
		scope = b
		return nil
	})
	remoteRef := strings.TrimSpace(in.RemoteRef)
	remote := in.RemoteClient || remoteRef != ""
	if remoteRef != "" {
		if err := validateRemoteRunRef(in.Run, remoteRef); err != nil {
			return CheckWriteResponse{}, deskkit.BadRequest(err.Error())
		}
	}
	if err == nil && !remote {
		err = a.verifyRunWorktreeHead(ctx, scope, in.Part, in.SHA)
	}
	if errors.Is(err, ErrTaintBlocked) {
		return CheckWriteResponse{}, deskkit.Forbidden(err.Error(), err)
	}
	if errors.Is(err, ErrRunHeld) {
		return CheckWriteResponse{}, deskkit.Forbidden(in.Part+": запуск удерживается оператором (hold_active); запись агента заблокирована до снятия hold.", ErrRunHeld)
	}
	if errors.Is(err, pgx.ErrNoRows) || errors.Is(err, stale) {
		return CheckWriteResponse{}, deskkit.Conflict("Проверка "+in.Part+" устарела. Сверьте запуск и план через next.", err)
	}
	if err != nil {
		return CheckWriteResponse{}, err
	}
	var (
		scopeErr error
		hints    []openspec.PathHint
	)
	if remote {
		scopeErr = checkRemoteRelativeWritePaths(scope.paths, in.Paths)
	} else {
		scopeErr = gitcheck.CheckWritePaths(scope.root, scope.paths, in.Paths)
		hints = openspec.ResolvePathHintsFromDir(scope.root, in.Paths)
	}
	if scopeErr != nil {
		detail := in.Part + ": " + scopeErr.Error() + ". Проверьте пути, зафиксируйте находку через vrn agent discover или согласуйте новый план."
		if summary := openspec.FormatPathHintsSummary(hints); summary != "" {
			detail += " " + summary + "."
		}
		return CheckWriteResponse{}, &writeScopeProblemError{
			Status:    http.StatusBadRequest,
			Title:     http.StatusText(http.StatusBadRequest),
			Detail:    detail,
			PathHints: hints,
		}
	}
	return CheckWriteResponse{
		Allowed:   true,
		Rev:       in.Rev,
		Part:      in.Part,
		Run:       in.Run,
		Holder:    scope.holder,
		PathHints: hints,
	}, nil
}

// checkRemoteRelativeWritePaths validates client-supplied relative write paths purely against
// allowed scope rules without touching the client's filesystem.
func checkRemoteRelativeWritePaths(scope, paths []string) error {
	if len(paths) == 0 {
		return errors.New("укажите все пути для записи")
	}
	allowed, err := gitcheck.NormalizeScope(scope)
	if err != nil {
		return err
	}
	allowedSet := make(map[string]bool, len(allowed))
	for _, entry := range allowed {
		allowedSet[entry] = true
	}
	for _, raw := range paths {
		norm, err := normalizeAndValidateRemoteRelativePath(raw)
		if err != nil {
			return err
		}
		if !remoteScopeContains(allowedSet, norm) {
			return fmt.Errorf("путь %q вне утверждённой области изменений", raw)
		}
	}
	return nil
}

func normalizeAndValidateRemoteRelativePath(raw string) (string, error) {
	if raw == "" || strings.TrimSpace(raw) != raw || !utf8.ValidString(raw) {
		return "", fmt.Errorf("недопустимый путь %q в рабочем дереве", raw)
	}
	for _, r := range raw {
		if unicode.IsControl(r) {
			return "", fmt.Errorf("недопустимый путь %q в рабочем дереве", raw)
		}
	}
	if strings.Contains(raw, "\\") || filepath.IsAbs(raw) || strings.HasPrefix(raw, "/") || (len(raw) >= 2 && raw[1] == ':') {
		return "", fmt.Errorf("недопустимый абсолютный путь %q: удалённый клиент должен передавать относительный путь", raw)
	}
	name := raw
	for strings.HasPrefix(name, "./") && len(name) > 2 {
		name = name[2:]
	}
	if name == "" || name == "." || name == ".." {
		return "", fmt.Errorf("недопустимый путь %q в рабочем дереве", raw)
	}
	trimmed := strings.TrimSuffix(name, "/")
	if trimmed == "" {
		return "", fmt.Errorf("недопустимый путь %q в рабочем дереве", raw)
	}
	for seg := range strings.SplitSeq(trimmed, "/") {
		if seg == "" || seg == "." || seg == ".." || strings.EqualFold(seg, ".git") {
			return "", fmt.Errorf("недопустимый путь %q в рабочем дереве", raw)
		}
	}
	return name, nil
}

func remoteScopeContains(allowed map[string]bool, name string) bool {
	if allowed[name] {
		return true
	}
	for i, r := range name {
		if r == '/' && allowed[name[:i+1]] {
			return true
		}
	}
	return false
}

func DecodeRunPaths(raw json.RawMessage) ([]string, error) { return deskkit.DecodeRunPaths(raw) }
func RunTaskNumber(p *int32) int                           { return deskkit.RunTaskNumber(p) }
func FormatOverlapPaths(paths []string) string             { return deskkit.FormatOverlapPaths(paths) }

func (a *Services) verifyRunWorktreeHead(ctx context.Context, b runScope, part, sha string) error {
	r, ok := a.RepoForBranch(b.repo, b.targetBranch)
	if !ok {
		return problem(part + ": репозиторий не подключен на сервере.")
	}
	head, err := r.WorktreeHead(ctx, b.root, b.branch)
	if err != nil {
		return problem(part + ": " + err.Error() + ". Проверьте next.")
	}
	if head != sha || !r.Contains(ctx, b.base, head) {
		return problem(part + ": HEAD изменился или не содержит исходный коммит запуска. Сверьте ветку и SHA.")
	}
	return nil
}
