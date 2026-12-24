package knowledge

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"vernier/internal/rag"
	"vernier/internal/security"
)

// SignalV1Store persists deliveries and their provenance within authenticated
// project and connection scopes. Callers authorize the scope before using it.
type SignalV1Store struct {
	db *pgxpool.Pool
}

func NewSignalV1Store(db *pgxpool.Pool) *SignalV1Store {
	return &SignalV1Store{db: db}
}

// PutConnection saves a server-managed binding. Existing revisions retain the
// policy recorded at the time of delivery.
func (s *SignalV1Store) PutConnection(ctx context.Context, connection Connection) error {
	if connection.DefaultConfidentiality == "" {
		connection.DefaultConfidentiality = "private"
	}
	_, err := s.db.Exec(ctx, `
		INSERT INTO external_connection (project_id, connection_id, state, mode, confidentiality, origin_host)
		VALUES ($1, $2, $3, $4, $5, $6)
		ON CONFLICT (project_id, connection_id) DO UPDATE SET
			state = EXCLUDED.state, mode = EXCLUDED.mode,
			confidentiality = EXCLUDED.confidentiality, origin_host = EXCLUDED.origin_host`,
		connection.Project, connection.ID, connection.State, connection.Mode,
		connection.DefaultConfidentiality, connection.OriginHost)
	return err
}

const signalV1ConnectionQuery = `
	SELECT state, mode, confidentiality, origin_host
	FROM external_connection WHERE project_id = $1 AND connection_id = $2`

func scanSignalV1Connection(row pgx.Row, project, id string) (Connection, error) {
	connection := Connection{Project: project, ID: id}
	err := row.Scan(&connection.State, &connection.Mode, &connection.DefaultConfidentiality, &connection.OriginHost)
	return connection, err
}

func (s *SignalV1Store) Connection(ctx context.Context, project, id string) (Connection, error) {
	return scanSignalV1Connection(s.db.QueryRow(ctx, signalV1ConnectionQuery, project, id), project, id)
}

// Receive checks the binding in the database on every delivery. Locking that
// row serializes first deliveries, CAS updates, policy edits, and basis writes.
func (s *SignalV1Store) Receive(ctx context.Context, project, id string, deliveredBy DeliveredBy, body []byte) (SignalV1Receipt, error) {
	var receipt SignalV1Receipt
	err := pgx.BeginTxFunc(ctx, s.db, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		connection, err := scanSignalV1Connection(
			tx.QueryRow(ctx, signalV1ConnectionQuery+" FOR UPDATE", project, id), project, id)
		if err != nil {
			return err
		}
		receipt, err = receiveSignalV1(ctx, tx, connection, deliveredBy, body)
		return err
	})
	if err != nil {
		return SignalV1Receipt{}, fmt.Errorf("receive signal v1: %w", err)
	}
	return receipt, nil
}

func receiveSignalV1(ctx context.Context, tx pgx.Tx, connection Connection, deliveredBy DeliveredBy, body []byte) (SignalV1Receipt, error) {
	if connection.State != ConnectionEnabled ||
		(deliveredBy != DeliveredByBoundConnection && deliveredBy != DeliveredByAssistantRelay) {
		return new(SignalV1Ledger).Receive(connection, deliveredBy, body)
	}
	signal, err := ParseSignalV1(body, connection)
	if err != nil {
		return SignalV1Receipt{Status: SignalV1InvalidRevision}, nil
	}
	key := SignalV1ItemKey{Project: connection.Project, Connection: connection.ID, Item: signal.Item}
	item, err := loadSignalV1Item(ctx, tx, key, signal.Revision)
	if err != nil {
		return SignalV1Receipt{}, err
	}
	ledger := SignalV1Ledger{items: map[SignalV1ItemKey]*signalV1Item{key: item}}
	revision := SignalV1Revision{
		Envelope: signal, DeliveredBy: deliveredBy, Integrity: security.TrustUntrustedExternal,
		Confidentiality: connection.DefaultConfidentiality,
	}
	receipt := ledger.receive(key, revision)
	switch receipt.Status {
	case SignalV1Accepted, SignalV1WithdrawalRecorded:
		return receipt, persistSignalV1Revision(ctx, tx, key, revision)
	default:
		return receipt, nil
	}
}

