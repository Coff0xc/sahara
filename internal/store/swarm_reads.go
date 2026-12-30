package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"time"

	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/Coff0xc/sahara/internal/evidence"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/swarm"
)

// Results share the evidence retention boundary. Keep only aggregate counts
// after removal, so a cleared history cannot be mistaken for a complete one.
const swarmReadSchema = `CREATE TABLE IF NOT EXISTS swarm_read_totals (
 node_id TEXT PRIMARY KEY REFERENCES nodes(id) ON DELETE CASCADE,
 total INTEGER NOT NULL, missing INTEGER NOT NULL DEFAULT 0 CHECK(missing BETWEEN 0 AND total)
);
CREATE TABLE IF NOT EXISTS swarm_read_results (
 node_id TEXT NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
 seq INTEGER NOT NULL, event_id TEXT NOT NULL UNIQUE REFERENCES event_evidence(event_id) ON DELETE CASCADE,
 generation INTEGER NOT NULL, revision INTEGER NOT NULL, service TEXT NOT NULL,
 state TEXT NOT NULL, reason TEXT NOT NULL, recorded REAL NOT NULL,
 PRIMARY KEY(node_id,seq)
);
CREATE TRIGGER IF NOT EXISTS swarm_read_removed AFTER DELETE ON swarm_read_results
 BEGIN UPDATE swarm_read_totals SET missing=missing+1 WHERE node_id=OLD.node_id; END;`

var (
	ErrSwarmReadInvalid    = errors.New("invalid swarm read")
	ErrSwarmReadGeneration = errors.New("swarm generation mismatch")
	ErrSwarmReadForbidden  = errors.New("swarm observation not owned")
	ErrSwarmReadMissing    = errors.New("swarm observation missing")
	ErrSwarmReadConflict   = errors.New("conflicting swarm read")
	errSwarmReadJournal    = errors.New("incomplete swarm read journal")
)

// A database predating durable reads can have no journal. Once a batch was
// accepted, a missing table or deletion counter is a storage fault. Never
// create a fresh history over it, including on an otherwise idempotent retry.
func hasSwarmReadJournal(ctx context.Context, db retentionReader) (bool, error) {
	var parts int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_schema
 WHERE (type='table' AND name IN ('swarm_read_results','swarm_read_totals'))
 OR (type='trigger' AND name='swarm_read_removed' AND tbl_name='swarm_read_results')`).Scan(&parts); err != nil {
		return false, err
	}
	switch parts {
	case 3:
		return true, nil
	case 0:
		var recorded bool
		if err := db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM audit WHERE action='swarm_reads_recorded')").Scan(&recorded); err != nil {
			return false, err
		}
		if !recorded {
			return false, nil
		}
	}
	return false, errSwarmReadJournal
}

type SwarmReadItem struct {
	swarm.ReadOutcome
	SensorID   string  `json:"sensor_id"`
	Generation int     `json:"generation"`
	Created    float64 `json:"created"`
	Recorded   float64 `json:"recorded"`
}

type SwarmReadPage struct {
	Node       string          `json:"node"`
	Items      []SwarmReadItem `json:"items"`
	NextBefore int64           `json:"next_before"`
	Total      int64           `json:"total"`
	Missing    int64           `json:"missing"`
}

func swarmReadHome(ctx context.Context, tx *sql.Tx, site string) error {
	if site == "" {
		return nil
	}
	b, err := enterprise.ParseBinding(site)
	if err != nil {
		return enterprise.ErrScope
	}
	return requireEnterpriseHome(ctx, tx, b, false)
}

func verifySwarmRead(ctx context.Context, tx *sql.Tx, node, key string, b swarm.ReadBatch, o swarm.ReadOutcome) error {
	var owner, sensor, protocol, method, target, sealed string
	err := tx.QueryRowContext(ctx, `SELECT a.node_id,s.sensor_id,s.transport,e.method,e.target,a.sealed
 FROM events e JOIN sessions s ON s.id=e.session_id JOIN event_evidence a ON a.event_id=e.id
 WHERE e.id=?`, o.EventID).Scan(&owner, &sensor, &protocol, &method, &target, &sealed)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrSwarmReadMissing
	}
	if err != nil {
		return err
	}
	if owner != node || sensor != b.SensorID || protocol != "http" {
		return ErrSwarmReadForbidden
	}
	item, ok := swarm.Lookup(o.Service)
	if !ok || method != o.Method || target != "status" {
		return ErrSwarmReadInvalid
	}
	summary := method + " " + item.Path + " · " + item.ID
	sum := sha256.Sum256([]byte(swarm.ReadEvidenceInput(summary, b.Generation, o.Revision)))
	original, err := evidence.Open(key, sealed)
	if err != nil || original.EventID.String() != o.EventID || original.SensorID != sensor ||
		original.Protocol != protocol || original.InputSHA256 != hex.EncodeToString(sum[:]) {
		return ErrSwarmReadInvalid
	}
	return nil
}

// StoreSwarmReads takes the identity and current evidence key from the
// authenticated connection. The write transaction rechecks revocation,
// original ownership and release membership before accepting a new result.
func (s *Store) StoreSwarmReads(ctx context.Context, site, node, key string, b swarm.ReadBatch) (int, error) {
	if !b.Valid() || key == "" || b.SensorID != node+"-http" {
		return 0, ErrSwarmReadInvalid
	}
	added := 0
	err := s.Write(ctx, func(tx *sql.Tx) error {
		if err := swarmReadHome(ctx, tx, site); err != nil {
			return err
		}
		var active, plans bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM nodes WHERE id=? AND version=? AND revoked=0),
 EXISTS(SELECT 1 FROM sqlite_schema WHERE type='table' AND name='swarm_plans')`, node, b.Generation).Scan(&active, &plans); err != nil {
			return err
		}
		if !active {
			return ErrSwarmReadGeneration
		}
		if !plans {
			return ErrSwarmReadInvalid
		}
		if _, err := hasSwarmReadJournal(ctx, tx); err != nil {
			return err
		}
		if err := s.managementSchema(ctx, tx, swarmReadSchema, "swarm_read_totals", "swarm_read_results"); err != nil {
			return err
		}
		now := model.Epoch(time.Now())
		allowed := map[int][]string{}
		for _, out := range b.Outcomes {
			if err := verifySwarmRead(ctx, tx, node, key, b, out); err != nil {
				return err
			}
			var previous swarm.ReadOutcome
			var generation int
			previous.EventID, previous.Method = out.EventID, out.Method
			err := tx.QueryRowContext(ctx, `SELECT generation,revision,service,state,reason FROM swarm_read_results
 WHERE node_id=? AND event_id=?`, node, out.EventID).Scan(&generation, &previous.Revision, &previous.Service, &previous.State, &previous.Reason)
			if err == nil {
				if previous != out || generation != b.Generation {
					return ErrSwarmReadConflict
				}
				// A retry still works after its original plan ages out.
				continue
			}
			if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			if _, ok := allowed[out.Revision]; !ok {
				var raw []byte
				err = tx.QueryRowContext(ctx, "SELECT cards FROM swarm_plans WHERE revision=?", out.Revision).Scan(&raw)
				if errors.Is(err, sql.ErrNoRows) {
					return ErrSwarmReadInvalid
				}
				if err != nil {
					return err
				}
				var cards []ReleaseCard
				if err = json.Unmarshal(raw, &cards); err != nil {
					return err
				}
				for _, card := range cards {
					if card.Node == node && card.Generation == b.Generation {
						allowed[out.Revision] = card.Services
						break
					}
				}
			}
			if !slices.Contains(allowed[out.Revision], out.Service) {
				return ErrSwarmReadInvalid
			}
			var seq int64
			if err = tx.QueryRowContext(ctx, `INSERT INTO swarm_read_totals(node_id,total) VALUES(?,1)
 ON CONFLICT(node_id) DO UPDATE SET total=total+1 RETURNING total`, node).Scan(&seq); err != nil {
				return err
			}
			if _, err = tx.ExecContext(ctx, `INSERT INTO swarm_read_results
 (node_id,seq,event_id,generation,revision,service,state,reason,recorded) VALUES(?,?,?,?,?,?,?,?,?)`,
				node, seq, out.EventID, b.Generation, out.Revision, out.Service, out.State, out.Reason, now); err != nil {
				return err
			}
			added++
		}
		if added == 0 {
			return nil
		}
		// Only newly inserted outcomes pass through the release membership
		// check above. Do not attribute earlier retries to this receipt.
		return s.Audit(ctx, tx, "swarm_reads_recorded", map[string]any{"node_id": node, "generation": b.Generation, "added": added, "revisions": slices.Sorted(maps.Keys(allowed))})
	})
	if err != nil {
		return 0, err
	}
	return added, nil
}

