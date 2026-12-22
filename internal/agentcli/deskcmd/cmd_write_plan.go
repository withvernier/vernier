package deskcmd

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
	"vernier/internal/agentcli/codecheck"
	"vernier/internal/agentcli/deskclient"
	"vernier/internal/agentcli/workflow"

	"vernier/internal/gitcheck"
	"vernier/internal/openspec"
)

type PlanCmd struct {
	Args []string `arg:"" optional:""`
}

type parsedPlan struct {
	task       string
	rev        int64
	spec       string
	changeSlug string
	draftDir   string
	replace    bool
	pdf        []string
	impact     []string
	rows       []parsedPlanRow
}

type parsedPlanRow struct {
	row       row
	hasSource bool
	rawInputs []string
}

func parsePlanCommand(args []string) (*parsedPlan, error) {
	if len(args) == 0 || !deskclient.TaskKey.MatchString(args[0]) {
		return nil, deskclient.SubcommandUsageError("plan", "укажите задачу в виде VRN-N")
	}
	p := &parsedPlan{task: args[0]}
	f := deskclient.Flags("plan")
	f.Int64Var(&p.rev, "rev", 0, "")
	f.StringVar(&p.spec, "spec", "", "")
	f.StringVar(&p.changeSlug, "change", "", "")
	f.StringVar(&p.draftDir, "draft", "", "")
	f.BoolVar(&p.replace, "replace", false, "")
	f.Func("impact", "", func(key string) error {
		if !deskclient.PartKey.MatchString(key) || slices.Contains(p.impact, key) {
			return errors.New("укажите часть в виде R1 без повторов")
		}
		p.impact = append(p.impact, key)
		return nil
	})
	f.Func("pdf", "", func(v string) error {
		name := strings.TrimPrefix(v, "output/pdf/")
		if name == "" || strings.ContainsAny(name, "/\\\r\n") || !strings.HasSuffix(name, ".pdf") || strings.HasPrefix(name, ".") || slices.Contains(p.pdf, name) {
			return errors.New("нужно имя PDF верхнего уровня")
		}
		p.pdf = append(p.pdf, name)
		return nil
	})
	f.Func("row", "", func(v string) error {
		text := strings.TrimSpace(v)
		if text == "" {
			return errors.New("пустой критерий")
		}
		p.rows = append(p.rows, parsedPlanRow{row: row{Text: text}})
		return nil
	})
	f.Func("path", "", func(path string) error {
		if len(p.rows) == 0 || !validPath(path) || filepath.IsAbs(path) {
			return errors.New("укажите относительный путь после -row")
		}
		cur := &p.rows[len(p.rows)-1]
		cur.row.Paths = append(cur.row.Paths, path)
		return nil
	})
	f.Func("depends", "", func(v string) error {
		if len(p.rows) == 0 {
			return errors.New("укажите зависимость после -row")
		}
		dep := strings.ToUpper(strings.TrimSpace(v))
		if !deskclient.PartKey.MatchString(dep) && !deskclient.TaskKey.MatchString(dep) && !deskclient.TaskPartKey.MatchString(dep) {
			return errors.New("укажите зависимость в виде R1, VRN-101 или VRN-101:R1")
		}
		cur := &p.rows[len(p.rows)-1]
		if !slices.Contains(cur.row.Depends, dep) {
			cur.row.Depends = append(cur.row.Depends, dep)
		}
		return nil
	})
	f.Func("check", "", func(v string) error {
		v = strings.TrimSpace(v)
		if len(p.rows) == 0 || v == "" || strings.ContainsAny(v, "\r\n\x00") || utf8.RuneCountInString(v) > 200 {
			return errors.New("укажите обязательную проверку сценария после -row")
		}
		cur := &p.rows[len(p.rows)-1]
		if slices.Contains(cur.row.RequiredChecks, v) {
			return errors.New("повтор обязательной проверки сценария")
		}
		cur.row.RequiredChecks = append(cur.row.RequiredChecks, v)
		return nil
	})
	f.Func("source", "", func(v string) error {
		id, err := strconv.ParseInt(v, 10, 64)
		if err != nil || id < 0 || len(p.rows) == 0 {
			return errors.New("укажите номер материала после -row")
		}
		cur := &p.rows[len(p.rows)-1]
		cur.row.Source = id
		cur.hasSource = true
		return nil
	})
	f.Func("input", "", func(v string) error {
		if len(p.rows) == 0 {
			return errors.New("укажите входную зависимость VRN-N:R1 после -row")
		}
		cur := &p.rows[len(p.rows)-1]
		cur.rawInputs = append(cur.rawInputs, v)
		return nil
	})
	if err := f.Parse(args[1:]); err != nil {
		return nil, deskclient.SubcommandUsageError("plan", err.Error())
	}
	if err := deskclient.ValidateParsedFlags("plan", f.NArg(), p.rev); err != nil {
		return nil, err
	}
	return p, nil
}

