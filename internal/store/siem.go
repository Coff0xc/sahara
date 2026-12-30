package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

	"github.com/Coff0xc/sahara/internal/job"
	"github.com/Coff0xc/sahara/internal/siem"
	"github.com/Coff0xc/sahara/internal/workflow"
	"github.com/google/uuid"
)

var ErrSIEMCursor = errors.New("SIEM cursor does not match the retained stream")

func migrateSIEM(ctx context.Context, tx *sql.Tx) error {
	if _, err := tx.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS siem_stream (id INTEGER PRIMARY KEY CHECK(id=1), uuid TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS siem_offsets (
 sequence INTEGER PRIMARY KEY AUTOINCREMENT, kind TEXT NOT NULL, source_id TEXT NOT NULL,
 UNIQUE(kind,source_id)
);
`); err != nil {
		return err
	}
	result, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO siem_stream VALUES(1,?)", uuid.NewString())
	if err != nil {
		return err
	}
	created, err := result.RowsAffected()
	if err != nil || created == 0 {
		return err
	}
	_, err = tx.ExecContext(ctx, `
INSERT INTO siem_offsets(kind,source_id)
 SELECT kind,id FROM (
  SELECT 'interaction' AS kind,id,created FROM events
  UNION ALL SELECT 'ssh_closed',id,created FROM ssh_lifecycle WHERE stage='closed'
 ) ORDER BY created,kind,id;
CREATE TRIGGER siem_add_event AFTER INSERT ON events
 BEGIN INSERT INTO siem_offsets(kind,source_id) VALUES('interaction',NEW.id); END;
CREATE TRIGGER siem_delete_event AFTER DELETE ON events
 BEGIN DELETE FROM siem_offsets WHERE kind='interaction' AND source_id=OLD.id; END;
CREATE TRIGGER siem_add_close AFTER INSERT ON ssh_lifecycle WHEN NEW.stage='closed'
 BEGIN INSERT INTO siem_offsets(kind,source_id) VALUES('ssh_closed',NEW.id); END;
CREATE TRIGGER siem_delete_close AFTER DELETE ON ssh_lifecycle WHEN OLD.stage='closed'
 BEGIN DELETE FROM siem_offsets WHERE kind='ssh_closed' AND source_id=OLD.id; END;
`)
	return err
}

// RenewSIEMStream separates the cursor space of a restored checkpoint from
// its source. Existing evidence IDs and offsets remain intact.
func (value *Store) RenewSIEMStream(ctx context.Context) error {
	return value.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "UPDATE siem_stream SET uuid=? WHERE id=1", uuid.NewString())
		return err
	})
}

type siemMembership struct {
	event *workflow.Event
	task  *workflow.Task
}

// SIEMPage reads a consistent snapshot. A cursor advances through committed
// insertion order even when an event's reported/received timestamp goes back.
func (value *Store) SIEMPage(ctx context.Context, stream string, after int64, limit int) (siem.Page, error) {
	page := siem.Page{SchemaVersion: siem.Version, NextCursor: after, Events: []siem.Event{}}
	if after < 0 || limit < 1 || limit > 500 {
		return page, ErrSIEMCursor
	}
	err := value.Read(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, `SELECT uuid,COALESCE((SELECT seq FROM sqlite_sequence WHERE name='siem_offsets'),0)
 FROM siem_stream WHERE id=1`).Scan(&page.StreamID, &page.HighWatermark); err != nil {
			return err
		}
		if (stream != "" && stream != page.StreamID) || after > page.HighWatermark {
			return ErrSIEMCursor
		}
		records, sessions, err := siemRecords(ctx, tx, after, limit+1)
		if err != nil {
			return err
		}
		if len(records) > limit {
			page.HasMore = true
			records = records[:limit]
		}
		members := map[[2]string]siemMembership{}
		if len(sessions) > 0 {
			selection, err := json.Marshal(sessions)
			if err != nil {
				return err
			}
			tasks, err := workflowTasks(ctx, tx, string(selection), true, value)
			if err != nil {
				return err
			}
			for i := range tasks {
				for j := range tasks[i].Events {
					event := &tasks[i].Events[j]
					kind := "interaction"
					if event.EvidenceSource == "ssh_lifecycle" {
						kind = "ssh_closed"
					}
					members[[2]string{kind, event.ID}] = siemMembership{event: event, task: &tasks[i]}
				}
			}
		}
		for _, record := range records {
			member := members[[2]string{record.Kind, record.ID}]
			page.Events = append(page.Events, siem.FromRecord(record, member.event, member.task))
			page.NextCursor = record.Sequence
		}
		if !page.HasMore {
			page.NextCursor = page.HighWatermark
		}
		page.Missing = page.NextCursor - after - int64(len(page.Events))
		return nil
	})
	return page, err
}

func siemRecords(ctx context.Context, tx *sql.Tx, after int64, limit int) ([]siem.Record, []string, error) {
	rows, err := tx.QueryContext(ctx, `
 SELECT o.sequence,o.kind,o.source_id,COALESCE(v.session_id,ssh.id,''),
 CASE WHEN o.kind='ssh_closed' THEN 'ssh' ELSE s.transport END,
 COALESCE(v.target,'connection_closed'),COALESCE(v.created,l.created),COALESCE(r.decision,''),
 CASE WHEN o.kind='ssh_closed' THEN COALESCE(l.sealed,'')<>'' ELSE p.event_id IS NOT NULL END,
 COALESCE(json_extract(l.metadata,'$.reason'),''),COALESCE(v.signals,'')
 FROM (SELECT sequence,kind,source_id FROM siem_offsets WHERE sequence>? ORDER BY sequence LIMIT ?) o
 LEFT JOIN events v ON o.kind='interaction' AND v.id=o.source_id LEFT JOIN sessions s ON s.id=v.session_id
 LEFT JOIN event_risk r ON r.event_id=v.id LEFT JOIN event_evidence p ON p.event_id=v.id
 LEFT JOIN ssh_lifecycle l ON o.kind='ssh_closed' AND l.id=o.source_id
 LEFT JOIN ssh_connections c ON c.id=l.connection_id
 LEFT JOIN sessions ssh ON ssh.sensor_id=c.sensor_id AND ssh.session_key=c.session_key
 ORDER BY o.sequence`, after, limit)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	var out []siem.Record
	var sessions []string
	seen := map[string]bool{}
	for rows.Next() {
		var record siem.Record
		var raw, signals string
		if err := rows.Scan(&record.Sequence, &record.Kind, &record.ID, &record.Session, &record.Protocol, &record.Action,
			&record.Created, &raw, &record.HasEvidence, &record.Closure, &signals); err != nil {
			return nil, nil, err
		}
		record.Decision, err = DecodeRisk(raw)
		if err != nil {
			return nil, nil, err
		}
		if record.Session != "" && !seen[record.Session] && (record.Kind == "ssh_closed" ||
			job.Target(record.Action) || record.Action == job.Receipt || strings.Contains(signals, `"workflow_entry_`) ||
			strings.Contains(signals, `"scanner"`) || strings.Contains(signals, `"agent_trace"`)) {
			sessions = append(sessions, record.Session)
			seen[record.Session] = true
		}
		out = append(out, record)
	}
	return out, sessions, rows.Err()
}