func loadSignalV1Item(ctx context.Context, tx pgx.Tx, key SignalV1ItemKey, revision string) (*signalV1Item, error) {
	var head SignalV1Revision
	var thread string
	err := tx.QueryRow(ctx, `
		SELECT head.envelope, head.confidentiality, COALESCE(first.envelope->>'thread', '')
		FROM external_signal_revision AS head
		JOIN external_signal_revision AS first USING (project_id, connection_id, item)
		WHERE head.project_id = $1 AND head.connection_id = $2 AND head.item = $3
			AND head.valid_to IS NULL AND first.replaces IS NULL`,
		key.Project, key.Connection, key.Item).Scan(&head.Envelope, &head.Confidentiality, &thread)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	item := &signalV1Item{
		head: head.Envelope.Revision, thread: thread,
		revisions: map[string]SignalV1Revision{head.Envelope.Revision: head},
	}
	if revision == item.head {
		return item, nil
	}
	var prior SignalV1Revision
	err = tx.QueryRow(ctx, `
		SELECT envelope FROM external_signal_revision
		WHERE project_id = $1 AND connection_id = $2 AND item = $3 AND revision = $4`,
		key.Project, key.Connection, key.Item, revision).Scan(&prior.Envelope)
	if errors.Is(err, pgx.ErrNoRows) {
		return item, nil
	}
	item.revisions[revision] = prior
	return item, err
}