func (c *PlanCmd) Run(r *Context) error {
	p, err := parsePlanCommand(c.Args)
	if err != nil {
		return err
	}
	s, t, err := r.ReadTask(p.task)
	if err != nil {
		return err
	}
	if err := deskclient.CheckTaskRev(s, t, p.rev); err != nil {
		return err
	}
	rows, err := resolvePlanRows(r, s, t, p.rows)
	if err != nil {
		return err
	}
	if t.Kind == "group" || len(rows) < 1 || len(rows) > 24 || len(rows) < len(t.Parts) {
		return errors.New("нужна рабочая задача и полный набор критериев (1-24)")
	}
	if (t.State == "plan_review") != p.replace {
		return errors.New("для замены открытого плана требуется -replace с актуальной ревизией. Для остальных планов уберите -replace")
	}
	msg := object{
		"action": "plan",
		"rev":    p.rev,
		"task":   t.ID,
		"rows":   rows,
	}
	if p.replace {
		msg["replace"] = true
	}
	if p.draftDir != "" && p.changeSlug == "" || p.spec != "" && p.changeSlug != "" {
		return errors.New("выберите -spec или -change с необязательным -draft")
	}
	if p.changeSlug != "" {
		work, err := workflow.WorkingCopyForOrigin(r.Ctx, r.Client.Origin, s, t)
		if err != nil {
			return err
		}
		dir := work["root"].(string)
		if p.draftDir != "" {
			dir = p.draftDir
		}
		bundle, err := openspec.Change(dir, p.changeSlug, t.Key())
		if err != nil {
			return err
		}
		msg["openspec"] = bundle
	}
	if p.spec != "" {
		text, err := readSpec(p.spec)
		if err != nil {
			return err
		}
		msg["spec"] = text
	}
	if len(p.pdf) > 0 {
		msg["pdf"] = p.pdf
	}
	for _, key := range p.impact {
		n, _ := strconv.Atoi(key[1:])
		if n > len(rows) {
			return errors.New("часть отсутствует в новом плане")
		}
	}
	if len(p.impact) > 0 {
		msg["impact"] = p.impact
	}
	if err := codecheck.CheckPlanArchitectureRatchet(r.Ctx, s, t, p.draftDir, rows); err != nil {
		return err
	}
	warnings := detectBroadPlanPathWarnings(r.Client.Origin, s, t, rows)
	return postPlanAction(r, deskclient.EffectiveWriteRev(s, p.rev), t, msg, warnings)
}

type planPathWarning = openspec.PlanPreflightWarning

func appendProposalPlanBlock(body string, rows []ProposalPlanRow) (string, error) {
	if len(rows) == 0 {
		return body, nil
	}
	raw, err := json.MarshalIndent(rows, "", "  ")
	if err != nil {
		return "", err
	}
	return body + "\n\n```vrn-plan\n" + string(raw) + "\n```", nil
}

