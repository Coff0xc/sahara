package store

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/Coff0xc/sahara/internal/model"
)

var overviewSignals = []string{
	"restore_offered", "restore_selected", "restore_previewed", "restore_write_attempt", "restore_mismatch",
	"job_offered", "job_listed", "job_revised", "job_changed", "job_stable", "job_miss",
	"job_retry", "job_stale", "job_matched", "job_denied", "handoff_ssh_offered",
	"handoff_ssh_joined", "handoff_mcp_offered", "handoff_mcp_joined", "handoff_review_complete",
}

const capacitySchema = `
CREATE TABLE IF NOT EXISTS center_counts (
 kind TEXT NOT NULL, name TEXT NOT NULL, total INTEGER NOT NULL,
 PRIMARY KEY(kind,name)
) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS center_event_hours (
 hour INTEGER PRIMARY KEY, total INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS center_overview_signals (name TEXT PRIMARY KEY) WITHOUT ROWID;
`

// Historical databases have already normalized their source columns at this
// point. Backfill and trigger installation share the schema version transaction.
func migrateCapacity(ctx context.Context, tx *sql.Tx) error {
	if _, err := tx.ExecContext(ctx, capacitySchema+"CREATE INDEX IF NOT EXISTS events_workflow_candidates ON events(session_id,id) WHERE "+workflowEvidenceCandidates+";"+workflowObjectIndexes); err != nil {
		return err
	}
	if err := migrateSensorCounts(ctx, tx); err != nil {
		return err
	}
	var initialized bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM center_counts WHERE kind='total' AND name='events')").Scan(&initialized); err != nil || initialized {
		return err
	}
	for _, signal := range overviewSignals {
		if _, err := tx.ExecContext(ctx, "INSERT INTO center_overview_signals VALUES(?)", signal); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `
INSERT INTO center_counts VALUES
 ('total','sessions',(SELECT COUNT(*) FROM sessions)),
 ('total','interactions',(SELECT COALESCE(SUM(steps),0) FROM sessions)),
 ('total','planted',(SELECT COUNT(*) FROM sessions WHERE instr(signals,'planted_credential'))),
 ('total','events',(SELECT COUNT(*) FROM events)),
 ('total','credential_uses',(SELECT COUNT(*) FROM events WHERE COALESCE(credential_id,'')<>'')),
 ('total','alerts_open',(SELECT COUNT(*) FROM alerts WHERE status='open')),
 ('total','agent_events',(SELECT COUNT(*) FROM agent_events)),
 ('total','risk_assessed',(SELECT COUNT(*) FROM event_risk));
INSERT INTO center_counts
 SELECT 'classification',classification,COUNT(*) FROM sessions GROUP BY classification
 UNION ALL SELECT 'state',state,COUNT(*) FROM sessions GROUP BY state
 UNION ALL SELECT 'protocol',transport,COUNT(*) FROM sessions GROUP BY transport
 UNION ALL SELECT 'signal',name,(SELECT COUNT(*) FROM sessions s WHERE instr(s.signals,'"'||name||'"'))
 FROM center_overview_signals;
INSERT INTO center_event_hours
 SELECT CAST(created/3600 AS INTEGER)*3600,COUNT(*) FROM events GROUP BY 1;
`); err != nil {
		return err
	}
	for _, trigger := range capacityTriggers() {
		if _, err := tx.ExecContext(ctx, trigger); err != nil {
			return err
		}
	}
	return nil
}

// The overview used to count every retained session for each registered
// node on every scrape. Maintain the same sensor membership on the writer.
func migrateSensorCounts(ctx context.Context, tx *sql.Tx) error {
	var installed bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE type='trigger' AND name='center_sensor_insert')").Scan(&installed); err != nil || installed {
		return err
	}
	const add = `INSERT INTO center_counts VALUES('sensor', NEW.sensor_id,1)
 ON CONFLICT(kind,name) DO UPDATE SET total=total+1;`
	const remove = `UPDATE center_counts SET total=total-1 WHERE kind='sensor' AND name=OLD.sensor_id;
 DELETE FROM center_counts WHERE kind='sensor' AND name=OLD.sensor_id AND total=0;`
	_, err := tx.ExecContext(ctx, `INSERT INTO center_counts SELECT 'sensor',sensor_id,COUNT(*) FROM sessions GROUP BY sensor_id;
 CREATE TRIGGER center_sensor_insert AFTER INSERT ON sessions BEGIN `+add+` END;
 CREATE TRIGGER center_sensor_delete AFTER DELETE ON sessions BEGIN `+remove+` END;
 CREATE TRIGGER center_sensor_change AFTER UPDATE OF sensor_id ON sessions
 WHEN OLD.sensor_id IS NOT NEW.sensor_id BEGIN `+remove+add+` END;`)
	return err
}

