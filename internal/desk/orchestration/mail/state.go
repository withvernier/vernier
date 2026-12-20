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
	Projects          []project.ProjectEntry              `json:"projects,omitempty"`
	ProjectID         string                              `json:"projectId,omitempty"`
	RepositoryID      string                              `json:"repositoryId,omitempty"`
	BaseBranch        string                              `json:"base_branch,omitempty"`
	ActiveBranch      string                              `json:"active_branch,omitempty"`
	CheckoutBranch    string                              `json:"checkout_branch,omitempty"`
	CheckoutDirty     bool                                `json:"checkout_dirty,omitempty"`
	BinaryStale       bool                                `json:"binary_stale" required:"false" doc:"True when the running vrn-desk binary lags behind repository sources or target branch HEAD"`
	BinaryStaleReason string                              `json:"binary_stale_reason,omitempty" doc:"Optional diagnostic explaining why the vrn-desk binary is stale"`
	Merges            []gitcheck.Integration              `json:"merges"`
	Unblocks          map[string]DecisionUnblocks         `json:"unblocks"`
	Risks             map[string]reviewpolicy.RiskProfile `json:"risks,omitempty"`
	Project           string                              `json:"project"`
	Data              json.RawMessage                     `json:"data"`
	Repos             map[string]gitcheck.Repository      `json:"repos"`
	Scope             string                              `json:"scope"`
	MergeOrigin       string                              `json:"mergeOrigin,omitempty"`
}

// StateOptions controls optional payload projection for GET /api/state.
type StateOptions struct {
	Mode           string
	ClosedLimit    int
	IncludeSources bool
}

// DefaultStateOptions returns the full backward-compatible snapshot options.
func DefaultStateOptions() StateOptions {
	return StateOptions{
		Mode:           "full",
		ClosedLimit:    -1,
		IncludeSources: true,
	}
}

// StateSource reads raw desk state, project metadata, active integrations and review policy.
type StateSource interface {
	ReadRawState(ctx context.Context) (json.RawMessage, error)
	Metadata(ctx context.Context) StateSnapshot
	Integrations(ctx context.Context, raw json.RawMessage) []gitcheck.Integration
	RiskPolicy() reviewpolicy.RiskPolicy
}

// StateEnricher filters state for non-operator principals and annotates priorities and merge warnings.
type StateEnricher interface {
	FilterAgent(raw json.RawMessage) (json.RawMessage, error)
	AnnotatePriorities(raw json.RawMessage) (json.RawMessage, error)
	AnnotateMergeWarnings(raw json.RawMessage, repos map[string]gitcheck.Repository) (json.RawMessage, error)
}

// State reads current project metadata on every request, including after a branch switch.
type State struct {
	Source   StateSource
	Enricher StateEnricher
}

func (s State) Snapshot(ctx context.Context) (StateSnapshot, error) {
	return s.SnapshotWithOptions(ctx, DefaultStateOptions())
}

func (s State) SnapshotWithOptions(ctx context.Context, opts StateOptions) (StateSnapshot, error) {
	raw, err := s.Source.ReadRawState(ctx)
	if err != nil {
		return StateSnapshot{}, err
	}
	if !deskkit.PrincipalFromContext(ctx).IsOperator() {
		raw, err = s.Enricher.FilterAgent(raw)
		if err != nil {
			return StateSnapshot{}, err
		}
	}
	raw, err = s.Enricher.AnnotatePriorities(raw)
	if err != nil {
		return StateSnapshot{}, err
	}
	snapshot := s.Source.Metadata(ctx)
	raw, err = s.Enricher.AnnotateMergeWarnings(raw, snapshot.Repos)
	if err != nil {
		return StateSnapshot{}, err
	}
	snapshot.Merges = s.Source.Integrations(ctx, raw)
	snapshot.Unblocks = ComputeUnblocks(raw)
	snapshot.Risks = reviewpolicy.ComputeRisksWithPolicy(raw, s.Source.RiskPolicy())
	projected, err := projectStateData(raw, opts)
	if err != nil {
		return StateSnapshot{}, err
	}
	snapshot.Data = projected
	return snapshot, nil
}
