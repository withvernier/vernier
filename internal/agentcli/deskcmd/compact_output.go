package deskcmd

import (
	"fmt"
	"maps"
	"vernier/internal/agentcli/contextpack"
)

const CompactPathsThreshold = 3

func CompactBriefOutput(res object) object {
	out := maps.Clone(res)
	out["compact"] = true
	if tasks, ok := res["tasks"].([]object); ok {
		out["tasks"] = compactBriefTasks(tasks)
	}
	if sched, ok := res["schedule"].(scheduleReport); ok {
		out["schedule"] = compactBriefScheduleMinimal(sched)
	}
	return out
}

func compactBriefTasks(tasks []object) []object {
	out := make([]object, 0, len(tasks))
	for _, row := range tasks {
		item := object{
			"task":    row["task"],
			"title":   excerpt(fmt.Sprint(row["title"]), 120),
			"state":   row["state"],
			"plan":    row["plan"],
			"verdict": row["verdict"],
			"request": row["request"],
		}
		if kind, ok := row["kind"].(string); ok && kind != "" && kind != "work" {
			item["kind"] = kind
		}
		if pending, ok := row["pending"].([]string); ok && len(pending) > 0 {
			item["pending"] = pending
		}
		if runs, ok := row["runs"].([]binding); ok && len(runs) > 0 {
			item["runs"] = compactRuns(runs)
		}
		if handoffs, ok := row["handoffs"].([]handoff); ok && len(handoffs) > 0 {
			item["handoffs_count"] = len(handoffs)
		}
		for _, k := range []string{"critical", "rechecks", "closed_status", "superseded_by"} {
			if v, ok := row[k]; ok {
				item[k] = v
			}
		}
		out = append(out, item)
	}
	return out
}

