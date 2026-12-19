// Package deskkit defines shared Desk boundaries without owning application state.
// Authentication, authorization and command transactions stay in the Desk host.
package deskkit

import "context"

// ProjectIdentity holds the persistent IDs. The legacy repo key still selects Git policy.
type ProjectIdentity struct {
	ProjectID    string
	RepositoryID string
}

// RepoProvider resolves the active checkout at call time, including after a branch switch.
type RepoProvider[R any] func() (R, bool)

// StateReader supplies the revision required by optimistic write checks.
type StateReader interface {
	GetDeskRev(ctx context.Context) (int64, error)
}

// ActionInvoker lets the host bind the allowed command and result types without
// moving the transactional command model or exposing a public entry point on App.
type ActionInvoker[C, R any] func(context.Context, C) (R, error)

// StreamEvent carries compact revision metadata without letter bodies or secrets.
// Private events are published strictly to events:operator and never to events:agent.
type StreamEvent struct {
	Rev     int64  `json:"rev"`
	Kind    string `json:"kind"`
	Task    string `json:"task,omitempty"`
	Letter  int64  `json:"letter,omitempty"`
	Request int64  `json:"request,omitempty"`
	TS      string `json:"ts"`
	Private bool   `json:"-"`
}

// EventPublisher sends an update through the host's privacy-aware event broker.
type EventPublisher interface {
	Publish(StreamEvent)
}
