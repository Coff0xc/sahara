package store

import (
	"context"
	"database/sql"
	"time"

	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/siem"
)

func (q EventSearch) ValidTelemetryScope() bool {
	return (EventSearch{Protocol: q.Protocol, Node: q.Node, Limit: 1}).valid()
}

// StreamHealth is ledger-wide. A retired sequence no longer has a timestamp.
type StreamHealth struct {
	Site     string `json:"site_id"`
	High     int64  `json:"high_watermark"`
	Retained int64  `json:"retained_sequences"`
	Missing  int64  `json:"unavailable_sequences"`
	Pruned   int64  `json:"pruned_interactions"`
	Archived int64  `json:"archive_backed_pruned_interactions"`
}

// Use the receipt time indexes for both branches. Do not read replies, sealed
// content or source references. Match SearchEvents' attribution fallback.
const telemetrySQL = `
 SELECT o.sequence,'interaction',v.id,v.created,s.transport,v.target,
 CASE WHEN length(r.decision)<=4096 THEN r.decision ELSE '' END,
 p.event_id IS NOT NULL,COALESCE(p.node_id,n.id,''),0
 FROM events v
 JOIN sessions s ON s.id=v.session_id
 LEFT JOIN siem_offsets o ON o.kind='interaction' AND o.source_id=v.id
 LEFT JOIN event_risk r ON r.event_id=v.id
 LEFT JOIN event_evidence p ON p.event_id=v.id
 LEFT JOIN nodes n ON n.id=CASE WHEN substr(s.sensor_id,-5)='-http' THEN substr(s.sensor_id,1,length(s.sensor_id)-5)
     WHEN substr(s.sensor_id,-4)='-ssh' THEN substr(s.sensor_id,1,length(s.sensor_id)-4) END
 WHERE v.created>=?1 AND v.created<?2
 UNION ALL
 SELECT o.sequence,'ssh_closed',l.id,l.created,'ssh','connection_closed','',l.sealed<>'',c.node_id,l.observed_at
 FROM ssh_lifecycle l
 JOIN ssh_connections c ON c.id=l.connection_id
 LEFT JOIN siem_offsets o ON o.kind='ssh_closed' AND o.source_id=l.id
 WHERE l.created>=?1 AND l.created<?2 AND l.stage='closed'`

func (s *Store) VisitTelemetry(ctx context.Context, from, until time.Time, visit func(siem.Event, string, float64)) (StreamHealth, error) {
	var h StreamHealth
	err := s.Read(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, `SELECT uuid,COALESCE((SELECT seq FROM sqlite_sequence WHERE name='siem_offsets'),0),
 (SELECT count(*) FROM siem_offsets) FROM siem_stream WHERE id=1`).Scan(&h.Site, &h.High, &h.Retained); err != nil {
			return err
		}
		h.Missing = h.High - h.Retained
		if h.Missing < 0 {
			return ErrSIEMCursor
		}
		// SIEM backfill assigns offsets only to retained records. The audit
		// trail can include earlier cleanups even when this stream has no gaps.
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(SUM(json_extract(detail,'$.events')),0),
 COALESCE(SUM(CASE WHEN length(json_extract(detail,'$.archive_sha256'))=64 THEN json_extract(detail,'$.events') ELSE 0 END),0)
 FROM audit WHERE action='retention_pruned' AND json_type(detail,'$.events')='integer'
 AND json_extract(detail,'$.events')>0`).Scan(&h.Pruned, &h.Archived); err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, telemetrySQL, model.Epoch(from), model.Epoch(until))
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var v siem.Record
			var risk, node string
			var observed float64
			if err := rows.Scan(&v.Sequence, &v.Kind, &v.ID, &v.Created, &v.Protocol, &v.Action, &risk, &v.HasEvidence, &node, &observed); err != nil {
				return err
			}
			if v.Sequence < 1 || v.Sequence > h.High {
				return ErrSIEMCursor
			}
			if !searchNode.MatchString(node) {
				node = "(unassigned)"
			}
			v.Decision, _ = DecodeRisk(risk)
			visit(siem.FromRecord(v, nil, nil), node, observed)
		}
		return rows.Err()
	})
	return h, err
}
