package desk

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"vernier/internal/desk/integrations"
	"vernier/internal/desk/knowledge"
)

const signalPublicationKind = "published_result_revision"

// SignalPipeline connects the Signal v1 ledger, local shared context, and MCP
// publication history. Ingress through SignalV1Store (including its HTTP
// handler) enqueues propagation in the ledger's transaction.
type SignalPipeline struct {
	db     *pgxpool.Pool
	memory *knowledge.LocalPG17Provider
}

func NewSignalPipeline(db *pgxpool.Pool) *SignalPipeline {
	return &SignalPipeline{db: db, memory: knowledge.NewLocalPG17Provider(db)}
}

// SignalSourceURI is the stable SharedContext source URI for an authorized
// signal item. Use the ledger's opaque revision and content digest as the
// other fields of the SharedContext anchor.
func SignalSourceURI(key knowledge.SignalV1ItemKey) string {
	return "urn:vernier:signal-v1:" + url.PathEscape(key.Project) + "/" +
		url.PathEscape(key.Connection) + "/" + url.PathEscape(key.Item)
}

// Publish binds an approved, server-projected result to the observation used
// by its reviewed task. Scope and publication input are resolved by the server.
// The decision supplies the acceptance origin; the signal is only a dependency.
func (p *SignalPipeline) Publish(ctx context.Context, key knowledge.SignalV1ItemKey, revision, channel string,
	requestID int64, input integrations.PublishedResultInput) (integrations.PublishedResult, error) {
	var result integrations.PublishedResult
	err := pgx.BeginTxFunc(ctx, p.db, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		if err := lockSignalConnection(ctx, tx, key); err != nil {
			return err
		}
		var taskID string
		if err := tx.QueryRow(ctx, `
			SELECT o.origin, r.task_id::text FROM decision d
			JOIN decision_origin o USING (request_id)
			JOIN review_request r ON r.id = d.request_id
			WHERE d.request_id = $1 AND d.verdict = 'approve'`, requestID).
			Scan(&input.AcceptanceOrigin, &taskID); err != nil {
			return fmt.Errorf("resolve approved decision origin: %w", err)
		}
		input.Acceptance = integrations.AcceptanceAccepted
		var err error
		result, err = integrations.ProjectPublishedResult(input)
		if err != nil {
			return err
		}
		var audience string
		if err := tx.QueryRow(ctx, `
			SELECT audience_id FROM mcp_publication_channel
			WHERE id = $1 AND project_id = $2 AND connection_id IN ('', $3)`,
			channel, key.Project, key.Connection).Scan(&audience); err != nil {
			return fmt.Errorf("resolve signal publication channel: %w", err)
		}
		if err := lockSignalAudience(ctx, tx, key.Project, audience); err != nil {
			return err
		}
		return publishSignalResult(ctx, tx, key, revision, channel, audience, taskID, result)
	})
	if err != nil {
		return integrations.PublishedResult{}, fmt.Errorf("publish signal result: %w", err)
	}
	return result, nil
}

