// Package merge checks the revisions and Git references captured in a merge plan.
package merge

import (
	"encoding/json"
	"fmt"
	"slices"

	"vernier/internal/desk/deskkit"
	"vernier/internal/gitcheck"
)

type taskSnapshot struct {
	ID         string `json:"id"`
	Number     int    `json:"number"`
	Repo       string `json:"repo"`
	Branch     string `json:"branch"`
	State      string `json:"state"`
	UpdatedRev int64  `json:"updated_rev"`
	Parts      []struct {
		Key     string            `json:"key"`
		State   string            `json:"state"`
		Request int64             `json:"request"`
		Commits map[string]string `json:"commits"`
		Due     []string          `json:"due"`
	} `json:"parts"`
}

// Snapshot represents the task revisions and pending requests in a Desk state projection.
type Snapshot struct {
	Rev   int64          `json:"rev"`
	Tasks []taskSnapshot `json:"tasks"`
}

// ValidateRevFloor rejects missing or future client revisions while permitting
// unrelated global desk_meta.rev advances when target task revisions and Git pins still match.
func ValidateRevFloor(inputRev, currentRev int64) error {
	if inputRev <= 0 || inputRev > currentRev {
		return deskkit.Stale
	}
	return nil
}

// ParseSnapshot decodes the projection using the same stale-state error as revision conflicts.
func ParseSnapshot(data json.RawMessage) (Snapshot, error) {
	var snap Snapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return Snapshot{}, deskkit.Stale
	}
	return snap, nil
}

// PendingRequests returns sorted, unique accepted requests for the selected commits.
// A task identified either by its key or by a pending commit can invalidate the plan.
func (snap Snapshot) PendingRequests(inputRev int64, plans ...gitcheck.Integration) ([]int64, error) {
	if err := ValidateRevFloor(inputRev, snap.Rev); err != nil {
		return nil, err
	}
	if len(plans) == 0 {
		return nil, deskkit.Stale
	}
	type targetKey struct {
		repo, branch string
	}
	expectedCodes := make(map[string]bool)
	commitByTarget := make(map[targetKey]map[string]bool)
	for _, p := range plans {
		if len(p.Tasks) == 0 || len(p.Commits) == 0 {
			return nil, deskkit.Stale
		}
		for _, code := range p.Tasks {
			expectedCodes[code] = true
		}
		key := targetKey{repo: p.Repo, branch: p.Target}
		commits := commitByTarget[key]
		if commits == nil {
			commits = make(map[string]bool, len(p.Commits))
			commitByTarget[key] = commits
		}
		for _, sha := range p.Commits {
			commits[sha] = true
		}
	}

	seenCodes := make(map[string]bool, len(expectedCodes))
	var requestIDs []int64
	for _, task := range snap.Tasks {
		code := fmt.Sprintf("VRN-%d", task.Number)
		byCode := expectedCodes[code]
		byCommit := false
		if commits := commitByTarget[targetKey{repo: task.Repo, branch: task.Branch}]; commits != nil {
			for _, part := range task.Parts {
				sha := part.Commits[task.Repo]
				if sha == "" || !commits[sha] {
					continue
				}
				if task.State != "evidence_complete" {
					byCommit = true
				}
				if task.State == "merge_due" && part.State == "accepted" && part.Request > 0 && slices.Contains(part.Due, task.Repo) {
					requestIDs = append(requestIDs, part.Request)
				}
			}
		}
		if !byCode && !byCommit {
			continue
		}
		if byCode {
			seenCodes[code] = true
		}
		if task.UpdatedRev > inputRev {
			return nil, deskkit.Stale
		}
	}
	if len(seenCodes) != len(expectedCodes) || len(requestIDs) == 0 {
		return nil, deskkit.Stale
	}
	slices.Sort(requestIDs)
	requestIDs = slices.Compact(requestIDs)
	return requestIDs, nil
}

func integrationPinsMatch(a, b gitcheck.Integration) bool {
	return a.Repo == b.Repo &&
		a.Target == b.Target &&
		a.TargetHead == b.TargetHead &&
		a.Source == b.Source &&
		a.SHA == b.SHA &&
		a.SyncHead == b.SyncHead &&
		a.UpdateCheckout == b.UpdateCheckout &&
		slices.Equal(a.Commits, b.Commits) &&
		slices.Equal(a.Tasks, b.Tasks)
}

// BatchPlansMatch compares plans by unique source branch, preserving commit and task order.
func BatchPlansMatch(liveSelected, prepared []gitcheck.Integration) bool {
	if len(liveSelected) != len(prepared) {
		return false
	}
	bySource := make(map[string]gitcheck.Integration, len(prepared))
	for _, p := range prepared {
		bySource[p.Source] = p
	}
	for _, live := range liveSelected {
		prev, ok := bySource[live.Source]
		if !ok || !integrationPinsMatch(live, prev) {
			return false
		}
	}
	return true
}
