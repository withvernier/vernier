// Package mail composes the authorized Desk snapshot and workflow HTTP endpoints.
package mail

import (
	"context"
	"encoding/json"

	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/project"
	"vernier/internal/desk/reviewpolicy"
	"vernier/internal/gitcheck"
)

// StateSnapshot is the typed response returned by GET /api/state.
type StateSnapshot struct {
	Projects       []project.ProjectEntry              `json:"projects,omitempty"`
	ProjectID      string                              `json:"projectId,omitempty"`
	RepositoryID   string                              `json:"repositoryId,omitempty"`
	BaseBranch     string                              `json:"base_branch,omitempty"`
	ActiveBranch   string                              `json:"active_branch,omitempty"`
	CheckoutBranch string                              `json:"checkout_branch,omitempty"`
	CheckoutDirty  bool                                `json:"checkout_dirty,omitempty"`
	Merges         []gitcheck.Integration              `json:"merges"`
	Unblocks       map[string]DecisionUnblocks         `json:"unblocks"`
	Risks          map[string]reviewpolicy.RiskProfile `json:"risks,omitempty"`
	Project        string                              `json:"project"`
	Data           json.RawMessage                     `json:"data"`
	Repos          map[string]gitcheck.Repository      `json:"repos"`
	Scope          string                              `json:"scope"`
	MergeOrigin    string                              `json:"mergeOrigin,omitempty"`
}

// State reads current project metadata on every request, including after a branch switch.
type State struct {
	Read          func(context.Context) (json.RawMessage, error)
	FilterAgent   func(json.RawMessage) (json.RawMessage, error)
	Priorities    func(json.RawMessage) (json.RawMessage, error)
	MergeWarnings func(json.RawMessage, map[string]gitcheck.Repository) (json.RawMessage, error)
	Metadata      func(context.Context) StateSnapshot
	Integrations  func(context.Context, json.RawMessage) []gitcheck.Integration
	Policy        func() reviewpolicy.RiskPolicy
}

func (s State) Snapshot(ctx context.Context) (StateSnapshot, error) {
	raw, err := s.Read(ctx)
	if err != nil {
		return StateSnapshot{}, err
	}
	if !deskkit.PrincipalFromContext(ctx).IsOperator() {
		raw, err = s.FilterAgent(raw)
		if err != nil {
			return StateSnapshot{}, err
		}
	}
	raw, err = s.Priorities(raw)
	if err != nil {
		return StateSnapshot{}, err
	}
	snapshot := s.Metadata(ctx)
	raw, err = s.MergeWarnings(raw, snapshot.Repos)
	if err != nil {
		return StateSnapshot{}, err
	}
	snapshot.Data = raw
	snapshot.Merges = s.Integrations(ctx, raw)
	snapshot.Unblocks = ComputeUnblocks(raw)
	snapshot.Risks = reviewpolicy.ComputeRisksWithPolicy(raw, s.Policy())
	return snapshot, nil
}
