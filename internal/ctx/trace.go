package ctx

import "encoding/hex"

type Trace struct {
	Task struct {
		ID     string `json:"id"`
		Status string `json:"status"`
	} `json:"task"`
	Missing bool       `json:"missing_spec_link"`
	Links   []SpecLink `json:"spec_links"`
}

type SpecLink struct {
	Link struct {
		Task      string   `json:"task_id"`
		Spec      string   `json:"spec_id"`
		Revision  int64    `json:"spec_revision"`
		SHA       string   `json:"spec_sha256"`
		Scenarios []string `json:"scenario_ids"`
	} `json:"link"`
	Spec struct {
		ID       string `json:"id"`
		Repo     string `json:"repo_name"`
		Revision int64  `json:"current_revision"`
		SHA      string `json:"current_sha256"`
	} `json:"spec"`
	Legacy    bool       `json:"legacy_spec_id"`
	Drift     bool       `json:"revision_drifted"`
	Scenarios []Scenario `json:"scenarios"`
}

type Scenario struct {
	ID       string    `json:"scenario_id"`
	State    string    `json:"current_status"`
	Verified bool      `json:"verified_on_current_revision"`
	Evidence *Evidence `json:"current_evidence"`
}

type Evidence struct {
	Scenario string `json:"scenario_id"`
	Spec     string `json:"spec_id"`
	Revision int64  `json:"spec_revision"`
	SHA      string `json:"spec_sha256"`
	State    string `json:"status"`
	Hash     string `json:"evidence_hash"`
}

type ScenarioCheck struct {
	Repo     string `json:"repo,omitempty"`
	Spec     string `json:"spec_id"`
	Scenario string `json:"scenario_id"`
	State    string `json:"state"`
}

func sha256Hex(s string) bool {
	if len(s) != 64 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

func (l SpecLink) verify(id string) string {
	spec := l.Spec
	if l.Legacy || id == "" || spec.ID == "" || spec.ID != l.Link.Spec || !sha256Hex(spec.SHA) || spec.Revision < 1 {
		return "unknown"
	}
	if l.Drift || spec.SHA != l.Link.SHA || spec.Revision != l.Link.Revision {
		return "stale"
	}
	var current *Scenario
	for i := range l.Scenarios {
		if l.Scenarios[i].ID != id {
			continue
		}
		if current != nil {
			return "unknown"
		}
		current = &l.Scenarios[i]
	}
	if current == nil {
		return "unknown"
	}
	e := current.Evidence
	if e == nil {
		switch current.State {
		case "pending", "stale", "unverified":
			return current.State
		}
		return "unknown"
	}
	if e.Scenario != id || e.Spec != spec.ID || current.State != e.State {
		return "unknown"
	}
	if e.SHA != spec.SHA || e.Revision != spec.Revision {
		return "stale"
	}
	switch e.State {
	case "passing":
		if current.Verified && sha256Hex(e.Hash) {
			return "passing"
		}
	case "failing", "pending":
		return e.State
	}
	return "unknown"
}
