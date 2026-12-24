package knowledge

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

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

const sharedContextRecordColumns = `
	project_id, scope, source_uri, source_revision, content_sha256, provenance, derived_from,
	actor_id, run_id, valid_from, valid_to, recorded_at`

const sharedContextRecallFilter = `
	WHERE project_id = $1 AND scope IN ('global', $2)
	  AND status = 'active' AND valid_from <= transaction_timestamp() AND valid_to IS NULL
	  AND superseded_at IS NULL AND invalidated_at IS NULL
	  AND (provenance->>'confidentiality' = 'public'
	       OR ($3 AND provenance->>'confidentiality' = 'private'))`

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
	rows, err := tx.Query(ctx, `SELECT`+sharedContextRecordColumns+`, status, revision, body, superseded_at, invalidated_at
		FROM shared_context_brief`+sharedContextRecallFilter+`
		AND provenance->>'trust_level' IN ('trusted_local', 'endorsed')
		ORDER BY (scope <> 'global'), scope`, q.ProjectID, q.Scope, deskkit.PrincipalFromContext(ctx).CanReviewOrMerge())
	if err != nil {
		return nil, err
	}
	briefs, err := scanPinnedBriefs(ctx, q, rows)
	if err != nil {
		return nil, err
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
	rows, err := p.db.Query(ctx, `SELECT`+sharedContextRecordColumns+`, status, revision,
		CASE WHEN status = 'active' THEN body ELSE '' END, superseded_at, invalidated_at
		FROM (SELECT 'global'::text UNION SELECT $2::text) AS scopes(role)
		CROSS JOIN LATERAL (
			SELECT * FROM shared_context_brief
			WHERE project_id = $1 AND scope = scopes.role
			ORDER BY revision DESC LIMIT 1
		) head
		WHERE valid_from <= statement_timestamp() AND valid_to IS NULL
		  AND superseded_at IS NULL AND (status = 'stale_input' OR (status = 'active' AND invalidated_at IS NULL))
		  AND (provenance->>'confidentiality' = 'public'
		       OR ($3 AND provenance->>'confidentiality' = 'private'))
		ORDER BY (scope <> 'global'), scope`, q.ProjectID, q.Scope, deskkit.PrincipalFromContext(ctx).CanReviewOrMerge())
	if err != nil {
		return nil, fmt.Errorf("recall pinned brief snapshot: %w", err)
	}
	return scanPinnedBriefs(ctx, q, rows)
}

