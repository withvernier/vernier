package knowledge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
)

// ErrPinnedBriefRevisionConflict indicates that the brief changed since it was read.
var ErrPinnedBriefRevisionConflict = errors.New("pinned brief revision conflict")

// ErrSharedContextStaleInput indicates a write referencing a closed source anchor.
var ErrSharedContextStaleInput = errors.New("shared context source is closed")

// LocalPG17Provider persists coordinator memory in the local Postgres database.
type LocalPG17Provider struct {
	db *pgxpool.Pool
}

var _ SharedContextProvider = (*LocalPG17Provider)(nil)

func NewLocalPG17Provider(db *pgxpool.Pool) *LocalPG17Provider {
	return &LocalPG17Provider{db: db}
}

func (p *LocalPG17Provider) Recall(ctx context.Context, q SharedContextQuery) (SharedContextRecall, error) {
	if err := q.Validate(ctx); err != nil {
		return SharedContextRecall{}, err
	}
	var result SharedContextRecall
	err := pgx.BeginTxFunc(ctx, p.db, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		var err error
		result.PinnedBriefs, err = recallPinnedBriefs(ctx, tx, q)
		if err != nil || q.Limit == 0 {
			return err
		}
		return recallSharedEntries(ctx, tx, q, &result)
	})
	if err != nil {
		return SharedContextRecall{}, fmt.Errorf("recall shared context: %w", err)
	}
	return result, nil
}

func recallPinnedBriefs(ctx context.Context, tx pgx.Tx, q SharedContextQuery) ([]PinnedBrief, error) {
	rows, err := dbgen.New(tx).RecallPinnedSharedContextBriefs(ctx, dbgen.RecallPinnedSharedContextBriefsParams{
		ProjectID:    q.ProjectID,
		Scope:        string(q.Scope),
		AllowPrivate: deskkit.PrincipalFromContext(ctx).CanReviewOrMerge(),
	})
	if err != nil {
		return nil, err
	}
	var briefs []PinnedBrief
	for _, row := range rows {
		rec, err := decodeSharedContextRecord(
			row.ProjectID, row.Scope, row.SourceUri, row.SourceRevision, row.ContentSha256,
			row.Provenance, row.DerivedFrom, row.ActorID, row.RunID,
			row.ValidFrom, row.ValidTo, row.RecordedAt, row.Status, row.SupersededAt, row.InvalidatedAt,
		)
		if err != nil {
			return nil, err
		}
		brief := PinnedBrief{SharedContextRecord: rec, Revision: row.Revision, Body: row.Body}
		if q.CanReadPinnedBriefSnapshot(ctx, brief) {
			briefs = append(briefs, brief)
		}
	}
	return omitClosedSignalSources(ctx, tx, q.ProjectID, briefs, func(b PinnedBrief) SharedContextRecord {
		return b.SharedContextRecord
	})
}

// RecallPinnedBriefSnapshot reads the current global and role slices for prompt
// assembly. A stale head contributes its status and revision, with an empty body.
func (p *LocalPG17Provider) RecallPinnedBriefSnapshot(ctx context.Context, q SharedContextQuery) ([]PinnedBrief, error) {
	if err := q.Validate(ctx); err != nil {
		return nil, err
	}
	rows, err := dbgen.New(p.db).RecallPinnedSharedContextBriefSnapshot(ctx, dbgen.RecallPinnedSharedContextBriefSnapshotParams{
		Scope:        string(q.Scope),
		ProjectID:    q.ProjectID,
		AllowPrivate: deskkit.PrincipalFromContext(ctx).CanReviewOrMerge(),
	})
	if err != nil {
		return nil, fmt.Errorf("recall pinned brief snapshot: %w", err)
	}
	var briefs []PinnedBrief
	for _, row := range rows {
		rec, err := decodeSharedContextRecord(
			row.ProjectID, row.Scope, row.SourceUri, row.SourceRevision, row.ContentSha256,
			row.Provenance, row.DerivedFrom, row.ActorID, row.RunID,
			row.ValidFrom, row.ValidTo, row.RecordedAt, row.Status, row.SupersededAt, row.InvalidatedAt,
		)
		if err != nil {
			return nil, err
		}
		brief := PinnedBrief{SharedContextRecord: rec, Revision: row.Revision, Body: row.Body}
		if q.CanReadPinnedBriefSnapshot(ctx, brief) {
			briefs = append(briefs, brief)
		}
	}
	return briefs, nil
}

