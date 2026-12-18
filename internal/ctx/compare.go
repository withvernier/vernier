package ctx

import (
	"fmt"
	"slices"
	"strings"

	"vernier/internal/acceptance"
)

type Snapshot struct {
	TaskID     string      `json:"task_id"`
	Workflow   *Workflow   `json:"workflow"`
	Continuity *Continuity `json:"continuity,omitempty"`
	Trace      *Trace      `json:"traceability,omitempty"`
}

type Continuity struct {
	ID      string `json:"task_id"`
	Status  string `json:"task_status"`
	Current *struct {
		Source   string `json:"source"`
		Revision int64  `json:"revision"`
		Ref      string `json:"snapshot_ref"`
	} `json:"current_snapshot"`
	Facts struct {
		Acceptance string `json:"acceptance_status"`
		Search     string `json:"search_availability"`
	} `json:"completion_facts"`
}

func (c Continuity) matches(w *Workflow) bool {
	if c.Current == nil {
		return true
	}
	var ref string
	switch c.Current.Source {
	case "workflow_approved":
		ref = w.Approved
	case "workflow_draft":
		ref = w.Draft
	case "workflow_pending":
		if w.Pending == nil {
			return false
		}
		ref = w.Pending.Version
	default:
		return true
	}
	return ref != "" && ref == c.Current.Ref && c.Current.Revision == w.Revision
}

type Comparison struct {
	TaskID      string          `json:"task_id"`
	Revision    int64           `json:"workflow_revision"`
	Ready       *bool           `json:"workflow_ready"`
	TaskStatus  string          `json:"task_status,omitempty"`
	Continuity  string          `json:"continuity_acceptance,omitempty"`
	Search      string          `json:"search_availability,omitempty"`
	Card        acceptance.Card `json:"card"`
	Scenarios   []ScenarioCheck `json:"scenarios"`
	Differences []string        `json:"differences"`
	Gaps        []string        `json:"gaps"`
}

func Compare(s Snapshot) (Comparison, error) {
	if strings.TrimSpace(s.TaskID) == "" || s.Workflow == nil || s.Workflow.Ready == nil {
		return Comparison{}, fmt.Errorf("ожидались task_id и workflow с полем ready")
	}
	w := s.Workflow
	card := acceptance.Project(w.task())
	out := Comparison{TaskID: s.TaskID, Revision: w.Revision, Ready: w.Ready, Card: card,
		Differences: []string{}, Gaps: []string{}, Scenarios: []ScenarioCheck{}}
	if *w.Ready != card.DecisionsComplete {
		out.Differences = append(out.Differences, "workflow_ready")
	}
	if c := s.Continuity; c != nil {
		if c.ID != s.TaskID {
			return Comparison{}, fmt.Errorf("continuity относится к другой задаче")
		}
		if !c.matches(w) {
			return Comparison{}, fmt.Errorf("continuity ссылается на другую редакцию workflow")
		}
		out.TaskStatus = c.Status
		out.Continuity = c.Facts.Acceptance
		out.Search = c.Facts.Search
		switch out.Continuity {
		case "accepted", "in_review", "in_progress":
			if (out.Continuity == "accepted") != card.DecisionsComplete {
				out.Differences = append(out.Differences, "continuity_acceptance")
			}
		default:
			out.Gaps = append(out.Gaps, "unknown_continuity")
		}
	} else {
		out.Gaps = append(out.Gaps, "missing_continuity")
	}
	if s.Trace == nil {
		out.Gaps = append(out.Gaps, "missing_traceability")
	} else {
		if s.Trace.Task.ID != s.TaskID {
			return Comparison{}, fmt.Errorf("traceability относится к другой задаче")
		}
		if out.TaskStatus != "" && s.Trace.Task.Status != "" && out.TaskStatus != s.Trace.Task.Status {
			return Comparison{}, fmt.Errorf("статус изменился между чтениями, повторите сравнение")
		}
		if s.Trace.Missing || len(s.Trace.Links) == 0 {
			out.Gaps = append(out.Gaps, "missing_spec_link")
		}
		for _, l := range s.Trace.Links {
			if l.Link.Task != s.TaskID {
				return Comparison{}, fmt.Errorf("связь спецификации относится к другой задаче")
			}
			if len(l.Link.Scenarios) == 0 {
				out.Gaps = append(out.Gaps, "no_declared_scenarios")
			}
			for _, id := range l.Link.Scenarios {
				check := ScenarioCheck{Repo: l.Spec.Repo, Spec: l.Link.Spec, Scenario: id, State: l.verify(id)}
				out.Scenarios = append(out.Scenarios, check)
			}
		}
	}
	if slices.ContainsFunc(card.Parts, func(p acceptance.Part) bool { return p.Submission != "" && p.State != acceptance.Withdrawn }) {
		out.Gaps = append(out.Gaps, "no_submission_check_link")
	}
	slices.Sort(out.Gaps)
	out.Gaps = slices.Compact(out.Gaps)
	slices.SortFunc(out.Scenarios, func(a, b ScenarioCheck) int {
		if a.Spec != b.Spec {
			return strings.Compare(a.Spec, b.Spec)
		}
		return strings.Compare(a.Scenario, b.Scenario)
	})
	return out, nil
}
