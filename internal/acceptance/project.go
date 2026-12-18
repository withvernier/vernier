// Package acceptance derives the task card and actionable reviews from the same facts.
package acceptance

import (
	"maps"
	"slices"
	"strings"
)

type Task struct {
	Criteria     map[string]int64
	Plan         string
	Draft        string
	PlanReviewed bool
	Questions    int
	Results      []Result
	Requests     []Review
}

type Result struct {
	ID           string
	Requirements []string
	Coverage     map[string]int64
	Submission   string
	Plan         string
	Verdict      string
	ReviewedBy   string
	Withdrawn    bool
	Incomplete   bool
}

type Review struct {
	Subject    string `json:"subject"`
	Action     string `json:"action"`
	Reviewer   string `json:"reviewer"`
	Plan       string `json:"plan"`
	Result     string `json:"result,omitempty"`
	Submission string `json:"submission,omitempty"`
}

type Criterion struct {
	Key       string `json:"key"`
	Required  int64  `json:"required"`
	Submitted int64  `json:"submitted"`
}

type Part struct {
	ID         string      `json:"id"`
	Submission string      `json:"submission,omitempty"`
	ReviewedBy string      `json:"reviewed_by,omitempty"`
	Criteria   []Criterion `json:"criteria"`
	State      string      `json:"state"`
}

type Card struct {
	Parts             []Part   `json:"results"`
	Accepted          int      `json:"accepted"`
	Required          int      `json:"required"`
	Uncovered         []string `json:"uncovered,omitempty"`
	Blockers          []string `json:"blockers,omitempty"`
	Inbox             []Review `json:"inbox"`
	DecisionsComplete bool     `json:"decisions_complete"`
}

const (
	Accepted  = "accepted"
	Awaiting  = "awaiting_review"
	Returned  = "returned"
	Stale     = "stale"
	Missing   = "not_submitted"
	Unknown   = "unknown"
	Withdrawn = "withdrawn"
)

func projectPart(criteria map[string]int64, r Result) Part {
	part := Part{ID: r.ID, Submission: r.Submission, ReviewedBy: r.ReviewedBy}
	missing := r.Incomplete || strings.TrimSpace(r.ID) == "" || r.Plan == "" || len(r.Requirements) == 0
	changed := false
	remaining := 0
	seen := map[string]bool{}
	for _, key := range r.Requirements {
		wanted, exists := criteria[key]
		got := r.Coverage[key]
		part.Criteria = append(part.Criteria, Criterion{key, wanted, got})
		if exists {
			remaining++
		}
		if seen[key] || strings.TrimSpace(key) == "" || got <= 0 || (exists && wanted <= 0) {
			missing = true
		}
		seen[key] = true
		if !exists || wanted != got {
			changed = true
		}
	}
	switch {
	case r.Withdrawn && remaining == 0 && !missing && len(criteria) > 0:
		part.State = Withdrawn
	case missing || r.Withdrawn || len(r.Coverage) != len(seen):
		part.State = Unknown
	case changed:
		part.State = Stale
	case r.Submission == "":
		part.State = Missing
	case r.Verdict == "":
		part.State = Awaiting
	case strings.TrimSpace(r.ReviewedBy) == "":
		part.State = Unknown
	case r.Verdict == "accept":
		part.State = Accepted
	case r.Verdict == "return":
		part.State = Returned
	default:
		part.State = Unknown
	}
	return part
}

// Project never uses the persisted task status or a legacy ready flag as evidence.
func Project(t Task) Card {
	c := Card{Parts: []Part{}, Inbox: []Review{}}
	if t.Plan == "" || !t.PlanReviewed {
		c.Blockers = append(c.Blockers, "missing_plan_approval")
	}
	if t.Draft != t.Plan {
		c.Blockers = append(c.Blockers, "unapproved_draft")
	}
	if len(t.Criteria) == 0 {
		c.Blockers = append(c.Blockers, "missing_criteria")
	}
	if t.Questions > 0 {
		c.Blockers = append(c.Blockers, "open_questions")
	}

	assigned := map[string]bool{}
	counts := make(map[string]int, len(t.Results))
	awaiting := make(map[string]Result)
	for _, r := range t.Results {
		counts[r.ID]++
	}
	for _, r := range t.Results {
		part := projectPart(t.Criteria, r)
		if counts[r.ID] != 1 {
			part.State = Unknown
		}
		c.Parts = append(c.Parts, part)
		if part.State == Withdrawn {
			continue
		}
		c.Required++
		if part.State == Accepted {
			c.Accepted++
		}
		for _, k := range r.Requirements {
			assigned[k] = true
		}
		if part.State == Awaiting {
			awaiting[r.ID] = r
		}
	}
	for _, req := range t.Requests {
		if strings.TrimSpace(req.Reviewer) == "" || req.Plan == "" {
			continue
		}
		switch req.Subject {
		case "plan":
			if req.Action == "approve" && req.Plan == t.Draft && req.Result == "" && req.Submission == "" {
				c.Inbox = append(c.Inbox, req)
			}
		case "result":
			r, ok := awaiting[req.Result]
			if ok && (req.Action == "accept" || req.Action == "return") && t.PlanReviewed && req.Plan == r.Plan && req.Submission == r.Submission {
				c.Inbox = append(c.Inbox, req)
			}
		}
	}
	if len(t.Requests) != len(c.Inbox) {
		c.Blockers = append(c.Blockers, "invalid_request")
	}
	if len(c.Inbox) > 0 {
		c.Blockers = append(c.Blockers, "pending_review")
	}
	for _, key := range slices.Sorted(maps.Keys(t.Criteria)) {
		if !assigned[key] {
			c.Uncovered = append(c.Uncovered, key)
		}
	}
	if len(c.Uncovered) > 0 {
		c.Blockers = append(c.Blockers, "unassigned_criteria")
	}
	if c.Accepted != c.Required {
		c.Blockers = append(c.Blockers, "outstanding_results")
	}
	c.DecisionsComplete = c.Required > 0 && len(c.Blockers) == 0
	return c
}
