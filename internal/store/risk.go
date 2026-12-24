package store

import (
	"context"
	"database/sql"
	"encoding/json"

	"github.com/Coff0xc/sahara/internal/risk"
)

const riskSchema = `
CREATE TABLE IF NOT EXISTS event_risk (
 event_id TEXT PRIMARY KEY REFERENCES events(id) ON DELETE CASCADE,
 decision TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS alert_risk (
 alert_id TEXT PRIMARY KEY REFERENCES alerts(id) ON DELETE CASCADE,
 decision TEXT NOT NULL
);`

func (value *Store) StoreEventRiskTx(ctx context.Context, tx *sql.Tx, eventID string, decision risk.Decision) error {
	raw, err := json.Marshal(decision)
	if err != nil {
		return err
	}
	_, err = tx.StmtContext(ctx, value.observations.risk).ExecContext(ctx, eventID, string(raw))
	return err
}

func StoreAlertRiskTx(ctx context.Context, tx *sql.Tx, id string, decision risk.Decision) error {
	raw, err := json.Marshal(decision)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, "INSERT INTO alert_risk(alert_id,decision) VALUES(?,?) ON CONFLICT(alert_id) DO UPDATE SET decision=excluded.decision", id, string(raw))
	return err
}

func DecodeRisk(raw string) (*risk.Decision, error) {
	if raw == "" {
		return nil, nil
	}
	var decision risk.Decision
	if err := json.Unmarshal([]byte(raw), &decision); err != nil {
		return nil, err
	}
	return &decision, nil
}

func SessionRiskTx(ctx context.Context, tx *sql.Tx, session string) (*risk.Decision, error) {
	var raw string
	err := tx.QueryRowContext(ctx, `SELECT r.decision FROM alert_risk r JOIN alerts a ON a.id=r.alert_id
        WHERE a.session_id=?`, session).Scan(&raw)
	if err == sql.ErrNoRows {
		err = tx.QueryRowContext(ctx, `SELECT r.decision FROM event_risk r JOIN events e ON e.id=r.event_id
                WHERE e.session_id=?
                ORDER BY CASE json_extract(r.decision,'$.level') WHEN 'high' THEN 2 WHEN 'medium' THEN 1 ELSE 0 END DESC,
                CASE json_extract(r.decision,'$.reason') WHEN 'no_validated_permission_violation' THEN 0 ELSE 1 END DESC,
                e.seq DESC LIMIT 1`, session).Scan(&raw)
	}
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return DecodeRisk(raw)
}