func capacityTriggers() []string {
	var triggers []string
	add := func(name, event, table, body string) {
		triggers = append(triggers, fmt.Sprintf("CREATE TRIGGER center_%s AFTER %s ON %s BEGIN %s END", name, event, table, body))
	}
	totals := func(name, delta string) string {
		return "UPDATE center_counts SET total=total+(" + delta + ") WHERE kind='total' AND name='" + name + "';"
	}
	group := func(kind, key string, delta int) string {
		if delta == -1 {
			match := " WHERE kind='" + kind + "' AND name=" + key
			return "UPDATE center_counts SET total=total-1" + match + "; DELETE FROM center_counts" + match + " AND total=0;"
		}
		return fmt.Sprintf("INSERT INTO center_counts VALUES('%s',%s,1) ON CONFLICT(kind,name) DO UPDATE SET total=total+1;", kind, key)
	}
	marker := func(alias string) string {
		return "CAST(instr(" + alias + ".signals,'planted_credential')>0 AS INTEGER)"
	}
	signals := func(alias, delta string) string {
		return "UPDATE center_counts SET total=total+(" + delta + ") WHERE kind='signal' AND instr(" + alias + `.signals,'"'||name||'"');`
	}
	groups := []struct{ kind, column string }{{"classification", "classification"}, {"state", "state"}, {"protocol", "transport"}}
	hour := func(key string, delta int) string {
		bucket := "CAST(" + key + "/3600 AS INTEGER)*3600"
		if delta == -1 {
			return "UPDATE center_event_hours SET total=total-1 WHERE hour=" + bucket +
				"; DELETE FROM center_event_hours WHERE hour=" + bucket + " AND total=0;"
		}
		return "INSERT INTO center_event_hours VALUES(" + bucket + ",1) ON CONFLICT(hour) DO UPDATE SET total=total+1;"
	}
	for _, op := range []struct {
		event, name, alias, delta string
		change                    int
	}{{"INSERT", "insert", "NEW", "1", 1}, {"DELETE", "delete", "OLD", "-1", -1}} {
		steps, seen, credential, status := op.alias+".steps", op.alias+".created", op.alias+".credential_id", op.alias+".status"
		body := totals("sessions", op.delta) + totals("interactions", op.delta+"*"+steps) +
			totals("planted", op.delta+"*"+marker(op.alias)) + signals(op.alias, op.delta)
		for _, g := range groups {
			body += group(g.kind, op.alias+"."+g.column, op.change)
		}
		add("sessions_"+op.name, op.event, "sessions", body)
		add("events_"+op.name, op.event, "events", totals("events", op.delta)+
			totals("credential_uses", op.delta+"*(COALESCE("+credential+",'')<>'')")+hour(seen, op.change))
		add("alerts_"+op.name, op.event, "alerts", totals("alerts_open", op.delta+"*("+status+"='open')"))
		add("agent_events_"+op.name, op.event, "agent_events", totals("agent_events", op.delta))
		add("event_risk_"+op.name, op.event, "event_risk", totals("risk_assessed", op.delta))
	}
	// These declarations keep non-counted updates (for example, reply receipts)
	// on the ordinary write path without firing count triggers.
	add("sessions_steps", "UPDATE OF steps", "sessions", totals("interactions", "NEW.steps-OLD.steps"))
	for _, g := range groups {
		triggers = append(triggers, fmt.Sprintf(
			"CREATE TRIGGER center_sessions_%s AFTER UPDATE OF %s ON sessions WHEN OLD.%s IS NOT NEW.%s BEGIN %s END",
			g.kind, g.column, g.column, g.column, group(g.kind, "OLD."+g.column, -1)+group(g.kind, "NEW."+g.column, 1)))
	}
	triggers = append(triggers, "CREATE TRIGGER center_sessions_signals AFTER UPDATE OF signals ON sessions WHEN OLD.signals IS NOT NEW.signals BEGIN "+
		totals("planted", marker("NEW")+"-"+marker("OLD"))+signals("OLD", "-1")+signals("NEW", "1")+" END")
	add("events_created", "UPDATE OF created", "events", hour("OLD.created", -1)+hour("NEW.created", 1))
	add("events_credential", "UPDATE OF credential_id", "events", totals("credential_uses", "(COALESCE(NEW.credential_id,'')<>'')-(COALESCE(OLD.credential_id,'')<>'')"))
	add("alerts_status", "UPDATE OF status", "alerts", totals("alerts_open", "(NEW.status='open')-(OLD.status='open')"))
	return triggers
}

