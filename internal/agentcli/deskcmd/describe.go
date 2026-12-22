package deskcmd

import (
	"fmt"
	"maps"
	"slices"

	"vernier/internal/agentcli/contextpack"
	"vernier/internal/agentcli/deskclient"
	"vernier/internal/agentcli/ops"
	"vernier/internal/agentcli/workflow"
)

func Describe(c deskclient.Client, t task, levels participation, project string) object {
	row := object{"task": t.Key(), "title": t.Title, "state": t.State, "kind": t.Kind, "plan": t.Plan, "verdict": t.Verdict, "request": t.Request}
	if t.UpdatedRev > 0 {
		row["updated_rev"] = t.UpdatedRev
	}
	pending := []string{}
	for _, r := range t.History {
		if r.Decision == "" && t.Current(r) {
			pending = append(pending, c.Link("review", r.ID))
		}
	}
	if t.State == "merge_due" {
		row["merge_url"] = c.Link("git", t.Number)
	}
	row["pending"] = pending
	if blocks := c.CriticalBlocks(t); len(blocks) > 0 {
		row["critical"] = blocks
		if levels != nil {
			levels["critical"] = "A3"
		}
	}
	if levels != nil {
		if len(pending) > 0 {
			levels["review"] = "A2"
		}
		if t.State == "merge_due" {
			levels["merge"] = "A4"
			if project != "" {
				levels["verify_git"] = "A0"
			}
		}
	}
	if len(t.Runs) > 0 {
		row["runs"] = t.Runs
	}
	if len(t.Handoffs) > 0 {
		row["handoffs"] = t.Handoffs
	}
	if rechecks := c.PendingRechecks(t); len(rechecks) > 0 {
		row["rechecks"] = rechecks
	}
	if t.ClosedStatus != "" {
		row["closed_status"] = t.ClosedStatus
	}
	if t.ClosedReason != "" {
		row["closed_reason"] = t.ClosedReason
	}
	if t.SupersededBy != "" {
		row["superseded_by"] = t.SupersededBy
	}
	if t.ClosedAt != "" {
		row["closed_at"] = t.ClosedAt
	}
	return row
}

func Brief(c deskclient.Client, s state) object {
	return BriefFor(c, s, "")
}

func BriefFor(c deskclient.Client, s state, holder string) object {
	levels := participation{}
	tasks := []object{}
	type merge struct {
		Repo   string   `json:"repo"`
		Target string   `json:"target"`
		SHA    string   `json:"sha"`
		URL    string   `json:"url"`
		Tasks  []string `json:"tasks"`
	}
	merges := []*merge{}
	groups := map[[3]string]*merge{}
	for _, t := range s.Data.Tasks {
		if t.Kind == "group" || t.State == "evidence_complete" || t.Closed() {
			continue
		}
		row := Describe(c, t, levels, s.Project)
		if t.State == "merge_due" {
			delete(row, "merge_url")
		}
		if s.Merges == nil && t.State == "merge_due" {
			for _, p := range t.Parts {
				sha := p.Commits[t.Repo]
				if sha == "" || p.State != "accepted" || !slices.Contains(p.Due, t.Repo) {
					continue
				}
				key := [3]string{t.Repo, t.Branch, sha}
				g := groups[key]
				if g == nil {
					g = &merge{Repo: t.Repo, Target: t.Branch, SHA: sha, URL: c.Origin + "/#git-" + sha}
					groups[key] = g
					merges = append(merges, g)
				}
				if !slices.Contains(g.Tasks, t.Key()) {
					g.Tasks = append(g.Tasks, t.Key())
				}
			}
		}
		tasks = append(tasks, row)
	}
	mail := []string{}
	for _, l := range s.Data.Letters {
		if l.Private == nil || *l.Private || l.Obsolete {
			continue
		}
		switch {
		case l.Critical != nil:
			if l.Critical.Verdict != "" || !l.Critical.Allowed {
				continue
			}
			levels["critical"] = "A3"
		case len(l.Options) > 0 && l.Answer == "":
			levels["clarify"] = "A1"
		case l.Status == "pending":
			levels["proposal"] = "A1"
		default:
			continue
		}
		mail = append(mail, c.Link("msg", l.ID))
	}
	result := object{
		"rev":           s.Data.Rev,
		"project":       s.Project,
		"tasks":         tasks,
		"mail":          mail,
		"decisions":     c.BriefDecisions(s),
		"merges":        merges,
		"participation": levels,
		"schedule":      workflow.BuildScheduleForOrigin(c.Origin, s, holder),
	}
	if s.Merges != nil {
		links := make([]object, 0, len(s.Merges))
		for _, plan := range s.Merges {
			g := maps.Clone(plan)
			g["url"] = c.Origin + "/#git-" + fmt.Sprint(g["sha"])
			links = append(links, g)
		}
		result["merges"] = links
	}
	contextpack.AttachBranchContext(result, s)
	if warnings := ops.CollectBriefDoctorWarnings(); len(warnings) > 0 {
		result["doctor_warnings"] = warnings
	}
	return result
}

func Show(c deskclient.Client, s state, t task) object {
	out := Describe(c, t, nil, s.Project)
	out["rev"], out["project"], out["parts"], out["history"] = s.Data.Rev, s.Project, t.Parts, t.History
	if checks := c.InputCheckHistory(t); len(checks) > 0 {
		out["input_checks"] = checks
	}
	if t.Repo != "" {
		out["repo"], out["branch"], out["path"] = t.Repo, t.Branch, s.Repos[t.Repo].Path
	}
	children := []string{}
	for _, other := range s.Data.Tasks {
		if other.Parent == t.ID {
			children = append(children, other.Key())
		}
		if t.Parent == other.ID {
			out["parent"] = other.Key()
		}
	}
	out["children"] = children
	materials := []source{}
	for _, d := range s.Data.Sources {
		for _, p := range t.Parts {
			if d.ID == p.Source {
				materials = append(materials, d)
				break
			}
		}
	}
	out["sources"] = materials
	mail := []object{}
	visible := s.VisibleLetters()
	for _, l := range s.Data.Letters {
		if l.Private != nil && !*l.Private && l.Task == t.ID {
			row := object{"id": l.ID, "thread": l.Thread, "url": c.Link("msg", l.ID), "status": deskclient.LetterStatus(l)}
			if visible[l.Parent] {
				row["parent"] = l.Parent
			}
			if crit := c.LetterCriterionView(l); crit != nil {
				row["criterion"] = crit
			}
			if l.Critical != nil {
				row["critical"], row["obsolete"], row["body"] = l.Critical, l.Obsolete, l.Body
			}
			mail = append(mail, row)
		}
	}
	out["mail"] = mail
	contextpack.AttachBranchContext(out, s)
	return out
}
