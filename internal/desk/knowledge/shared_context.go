package knowledge

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"vernier/internal/desk/deskkit"
	"vernier/internal/rag"
)

// SharedContextProvider is the server-side contract for coordinator memory.
type SharedContextProvider interface {
	// Recall applies the query's visibility checks before ranking and limiting entries.
	Recall(context.Context, SharedContextQuery) (SharedContextRecall, error)
	// Retain applies SharedContextWrite.Validate before changing storage. Entries
	// are append-only. Brief revisions compare-and-swap against Revision - 1
	// (zero means the brief must be absent). The provider records actor, run,
	// and input anchors for audit.
	Retain(context.Context, SharedContextWrite) error
	// Invalidate closes the source revision and marks its dependents stale
	// within the project. It preserves prior versions for audit and is idempotent.
	Invalidate(context.Context, SharedContextInvalidation) error
}

type SharedContextScope string

const (
	SharedContextGlobal SharedContextScope = "global"
	SharedContextPlan   SharedContextScope = "plan"
	SharedContextWorker SharedContextScope = "worker"
	SharedContextChief  SharedContextScope = "chief"
)

func (s SharedContextScope) valid() bool {
	switch s {
	case SharedContextGlobal, SharedContextPlan, SharedContextWorker, SharedContextChief:
		return true
	default:
		return false
	}
}

type SharedContextStatus string

const (
	SharedContextActive      SharedContextStatus = "active"
	SharedContextStaleInput  SharedContextStatus = "stale_input"
	SharedContextSuperseded  SharedContextStatus = "superseded"
	SharedContextInvalidated SharedContextStatus = "invalidated"
)

type SharedContextEntryKind string

const (
	SharedContextEpisode              SharedContextEntryKind = "episode"
	SharedContextObservation          SharedContextEntryKind = "observation"
	SharedContextUntrustedObservation SharedContextEntryKind = "untrusted_observations"
)

// SharedContextAnchor identifies a specific version of a source.
type SharedContextAnchor struct {
	SourceURI     string `json:"source_uri"`
	Revision      string `json:"revision"`
	ContentSHA256 string `json:"content_sha256"`
}

func (a SharedContextAnchor) valid() bool {
	return strings.TrimSpace(a.SourceURI) != "" &&
		strings.TrimSpace(a.Revision) != "" && strings.TrimSpace(a.ContentSHA256) != ""
}

// SharedContextInput binds an anchor to its server-resolved IFC labels.
type SharedContextInput struct {
	SharedContextAnchor
	Provenance rag.Provenance `json:"provenance"`
}

// SharedContextRecord is the common scope, provenance, and lifecycle of a record.
// The provider assigns the status, transaction times, and actor from the server context.
type SharedContextRecord struct {
	ProjectID     string               `json:"project_id"`
	Scope         SharedContextScope   `json:"scope"`
	Anchor        SharedContextAnchor  `json:"anchor"`
	Provenance    rag.Provenance       `json:"provenance"`
	DerivedFrom   []SharedContextInput `json:"derived_from,omitempty"`
	Status        SharedContextStatus  `json:"status"`
	ActorID       string               `json:"actor_id,omitempty"`
	RunID         int64                `json:"run_id,omitempty"`
	ValidFrom     time.Time            `json:"valid_from"`
	ValidTo       *time.Time           `json:"valid_to,omitempty"`
	RecordedAt    time.Time            `json:"recorded_at"`
	SupersededAt  *time.Time           `json:"superseded_at,omitempty"`
	InvalidatedAt *time.Time           `json:"invalidated_at,omitempty"`
}

// PinnedBrief is an operator-curated project or shift brief in the stable prefix.
// Revision starts at 1 for a new brief and advances by one per successful update.
type PinnedBrief struct {
	SharedContextRecord
	Revision int64  `json:"revision"`
	Body     string `json:"body"`
}

// SharedContextEntry is an append-only episode or observation for the dynamic tail.
type SharedContextEntry struct {
	SharedContextRecord
	Kind SharedContextEntryKind `json:"kind"`
	Body string                 `json:"body"`
}

// SharedContextQuery carries the authorized project and role slice and an entry
// budget. The server resolves project access and scope before constructing it.
type SharedContextQuery struct {
	ProjectID                    string
	Scope                        SharedContextScope
	Limit                        int  // Combined entry limit. Zero requests the pinned briefs alone.
	IncludeUntrustedObservations bool // For a quarantined data consumer.
}

type SharedContextRecall struct {
	PinnedBriefs          []PinnedBrief
	Entries               []SharedContextEntry
	UntrustedObservations []SharedContextEntry
}

// SharedContextWrite holds exactly one destination and the session's effective
// provenance. Server callers must resolve session and input labels before Retain.
type SharedContextWrite struct {
	Brief             *PinnedBrief
	Entry             *SharedContextEntry
	SessionProvenance rag.Provenance
}

// SharedContextInvalidation identifies a source revision to close within a project.
type SharedContextInvalidation struct {
	ProjectID string
	SourceURI string
	Revision  string
	Reason    string
}

var ErrSharedContextAccess = errors.New("shared context access denied")

// Validate checks the request and its server-authenticated principal.
func (q SharedContextQuery) Validate(ctx context.Context) error {
	principal := deskkit.PrincipalFromContext(ctx)
	if !principal.IsOperator() && !principal.IsAgent() {
		return ErrSharedContextAccess
	}
	if strings.TrimSpace(q.ProjectID) == "" || !q.Scope.valid() || q.Limit < 0 {
		return errors.New("shared context recall requires a project, valid scope, and non-negative limit")
	}
	return nil
}

