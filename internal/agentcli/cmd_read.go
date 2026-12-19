package agentcli

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"vernier/internal/gitcheck"
	"vernier/internal/openspec"
)

func init() {
	legacyBoolFlags["ready"] = true
	legacyBoolFlags["schedule"] = true
	legacyBoolFlags["full"] = true
	legacyBoolFlags["with-cursor"] = true
	legacyBoolFlags["compact"] = true
}

type BriefCmd struct {
	Holder    string   `help:"Имя агента-исполнителя для фильтрации."`
	Ready     bool     `help:"Компактная сводка готовых, активных и заблокированных частей с unblock_hint."`
	Schedule  bool     `help:"Включить полный раздел schedule без сжатия."`
	Full      bool     `help:"Включить полный вывод brief без сжатия schedule."`
	Compact   bool     `help:"Компактный вывод без дублирования задач в schedule и длинных списков путей."`
	ExtraArgs []string `arg:"" optional:"" help:"Не используется; для просмотра конкретной задачи выполните: vrn agent show VRN-N -compact."`
}

func (c *BriefCmd) Run(r *cliContext) error {
	if err := checkCommonFlagMistakes("brief", c.ExtraArgs); err != nil {
		return err
	}
	if len(c.ExtraArgs) > 0 {
		return subcommandUsageError("brief", "лишний аргумент: "+c.ExtraArgs[0])
	}
	s, err := r.client.read(r.ctx)
	if err != nil {
		return err
	}
	holder := strings.TrimSpace(c.Holder)
	if c.Ready {
		res := r.client.briefReady(s, holder)
		if c.Compact {
			res = compactBriefReady(res)
		}
		return r.writeJSON(res, nil)
	}
	res := r.client.briefFor(s, holder)
	if c.Compact {
		return r.writeJSON(compactBriefOutput(res), nil)
	}
	if !c.Full && !c.Schedule {
		if sched, ok := res["schedule"].(scheduleReport); ok {
			res["schedule"] = compactBriefSchedule(sched)
		}
	}
	return r.writeJSON(res, nil)
}

func compactBriefSchedule(sched scheduleReport) object {
	compatible := make([]object, 0, len(sched.Compatible))
	for _, p := range sched.Compatible {
		compatible = append(compatible, object{"task": p.Task, "part": p.Part, "title": excerpt(p.Title, 100), "paths_count": len(p.Paths)})
	}
	active := make([]object, 0, len(sched.Active))
	for _, a := range sched.Active {
		active = append(active, object{"task": a.Task, "part": a.Part, "run": a.Run, "holder": a.Holder, "branch": a.Branch})
	}
	waiting := make([]object, 0, len(sched.Waiting))
	for _, w := range sched.Waiting {
		row := object{"task": w.Task, "part": w.Part, "title": excerpt(w.Title, 100)}
		if w.UnblockHint != "" {
			row["unblock_hint"] = w.UnblockHint
		}
		if len(w.Reasons) > 0 {
			codes := make([]string, 0, len(w.Reasons))
			for _, r := range w.Reasons {
				codes = appendUnique(codes, r.Code)
			}
			row["codes"] = codes
		}
		waiting = append(waiting, row)
	}
	return object{
		"compact":    true,
		"compatible": compatible,
		"active":     active,
		"waiting":    waiting,
		"counts": object{
			"compatible":   len(sched.Compatible),
			"active":       len(sched.Active),
			"waiting":      len(sched.Waiting),
			"busy_holders": len(sched.BusyHolders),
		},
	}
}

type readyPart struct {
	Task    string   `json:"task"`
	Part    string   `json:"part"`
	Title   string   `json:"title,omitempty"`
	Branch  string   `json:"branch,omitempty"`
	Paths   []string `json:"paths,omitempty"`
	Depends []string `json:"depends,omitempty"`
}

type readyActive struct {
	Task   string   `json:"task"`
	Part   string   `json:"part"`
	Run    int64    `json:"run"`
	Holder string   `json:"holder"`
	Branch string   `json:"branch"`
	Paths  []string `json:"paths,omitempty"`
}

