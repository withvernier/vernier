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

	"vernier/internal/desk/dbgen"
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
	row, err := dbgen.New(s.pool).UpsertMCPBoundApproval(ctx, dbgen.UpsertMCPBoundApprovalParams{
		PayloadDigest:    approval.BindingSHA256,
		Origin:           string(approval.Origin),
		ApprovedBy:       approval.ApprovedBy,
		ApprovedAt:       now,
		TargetSystem:     approval.TargetSystem,
		RecipientRef:     approval.RecipientRef,
		TextSha256:       approval.TextSHA256,
		ResultRef:        approval.ResultRef,
		ResultRevision:   approval.ResultRevision,
		PermissionDigest: approval.PermissionDigest,
		ToolSchemaSha256: approval.ToolSchemaSHA256,
	})
	if err != nil {
		return BoundPublicationApproval{}, fmt.Errorf("store bound publication approval: %w", err)
	}
	stored := boundApprovalFromFields(
		row.PayloadDigest, row.Origin, row.ApprovedBy, row.ApprovedAt,
		row.TargetSystem, row.RecipientRef, row.TextSha256, row.ResultRef,
		row.ResultRevision, row.PermissionDigest, row.ToolSchemaSha256, row.Revoked,
	)
	if err := verifyBoundAction(stored, req); err != nil {
		return BoundPublicationApproval{}, err
	}
	return stored, nil
}

// Revoke permanently invalidates the approval for this exact payload.
func (s *MCPBoundActionStore) Revoke(ctx context.Context, payloadDigest string) error {
	affected, err := dbgen.New(s.pool).RevokeMCPBoundApproval(ctx, payloadDigest)
	if err != nil {
		return fmt.Errorf("revoke bound publication approval: %w", err)
	}
	if affected == 0 {
		return ErrApprovalInvalidated
	}
	return nil
}

func boundApprovalFromFields(
	payloadDigest, origin, approvedBy string,
	approvedAt time.Time,
	targetSystem, recipientRef, textSHA256, resultRef string,
	resultRevision int64,
	permissionDigest, toolSchemaSHA256 string,
	revoked bool,
) BoundPublicationApproval {
	return BoundPublicationApproval{
		ApprovalID:       "pub-" + payloadDigest[:16],
		BindingSHA256:    payloadDigest,
		Origin:           AcceptanceOrigin(origin),
		ApprovedBy:       approvedBy,
		ApprovedAt:       approvedAt.UTC().Format(time.RFC3339),
		TargetSystem:     targetSystem,
		RecipientRef:     recipientRef,
		TextSHA256:       textSHA256,
		ResultRef:        resultRef,
		ResultRevision:   resultRevision,
		PermissionDigest: permissionDigest,
		ToolSchemaSHA256: toolSchemaSHA256,
		Revoked:          revoked,
	}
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
	row, err := dbgen.New(tx).LockMCPBoundApproval(ctx, digest)
	if errors.Is(err, pgx.ErrNoRows) {
		return BoundPublicationApproval{}, ErrApprovalInvalidated
	}
	if err != nil {
		return BoundPublicationApproval{}, err
	}
	approval := boundApprovalFromFields(
		row.PayloadDigest, row.Origin, row.ApprovedBy, row.ApprovedAt,
		row.TargetSystem, row.RecipientRef, row.TextSha256, row.ResultRef,
		row.ResultRevision, row.PermissionDigest, row.ToolSchemaSha256, row.Revoked,
	)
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

func boundActionFromFields(payloadDigest, status string, attempts int32, externalMessageID string, updatedAt time.Time) PublicationOutcome {
	out := PublicationOutcome{
		ApprovalID:        "pub-" + payloadDigest[:16],
		BindingSHA256:     payloadDigest,
		Status:            PublicationAttemptStatus(status),
		Attempts:          int(attempts),
		ExternalMessageID: externalMessageID,
		UpdatedAt:         updatedAt.UTC().Format(time.RFC3339),
	}
	out.ReconcileRequired = out.Status == PublicationStatusUnknown
	return out
}

func (s *MCPBoundActionStore) reserve(ctx context.Context, digest string, req PublicationRequest) (PublicationOutcome, error) {
	var out PublicationOutcome
	err := pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{}, func(tx pgx.Tx) error {
		if _, err := lockBoundApproval(ctx, tx, digest, req); err != nil {
			return err
		}
		q := dbgen.New(tx)
		// Commit uncertainty before crossing the network. A crash or lost
		// acknowledgement must leave enough state to block another send.
		row, err := q.ReserveMCPOutboundAction(ctx, digest)
		if !errors.Is(err, pgx.ErrNoRows) {
			if err != nil {
				return err
			}
			out = boundActionFromFields(row.PayloadDigest, row.Status, row.Attempts, row.ExternalMessageID, row.UpdatedAt)
			return nil
		}
		existing, err := q.GetMCPOutboundAction(ctx, digest)
		if err != nil {
			return err
		}
		out = boundActionFromFields(existing.PayloadDigest, existing.Status, existing.Attempts, existing.ExternalMessageID, existing.UpdatedAt)
		out.IdempotentReplay = true
		return nil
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
	row, err := dbgen.New(tx).LockMCPOutboundAction(ctx, digest)
	if err != nil {
		return reserved, errors.Join(err, ErrPublicationReconcileRequired)
	}
	current := boundActionFromFields(row.PayloadDigest, row.Status, row.Attempts, row.ExternalMessageID, row.UpdatedAt)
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
	row, err := dbgen.New(tx).FinishMCPOutboundAction(ctx, dbgen.FinishMCPOutboundActionParams{
		Status:            string(status),
		ExternalMessageID: messageID,
		PayloadDigest:     attempt.BindingSHA256,
		Attempts:          int32(attempt.Attempts),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return PublicationOutcome{}, errors.New("bound publication: attempt is not in unknown status")
	}
	if err != nil {
		return PublicationOutcome{}, err
	}
	return boundActionFromFields(row.PayloadDigest, row.Status, row.Attempts, row.ExternalMessageID, row.UpdatedAt), nil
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
		if _, err := dbgen.New(tx).LockMCPOutboundActionNoWait(ctx, attempt.BindingSHA256); err != nil {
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
	row, err := dbgen.New(s.pool).GetMCPOutboundAction(ctx, payloadDigest)
	if errors.Is(err, pgx.ErrNoRows) {
		return PublicationOutcome{}, false, nil
	}
	if err != nil {
		return PublicationOutcome{}, false, err
	}
	return boundActionFromFields(row.PayloadDigest, row.Status, row.Attempts, row.ExternalMessageID, row.UpdatedAt), true, nil
}

// IsEcho correlates incoming messages within their target and recipient.
// Exact text also correlates ambiguous sends whose external ID is unavailable.
func (s *MCPBoundActionStore) IsEcho(ctx context.Context, targetSystem, recipientRef, externalMessageID, text string) (bool, error) {
	return dbgen.New(s.pool).IsMCPOutboundEcho(ctx, dbgen.IsMCPOutboundEchoParams{
		TargetSystem:      strings.TrimSpace(targetSystem),
		RecipientRef:      strings.TrimSpace(recipientRef),
		ExternalMessageID: strings.TrimSpace(externalMessageID),
		MatchText:         text != "",
		TextSha256:        PublicationTextSHA256(text),
	})
}
