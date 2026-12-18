package ctx

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"

	"vernier/internal/acceptance"
)

func sample(t *testing.T, name string) Snapshot {
	t.Helper()
	file, err := os.Open("../../examples/" + name + ".json")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	s, err := Read(file)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestOriginalWorkflow(t *testing.T) {
	for _, test := range []struct {
		name            string
		accepted, inbox int
		complete        bool
		first, second   string
	}{
		{"pending", 1, 1, false, "accepted", "awaiting_review"},
		{"approved", 2, 0, true, "accepted", "accepted"},
		{"changed", 1, 0, false, "stale", "accepted"},
	} {
		t.Run(test.name, func(t *testing.T) {
			r, err := Compare(sample(t, test.name))
			if err != nil {
				t.Fatal(err)
			}
			c := r.Card
			if c.DecisionsComplete != test.complete || c.Accepted != test.accepted || c.Required != 2 || len(c.Inbox) != test.inbox || c.Parts[0].State != test.first || c.Parts[1].State != test.second {
				t.Fatal(c)
			}
			if !slices.Contains(r.Gaps, "no_submission_check_link") {
				t.Fatal(r)
			}
			if slices.Contains(r.Differences, "continuity_acceptance") != test.complete {
				t.Fatal(r)
			}
		})
	}
}

func TestHistoryGaps(t *testing.T) {
	for label, edit := range map[string]func(*Workflow){
		"stale submission":   func(w *Workflow) { w.Events[4].Submission = "3" },
		"other result":       func(w *Workflow) { w.Events[4].Assignment = "reader" },
		"other plan":         func(w *Workflow) { w.Events[4].Version = "another" },
		"missing submission": func(w *Workflow) { delete(w.Submissions, "4") },
		"no coverage":        func(w *Workflow) { delete(w.Submissions["4"].Coverage, "R1") },
		"free text only":     func(w *Workflow) { w.Events[4].Operation = "answered" },
		"unknown revision":   func(w *Workflow) { delete(w.Revisions, "R1") },
		"stale plan":         func(w *Workflow) { w.Draft = "pending" },
		"missing history":    func(w *Workflow) { w.Events = w.Events[:8] },
		"superseded": func(w *Workflow) {
			w.Revision++
			w.Events = append(w.Events, Event{Operation: "submit", Actor: "owner", Version: w.Approved, Revision: 10, Assignment: "contract", Submission: "10"})
		},
	} {
		t.Run(label, func(t *testing.T) {
			s := sample(t, "approved")
			edit(s.Workflow)
			s.Continuity.Current = nil
			s.Continuity.Facts.Acceptance = "accepted"
			r, err := Compare(s)
			if err != nil || r.Card.DecisionsComplete || len(r.Differences) != 2 {
				t.Fatal(err, r)
			}
		})
	}
}

func TestLegacyCannotConferAcceptance(t *testing.T) {
	s, err := Read(strings.NewReader(`{"task_id":"task","workflow":{"approved":"v","draft":"v","ready":true,"versions":{"v":{"requirements":{"R1":"Contract"}}},"assignments":{"a":{"id":"a","requirements":["R1"],"version":"v","status":"accepted","result":"old-artifact"}},"events":[{"operation":"accept","evidence":"old-artifact"}]}}`))
	if err != nil {
		t.Fatal(err)
	}
	r, err := Compare(s)
	if err != nil || r.Card.DecisionsComplete || r.Card.Parts[0].State != acceptance.Unknown {
		t.Fatal(err, r)
	}
}

func TestStaleRequest(t *testing.T) {
	s := sample(t, "pending")
	s.Workflow.Pending.Submission = "4"
	r, err := Compare(s)
	if err != nil || len(r.Card.Inbox) != 0 || !slices.Contains(r.Card.Blockers, "invalid_request") {
		t.Fatal(err, r)
	}
}

func TestCrossTaskAndMixedStatus(t *testing.T) {
	for _, edit := range []func(*Snapshot){
		func(s *Snapshot) { s.Trace.Task.ID = "other" },
		func(s *Snapshot) { s.Continuity.ID = "other" },
		func(s *Snapshot) { s.Trace.Task.Status = "done" },
		func(s *Snapshot) { s.Continuity.Current.Revision++ },
		func(s *Snapshot) { s.Continuity.Current.Ref = "other" },
	} {
		s := sample(t, "approved")
		edit(&s)
		if _, err := Compare(s); err == nil {
			t.Fatal("mixed task accepted")
		}
	}
}

func TestIndependentScenarioEvidence(t *testing.T) {
	s := sample(t, "approved")
	var l SpecLink
	sha := strings.Repeat("a", 64)
	l.Link.Task = s.TaskID
	l.Link.Spec = "spec"
	l.Link.Revision = 2
	l.Link.SHA = sha
	l.Link.Scenarios = []string{"case"}
	l.Spec.ID = "spec"
	l.Spec.SHA = sha
	l.Spec.Revision = 2
	e := Evidence{Spec: "spec", SHA: sha, Revision: 2, Scenario: "case", State: "passing", Hash: strings.Repeat("b", 64)}
	l.Scenarios = []Scenario{{ID: "case", Verified: true, State: "passing", Evidence: &e}}
	s.Trace.Missing = false
	s.Trace.Links = []SpecLink{l}
	verify := func(state string) {
		t.Helper()
		r, err := Compare(s)
		if err != nil || len(r.Scenarios) != 1 || r.Scenarios[0].State != state || !r.Card.DecisionsComplete {
			t.Fatal(err, r)
		}
	}
	verify("passing")
	e.Revision = 1
	verify("stale")
	e.Revision = 2
	e.Spec = "other"
	verify("unknown")
	e.Spec = "spec"
	e.Hash = ""
	verify("unknown")
	e.State = "failing"
	l.Scenarios[0].State = "failing"
	l.Scenarios[0].Verified = false
	verify("failing")
	s.Trace.Links[0].Drift = true
	verify("stale")
	s.Trace.Links[0].Link.Task = "other"
	if _, err := Compare(s); err == nil {
		t.Fatal("cross-task link")
	}
}

func TestOutputDoesNotIncludeFreeText(t *testing.T) {
	s := sample(t, "approved")
	s.Workflow.Versions[s.Workflow.Approved].Requirements["R1"] = "secret text"
	r, err := Compare(s)
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	for _, str := range []string{"secret text", "contract-v1", "passed"} {
		if strings.Contains(string(b), str) {
			t.Fatal(str)
		}
	}
}