type readyBlocked struct {
	Task          string   `json:"task"`
	Part          string   `json:"part"`
	Title         string   `json:"title,omitempty"`
	Branch        string   `json:"branch,omitempty"`
	Codes         []string `json:"codes"`
	ConflictPaths []string `json:"conflict_paths,omitempty"`
	BlockedBy     []string `json:"blocked_by,omitempty"`
	UnblockHint   string   `json:"unblock_hint,omitempty"`
}

func (c client) briefReady(s state, holder string) object {
	sched := buildSchedule(s, holder)
	ready := make([]readyPart, 0, len(sched.Compatible))
	for _, item := range sched.Compatible {
		ready = append(ready, readyPart{
			Task:    item.Task,
			Part:    item.Part,
			Title:   item.Title,
			Branch:  item.Branch,
			Paths:   slices.Clone(item.Paths),
			Depends: slices.Clone(item.Depends),
		})
	}
	active := make([]readyActive, 0, len(sched.Active))
	for _, act := range sched.Active {
		active = append(active, readyActive{
			Task:   act.Task,
			Part:   act.Part,
			Run:    act.Run,
			Holder: act.Holder,
			Branch: act.Branch,
			Paths:  slices.Clone(act.Paths),
		})
	}
	blocked := make([]readyBlocked, 0, len(sched.Waiting))
	for _, w := range sched.Waiting {
		blocked = append(blocked, compactWaitingPart(w))
	}
	out := object{
		"mode":    "ready",
		"rev":     s.Data.Rev,
		"project": s.Project,
		"ready":   ready,
		"active":  active,
		"blocked": blocked,
		"counts": object{
			"ready":             len(ready),
			"active":            len(active),
			"blocked":           len(blocked),
			"pending_decisions": len(c.briefDecisions(s)),
			"pending_merges":    countPendingMerges(s),
		},
	}
	if holder != "" {
		out["holder"] = holder
	}
	attachBranchContext(out, s)
	return out
}

func compactWaitingPart(w scheduleWaiting) readyBlocked {
	codes := make([]string, 0, len(w.Reasons))
	var conflictPaths []string
	var blockedBy []string
	for _, r := range w.Reasons {
		codes = appendUnique(codes, r.Code)
		for _, p := range r.Paths {
			conflictPaths = appendUnique(conflictPaths, p)
		}
		switch {
		case r.Owner != nil:
			ref := fmt.Sprintf("%s:%s (%s)", r.Owner.Task, r.Owner.Part, r.Owner.Kind)
			if r.Owner.Holder != "" {
				ref = fmt.Sprintf("%s:%s (%s, %s)", r.Owner.Task, r.Owner.Part, r.Owner.Kind, r.Owner.Holder)
			}
			blockedBy = appendUnique(blockedBy, ref)
		case len(r.Depends) > 0:
			for _, dep := range r.Depends {
				blockedBy = appendUnique(blockedBy, dep)
			}
		case len(r.Providers) > 0:
			for _, prov := range r.Providers {
				blockedBy = appendUnique(blockedBy, w.Task+":"+prov)
			}
		case r.Letter > 0:
			blockedBy = appendUnique(blockedBy, fmt.Sprintf("msg-%d", r.Letter))
		}
	}
	slices.Sort(conflictPaths)
	return readyBlocked{
		Task:          w.Task,
		Part:          w.Part,
		Title:         w.Title,
		Branch:        w.Branch,
		Codes:         codes,
		ConflictPaths: conflictPaths,
		BlockedBy:     blockedBy,
		UnblockHint:   w.UnblockHint,
	}
}

func countPendingMerges(s state) int {
	if s.Merges != nil {
		return len(s.Merges)
	}
	seen := map[[3]string]bool{}
	for _, t := range s.Data.Tasks {
		if t.Kind == "group" || t.State != "merge_due" || t.closed() {
			continue
		}
		for _, p := range t.Parts {
			sha := p.Commits[t.Repo]
			if sha == "" || p.State != "accepted" || !slices.Contains(p.Due, t.Repo) {
				continue
			}
			seen[[3]string{t.Repo, t.Branch, sha}] = true
		}
	}
	return len(seen)
}

