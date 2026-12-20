package deskcmd

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"vernier/internal/agentcli/deskclient"

	"vernier/internal/openspec"
)

type DiscoverCmd struct {
	Rev    int64    `help:"Ревизия состояния vrn-desk (если не указана, берётся из свежего снимка)."`
	Title  string   `help:"Заголовок предложения по найденной проблеме."`
	Body   string   `help:"Описание находки или '-' для чтения из stdin."`
	Task   string   `help:"Исходная задача VRN-N (по умолчанию из активного запуска)."`
	Part   string   `help:"Исходная часть плана (например R1; по умолчанию из активного запуска)."`
	RunID  int64    `name:"run" help:"Номер исходного запуска (по умолчанию из активного запуска)."`
	Holder string   `help:"Имя агента-исполнителя."`
	Path   []string `name:"path" sep:"none" help:"Затронутый путь вне write-scope (для path_hints, не расширяет write-scope)."`
}

type discoverSource struct {
	Task, Part, Branch, Root, Holder string
	Run, Plan                        int64
}

func (c *DiscoverCmd) Run(r *Context) error {
	if c.Rev < 0 || c.RunID < 0 {
		return deskclient.SubcommandUsageError("discover", "флаги -rev и -run не могут быть отрицательными")
	}
	title, body, err := deskclient.ReadTitleBody("discover", c.Title, c.Body, r.In)
	if err != nil {
		return err
	}
	paths, err := validateDiscoverPaths(c.Path)
	if err != nil {
		return err
	}
	s, err := r.Client.ReadSummary(r.Ctx)
	if err != nil {
		return err
	}
	rev := s.Data.Rev
	if c.Rev > 0 {
		if c.Rev != s.Data.Rev {
			return deskclient.ErrStale
		}
		rev = c.Rev
	}
	cwd, _ := os.Getwd()
	src, err := resolveDiscoverSource(s, cwd, c.Task, c.Part, c.Holder, c.RunID)
	if err != nil {
		return err
	}
	hintsDir := src.Root
	if hintsDir == "" {
		hintsDir = cwd
	}
	hints := openspec.ResolvePathHintsFromDir(hintsDir, paths)
	msg := object{
		"action": "receive",
		"rev":    rev,
		"run":    src.Run,
		"sender": "Агент",
		"title":  title,
		"body":   formatDiscoverBody(body, src, paths, hints),
	}
	raw, err := json.Marshal(msg)
	if err != nil || len(raw) > 128<<10 {
		return errors.New("команда превышает 128 КиБ")
	}
	var res struct{ Rev, Letter int64 }
	if err := r.Client.Exchange(r.Ctx, raw, &res); err != nil {
		return fmt.Errorf("%w. Перед повтором сверьте снимок и историю", err)
	}
	if res.Letter < 1 {
		return errors.New("нет номера письма, проверьте почту до повтора")
	}
	from := object{
		"task": src.Task, "part": src.Part, "run": src.Run, "plan": src.Plan,
		"branch": src.Branch, "ref": fmt.Sprintf("%s:%s#run-%d", src.Task, src.Part, src.Run),
	}
	if src.Holder != "" {
		from["holder"] = src.Holder
	}
	out := object{
		"action": "discover", "rev": deskclient.CommittedRev(res.Rev, rev), "letter": res.Letter,
		"url": r.Client.Link("msg", res.Letter), "write_scope_expanded": false, "discovered_from": from,
	}
	if len(paths) > 0 {
		out["paths"] = paths
	}
	if len(hints) > 0 {
		out["path_hints"] = hints
	}
	return r.WriteJSON(out, nil)
}

func validateDiscoverPaths(raw []string) ([]string, error) {
	var out []string
	for _, p := range raw {
		p = strings.TrimSpace(p)
		if !isSafeRelativePlanPath(p) {
			return nil, errors.New("укажите относительный путь в -path")
		}
		if !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	return out, nil
}

func resolveDiscoverSource(s state, cwd, taskFlag, partFlag, holderFlag string, runFlag int64) (discoverSource, error) {
	taskFlag, partFlag, holderFlag = strings.TrimSpace(taskFlag), strings.TrimSpace(partFlag), strings.TrimSpace(holderFlag)
	if taskFlag != "" && !deskclient.TaskKey.MatchString(taskFlag) {
		return discoverSource{}, errors.New("укажите задачу в виде VRN-N")
	}
	if partFlag != "" && !deskclient.PartKey.MatchString(partFlag) {
		return discoverSource{}, errors.New("укажите часть в виде R1")
	}
	var matches []discoverSource
	for _, t := range s.Data.Tasks {
		key := t.Key()
		if taskFlag != "" && key != taskFlag {
			continue
		}
		for _, u := range t.Runs {
			if (runFlag > 0 && u.ID != runFlag) || (partFlag != "" && u.Part != partFlag) || (holderFlag != "" && u.Holder != holderFlag) {
				continue
			}
			matches = append(matches, discoverSource{Task: key, Part: u.Part, Branch: u.Branch, Root: u.Root, Holder: u.Holder, Run: u.ID, Plan: u.Plan})
		}
	}
	if len(matches) == 0 {
		return discoverSource{}, errors.New("активный исходный запуск не найден; проверьте next или укажите -task/-part/-run")
	}
	if len(matches) > 1 && strings.TrimSpace(cwd) != "" {
		if narrowed := filterDiscoverSourcesByDir(matches, cwd); len(narrowed) > 0 {
			matches = narrowed
		}
	}
	if len(matches) > 1 {
		return discoverSource{}, errors.New("найдено несколько активных запусков; уточните исходный запуск через -run или -task/-part")
	}
	return matches[0], nil
}

func filterDiscoverSourcesByDir(items []discoverSource, cwd string) []discoverSource {
	norm := func(d string) string {
		if d = strings.TrimSpace(d); d == "" {
			return ""
		}
		if abs, err := filepath.Abs(d); err == nil {
			d = abs
		}
		if eval, err := filepath.EvalSymlinks(d); err == nil {
			return filepath.Clean(eval)
		}
		return filepath.Clean(d)
	}
	normCwd := norm(cwd)
	var out []discoverSource
	for _, item := range items {
		if normRoot := norm(item.Root); normRoot != "" && (normCwd == normRoot || strings.HasPrefix(normCwd, normRoot+string(filepath.Separator))) {
			out = append(out, item)
		}
	}
	return out
}

func formatDiscoverBody(body string, src discoverSource, paths []string, hints []openspec.PathHint) string {
	meta := fmt.Sprintf("%s:%s (run %d, plan %d", src.Task, src.Part, src.Run, src.Plan)
	if src.Branch != "" {
		meta += ", branch " + src.Branch
	}
	if src.Holder != "" {
		meta += ", holder " + src.Holder
	}
	var b strings.Builder
	b.WriteString(body + "\n\n---\ndiscovered-from: " + meta + ")")
	if len(paths) > 0 {
		b.WriteString("\ndiscovered-paths: " + strings.Join(paths, ", "))
	}
	if summary := openspec.FormatPathHintsSummary(hints); summary != "" {
		b.WriteString("\n" + summary)
	}
	return b.String()
}