func decodeSharedContextRecord(
	projectID, scope, sourceURI, sourceRevision, contentSHA256 string,
	provenanceRaw, derivedFromRaw json.RawMessage,
	actorID string, runID int64,
	validFrom time.Time, validTo *time.Time, recordedAt time.Time,
	status string, supersededAt, invalidatedAt *time.Time,
) (SharedContextRecord, error) {
	rec := SharedContextRecord{
		ProjectID: projectID,
		Scope:     SharedContextScope(scope),
		Anchor: SharedContextAnchor{
			SourceURI:     sourceURI,
			Revision:      sourceRevision,
			ContentSHA256: contentSHA256,
		},
		Status:        SharedContextStatus(status),
		ActorID:       actorID,
		RunID:         runID,
		ValidFrom:     validFrom,
		ValidTo:       validTo,
		RecordedAt:    recordedAt,
		SupersededAt:  supersededAt,
		InvalidatedAt: invalidatedAt,
	}
	if len(provenanceRaw) > 0 {
		if err := json.Unmarshal(provenanceRaw, &rec.Provenance); err != nil {
			return SharedContextRecord{}, err
		}
	}
	if len(derivedFromRaw) > 0 {
		if err := json.Unmarshal(derivedFromRaw, &rec.DerivedFrom); err != nil {
			return SharedContextRecord{}, err
		}
	}
	return rec, nil
}

// CanReadPinnedBriefSnapshot applies the brief's visibility rules to a stale
// marker as well as an active body. A stale brief's body must never be rendered.
func (q SharedContextQuery) CanReadPinnedBriefSnapshot(ctx context.Context, brief PinnedBrief) bool {
	if brief.Status == SharedContextStaleInput {
		brief.Status = SharedContextActive
		brief.ValidTo = nil
		brief.InvalidatedAt = nil
	}
	return q.CanReadBrief(ctx, brief)
}

func recallSharedEntries(ctx context.Context, tx pgx.Tx, q SharedContextQuery, result *SharedContextRecall) error {
	// Bound the SQL result even when a project has a long history. Recheck the
	// full IFC policy on each candidate before it consumes the caller's budget.
	var after *sharedContextPageKey
	for remaining := q.Limit; remaining > 0; {
		pageSize := min(remaining, 64)
		page, cursor, err := readSharedEntryPage(ctx, tx, q, pageSize, after)
		if err != nil {
			return err
		}
		lastPage := len(page) < pageSize
		page, err = omitClosedSignalSources(ctx, tx, q.ProjectID, page, func(e SharedContextEntry) SharedContextRecord {
			return e.SharedContextRecord
		})
		if err != nil {
			return err
		}
		for _, entry := range page {
			if !q.CanReadEntry(ctx, entry) {
				continue
			}
			if entry.Kind == SharedContextUntrustedObservation {
				result.UntrustedObservations = append(result.UntrustedObservations, entry)
			} else {
				result.Entries = append(result.Entries, entry)
			}
			remaining--
		}
		if lastPage {
			break
		}
		after = cursor
	}
	return nil
}

type sharedContextPageKey struct {
	id         int64
	recordedAt time.Time
}