func buildUnblockHint(s state, t task, p part, reasons []scheduleReason, byKey map[string]task) string {
	var hints []string
	for _, r := range reasons {
		var h string
		switch r.Code {
		case "path_conflict", "pending_result":
			h = pathOverlapUnblockHint(s, t, p, r, byKey)
		case "openspec_not_ready":
			h = fmt.Sprintf("сначала примите части с файлами OpenSpec (%s): %s", strings.Join(r.Providers, ", "), strings.Join(r.Files, ", "))
		case "dependency":
			h = fmt.Sprintf("сначала примите зависимость %s (статус: %s)", strings.Join(r.Depends, ", "), r.Status)
		case "critical_l3":
			if r.Letter > 0 {
				h = fmt.Sprintf("дождитесь решения A3: vrn agent wait -letter %d -timeout 2m", r.Letter)
			} else {
				h = "дождитесь решения A3 по критическому изменению"
			}
		case "holder_busy":
			if r.Owner != nil {
				h = fmt.Sprintf("дождитесь завершения %s %s исполнителя %s или укажите свободный -holder", r.Owner.Task, r.Owner.Part, r.Holder)
			}
		case "git_unverified":
			h = fmt.Sprintf("проверьте ветку и основу запуска в Git: vrn agent next %s", t.key())
		}
		if h != "" {
			hints = appendUnique(hints, h)
		}
	}
	return strings.Join(hints, "; ")
}

func pathOverlapUnblockHint(s state, t task, p part, r scheduleReason, byKey map[string]task) string {
	if r.Owner == nil {
		return ""
	}
	ownerRef := fmt.Sprintf("%s %s", r.Owner.Task, r.Owner.Part)
	ownerPaths := lookupPartPaths(byKey, r.Owner.Task, r.Owner.Part)
	if len(ownerPaths) == 0 {
		ownerPaths = r.Paths
	}
	details := gitcheck.OverlapDetails(p.Paths, ownerPaths)
	var myBroadDirs, ownerBroadDirs, myFiles, ownerFiles []string
	for _, d := range details {
		if strings.HasSuffix(d.Left, "/") {
			myBroadDirs = appendUnique(myBroadDirs, d.Left)
		} else {
			myFiles = appendUnique(myFiles, d.Left)
		}
		if strings.HasSuffix(d.Right, "/") {
			ownerBroadDirs = appendUnique(ownerBroadDirs, d.Right)
		} else {
			ownerFiles = appendUnique(ownerFiles, d.Right)
		}
	}
	planCmd := fmt.Sprintf("vrn agent plan %s -rev %d -impact %s ...", t.key(), s.Data.Rev, p.Key)
	switch {
	case len(myBroadDirs) > 0 && len(ownerFiles) > 0:
		return fmt.Sprintf("сузьте каталог %s в %s %s до точных файлов (исключив %s, занято %s): %s",
			strings.Join(myBroadDirs, ", "), t.key(), p.Key, strings.Join(ownerFiles, ", "), ownerRef, planCmd)
	case len(myBroadDirs) > 0:
		return fmt.Sprintf("сузьте каталог %s в %s %s до точных файлов без пересечения с %s (%s): %s",
			strings.Join(myBroadDirs, ", "), t.key(), p.Key, ownerRef, strings.Join(ownerBroadDirs, ", "), planCmd)
	case len(ownerBroadDirs) > 0 && r.Owner.Kind == "compatible_part":
		ownerPlanCmd := fmt.Sprintf("vrn agent plan %s -rev %d -impact %s ...", r.Owner.Task, s.Data.Rev, r.Owner.Part)
		return fmt.Sprintf("сузьте широкий каталог %s в ещё не запущенной %s (исключив %s): %s",
			strings.Join(ownerBroadDirs, ", "), ownerRef, strings.Join(myFiles, ", "), ownerPlanCmd)
	case len(ownerBroadDirs) > 0:
		return fmt.Sprintf("путь %s перекрыт широким каталогом %s в %s; дождитесь завершения или сузьте область после освобождения",
			strings.Join(myFiles, ", "), strings.Join(ownerBroadDirs, ", "), ownerRef)
	case r.Owner.Kind == "active_run":
		return fmt.Sprintf("общий файл %s занят активным запуском %s (владелец: %s); дождитесь завершения или уберите его из %s %s (%s)",
			strings.Join(r.Paths, ", "), ownerRef, r.Owner.Holder, t.key(), p.Key, planCmd)
	case r.Owner.Kind == "pending_result":
		return fmt.Sprintf("общий файл %s занят ожидающим результатом %s; дождитесь слияния или исключите его из %s %s (%s)",
			strings.Join(r.Paths, ", "), ownerRef, t.key(), p.Key, planCmd)
	default:
		return fmt.Sprintf("общий файл %s с выбранной %s; выполняйте последовательно или разделите файлы в плане (%s)",
			strings.Join(r.Paths, ", "), ownerRef, planCmd)
	}
}

