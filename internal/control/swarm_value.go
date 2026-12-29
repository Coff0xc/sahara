package control

import (
	"database/sql"
	"errors"
	"net/http"
	"time"

	"github.com/Coff0xc/sahara/internal/api"
)

type decoyEffort struct {
	Event   string `json:"event"`
	Minutes int    `json:"minutes"`
}

func (s *Server) recordSwarmEffort(w http.ResponseWriter, r *http.Request, c swarmChange) {
	e := c.Effort
	if !c.Confirm || e == nil || !validUUID(e.Event) || e.Minutes < 0 || e.Minutes > 1440 {
		api.Error(w, 422, "invalid_effort")
		return
	}
	ctx := r.Context()
	err := s.Store.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS decoy_effort(event_id TEXT PRIMARY KEY REFERENCES decoy_hits(event_id) ON DELETE CASCADE,minutes INTEGER NOT NULL,version INTEGER NOT NULL)`); err != nil {
			return err
		}
		var version int
		if err := tx.QueryRowContext(ctx, "SELECT coalesce(m.version,0) FROM decoy_hits h JOIN decoys d ON d.id=h.decoy_id AND d.version=h.generation LEFT JOIN decoy_effort m ON h.event_id=m.event_id WHERE h.event_id=? AND h.disposition IN ('malicious','benign')", e.Event).Scan(&version); err != nil {
			return err
		}
		if c.Expected != version {
			return errSwarmConflict
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO decoy_effort VALUES(?,?,1) ON CONFLICT(event_id) DO UPDATE SET minutes=excluded.minutes,version=version+1`, e.Event, e.Minutes); err != nil {
			return err
		}
		return s.Store.Audit(ctx, tx, "decoy_review_effort", map[string]any{"event_id": e.Event, "minutes": e.Minutes, "version": version + 1})
	})
	if errors.Is(err, sql.ErrNoRows) || errors.Is(err, errSwarmConflict) {
		api.Error(w, 409, "review_missing_or_changed")
		return
	}
	if err != nil {
		s.storageError(w, err)
		return
	}
	api.JSON(w, 200, map[string]int{"version": c.Expected + 1})
}

type valueWindow struct {
	Hits          int `json:"hits"`
	Tasks         int `json:"tasks"`
	Confirmed     int `json:"confirmed"`
	Benign        int `json:"benign"`
	Repeats       int `json:"repeats"`
	Missing       int `json:"missing"`
	EffortMissing int `json:"effort_missing"`
	Minutes       int `json:"minutes"`
	BenignMinutes int `json:"benign_minutes"`
	Evidence      int `json:"evidence"`
	Cases         int `json:"cases"`
}
type decoyValue struct {
	ID            string      `json:"id"`
	Label         string      `json:"label"`
	Version       int         `json:"version"`
	Transport     string      `json:"transport"`
	Status        string      `json:"status"`
	Complete      bool        `json:"complete"`
	Action        string      `json:"action"`
	ObservedHours int         `json:"observed_hours"`
	Current       valueWindow `json:"current"`
	Previous      valueWindow `json:"previous"`
}

