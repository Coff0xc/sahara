package notify

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"time"

	"github.com/Coff0xc/sahara/internal/store"
	"github.com/google/uuid"
)

const (
	notificationLeaseDuration = 30 * time.Second
	notificationSettleBudget  = 2 * time.Second
)

var (
	errDispatchSuperseded = errors.New("notification claim superseded before send")
	errDispatchLeaseEnded = errors.New("notification lease elapsed before send")
)

// Keep the fencing reference linkable in authenticated audit receipts without
// exposing the live token. Legacy rows without a canonical token remain
// explicitly unverified.
func dispatchLeaseDigest(token string) string {
	id, err := uuid.Parse(token)
	if err != nil || id == uuid.Nil || id.String() != token {
		return ""
	}
	digest := sha256.Sum256([]byte(token))
	return hex.EncodeToString(digest[:])
}

// The reservation and its rate charge are committed before opening a network
// request. Recheck the live generation and token after claim preparation. An
// already known expired or superseded claim must not start a send.
func (value *Manager) dispatchLeaseRemaining(ctx context.Context, id, token string, version int) (time.Duration, error) {
	var deadline float64
	err := value.Store.DB.QueryRowContext(ctx, `SELECT d.lease_until FROM notification_deliveries d
 JOIN connectors c ON c.id=d.connector_id AND c.status='active' AND c.version=d.connector_version
 WHERE d.id=? AND d.status='sending' AND d.lease_token=? AND d.connector_version=?`, id, token, version).Scan(&deadline)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, errDispatchSuperseded
	}
	if err != nil {
		return 0, err
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	remaining := deadline - epoch(value.now())
	if remaining <= 0 {
		return 0, errDispatchLeaseEnded
	}
	budget := time.Duration(min(remaining, notificationLeaseDuration.Seconds()) * float64(time.Second))
	if budget <= 0 {
		return 0, errDispatchLeaseEnded
	}
	return budget, nil
}

// Only a known undispatched claim may release an attempt reservation. The
// rate charge is retained conservatively; another process may already have
// advanced the connector's rate window. A crash without this receipt remains
// ambiguous and follows the existing channel-specific replay policy.
func (value *Manager) releaseUndispatchedClaim(ctx context.Context, id, token string, attempt int, cause error) error {
	reason := "lease_check_failed"
	switch {
	case errors.Is(cause, errDispatchSuperseded):
		reason = "superseded_before_send"
	case errors.Is(cause, errDispatchLeaseEnded):
		reason = "lease_elapsed_before_send"
	case errors.Is(cause, context.Canceled), errors.Is(cause, context.DeadlineExceeded):
		reason = "interrupted_before_send"
	}
	settle, cancel := context.WithTimeout(context.WithoutCancel(ctx), notificationSettleBudget)
	defer cancel()
	err := value.Store.Write(settle, func(tx *sql.Tx) error {
		if errors.Is(cause, errDispatchSuperseded) {
			return value.recordSupersededOutcome(settle, tx, id, attempt, "not_sent", reason, false, map[string]any{"lease_sha256": dispatchLeaseDigest(token)})
		}
		now := epoch(value.now())
		result, err := tx.ExecContext(settle, `UPDATE notification_deliveries SET status='pending',attempts=attempts-1,
 next_attempt=?,lease_until=0,lease_token='',error_class=?,updated=?
 WHERE id=? AND status='sending' AND lease_token=? AND attempts=? AND EXISTS
 (SELECT 1 FROM connectors c WHERE c.id=notification_deliveries.connector_id AND c.status='active' AND c.version=notification_deliveries.connector_version)`, now+1, reason, now, id, token, attempt)
		if err != nil {
			return err
		}
		changed, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if changed == 0 {
			return value.recordSupersededOutcome(settle, tx, id, attempt, "not_sent", reason, false, map[string]any{"lease_sha256": dispatchLeaseDigest(token)})
		}
		if err := store.IncrementNotificationCounter(settle, tx, "claim_released_"+reason, 1); err != nil {
			return err
		}
		return value.Store.Audit(settle, tx, "notification_claim_released", map[string]any{
			"delivery_id": id, "attempt_reservation": attempt, "reason": reason, "send_attempted": false,
			"lease_sha256": dispatchLeaseDigest(token),
		})
	})
	if errors.Is(cause, errDispatchSuperseded) || errors.Is(cause, errDispatchLeaseEnded) {
		return err
	}
	return errors.Join(cause, err)
}

// A superseded network observation is useful to operators, especially for
// non-idempotent destinations. Retain it explicitly without treating the old
// worker as the authority or advancing delivered/retry/dead-letter metrics.
func (value *Manager) recordSupersededOutcome(ctx context.Context, tx *sql.Tx, id string, attempt int, outcome, errorClass string, sendAttempted bool, detail map[string]any) error {
	var current string
	err := tx.QueryRowContext(ctx, "SELECT status FROM notification_deliveries WHERE id=?", id).Scan(&current)
	if errors.Is(err, sql.ErrNoRows) {
		current = "not_retained"
	} else if err != nil {
		return err
	}
	switch current {
	case "not_retained", "pending", "sending", "delivered", "dead_letter", "canceled", "replay_approval", "retraction_pending", "retracted", "retraction_failed":
	default:
		current = "unknown"
	}
	if err := store.IncrementNotificationCounter(ctx, tx, "superseded_outcome", 1); err != nil {
		return err
	}
	if detail == nil {
		detail = map[string]any{}
	}
	detail["delivery_id"], detail["attempt_reservation"], detail["observed_outcome"] = id, attempt, outcome
	detail["error_class"], detail["send_attempted"], detail["current_state"] = errorClass, sendAttempted, current
	return value.Store.Audit(ctx, tx, "notification_attempt_superseded", detail)
}