func postPlanAction(r *Context, rev int64, t task, msg object, warnings []planPathWarning) error {
	raw, err := json.Marshal(msg)
	if err != nil || len(raw) > 128<<10 {
		return errors.New("команда превышает 128 КиБ")
	}
	var res struct {
		Rev      int64
		Request  int64
		Warnings []openspec.PlanPreflightWarning
	}
	if err := r.Client.RequestForPart(r.Ctx, "POST", "/api/action", raw, &res, "plan"); err != nil {
		return fmt.Errorf("%w. Перед повтором сверьте снимок и историю", err)
	}
	if res.Request < 1 {
		return errors.New("нет номера запроса, проверьте историю до повтора")
	}
	out := object{
		"action":  "plan",
		"rev":     deskclient.CommittedRev(res.Rev, rev),
		"task":    t.Key(),
		"request": res.Request,
		"url":     r.Client.Link("review", res.Request),
	}
	merged := append(append([]planPathWarning{}, warnings...), res.Warnings...)
	if len(merged) > 0 {
		out["warnings"] = merged
	}
	if mergeWarnings := filterMergeCheckWarnings(merged); len(mergeWarnings) > 0 {
		out["merge_check_warnings"] = mergeWarnings
	}
	return r.WriteJSON(out, nil)
}

func filterMergeCheckWarnings(warnings []planPathWarning) []planPathWarning {
	var out []planPathWarning
	for _, w := range warnings {
		if w.Code == "merge_check_unavailable" {
			out = append(out, w)
		}
	}
	return out
}

func detectBroadPlanPathWarnings(origin string, s state, t task, rows []row) []planPathWarning {
	repoPath := ""
	if t.Repo != "" {
		cwd, _ := os.Getwd()
		cand := workflow.ResolveLocalRepoRoot(s.Repos[t.Repo].Path, cwd, workflow.IsRemoteOrigin(origin))
		if cand != "" {
			if info, err := os.Stat(cand); err == nil && info.IsDir() {
				repoPath = cand
			}
		}
	}
	var warnings []planPathWarning
	for i, r := range rows {
		partKeyStr := fmt.Sprintf("R%d", i+1)
		seen := map[string]bool{}
		for _, p := range r.Paths {
			if !strings.HasSuffix(p, "/") || seen[p] {
				continue
			}
			seen[p] = true
			if w, ok := evaluateBroadDirPath(s, t, rows, i, partKeyStr, p, repoPath); ok {
				warnings = append(warnings, w)
			}
		}
	}
	return warnings
}

func evaluateBroadDirPath(s state, t task, rows []row, rowIdx int, partKeyStr, dirPath, repoPath string) (planPathWarning, bool) {
	trimmed := strings.TrimSuffix(dirPath, "/")
	depth := strings.Count(trimmed, "/") + 1
	overlaps := findPlanDirOverlaps(s, t, rows, rowIdx, dirPath)
	fileCount, hasDir := 0, false
	if repoPath != "" {
		fileCount, hasDir = countDirRegularFiles(filepath.Join(repoPath, filepath.FromSlash(trimmed)), 50)
	}
	isBroad := len(overlaps) > 0 || depth == 1
	if !isBroad && depth == 2 {
		isBroad = !hasDir || fileCount >= 5
	}
	if !isBroad && depth >= 3 && hasDir && fileCount >= 10 {
		isBroad = true
	}
	if !isBroad {
		return planPathWarning{}, false
	}
	msg := fmt.Sprintf("широкий каталог %s в %s может блокировать параллельные задачи", dirPath, partKeyStr)
	switch {
	case len(overlaps) > 0:
		msg += fmt.Sprintf(" (пересекается с %s)", strings.Join(overlaps, ", "))
	case hasDir && fileCount >= 50:
		msg += " (50+ файлов)"
	case hasDir && fileCount > 0:
		msg += fmt.Sprintf(" (%d файлов)", fileCount)
	}
	return planPathWarning{
		Code:       "broad_directory_path",
		Part:       partKeyStr,
		Path:       dirPath,
		Message:    msg,
		FileCount:  fileCount,
		Overlaps:   overlaps,
		Suggestion: fmt.Sprintf("укажите точные пути файлов вместо каталога %s", dirPath),
	}, true
}