func compactBriefScheduleMinimal(sched scheduleReport) object {
	compatible := make([]object, 0, len(sched.Compatible))
	for _, p := range sched.Compatible {
		row := object{"task": p.Task, "part": p.Part, "paths_count": len(p.Paths)}
		if len(p.Depends) > 0 {
			row["depends"] = p.Depends
		}
		compatible = append(compatible, row)
	}
	active := make([]object, 0, len(sched.Active))
	for _, a := range sched.Active {
		active = append(active, object{
			"task":        a.Task,
			"part":        a.Part,
			"run":         a.Run,
			"holder":      a.Holder,
			"branch":      a.Branch,
			"paths_count": len(a.Paths),
		})
	}
	waiting := make([]object, 0, len(sched.Waiting))
	for _, w := range sched.Waiting {
		row := object{"task": w.Task, "part": w.Part, "paths_count": len(w.Paths)}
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

func compactBriefReady(res object) object {
	out := maps.Clone(res)
	out["compact"] = true
	if ready, ok := res["ready"].([]ReadyPart); ok {
		rows := make([]object, 0, len(ready))
		for _, item := range ready {
			row := object{"task": item.Task, "part": item.Part, "title": excerpt(item.Title, 100), "paths_count": len(item.Paths)}
			if len(item.Depends) > 0 {
				row["depends"] = item.Depends
			}
			rows = append(rows, row)
		}
		out["ready"] = rows
	}
	if active, ok := res["active"].([]ReadyActive); ok {
		rows := make([]object, 0, len(active))
		for _, act := range active {
			rows = append(rows, object{"task": act.Task, "part": act.Part, "run": act.Run, "holder": act.Holder, "branch": act.Branch, "paths_count": len(act.Paths)})
		}
		out["active"] = rows
	}
	if blocked, ok := res["blocked"].([]ReadyBlocked); ok {
		rows := make([]object, 0, len(blocked))
		for _, b := range blocked {
			row := object{"task": b.Task, "part": b.Part, "codes": b.Codes}
			if len(b.BlockedBy) > 0 {
				row["blocked_by"] = b.BlockedBy
			}
			if len(b.ConflictPaths) > 0 {
				row["conflict_paths_count"] = len(b.ConflictPaths)
			}
			if b.UnblockHint != "" {
				row["unblock_hint"] = excerpt(b.UnblockHint, 120)
			}
			rows = append(rows, row)
		}
		out["blocked"] = rows
	}
	return out
}

func compactShowOutput(res object) object {
	out := maps.Clone(res)
	out["compact"] = true
	if history, ok := res["history"].([]review); ok {
		out["history"] = compactShowHistory(history)
	}
	if parts, ok := res["parts"].([]part); ok {
		out["parts"] = compactShowParts(parts)
	}
	if sources, ok := res["sources"].([]source); ok {
		out["sources"] = compactShowSources(sources)
	}
	if mail, ok := res["mail"].([]object); ok {
		out["mail"] = compactShowMail(mail)
	}
	if runs, ok := res["runs"].([]binding); ok && len(runs) > 0 {
		out["runs"] = compactRuns(runs)
	}
	return out
}

func compactShowHistory(history []review) []object {
	out := make([]object, 0, len(history))
	for _, r := range history {
		kind, title := "plan", fmt.Sprintf("План v%d (#review-%d)", r.Plan, r.ID)
		if r.Key != "" {
			kind, title = "result", fmt.Sprintf("Часть %s (#review-%d)", r.Key, r.ID)
		}
		status := r.Decision
		if status == "" {
			status = "pending"
		}
		row := object{
			"id":     r.ID,
			"kind":   kind,
			"plan":   r.Plan,
			"title":  title,
			"status": status,
		}
		if r.Key != "" {
			row["key"] = r.Key
		}
		if r.Decision != "" {
			row["decision"] = r.Decision
		}
		if r.At != "" {
			row["at"] = r.At
		}
		if r.When != "" {
			row["when"] = r.When
		}
		if r.Reason != "" {
			row["reason"] = excerpt(r.Reason, 160)
		}
		if r.OpenSpec != nil && r.OpenSpec.Change != "" {
			row["change"] = r.OpenSpec.Change
		}
		if len(r.Body) > 0 {
			row["body_bytes"] = len(r.Body)
		}
		if len(r.Evidence) > 0 {
			row["evidence_count"] = len(r.Evidence)
		}
		if len(r.DiffComments) > 0 {
			row["diff_comments_count"] = len(r.DiffComments)
		}
		out = append(out, row)
	}
	return out
}

func compactShowParts(parts []part) []object {
	out := make([]object, 0, len(parts))
	for _, p := range parts {
		row := object{
			"key":     p.Key,
			"state":   p.State,
			"version": p.Version,
		}
		if p.Text != "" {
			row["text"] = excerpt(p.Text, 300)
		}
		if len(p.Paths) > 0 {
			row["paths_count"] = len(p.Paths)
			if len(p.Paths) <= CompactPathsThreshold {
				row["paths"] = p.Paths
			} else {
				row["paths"] = p.Paths[:CompactPathsThreshold]
			}
		}
		if p.Request > 0 {
			row["request"] = p.Request
		}
		if len(p.Depends) > 0 {
			row["depends"] = p.Depends
		}
		if len(p.RequiredChecks) > 0 {
			row["required_checks"] = p.RequiredChecks
		}
		if len(p.ChecksDue) > 0 {
			row["checks_due"] = p.ChecksDue
		}
		if len(p.Due) > 0 {
			row["due"] = p.Due
		}
		if len(p.Commits) > 0 {
			row["commits"] = p.Commits
		}
		if p.Reason != "" {
			row["reason"] = excerpt(p.Reason, 200)
		}
		if p.Critical != nil {
			row["critical"] = p.Critical
		}
		if len(p.DiffComments) > 0 {
			row["diff_comments_count"] = len(p.DiffComments)
		}
		out = append(out, row)
	}
	return out
}

func compactShowSources(sources []source) []object {
	out := make([]object, 0, len(sources))
	for _, src := range sources {
		row := object{"id": src.ID, "title": excerpt(src.Title, 120)}
		if src.Revision != "" {
			row["revision"] = src.Revision
		}
		if src.Digest != "" {
			row["digest"] = contextpack.ShortRef(src.Digest)
		}
		if len(src.Body) > 0 {
			row["body_bytes"] = len(src.Body)
		}
		out = append(out, row)
	}
	return out
}

func compactShowMail(mail []object) []object {
	out := make([]object, 0, len(mail))
	for _, row := range mail {
		item := maps.Clone(row)
		if body, ok := item["body"].(string); ok {
			delete(item, "body")
			if len(body) > 0 {
				item["body_bytes"] = len(body)
			}
		}
		out = append(out, item)
	}
	return out
}

func CompactNextOutput(res object) object {
	out := maps.Clone(res)
	out["compact"] = true
	if title, ok := out["title"].(string); ok {
		out["title"] = excerpt(title, 100)
	}
	delete(out, "plan_url")
	if wait, ok := out["merge_wait"].(*MergeWait); ok {
		short := *wait
		short.Accepted = make([]WaitingResult, len(wait.Accepted))
		for i, result := range wait.Accepted {
			result.SHA = contextpack.ShortRef(result.SHA)
			short.Accepted[i] = result
		}
		short.ChecksDue = nil
		short.CheckCounts = make(map[string]int, len(wait.ChecksDue))
		for key, checks := range wait.ChecksDue {
			short.CheckCounts[key] = len(checks)
		}
		out["merge_wait"] = &short
	}
	if levels, ok := out["participation"].(participation); ok && len(levels) == 0 {
		delete(out, "participation")
	}
	if pending, ok := out["pending"].([]string); ok && len(pending) == 0 {
		delete(out, "pending")
	}
	if reviews, ok := out["reviews"].([]int64); ok && len(reviews) == 0 {
		delete(out, "reviews")
	}
	if parts, ok := out["parts"].([]object); ok {
		compactParts := make([]object, 0, len(parts))
		for _, p := range parts {
			paths, _ := p["paths"].([]string)
			compactParts = append(compactParts, object{"key": p["key"], "paths_count": len(paths)})
		}
		out["parts"] = compactParts
	}
	if runs, ok := out["runs"].([]binding); ok && len(runs) > 0 {
		out["runs"] = compactRuns(runs)
	}
	if checkout, ok := out["checkout"].(object); ok && checkout != nil {
		shortCheckout := object{}
		for _, k := range []string{"branch", "dirty", "staged"} {
			if v, ok := checkout[k]; ok {
				shortCheckout[k] = v
			}
		}
		if head, ok := checkout["head"].(string); ok && head != "" {
			shortCheckout["head"] = contextpack.ShortRef(head)
		}
		out["checkout"] = shortCheckout
	}
	if drift, ok := out["plan_path_drift"].(object); ok && drift != nil {
		shortDrift := maps.Clone(drift)
		delete(shortDrift, "parts")
		out["plan_path_drift"] = shortDrift
	}
	if sources, ok := out["sources"].([]object); ok && len(sources) > 0 {
		shortSources := make([]object, 0, len(sources))
		for _, s := range sources {
			item := object{}
			for _, k := range []string{"id", "part", "title", "status"} {
				if v, ok := s[k]; ok {
					item[k] = v
				}
			}
			shortSources = append(shortSources, item)
		}
		out["sources"] = shortSources
	}
	return out
}

func compactRuns(runs []binding) []object {
	out := make([]object, 0, len(runs))
	for _, u := range runs {
		row := object{"id": u.ID, "part": u.Part, "branch": u.Branch}
		if u.Holder != "" {
			row["holder"] = u.Holder
		}
		out = append(out, row)
	}
	return out
}