func persistSignalV1Revision(ctx context.Context, tx pgx.Tx, key SignalV1ItemKey, revision SignalV1Revision) error {
	signal := revision.Envelope
	body, err := json.Marshal(signal)
	if err != nil {
		return err
	}
	digest := sha256.Sum256(body)
	var recordedAt time.Time
	if err := tx.QueryRow(ctx, "SELECT clock_timestamp()").Scan(&recordedAt); err != nil {
		return err
	}
	if signal.Replaces != "" {
		if err := closeSignalV1Revision(ctx, tx, key, signal, recordedAt); err != nil {
			return err
		}
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO external_signal_revision (
			project_id, connection_id, item, revision, replaces, op, envelope, content_sha256,
			delivered_by, integrity, confidentiality, valid_from, recorded_at
		) VALUES ($1, $2, $3, $4, NULLIF($5, ''), $6, $7, $8, $9, $10, $11, $12, $12)`,
		key.Project, key.Connection, key.Item, signal.Revision, signal.Replaces, signal.Op, body,
		hex.EncodeToString(digest[:]), revision.DeliveredBy, revision.Integrity, revision.Confidentiality, recordedAt)
	return err
}

func closeSignalV1Revision(ctx context.Context, tx pgx.Tx, key SignalV1ItemKey, signal SignalV1, at time.Time) error {
	_, err := tx.Exec(ctx, `
		UPDATE external_signal_revision SET valid_to = $5,
			superseded_at = CASE WHEN $6 = 'observe' THEN $5::timestamptz END,
			invalidated_at = CASE WHEN $6 = 'withdraw' THEN $5::timestamptz END
		WHERE project_id = $1 AND connection_id = $2 AND item = $3 AND revision = $4`,
		key.Project, key.Connection, key.Item, signal.Replaces, at, signal.Op)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `
		UPDATE signal_basis_link SET status = 'stale_input', stale_at = $5
		WHERE project_id = $1 AND connection_id = $2 AND item = $3 AND revision = $4 AND status = 'active'`,
		key.Project, key.Connection, key.Item, signal.Replaces, at)
	return err
}

type SignalV1StoredRevision struct {
	SignalV1Revision
	ContentSHA256 string
	ValidFrom     time.Time
	RecordedAt    time.Time
	ValidTo       *time.Time
	SupersededAt  *time.Time
	InvalidatedAt *time.Time
}

const signalV1RevisionQuery = `
	SELECT envelope, delivered_by, integrity, confidentiality, content_sha256,
		valid_from, recorded_at, valid_to, superseded_at, invalidated_at
	FROM external_signal_revision
	WHERE project_id = $1 AND connection_id = $2`

func scanSignalV1Revision(row pgx.CollectableRow) (SignalV1StoredRevision, error) {
	var r SignalV1StoredRevision
	err := row.Scan(&r.Envelope, &r.DeliveredBy, &r.Integrity, &r.Confidentiality, &r.ContentSHA256,
		&r.ValidFrom, &r.RecordedAt, &r.ValidTo, &r.SupersededAt, &r.InvalidatedAt)
	return r, err
}

// Revision returns one revision from the authorized item history.
func (s *SignalV1Store) Revision(ctx context.Context, key SignalV1ItemKey, revision string) (SignalV1StoredRevision, error) {
	rows, err := s.db.Query(ctx, signalV1RevisionQuery+" AND item = $3 AND revision = $4",
		key.Project, key.Connection, key.Item, revision)
	if err != nil {
		return SignalV1StoredRevision{}, err
	}
	return pgx.CollectExactlyOneRow(rows, scanSignalV1Revision)
}

// ListSignals returns current heads, including withdrawal tombstones.
func (s *SignalV1Store) ListSignals(ctx context.Context, project, id string) ([]SignalV1StoredRevision, error) {
	rows, err := s.db.Query(ctx, signalV1RevisionQuery+" AND valid_to IS NULL ORDER BY item", project, id)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, scanSignalV1Revision)
}

// ListRevisions returns all revisions in acceptance order.
func (s *SignalV1Store) ListRevisions(ctx context.Context, key SignalV1ItemKey) ([]SignalV1StoredRevision, error) {
	rows, err := s.db.Query(ctx, signalV1RevisionQuery+" AND item = $3 ORDER BY sequence", key.Project, key.Connection, key.Item)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, scanSignalV1Revision)
}

type SignalV1BasisLink struct {
	DependentKind string
	DependentID   string
	Status        string
	StaleAt       *time.Time
}

// AddBasisLink records a dependent's use of a signal revision. A late link to a
// closed revision starts stale. Callers use versioned dependent IDs and record
// all signal anchors inherited through upstream derivations.
func (s *SignalV1Store) AddBasisLink(ctx context.Context, key SignalV1ItemKey, revision, kind, dependentID string) error {
	if strings.TrimSpace(kind) == "" || strings.TrimSpace(dependentID) == "" {
		return errors.New("signal v1: dependent kind and ID are required")
	}
	return pgx.BeginTxFunc(ctx, s.db, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		if _, err := scanSignalV1Connection(
			tx.QueryRow(ctx, signalV1ConnectionQuery+" FOR UPDATE", key.Project, key.Connection), key.Project, key.Connection); err != nil {
			return err
		}
		var validTo *time.Time
		if err := tx.QueryRow(ctx, `
			SELECT valid_to FROM external_signal_revision
			WHERE project_id = $1 AND connection_id = $2 AND item = $3 AND revision = $4 AND op = 'observe'`,
			key.Project, key.Connection, key.Item, revision).Scan(&validTo); err != nil {
			return err
		}
		status := "active"
		if validTo != nil {
			status = SignalV1StaleInput
		}
		_, err := tx.Exec(ctx, `
			INSERT INTO signal_basis_link (project_id, connection_id, item, revision, dependent_kind, dependent_id, status, stale_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8) ON CONFLICT DO NOTHING`,
			key.Project, key.Connection, key.Item, revision, kind, dependentID, status, validTo)
		return err
	})
}

func (s *SignalV1Store) BasisLinks(ctx context.Context, key SignalV1ItemKey, revision string) ([]SignalV1BasisLink, error) {
	rows, err := s.db.Query(ctx, `
		SELECT dependent_kind, dependent_id, status, stale_at FROM signal_basis_link
		WHERE project_id = $1 AND connection_id = $2 AND item = $3 AND revision = $4
		ORDER BY dependent_kind, dependent_id`, key.Project, key.Connection, key.Item, revision)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[SignalV1BasisLink])
}

var ErrDecisionOriginConflict = errors.New("decision origin already recorded with a different value")

// RecordDecisionOrigin attaches provenance to an existing decision. Repeating
// the same record is safe, and the original provenance is immutable.
func (s *SignalV1Store) RecordDecisionOrigin(ctx context.Context, requestID int64, origin rag.Origin) error {
	tag, err := s.db.Exec(ctx, `
		INSERT INTO decision_origin (request_id, origin) VALUES ($1, $2)
		ON CONFLICT (request_id) DO NOTHING`, requestID, origin)
	if err != nil || tag.RowsAffected() == 1 {
		return err
	}
	prior, err := s.DecisionOrigin(ctx, requestID)
	if err != nil {
		return err
	}
	if prior != origin {
		return ErrDecisionOriginConflict
	}
	return nil
}

// DecisionOrigin returns pgx.ErrNoRows for decisions recorded before provenance
// was attached.
func (s *SignalV1Store) DecisionOrigin(ctx context.Context, requestID int64) (rag.Origin, error) {
	var origin rag.Origin
	err := s.db.QueryRow(ctx, "SELECT origin FROM decision_origin WHERE request_id = $1", requestID).Scan(&origin)
	return origin, err
}
