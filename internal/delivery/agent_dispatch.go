package delivery

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/insider"
	"github.com/Coff0xc/sahara/internal/model"
)

// BindAgent is called before publishing the queue to any goroutine. Keep
// review identifiers stable across token rotation, but dispatch proofs must
// match the exact node, service, key generation and control origin.
func (o *AgentOutbox) BindAgent(cfg config.Config) {
	o.binding, o.reviewKey = nil, nil
	if cfg.NodeID == "" || cfg.SensorID != cfg.NodeID+"-agent" || len(cfg.PrivacyKey) < 32 || len(cfg.SensorToken) < 32 || len(cfg.EvidenceKey) < 32 {
		return
	}
	o.reviewKey = agentMAC([]byte(cfg.PrivacyKey), "agent-review-v1", cfg.SensorID)
	o.binding = agentMAC(o.reviewKey, "agent-dispatch-v1", cfg.SensorToken, cfg.EvidenceKey, cfg.ControlURL)
}

func agentMAC(key []byte, parts ...any) []byte {
	mac := hmac.New(sha256.New, key)
	_ = json.NewEncoder(mac).Encode(parts)
	return mac.Sum(nil)
}

func (o *AgentOutbox) marker(id string) string {
	return hex.EncodeToString(agentMAC(o.reviewKey, "retired", []byte(id)))
}

func (o *AgentOutbox) seal(stage, id, payload string, created, failed float64) string {
	return hex.EncodeToString(agentMAC(o.binding, stage, []byte(id), []byte(payload), created, failed))
}

func (o *AgentOutbox) insertAction(ctx context.Context, tx *sql.Tx, id, payload string, created float64, stage string) error {
	if _, err := tx.ExecContext(ctx, "INSERT INTO agent_outbox(id,payload,created) VALUES(?,?,?)", id, payload, created); err != nil {
		return err
	}
	if len(o.binding) > 0 {
		_, err := tx.ExecContext(ctx, "INSERT INTO agent_dispatch(id,stage,stamp) VALUES(?,?,?)", id, stage, o.seal(stage, id, payload, created, 0))
		return err
	}
	return nil
}

// Dispatch is an in-process, one-attempt handle. Only an explicit 422 on
// the first attested send can ever become eligible for operator review.
type Dispatch struct {
	Action  insider.Action
	first   bool
	manual  bool
	created float64
}

func (d Dispatch) Manual() bool { return d.manual }

func (o *AgentOutbox) BeginDispatch(ctx context.Context, action insider.Action) (Dispatch, error) {
	tx, err := o.DB.BeginTx(ctx, nil)
	if err != nil {
		return Dispatch{}, err
	}
	defer tx.Rollback()
	var payload, stage, stamp string
	var created float64
	err = tx.QueryRowContext(ctx, `SELECT a.payload,a.created,ifnull(b.stage,''),ifnull(b.stamp,'')
 FROM agent_outbox a LEFT JOIN agent_dispatch b ON a.id=b.id WHERE a.id=?
 AND NOT EXISTS (SELECT 1 FROM agent_deadletter WHERE id=a.id)
 AND NOT EXISTS (SELECT 1 FROM agent_hold WHERE id=a.id)`, action.EventID).Scan(&payload, &created, &stage, &stamp)
	if errors.Is(err, sql.ErrNoRows) {
		return Dispatch{}, ErrAgentEventConflict
	}
	if err != nil {
		return Dispatch{}, err
	}
	raw, err := json.Marshal(action)
	if err != nil || string(raw) != payload {
		return Dispatch{}, ErrAgentEventConflict
	}
	if stage == "" && len(o.reviewKey) > 0 {
		var reviewed bool
		if err = tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM agent_review WHERE marker=? AND action IN ('retire','requeue'))", o.marker(action.EventID)).Scan(&reviewed); err != nil {
			return Dispatch{}, err
		}
		if reviewed {
			return Dispatch{}, ErrAgentEventConflict
		}
	}
	if stage != "" {
		if len(o.binding) == 0 || (stage != "fresh" && stage != "sent" && stage != "resent" && stage != "manual") || o.seal(stage, action.EventID, payload, created, 0) != stamp {
			return Dispatch{}, ErrAgentEventConflict
		}
		// Write ahead of the network call. Cancellation, timeout, restart and
		// any unknown outcome all permanently disqualify manual requeue.
		next := "sent"
		if stage == "manual" {
			next = "manual_sent"
		} else if stage != "fresh" {
			// A delayed first response must not grant a review proof
			// after another worker has begun a second network attempt.
			next = "resent"
		}
		if _, err = tx.ExecContext(ctx, `UPDATE agent_dispatch SET stage=?,stamp=? WHERE id=?`, next, o.seal(next, action.EventID, payload, created, 0), action.EventID); err != nil {
			return Dispatch{}, err
		}
	}
	return Dispatch{Action: action, created: created, first: stage == "fresh", manual: stage == "manual"}, tx.Commit()
}