func readSharedEntryPage(ctx context.Context, tx pgx.Tx, q SharedContextQuery, size int, after *sharedContextPageKey) ([]SharedContextEntry, *sharedContextPageKey, error) {
	var afterID *int64
	var afterTime *time.Time
	if after != nil {
		afterID, afterTime = &after.id, &after.recordedAt
	}
	rows, err := dbgen.New(tx).ListSharedContextEntriesPage(ctx, dbgen.ListSharedContextEntriesPageParams{
		ProjectID:        q.ProjectID,
		Scope:            string(q.Scope),
		AllowPrivate:     deskkit.PrincipalFromContext(ctx).CanReviewOrMerge(),
		IncludeUntrusted: q.IncludeUntrustedObservations,
		AfterID:          afterID,
		AfterRecordedAt:  afterTime,
		PageLimit:        int32(size),
	})
	if err != nil {
		return nil, nil, err
	}

	page := make([]SharedContextEntry, 0, size)
	var cursor sharedContextPageKey
	for _, row := range rows {
		rec, err := decodeSharedContextRecord(
			row.ProjectID, row.Scope, row.SourceUri, row.SourceRevision, row.ContentSha256,
			row.Provenance, row.DerivedFrom, row.ActorID, row.RunID,
			row.ValidFrom, row.ValidTo, row.RecordedAt, row.Status, nil, nil,
		)
		if err != nil {
			return nil, nil, err
		}
		entry := SharedContextEntry{
			SharedContextRecord: rec,
			Kind:                SharedContextEntryKind(row.Kind),
			Body:                row.Body,
		}
		cursor.id = row.ID
		cursor.recordedAt = entry.RecordedAt
		page = append(page, entry)
	}
	return page, &cursor, nil
}

type sharedSignalReference struct {
	ResultIndex int    `json:"result_index"`
	Connection  string `json:"connection_id"`
	Item        string `json:"item"`
	Revision    string `json:"revision"`
}

func omitClosedSignalSources[T any](ctx context.Context, tx pgx.Tx, project string, records []T, recordOf func(T) SharedContextRecord) ([]T, error) {
	// Match the canonical SignalSourceURI. Decode its path segments in Go so
	// the ledger lookup can use the complete revision key.
	prefix := "urn:vernier:signal-v1:" + url.PathEscape(project) + "/"
	var refs []sharedSignalReference
	for i, value := range records {
		record := recordOf(value)
		refs = appendSharedSignalReference(refs, i, prefix, record.Anchor)
		for _, input := range record.DerivedFrom {
			refs = appendSharedSignalReference(refs, i, prefix, input.SharedContextAnchor)
		}
	}
	if len(refs) == 0 {
		return records, nil
	}

	refsJSON, err := json.Marshal(refs)
	if err != nil {
		return nil, err
	}
	// The ledger closes revisions at delivery time. The shared context rows
	// and their provenance can still look active until River propagates it.
	closed, err := dbgen.New(tx).ListClosedSignalResultIndices(ctx, dbgen.ListClosedSignalResultIndicesParams{
		Refs:      refsJSON,
		ProjectID: project,
	})
	if err != nil {
		return nil, err
	}
	if len(closed) == 0 {
		return records, nil
	}
	hidden := make([]bool, len(records))
	for _, i := range closed {
		hidden[i] = true
	}
	visible := records[:0]
	for i, record := range records {
		if !hidden[i] {
			visible = append(visible, record)
		}
	}
	return visible, nil
}

func appendSharedSignalReference(refs []sharedSignalReference, index int, prefix string, anchor SharedContextAnchor) []sharedSignalReference {
	path, ok := strings.CutPrefix(anchor.SourceURI, prefix)
	if !ok {
		return refs
	}
	connectionPath, itemPath, ok := strings.Cut(path, "/")
	if !ok {
		return refs
	}
	connection, connectionOK := decodeSharedSignalSegment(connectionPath)
	item, itemOK := decodeSharedSignalSegment(itemPath)
	if !connectionOK || !itemOK {
		return refs
	}
	return append(refs, sharedSignalReference{ResultIndex: index, Connection: connection, Item: item, Revision: anchor.Revision})
}

func decodeSharedSignalSegment(path string) (string, bool) {
	value, err := url.PathUnescape(path)
	return value, err == nil && value != "" && utf8.ValidString(value) &&
		!strings.ContainsRune(value, 0) && url.PathEscape(value) == path
}

func (p *LocalPG17Provider) Retain(ctx context.Context, w SharedContextWrite) error {
	if err := w.Validate(ctx); err != nil {
		return err
	}
	var err error
	if w.Brief != nil {
		err = p.withProjectWrite(ctx, w.Brief.ProjectID, func(tx pgx.Tx, now time.Time) error {
			return retainPinnedBrief(ctx, tx, *w.Brief, now)
		})
	} else {
		entry := w.Entry
		err = p.withProjectWrite(ctx, entry.ProjectID, func(tx pgx.Tx, now time.Time) error {
			if err := checkSharedContextSources(ctx, tx, entry.SharedContextRecord); err != nil {
				return err
			}
			return insertSharedContextEntry(ctx, tx, *entry, now)
		})
	}
	if err != nil {
		return fmt.Errorf("retain shared context: %w", err)
	}
	return nil
}

