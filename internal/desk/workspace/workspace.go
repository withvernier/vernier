package workspace

import (
	"context"
	"path/filepath"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/gitcheck"
)

type remoteModeCtxKey struct{}

// WithRemoteMode marks ctx as executing under remote server mode.
func WithRemoteMode(ctx context.Context, remote bool) context.Context {
	return context.WithValue(ctx, remoteModeCtxKey{}, remote)
}

func isRemoteMode(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	remote, _ := ctx.Value(remoteModeCtxKey{}).(bool)
	return remote
}

// Service owns the preview processes for one open Desk instance.
type Service struct{ previews workspacePreviews }

func (s *Service) Close()                   { s.previews.close() }
func (s *Service) StopBranch(branch string) { s.previews.stopBranch(branch) }

// ProjectContext is captured for each request so branch switches take effect immediately.
type ProjectContext struct {
	Queries            *dbgen.Queries
	Project, ConfigDir string
}

func (a *Service) Execute(ctx context.Context, project ProjectContext, repo gitcheck.Repository, in Action) (Response, error) {
	out := Response{Rows: []workspaceRow{}}
	remote := isRemoteMode(ctx)
	if remote && (in.Action == "editor" || in.Action == "mac") {
		return out, deskkit.Forbidden("Локальные действия хоста (editor, mac) отключены в удалённом режиме сервера.")
	}
	runs, err := project.Queries.WorkspaceRuns(ctx, &in.Task)
	if err != nil {
		return out, deskkit.ServiceUnavailable("Не удалось получить запуски задачи", err)
	}
	cfg, cfgErr := coordinator.LoadWorkspaceSettings(project.ConfigDir, project.Project)
	out.ConfigError = cfgErr != nil
	if remote {
		out.Editors = []workspaceEditor{}
	} else {
		out.Editors = workspaceEditors(cfg.Editor)
		out.MacTools = workspaceMacTools()
	}
	out.Preview = len(cfg.Preview) > 0
	entries, err := repo.ListWorktrees(ctx)
	if err != nil {
		return out, deskkit.Conflict("Git не подтвердил рабочие копии", err)
	}
	matched := in.Action == "list"
	for _, run := range runs {
		if run.Repo != project.Project || run.Target != repo.Branch {
			continue
		}
		row, baseRoot := Binding(repo, entries, run)
		if !matched && run.ID == in.Run {
			if err := a.performWorkspaceAction(ctx, in, repo, run, row, baseRoot, cfg, out); err != nil {
				return out, err
			}
			matched = true
		}
		row.State = a.previews.status(previewKey{run.ID, false})
		row.Comparison = a.previews.status(previewKey{run.ID, true})
		out.Rows = append(out.Rows, row)
	}
	if !matched {
		return out, deskkit.Conflict("Запуск сменился. Обновите список рабочих копий.")
	}
	return out, nil
}

func Binding(repo gitcheck.Repository, entries []gitcheck.WorktreeEntry, run dbgen.WorkspaceRunsRow) (workspaceRow, string) {
	row := workspaceRow{Run: run.ID, Part: run.Part, Branch: run.Branch, Target: run.Target, Blocked: run.Blocked}
	baseRoot := ""
	for _, wt := range entries {
		if wt.Bare || wt.Detached || wt.Prunable || wt.Head == "" {
			continue
		}
		if wt.Branch == run.Target {
			baseRoot = wt.Path
			row.TargetHead = wt.Head
		}
		if wt.Branch == run.Branch && wt.Branch != repo.Branch && wt.Path == run.Root && !wt.Main {
			row.Head = wt.Head
		}
	}
	return row, baseRoot
}

func (a *Service) performWorkspaceAction(ctx context.Context, in workspaceAction, repo gitcheck.Repository, run dbgen.WorkspaceRunsRow, row workspaceRow, baseRoot string, cfg coordinator.WorkspaceSettings, options workspaceResponse) error {
	key := previewKey{run.ID, in.Base}
	if in.Action == "stop" {
		a.previews.stop(key)
		return nil
	}
	if row.Blocked {
		return deskkit.Forbidden("Запуск требует проверки оператором")
	}
	staleErr := deskkit.Conflict("Git не подтвердил ветку и каталог. Обновите список рабочих копий.")
	head, err := repo.WorktreeHead(ctx, run.Root, run.Branch)
	if err != nil || row.Head == "" || head != row.Head {
		return staleErr
	}
	root := run.Root
	if in.Base {
		canonical, err := filepath.EvalSymlinks(baseRoot)
		targetHead, headErr := repo.Head(ctx, run.Target)
		if err != nil || canonical != baseRoot || headErr != nil || row.TargetHead != targetHead || row.TargetHead == "" || (in.Action == "editor" || in.Action == "mac") {
			return staleErr
		}
		root, head = baseRoot, row.TargetHead
	}
	if head != in.Head {
		return staleErr
	}
	switch in.Action {
	case "mac":
		if isRemoteMode(ctx) {
			return deskkit.Forbidden("Локальные действия хоста (editor, mac) отключены в удалённом режиме сервера.")
		}
		if err := runMacWorkspaceTool(ctx, options.MacTools, in.Editor, root); err != nil {
			return deskkit.UnprocessableEntity("Не удалось выполнить действие macOS. Обновите список приложений и проверьте доступ к папке.", err)
		}
	case "editor":
		if isRemoteMode(ctx) {
			return deskkit.Forbidden("Локальные действия хоста (editor, mac) отключены в удалённом режиме сервера.")
		}
		targetFile, err := resolveWorktreeFile(root, in.File, in.Line)
		if err != nil {
			return deskkit.UnprocessableEntity("Некорректный файл или номер строки внутри рабочей копии.", err)
		}
		if err := openWorkspaceEditor(options.Editors, in.Editor, root, targetFile, in.Line); err != nil {
			return deskkit.UnprocessableEntity("Не удалось открыть редактор. Проверьте установку или выберите другой.", err)
		}
	case "start", "restart":
		if len(cfg.Preview) == 0 {
			return deskkit.UnprocessableEntity("Нет доверенной команды в workspace.yaml")
		}
		if err := a.previews.start(key, run.Branch, root, head, cfg.Preview, in.Action == "restart"); err != nil {
			return deskkit.Conflict("Не удалось запустить предпросмотр. Проверьте команду и состояние процесса.", err)
		}
	default:
		return deskkit.UnprocessableEntity("Неизвестное действие")
	}
	return nil
}
