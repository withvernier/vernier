package delivery

import (
	"fmt"

	"vernier/internal/agentcli/deskclient"
)

func Notices(c deskclient.Client, s deskclient.State) []Notice {
	return NoticesFor(c, s, nil)
}

func TaskNotices(c deskclient.Client, s deskclient.State, t deskclient.Task) []Notice {
	return NoticesFor(c, s, &t)
}

func NoticesFor(c deskclient.Client, s deskclient.State, only *deskclient.Task) []Notice {
	var items []Notice
	add := func(key string, item deskclient.Object, source any) {
		items = append(items, Notice{Key: key, Item: item, Hash: Fingerprint(source)})
	}
	tasks := map[string]string{}
	addTask := func(t deskclient.Task) {
		tasks[t.ID] = t.Key()
		item := deskclient.Object{"kind": "task", "task": t.Key(), "plan": t.Plan, "status": t.State, "url": c.Link("task", t.Number)}
		// Each review has its own identity, including superseded decisions.
		add(t.Key(), item, []any{t.ID, t.Title, t.Parent, t.State, t.Plan, t.Request, t.Verdict, t.Parts, t.Runs})
		for _, r := range t.History {
			item := c.ReviewSummary(t, r)
			add(fmt.Sprint("review-", r.ID), item, reviewNoticeHashSource(r, item["status"]))
			items[len(items)-1].DecidedAt = r.When
		}
	}
	if only != nil {
		addTask(*only)
	} else {
		for _, t := range s.Data.Tasks {
			addTask(t)
		}
	}
	visible := s.VisibleLetters()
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
		item := deskclient.Object{"kind": "letter", "letter": l.ID, "status": deskclient.LetterStatus(l), "url": c.Link("msg", l.ID)}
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

// reviewNoticeHashSource selects fields common to both summary and full detail
// task projections so hydrating a closed task does not re-deliver an acked review.
func reviewNoticeHashSource(r deskclient.Review, status any) []any {
	return []any{r.ID, r.Plan, r.Key, r.Decision, r.Reason, r.When, r.At, r.Ref, r.Proof, r.Checkout, status}
}