// CanReadBrief is the pre-ranking visibility predicate for the pinned core.
func (q SharedContextQuery) CanReadBrief(ctx context.Context, brief PinnedBrief) bool {
	return sharedContextIntegrity(brief.Provenance.TrustLevel) >=
		sharedContextIntegrity(rag.TrustEndorsed) &&
		q.canRead(ctx, brief.SharedContextRecord, false)
}

// CanReadEntry is the pre-ranking visibility predicate for dynamic entries.
// Quarantined entries belong in SharedContextRecall.UntrustedObservations.
func (q SharedContextQuery) CanReadEntry(ctx context.Context, entry SharedContextEntry) bool {
	return entry.Kind.matchesIntegrity(entry.Provenance.TrustLevel) &&
		q.canRead(ctx, entry.SharedContextRecord, q.IncludeUntrustedObservations)
}

func (q SharedContextQuery) canRead(ctx context.Context, record SharedContextRecord, allowUntrusted bool) bool {
	if q.Validate(ctx) != nil || record.ProjectID != q.ProjectID ||
		(record.Scope != SharedContextGlobal && record.Scope != q.Scope) ||
		record.Status != SharedContextActive || record.ValidTo != nil ||
		record.SupersededAt != nil || record.InvalidatedAt != nil ||
		!record.allowsProvenance() {
		return false
	}
	// The integrity label is authoritative. The legacy Endorsed flag alone
	// must never move an external record out of quarantine.
	if record.Provenance.TrustLevel == rag.TrustUntrustedExternal && !allowUntrusted {
		return false
	}
	return record.Provenance.CanRead(rag.ReadClearance{
		AllowPrivate:   deskkit.PrincipalFromContext(ctx).CanReviewOrMerge(),
		AllowUntrusted: allowUntrusted,
	})
}

// Validate enforces destination access and both axes of the write-time gate.
func (w SharedContextWrite) Validate(ctx context.Context) error {
	if (w.Brief == nil) == (w.Entry == nil) {
		return errors.New("shared context retain requires exactly one destination")
	}
	principal := deskkit.PrincipalFromContext(ctx)
	if (!principal.IsOperator() && !principal.IsAgent()) || principal.IsViewer() {
		return ErrSharedContextAccess
	}
	if w.Brief != nil {
		if !principal.IsOperator() {
			return ErrSharedContextAccess
		}
		if err := w.validateRecord(w.Brief.SharedContextRecord); err != nil {
			return err
		}
		if sharedContextIntegrity(w.Brief.Provenance.TrustLevel) < sharedContextIntegrity(rag.TrustEndorsed) {
			return fmt.Errorf("%w: pinned brief requires trusted or endorsed integrity", rag.ErrProvenanceDenied)
		}
		return w.Brief.validateContent()
	}
	if err := w.validateRecord(w.Entry.SharedContextRecord); err != nil {
		return err
	}
	if !w.Entry.Kind.matchesIntegrity(w.Entry.Provenance.TrustLevel) {
		return fmt.Errorf("%w: entry kind does not match integrity", rag.ErrProvenanceDenied)
	}
	if strings.TrimSpace(w.Entry.Body) == "" {
		return errors.New("shared context entry requires a body")
	}
	return nil
}

func (w SharedContextWrite) validateRecord(record SharedContextRecord) error {
	if strings.TrimSpace(record.ProjectID) == "" || !record.Scope.valid() || !record.Anchor.valid() {
		return errors.New("shared context record requires a project, valid scope, and source anchor")
	}
	if !record.allowsProvenance(w.SessionProvenance) {
		return fmt.Errorf("%w: shared context destination raises integrity or lowers confidentiality", rag.ErrProvenanceDenied)
	}
	return nil
}

func (b PinnedBrief) validateContent() error {
	const maxLines, maxBytes = 200, 6000
	if b.Revision < 1 || strings.TrimSpace(b.Body) == "" {
		return errors.New("pinned brief requires a positive revision and a body")
	}
	if len(b.Body) > maxBytes || strings.Count(strings.TrimSuffix(b.Body, "\n"), "\n")+1 > maxLines {
		return errors.New("pinned brief exceeds its per-slice budget")
	}
	return nil
}

func (kind SharedContextEntryKind) matchesIntegrity(level rag.TrustLevel) bool {
	switch kind {
	case SharedContextEpisode, SharedContextObservation:
		return sharedContextIntegrity(level) >= sharedContextIntegrity(rag.TrustEndorsed)
	case SharedContextUntrustedObservation:
		return level == rag.TrustUntrustedExternal
	default:
		return false
	}
}

func (r SharedContextRecord) allowsProvenance(additional ...rag.Provenance) bool {
	if !r.Provenance.CanRead(rag.ReadClearance{AllowPrivate: true, AllowUntrusted: true}) {
		return false
	}
	for _, input := range r.DerivedFrom {
		if !input.SharedContextAnchor.valid() || !sharedContextCanFlow(input.Provenance, r.Provenance) {
			return false
		}
	}
	for _, input := range additional {
		if !sharedContextCanFlow(input, r.Provenance) {
			return false
		}
	}
	return true
}

func sharedContextCanFlow(from, to rag.Provenance) bool {
	if sharedContextIntegrity(from.TrustLevel) < sharedContextIntegrity(to.TrustLevel) {
		return false
	}
	switch from.Confidentiality {
	case rag.ConfidentialityPublic:
		return true
	case rag.ConfidentialityPrivate:
		return to.Confidentiality == rag.ConfidentialityPrivate
	default:
		return false
	}
}

func sharedContextIntegrity(level rag.TrustLevel) int {
	switch level {
	case rag.TrustTrustedLocal:
		return 3
	case rag.TrustEndorsed:
		return 2
	case rag.TrustUntrustedExternal:
		return 1
	default:
		return 0
	}
}
