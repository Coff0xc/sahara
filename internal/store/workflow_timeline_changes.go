package store

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"
	"sync"
)

// These hints live only on the writer connection and in the store's memory.
// They are never authoritative. Missing commits, other writers and overflows
// select the complete read snapshot. No persistent schema or WAL format changes.
const timelineMaxChanges = 256

type timelineDelta struct {
	from, to int64
	sessions []string
}

type timelineChanges struct {
	mu      sync.Mutex
	commits []timelineDelta
	count   int
}

func (c *timelineChanges) committed(d timelineDelta) {
	if d.to <= d.from || len(d.sessions) == 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.count+len(d.sessions) > timelineMaxChanges {
		c.commits = nil
		c.count = 0
	}
	c.commits = append(c.commits, d)
	c.count += len(d.sessions)
}

func (c *timelineChanges) between(from, to int64) map[string]bool {
	if from >= to {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	ids := map[string]bool{}
	for _, d := range c.commits {
		if d.to <= from {
			continue
		}
		if d.from != from || d.to > to {
			return nil
		}
		for _, id := range d.sessions {
			ids[id] = true
		}
		if d.to == to {
			return ids
		}
		from = d.to
	}
	return nil
}

var timelineCaptureDDL, timelineCaptureCount = timelineTriggerSQL()

// The ID, rowid, and session/sequence constraints each have an index.
// Probe each unique key before SQLite removes any displaced rows.
const timelineInsertConflict = `NEW.id IN (SELECT id FROM events)
 OR NEW.rowid IN (SELECT rowid FROM events)
 OR (NEW.session_id,NEW.seq) IN (SELECT session_id,seq FROM events)`

func timelineTriggerSQL() (string, int) {
	var out strings.Builder
	out.WriteString("CREATE TEMP TABLE IF NOT EXISTS sahara_timeline_touched(session_id TEXT);")
	n := 0
	// BEFORE retains the old endpoints even when a cascade splits a component.
	// On an INSERT OR REPLACE the conflicting row might disappear without its
	// DELETE triggers; such a conflict explicitly disables incremental reuse.
	add := func(table, timing, action, when, rows string) {
		n++
		fmt.Fprintf(&out, `CREATE TEMP TRIGGER IF NOT EXISTS sahara_timeline_watch_%d %s %s ON main.%s
    WHEN (SELECT count(*) FROM sahara_timeline_touched)<=%d %s
    BEGIN INSERT INTO sahara_timeline_touched %s LIMIT %d; END;`, n, timing, action, table, timelineMaxChanges, when, rows, timelineMaxChanges+1)
	}
	candidate := func(id string) string {
		return "EXISTS (SELECT 1 FROM events INDEXED BY events_workflow_candidates WHERE session_id=" + id + " AND (" + workflowEvidenceCandidates + "))"
	}
	for _, op := range []string{"INSERT", "UPDATE", "DELETE"} {
		refs := []string{"OLD", "NEW"}
		if op == "INSERT" {
			refs = refs[1:]
		} else if op == "DELETE" {
			refs = refs[:1]
		}
		for _, table := range []string{"events", "alerts", "event_risk", "workflow_handoffs", "workflow_handoff_revocations", "ssh_connections", "ssh_lifecycle"} {
			if table == "events" && op == "INSERT" {
				add(table, "BEFORE", op, "AND ("+timelineInsertConflict+")", "SELECT ''")
				// The partial index now covers both the new event and earlier
				// candidates, without repeating the persistent NEW predicate.
				add(table, "AFTER", op, "AND "+candidate("NEW.session_id"), "SELECT NEW.session_id")
				continue
			}
			var parts []string
			for _, ref := range refs {
				switch table {
				case "events":
					parts = append(parts, "SELECT "+ref+".session_id")
					if ref == "OLD" {
						if op == "UPDATE" {
							// UPDATE OR REPLACE can additionally remove a third row.
							parts = append(parts, "SELECT '' FROM events WHERE rowid<>OLD.rowid AND (id=NEW.id OR rowid=NEW.rowid OR (session_id=NEW.session_id AND seq=NEW.seq))")
						}
						parts = append(parts,
							"SELECT e.session_id FROM workflow_handoffs h JOIN events e ON e.id=h.origin_event WHERE h.redeemed_event=OLD.id",
							"SELECT e.session_id FROM workflow_handoffs h JOIN events e ON e.id=h.redeemed_event WHERE h.origin_event=OLD.id")
					}
				case "alerts":
					parts = append(parts, "SELECT "+ref+".session_id")
					if ref == "NEW" {
						// A replacement can displace a third alert. Include the
						// old session even on an UPDATE that changes the ID.
						parts = append(parts, "SELECT session_id FROM alerts WHERE id=NEW.id OR rowid=NEW.rowid")
					}
				case "event_risk":
					parts = append(parts, "SELECT session_id FROM events WHERE id="+ref+".event_id AND ("+workflowEvidenceCandidates+")")
				case "workflow_handoffs":
					parts = append(parts, "SELECT session_id FROM events WHERE id IN ("+ref+".origin_event,"+ref+".redeemed_event)")
					if op == "INSERT" {
						parts = append(parts, "SELECT '' FROM workflow_handoffs WHERE proof=NEW.proof OR origin_event=NEW.origin_event")
					}
				case "workflow_handoff_revocations":
					parts = append(parts, "SELECT session_id FROM events WHERE id="+ref+".origin_event")
				case "ssh_connections":
					parts = append(parts, "SELECT id FROM sessions WHERE sensor_id="+ref+".sensor_id AND session_key="+ref+".session_key")
					if op == "INSERT" {
						parts = append(parts, "SELECT '' FROM ssh_connections WHERE id=NEW.id")
					}
				case "ssh_lifecycle":
					parts = append(parts, "SELECT s.id FROM ssh_connections c JOIN sessions s ON s.sensor_id=c.sensor_id AND s.session_key=c.session_key WHERE c.id="+ref+".connection_id")
					if op == "INSERT" {
						parts = append(parts, "SELECT '' FROM ssh_lifecycle WHERE id=NEW.id")
					}
				}
			}
			// Key collisions on association tables can displace a row
			// outside both endpoints. Hints are then insufficient. All
			// INSERT probes below use the integer primary key.
			if table != "events" && table != "alerts" {
				switch op {
				case "INSERT":
					parts = append(parts, "SELECT '' WHERE NEW.rowid IN (SELECT rowid FROM "+table+")")
				case "UPDATE":
					guard := "NEW.rowid<>OLD.rowid"
					switch table {
					case "workflow_handoffs":
						guard += " OR NEW.proof<>OLD.proof OR NEW.origin_event<>OLD.origin_event"
					case "ssh_connections", "ssh_lifecycle":
						guard += " OR NEW.id<>OLD.id"
					}
					parts = append(parts, "SELECT '' WHERE "+guard)
				}
			}
			add(table, "BEFORE", op, "", strings.Join(parts, " UNION ALL "))
		}
	}
	// A rename always needs both endpoints. Ordinary step changes only
	// need one index lookup and one hint for an existing workflow session.
	add("sessions", "BEFORE", "UPDATE OF transport,sensor_id,session_key,id,steps",
		"AND (NEW.id<>OLD.id OR "+candidate("OLD.id")+")", "SELECT OLD.id UNION ALL SELECT NEW.id WHERE NEW.id<>OLD.id")
	return out.String(), n
}

// The connection pool can switch writers between commits. Verify the
// connection-local triggers inside the same IMMEDIATE transaction as the write.
func (c *workflowTimelineCache) beginCapture(ctx context.Context, tx *sql.Tx) int64 {
	if c.current.Load() == nil {
		return -1
	}
	var generation int64
	var installed int
	if err := tx.QueryRowContext(ctx, `SELECT generation,(SELECT count(*) FROM temp.sqlite_schema
 WHERE type='trigger' AND name GLOB 'sahara_timeline_watch_*') FROM workflow_revision WHERE id=1`).Scan(&generation, &installed); err != nil {
		return -1
	}
	if installed != timelineCaptureCount {
		if _, err := tx.ExecContext(ctx, timelineCaptureDDL); err != nil {
			return -1
		}
	}
	return generation
}

// Investigation revisions can change the current relationship without
// touching an event or its original handoff. Advance the same durable
// generation and, when capture is active, identify both affected sessions.
// This uses the existing bounded change hints rather than adding another
// persistent index or modifying normal observation transactions.
func (s *Store) invalidateInvestigationTimeline(ctx context.Context, tx *sql.Tx, revision WorkflowInvestigationRevision) error {
	result, err := tx.ExecContext(ctx, "UPDATE workflow_revision SET generation=generation+1 WHERE id=1")
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count != 1 {
		return ErrWorkflowInvestigationAuthority
	}
	if s.summary.timeline.current.Load() == nil {
		return nil
	}
	var present bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM temp.sqlite_schema
 WHERE type='table' AND name='sahara_timeline_touched')`).Scan(&present); err != nil || !present {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO temp.sahara_timeline_touched(session_id)
 SELECT DISTINCT session_id FROM events WHERE id IN (?,?)
 AND (SELECT count(*) FROM temp.sahara_timeline_touched)<=? LIMIT ?`,
		revision.OriginEvent, revision.DestinationEvent, timelineMaxChanges, timelineMaxChanges+1)
	return err
}

