package coordinator

import (
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// PendingDelegation describes the control level supplied by Desk for the
// Chief packet. Delegable is a hint and never authorizes execution.
type PendingDelegation struct {
	A1, A2, A3 bool
}

type statePendingSnapshot struct {
	Tasks []struct {
		ID           string `json:"id"`
		Number       int    `json:"number"`
		Title        string `json:"title"`
		Repo         string `json:"repo"`
		Plan         int    `json:"plan"`
		ClosedStatus string `json:"closed_status"`
		History      []struct {
			ID         int64             `json:"id"`
			Plan       int               `json:"plan"`
			Key        string            `json:"key"`
			Decision   string            `json:"decision"`
			Commits    map[string]string `json:"commits"`
			ResultRisk *struct {
				Tier string `json:"tier"`
			} `json:"result_risk"`
		} `json:"history"`
	} `json:"tasks"`
	Letters []struct {
		ID                int64    `json:"id"`
		Title             string   `json:"title"`
		Status            string   `json:"status"`
		Private           bool     `json:"private"`
		Obsolete          bool     `json:"obsolete"`
		Imported          bool     `json:"imported"`
		Task              string   `json:"task"`
		Options           []string `json:"options"`
		Answer            string   `json:"answer"`
		RecommendedOption string   `json:"recommended_option"`
		RecommendReason   string   `json:"recommend_reason"`
		Critical          *struct {
			Part    string `json:"part"`
			Verdict string `json:"verdict"`
		} `json:"critical"`
		Provenance *struct {
			Integrity string `json:"integrity"`
		} `json:"provenance"`
	} `json:"letters"`
}

// PendingDecisionsFromState selects open A1–A3 decisions from a Desk snapshot.
// A malformed snapshot must not produce partial decisions.
func PendingDecisionsFromState(rawState json.RawMessage, allowed PendingDelegation) ([]ChiefPendingDecision, error) {
	var snap statePendingSnapshot
	if err := json.Unmarshal(rawState, &snap); err != nil {
		return nil, err
	}
	taskKeyByID := make(map[string]string, len(snap.Tasks))
	for _, t := range snap.Tasks {
		if t.Number > 0 {
			taskKeyByID[t.ID] = fmt.Sprintf("VRN-%d", t.Number)
		}
	}
	var out []ChiefPendingDecision
	for _, l := range snap.Letters {
		if l.Private || l.Obsolete {
			continue
		}
		d := ChiefPendingDecision{LetterID: l.ID, Title: l.Title, Integrity: "trusted"}
		untrusted := l.Imported || (l.Provenance != nil && strings.EqualFold(l.Provenance.Integrity, IntakeIntegrityUntrusted))
		if untrusted {
			d.Integrity = IntakeIntegrityUntrusted
		}
		switch {
		case l.Critical != nil && l.Critical.Verdict == "":
			d.Gate, d.Kind = "A3", "critical"
			d.TaskKey, d.PartKey = taskKeyByID[l.Task], l.Critical.Part
			d.Delegable = allowed.A3
		case len(l.Options) > 0 && l.Answer == "":
			d.Gate, d.Kind = "A1", "ask"
			d.TaskKey, d.Options = taskKeyByID[l.Task], l.Options
			d.RecommendedOption = l.RecommendedOption
			if !untrusted {
				d.RecommendReason = l.RecommendReason
			}
			d.Delegable = allowed.A1 && (allowed.A3 || !untrusted)
		case l.Status == "pending" && l.Critical == nil && len(l.Options) == 0:
			d.Gate, d.Kind = "A1", "proposal"
			d.Delegable = allowed.A1 && (allowed.A3 || !untrusted)
		default:
			continue
		}
		out = append(out, d)
	}
	for _, t := range snap.Tasks {
		if t.ClosedStatus != "" {
			continue
		}
		taskKey := taskKeyByID[t.ID]
		for _, r := range t.History {
			if r.Decision != "" || (t.Plan > 0 && r.Plan != t.Plan) {
				continue
			}
			kind, sha, tier := "plan", "", ""
			if r.Key != "" {
				kind = "submit"
				sha = strings.TrimSpace(r.Commits[t.Repo])
			}
			if r.ResultRisk != nil {
				tier = strings.TrimSpace(r.ResultRisk.Tier)
			}
			out = append(out, ChiefPendingDecision{
				Gate: "A2", Kind: kind, TaskKey: taskKey, PartKey: r.Key, RequestID: r.ID,
				Title: t.Title, RiskTier: tier, SHA: sha, Integrity: "trusted",
				Delegable: allowed.A2 && (allowed.A3 || tier != RiskHigh),
			})
		}
	}
	return out, nil
}

// SortPendingDecisions orders all gates, including A4 merges added by Desk,
// before the packet budget is applied. Critical decisions always come first.
func SortPendingDecisions(out []ChiefPendingDecision) {
	gateOrder := func(g string) int {
		switch g {
		case "A3":
			return 0
		case "A1":
			return 1
		case "A2":
			return 2
		case "A4":
			return 3
		default:
			return 4
		}
	}
	slices.SortFunc(out, func(a, b ChiefPendingDecision) int {
		return cmp.Or(
			cmp.Compare(gateOrder(a.Gate), gateOrder(b.Gate)),
			cmp.Compare(a.LetterID, b.LetterID),
			cmp.Compare(a.RequestID, b.RequestID),
			cmp.Compare(a.SHA, b.SHA),
		)
	})
}
