package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
)

type reviewRunModelMaterial struct {
	Sequence int64  `json:"sequence"`
	Version  int    `json:"version"`
	Event    string `json:"event"`
	Created  int64  `json:"created"`
	Trigger  string `json:"trigger"`
	Result   struct {
		Source   string `json:"source"`
		Reason   string `json:"reason"`
		Reserved bool   `json:"reserved"`
		CallID   string `json:"model_call_id"`
		Session  string `json:"session"`
	} `json:"result"`
}

type reviewRankExchange struct {
	hash  string
	price string
}

// reviewRankCall reads the reservation and successful outcome from a
// transaction whose audit chain has already been verified.
func reviewRankCall(ctx context.Context, tx *sql.Tx, callID string, slot int) (reviewRankExchange, bool, error) {
	if !validModelCallID(callID) {
		return reviewRankExchange{}, false, nil
	}
	rows, err := tx.QueryContext(ctx, `SELECT action,detail,hash FROM audit WHERE action IN ('model_call_reserved','model_call')
 AND json_extract(detail,'$.call_id')=? ORDER BY id`, callID)
	if err != nil {
		return reviewRankExchange{}, false, err
	}
	defer rows.Close()
	type record struct {
		CallID   string `json:"call_id"`
		Model    string `json:"model"`
		Function string `json:"function"`
		Version  int    `json:"version"`
		Slot     *int   `json:"review_slot"`
		RuleCap  *int   `json:"rule_call_budget"`
		DailyCap *int   `json:"daily_call_budget"`
		Reserved *bool  `json:"budget_reserved"`
		Result   string `json:"result"`
	}
	var reservation record
	var exchange reviewRankExchange
	count := 0
	for rows.Next() {
		var action, raw, hash string
		if err := rows.Scan(&action, &raw, &hash); err != nil {
			return reviewRankExchange{}, false, err
		}
		var item record
		if json.Unmarshal([]byte(raw), &item) != nil || item.CallID != callID || item.Function != "review_rank" ||
			item.Version != 1 || !modelAlias.MatchString(item.Model) || item.Slot == nil || *item.Slot != slot ||
			item.RuleCap == nil || item.DailyCap == nil || !(reviewModelBudget{slot, *item.RuleCap, *item.DailyCap}).valid() {
			return reviewRankExchange{}, false, nil
		}
		count++
		switch count {
		case 1:
			if action != "model_call_reserved" {
				return reviewRankExchange{}, false, nil
			}
			reservation = item
		case 2:
			provider, err := decodeReviewProviderEvidence([]byte(raw))
			if action != "model_call" || item.Model != reservation.Model ||
				*item.RuleCap != *reservation.RuleCap || *item.DailyCap != *reservation.DailyCap ||
				item.Reserved == nil || !*item.Reserved || item.Result != "success" ||
				err != nil || provider.Version != nil && *provider.Version != 1 || !provider.validSuccess() {
				return reviewRankExchange{}, false, nil
			}
			var price *string
			if err := json.Unmarshal(provider.Price, &price); err != nil {
				return reviewRankExchange{}, false, nil
			}
			if price != nil {
				exchange.price = *price
			}
			exchange.hash = hash
		default:
			return reviewRankExchange{}, false, nil
		}
	}
	if err := rows.Err(); err != nil {
		return reviewRankExchange{}, false, err
	}
	return exchange, count == 2, nil
}

type reviewRunReceipt struct {
	Slot         int    `json:"slot"`
	Sequence     int64  `json:"sequence"`
	Version      int    `json:"version"`
	CallID       string `json:"call_id"`
	OutcomeHash  string `json:"outcome_audit_sha256"`
	RecordSHA256 string `json:"record_sha256"`
}

