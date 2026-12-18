// Package ctx converts read-only CTX API responses to acceptance facts.
package ctx

import (
	"maps"
	"slices"
	"strconv"
	"strings"

	"vernier/internal/acceptance"
)

// Only fields used in the comparison are decoded. Free-text check reports are never evidence.
type Workflow struct {
	Revision    int64                 `json:"revision"`
	Ready       *bool                 `json:"ready"`
	Approved    string                `json:"approved"`
	Draft       string                `json:"draft"`
	Revisions   map[string]int64      `json:"requirement_revisions"`
	Versions    map[string]Version    `json:"versions"`
	Assignments map[string]Assignment `json:"assignments"`
	Submissions map[string]Submission `json:"submissions"`
	Events      []Event               `json:"events"`
	Pending     *Request              `json:"pending"`
}

type Version struct {
	Requirements map[string]string `json:"requirements"`
	Questions    []struct {
		Blocking   bool   `json:"blocking"`
		Resolution string `json:"resolution"`
	} `json:"questions"`
}

type Assignment struct {
	ID           string           `json:"id"`
	Status       string           `json:"status"`
	Version      string           `json:"version"`
	Submission   string           `json:"submission_id"`
	Requirements []string         `json:"requirements"`
	Coverage     map[string]int64 `json:"coverage"`
}

type Submission struct {
	ID         string           `json:"id"`
	Assignment string           `json:"assignment_id"`
	Version    string           `json:"version"`
	Actor      string           `json:"actor"`
	Coverage   map[string]int64 `json:"coverage"`
}

type Event struct {
	Revision   int64            `json:"revision"`
	Actor      string           `json:"actor"`
	Operation  string           `json:"operation"`
	Assignment string           `json:"assignment"`
	Submission string           `json:"submission_id"`
	Version    string           `json:"version"`
	Revisions  map[string]int64 `json:"requirement_revisions"`
}

type Request struct {
	Action     string `json:"action"`
	Reviewer   string `json:"reviewer"`
	Version    string `json:"version"`
	Assignment string `json:"assignment"`
	Submission string `json:"submission_id"`
}

type history struct {
	plan        Event
	latest      map[string]string
	complete    bool
	submissions map[string]Event
	decisions   map[string]Event
	invalid     map[string]bool
}

// The workflow revision that created a submission is its ID in CTX.
func (w Workflow) history() history {
	h := history{
		submissions: map[string]Event{}, decisions: map[string]Event{},
		invalid: map[string]bool{}, latest: map[string]string{},
		complete: int64(len(w.Events)) == w.Revision,
	}
	var plan Event
	var last int64
	for _, e := range w.Events {
		if e.Revision != last+1 {
			h.complete = false
		}
		if e.Revision <= last || e.Revision > w.Revision || strings.TrimSpace(e.Actor) == "" {
			h.complete = false
			h.invalid[e.Submission] = true
			if e.Operation == "approve" {
				plan = Event{}
			}
			continue
		}
		last = e.Revision
		switch e.Operation {
		case "approve":
			plan = e
		case "assign":
			delete(h.latest, e.Assignment)
		case "submit":
			if e.Submission != strconv.FormatInt(e.Revision, 10) {
				h.invalid[e.Submission] = true
			}
			h.submissions[e.Submission] = e
			h.latest[e.Assignment] = e.Submission
		case "accept", "return":
			s, ok := h.submissions[e.Submission]
			if !ok || s.Assignment != e.Assignment || s.Version != e.Version || h.decisions[e.Submission].Operation != "" {
				h.invalid[e.Submission] = true
			}
			h.decisions[e.Submission] = e
		}
	}
	if plan.Version == w.Approved && h.complete {
		h.plan = plan
	}
	return h
}

func (w Workflow) task() acceptance.Task {
	h := w.history()
	current, ok := w.Versions[w.Approved]
	task := acceptance.Task{Criteria: map[string]int64{}, Plan: w.Approved, Draft: w.Draft,
		PlanReviewed: ok && w.Approved != "" && h.plan.Operation == "approve"}
	for k, text := range current.Requirements {
		n := w.Revisions[k]
		if strings.TrimSpace(text) == "" || h.plan.Revisions[k] != n {
			n = 0
		}
		task.Criteria[k] = n
	}
	for _, q := range current.Questions {
		if q.Blocking && strings.TrimSpace(q.Resolution) == "" {
			task.Questions++
		}
	}
	for _, id := range slices.Sorted(maps.Keys(w.Assignments)) {
		a := w.Assignments[id]
		r := acceptance.Result{ID: id, Plan: a.Version, Requirements: a.Requirements, Coverage: a.Coverage, Submission: a.Submission, Withdrawn: a.Status == "withdrawn"}
		_, known := w.Versions[a.Version]
		r.Incomplete = id != a.ID || !known || h.latest[id] != a.Submission
		if a.Submission != "" {
			sub, found := w.Submissions[a.Submission]
			created := h.submissions[a.Submission]
			decision := h.decisions[a.Submission]
			r.Incomplete = r.Incomplete || !found || sub.ID != a.Submission || sub.Assignment != id || sub.Version != a.Version ||
				!maps.Equal(sub.Coverage, a.Coverage) || created.Assignment != id || created.Version != a.Version ||
				sub.Actor == "" || created.Actor != sub.Actor || h.invalid[a.Submission]
			r.Coverage = sub.Coverage
			r.Verdict = decision.Operation
			r.ReviewedBy = decision.Actor
		}
		switch a.Status {
		case "assigned":
			r.Incomplete = r.Incomplete || a.Submission != ""
		case "review":
			r.Incomplete = r.Incomplete || r.Verdict != "" || a.Submission == ""
		case "returned":
			r.Incomplete = r.Incomplete || r.Verdict != "return"
		case "accepted":
			r.Incomplete = r.Incomplete || r.Verdict != "accept"
		case "withdrawn":
		case "revisit":
			// Unexplained revisits cannot reactivate an old acceptance.
			changed := slices.ContainsFunc(r.Requirements, func(k string) bool { return task.Criteria[k] != r.Coverage[k] })
			r.Incomplete = r.Incomplete || !changed
		default:
			r.Incomplete = true
		}
		task.Results = append(task.Results, r)
	}
	if p := w.Pending; p != nil {
		subject := ""
		switch p.Action {
		case "approve":
			if _, ok := w.Versions[p.Version]; ok {
				subject = "plan"
			}
		case "accept", "return":
			subject = "result"
		}
		task.Requests = []acceptance.Review{{Subject: subject, Action: p.Action, Reviewer: p.Reviewer, Plan: p.Version, Result: p.Assignment, Submission: p.Submission}}
	}
	return task
}