func retainPinnedBrief(ctx context.Context, tx pgx.Tx, brief PinnedBrief, now time.Time) error {
	var previous int64
	var anchor SharedContextAnchor
	q := dbgen.New(tx)
	latest, err := q.GetLatestSharedContextBrief(ctx, dbgen.GetLatestSharedContextBriefParams{
		ProjectID: brief.ProjectID,
		Scope:     string(brief.Scope),
	})
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if err == nil {
		previous = latest.Revision
		anchor = SharedContextAnchor{
			SourceURI:     latest.SourceUri,
			Revision:      latest.SourceRevision,
			ContentSHA256: latest.ContentSha256,
		}
	}
	if previous != brief.Revision-1 {
		return ErrPinnedBriefRevisionConflict
	}
	if err := checkSharedContextSources(ctx, tx, brief.SharedContextRecord); err != nil {
		return err
	}
	if previous != 0 {
		if err := q.SupersedeSharedContextBrief(ctx, dbgen.SupersedeSharedContextBriefParams{
			ProjectID:    brief.ProjectID,
			Scope:        string(brief.Scope),
			Revision:     previous,
			SupersededAt: &now,
		}); err != nil {
			return err
		}
		if anchor != brief.Anchor {
			if err := cascadeSharedContext(ctx, tx, brief.ProjectID, anchor.SourceURI, anchor.Revision,
				&anchor.ContentSHA256, now); err != nil {
				return err
			}
			if err := checkSharedContextSources(ctx, tx, brief.SharedContextRecord); err != nil {
				return err
			}
		}
	}
	return insertSharedContextBrief(ctx, tx, brief, now)
}

func encodeSharedContextMetadata(r SharedContextRecord, now time.Time) (time.Time, json.RawMessage, json.RawMessage, error) {
	validFrom := r.ValidFrom
	if validFrom.IsZero() {
		validFrom = now
	}
	derived := r.DerivedFrom
	if derived == nil {
		derived = []SharedContextInput{}
	}
	provJSON, err := json.Marshal(r.Provenance)
	if err != nil {
		return time.Time{}, nil, nil, err
	}
	derivedJSON, err := json.Marshal(derived)
	if err != nil {
		return time.Time{}, nil, nil, err
	}
	return validFrom, provJSON, derivedJSON, nil
}

func insertSharedContextBrief(ctx context.Context, tx pgx.Tx, brief PinnedBrief, now time.Time) error {
	r := brief.SharedContextRecord
	validFrom, provJSON, derivedJSON, err := encodeSharedContextMetadata(r, now)
	if err != nil {
		return err
	}
	return dbgen.New(tx).InsertSharedContextBrief(ctx, dbgen.InsertSharedContextBriefParams{
		ProjectID:      r.ProjectID,
		Scope:          string(r.Scope),
		SourceUri:      r.Anchor.SourceURI,
		SourceRevision: r.Anchor.Revision,
		ContentSha256:  r.Anchor.ContentSHA256,
		Provenance:     provJSON,
		DerivedFrom:    derivedJSON,
		ActorID:        sharedContextActor(ctx),
		RunID:          r.RunID,
		ValidFrom:      validFrom,
		ValidTo:        r.ValidTo,
		RecordedAt:     now,
		Revision:       brief.Revision,
		Body:           brief.Body,
	})
}

