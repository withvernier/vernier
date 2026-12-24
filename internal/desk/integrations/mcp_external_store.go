package integrations

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	ErrPublicationChannelNotFound = errors.New("publication channel not found")
	ErrPublishedRevisionConflict  = errors.New("published result revision conflicts with publication history")
)

// MCPExternalStore persists projected revisions and change-feed cursors.
// Callers supply the consumer's current server-authorized policy on each read.
type MCPExternalStore struct {
	pool *pgxpool.Pool
}

func NewMCPExternalStore(pool *pgxpool.Pool) *MCPExternalStore {
	return &MCPExternalStore{pool: pool}
}

// EnsureChannel returns the stable opaque ID for a publication scope.
func (s *MCPExternalStore) EnsureChannel(ctx context.Context, scope PublishedResultScope) (string, error) {
	if strings.TrimSpace(scope.ProjectID) == "" || strings.TrimSpace(scope.AudienceID) == "" {
		return "", errors.New("publication channel: project_id and audience_id are required")
	}
	var id string
	err := s.pool.QueryRow(ctx, `
		INSERT INTO mcp_publication_channel (project_id, audience_id, connection_id)
		VALUES ($1, $2, $3)
		ON CONFLICT (project_id, audience_id, connection_id)
		DO UPDATE SET connection_id = EXCLUDED.connection_id
		RETURNING id
	`, scope.ProjectID, scope.AudienceID, scope.ConnectionID).Scan(&id)
	if err != nil {
		return "", fmt.Errorf("ensure publication channel: %w", err)
	}
	return id, nil
}

// Publish projects and appends a result revision. An exact retry is idempotent.
// A result_ref is stable within its project and audience, including across connections.
func (s *MCPExternalStore) Publish(ctx context.Context, channelID string, input PublishedResultInput) (PublishedResult, error) {
	result, err := ProjectPublishedResult(input)
	if err != nil {
		return PublishedResult{}, err
	}
	err = pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		var project, audience string
		err := tx.QueryRow(ctx, `SELECT project_id, audience_id FROM mcp_publication_channel WHERE id = $1`,
			channelID).Scan(&project, &audience)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrPublicationChannelNotFound
		}
		if err != nil {
			return err
		}
		// Feeds can span connections. Serialize writers within the audience so
		// a higher sequence cannot become visible ahead of a lower one.
		if _, err := tx.Exec(ctx, `
			SELECT pg_advisory_xact_lock(hashtextextended(
				jsonb_build_array('vernier.mcp.publication', $1::text, $2::text)::text, 0))
		`, project, audience); err != nil {
			return err
		}
		return appendPublishedRevision(ctx, tx, project, audience, channelID, result)
	})
	if err != nil {
		return PublishedResult{}, fmt.Errorf("publish result: %w", err)
	}
	return result, nil
}