func reviewRunDigest(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// recordReviewRunEvidence binds the exact private materialized suggestion to
// the accepted provider exchange in the transaction committing that run.
func (s *Store) recordReviewRunEvidence(ctx context.Context, tx *sql.Tx, batch ReviewBatch, run ReviewCompletion, auditVerified *bool) error {
	var material reviewRunModelMaterial
	if err := json.Unmarshal(run.Raw, &material); err != nil {
		return err
	}
	if material.Sequence != run.Sequence || material.Version != batch.Version ||
		material.Event != run.Event || material.Created != run.Created || material.Trigger != run.Trigger || material.Result.Session != run.Session {
		return ErrReviewVersion
	}
	if material.Result.Source == "deterministic" {
		if !modelAlias.MatchString(material.Result.Reason) ||
			material.Result.CallID != "" && !validModelCallID(material.Result.CallID) || material.Result.Reserved && material.Result.CallID == "" {
			return ErrReviewVersion
		}
		// Local results have no provider contribution to verify. Bind the
		// exact materialized result and actual reservation state in the same
		// transaction that advances its cursor. Audit history survives local
		// report retention; deterministic fallback does not imply free usage.
		detail := map[string]any{"slot": batch.Slot, "version": batch.Version, "sequence": run.Sequence,
			"record_sha256": reviewRunDigest(run.Raw), "source": material.Result.Source, "reserved": material.Result.Reserved, "reason": material.Result.Reason}
		if material.Result.CallID != "" {
			detail["model_call_id"] = material.Result.CallID
		}
		return s.Audit(ctx, tx, "review_local_run_committed", detail)
	}
	if material.Result.Source != "model" || !material.Result.Reserved {
		return ErrReviewVersion
	}
	if !*auditVerified {
		valid, err := s.VerifyAuditTransaction(ctx, tx)
		if err != nil {
			return err
		}
		if !valid {
			return errors.New("review model audit cannot be verified")
		}
		*auditVerified = true
	}
	exchange, found, err := reviewRankCall(ctx, tx, material.Result.CallID, batch.Slot)
	if err != nil {
		return err
	}
	if !found {
		return ErrReviewVersion
	}
	var linked bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM audit WHERE action='review_run_committed'
 AND json_extract(detail,'$.call_id')=?)`, material.Result.CallID).Scan(&linked); err != nil {
		return err
	}
	if linked {
		return ErrReviewVersion
	}
	return s.Audit(ctx, tx, "review_run_committed", map[string]any{
		"slot": batch.Slot, "sequence": run.Sequence, "version": batch.Version, "call_id": material.Result.CallID,
		"outcome_audit_sha256": exchange.hash, "record_sha256": reviewRunDigest(run.Raw),
	})
}

// ReviewRunExchange compares the exact retained suggestion with its linked
// signed completion. The caller verifies the audit chain in the same
// transaction. A historical unbound suggestion remains readable without
// establishing a verified cost comparison.
func (s *Store) ReviewRunExchange(ctx context.Context, tx *sql.Tx, slot int, sequence int64, version int, raw []byte) (string, bool, error) {
	var material reviewRunModelMaterial
	if err := json.Unmarshal(raw, &material); err != nil {
		return "", false, err
	}
	if material.Result.Source != "model" || !material.Result.Reserved ||
		material.Sequence != sequence || material.Version != version || !validModelCallID(material.Result.CallID) {
		return "", false, nil
	}
	rows, err := tx.QueryContext(ctx, `SELECT detail FROM audit WHERE action='review_run_committed'
 AND json_extract(detail,'$.call_id')=?`, material.Result.CallID)
	if err != nil {
		return "", false, err
	}
	defer rows.Close()
	var receipt reviewRunReceipt
	count := 0
	for rows.Next() {
		var detail string
		if err := rows.Scan(&detail); err != nil {
			return "", false, err
		}
		count++
		if count != 1 || json.Unmarshal([]byte(detail), &receipt) != nil || receipt.Slot != slot ||
			receipt.Sequence != sequence || receipt.Version != version || receipt.CallID != material.Result.CallID ||
			receipt.RecordSHA256 != reviewRunDigest(raw) {
			return "", false, nil
		}
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil || count != 1 {
		return "", false, err
	}
	exchange, found, err := reviewRankCall(ctx, tx, material.Result.CallID, slot)
	return exchange.price, found && exchange.hash == receipt.OutcomeHash, err
}