// Delay promotion if the quarantine is full or its ID already exists. Leave
// the source bytes in the original capacity-limited lane until space frees.
func (o *AgentOutbox) hold(ctx context.Context, tx *sql.Tx, id, reason string, failed float64) error {
	_, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO agent_hold(id,reason,failed)
 SELECT id,?,? FROM agent_outbox WHERE id=?`, reason, failed, id)
	return err
}

func (o *AgentOutbox) manualResult(ctx context.Context, tx *sql.Tx, id, action string) error {
	marker := o.marker(id)
	_, decision, err := o.auditEntry(tx.QueryRowContext(ctx, selectReviews+"WHERE action='requeue' AND marker=? ORDER BY seq DESC LIMIT 1", marker))
	if err != nil {
		return err
	}
	return o.recordReview(ctx, tx, action, decision.Ref, decision.Digest, marker)
}

// FinishDispatch binds a successful response to the exact pending bytes. For
// manual delivery the receipt and acknowledgement are a single transaction.
func (o *AgentOutbox) FinishDispatch(ctx context.Context, d Dispatch) error {
	raw, err := json.Marshal(d.Action)
	if err != nil {
		return err
	}
	tx, err := o.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	id := d.Action.EventID
	if d.manual {
		if err = o.manualResult(ctx, tx, id, "accepted"); err != nil {
			return err
		}
	}
	res, err := tx.ExecContext(ctx, "DELETE FROM agent_outbox WHERE id=? AND payload=? AND created=?", id, string(raw), d.created)
	if err != nil {
		return err
	}
	if n, e := res.RowsAffected(); e != nil || n != 1 {
		return ErrAgentEventConflict
	}
	return tx.Commit()
}

func (o *AgentOutbox) RejectDispatch(ctx context.Context, d Dispatch, reason string) error {
	if reason != "control_400" && reason != "control_409" && reason != "control_422" && !(d.manual && reason == "manual_unconfirmed") {
		return ErrAgentEventConflict
	}
	raw, err := json.Marshal(d.Action)
	if err != nil {
		return err
	}
	id := d.Action.EventID
	tx, err := o.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var payload, stamp string
	var created float64
	var exists bool
	err = tx.QueryRowContext(ctx, `SELECT a.payload,a.created,ifnull(b.stamp,''), EXISTS(SELECT 1 FROM agent_deadletter WHERE id=a.id)
 FROM agent_outbox a LEFT JOIN agent_dispatch b ON a.id=b.id WHERE a.id=?`, id).Scan(&payload, &created, &stamp, &exists)
	if err != nil {
		return err
	}
	if string(raw) != payload || d.created != created {
		return ErrAgentEventConflict
	}
	if d.manual {
		outcome := "rejected"
		if reason == "manual_unconfirmed" {
			outcome = "unconfirmed"
		}
		if err = o.manualResult(ctx, tx, id, outcome); err != nil {
			return err
		}
	}
	failed := model.Epoch(time.Now())
	var count int
	if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM agent_deadletter").Scan(&count); err != nil {
		return err
	}
	if exists || count >= o.deadLimit() {
		if err = o.hold(ctx, tx, id, reason, failed); err != nil {
			return err
		}
		return tx.Commit()
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO agent_deadletter(id,payload,reason,created,failed) VALUES(?,?,?,?,?)", id, payload, reason, created, failed); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "DELETE FROM agent_outbox WHERE id=?", id); err != nil {
		return err
	}
	if d.first && reason == "control_422" && d.Action.DecoyLocator == "" && len(o.binding) > 0 && stamp == o.seal("sent", id, payload, created, 0) {
		if _, err = tx.ExecContext(ctx, "INSERT INTO agent_dispatch(id,stage,stamp) VALUES(?,'rejected',?)", id, o.seal("rejected", id, payload, created, failed)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (o *AgentOutbox) retryHeld(ctx context.Context) error {
	tx, err := o.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var count int
	if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM agent_deadletter").Scan(&count); err != nil {
		return err
	}
	if count >= o.deadLimit() {
		return nil
	}
	rows, err := tx.QueryContext(ctx, `SELECT h.id FROM agent_hold h JOIN agent_outbox a ON a.id=h.id WHERE NOT EXISTS (SELECT 1 FROM agent_deadletter d WHERE d.id=h.id) ORDER BY h.rowid LIMIT ?`, min(50, o.deadLimit()-count))
	if err != nil {
		return err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			return err
		}
		ids = append(ids, id)
	}
	if err = errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	for _, id := range ids {
		if _, err = tx.ExecContext(ctx, `INSERT INTO agent_deadletter(id,payload,reason,created,failed)
  SELECT a.id,a.payload,h.reason,a.created,h.failed FROM agent_hold h JOIN agent_outbox a ON a.id=h.id WHERE h.id=?`, id); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, "DELETE FROM agent_outbox WHERE id=?", id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// DeliveryBatch is the live worker path. It preserves old Batch's explicit
// capacity errors for maintenance callers while skipping held queue entries.
func (o *AgentOutbox) DeliveryBatch(ctx context.Context) ([]insider.Action, error) {
	if err := o.retryHeld(ctx); err != nil {
		return nil, err
	}
	rows, err := o.DB.QueryContext(ctx, `SELECT a.id,CASE WHEN length(CAST(a.payload AS BLOB))<=65536 THEN a.payload ELSE '' END,
 EXISTS(SELECT 1 FROM agent_deadletter d WHERE d.id=a.id)
 FROM agent_outbox a WHERE NOT EXISTS(SELECT 1 FROM agent_hold h WHERE h.id=a.id)
 ORDER BY a.created,a.id LIMIT 50`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var invalid, conflicts []string
	var result []insider.Action
	for rows.Next() {
		var id, payload string
		var conflict bool
		if err := rows.Scan(&id, &payload, &conflict); err != nil {
			return nil, err
		}
		if conflict {
			conflicts = append(conflicts, id)
			continue
		}
		a, err := decodeStoredAction(payload)
		canonical, _ := json.Marshal(a)
		if err != nil || a.EventID != id || string(canonical) != payload {
			invalid = append(invalid, id)
			continue
		}
		result = append(result, a)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	if len(invalid)+len(conflicts) > 0 {
		tx, err := o.DB.BeginTx(ctx, nil)
		if err != nil {
			return nil, err
		}
		defer tx.Rollback()
		for _, id := range append(invalid, conflicts...) {
			if err = o.hold(ctx, tx, id, "stored_payload_invalid", model.Epoch(time.Now())); err != nil {
				return nil, err
			}
		}
		if err = tx.Commit(); err != nil {
			return nil, err
		}
		// Perform the copy wholly inside SQLite, including malformed BLOBs.
		if err = o.retryHeld(ctx); err != nil {
			return nil, err
		}
	}
	return result, nil
}

func (o *AgentOutbox) HoldInvalid(ctx context.Context, id string) error {
	tx, err := o.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var interrupted bool
	if err = tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM agent_dispatch WHERE id=? AND stage='manual_sent')", id).Scan(&interrupted); err != nil {
		return err
	}
	reason := "stored_payload_invalid"
	if interrupted {
		reason = "manual_unconfirmed"
		// A missing/mismatched local receipt cannot authorize a new attempt.
		if err = o.manualResult(ctx, tx, id, "unconfirmed"); err != nil && !errors.Is(err, ErrDeadReview) {
			return err
		}
	}
	if err = o.hold(ctx, tx, id, reason, model.Epoch(time.Now())); err != nil {
		return err
	}
	return tx.Commit()
}