func insertSharedContextEntry(ctx context.Context, tx pgx.Tx, entry SharedContextEntry, now time.Time) error {
	r := entry.SharedContextRecord
	validFrom, provJSON, derivedJSON, err := encodeSharedContextMetadata(r, now)
	if err != nil {
		return err
	}
	return dbgen.New(tx).InsertSharedContextEntry(ctx, dbgen.InsertSharedContextEntryParams{
		ProjectID:      r.ProjectID,
		Scope:          string(r.Scope),
		SourceUri:      r.Anchor.SourceURI,
		SourceRevision: r.Anchor.Revision,
		ContentSha256:  r.Anchor.ContentSHA256,
		Provenance:     provJSON,
		DerivedFrom:    derivedJSON,
		ActorID:        sharedContextActor(ctx),
		RunID:          r.RunID,
		ValidFrom:      validFrom,
		ValidTo:        r.ValidTo,
		RecordedAt:     now,
		Kind:           string(entry.Kind),
		Body:           entry.Body,
	})
}

func checkSharedContextSources(ctx context.Context, tx pgx.Tx, r SharedContextRecord) error {
	anchors := make([]SharedContextAnchor, 0, len(r.DerivedFrom)+1)
	anchors = append(anchors, r.Anchor)
	for _, input := range r.DerivedFrom {
		anchors = append(anchors, input.SharedContextAnchor)
	}
	anchorsJSON, err := json.Marshal(anchors)
	if err != nil {
		return err
	}
	// An unchanged anchor can appear in both an active and a superseded brief.
	// An explicit invalidation always wins, regardless of the recorded hash.
	closed, err := dbgen.New(tx).HasClosedSharedContextSources(ctx, dbgen.HasClosedSharedContextSourcesParams{
		Anchors:   anchorsJSON,
		ProjectID: r.ProjectID,
	})
	if err != nil {
		return err
	}
	if closed {
		return ErrSharedContextStaleInput
	}
	return nil
}

func sharedContextActor(ctx context.Context) string {
	principal := deskkit.PrincipalFromContext(ctx)
	if principal.ActorID == "" && principal.IsAgent() && principal.ID != "" {
		return principal.ID
	}
	return principal.CommandActor()
}

// Invalidate handles a server-resolved source event for the specified project.
func (p *LocalPG17Provider) Invalidate(ctx context.Context, event SharedContextInvalidation) error {
	if strings.TrimSpace(event.ProjectID) == "" || strings.TrimSpace(event.SourceURI) == "" || strings.TrimSpace(event.Revision) == "" {
		return errors.New("shared context invalidation requires a project, source URI, and source revision")
	}
	err := p.withProjectWrite(ctx, event.ProjectID, func(tx pgx.Tx, now time.Time) error {
		rowsAffected, err := dbgen.New(tx).InsertSharedContextInvalidation(ctx, dbgen.InsertSharedContextInvalidationParams{
			ProjectID:      event.ProjectID,
			SourceUri:      event.SourceURI,
			SourceRevision: event.Revision,
			Reason:         event.Reason,
			ActorID:        sharedContextActor(ctx),
			InvalidatedAt:  now,
		})
		if err != nil || rowsAffected == 0 {
			return err
		}
		return cascadeSharedContext(ctx, tx, event.ProjectID, event.SourceURI, event.Revision, nil, now)
	})
	if err != nil {
		return fmt.Errorf("invalidate shared context: %w", err)
	}
	return nil
}

func (p *LocalPG17Provider) withProjectWrite(ctx context.Context, project string, write func(pgx.Tx, time.Time) error) error {
	return pgx.BeginTxFunc(ctx, p.db, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		q := dbgen.New(tx)
		// Read committed takes a fresh snapshot after locking, including writes by the previous holder.
		if err := q.LockSharedContextProject(ctx, project); err != nil {
			return err
		}
		now, err := q.GetClockTimestamp(ctx)
		if err != nil {
			return err
		}
		return write(tx, now)
	})
}

func cascadeSharedContext(ctx context.Context, tx pgx.Tx, project, uri, revision string, hash *string, now time.Time) error {
	// UNION visits each anchor once, including when several paths reach it or a cycle exists.
	// A source event matches any hash of that revision. Brief replacement seeds one exact anchor.
	return dbgen.New(tx).CascadeSharedContextInvalidation(ctx, dbgen.CascadeSharedContextInvalidationParams{
		SourceUri:      uri,
		SourceRevision: revision,
		ContentSha256:  hash,
		InvalidatedAt:  now,
		ProjectID:      project,
	})
}