type CenterUsage struct {
	Sessions, Interactions, Events, AgentEvents, Assessed, CallsToday, RecentEvents int
}

func (value *Store) CenterUsage(ctx context.Context, now time.Time) (CenterUsage, error) {
	var out CenterUsage
	err := value.DB.QueryRowContext(ctx, `
 SELECT
 COALESCE(MAX(total) FILTER (WHERE name='sessions'),0),
 COALESCE(MAX(total) FILTER (WHERE name='interactions'),0),
 COALESCE(MAX(total) FILTER (WHERE name='events'),0),
 COALESCE(MAX(total) FILTER (WHERE name='agent_events'),0),
 COALESCE(MAX(total) FILTER (WHERE name='risk_assessed'),0),
 (SELECT COALESCE(SUM(calls),0) FROM budget WHERE day=?1),
 (SELECT COUNT(*) FROM events WHERE created>?2 AND created<=?3)
 FROM center_counts WHERE kind='total'`, now.UTC().Format("2006-01-02"), model.Epoch(now.Add(-5*time.Minute)), model.Epoch(now)).
		Scan(&out.Sessions, &out.Interactions, &out.Events, &out.AgentEvents, &out.Assessed, &out.CallsToday, &out.RecentEvents)
	return out, err
}

func dashboardCounts(ctx context.Context, tx *sql.Tx, now float64) (map[string]int, map[string]map[string]int, error) {
	counters := map[string]int{}
	groups := map[string]map[string]int{
		"classification": {"unknown": 0, "automation": 0, "suspected_agent": 0},
		"state":          {}, "protocol": {},
	}
	var active int
	if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM sessions WHERE last_seen>?", now-900).Scan(&active); err != nil {
		return nil, nil, err
	}
	counters["active"] = active
	rows, err := tx.QueryContext(ctx, "SELECT kind,name,total FROM center_counts WHERE kind<>'sensor'")
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var kind, name string
		var count int
		if err := rows.Scan(&kind, &name, &count); err != nil {
			return nil, nil, err
		}
		switch kind {
		case "total", "signal":
			counters[name] = count
		default:
			if group := groups[kind]; group != nil {
				group[name] = count
			}
		}
	}
	counters["suspected"] = groups["classification"]["suspected_agent"]
	return counters, groups, rows.Err()
}

func dashboardTimeline(ctx context.Context, tx *sql.Tx, cutoff float64) ([]map[string]any, error) {
	// The boundary hour needs an exact range scan. All subsequent hours are
	// complete, including events that arrive out of collection order.
	hour := int64(cutoff/3600) * 3600
	rows, err := tx.QueryContext(ctx, `
 SELECT ?1 AS hour,COUNT(*) AS total FROM events WHERE created>?2 AND created<?1+3600 HAVING total>0
 UNION ALL SELECT hour,total FROM center_event_hours WHERE hour>?1 ORDER BY hour`, hour, cutoff)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	timeline := []map[string]any{}
	for rows.Next() {
		var hour int64
		var count int
		if err := rows.Scan(&hour, &count); err != nil {
			return nil, err
		}
		timeline = append(timeline, map[string]any{"hour": hour, "count": count})
	}
	return timeline, rows.Err()
}
