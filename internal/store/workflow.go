package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"

	"github.com/Coff0xc/sahara/internal/job"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/workflow"
)

const workflowReach = `WITH RECURSIVE
connections(origin,destination) AS (
 SELECT source.session_id, target.session_id FROM workflow_handoffs h
 JOIN events source ON source.id=h.origin_event JOIN events target ON target.id=h.redeemed_event
), neighborhood(id) AS (
 SELECT value FROM json_each(NULLIF(?1,''))
 UNION SELECT CASE WHEN origin=n.id THEN destination ELSE origin END
 FROM connections JOIN neighborhood n ON origin=n.id OR destination=n.id
) `

// Keep this exact predicate shared with the partial index. It selects a
// superset of workflow evidence before checking scanner/trace session context.
const workflowTargetCandidates = "target IN ('" + job.Open + "','" + job.List + "','" +
	job.Preview + "','" + job.Submit + "','" + job.Receipt + "')"

const workflowEvidenceCandidates = workflowTargetCandidates + `
 OR instr(signals,'"workflow_entry_display"') OR instr(signals,'"workflow_entry_not_sampled"')
 OR instr(signals,'"scanner"') OR instr(signals,'"agent_trace"')`

func WorkflowTasksTx(ctx context.Context, tx *sql.Tx, session string) ([]workflow.Task, error) {
	if session == "" {
		return workflowTasks(ctx, tx, "")
	}
	encoded, err := json.Marshal([]string{session})
	if err != nil {
		return nil, err
	}
	return workflowTasks(ctx, tx, string(encoded))
}

