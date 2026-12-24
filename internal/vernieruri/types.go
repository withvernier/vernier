// Package vernieruri implements the wire grammar and address types of ADR-0057.
package vernieruri

const (
	MaxURIBytes = 8192
	maxNumber   = 9007199254740991
)

// Code is a stable URI error code. It can be compared using errors.Is.
type Code string

func (c Code) Error() string { return string(c) }

const (
	InvalidURI                Code = "invalid_uri"
	ContextRequired           Code = "context_required"
	InstanceUnknown           Code = "instance_unknown"
	AmbiguousReference        Code = "ambiguous_reference"
	DefaultRepositoryRequired Code = "default_repository_required"
	ResourceNotFound          Code = "resource_not_found"
	RevisionUnavailable       Code = "revision_unavailable"
)

type AuthorityKind string

const (
	AuthoritySelf     AuthorityKind = "self"
	AuthorityLocal    AuthorityKind = "local"
	AuthorityInstance AuthorityKind = "instance"
	AuthorityChannel  AuthorityKind = "channel"
	AuthorityDNS      AuthorityKind = "dns"
)

type Authority struct {
	Kind  AuthorityKind `json:"kind"`
	Value string        `json:"value,omitempty"` // UUID, channel ID, or DNS host
	Port  uint16        `json:"port,omitempty"`  // zero means the default HTTPS port
}

type ResourceKind string

const (
	Task              ResourceKind = "task"
	Request           ResourceKind = "request"
	Run               ResourceKind = "run"
	Wave              ResourceKind = "wave"
	Letter            ResourceKind = "letter"
	Signal            ResourceKind = "signal"
	PublishedResult   ResourceKind = "published_result"
	KnowledgeDocument ResourceKind = "knowledge_document"
	MemoryEntry       ResourceKind = "memory_entry"
	File              ResourceKind = "file"
	ADR               ResourceKind = "adr"
	C4Component       ResourceKind = "c4_component"
	Spec              ResourceKind = "spec"
)

// ObjectID holds the fields selected by ResourceKind. Key is an opaque ID,
// source or bank slug, ADR ID, component ID, or capability ID.
type ObjectID struct {
	Number int64    `json:"number,omitempty"`
	Key    string   `json:"key,omitempty"`
	Path   []string `json:"path,omitempty"`
}

type RevisionKind string

const (
	Current        RevisionKind = ""
	GitRef         RevisionKind = "git_ref"
	GitCommit      RevisionKind = "git_commit"
	SignalRevision RevisionKind = "signal_revision"
	ResultRevision RevisionKind = "result_revision"
)

// Revision uses Value for a Git selector and Number for a signal or result revision.
type Revision struct {
	Kind   RevisionKind `json:"kind,omitempty"`
	Value  string       `json:"value,omitempty"`
	Number int64        `json:"number,omitempty"`
}

// ParsedURI carries syntax-level selectors. Project is empty, "this", a
// namespace, or "id/<uuid>". An empty Repository selects the project default
// for Git resources. A resolver checks the task prefix and presentation settings.
type ParsedURI struct {
	Authority  Authority    `json:"authority"`
	Project    string       `json:"project,omitempty"`
	Repository string       `json:"repository,omitempty"`
	Kind       ResourceKind `json:"kind"`
	ObjectID   ObjectID     `json:"object_id"`
	TaskPrefix string       `json:"task_prefix,omitempty"`
	Revision   Revision     `json:"revision,omitzero"`
	Tier       string       `json:"tier,omitempty"`
	View       string       `json:"view,omitempty"`
	Fragment   string       `json:"fragment,omitempty"`
}

// ResourceRef is a resolved address. A channel address carries only ChannelID.
// An internal address carries InstanceID and ProjectID, plus RepositoryID for
// Git resources. Presentation options belong to the parsed link.
type ResourceRef struct {
	InstanceID   string       `json:"instance_id,omitempty"`
	ChannelID    string       `json:"channel_id,omitempty"`
	ProjectID    string       `json:"project_id,omitempty"`
	RepositoryID string       `json:"repository_id,omitempty"`
	Kind         ResourceKind `json:"kind"`
	ObjectID     ObjectID     `json:"object_id"`
	Revision     Revision     `json:"revision,omitzero"`
}

type ActionKind string

const (
	ActionShow         ActionKind = "show"
	ActionSearch       ActionKind = "search"
	ActionNew          ActionKind = "new"
	ActionOpen         ActionKind = "open"
	ActionAuthCallback ActionKind = "auth-callback"
)

// ActionURI is a client action. Target is set only for open.
type ActionURI struct {
	Kind    ActionKind `json:"kind"`
	Project string     `json:"project,omitempty"`
	Title   string     `json:"title,omitempty"`
	Body    string     `json:"body,omitempty"`
	Target  *ParsedURI `json:"target,omitempty"`
	Code    string     `json:"code,omitempty"`
	State   string     `json:"state,omitempty"`
	Error   string     `json:"error,omitempty"`
}

type LegacyKind string

const (
	LegacyViking    LegacyKind = "viking_resources"
	LegacyResources LegacyKind = "vernier_resources"
	LegacyRAG       LegacyKind = "rag"
	LegacyTask      LegacyKind = "task"
	LegacyResult    LegacyKind = "result"
)

// LegacyAlias carries the selectors needed by the historical entry point.
// ScopeOnly identifies a tree or search scope.
type LegacyAlias struct {
	Kind      LegacyKind `json:"kind"`
	Scope     string     `json:"scope,omitempty"`
	RepoKey   string     `json:"repo_key,omitempty"`
	ScopeOnly bool       `json:"scope_only,omitempty"`
	Project   string     `json:"project,omitempty"`
	ObjectID  ObjectID   `json:"object_id,omitzero"`
	Revision  Revision   `json:"revision,omitzero"`
	Fragment  string     `json:"fragment,omitempty"`
}

func (k ResourceKind) isGit() bool {
	switch k {
	case File, ADR, C4Component, Spec:
		return true
	default:
		return false
	}
}
