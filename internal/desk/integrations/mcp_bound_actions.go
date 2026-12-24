package integrations

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// MCPBoundActionSender delivers the approved request using the pinned tool.
// The binding digest is a stable idempotency key for adapters that support one.
// The sender must honor ctx and report uncertainty if delivery was ambiguous.
type MCPBoundActionSender func(context.Context, BoundPublicationApproval, PublicationRequest) (PublicationDeliverResult, error)

// MCPBoundActionStore persists approvals and outbound actions across executors.
type MCPBoundActionStore struct {
	pool *pgxpool.Pool
}

func NewMCPBoundActionStore(pool *pgxpool.Pool) *MCPBoundActionStore {
	return &MCPBoundActionStore{pool: pool}
}

const boundApprovalColumns = `
	payload_digest, origin, approved_by, approved_at, target_system, recipient_ref,
	text_sha256, result_ref, result_revision, permission_digest, tool_schema_sha256,
	revoked_at IS NOT NULL`

// Approve is called by the trusted human confirmation path. Origin and approver
// must come from authenticated server provenance, never from MCP tool input.
func (s *MCPBoundActionStore) Approve(ctx context.Context, origin AcceptanceOrigin, approvedBy string, req PublicationRequest) (BoundPublicationApproval, error) {
	now := time.Now()
	approval, err := NewBoundPublicationApproval(origin, approvedBy, now, req)
	if err != nil {
		return BoundPublicationApproval{}, err
	}
	if err := verifyBoundAction(approval, req); err != nil {
		return BoundPublicationApproval{}, err
	}
	stored, err := scanBoundApproval(s.pool.QueryRow(ctx, `
		INSERT INTO mcp_bound_publication_approval (
			payload_digest, origin, approved_by, approved_at, target_system, recipient_ref,
			text_sha256, result_ref, result_revision, permission_digest, tool_schema_sha256
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
		ON CONFLICT (payload_digest) DO UPDATE SET payload_digest = EXCLUDED.payload_digest
		RETURNING `+boundApprovalColumns,
		approval.BindingSHA256, approval.Origin, approval.ApprovedBy, now, approval.TargetSystem,
		approval.RecipientRef, approval.TextSHA256, approval.ResultRef, approval.ResultRevision,
		approval.PermissionDigest, approval.ToolSchemaSHA256))
	if err != nil {
		return BoundPublicationApproval{}, fmt.Errorf("store bound publication approval: %w", err)
	}
	if err := verifyBoundAction(stored, req); err != nil {
		return BoundPublicationApproval{}, err
	}
	return stored, nil
}

