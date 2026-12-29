package engine

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"

	"github.com/Coff0xc/sahara/internal/agentmark"
)

// Only query history when the center validated the closing step. Scan
// backward until there is a gap, an intervening workflow or the 32-event
// window ends. The result has zero risk weight and cannot change replies.
func behaviorChain(ctx context.Context, tx *sql.Tx, id string, seq int, incoming []string) (string, error) {
	label, stages := agentmark.Stages(incoming)
	if label == "" || seq < len(stages) {
		return "", nil
	}
	rows, err := tx.QueryContext(ctx, "SELECT seq,signals FROM events WHERE session_id=? AND seq<? ORDER BY seq DESC LIMIT 31", id, seq)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	want := len(stages) - 2
	for rows.Next() {
		var step int
		var raw string
		if err = rows.Scan(&step, &raw); err != nil {
			return "", err
		}
		var signals []string
		if step != seq-1 || json.Unmarshal([]byte(raw), &signals) != nil {
			return "", nil
		}
		seq = step
		if slices.Contains(signals, stages[want]) {
			if want == 0 {
				return label, nil
			}
			want--
			continue
		}
		if slices.Contains(signals, "job_offered") || slices.Contains(signals, "restore_offered") || slices.Contains(signals, stages[len(stages)-1]) {
			return "", nil
		}
	}
	return "", rows.Err()
}
