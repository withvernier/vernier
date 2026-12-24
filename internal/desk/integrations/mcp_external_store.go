package integrations

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"vernier/internal/desk/dbgen"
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
	id, err := dbgen.New(s.pool).EnsureMCPPublicationChannel(ctx, dbgen.EnsureMCPPublicationChannelParams{
		ProjectID:    scope.ProjectID,
		AudienceID:   scope.AudienceID,
		ConnectionID: scope.ConnectionID,
	})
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
		q := dbgen.New(tx)
		scope, err := q.GetMCPPublicationChannelScope(ctx, channelID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrPublicationChannelNotFound
		}
		if err != nil {
			return err
		}
		// Feeds can span connections. Serialize writers within the audience so
		// a higher sequence cannot become visible ahead of a lower one.
		if err := q.LockMCPPublicationAudience(ctx, dbgen.LockMCPPublicationAudienceParams{
			ProjectID:  scope.ProjectID,
			AudienceID: scope.AudienceID,
		}); err != nil {
			return err
		}
		return appendPublishedRevision(ctx, tx, scope.ProjectID, scope.AudienceID, channelID, result)
	})
	if err != nil {
		return PublishedResult{}, fmt.Errorf("publish result: %w", err)
	}
	return result, nil
}

func appendPublishedRevision(ctx context.Context, tx pgx.Tx, project, audience, channelID string, result PublishedResult) error {
	q := dbgen.New(tx)
	latest, err := q.GetLatestMCPPublishedRevision(ctx, dbgen.GetLatestMCPPublishedRevisionParams{
		ProjectID:  project,
		AudienceID: audience,
		ResultRef:  result.ResultRef,
	})
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if latest.ChannelID != "" && latest.ChannelID != channelID {
		return ErrPublishedRevisionConflict
	}
	projection, err := json.Marshal(result)
	if err != nil {
		return err
	}
	if result.Revision <= latest.Revision {
		identical, err := q.IsMCPPublishedProjectionIdentical(ctx, dbgen.IsMCPPublishedProjectionIdenticalParams{
			Projection: projection,
			ChannelID:  channelID,
			ResultRef:  result.ResultRef,
			Revision:   result.Revision,
		})
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && !identical) {
			return ErrPublishedRevisionConflict
		}
		return err
	}
	return q.InsertMCPPublishedResultRevision(ctx, dbgen.InsertMCPPublishedResultRevisionParams{
		ChannelID:  channelID,
		Projection: projection,
	})
}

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
	rows, err := dbgen.New(s.pool).GetMCPPublishedResults(ctx, dbgen.GetMCPPublishedResultsParams{
		Revision:               revision,
		ProjectID:              policy.ProjectID,
		AudienceID:             policy.AudienceID,
		ConnectionID:           policy.ConnectionID,
		ExternalKey:            query.ExternalKey,
		ResultRef:              query.ResultRef,
		ChannelID:              channelID,
		RequireHumanAcceptance: policy.RequireHumanAcceptance,
	})
	if err != nil {
		return NeutralUnavailableResultResponse(), fmt.Errorf("read published result: %w", err)
	}
	records := make([]PublishedResultRecord, 0, len(rows))
	for _, row := range rows {
		record := PublishedResultRecord{Scope: PublishedResultScope{
			ProjectID:    policy.ProjectID,
			AudienceID:   policy.AudienceID,
			ConnectionID: row.ConnectionID,
		}}
		if err := json.Unmarshal(row.Projection, &record.Result); err != nil {
			return NeutralUnavailableResultResponse(), fmt.Errorf("read published result: %w", err)
		}
		if row.StaleAt != nil {
			record.Result = record.Result.ApplyStaleInput(*row.StaleAt)
		}
		records = append(records, record)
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
		var err error
		head, err = dbgen.New(s.pool).GetMCPChangesHeadSequence(ctx, dbgen.GetMCPChangesHeadSequenceParams{
			ProjectID:    policy.ProjectID,
			AudienceID:   policy.AudienceID,
			ConnectionID: policy.ConnectionID,
		})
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
	q := dbgen.New(s.pool)
	mode := "delta"
	var events []changeFeedEvent
	if snapshot {
		mode = "snapshot"
		rows, err := q.ListMCPChangesSnapshot(ctx, dbgen.ListMCPChangesSnapshotParams{
			ProjectID:              policy.ProjectID,
			AudienceID:             policy.AudienceID,
			ConnectionID:           policy.ConnectionID,
			HeadSequence:           head,
			AfterResultRef:         current.SnapshotAfter,
			RequireHumanAcceptance: policy.RequireHumanAcceptance,
			PageLimit:              int32(limit + 1),
		})
		if err != nil {
			return ChangeFeedPage{}, changeFeedCursor{}, fmt.Errorf("read change feed: %w", err)
		}
		events = make([]changeFeedEvent, 0, len(rows))
		for _, row := range rows {
			ev, err := decodeChangeFeedEvent(row.Sequence, row.Withdrawn, row.Projection, row.StaleAt)
			if err != nil {
				return ChangeFeedPage{}, changeFeedCursor{}, fmt.Errorf("read change feed: %w", err)
			}
			events = append(events, ev)
		}
	} else {
		rows, err := q.ListMCPChangesDelta(ctx, dbgen.ListMCPChangesDeltaParams{
			ProjectID:              policy.ProjectID,
			AudienceID:             policy.AudienceID,
			ConnectionID:           policy.ConnectionID,
			HeadSequence:           head,
			AfterSequence:          current.Seq,
			RequireHumanAcceptance: policy.RequireHumanAcceptance,
			PageLimit:              int32(limit + 1),
		})
		if err != nil {
			return ChangeFeedPage{}, changeFeedCursor{}, fmt.Errorf("read change feed: %w", err)
		}
		events = make([]changeFeedEvent, 0, len(rows))
		for _, row := range rows {
			ev, err := decodeChangeFeedEvent(row.Sequence, row.Withdrawn, row.Projection, row.StaleAt)
			if err != nil {
				return ChangeFeedPage{}, changeFeedCursor{}, fmt.Errorf("read change feed: %w", err)
			}
			events = append(events, ev)
		}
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

func decodeChangeFeedEvent(seq int64, withdrawn bool, projection json.RawMessage, staleAt *time.Time) (changeFeedEvent, error) {
	ev := changeFeedEvent{seq: seq, op: ChangeOpUpsert}
	if err := json.Unmarshal(projection, &ev.result); err != nil {
		return changeFeedEvent{}, err
	}
	if withdrawn {
		ev.op = ChangeOpWithdraw
	} else if staleAt != nil {
		ev.result = ev.result.ApplyStaleInput(*staleAt)
	}
	return ev, nil
}

func (s *MCPExternalStore) readConsumerCursor(ctx context.Context, consumerID, rawToken, fingerprint string) (changeFeedCursor, string, error) {
	token, err := uuid.Parse(rawToken)
	if err != nil {
		return changeFeedCursor{}, "invalid_cursor", nil
	}
	row, err := dbgen.New(s.pool).GetMCPConsumerCursor(ctx, dbgen.GetMCPConsumerCursorParams{
		Token:      token.String(),
		ConsumerID: consumerID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return changeFeedCursor{}, "cursor_expired", nil
	}
	if err != nil {
		return changeFeedCursor{}, "", fmt.Errorf("read consumer cursor: %w", err)
	}
	cursor := changeFeedCursor{
		PermHash:      row.PermissionFingerprint,
		Seq:           row.Sequence,
		SnapshotAfter: row.SnapshotAfter,
	}
	if cursor.PermHash != fingerprint {
		return changeFeedCursor{}, "permissions_changed", nil
	}
	return cursor, "", nil
}

func (s *MCPExternalStore) writeConsumerCursor(ctx context.Context, consumerID, fingerprint string, next changeFeedCursor) (string, error) {
	q := dbgen.New(s.pool)
	if err := q.DeleteExpiredMCPConsumerCursors(ctx, consumerID); err != nil {
		return "", fmt.Errorf("prune expired consumer cursors: %w", err)
	}
	token, err := q.UpsertMCPConsumerCursor(ctx, dbgen.UpsertMCPConsumerCursorParams{
		ConsumerID:            consumerID,
		PermissionFingerprint: fingerprint,
		Sequence:              next.Seq,
		SnapshotAfter:         next.SnapshotAfter,
	})
	if err != nil {
		return "", fmt.Errorf("write consumer cursor: %w", err)
	}
	return token, nil
}