func findPlanDirOverlaps(s state, t task, rows []row, rowIdx int, dirPath string) []string {
	var overlaps []string
	scope := []string{dirPath}
	for _, other := range s.Data.Tasks {
		if other.ID == t.ID || other.Kind == "group" || other.State == "evidence_complete" || other.Closed() {
			continue
		}
		if t.Repo != "" && other.Repo != t.Repo {
			continue
		}
		for _, op := range other.Parts {
			activeOrPending := op.Unfinished() || op.State == "review" || (op.State == "accepted" && slices.Contains(op.Due, other.Repo))
			if !activeOrPending || len(op.Paths) == 0 {
				continue
			}
			if len(gitcheck.OverlappingPaths(scope, op.Paths)) > 0 {
				overlaps = appendUnique(overlaps, fmt.Sprintf("%s:%s", other.Key(), op.Key))
			}
		}
	}
	for j, otherRow := range rows {
		if j == rowIdx || len(otherRow.Paths) == 0 {
			continue
		}
		if len(gitcheck.OverlappingPaths(scope, otherRow.Paths)) > 0 {
			overlaps = appendUnique(overlaps, fmt.Sprintf("%s:R%d", t.Key(), j+1))
		}
	}
	slices.Sort(overlaps)
	return overlaps
}

func countDirRegularFiles(root string, limit int) (int, bool) {
	info, err := os.Stat(root)
	if err != nil || !info.IsDir() {
		return 0, false
	}
	count := 0
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			name := d.Name()
			if path != root && (name == ".git" || name == "node_modules") {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type().IsRegular() {
			count++
			if count >= limit {
				return fs.SkipAll
			}
		}
		return nil
	})
	return count, true
}

func resolvePlanRows(r *Context, s state, t task, parsed []parsedPlanRow) ([]row, error) {
	rows := make([]row, len(parsed))
	for i, item := range parsed {
		cur := item.row
		if !item.hasSource && i < len(t.Parts) {
			cur.Source = t.Parts[i].Source
		}
		for _, v := range item.rawInputs {
			ref, err := deskclient.ParseInputRef(s, v)
			if err != nil {
				if taskKey, _, ok := strings.Cut(strings.ToUpper(strings.TrimSpace(v)), ":"); ok && deskclient.TaskKey.MatchString(taskKey) {
					if hs, _, herr := r.Client.HydrateTaskFromSummary(r.Ctx, s, taskKey, false); herr == nil {
						s = hs
						ref, err = deskclient.ParseInputRef(s, v)
					}
				}
			}
			if err != nil {
				return nil, err
			}
			if slices.Contains(cur.Inputs, ref) {
				return nil, errors.New("повторная входная зависимость " + v)
			}
			cur.Inputs = append(cur.Inputs, ref)
		}
		rows[i] = cur
	}
	return rows, nil
}

func readSpec(name string) (string, error) {
	info, err := os.Lstat(name)
	if err != nil || !info.Mode().IsRegular() || !strings.EqualFold(filepath.Ext(name), ".md") {
		return "", errors.New("для -spec нужен обычный файл Markdown с расширением .md")
	}
	f, err := os.Open(name)
	if err != nil {
		return "", err
	}
	defer f.Close()
	const maxSpec = 32 << 10
	text, err := io.ReadAll(io.LimitReader(f, maxSpec+1))
	if err != nil || len(text) > maxSpec || !utf8.Valid(text) || strings.TrimSpace(string(text)) == "" || strings.ContainsRune(string(text), 0) {
		return "", errors.New("ожидается непустая спецификация UTF-8 до 32 КиБ")
	}
	return string(text), nil
}
