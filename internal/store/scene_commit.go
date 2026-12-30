package store

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

	"github.com/Coff0xc/sahara/internal/evidence"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/swarm"
)

// A receipt may arrive repeatedly, even after a lost acknowledgement. Its
// original admission time, never the retry time, bounds the feedback window.
// No user data, node, workspace, event ID or command is kept in this table.
const sceneCommitSchema = `CREATE TABLE IF NOT EXISTS scene_commits (
 commitment TEXT PRIMARY KEY, admitted REAL NOT NULL, industry TEXT NOT NULL,
 kind INTEGER NOT NULL CHECK(kind BETWEEN 0 AND 2)
);
CREATE INDEX IF NOT EXISTS scene_commits_time ON scene_commits(admitted);`

// Optional side table so legacy commitments and their deduplication keys
// survive upgrades. A review is a subset of updates, not another write.
const sceneReviewSchema = `CREATE TABLE IF NOT EXISTS scene_reviews (
 commitment TEXT PRIMARY KEY, outcome INTEGER NOT NULL CHECK(outcome BETWEEN 0 AND 2)
);`

func (s *Store) ConfirmSceneCommits(ctx context.Context, site, node, key string, b swarm.BusinessCommits) error {
	if !b.Valid() || key == "" {
		return ErrSwarmReadInvalid
	}
	return s.Write(ctx, func(tx *sql.Tx) error {
		if err := swarmReadHome(ctx, tx, site); err != nil {
			return err
		}
		var active bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM nodes WHERE id=? AND version=? AND revoked=0)", node, b.Generation).Scan(&active); err != nil {
			return err
		}
		if !active {
			return ErrSwarmReadGeneration
		}
		if err := s.managementSchema(ctx, tx, sceneCommitSchema, "scene_commits"); err != nil {
			return err
		}
		if err := s.managementSchema(ctx, tx, sceneReviewSchema, "scene_reviews"); err != nil {
			return err
		}
		now := time.Now()
		since := model.Epoch(now.Add(-time.Hour))
		if _, err := tx.ExecContext(ctx, "DELETE FROM scene_reviews WHERE commitment IN (SELECT commitment FROM scene_commits WHERE admitted<=?)", since); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM scene_commits WHERE admitted<=?", since); err != nil {
			return err
		}
		var added, reviewed int64
		for _, id := range b.Events {
			var admitted float64
			var sealed, raw string
			err := tx.QueryRowContext(ctx, `SELECT e.created,a.sealed,e.response
 FROM events e JOIN sessions s ON s.id=e.session_id JOIN event_evidence a ON a.event_id=e.id
 WHERE e.id=? AND e.target='simflow' AND e.method='POST' AND s.transport='http'
 AND s.sensor_id=? AND a.node_id=? AND e.created>? AND e.created<=?`, id, node+"-http", node, since, model.Epoch(now)).Scan(&admitted, &sealed, &raw)
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			if err != nil {
				return err
			}
			var saved struct {
				Flow model.SimFlow `json:"simflow"`
			}
			if json.Unmarshal([]byte(raw), &saved) != nil {
				continue
			}
			f := saved.Flow
			if f.Kind != "business" || f.Group == "" || f.Status != 200 || f.Code != "ok" || f.Replayed || f.Action == "list" || f.Action == "history" {
				continue
			}
			original, err := evidence.Open(key, sealed)
			if err != nil || original.EventID.String() != id || original.SensorID != node+"-http" || original.Protocol != "http" || !f.MatchesEvidence(original) {
				continue
			}
			kind := 1
			switch f.Action {
			case "create":
				kind = 0
			case "cancel":
				kind = 2
			}
			mac := hmac.New(sha256.New, s.AuditKey)
			mac.Write([]byte("scene-commit/v1\x00" + id))
			commitment := hex.EncodeToString(mac.Sum(nil))
			result, err := tx.ExecContext(ctx, `INSERT INTO scene_commits(commitment,admitted,industry,kind)
 VALUES(?,?,?,?) ON CONFLICT(commitment) DO NOTHING`, commitment, admitted, f.Group, kind)
			if err != nil {
				return err
			}
			n, err := result.RowsAffected()
			if err != nil {
				return err
			}
			added += n
			if n == 0 {
				continue
			}
			var outcome int
			switch f.Action {
			case "intake_review":
				outcome = 0
			case "intake_hold":
				outcome = 1
			case "intake_remedy":
				outcome = 2
			default:
				continue
			}
			if _, err = tx.ExecContext(ctx, "INSERT INTO scene_reviews(commitment,outcome) VALUES(?,?)", commitment, outcome); err != nil {
				return err
			}
			reviewed++
		}
		if added == 0 {
			return nil
		}
		if reviewed > 0 {
			if err := s.Audit(ctx, tx, "scene_reviews_confirmed", map[string]any{"added": reviewed}); err != nil {
				return err
			}
		}
		return s.Audit(ctx, tx, "scene_commits_confirmed", map[string]any{"added": added})
	})
}

// SceneCommitCounts returns only confirmed non-replayed writes. A missing
// group conveys no usable evidence, never a measured zero.
func SceneCommitCounts(ctx context.Context, tx *sql.Tx, now time.Time) (map[string][3]int, error) {
	return sceneCounts(ctx, tx, now, "scene_commits", `SELECT industry,sum(kind=0),sum(kind=1),sum(kind=2)
 FROM scene_commits WHERE admitted>? AND admitted<=?
 AND industry IN ('manufacturing','logistics','hospitality','support','commerce','operations')
 GROUP BY industry`)
}

// SceneReviewCounts returns passed, held and corrected reviews in that order.
func SceneReviewCounts(ctx context.Context, tx *sql.Tx, now time.Time) (map[string][3]int, error) {
	return sceneCounts(ctx, tx, now, "scene_reviews", `SELECT industry,sum(outcome=0),sum(outcome=1),sum(outcome=2)
 FROM scene_commits JOIN scene_reviews USING(commitment)
 WHERE kind=1 AND admitted>? AND admitted<=?
 AND industry IN ('manufacturing','logistics','hospitality','support','commerce','operations')
 GROUP BY industry`)
}

func sceneCounts(ctx context.Context, tx *sql.Tx, now time.Time, table, query string) (map[string][3]int, error) {
	out := map[string][3]int{}
	var exists bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE type='table' AND name=?)", table).Scan(&exists); err != nil || !exists {
		return out, err
	}
	rows, err := tx.QueryContext(ctx, query, model.Epoch(now.Add(-time.Hour)), model.Epoch(now))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var group string
		var counts [3]int
		if err := rows.Scan(&group, &counts[0], &counts[1], &counts[2]); err != nil {
			return nil, err
		}
		out[group] = counts
	}
	return out, rows.Err()
}
