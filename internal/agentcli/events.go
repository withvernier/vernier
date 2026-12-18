package agentcli

import (
	"encoding/json"
	"errors"
	"fmt"
)

func (s state) visibleLetters() map[int64]bool {
	ids := make(map[int64]bool)
	for _, l := range s.Data.Letters {
		if l.Private != nil && !*l.Private {
			ids[l.ID] = true
		}
	}
	return ids
}

func letterStatus(l letter) string {
	switch {
	case l.Obsolete:
		return "obsolete"
	case l.Critical != nil:
		if !l.Critical.Allowed {
			return "unauthorized"
		}
		if l.Critical.Verdict != "" {
			return l.Critical.Verdict
		}
		return "pending"
	case len(l.Options) > 0:
		if l.Answer != "" {
			return "answered"
		}
		return "pending"
	default:
		return l.Status
	}
}

func (c client) reviewSummary(t task, r review) object {
	status := r.Decision
	if !t.current(r) {
		status = "obsolete"
	} else if status == "" {
		status = "pending"
	}
	out := object{"kind": "review", "task": t.key(), "request": r.ID, "plan": r.Plan, "status": status, "url": c.link("review", r.ID)}
	if r.Key != "" {
		out["part"] = r.Key
	}
	if r.Decision != "" {
		out["decision"] = r.Decision
	}
	if r.Proof != "" {
		out["proof"] = r.Proof
	}
	return out
}

func (c client) review(s state, id int64) (object, error) {
	for _, t := range s.Data.Tasks {
		for _, r := range t.History {
			if r.ID != id {
				continue
			}
			out := c.reviewSummary(t, r)
			out["rev"], out["project"], out["current"] = s.Data.Rev, s.Project, t.current(r)
			out["body"], out["reason"], out["ref"] = r.Body, r.Reason, r.Ref
			out["at"], out["when"], out["commits"], out["checkout"] = r.At, r.When, r.Commits, r.Checkout
			// Only the original plan supplies evidence for an archived result.
			var planRows []row
			for _, plan := range t.History {
				if plan.Key != "" || plan.Plan != r.Plan || r.Key == "" && plan.ID != id {
					continue
				}
				out["plan_request"], out["spec"], out["files"] = plan.ID, plan.Spec, plan.Files
				if plan.OpenSpec != nil {
					out["openspec"] = plan.OpenSpec
				}
				if json.Unmarshal([]byte(plan.Body), &planRows) == nil {
					out["criteria"] = planRows
				}
				break
			}
			attachReviewEvidence(out, r, planRows)
			return out, nil
		}
	}
	return nil, errors.New("нет такого запроса решения")
}

type notice struct {
	key       string
	item      object
	hash      string
	decidedAt string
}

func (c client) notices(s state) []notice { return c.noticesFor(s, nil) }

func (c client) taskNotices(s state, t task) []notice { return c.noticesFor(s, &t) }

func (c client) noticesFor(s state, only *task) []notice {
	var items []notice
	add := func(key string, item object, source any) {
		items = append(items, notice{key: key, item: item, hash: fingerprint(source)})
	}
	tasks := map[string]string{}
	addTask := func(t task) {
		tasks[t.ID] = t.key()
		item := object{"kind": "task", "task": t.key(), "plan": t.Plan, "status": t.State, "url": c.link("task", t.Number)}
		// Each review has its own identity, including superseded decisions.
		add(t.key(), item, []any{t.ID, t.Title, t.Parent, t.State, t.Plan, t.Request, t.Verdict, t.Parts, t.Runs})
		for _, r := range t.History {
			item := c.reviewSummary(t, r)
			add(fmt.Sprint("review-", r.ID), item, []any{r, item["status"]})
			items[len(items)-1].decidedAt = r.When
		}
	}
	if only != nil {
		addTask(*only)
	} else {
		for _, t := range s.Data.Tasks {
			addTask(t)
		}
	}
	visible := s.visibleLetters()
	parentVisible := visible
	if only != nil {
		parentVisible = make(map[int64]bool)
		for _, l := range s.Data.Letters {
			if visible[l.ID] && only.ID != "" && l.Task == only.ID {
				parentVisible[l.ID] = true
			}
		}
	}
	for _, l := range s.Data.Letters {
		if !visible[l.ID] {
			continue
		}
		if only != nil && (only.ID == "" || l.Task != only.ID) {
			continue
		}
		item := object{"kind": "letter", "letter": l.ID, "status": letterStatus(l), "url": c.link("msg", l.ID)}
		if key := tasks[l.Task]; key != "" {
			item["task"] = key
		}
		if parentVisible[l.Parent] {
			item["parent"] = l.Parent
		}
		if q := l.Critical; q != nil {
			item["plan"], item["part"] = q.Plan, q.Part
		}
		add(fmt.Sprint("letter-", l.ID), item, l)
	}
	return items
}