func publishSignalResult(ctx context.Context, tx pgx.Tx, key knowledge.SignalV1ItemKey, revision,
	channel, audience, taskID string, result integrations.PublishedResult) error {
	var taskBasisStatus string
	if err := tx.QueryRow(ctx, `
		SELECT status FROM signal_basis_link
		WHERE (project_id, connection_id, item, revision) = ($1, $2, $3, $4)
		  AND dependent_kind = 'task' AND dependent_id = $5`,
		key.Project, key.Connection, key.Item, revision, taskID).Scan(&taskBasisStatus); err != nil {
		return fmt.Errorf("resolve reviewed task's signal basis link: %w", err)
	}

	var identical bool
	err := tx.QueryRow(ctx, `
		SELECT r.channel_id = $5 AND r.projection = $6::jsonb AND EXISTS (
			SELECT FROM signal_basis_link b
			WHERE (b.project_id, b.connection_id, b.item, b.revision, b.dependent_kind, b.dependent_id)
			    = ($1, $7, $8, $9, $10, r.sequence::text)
		)
		FROM published_result_revision r JOIN mcp_publication_channel c ON c.id = r.channel_id
		WHERE c.project_id = $1 AND c.audience_id = $2 AND r.result_ref = $3 AND r.revision = $4`,
		key.Project, audience, result.ResultRef, result.Revision, channel, result,
		key.Connection, key.Item, revision, signalPublicationKind).Scan(&identical)
	switch {
	case err == nil && identical:
		return nil
	case err == nil:
		return integrations.ErrPublishedRevisionConflict
	case !errors.Is(err, pgx.ErrNoRows):
		return err
	}

	if taskBasisStatus != "active" {
		return errors.New("reviewed task requires an active signal basis link")
	}

	var conflict bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT FROM published_result_revision r JOIN mcp_publication_channel c ON c.id = r.channel_id
			WHERE c.project_id = $1 AND c.audience_id = $2 AND r.result_ref = $3
			  AND (r.channel_id <> $4 OR r.revision >= $5)
		)`, key.Project, audience, result.ResultRef, channel, result.Revision).Scan(&conflict); err != nil {
		return err
	}
	if conflict {
		return integrations.ErrPublishedRevisionConflict
	}
	return appendSignalPublication(ctx, tx, key, revision, channel, result)
}

type signalPropagation struct {
	id, number         int64
	key                knowledge.SignalV1ItemKey
	revision, replaces string
	op                 knowledge.SignalV1Op
	recordedAt         time.Time
}

const signalPropagationColumns = `o.id, o.revision_num, o.project_id, o.connection_id, o.external_object_id, o.revision,
	COALESCE(r.replaces, ''), o.event_kind, r.recorded_at`

const signalPropagationFrom = `FROM signal_propagation_outbox o
	JOIN external_signal_revision r ON (r.project_id, r.connection_id, r.item, r.revision)
	    = (o.project_id, o.connection_id, o.external_object_id, o.revision)`

const signalPropagationReady = `NOT EXISTS (
	SELECT FROM signal_propagation_outbox prior
	WHERE (prior.project_id, prior.connection_id, prior.external_object_id)
	    = (o.project_id, o.connection_id, o.external_object_id)
	  AND prior.status = 'pending' AND prior.revision_num < o.revision_num
)`

func (e *signalPropagation) scan(row pgx.Row, extra ...any) error {
	fields := []any{&e.id, &e.number, &e.key.Project, &e.key.Connection, &e.key.Item, &e.revision,
		&e.replaces, &e.op, &e.recordedAt}
	return row.Scan(append(fields, extra...)...)
}

// ProcessPending attempts up to limit queued events. A failed event stays
// pending and blocks later events for its item. Other items can still advance.
func (p *SignalPipeline) ProcessPending(ctx context.Context, limit int) (int, error) {
	var after int64
	var processed int
	var failures error
	for range limit {
		event, err := p.nextSignalPropagation(ctx, after)
		if errors.Is(err, pgx.ErrNoRows) {
			break
		}
		if err != nil {
			return processed, errors.Join(failures, err)
		}
		after = event.number
		changed, err := p.processSignalPropagation(ctx, event)
		failures = errors.Join(failures, err)
		if changed {
			processed++
		}
	}
	return processed, failures
}

func (p *SignalPipeline) nextSignalPropagation(ctx context.Context, after int64) (signalPropagation, error) {
	var e signalPropagation
	err := e.scan(p.db.QueryRow(ctx, `SELECT `+signalPropagationColumns+` `+signalPropagationFrom+`
		WHERE o.status = 'pending' AND o.revision_num > $1 AND `+signalPropagationReady+`
		ORDER BY o.revision_num LIMIT 1`, after))
	return e, err
}

func (p *SignalPipeline) processSignalPropagation(ctx context.Context, event signalPropagation) (bool, error) {
	changed, err := p.propagateSignal(ctx, event)
	if err == nil {
		return changed, nil
	}
	_, recordErr := p.db.Exec(ctx, `
		UPDATE signal_propagation_outbox SET attempts = attempts + 1, last_error = $2
		WHERE id = $1 AND status = 'pending'`, event.id, err.Error())
	return false, errors.Join(fmt.Errorf("propagate signal event %d: %w", event.id, err), recordErr)
}

func (p *SignalPipeline) propagateSignal(ctx context.Context, event signalPropagation) (bool, error) {
	// SharedContext commits in its own transaction. Its source tombstone makes
	// replay safe if the worker exits before the publication transaction.
	if event.replaces != "" {
		err := p.memory.Invalidate(ctx, knowledge.SharedContextInvalidation{
			ProjectID: event.key.Project, SourceURI: SignalSourceURI(event.key),
			Revision: event.replaces, Reason: string(event.op),
		})
		if err != nil {
			return false, err
		}
	}

	var changed bool
	err := pgx.BeginTxFunc(ctx, p.db, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		var status string
		if err := tx.QueryRow(ctx, "SELECT status FROM signal_propagation_outbox WHERE id = $1 FOR UPDATE",
			event.id).Scan(&status); err != nil || status == "processed" {
			return err
		}
		if event.replaces != "" {
			if err := propagateSignalPublications(ctx, tx, event); err != nil {
				return err
			}
		}
		_, err := tx.Exec(ctx, `
			UPDATE signal_propagation_outbox SET status = 'processed', attempts = attempts + 1,
			       last_error = NULL, processed_at = clock_timestamp() WHERE id = $1`, event.id)
		changed = err == nil
		return err
	})
	return changed && err == nil, err
}

type signalPublication struct {
	Sequence int64
	Channel  string
	Audience string
	Result   integrations.PublishedResult
}

func propagateSignalPublications(ctx context.Context, tx pgx.Tx, event signalPropagation) error {
	key := event.key
	// The ledger closes basis links in the ingress transaction. Use its
	// connection lock when inheriting links, including for a replacement
	// already closed by a queued withdrawal.
	if err := lockSignalConnection(ctx, tx, key); err != nil {
		return err
	}
	rows, err := tx.Query(ctx, `
		SELECT r.sequence, r.channel_id, c.audience_id, r.projection
		FROM signal_basis_link b
		JOIN published_result_revision r ON r.sequence =
		    CASE WHEN b.dependent_kind = $5 THEN b.dependent_id::bigint END
		JOIN mcp_publication_channel c ON c.id = r.channel_id AND c.project_id = b.project_id
		WHERE (b.project_id, b.connection_id, b.item, b.revision) = ($1, $2, $3, $4)
		  AND b.dependent_kind = $5 AND b.status = 'stale_input'
		ORDER BY c.audience_id COLLATE "C", r.sequence`,
		key.Project, key.Connection, key.Item, event.replaces, signalPublicationKind)
	if err != nil {
		return err
	}
	linked, err := pgx.CollectRows(rows, pgx.RowToStructByPos[signalPublication])
	if err != nil {
		return err
	}
	var lockedAudience string
	for _, publication := range linked {
		if publication.Audience != lockedAudience {
			if err := lockSignalAudience(ctx, tx, key.Project, publication.Audience); err != nil {
				return err
			}
			lockedAudience = publication.Audience
		}
		if err := publication.propagate(ctx, tx, event); err != nil {
			return err
		}
	}
	return nil
}

func (publication signalPublication) propagate(ctx context.Context, tx pgx.Tx, event signalPropagation) error {
	var latest int64
	if err := tx.QueryRow(ctx, `
		SELECT sequence FROM published_result_revision
		WHERE channel_id = $1 AND result_ref = $2 ORDER BY revision DESC LIMIT 1`,
		publication.Channel, publication.Result.ResultRef).Scan(&latest); err != nil {
		return err
	}
	if latest != publication.Sequence || publication.Result.Acceptance == integrations.AcceptanceWithdrawn {
		return nil
	}

	result := publication.Result
	if event.op == knowledge.SignalV1Withdraw {
		result = result.WithdrawnCopy(result.Revision+1, event.recordedAt)
		_, err := insertSignalPublication(ctx, tx, publication.Channel, result)
		return err
	}
	result = result.ApplyStaleInput(event.recordedAt)
	result.Revision++
	return appendSignalPublication(ctx, tx, event.key, event.revision, publication.Channel, result)
}

func lockSignalConnection(ctx context.Context, tx pgx.Tx, key knowledge.SignalV1ItemKey) error {
	var id string
	return tx.QueryRow(ctx, `SELECT connection_id FROM external_connection
		WHERE project_id = $1 AND connection_id = $2 FOR UPDATE`, key.Project, key.Connection).Scan(&id)
}

func lockSignalAudience(ctx context.Context, tx pgx.Tx, project, audience string) error {
	// Match MCPExternalStore's writer lock so cursors see committed revisions in order.
	_, err := tx.Exec(ctx, `
		SELECT pg_advisory_xact_lock(hashtextextended(
			jsonb_build_array('vernier.mcp.publication', $1::text, $2::text)::text, 0))`, project, audience)
	return err
}

func appendSignalPublication(ctx context.Context, tx pgx.Tx, key knowledge.SignalV1ItemKey,
	revision, channel string, result integrations.PublishedResult) error {
	sequence, err := insertSignalPublication(ctx, tx, channel, result)
	if err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, `
		INSERT INTO signal_basis_link (project_id, connection_id, item, revision, dependent_kind, dependent_id, status, stale_at)
		SELECT project_id, connection_id, item, revision, $5, $6,
		       CASE WHEN valid_to IS NULL THEN 'active' ELSE 'stale_input' END, valid_to
		FROM external_signal_revision
		WHERE (project_id, connection_id, item, revision) = ($1, $2, $3, $4) AND op = 'observe'`,
		key.Project, key.Connection, key.Item, revision, signalPublicationKind, strconv.FormatInt(sequence, 10))
	if err == nil && tag.RowsAffected() != 1 {
		return errors.New("missing signal observation for publication")
	}
	return err
}

func insertSignalPublication(ctx context.Context, tx pgx.Tx, channel string, result integrations.PublishedResult) (int64, error) {
	// The store's projected row, basis link, and outbox checkpoint must share a
	// transaction. Consumers read these rows through MCPExternalStore.
	var sequence int64
	err := tx.QueryRow(ctx, `INSERT INTO published_result_revision (channel_id, projection)
		VALUES ($1, $2) RETURNING sequence`, channel, result).Scan(&sequence)
	return sequence, err
}