func (s *Store) SwarmReadHistory(ctx context.Context, site, node string, before int64, limit int) (SwarmReadPage, error) {
	page := SwarmReadPage{Node: node, Items: []SwarmReadItem{}}
	if node == "" || limit < 1 || limit > 100 || before < 0 {
		return page, ErrSwarmReadInvalid
	}
	err := s.Read(ctx, func(tx *sql.Tx) error {
		if err := swarmReadHome(ctx, tx, site); err != nil {
			return err
		}
		var known bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM nodes WHERE id=?)", node).Scan(&known); err != nil {
			return err
		}
		if !known {
			return ErrSwarmReadMissing
		}
		if present, err := hasSwarmReadJournal(ctx, tx); err != nil || !present {
			return err
		}
		err := tx.QueryRowContext(ctx, "SELECT total,missing FROM swarm_read_totals WHERE node_id=?", node).Scan(&page.Total, &page.Missing)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if before == 0 {
			before = page.Total + 1
		}
		rows, err := tx.QueryContext(ctx, `SELECT r.seq,r.event_id,r.revision,r.service,e.method,r.state,r.reason,
 s.sensor_id,r.generation,e.created,r.recorded FROM swarm_read_results r
 JOIN event_evidence a ON a.event_id=r.event_id AND a.node_id=r.node_id
 JOIN events e ON e.id=r.event_id JOIN sessions s ON s.id=e.session_id
 WHERE r.node_id=? AND r.seq<? AND s.sensor_id=? AND s.transport='http'
 ORDER BY r.seq DESC LIMIT ?`, node, before, node+"-http", limit+1)
		if err != nil {
			return err
		}
		defer rows.Close()
		var seq int64
		for rows.Next() {
			if len(page.Items) == limit {
				page.NextBefore = seq
				break
			}
			var row SwarmReadItem
			if err = rows.Scan(&seq, &row.EventID, &row.Revision, &row.Service, &row.Method, &row.State, &row.Reason,
				&row.SensorID, &row.Generation, &row.Created, &row.Recorded); err != nil {
				return err
			}
			if !row.ReadOutcome.Valid() || row.Generation < 1 || seq < 1 || seq > page.Total {
				return errSwarmReadJournal
			}
			page.Items = append(page.Items, row)
		}
		return rows.Err()
	})
	if err != nil {
		return SwarmReadPage{}, err
	}
	return page, nil
}
