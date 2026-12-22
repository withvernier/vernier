package deskcmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"vernier/internal/agentcli/workflow"

	"vernier/internal/gitcheck"
)

func (c *ReviewCmd) CheckPlan(ctx context.Context, s state) (object, error) {
	return c.CheckPlanForOrigin(ctx, "", s)
}

func (c *ReviewCmd) CheckPlanForOrigin(ctx context.Context, origin string, s state) (object, error) {
	if (c.Base == "") != (c.SHA == "") {
		return nil, errors.New("для сверки укажите вместе -base и -sha")
	}
	for _, t := range s.Data.Tasks {
		for _, plan := range t.History {
			if plan.ID != c.Request {
				continue
			}
			if plan.Key != "" {
				return nil, errors.New("для сверки укажите номер запроса плана")
			}
			return c.checkSnapshot(ctx, origin, s, t, plan)
		}
	}
	return nil, errors.New("нет такого запроса плана")
}

func (c *ReviewCmd) checkSnapshot(ctx context.Context, origin string, s state, t task, plan review) (object, error) {
	// Historical plans must use their own paths, even when a newer revision has the same part key.
	var rows []row
	if json.Unmarshal([]byte(plan.Body), &rows) != nil || len(rows) == 0 {
		return nil, errors.New("не удалось прочитать критерии плана")
	}
	key := c.Part
	if key == "" && len(rows) == 1 {
		key = "R1"
	}
	n := workflow.PartOrder(key)
	if n < 1 || n > len(rows) || key != fmt.Sprintf("R%d", n) {
		return nil, errors.New("укажите существующую часть плана через -part R1, R2 и т. д.")
	}

	out := object{
		"task": t.Key(), "request": plan.ID, "project": s.Project, "plan": plan.Plan,
		"part": key, "current": t.Current(plan), "ref": plan.Ref, "rev": s.Data.Rev,
	}
	if c.SHA == "" {
		out["reason"] = "Коммит не указан. Сверка не проводилась."
		return out, nil
	}
	repo := s.Repos[t.Repo]
	cwd, _ := os.Getwd()
	repoPath := workflow.ResolveLocalRepoRootContext(ctx, repo.Path, cwd, workflow.IsRemoteOrigin(origin))
	if t.Repo == "" || s.Project != t.Repo || repoPath == "" || t.Branch == "" {
		return nil, errors.New("проверьте проект и целевую ветку задачи")
	}

	dir := ""
	files := map[string]string{}
	if plan.OpenSpec != nil {
		dir = "openspec/changes/" + plan.OpenSpec.Change + "/specs"
		for _, file := range plan.OpenSpec.Files {
			files[file.Path] = file.Body
		}
	}
	git := gitcheck.Repository{Key: t.Repo, Path: repoPath, Branch: t.Branch}
	report, err := git.CheckPlan(ctx, c.Base, c.SHA, rows[n-1].Paths, dir, files)
	if err != nil {
		return nil, err
	}
	out["plan_check"] = report
	if len(report.Directories) > 0 {
		out["scope_note"] = "Путь с / на конце включает все вложенные файлы. Без / разрешено только точное имя."
	}
	return out, nil
}