// Revoke permanently invalidates the approval for this exact payload.
func (s *MCPBoundActionStore) Revoke(ctx context.Context, payloadDigest string) error {
	tag, err := s.pool.Exec(ctx, `
		UPDATE mcp_bound_publication_approval SET revoked_at = COALESCE(revoked_at, clock_timestamp())
		WHERE payload_digest = $1`, payloadDigest)
	if err != nil {
		return fmt.Errorf("revoke bound publication approval: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrApprovalInvalidated
	}
	return nil
}

func scanBoundApproval(row pgx.Row) (BoundPublicationApproval, error) {
	var approval BoundPublicationApproval
	var approvedAt time.Time
	err := row.Scan(&approval.BindingSHA256, &approval.Origin, &approval.ApprovedBy, &approvedAt,
		&approval.TargetSystem, &approval.RecipientRef, &approval.TextSHA256, &approval.ResultRef,
		&approval.ResultRevision, &approval.PermissionDigest, &approval.ToolSchemaSHA256, &approval.Revoked)
	if err != nil {
		return BoundPublicationApproval{}, err
	}
	approval.ApprovalID = "pub-" + approval.BindingSHA256[:16]
	approval.ApprovedAt = approvedAt.UTC().Format(time.RFC3339)
	return approval, nil
}

func verifyBoundAction(approval BoundPublicationApproval, req PublicationRequest) error {
	if err := approval.Verify(req); err != nil {
		return err
	}
	// Verify the exact values passed to the adapter as well as the digest.
	// The legacy value type normalizes identifiers and permits an empty pin.
	if !utf8.ValidString(req.Text) || approval.TargetSystem != req.TargetSystem ||
		approval.RecipientRef != req.RecipientRef || approval.ResultRef != req.ResultRef ||
		approval.ResultRevision != req.ResultRevision || strings.TrimSpace(req.PermissionDigest) == "" ||
		approval.PermissionDigest != req.PermissionDigest || req.ToolSchemaSHA256 == "" ||
		approval.ToolSchemaSHA256 != req.ToolSchemaSHA256 {
		return ErrApprovalInvalidated
	}
	return nil
}

func lockBoundApproval(ctx context.Context, tx pgx.Tx, digest string, req PublicationRequest) (BoundPublicationApproval, error) {
	approval, err := scanBoundApproval(tx.QueryRow(ctx, `SELECT `+boundApprovalColumns+`
		FROM mcp_bound_publication_approval WHERE payload_digest = $1 FOR UPDATE`, digest))
	if errors.Is(err, pgx.ErrNoRows) {
		return BoundPublicationApproval{}, ErrApprovalInvalidated
	}
	if err != nil {
		return BoundPublicationApproval{}, err
	}
	return approval, verifyBoundAction(approval, req)
}

// Execute uses a stored approval, checked against the exact outgoing payload.
// The trusted adapter must supply the current result revision, permission
// digest and observed schema pin and send the supplied request unchanged.
func (s *MCPBoundActionStore) Execute(ctx context.Context, payloadDigest string, req PublicationRequest, send MCPBoundActionSender) (PublicationOutcome, error) {
	if send == nil {
		return PublicationOutcome{}, errors.New("bound publication: sender is required")
	}
	reserved, err := s.reserve(ctx, payloadDigest, req)
	if err != nil {
		return PublicationOutcome{}, fmt.Errorf("reserve bound publication: %w", err)
	}
	if reserved.IdempotentReplay {
		return reserved, boundActionReplayError(reserved)
	}
	return s.deliver(ctx, reserved, req, send)
}

const boundActionColumns = `payload_digest, status, attempts, COALESCE(external_message_id, ''), updated_at`

func scanBoundAction(row pgx.Row) (PublicationOutcome, error) {
	var out PublicationOutcome
	var updatedAt time.Time
	err := row.Scan(&out.BindingSHA256, &out.Status, &out.Attempts, &out.ExternalMessageID, &updatedAt)
	if err != nil {
		return PublicationOutcome{}, err
	}
	out.ApprovalID = "pub-" + out.BindingSHA256[:16]
	out.UpdatedAt = updatedAt.UTC().Format(time.RFC3339)
	out.ReconcileRequired = out.Status == PublicationStatusUnknown
	return out, nil
}

func (s *MCPBoundActionStore) reserve(ctx context.Context, digest string, req PublicationRequest) (PublicationOutcome, error) {
	var out PublicationOutcome
	err := pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{}, func(tx pgx.Tx) error {
		if _, err := lockBoundApproval(ctx, tx, digest, req); err != nil {
			return err
		}
		// Commit uncertainty before crossing the network. A crash or lost
		// acknowledgement must leave enough state to block another send.
		var err error
		out, err = scanBoundAction(tx.QueryRow(ctx, `
			INSERT INTO mcp_outbound_action (payload_digest, status, attempts, updated_at)
			VALUES ($1, 'unknown', 1, clock_timestamp())
			ON CONFLICT (payload_digest) DO UPDATE
				SET status = 'unknown', attempts = mcp_outbound_action.attempts + 1,
					updated_at = clock_timestamp()
				WHERE mcp_outbound_action.status = 'failed'
			RETURNING `+boundActionColumns, digest))
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		out, err = scanBoundAction(tx.QueryRow(ctx, `SELECT `+boundActionColumns+`
			FROM mcp_outbound_action WHERE payload_digest = $1`, digest))
		out.IdempotentReplay = true
		return err
	})
	return out, err
}

func (s *MCPBoundActionStore) deliver(ctx context.Context, reserved PublicationOutcome, req PublicationRequest, send MCPBoundActionSender) (PublicationOutcome, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return reserved, errors.Join(err, ErrPublicationReconcileRequired)
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_ = tx.Rollback(cleanup)
	}()
	digest := reserved.BindingSHA256
	// Lock approval before action, as in reserve. These locks linearize the
	// network call with revocation and reconciliation. The sender must not
	// mutate the same approval or action from inside the callback.
	approval, err := lockBoundApproval(ctx, tx, digest, req)
	if err != nil {
		return reserved, errors.Join(err, ErrPublicationReconcileRequired)
	}
	current, err := scanBoundAction(tx.QueryRow(ctx, `SELECT `+boundActionColumns+`
		FROM mcp_outbound_action WHERE payload_digest = $1 FOR UPDATE`, digest))
	if err != nil {
		return reserved, errors.Join(err, ErrPublicationReconcileRequired)
	}
	if !current.ReconcileRequired || current.Attempts != reserved.Attempts {
		current.IdempotentReplay = true
		return current, boundActionReplayError(current)
	}
	if err := ctx.Err(); err != nil {
		return reserved, errors.Join(err, ErrPublicationReconcileRequired)
	}
	result, err := send(ctx, approval, req)
	messageID := strings.TrimSpace(result.ExternalMessageID)
	if result.Uncertain || err != nil || messageID == "" {
		return reserved, errors.Join(err, ErrPublicationReconcileRequired)
	}
	// Once the sender reports success, record it even if the request was canceled.
	finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	out, err := finishBoundAction(finish, tx, reserved, PublicationStatusDelivered, messageID)
	if err != nil {
		return reserved, errors.Join(err, ErrPublicationReconcileRequired)
	}
	if err := tx.Commit(finish); err != nil {
		return reserved, errors.Join(err, ErrPublicationReconcileRequired)
	}
	return out, nil
}

