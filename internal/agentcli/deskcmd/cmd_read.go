package deskcmd

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"vernier/internal/agentcli/contextpack"
	"vernier/internal/agentcli/deskclient"
	"vernier/internal/agentcli/workflow"
)

type BriefCmd struct {
	Holder    string   `help:"Имя агента-исполнителя для фильтрации."`
	Ready     bool     `help:"Компактная сводка готовых, активных и заблокированных частей с unblock_hint."`
	Schedule  bool     `help:"Включить полный раздел schedule без сжатия."`
	Full      bool     `help:"Включить полный вывод brief без сжатия schedule."`
	Compact   bool     `help:"Компактный вывод без дублирования задач в schedule и длинных списков путей."`
	ExtraArgs []string `arg:"" optional:"" help:"Не используется; для просмотра конкретной задачи выполните: vrn agent show VRN-N -compact."`
}

func (c *BriefCmd) Run(r *Context) error {
	if err := deskclient.CheckCommonFlagMistakes("brief", c.ExtraArgs); err != nil {
		return err
	}
	if len(c.ExtraArgs) > 0 {
		return deskclient.SubcommandUsageError("brief", "лишний аргумент: "+c.ExtraArgs[0])
	}
	s, err := r.Client.ReadSummary(r.Ctx)
	if err != nil {
		return err
	}
	holder := strings.TrimSpace(c.Holder)
	if c.Ready {
		res := BriefReady(*r.Client, s, holder)
		if c.Compact {
			res = compactBriefReady(res)
		}
		return r.WriteJSON(res, nil)
	}
	res := BriefFor(*r.Client, s, holder)
	if c.Compact {
		return r.WriteJSON(CompactBriefOutput(res), nil)
	}
	if !c.Full && !c.Schedule {
		if sched, ok := res["schedule"].(scheduleReport); ok {
			res["schedule"] = CompactBriefSchedule(sched)
		}
	}
	return r.WriteJSON(res, nil)
}

func CompactBriefSchedule(sched scheduleReport) object {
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

type ReadyPart struct {
	Task    string   `json:"task"`
	Part    string   `json:"part"`
	Title   string   `json:"title,omitempty"`
	Branch  string   `json:"branch,omitempty"`
	Paths   []string `json:"paths,omitempty"`
	Depends []string `json:"depends,omitempty"`
}

type ReadyActive struct {
	Task   string   `json:"task"`
	Part   string   `json:"part"`
	Run    int64    `json:"run"`
	Holder string   `json:"holder"`
	Branch string   `json:"branch"`
	Paths  []string `json:"paths,omitempty"`
}

type ReadyBlocked struct {
	Task          string   `json:"task"`
	Part          string   `json:"part"`
	Title         string   `json:"title,omitempty"`
	Branch        string   `json:"branch,omitempty"`
	Codes         []string `json:"codes"`
	ConflictPaths []string `json:"conflict_paths,omitempty"`
	BlockedBy     []string `json:"blocked_by,omitempty"`
	UnblockHint   string   `json:"unblock_hint,omitempty"`
}

func BriefReady(c deskclient.Client, s state, holder string) object {
	sched := workflow.BuildScheduleForOrigin(c.Origin, s, holder)
	ready := make([]ReadyPart, 0, len(sched.Compatible))
	for _, item := range sched.Compatible {
		ready = append(ready, ReadyPart{
			Task:    item.Task,
			Part:    item.Part,
			Title:   item.Title,
			Branch:  item.Branch,
			Paths:   slices.Clone(item.Paths),
			Depends: slices.Clone(item.Depends),
		})
	}
	active := make([]ReadyActive, 0, len(sched.Active))
	for _, act := range sched.Active {
		active = append(active, ReadyActive{
			Task:   act.Task,
			Part:   act.Part,
			Run:    act.Run,
			Holder: act.Holder,
			Branch: act.Branch,
			Paths:  slices.Clone(act.Paths),
		})
	}
	blocked := make([]ReadyBlocked, 0, len(sched.Waiting))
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
			"pending_decisions": len(c.BriefDecisions(s)),
			"pending_merges":    countPendingMerges(s),
		},
	}
	if holder != "" {
		out["holder"] = holder
	}
	contextpack.AttachBranchContext(out, s)
	return out
}

