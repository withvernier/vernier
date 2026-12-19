package desk

import (
	"context"
	"path/filepath"

	"github.com/danielgtaylor/huma/v2"
	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
	"vernier/internal/gitcheck"
)

func (a *App) workspace(ctx context.Context, in workspaceAction) (workspaceResponse, error) {
	out := workspaceResponse{Rows: []workspaceRow{}}
	repo, ok := a.activeRepo()
	if !ok || a.db == nil {
		return out, huma.Error409Conflict("Нет активного проекта")
	}
	runs, err := dbgen.New(a.db).WorkspaceRuns(ctx, &in.Task)
	if err != nil {
		return out, huma.Error503ServiceUnavailable("Не удалось получить запуски задачи")
	}
	cfg, cfgErr := coordinator.LoadWorkspaceSettings(a.coordinatorEngine().resolvedConfigDir(), a.project)
	out.ConfigError = cfgErr != nil
	out.Editors = workspaceEditors(cfg.Editor)
	out.MacTools = workspaceMacTools()
	out.Preview = len(cfg.Preview) > 0
	entries, err := repo.ListWorktrees(ctx)
	if err != nil {
		return out, huma.Error409Conflict("Git не подтвердил рабочие копии")
	}
	matched := in.Action == "list"
	for _, run := range runs {
		if run.Repo != a.project || run.Target != repo.Branch {
			continue
		}
		row, baseRoot := workspaceBinding(repo, entries, run)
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
		return out, huma.Error409Conflict("Запуск сменился. Обновите список рабочих копий.")
	}
	return out, nil
}

func workspaceBinding(repo gitcheck.Repository, entries []gitcheck.WorktreeEntry, run dbgen.WorkspaceRunsRow) (workspaceRow, string) {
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

func (a *App) performWorkspaceAction(ctx context.Context, in workspaceAction, repo gitcheck.Repository, run dbgen.WorkspaceRunsRow, row workspaceRow, baseRoot string, cfg coordinator.WorkspaceSettings, options workspaceResponse) error {
	key := previewKey{run.ID, in.Base}
	if in.Action == "stop" {
		a.previews.stop(key)
		return nil
	}
	if row.Blocked {
		return huma.Error403Forbidden("Запуск требует проверки оператором")
	}
	staleErr := huma.Error409Conflict("Git не подтвердил ветку и каталог. Обновите список рабочих копий.")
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
		if err := runMacWorkspaceTool(ctx, options.MacTools, in.Editor, root); err != nil {
			return huma.Error422UnprocessableEntity("Не удалось выполнить действие macOS. Обновите список приложений и проверьте доступ к папке.")
		}
	case "editor":
		if err := openWorkspaceEditor(options.Editors, in.Editor, root); err != nil {
			return huma.Error422UnprocessableEntity("Не удалось открыть редактор. Проверьте установку или выберите другой.")
		}
	case "start", "restart":
		if len(cfg.Preview) == 0 {
			return huma.Error422UnprocessableEntity("Нет доверенной команды в workspace.yaml")
		}
		if err := a.previews.start(key, run.Branch, root, head, cfg.Preview, in.Action == "restart"); err != nil {
			return huma.Error409Conflict("Не удалось запустить предпросмотр. Проверьте команду и состояние процесса.")
		}
	default:
		return huma.Error422UnprocessableEntity("Неизвестное действие")
	}
	return nil
}