func (s *Server) swarmValue(w http.ResponseWriter, r *http.Request) {
	days, err := queryInt(r.URL.Query().Get("days"), 1, 1, 45)
	id := r.URL.Query().Get("id")
	if err != nil || id != "" && !validUUID(id) {
		api.Error(w, 422, "invalid_window")
		return
	}
	ctx := r.Context()
	now := time.Now().Unix()
	mid, from := now-int64(days)*86400, now-int64(days)*172800
	items := []decoyValue{}
	type review struct {
		decoyEffort
		Version     int    `json:"version"`
		Disposition string `json:"disposition"`
	}
	reviews := []review{}
	err = s.Store.Read(ctx, func(tx *sql.Tx) error {
		var hasEffort bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE name='decoy_effort')").Scan(&hasEffort); err != nil {
			return err
		}
		effort := "(SELECT NULL AS event_id,NULL AS minutes,0 AS version)"
		if hasEffort {
			effort = "decoy_effort"
		}
		if id != "" {
			rows, err := tx.QueryContext(ctx, `SELECT h.event_id,coalesce(m.minutes,0),coalesce(m.version,0),h.disposition FROM decoy_hits h JOIN decoys d ON d.id=h.decoy_id AND d.version=h.generation LEFT JOIN `+effort+` m ON m.event_id=h.event_id WHERE h.decoy_id=? AND h.created>=? AND h.created<? AND h.disposition IN ('malicious','benign') ORDER BY h.created DESC LIMIT 200`, id, from, now)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var hit review
				if err := rows.Scan(&hit.Event, &hit.Minutes, &hit.Version, &hit.Disposition); err != nil {
					return err
				}
				reviews = append(reviews, hit)
			}
			return rows.Err()
		}
		// HTTP uses distinct sessions, agent uses explicit execution references.
		// Orphan hits are counted as missing, never as distinct tasks or proof.
		rows, err := tx.QueryContext(ctx, `WITH raw_hits AS (
   SELECT h.decoy_id,h.generation,h.created>=?3 AS recent,h.disposition,m.minutes,
   CASE WHEN d.transport='http' THEN e.session_id ELSE nullif(a.execution_ref,'') END AS task,
   (v.event_id IS NOT NULL OR length(coalesce(a.evidence,''))>0) AS retained,
   EXISTS(SELECT 1 FROM investigation_cases c WHERE c.anchor_event=h.event_id) AS anchored
   FROM decoy_hits h JOIN decoys d ON d.id=h.decoy_id AND d.version=h.generation
   LEFT JOIN events e ON d.transport='http' AND e.id=h.event_id
   LEFT JOIN agent_events a ON d.transport='agent' AND a.id=h.event_id AND a.node_id=d.node_id
   LEFT JOIN event_evidence v ON v.event_id=e.id AND v.node_id=d.node_id
   LEFT JOIN `+effort+` m ON h.event_id=m.event_id WHERE h.created>=?1 AND h.created<?2),
   hits AS (SELECT *,min(recent) FILTER (WHERE disposition='malicious' AND retained) OVER(PARTITION BY decoy_id,task) AS first_proved FROM raw_hits),
   coverage AS (
     SELECT v.node_id,'http' AS transport,count(DISTINCT CAST((e.created-?1)/3600 AS INTEGER)) AS hours
       FROM events e JOIN event_evidence v ON v.event_id=e.id JOIN sessions s ON s.id=e.session_id
       WHERE e.created>=?1 AND e.created<?2 AND s.transport='http' GROUP BY v.node_id
     UNION ALL
     SELECT node_id,'agent',count(DISTINCT CAST((created-?1)/3600 AS INTEGER))
       FROM agent_events WHERE created>=?1 AND created<?2 GROUP BY node_id)
   SELECT d.id,d.label,d.version,d.transport,d.status,max(d.updated,coalesce(p.updated,0))<=?1,coalesce(h.recent,0),coalesce(c.hours,0),
   count(h.decoy_id),count(DISTINCT h.task),
   count(DISTINCT CASE WHEN h.disposition='malicious' THEN h.task END),
   count(DISTINCT CASE WHEN h.disposition='benign' THEN h.task END),
   count(h.task)-count(DISTINCT h.task),count(h.decoy_id)-count(h.task),
   count(CASE WHEN h.disposition!='unknown' AND h.minutes IS NULL THEN 1 END),
   coalesce(sum(h.minutes),0),coalesce(sum(CASE WHEN h.disposition='benign' THEN h.minutes END),0),
   count(DISTINCT CASE WHEN h.disposition='malicious' AND h.retained AND h.first_proved=h.recent THEN h.task END),
   count(CASE WHEN h.disposition='malicious' AND h.retained AND h.anchored THEN 1 END)
   FROM decoys d LEFT JOIN hits h ON h.decoy_id=d.id LEFT JOIN decoy_publications p ON p.decoy_id=d.id
   LEFT JOIN coverage c ON c.node_id=d.node_id AND c.transport=d.transport
   GROUP BY d.id,h.recent ORDER BY d.created DESC,d.id`, from, now, mid)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var d decoyValue
			var a valueWindow
			var recent bool
			if err := rows.Scan(&d.ID, &d.Label, &d.Version, &d.Transport, &d.Status, &d.Complete, &recent, &d.ObservedHours, &a.Hits, &a.Tasks, &a.Confirmed, &a.Benign, &a.Repeats, &a.Missing, &a.EffortMissing, &a.Minutes, &a.BenignMinutes, &a.Evidence, &a.Cases); err != nil {
				return err
			}
			if len(items) == 0 || items[len(items)-1].ID != d.ID {
				items = append(items, d)
			}
			cur := &items[len(items)-1]
			if recent {
				cur.Current = a
			} else {
				cur.Previous = a
			}
		}
		return rows.Err()
	})
	if err != nil {
		s.storageError(w, err)
		return
	}
	for i := range items {
		d := &items[i]
		a, b := d.Current, d.Previous
		d.Complete = d.Complete && d.ObservedHours == days*48 && a.Missing+b.Missing == 0 && d.Status == "active" && (s.Config.RetentionDays == 0 || s.Config.RetentionDays >= days*2)
		d.Action = "observe"
		if d.Status != "active" {
			d.Action = "inactive"
		} else if d.Complete && a.Tasks >= 10 && b.Tasks >= 10 {
			switch {
			case a.Benign*2 > a.Tasks && a.Confirmed == 0 && b.Confirmed == 0:
				d.Action = "withdraw"
			case a.Evidence*b.Tasks < b.Evidence*a.Tasks && a.Repeats > a.Tasks:
				d.Action = "rotate"
			case a.BenignMinutes > 0 || a.EffortMissing > 0 || a.Confirmed+a.Benign < a.Tasks:
				d.Action = "review"
			}
		}
	}
	api.JSON(w, 200, map[string]any{"items": items, "reviews": reviews, "from": from, "mid": mid, "through": now})
}