func compactWaitingPart(w scheduleWaiting) ReadyBlocked {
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
	return ReadyBlocked{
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
		if t.Kind == "group" || t.State != "merge_due" || t.Closed() {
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

type ShowCmd struct {
	Task    string `arg:"" help:"Ключ сущности: VRN-N, MAIL-N или review-N."`
	Compact bool   `help:"Компактный вывод без сырых тел планов в history и длинных списков путей."`
}

func (c *ShowCmd) Run(r *Context) error {
	target := strings.TrimSpace(c.Task)
	if id, ok := parseMailKey(target); ok {
		res, err := showLetterDetail(r.Ctx, r.Client, id)
		return r.WriteJSON(res, err)
	}
	if id, ok := parseReviewKey(target); ok {
		res, err := showReviewDetail(r.Ctx, r.Client, id)
		return r.WriteJSON(res, err)
	}
	if !deskclient.TaskKey.MatchString(target) {
		return errors.New(deskclient.UsageText)
	}
	s, t, err := r.Client.HydrateTask(r.Ctx, target, true)
	if err != nil {
		return err
	}
	res := Show(*r.Client, s, t)
	if c.Compact {
		res = compactShowOutput(res)
	}
	return r.WriteJSON(res, nil)
}

type NextCmd struct {
	Task    string `arg:"" help:"Ключ задачи VRN-N."`
	Compact bool   `help:"Компактный вывод без дублирующих и длинных списков полей."`
}

func (c *NextCmd) Run(r *Context) error {
	if !deskclient.TaskKey.MatchString(c.Task) {
		return errors.New(deskclient.UsageText)
	}
	s, t, err := r.Client.HydrateTask(r.Ctx, c.Task, true)
	if err != nil {
		return err
	}
	res, err := nextWithOptions(*r.Client, r.Ctx, s, t, c.Compact)
	return r.WriteJSON(res, err)
}

type ThreadCmd struct {
	Letter int64 `arg:"" help:"Номер письма."`
}

func (c *ThreadCmd) Run(r *Context) error {
	if c.Letter < 1 {
		return errors.New(deskclient.UsageText)
	}
	s, err := r.Client.ReadSummary(r.Ctx)
	if err != nil {
		return err
	}
	res, err := r.Client.Thread(s, c.Letter)
	return r.WriteJSON(res, err)
}

type ReviewCmd struct {
	Request int64  `arg:"" help:"Номер запроса ревью."`
	Part    string `help:"Часть плана для предварительной сверки, например R1."`
	Base    string `help:"Полный SHA базы для сверки с -sha."`
	SHA     string `name:"sha" help:"Полный SHA проверяемого коммита, вместе с -base."`
}

func (c *ReviewCmd) Run(r *Context) error {
	if c.Request < 1 {
		return errors.New(deskclient.UsageText)
	}
	s, err := readReviewState(r.Ctx, r.Client, c.Request)
	if err != nil {
		return err
	}
	if c.Part != "" || c.SHA != "" || c.Base != "" {
		result, err := c.CheckPlanForOrigin(r.Ctx, r.Client.Origin, s)
		return r.WriteJSON(result, err)
	}
	res, err := r.Client.Review(s, c.Request)
	return r.WriteJSON(res, err)
}

type SearchCmd struct {
	Query string `arg:"" help:"Поисковый запрос."`
}

func (c *SearchCmd) Run(r *Context) error {
	res, err := r.Client.Search(r.Ctx, c.Query)
	return r.WriteJSON(res, err)
}
