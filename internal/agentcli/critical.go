package agentcli

type criticalLetter struct {
	PageSHA256 string `json:"page_sha256,omitempty"`
	Actor      string `json:"actor,omitempty"`
	DecidedAt  string `json:"decided_at,omitempty"`
	Part       string `json:"part"`
	Plan       int64  `json:"plan"`
	Before     string `json:"before"`
	Change     string `json:"change"`
	Allowed    bool   `json:"allowed"`
	Verdict    string `json:"verdict,omitempty"`
	Reason     string `json:"reason,omitempty"`
}

type criticalRef struct {
	Letter int64  `json:"letter,omitempty"`
	Status string `json:"status"`
}

// Only the server's current part projection can release a blocked run.
func (p part) criticalStep() string {
	if p.Critical == nil {
		return ""
	}
	switch p.Critical.Status {
	case "approved":
		return ""
	case "pending":
		return "wait_critical"
	case "returned", "renew":
		return "request_critical"
	case "unauthorized":
		return "check_authority"
	default:
		return "inspect"
	}
}

func (p part) unfinished() bool {
	switch p.State {
	case "missing", "stale", "resubmit", "returned":
		return true
	}
	return false
}

// A task can remain blocked even when its letter is not visible to the agent.
func (s *state) filterCriticalLinks() {
	visible := make(map[int64]string)
	for _, l := range s.Data.Letters {
		if l.Critical != nil && l.Private != nil && !*l.Private {
			visible[l.ID] = l.Task
		}
	}
	for _, t := range s.Data.Tasks {
		for _, p := range t.Parts {
			if p.Critical != nil && visible[p.Critical.Letter] != t.ID {
				p.Critical.Letter = 0
			}
		}
	}
}

func (c client) criticalBlocks(t task) []object {
	var blocks []object
	for _, p := range t.Parts {
		step := p.criticalStep()
		if step == "" {
			continue
		}
		block := object{"part": p.Key, "status": p.Critical.Status, "next": step}
		if id := p.Critical.Letter; id > 0 {
			block["letter"], block["url"] = id, c.link("msg", id)
		}
		blocks = append(blocks, block)
	}
	return blocks
}