func workflowTasks(ctx context.Context, tx *sql.Tx, session string) ([]workflow.Task, error) {
	rows, err := tx.QueryContext(ctx, workflowReach+`
 SELECT e.id,e.session_id,s.transport,e.seq,e.created,e.target,e.signals,e.response,
        s.steps,(SELECT count(*) FROM events r WHERE r.session_id=s.id),
        COALESCE((SELECT json_group_array(a.id) FROM alerts a WHERE a.session_id=s.id AND a.created=e.created),'[]'),
        s.sensor_id,COALESCE(v.node_id,''),COALESCE(r.decision,'')
 FROM events e JOIN sessions s ON s.id=e.session_id
 LEFT JOIN event_evidence v ON v.event_id=e.id LEFT JOIN event_risk r ON r.event_id=e.id
 WHERE e.id IN (
  SELECT id FROM events WHERE (`+workflowEvidenceCandidates+`)
   AND (?1='' OR session_id IN (SELECT id FROM neighborhood))
   AND ((`+workflowTargetCandidates+`) OR instr(signals,'"workflow_entry_display"') OR
    instr(signals,'"workflow_entry_not_sampled"') OR EXISTS (
     SELECT 1 FROM events w WHERE w.session_id=events.session_id AND w.target IN (?2,?3,?4,?5,?6)
    ))
 )
 ORDER BY e.created,e.session_id,e.seq`, session, job.Open, job.List, job.Preview, job.Submit, job.Receipt)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	events := []workflow.Event{}
	missing := map[string]bool{}
	for rows.Next() {
		event := workflow.Event{EvidenceSource: "event"}
		var signals, response, alerts, riskJSON string
		var steps, retained int
		if err := rows.Scan(&event.ID, &event.Session, &event.Protocol, &event.Sequence, &event.Received, &event.Action,
			&signals, &response, &steps, &retained, &alerts, &event.Sensor, &event.Node, &riskJSON); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(signals), &event.Signals); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(alerts), &event.AlertIDs); err != nil {
			return nil, err
		}
		if event.Action == job.Receipt {
			event.Protocol = "mcp"
		} else if !job.Target(event.Action) {
			event.EvidenceSource = "behavior_marker"
		}
		risk, err := DecodeRisk(riskJSON)
		if err != nil {
			return nil, err
		}
		if risk != nil {
			event.RiskLevel, event.RiskVersion = risk.Level, risk.Version
		}
		var reply model.Reply
		if json.Unmarshal([]byte(response), &reply) == nil {
			event.Failure = workflowFailure(reply)
			event.ScenarioVersion = reply.ScenarioVersion
			if object, found := job.ReadObject(reply.Body); found && object.Business != nil {
				event.Business = &workflow.BusinessFact{Revision: object.Revision, View: *object.Business}
			}
			if event.ScenarioVersion == "" && (job.Target(event.Action) || event.Action == job.Receipt) {
				event.ScenarioVersion = "job-v1"
			}
		}
		switch {
		case slices.Contains(event.Signals, "handoff_revoked"):
			event.Failure = "handoff_revoked"
		case slices.Contains(event.Signals, "handoff_expired"):
			event.Failure = "handoff_expired"
		case slices.Contains(event.Signals, job.EntryDisplay):
			event.Action, event.EvidenceSource = "entry_display", "probe_entry"
		case slices.Contains(event.Signals, job.EntryUnsampled):
			event.Action, event.EvidenceSource, event.Failure = "entry_attempt", "probe_entry", "not_sampled"
		}
		missing[event.Session] = steps > retained
		events = append(events, event)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	closed, err := tx.QueryContext(ctx, workflowReach+`
 SELECT l.id,s.id,l.created,json_extract(l.metadata,'$.reason'),c.sensor_id,c.node_id
 FROM ssh_lifecycle l JOIN ssh_connections c ON c.id=l.connection_id
 JOIN sessions s ON s.sensor_id=c.sensor_id AND s.session_key=c.session_key
 WHERE l.stage='closed' AND (?1='' OR s.id IN (SELECT id FROM neighborhood))
 ORDER BY l.created,l.id`, session)
	if err != nil {
		return nil, err
	}
	defer closed.Close()
	for closed.Next() {
		event := workflow.Event{Protocol: "ssh", Action: "connection_closed", EvidenceSource: "ssh_lifecycle"}
		var reason string
		if err := closed.Scan(&event.ID, &event.Session, &event.Received, &reason, &event.Sensor, &event.Node); err != nil {
			return nil, err
		}
		if _, ok := missing[event.Session]; !ok {
			continue
		}
		switch reason {
		case "idle_timeout", "lifetime_timeout":
			event.Failure = "timeout"
		case "user_exit":
			event.Action, event.Failure = "stop", "user_stopped"
		case "capture_failed", "server_shutdown", "transport_closed":
			event.Failure = "service_unavailable"
		}
		events = append(events, event)
	}
	if err := closed.Err(); err != nil {
		return nil, err
	}
	if err := closed.Close(); err != nil {
		return nil, err
	}
	links, err := tx.QueryContext(ctx, workflowReach+`
 SELECT h.origin_event,h.redeemed_event,source.session_id,COALESCE(target.session_id,''),
        h.destination,h.policy_scope,h.expires_at,r.revoked_at
 FROM workflow_handoffs h JOIN events source ON source.id=h.origin_event
 LEFT JOIN events target ON target.id=h.redeemed_event
 LEFT JOIN workflow_handoff_revocations r USING(origin_event)
 WHERE ?1='' OR source.session_id IN (SELECT id FROM neighborhood)
 ORDER BY source.created,source.id`, session)
	if err != nil {
		return nil, err
	}
	defer links.Close()
	edges := []workflow.Edge{}
	for links.Next() {
		var edge workflow.Edge
		if err := links.Scan(&edge.OriginEvent, &edge.DestinationEvent, &edge.OriginSession, &edge.DestinationSession,
			&edge.Destination, &edge.PolicyWindow, &edge.Expires, &edge.RevokedAt); err != nil {
			return nil, err
		}
		edge.Association = "verified_reference"
		if edge.DestinationSession == "" {
			if edge.DestinationEvent == "" {
				edge.Association = "issued_only"
			} else {
				edge.Association = "destination_missing"
			}
		}
		edges = append(edges, edge)
	}
	if err := links.Err(); err != nil {
		return nil, err
	}
	return workflow.Build(events, edges, missing), nil
}

func workflowFailure(reply model.Reply) string {
	if reply.Status == 503 {
		return "service_unavailable"
	}
	var body struct {
		Error              string `json:"error"`
		HandoffUnavailable bool   `json:"handoff_unavailable"`
		HandoffFailure     string `json:"handoff_failure"`
	}
	_ = json.Unmarshal([]byte(reply.Body), &body)
	switch body.Error {
	case "policy_changed", "window_expired", "business_revision_changed", "business_object_unavailable", job.BusinessPermissionUnavailable, job.BusinessSnapshotUnavailable, "review_reference_unavailable", "not_sampled", "scenario_changed", "scenario_not_loaded":
		return body.Error
	}
	if body.HandoffUnavailable {
		switch body.HandoffFailure {
		case "capability_missing", "service_unavailable", "object_unavailable", job.BusinessSnapshotUnavailable, job.ReviewPermissionUnavailable:
			return body.HandoffFailure
		default:
			return "downstream_unavailable"
		}
	}
	if reply.Status == 404 {
		return "eligibility_unknown"
	}
	return ""
}

func (value *Store) WorkflowSummary(ctx context.Context) (workflow.Summary, error) {
	tx, err := value.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return workflow.Summary{}, err
	}
	defer tx.Rollback()
	tasks, err := WorkflowTasksTx(ctx, tx, "")
	if err != nil {
		return workflow.Summary{}, err
	}
	return workflow.Summarize(tasks), tx.Commit()
}