func appendPublishedRevision(ctx context.Context, tx pgx.Tx, project, audience, channelID string, result PublishedResult) error {
	var owner string
	var latest int64
	err := tx.QueryRow(ctx, `
		SELECT r.channel_id, r.revision
		FROM mcp_publication_channel c
		JOIN published_result_revision r ON r.channel_id = c.id
		WHERE c.project_id = $1 AND c.audience_id = $2 AND r.result_ref = $3
		ORDER BY r.revision DESC
		LIMIT 1
	`, project, audience, result.ResultRef).Scan(&owner, &latest)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if owner != "" && owner != channelID {
		return ErrPublishedRevisionConflict
	}
	if result.Revision <= latest {
		var identical bool
		err := tx.QueryRow(ctx, `
			SELECT projection = $4::jsonb FROM published_result_revision
			WHERE channel_id = $1 AND result_ref = $2 AND revision = $3
		`, channelID, result.ResultRef, result.Revision, result).Scan(&identical)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && !identical) {
			return ErrPublishedRevisionConflict
		}
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO published_result_revision (channel_id, projection) VALUES ($1, $2)`,
		channelID, result)
	return err
}

// Signal ingress closes basis links atomically with the ledger update. A
// withdrawal at the head also hides older anchors while River is still
// propagating intervening replacements.
const publicationBasisState = `
	CROSS JOIN LATERAL (
		SELECT max(b.stale_at) FILTER (WHERE b.status = 'stale_input') AS stale_at,
		       COALESCE(bool_or(head.op = 'withdraw'), false) AS withdrawn
		FROM signal_basis_link b
		JOIN external_signal_revision head
		  ON (head.project_id, head.connection_id, head.item) = (b.project_id, b.connection_id, b.item)
		 AND head.valid_to IS NULL
		WHERE b.project_id = $1 AND b.dependent_kind = 'published_result_revision'
		  AND b.dependent_id = %s.sequence::text
	) %s
`

// GetResult resolves a current result by reference or connection-scoped external key.
func (s *MCPExternalStore) GetResult(ctx context.Context, policy ExternalConsumerPolicy, query PublishedResultQuery, now time.Time) (ResultLookupResponse, error) {
	return s.getResult(ctx, policy, query, "", 0, now)
}

// GetChannelResult resolves a channel resource. Zero selects the latest revision.
// Historical revisions require both the current result and the requested revision to be visible.
func (s *MCPExternalStore) GetChannelResult(ctx context.Context, policy ExternalConsumerPolicy, channelID, resultRef string, revision int64, now time.Time) (ResultLookupResponse, error) {
	if channelID == "" || revision < 0 {
		return NeutralUnavailableResultResponse(), policy.AuthorizeToolCall(MCPToolGetResult)
	}
	return s.getResult(ctx, policy, PublishedResultQuery{ResultRef: resultRef}, channelID, revision, now)
}

func (s *MCPExternalStore) getResult(ctx context.Context, policy ExternalConsumerPolicy, query PublishedResultQuery, channelID string, revision int64, now time.Time) (ResultLookupResponse, error) {
	if err := policy.AuthorizeToolCall(MCPToolGetResult); err != nil {
		return NeutralUnavailableResultResponse(), err
	}
	query.ResultRef = strings.TrimSpace(query.ResultRef)
	query.ExternalKey = strings.TrimSpace(query.ExternalKey)
	if query.ResultRef == "" && query.ExternalKey == "" {
		return NeutralUnavailableResultResponse(), nil
	}
	rows, err := s.pool.Query(ctx, `
		SELECT c.connection_id, selected.projection,
		       CASE WHEN selected.sequence = latest.sequence THEN basis.stale_at END
		FROM mcp_publication_channel c
		JOIN published_result_revision latest ON latest.channel_id = c.id
		JOIN published_result_revision selected ON selected.channel_id = c.id
			AND selected.result_ref = latest.result_ref
			AND selected.revision = COALESCE(NULLIF($7::bigint, 0), latest.revision)
	`+fmt.Sprintf(publicationBasisState, "latest", "basis")+fmt.Sprintf(publicationBasisState, "selected", "selected_basis")+`
		WHERE c.project_id = $1 AND c.audience_id = $2
			AND (($3 = '' AND $5 = '') OR c.connection_id = $3)
			AND ($4 = '' OR latest.result_ref = $4)
			AND ($5 = '' OR latest.external_key = $5)
			AND ($6 = '' OR c.id = $6)
			AND NOT latest.withdrawn AND NOT basis.withdrawn AND NOT selected_basis.withdrawn
			AND (NOT $8::boolean OR latest.acceptance_origin = 'human_direct')
			AND NOT EXISTS (
				SELECT 1 FROM published_result_revision newer
				WHERE newer.channel_id = latest.channel_id AND newer.result_ref = latest.result_ref
					AND newer.revision > latest.revision
			)
		LIMIT 2
	`, policy.ProjectID, policy.AudienceID, policy.ConnectionID, query.ResultRef, query.ExternalKey,
		channelID, revision, policy.RequireHumanAcceptance)
	if err != nil {
		return NeutralUnavailableResultResponse(), fmt.Errorf("read published result: %w", err)
	}
	records, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (PublishedResultRecord, error) {
		record := PublishedResultRecord{Scope: PublishedResultScope{ProjectID: policy.ProjectID, AudienceID: policy.AudienceID}}
		var staleAt *time.Time
		err := row.Scan(&record.Scope.ConnectionID, &record.Result, &staleAt)
		if staleAt != nil {
			record.Result = record.Result.ApplyStaleInput(*staleAt)
		}
		return record, err
	})
	if err != nil {
		return NeutralUnavailableResultResponse(), fmt.Errorf("read published result: %w", err)
	}
	// A connection can reuse an external key. Ambiguous active matches require a reference.
	if len(records) != 1 {
		return NeutralUnavailableResultResponse(), nil
	}
	return LookupPublishedResult(policy, records, query, now)
}

// ListChanges returns a stable paginated snapshot followed by ordered deltas.
// consumerID is the authenticated consumer's stable identity, independent of Desk inbox state.
func (s *MCPExternalStore) ListChanges(ctx context.Context, policy ExternalConsumerPolicy, consumerID, token string, limit int, now time.Time) (ChangeFeedPage, error) {
	if err := policy.AuthorizeToolCall(MCPToolListChanges); err != nil {
		return ChangeFeedPage{}, err
	}
	if strings.TrimSpace(consumerID) == "" {
		return ChangeFeedPage{}, ErrExternalConsumerForbidden
	}
	if limit <= 0 {
		limit = 100
	}
	limit = min(limit, 500)
	fingerprint := policy.PermissionFingerprint()
	token = strings.TrimSpace(token)
	current := changeFeedCursor{}
	if token != "" {
		var reset string
		var err error
		current, reset, err = s.readConsumerCursor(ctx, consumerID, token, fingerprint)
		if err != nil {
			return ChangeFeedPage{}, err
		}
		if reset != "" {
			return resetRequiredPage(reset), nil
		}
	}

	snapshot := token == "" || current.SnapshotAfter != ""
	// Continuations retain their starting watermark even as new revisions commit.
	head := current.Seq
	if current.SnapshotAfter == "" {
		err := s.pool.QueryRow(ctx, `
			SELECT COALESCE(max(r.sequence), 0)
			FROM mcp_publication_channel c
			JOIN published_result_revision r ON r.channel_id = c.id
			WHERE c.project_id = $1 AND c.audience_id = $2 AND ($3 = '' OR c.connection_id = $3)
		`, policy.ProjectID, policy.AudienceID, policy.ConnectionID).Scan(&head)
		if err != nil {
			return ChangeFeedPage{}, fmt.Errorf("read change feed watermark: %w", err)
		}
	}
	page, next, err := s.readChangesPage(ctx, policy, snapshot, current, head, limit, now)
	if err != nil {
		return ChangeFeedPage{}, err
	}
	page.NextCursor, err = s.writeConsumerCursor(ctx, consumerID, fingerprint, next)
	if err != nil {
		return ChangeFeedPage{}, err
	}
	return page, nil
}

func (s *MCPExternalStore) readChangesPage(ctx context.Context, policy ExternalConsumerPolicy, snapshot bool, current changeFeedCursor, head int64, limit int, now time.Time) (ChangeFeedPage, changeFeedCursor, error) {
	const fromChannel = `
		FROM mcp_publication_channel c
		JOIN published_result_revision r ON r.channel_id = c.id
	`
	const inScope = `
		WHERE c.project_id = $1 AND c.audience_id = $2 AND ($3 = '' OR c.connection_id = $3)
			AND r.sequence <= $4
	`
	basisState := fmt.Sprintf(publicationBasisState, "r", "basis")
	query := `
		SELECT r.sequence, r.withdrawn, r.projection, basis.stale_at
	` + fromChannel + basisState + inScope + `
			AND r.sequence > $5 AND (NOT $6::boolean OR r.acceptance_origin = 'human_direct')
			AND NOT basis.withdrawn
		ORDER BY r.sequence
		LIMIT $7
	`
	mode := "delta"
	var after any = current.Seq
	if snapshot {
		mode, after = "snapshot", current.SnapshotAfter
		query = `
			SELECT r.sequence, r.withdrawn, r.projection, basis.stale_at
			FROM (
				SELECT DISTINCT ON (r.result_ref COLLATE "C")
					r.result_ref, r.sequence, r.withdrawn, r.acceptance_origin, r.projection
		` + fromChannel + inScope + `
					AND r.result_ref COLLATE "C" > $5
				ORDER BY r.result_ref COLLATE "C", r.sequence DESC
			) r
		` + basisState + `
			WHERE NOT r.withdrawn AND NOT basis.withdrawn
				AND (NOT $6::boolean OR r.acceptance_origin = 'human_direct')
			ORDER BY r.result_ref COLLATE "C"
			LIMIT $7
		`
	}
	rows, err := s.pool.Query(ctx, query, policy.ProjectID, policy.AudienceID, policy.ConnectionID,
		head, after, policy.RequireHumanAcceptance, limit+1)
	if err != nil {
		return ChangeFeedPage{}, changeFeedCursor{}, fmt.Errorf("read change feed: %w", err)
	}
	events, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (changeFeedEvent, error) {
		var ev changeFeedEvent
		var withdrawn bool
		var staleAt *time.Time
		err := row.Scan(&ev.seq, &withdrawn, &ev.result, &staleAt)
		ev.op = ChangeOpUpsert
		if withdrawn {
			ev.op = ChangeOpWithdraw
		} else if staleAt != nil {
			ev.result = ev.result.ApplyStaleInput(*staleAt)
		}
		return ev, err
	})
	if err != nil {
		return ChangeFeedPage{}, changeFeedCursor{}, fmt.Errorf("read change feed: %w", err)
	}
	next := changeFeedCursor{Seq: head}
	hasMore := len(events) > limit
	if hasMore {
		events = events[:limit]
		last := events[len(events)-1]
		if snapshot {
			next.SnapshotAfter = last.result.ResultRef
		} else {
			next.Seq = last.seq
		}
	}
	entries := make([]ChangeFeedEntry, 0, len(events))
	for _, ev := range events {
		if entry, visible := buildDeltaEntry(policy, ev, now); visible {
			entries = append(entries, entry)
		}
	}
	return ChangeFeedPage{Mode: mode, Entries: entries, HasMore: hasMore}, next, nil
}

func (s *MCPExternalStore) readConsumerCursor(ctx context.Context, consumerID, rawToken, fingerprint string) (changeFeedCursor, string, error) {
	token, err := uuid.Parse(rawToken)
	if err != nil {
		return changeFeedCursor{}, "invalid_cursor", nil
	}
	var cursor changeFeedCursor
	err = s.pool.QueryRow(ctx, `
		SELECT permission_fingerprint, sequence, snapshot_after
		FROM mcp_consumer_cursor
		WHERE token = $1 AND consumer_id = $2 AND expires_at > now()
	`, token.String(), consumerID).Scan(&cursor.PermHash, &cursor.Seq, &cursor.SnapshotAfter)
	if errors.Is(err, pgx.ErrNoRows) {
		return changeFeedCursor{}, "cursor_expired", nil
	}
	if err != nil {
		return changeFeedCursor{}, "", fmt.Errorf("read consumer cursor: %w", err)
	}
	if cursor.PermHash != fingerprint {
		return changeFeedCursor{}, "permissions_changed", nil
	}
	return cursor, "", nil
}

func (s *MCPExternalStore) writeConsumerCursor(ctx context.Context, consumerID, fingerprint string, next changeFeedCursor) (string, error) {
	if _, err := s.pool.Exec(ctx, `DELETE FROM mcp_consumer_cursor WHERE consumer_id = $1 AND expires_at <= now()`, consumerID); err != nil {
		return "", fmt.Errorf("prune expired consumer cursors: %w", err)
	}
	var token string
	err := s.pool.QueryRow(ctx, `
		INSERT INTO mcp_consumer_cursor (consumer_id, permission_fingerprint, sequence, snapshot_after, expires_at)
		VALUES ($1, $2, $3, $4, now() + interval '7 days')
		ON CONFLICT (consumer_id, permission_fingerprint, sequence, snapshot_after) DO UPDATE
		SET expires_at = EXCLUDED.expires_at,
			token = CASE WHEN mcp_consumer_cursor.expires_at > now()
				THEN mcp_consumer_cursor.token ELSE EXCLUDED.token END
		RETURNING token::text
	`, consumerID, fingerprint, next.Seq, next.SnapshotAfter).Scan(&token)
	if err != nil {
		return "", fmt.Errorf("write consumer cursor: %w", err)
	}
	return token, nil
}