// A replacement can displace an event from a different session. Either
// unique lookup is sufficient to force a conservative rebuild. A sequence
// collision is local to NEW.session_id and covered by its candidate index.
const workflowEventIDConflict = "EXISTS (SELECT 1 FROM events WHERE id=NEW.id) OR EXISTS (SELECT 1 FROM events WHERE rowid=NEW.rowid)"

// No hint becomes visible to another request until the enclosing commit
// succeeds. The trigger row cap bounds work for large retention transactions.
func captureTimeline(ctx context.Context, tx *sql.Tx, from int64) timelineDelta {
	if from < 0 {
		return timelineDelta{}
	}
	d := timelineDelta{from: from}
	// Drive this read from the bounded TEMP table. With no touched session
	// there is no generation to publish or temporary data to clear.
	rows, err := tx.QueryContext(ctx, `SELECT coalesce(session_id,''),
 (SELECT generation FROM main.workflow_revision WHERE id=1) FROM temp.sahara_timeline_touched`)
	if err != nil {
		return timelineDelta{}
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id, &d.to); err != nil {
			return timelineDelta{}
		}
		d.sessions = append(d.sessions, id)
	}
	if rows.Err() != nil || len(d.sessions) == 0 {
		return timelineDelta{}
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM temp.sahara_timeline_touched"); err != nil || d.to <= from {
		return timelineDelta{}
	}
	if len(d.sessions) > timelineMaxChanges || slices.Contains(d.sessions, "") {
		return timelineDelta{}
	}
	return d
}