func scanPinnedBriefs(ctx context.Context, q SharedContextQuery, rows pgx.Rows) ([]PinnedBrief, error) {
	defer rows.Close()

	var briefs []PinnedBrief
	for rows.Next() {
		var brief PinnedBrief
		if err := rows.Scan(append(sharedContextScan(&brief.SharedContextRecord),
			&brief.Revision, &brief.Body, &brief.SupersededAt, &brief.InvalidatedAt)...); err != nil {
			return nil, err
		}
		if q.CanReadPinnedBriefSnapshot(ctx, brief) {
			briefs = append(briefs, brief)
		}
	}
	return briefs, rows.Err()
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
	rows, err := tx.Query(ctx, `SELECT`+sharedContextRecordColumns+`, status, kind, body, id
		FROM shared_context_entry`+sharedContextRecallFilter+`
		AND ((kind IN ('episode', 'observation') AND provenance->>'trust_level' IN ('trusted_local', 'endorsed'))
		     OR ($4 AND kind = 'untrusted_observations' AND provenance->>'trust_level' = 'untrusted_external'))
		AND ($5::bigint IS NULL OR (recorded_at, id) < ($6::timestamptz, $5))
		ORDER BY recorded_at DESC, id DESC LIMIT $7`, q.ProjectID, q.Scope,
		deskkit.PrincipalFromContext(ctx).CanReviewOrMerge(), q.IncludeUntrustedObservations, afterID, afterTime, size)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()

	page := make([]SharedContextEntry, 0, size)
	var cursor sharedContextPageKey
	for rows.Next() {
		var entry SharedContextEntry
		if err := rows.Scan(append(sharedContextScan(&entry.SharedContextRecord), &entry.Kind, &entry.Body, &cursor.id)...); err != nil {
			return nil, nil, err
		}
		cursor.recordedAt = entry.RecordedAt
		page = append(page, entry)
	}
	return page, &cursor, rows.Err()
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

	// The ledger closes revisions at delivery time. The shared context rows
	// and their provenance can still look active until River propagates it.
	var closed []int
	err := tx.QueryRow(ctx, `
		SELECT ARRAY(
			SELECT DISTINCT r.result_index
			FROM jsonb_to_recordset($2::jsonb) AS r(result_index int, connection_id text, item text, revision text)
			JOIN external_signal_revision s
			  ON (s.project_id, s.connection_id, s.item, s.revision) = ($1, r.connection_id, r.item, r.revision)
			WHERE s.superseded_at IS NOT NULL OR s.invalidated_at IS NOT NULL
		)`, project, refs).Scan(&closed)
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

func sharedContextScan(r *SharedContextRecord) []any {
	return []any{
		&r.ProjectID, &r.Scope, &r.Anchor.SourceURI, &r.Anchor.Revision, &r.Anchor.ContentSHA256,
		&r.Provenance, &r.DerivedFrom, &r.ActorID, &r.RunID, &r.ValidFrom, &r.ValidTo, &r.RecordedAt, &r.Status,
	}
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
			return insertSharedContext(ctx, tx, entry.SharedContextRecord, now, "shared_context_entry", "kind", entry.Kind, entry.Body)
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
	err := tx.QueryRow(ctx, `SELECT revision, source_uri, source_revision, content_sha256
		FROM shared_context_brief WHERE project_id = $1 AND scope = $2 ORDER BY revision DESC LIMIT 1`,
		brief.ProjectID, brief.Scope).Scan(&previous, &anchor.SourceURI, &anchor.Revision, &anchor.ContentSHA256)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if previous != brief.Revision-1 {
		return ErrPinnedBriefRevisionConflict
	}
	if err := checkSharedContextSources(ctx, tx, brief.SharedContextRecord); err != nil {
		return err
	}
	if previous != 0 {
		if _, err := tx.Exec(ctx, `UPDATE shared_context_brief SET status = 'superseded', superseded_at = $4
			WHERE project_id = $1 AND scope = $2 AND revision = $3 AND status = 'active'`,
			brief.ProjectID, brief.Scope, previous, now); err != nil {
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
	return insertSharedContext(ctx, tx, brief.SharedContextRecord, now, "shared_context_brief", "revision", brief.Revision, brief.Body)
}

func insertSharedContext(ctx context.Context, tx pgx.Tx, r SharedContextRecord, now time.Time, table, column string, key any, body string) error {
	if r.ValidFrom.IsZero() {
		r.ValidFrom = now
	}
	if r.DerivedFrom == nil {
		r.DerivedFrom = []SharedContextInput{}
	}
	// Table and discriminator column are fixed by the two internal call sites.
	_, err := tx.Exec(ctx, `INSERT INTO `+table+` (`+sharedContextRecordColumns+`, `+column+`, body)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)`,
		r.ProjectID, r.Scope, r.Anchor.SourceURI, r.Anchor.Revision, r.Anchor.ContentSHA256,
		r.Provenance, r.DerivedFrom, sharedContextActor(ctx), r.RunID, r.ValidFrom, r.ValidTo, now, key, body)
	return err
}

func checkSharedContextSources(ctx context.Context, tx pgx.Tx, r SharedContextRecord) error {
	anchors := make([]SharedContextAnchor, 0, len(r.DerivedFrom)+1)
	anchors = append(anchors, r.Anchor)
	for _, input := range r.DerivedFrom {
		anchors = append(anchors, input.SharedContextAnchor)
	}
	var closed bool
	// An unchanged anchor can appear in both an active and a superseded brief.
	// An explicit invalidation always wins, regardless of the recorded hash.
	err := tx.QueryRow(ctx, `
		WITH anchors AS (
			SELECT * FROM jsonb_to_recordset($2::jsonb)
				AS a(source_uri text, revision text, content_sha256 text)
		)
		SELECT EXISTS (
			SELECT FROM anchors a
			WHERE EXISTS (
				SELECT FROM shared_context_invalidation i
				WHERE (i.project_id, i.source_uri, i.source_revision) = ($1, a.source_uri, a.revision)
			) OR (
				SELECT bool_and(status <> 'active') FROM (
					SELECT status FROM shared_context_brief
					WHERE (project_id, source_uri, source_revision, content_sha256) =
					      ($1, a.source_uri, a.revision, a.content_sha256)
					UNION ALL
					SELECT status FROM shared_context_entry
					WHERE (project_id, source_uri, source_revision, content_sha256) =
					      ($1, a.source_uri, a.revision, a.content_sha256)
				) versions
			)
		)`, r.ProjectID, anchors).Scan(&closed)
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
		tag, err := tx.Exec(ctx, `INSERT INTO shared_context_invalidation
			(project_id, source_uri, source_revision, reason, actor_id, invalidated_at)
			VALUES ($1, $2, $3, $4, $5, $6) ON CONFLICT DO NOTHING`,
			event.ProjectID, event.SourceURI, event.Revision, event.Reason, sharedContextActor(ctx), now)
		if err != nil || tag.RowsAffected() == 0 {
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
		// Read committed takes a fresh snapshot after locking, including writes by the previous holder.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('shared-context:' || $1, 0))`, project); err != nil {
			return err
		}
		var now time.Time
		if err := tx.QueryRow(ctx, `SELECT clock_timestamp()`).Scan(&now); err != nil {
			return err
		}
		return write(tx, now)
	})
}

func cascadeSharedContext(ctx context.Context, tx pgx.Tx, project, uri, revision string, hash *string, now time.Time) error {
	// UNION visits each anchor once, including when several paths reach it or a cycle exists.
	// A source event matches any hash of that revision. Brief replacement seeds one exact anchor.
	_, err := tx.Exec(ctx, `
		WITH RECURSIVE affected(source_uri, revision, content_sha256, needle) AS (
			SELECT $2::text, $3::text, $4::text,
			       jsonb_build_array(jsonb_strip_nulls(jsonb_build_object(
			           'source_uri', $2::text, 'revision', $3::text, 'content_sha256', $4::text)))
			UNION
			SELECT d.source_uri, d.source_revision, d.content_sha256,
			       jsonb_build_array(jsonb_build_object(
			           'source_uri', d.source_uri, 'revision', d.source_revision, 'content_sha256', d.content_sha256))
			FROM affected a
			CROSS JOIN LATERAL (
				SELECT b.source_uri, b.source_revision, b.content_sha256 FROM shared_context_brief b
				WHERE b.project_id = $1 AND b.status = 'active' AND b.derived_from @> a.needle
				UNION ALL
				SELECT e.source_uri, e.source_revision, e.content_sha256 FROM shared_context_entry e
				WHERE e.project_id = $1 AND e.status = 'active' AND e.derived_from @> a.needle
			) d
		), closed_briefs AS (
			UPDATE shared_context_brief b
			SET status = CASE WHEN b.source_uri = $2 AND b.source_revision = $3
			                       AND ($4 IS NULL OR b.content_sha256 = $4) THEN 'invalidated' ELSE 'stale_input' END,
			    invalidated_at = $5
			WHERE b.project_id = $1 AND b.status = 'active' AND EXISTS (
				SELECT FROM affected a WHERE (a.source_uri, a.revision) = (b.source_uri, b.source_revision)
					AND (a.content_sha256 IS NULL OR a.content_sha256 = b.content_sha256)
			)
		)
		UPDATE shared_context_entry e
		SET status = CASE WHEN e.source_uri = $2 AND e.source_revision = $3
		                       AND ($4 IS NULL OR e.content_sha256 = $4) THEN 'invalidated' ELSE 'stale_input' END,
		    invalidated_at = $5
		WHERE e.project_id = $1 AND e.status = 'active' AND EXISTS (
			SELECT FROM affected a WHERE (a.source_uri, a.revision) = (e.source_uri, e.source_revision)
				AND (a.content_sha256 IS NULL OR a.content_sha256 = e.content_sha256)
		)`, project, uri, revision, hash, now)
	return err
}
