package deskcmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"
	"vernier/internal/agentcli/deskclient"
	"vernier/internal/agentcli/workflow"

	"vernier/internal/openspec"
)

// Preserve the exact path for the server's containment and symlink checks.
func validPath(path string) bool {
	return strings.TrimSpace(path) != "" && utf8.ValidString(path) && !strings.ContainsAny(path, "\x00\r\n")
}

func workingBranch(ctx context.Context, s state, t task) (object, error) {
	work, err := workflow.WorkingCopy(ctx, s, t)
	if err != nil {
		return nil, err
	}
	if work["branch"] == "" || work["branch"] == t.Branch || work["head"] == "" {
		return nil, errors.New("нужна рабочая ветка проекта с коммитом")
	}
	return work, nil
}

func taskMatchesRun(t task, id int64, key string, work object) bool {
	return id > 0 && slices.ContainsFunc(t.Runs, func(u binding) bool {
		return u.ID == id && u.Plan == t.Plan && (key == "" || u.Part == key && u.Root == work["root"] && u.Branch == work["branch"])
	})
}

func CheckWrite(c deskclient.Client, ctx context.Context, s state, t task, args []string) (object, error) {
	f := deskclient.Flags("check-write")
	run := f.Int64("run", 0, "")
	key := f.String("part", "", "")
	all := f.Bool("all", false, "")
	var paths []string
	f.Func("path", "", func(path string) error {
		if !validPath(path) {
			return errors.New("проверьте путь")
		}
		paths = append(paths, path)
		return nil
	})
	if err := f.Parse(args); err != nil {
		return nil, deskclient.SubcommandUsageError("check-write", err.Error())
	}
	if f.NArg() != 0 {
		return nil, deskclient.SubcommandUsageError("check-write", "лишний аргумент: "+f.Arg(0))
	}
	if *run < 1 {
		return nil, deskclient.SubcommandUsageError("check-write", "укажите идентификатор запуска -run ID")
	}
	if !deskclient.PartKey.MatchString(*key) {
		return nil, deskclient.SubcommandUsageError("check-write", "укажите часть плана -part в виде R1")
	}
	if !*all && len(paths) == 0 {
		return nil, deskclient.SubcommandUsageError("check-write", "укажите хотя бы один -path PATH или флаг -all")
	}
	i := slices.IndexFunc(t.Parts, func(p part) bool { return p.Key == *key })
	if t.ID == "" || t.Kind == "group" || t.Plan < 1 || t.Verdict != "approve" || t.State != "results_due" || i < 0 || !t.Parts[i].Unfinished() {
		return nil, fmt.Errorf("проверьте в next, что %s входит в утверждённый план и ожидает результата", *key)
	}
	if t.Parts[i].CriticalStep() != "" {
		return nil, fmt.Errorf("для %s требуется решение A3, проверьте next", *key)
	}
	if len(t.Parts[i].Paths) == 0 {
		return nil, fmt.Errorf("для %s нет разрешённых путей, согласуйте новую версию плана", *key)
	}
	if *all && len(paths) == 0 {
		paths = slices.Clone(t.Parts[i].Paths)
	}
	work, err := workingBranch(ctx, s, t)
	if err != nil {
		return nil, err
	}
	if !taskMatchesRun(t, *run, *key, work) {
		return nil, fmt.Errorf("для %s сверьте запуск, версию плана, каталог и ветку через next", *key)
	}
	raw, err := json.Marshal(object{
		"rev": s.Data.Rev, "task": t.ID, "plan": t.Plan, "part": *key, "run": *run,
		"repo": s.Project, "root": work["root"], "branch": work["branch"], "sha": work["head"], "paths": paths,
	})
	if err != nil || len(raw) > 128<<10 {
		return nil, errors.New("команда превышает 128 КиБ")
	}
	var reply struct {
		Allowed   bool                `json:"allowed"`
		Rev       int64               `json:"rev"`
		Run       int64               `json:"run"`
		Part      string              `json:"part"`
		PathHints []openspec.PathHint `json:"path_hints,omitempty"`
	}
	workRoot, _ := work["root"].(string)
	if err := c.RequestForPart(ctx, "POST", "/api/check-write", raw, &reply, *key); err != nil {
		if !strings.Contains(err.Error(), "path_hints:") {
			if hints := openspec.ResolvePathHintsFromDir(workRoot, paths); len(hints) > 0 {
				return nil, fmt.Errorf("%s %s", err.Error(), openspec.FormatPathHintsSummary(hints))
			}
		}
		return nil, err
	}
	if !reply.Allowed || reply.Rev != s.Data.Rev || reply.Part != *key || reply.Run != *run {
		return nil, fmt.Errorf("запись для %s не подтверждена, проверьте next", *key)
	}
	hints := reply.PathHints
	if len(hints) == 0 {
		hints = openspec.ResolvePathHintsFromDir(workRoot, paths)
	}
	out := object{"allowed": true, "rev": reply.Rev, "part": reply.Part, "run": reply.Run}
	if len(hints) > 0 {
		out["path_hints"] = hints
	}
	return out, nil
}