func boundActionReplayError(out PublicationOutcome) error {
	switch out.Status {
	case PublicationStatusDelivered:
		return nil
	case PublicationStatusUnknown:
		return ErrPublicationReconcileRequired
	default:
		return errors.New("bound publication: reserved attempt was superseded")
	}
}

func finishBoundAction(ctx context.Context, tx pgx.Tx, attempt PublicationOutcome, status PublicationAttemptStatus, messageID string) (PublicationOutcome, error) {
	out, err := scanBoundAction(tx.QueryRow(ctx, `
		UPDATE mcp_outbound_action SET status = $2, external_message_id = NULLIF($3, ''), updated_at = clock_timestamp()
		WHERE payload_digest = $1 AND status = 'unknown' AND attempts = $4
		RETURNING `+boundActionColumns, attempt.BindingSHA256, status, messageID, attempt.Attempts))
	if errors.Is(err, pgx.ErrNoRows) {
		return out, errors.New("bound publication: attempt is not in unknown status")
	}
	return out, err
}

// ReconcileUnknown records a trusted operator's verification of an ambiguous
// attempt. A confirmed absence permits another attempt under the same approval.
func (s *MCPBoundActionStore) ReconcileUnknown(ctx context.Context, attempt PublicationOutcome, delivered bool, externalMessageID string) (PublicationOutcome, error) {
	messageID := strings.TrimSpace(externalMessageID)
	status := PublicationStatusFailed
	if delivered {
		status = PublicationStatusDelivered
		if messageID == "" {
			return PublicationOutcome{}, errors.New("bound publication: reconciliation requires an external message ID")
		}
	} else {
		messageID = ""
	}
	var out PublicationOutcome
	err := pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{}, func(tx pgx.Tx) error {
		// Never queue a reconciliation behind a send that could invalidate
		// the operator's observation while the reconciliation waits.
		var digest string
		if err := tx.QueryRow(ctx, `SELECT payload_digest FROM mcp_outbound_action
			WHERE payload_digest = $1 FOR UPDATE NOWAIT`, attempt.BindingSHA256).Scan(&digest); err != nil {
			return err
		}
		var err error
		out, err = finishBoundAction(ctx, tx, attempt, status, messageID)
		return err
	})
	if err != nil {
		return PublicationOutcome{}, fmt.Errorf("reconcile bound publication: %w", err)
	}
	return out, nil
}

// Status returns the durable outcome for a binding digest.
func (s *MCPBoundActionStore) Status(ctx context.Context, payloadDigest string) (PublicationOutcome, bool, error) {
	out, err := scanBoundAction(s.pool.QueryRow(ctx, `SELECT `+boundActionColumns+`
		FROM mcp_outbound_action WHERE payload_digest = $1`, payloadDigest))
	if errors.Is(err, pgx.ErrNoRows) {
		return PublicationOutcome{}, false, nil
	}
	return out, err == nil, err
}

// IsEcho correlates incoming messages within their target and recipient.
// Exact text also correlates ambiguous sends whose external ID is unavailable.
func (s *MCPBoundActionStore) IsEcho(ctx context.Context, targetSystem, recipientRef, externalMessageID, text string) (bool, error) {
	var echo bool
	err := s.pool.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM mcp_bound_publication_approval a
			JOIN mcp_outbound_action o USING (payload_digest)
			WHERE a.target_system = $1 AND a.recipient_ref = $2
				AND o.status IN ('unknown', 'delivered')
				AND (($3 <> '' AND o.external_message_id = $3) OR ($4 AND a.text_sha256 = $5))
		)`, strings.TrimSpace(targetSystem), strings.TrimSpace(recipientRef),
		strings.TrimSpace(externalMessageID), text != "", PublicationTextSHA256(text)).Scan(&echo)
	return echo, err
}
