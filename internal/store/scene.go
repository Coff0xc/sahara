package store

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"

	"github.com/Coff0xc/sahara/internal/canonical"
)

// SceneReceipts uses the signed, replicated audit as an append-only scene
// journal. Authenticate just the rows needed for a heartbeat. The existing
// VerifyAudit and recovery checks cover the complete chain.
func (s *Store) SceneReceipts(ctx context.Context, tx *sql.Tx, history bool) ([][]byte, error) {
	action, limit := "scene_state", 1
	if history {
		action, limit = "scene_generated", 20
	}
	rows, err := tx.QueryContext(ctx, `SELECT id,created,detail,previous,hash FROM audit
 WHERE action IN ('scene_state','scene_generated') AND action=? ORDER BY id DESC LIMIT ?`, action, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var entries [][]byte
	for rows.Next() {
		var id int64
		var created float64
		var detail, previous, signature string
		if err := rows.Scan(&id, &created, &detail, &previous, &signature); err != nil {
			return nil, err
		}
		message, err := canonical.Marshal([]any{id, created, action, detail, previous})
		if err != nil {
			return nil, err
		}
		mac := hmac.New(sha256.New, s.AuditKey)
		mac.Write(message)
		if !hmac.Equal([]byte(signature), []byte(hex.EncodeToString(mac.Sum(nil)))) {
			return nil, errors.New("invalid scene receipt")
		}
		entries = append(entries, []byte(detail))
	}
	return entries, rows.Err()
}

func ReviewCallsToday(ctx context.Context, tx *sql.Tx, day string) (int, error) {
	var exists bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE type='table' AND name='review_usage')").Scan(&exists); err != nil || !exists {
		return 0, err
	}
	var n int
	err := tx.QueryRowContext(ctx, "SELECT coalesce((SELECT calls FROM review_usage WHERE id=1 AND day=?),0)", day).Scan(&n)
	return n, err
}