func lookupPartPaths(byKey map[string]task, taskRef, partKeyStr string) []string {
	t, ok := byKey[taskRef]
	if !ok {
		return nil
	}
	for _, p := range t.Parts {
		if p.Key == partKeyStr {
			return p.Paths
		}
	}
	return nil
}

func appendUnique(dst []string, item string) []string {
	if item == "" || slices.Contains(dst, item) {
		return dst
	}
	return append(dst, item)
}

type ShowCmd struct {
	Task    string `arg:"" help:"Ключ задачи VRN-N."`
	Compact bool   `help:"Компактный вывод без сырых тел планов в history и длинных списков путей."`
}

func (c *ShowCmd) Run(r *cliContext) error {
	s, t, err := r.readTask(c.Task)
	if err != nil {
		return err
	}
	res := r.client.show(s, t)
	if c.Compact {
		res = compactShowOutput(res)
	}
	return r.writeJSON(res, nil)
}

type NextCmd struct {
	Task    string `arg:"" help:"Ключ задачи VRN-N."`
	Compact bool   `help:"Компактный вывод без дублирующих и длинных списков полей."`
}

func (c *NextCmd) Run(r *cliContext) error {
	s, t, err := r.readTask(c.Task)
	if err != nil {
		return err
	}
	res, err := r.client.nextWithOptions(r.ctx, s, t, c.Compact)
	return r.writeJSON(res, err)
}

type ThreadCmd struct {
	Letter int64 `arg:"" help:"Номер письма."`
}

func (c *ThreadCmd) Run(r *cliContext) error {
	if c.Letter < 1 {
		return errors.New(usage)
	}
	s, err := r.client.read(r.ctx)
	if err != nil {
		return err
	}
	res, err := r.client.thread(s, c.Letter)
	return r.writeJSON(res, err)
}

type ReviewCmd struct {
	Request int64  `arg:"" help:"Номер запроса ревью."`
	Part    string `help:"Часть плана для предварительной сверки, например R1."`
	Base    string `help:"Полный SHA базы для сверки с -sha."`
	SHA     string `name:"sha" help:"Полный SHA проверяемого коммита, вместе с -base."`
}

func (c *ReviewCmd) Run(r *cliContext) error {
	if c.Request < 1 {
		return errors.New(usage)
	}
	s, err := r.client.read(r.ctx)
	if err != nil {
		return err
	}
	if c.Part != "" || c.SHA != "" || c.Base != "" {
		result, err := c.checkPlan(r.ctx, s)
		return r.writeJSON(result, err)
	}
	res, err := r.client.review(s, c.Request)
	return r.writeJSON(res, err)
}

type SearchCmd struct {
	Query string `arg:"" help:"Поисковый запрос."`
}

func (c *SearchCmd) Run(r *cliContext) error {
	res, err := r.client.search(r.ctx, c.Query)
	return r.writeJSON(res, err)
}

