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

	"vernier/internal/desk/dbgen"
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
	return dbgen.New(s.db).UpsertExternalConnection(ctx, dbgen.UpsertExternalConnectionParams{
		ProjectID:       connection.Project,
		ConnectionID:    connection.ID,
		State:           string(connection.State),
		Mode:            string(connection.Mode),
		Confidentiality: connection.DefaultConfidentiality,
		OriginHost:      connection.OriginHost,
	})
}

func (s *SignalV1Store) Connection(ctx context.Context, project, id string) (Connection, error) {
	row, err := dbgen.New(s.db).GetExternalConnection(ctx, dbgen.GetExternalConnectionParams{
		ProjectID:    project,
		ConnectionID: id,
	})
	if err != nil {
		return Connection{}, err
	}
	return Connection{
		Project:                project,
		ID:                     id,
		State:                  ConnectionState(row.State),
		Mode:                   ConnectionMode(row.Mode),
		DefaultConfidentiality: row.Confidentiality,
		OriginHost:             row.OriginHost,
	}, nil
}

// Receive checks the binding in the database on every delivery. Locking that
// row serializes first deliveries, CAS updates, policy edits, and basis writes.
func (s *SignalV1Store) Receive(ctx context.Context, project, id string, deliveredBy DeliveredBy, body []byte) (SignalV1Receipt, error) {
	var receipt SignalV1Receipt
	err := pgx.BeginTxFunc(ctx, s.db, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		row, err := dbgen.New(tx).LockExternalConnection(ctx, dbgen.LockExternalConnectionParams{
			ProjectID:    project,
			ConnectionID: id,
		})
		if err != nil {
			return err
		}
		connection := Connection{
			Project:                project,
			ID:                     id,
			State:                  ConnectionState(row.State),
			Mode:                   ConnectionMode(row.Mode),
			DefaultConfidentiality: row.Confidentiality,
			OriginHost:             row.OriginHost,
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
	q := dbgen.New(tx)
	headRow, err := q.GetSignalV1ItemHead(ctx, dbgen.GetSignalV1ItemHeadParams{
		ProjectID:    key.Project,
		ConnectionID: key.Connection,
		Item:         key.Item,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var head SignalV1Revision
	if err := json.Unmarshal(headRow.Envelope, &head.Envelope); err != nil {
		return nil, err
	}
	head.Confidentiality = headRow.Confidentiality
	item := &signalV1Item{
		head: head.Envelope.Revision, thread: headRow.Thread,
		revisions: map[string]SignalV1Revision{head.Envelope.Revision: head},
	}
	if revision == item.head {
		return item, nil
	}
	priorEnv, err := q.GetSignalV1RevisionEnvelope(ctx, dbgen.GetSignalV1RevisionEnvelopeParams{
		ProjectID:    key.Project,
		ConnectionID: key.Connection,
		Item:         key.Item,
		Revision:     revision,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return item, nil
	}
	if err != nil {
		return item, err
	}
	var prior SignalV1Revision
	if err := json.Unmarshal(priorEnv, &prior.Envelope); err != nil {
		return item, err
	}
	item.revisions[revision] = prior
	return item, nil
}

func persistSignalV1Revision(ctx context.Context, tx pgx.Tx, key SignalV1ItemKey, revision SignalV1Revision) error {
	signal := revision.Envelope
	body, err := json.Marshal(signal)
	if err != nil {
		return err
	}
	digest := sha256.Sum256(body)
	q := dbgen.New(tx)
	recordedAt, err := q.GetClockTimestamp(ctx)
	if err != nil {
		return err
	}
	if signal.Replaces != "" {
		if err := closeSignalV1Revision(ctx, tx, key, signal, recordedAt); err != nil {
			return err
		}
	}
	return q.InsertExternalSignalRevision(ctx, dbgen.InsertExternalSignalRevisionParams{
		ProjectID:       key.Project,
		ConnectionID:    key.Connection,
		Item:            key.Item,
		Revision:        signal.Revision,
		Replaces:        signal.Replaces,
		Op:              string(signal.Op),
		Envelope:        body,
		ContentSha256:   hex.EncodeToString(digest[:]),
		DeliveredBy:     string(revision.DeliveredBy),
		Integrity:       string(revision.Integrity),
		Confidentiality: revision.Confidentiality,
		RecordedAt:      recordedAt,
	})
}

func closeSignalV1Revision(ctx context.Context, tx pgx.Tx, key SignalV1ItemKey, signal SignalV1, at time.Time) error {
	q := dbgen.New(tx)
	if err := q.CloseExternalSignalRevision(ctx, dbgen.CloseExternalSignalRevisionParams{
		ClosedAt:     at,
		Op:           string(signal.Op),
		ProjectID:    key.Project,
		ConnectionID: key.Connection,
		Item:         key.Item,
		Revision:     signal.Replaces,
	}); err != nil {
		return err
	}
	return q.MarkSignalBasisLinksStale(ctx, dbgen.MarkSignalBasisLinksStaleParams{
		ProjectID:    key.Project,
		ConnectionID: key.Connection,
		Item:         key.Item,
		Revision:     signal.Replaces,
		StaleAt:      &at,
	})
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

func decodeSignalV1StoredRevision(
	envelopeRaw json.RawMessage,
	deliveredBy, integrity, confidentiality, contentSHA256 string,
	validFrom, recordedAt time.Time,
	validTo, supersededAt, invalidatedAt *time.Time,
) (SignalV1StoredRevision, error) {
	var env SignalV1
	if err := json.Unmarshal(envelopeRaw, &env); err != nil {
		return SignalV1StoredRevision{}, err
	}
	return SignalV1StoredRevision{
		SignalV1Revision: SignalV1Revision{
			Envelope:        env,
			DeliveredBy:     DeliveredBy(deliveredBy),
			Integrity:       security.TrustLevel(integrity),
			Confidentiality: confidentiality,
		},
		ContentSHA256: contentSHA256,
		ValidFrom:     validFrom,
		RecordedAt:    recordedAt,
		ValidTo:       validTo,
		SupersededAt:  supersededAt,
		InvalidatedAt: invalidatedAt,
	}, nil
}

// Revision returns one revision from the authorized item history.
func (s *SignalV1Store) Revision(ctx context.Context, key SignalV1ItemKey, revision string) (SignalV1StoredRevision, error) {
	row, err := dbgen.New(s.db).GetExternalSignalRevision(ctx, dbgen.GetExternalSignalRevisionParams{
		ProjectID:    key.Project,
		ConnectionID: key.Connection,
		Item:         key.Item,
		Revision:     revision,
	})
	if err != nil {
		return SignalV1StoredRevision{}, err
	}
	return decodeSignalV1StoredRevision(
		row.Envelope, row.DeliveredBy, row.Integrity, row.Confidentiality, row.ContentSha256,
		row.ValidFrom, row.RecordedAt, row.ValidTo, row.SupersededAt, row.InvalidatedAt,
	)
}

// ListSignals returns current heads, including withdrawal tombstones.
func (s *SignalV1Store) ListSignals(ctx context.Context, project, id string) ([]SignalV1StoredRevision, error) {
	rows, err := dbgen.New(s.db).ListActiveExternalSignals(ctx, dbgen.ListActiveExternalSignalsParams{
		ProjectID:    project,
		ConnectionID: id,
	})
	if err != nil {
		return nil, err
	}
	revisions := make([]SignalV1StoredRevision, 0, len(rows))
	for _, row := range rows {
		rev, err := decodeSignalV1StoredRevision(
			row.Envelope, row.DeliveredBy, row.Integrity, row.Confidentiality, row.ContentSha256,
			row.ValidFrom, row.RecordedAt, row.ValidTo, row.SupersededAt, row.InvalidatedAt,
		)
		if err != nil {
			return nil, err
		}
		revisions = append(revisions, rev)
	}
	return revisions, nil
}

// ListRevisions returns all revisions in acceptance order.
func (s *SignalV1Store) ListRevisions(ctx context.Context, key SignalV1ItemKey) ([]SignalV1StoredRevision, error) {
	rows, err := dbgen.New(s.db).ListExternalSignalRevisions(ctx, dbgen.ListExternalSignalRevisionsParams{
		ProjectID:    key.Project,
		ConnectionID: key.Connection,
		Item:         key.Item,
	})
	if err != nil {
		return nil, err
	}
	revisions := make([]SignalV1StoredRevision, 0, len(rows))
	for _, row := range rows {
		rev, err := decodeSignalV1StoredRevision(
			row.Envelope, row.DeliveredBy, row.Integrity, row.Confidentiality, row.ContentSha256,
			row.ValidFrom, row.RecordedAt, row.ValidTo, row.SupersededAt, row.InvalidatedAt,
		)
		if err != nil {
			return nil, err
		}
		revisions = append(revisions, rev)
	}
	return revisions, nil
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
		q := dbgen.New(tx)
		if _, err := q.LockExternalConnection(ctx, dbgen.LockExternalConnectionParams{
			ProjectID:    key.Project,
			ConnectionID: key.Connection,
		}); err != nil {
			return err
		}
		validTo, err := q.GetObservedSignalValidTo(ctx, dbgen.GetObservedSignalValidToParams{
			ProjectID:    key.Project,
			ConnectionID: key.Connection,
			Item:         key.Item,
			Revision:     revision,
		})
		if err != nil {
			return err
		}
		status := "active"
		if validTo != nil {
			status = SignalV1StaleInput
		}
		return q.InsertSignalBasisLink(ctx, dbgen.InsertSignalBasisLinkParams{
			ProjectID:     key.Project,
			ConnectionID:  key.Connection,
			Item:          key.Item,
			Revision:      revision,
			DependentKind: kind,
			DependentID:   dependentID,
			Status:        status,
			StaleAt:       validTo,
		})
	})
}

func (s *SignalV1Store) BasisLinks(ctx context.Context, key SignalV1ItemKey, revision string) ([]SignalV1BasisLink, error) {
	rows, err := dbgen.New(s.db).ListSignalBasisLinks(ctx, dbgen.ListSignalBasisLinksParams{
		ProjectID:    key.Project,
		ConnectionID: key.Connection,
		Item:         key.Item,
		Revision:     revision,
	})
	if err != nil {
		return nil, err
	}
	links := make([]SignalV1BasisLink, 0, len(rows))
	for _, row := range rows {
		links = append(links, SignalV1BasisLink{
			DependentKind: row.DependentKind,
			DependentID:   row.DependentID,
			Status:        row.Status,
			StaleAt:       row.StaleAt,
		})
	}
	return links, nil
}

var ErrDecisionOriginConflict = errors.New("decision origin already recorded with a different value")

// RecordDecisionOrigin attaches provenance to an existing decision. Repeating
// the same record is safe, and the original provenance is immutable.
func (s *SignalV1Store) RecordDecisionOrigin(ctx context.Context, requestID int64, origin rag.Origin) error {
	rowsAffected, err := dbgen.New(s.db).RecordSignalDecisionOrigin(ctx, dbgen.RecordSignalDecisionOriginParams{
		RequestID: requestID,
		Origin:    string(origin),
	})
	if err != nil || rowsAffected == 1 {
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
	origin, err := dbgen.New(s.db).GetSignalDecisionOrigin(ctx, requestID)
	return rag.Origin(origin), err
}
