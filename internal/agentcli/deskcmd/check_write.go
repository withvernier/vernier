package deskcmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"unicode/utf8"
	"vernier/internal/agentcli/deskclient"
	"vernier/internal/agentcli/workflow"

	"vernier/internal/gitcheck"
	"vernier/internal/openspec"
)

// Preserve the exact path for the server's containment and symlink checks.
func validPath(path string) bool {
	return strings.TrimSpace(path) != "" && utf8.ValidString(path) && !strings.ContainsAny(path, "\x00\r\n")
}

func workingBranch(ctx context.Context, s state, t task) (object, error) {
	return workingBranchForOrigin(ctx, "", s, t)
}

func workingBranchForOrigin(ctx context.Context, origin string, s state, t task) (object, error) {
	work, err := workflow.WorkingCopyForOrigin(ctx, origin, s, t)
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

type CheckWriteOptions struct {
	RunID int64
	Part  string
	All   bool
	Paths []string
}

func CheckWriteWithOptions(c deskclient.Client, ctx context.Context, s state, t task, opts CheckWriteOptions) (object, error) {
	paths := make([]string, 0, len(opts.Paths))
	for _, path := range opts.Paths {
		if !validPath(path) {
			return nil, deskclient.SubcommandUsageError("check-write", "проверьте путь")
		}
		paths = append(paths, path)
	}
	if opts.RunID < 1 {
		return nil, deskclient.SubcommandUsageError("check-write", "укажите идентификатор запуска -run ID")
	}
	if !deskclient.PartKey.MatchString(opts.Part) {
		return nil, deskclient.SubcommandUsageError("check-write", "укажите часть плана -part в виде R1")
	}
	if !opts.All && len(paths) == 0 {
		return nil, deskclient.SubcommandUsageError("check-write", "укажите хотя бы один -path PATH или флаг -all")
	}
	i := slices.IndexFunc(t.Parts, func(p part) bool { return p.Key == opts.Part })
	if t.ID == "" || t.Kind == "group" || t.Plan < 1 || t.Verdict != "approve" || t.State != "results_due" || i < 0 || !t.Parts[i].Unfinished() {
		return nil, fmt.Errorf("проверьте в next, что %s входит в утверждённый план и ожидает результата", opts.Part)
	}
	if t.Parts[i].CriticalStep() != "" {
		return nil, fmt.Errorf("для %s требуется решение A3, проверьте next", opts.Part)
	}
	if len(t.Parts[i].Paths) == 0 {
		return nil, fmt.Errorf("для %s нет разрешённых путей, согласуйте новую версию плана", opts.Part)
	}
	if opts.All && len(paths) == 0 {
		paths = slices.Clone(t.Parts[i].Paths)
	}
	work, err := workingBranchForOrigin(ctx, c.Origin, s, t)
	if err != nil {
		return nil, err
	}
	if !taskMatchesRun(t, opts.RunID, opts.Part, work) {
		return nil, fmt.Errorf("для %s сверьте запуск, версию плана, каталог и ветку через next", opts.Part)
	}
	workRoot, _ := work["root"].(string)
	remote := workflow.IsRemoteOrigin(c.Origin)
	sendPaths := paths
	if remote {
		cwd, _ := os.Getwd()
		sendPaths = workflow.NormalizeRelativeWritePaths(cwd, workRoot, paths)
		if scopeErr := gitcheck.CheckWritePaths(workRoot, t.Parts[i].Paths, sendPaths); scopeErr != nil {
			detail := opts.Part + ": " + scopeErr.Error()
			if hints := openspec.ResolvePathHintsFromDir(workRoot, sendPaths); len(hints) > 0 {
				detail += " " + openspec.FormatPathHintsSummary(hints)
			}
			return nil, errors.New(detail)
		}
	}
	payload := object{
		"rev": s.Data.Rev, "task": t.ID, "plan": t.Plan, "part": opts.Part, "run": opts.RunID,
		"repo": s.Project, "root": work["root"], "branch": work["branch"], "sha": work["head"], "paths": sendPaths,
	}
	if remote {
		payload["remote_client"] = true
	}
	raw, err := json.Marshal(payload)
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
	if err := c.RequestForPart(ctx, "POST", "/api/check-write", raw, &reply, opts.Part); err != nil {
		if !strings.Contains(err.Error(), "path_hints:") {
			if hints := openspec.ResolvePathHintsFromDir(workRoot, sendPaths); len(hints) > 0 {
				return nil, fmt.Errorf("%s %s", err.Error(), openspec.FormatPathHintsSummary(hints))
			}
		}
		return nil, err
	}
	if !reply.Allowed || reply.Rev != s.Data.Rev || reply.Part != opts.Part || reply.Run != opts.RunID {
		return nil, fmt.Errorf("запись для %s не подтверждена, проверьте next", opts.Part)
	}
	hints := reply.PathHints
	if len(hints) == 0 {
		hints = openspec.ResolvePathHintsFromDir(workRoot, sendPaths)
	}
	out := object{"allowed": true, "rev": reply.Rev, "part": reply.Part, "run": reply.Run}
	if len(hints) > 0 {
		out["path_hints"] = hints
	}
	return out, nil
}