func parseArchTraceArgs(args []string) (full, includeTrace bool, key string, err error) {
	positionalOnly := false
	for _, arg := range args {
		if !positionalOnly {
			if arg == "--" {
				positionalOnly = true
				continue
			}
			if strings.HasPrefix(arg, "-") {
				name, val, hasEq := strings.Cut(strings.TrimLeft(arg, "-"), "=")
				parsed := true
				if hasEq {
					if parsed, err = strconv.ParseBool(val); err != nil {
						return false, false, "", fmt.Errorf("%s", usage)
					}
				}
				switch name {
				case "full", "verbose":
					full = parsed
				case "request-trace":
					includeTrace = parsed
				default:
					return false, false, "", fmt.Errorf("%s", usage)
				}
				continue
			}
		}
		if key != "" {
			return false, false, "", fmt.Errorf("%s", usage)
		}
		if arg == "" {
			return false, false, "", fmt.Errorf("укажите имя документа")
		}
		key = arg
	}
	return full, includeTrace, key, nil
}

func compactTraceADRs(adrs []openspec.ADR) []object {
	out := make([]object, 0, len(adrs))
	compactTitles := len(adrs) <= 8
	for _, a := range adrs {
		row := object{"id": a.ID, "status": a.Status}
		if compactTitles && a.Title != "" {
			row["title"] = excerpt(a.Title, 80)
		}
		out = append(out, row)
	}
	return out
}

func formatReflexionOutput(arch openspec.Architecture, report openspec.ReflexionReport, strict, full bool) object {
	if strict && report.OK && !full {
		return object{
			"ok":                 true,
			"observed_edges":     report.ObservedEdges,
			"convergences_count": len(report.Convergences),
			"divergences":        report.Divergences,
			"absences":           report.Absences,
			"uninstrumented":     report.Uninstrumented,
			"diagnostics":        report.Diagnostics,
		}
	}
	out := object{
		"ok":             report.OK,
		"observed_edges": report.ObservedEdges,
		"convergences":   report.Convergences,
		"divergences":    report.Divergences,
		"absences":       report.Absences,
		"uninstrumented": report.Uninstrumented,
		"diagnostics":    report.Diagnostics,
	}
	if violations := openspec.ViolationsFromReflexion(arch, report); len(violations) > 0 {
		out["violations"], out["remediation"] = violations, violations[0].Remediation
	}
	return out
}

func formatErosionOutput(report openspec.ErosionReport, includeBaseline, full bool) object {
	if full || includeBaseline {
		out := object{"ok": report.OK, "budget": report.Budget, "metrics": report.Metrics, "breakdown": report.Breakdown, "violations": report.Violations}
		if report.Base != nil {
			out["base"], out["baseline_violations"] = report.Base, report.BaselineViolations
		}
		if report.Remediation != nil {
			out["remediation"] = report.Remediation
		}
		return out
	}
	if report.OK {
		out := object{
			"ok": true,
			"metrics": object{
				"files_checked":   report.Metrics.FilesChecked,
				"files_ignored":   report.Metrics.FilesIgnored,
				"files_generated": report.Metrics.FilesGenerated,
				"functions":       report.Metrics.Functions,
				"max_func_lines":  report.Metrics.MaxFuncLines,
				"max_file_lines":  report.Metrics.MaxFileLines,
				"clone_ratio":     report.Metrics.CloneRatio,
			},
		}
		if report.Base != nil {
			out["base"] = report.Base
			out["baseline_violations_count"] = len(report.BaselineViolations)
		}
		return out
	}
	violations := make([]openspec.ErosionViolation, len(report.Violations))
	for i, v := range report.Violations {
		v.Remediation = nil
		violations[i] = v
	}
	out := object{"ok": false, "budget": report.Budget, "metrics": report.Metrics, "breakdown": report.Breakdown, "violations": violations}
	if report.Base != nil {
		out["base"] = report.Base
		out["baseline_violations_count"] = len(report.BaselineViolations)
	}
	if report.Remediation != nil {
		out["remediation"] = report.Remediation
	}
	return out
}
