package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"

	"github.com/Coff0xc/sahara/internal/job"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/workflow"
)

// Walk from the selected sessions in both directions using the session,
// origin and redemption indexes. UNION visits each session once, including
// historical data with cycles. Missing endpoints are not graph edges.
const workflowReach = `WITH RECURSIVE neighborhood(id) AS (
 SELECT value FROM json_each(?1)
 UNION
 SELECT destination.session_id FROM neighborhood n
 JOIN events source ON source.session_id=n.id
 JOIN workflow_handoffs h ON h.origin_event=source.id
 JOIN events destination ON destination.id=h.redeemed_event
 UNION
 SELECT source.session_id FROM neighborhood n
 JOIN events destination ON destination.session_id=n.id
 JOIN workflow_handoffs h ON h.redeemed_event=destination.id
 JOIN events source ON source.id=h.origin_event
)
SELECT json_group_array(id) FROM neighborhood`

// Keep this exact predicate shared with the partial index. It selects a
// superset of workflow evidence before checking scanner/trace session context.
const workflowTargetCandidates = "target IN ('" + job.Open + "','" + job.List + "','" +
	job.Preview + "','" + job.Submit + "','" + job.Receipt + "')"

const workflowEvidenceCandidates = workflowTargetCandidates + `
 OR instr(signals,'"workflow_entry_display"') OR instr(signals,'"workflow_entry_not_sampled"')
 OR instr(signals,'"scanner"') OR instr(signals,'"agent_trace"')`

func WorkflowTasksTx(ctx context.Context, tx *sql.Tx, session string) ([]workflow.Task, error) {
	return workflowTasksForSession(ctx, tx, session, nil)
}

// WorkflowTasksTx is the authoritative production read. The standalone
// interpreter above remains available for previously exported local data;
// current decisions additionally consult authenticated investigation state.
func (s *Store) WorkflowTasksTx(ctx context.Context, tx *sql.Tx, session string) ([]workflow.Task, error) {
	return workflowTasksForSession(ctx, tx, session, s)
}

func workflowTasksForSession(ctx context.Context, tx *sql.Tx, session string, authority *Store) ([]workflow.Task, error) {
	if session == "" {
		return workflowTasks(ctx, tx, "", true, authority)
	}
	encoded, err := json.Marshal([]string{session})
	if err != nil {
		return nil, err
	}
	return workflowTasks(ctx, tx, string(encoded), true, authority)
}

func workflowTasks(ctx context.Context, tx *sql.Tx, session string, detail bool, authority *Store) ([]workflow.Task, error) {
	data, err := readWorkflowRows(ctx, tx, session, detail, false, authority)
	if err != nil {
		return nil, err
	}
	return workflow.Build(data.events, data.edges, data.missing), nil
}

// These are temporary inputs to the shared graph interpreter. Only the
// requested investigation uses evidence detail. List reads do not join the
// sealed evidence table or retrieve response bodies.
type workflowRows struct {
	events  []workflow.Event
	edges   []workflow.Edge
	missing map[string]bool
}

const timelineReplyVersion = `CASE WHEN json_valid(e.response) THEN
 CASE COALESCE(json_type(e.response,'$.scenario_version'),'null')
 WHEN 'text' THEN json_extract(e.response,'$.scenario_version') WHEN 'null' THEN '' END END`

func readWorkflowRows(ctx context.Context, tx *sql.Tx, session string, detail, list bool, authority *Store) (*workflowRows, error) {
	// The result is ordered by creation time. Without the partial index
	// SQLite can prefer walking the complete chronological event index.
	from := "FROM events e INDEXED BY events_workflow_candidates"
	edgeFilter := ""
	var args []any
	if session != "" {
		var neighborhood string
		if err := tx.QueryRowContext(ctx, workflowReach, session).Scan(&neighborhood); err != nil {
			return nil, err
		}
		args = []any{neighborhood}
		from = "FROM json_each(?1) scope CROSS JOIN events e INDEXED BY events_workflow_candidates ON e.session_id=scope.value"
		edgeFilter = "WHERE source.session_id IN (SELECT value FROM json_each(?1))"
	}
	stepsColumn := "0"
	if detail || list {
		stepsColumn = "s.steps"
	}
	detailFields := `'',''`
	joins := ""
	replyColumn := "e.response"
	if list {
		replyColumn = timelineReplyVersion
		detailFields = `'',COALESCE(r.decision,'')`
		joins = " LEFT JOIN event_risk r ON r.event_id=e.id "
	} else if detail {
		detailFields = `COALESCE(v.node_id,''),COALESCE(r.decision,'')`
		joins = " LEFT JOIN event_evidence v ON v.event_id=e.id LEFT JOIN event_risk r ON r.event_id=e.id "
	}
	rows, err := tx.QueryContext(ctx, `SELECT e.id,e.session_id,s.transport,e.seq,e.created,e.target,e.signals,`+replyColumn+","+stepsColumn+`,
        COALESCE((SELECT json_group_array(a.id) FROM alerts a WHERE a.session_id=s.id AND a.created=e.created),'[]'),
        s.sensor_id,`+detailFields+" "+from+` JOIN sessions s ON s.id=e.session_id `+joins+`
 WHERE (`+qualifiedWorkflowPredicate(workflowEvidenceCandidates, "e.")+`)
 AND ((`+qualifiedWorkflowPredicate(workflowTargetCandidates, "e.")+`) OR instr(e.signals,'"workflow_entry_display"') OR
    instr(e.signals,'"workflow_entry_not_sampled"') OR EXISTS (
     SELECT 1 FROM events w WHERE w.session_id=e.session_id AND (`+qualifiedWorkflowPredicate(workflowTargetCandidates, "w.")+`)
 ))
 ORDER BY e.created,e.session_id,e.seq`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	events := []workflow.Event{}
	missing := map[string]bool{}
	var gapCandidates []string
	var event workflow.Event
	var signals, alerts, riskJSON string
	var response sql.NullString
	var steps int
	for rows.Next() {
		// Reuse the Scan destinations. Reset the entire event first so JSON
		// decoding cannot overwrite slices owned by an earlier row.
		event = workflow.Event{EvidenceSource: "event"}
		if err := rows.Scan(&event.ID, &event.Session, &event.Protocol, &event.Sequence, &event.Received, &event.Action,
			&signals, &response, &steps, &alerts, &event.Sensor, &event.Node, &riskJSON); err != nil {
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
		validReply := response.Valid
		if list {
			event.ScenarioVersion = response.String
		} else {
			var reply model.Reply
			validReply = json.Unmarshal([]byte(response.String), &reply) == nil
			if validReply {
				event.Failure = workflowFailure(reply)
				event.ScenarioVersion = reply.ScenarioVersion
				if object, found := job.ReadObject(reply.Body); found && object.Business != nil {
					event.Business = &workflow.BusinessFact{Revision: object.Revision, View: *object.Business}
				}
			}
		}
		if validReply && event.ScenarioVersion == "" && (job.Target(event.Action) || event.Action == job.Receipt) {
			event.ScenarioVersion = "job-v1"
		}
		switch {
		case slices.Contains(event.Signals, "handoff_revoked"):
			event.Failure = "handoff_revoked"
		case slices.Contains(event.Signals, "handoff_expired"):
			event.Failure = "handoff_expired"
		case slices.Contains(event.Signals, "handoff_already_redeemed"):
			event.Failure = "handoff_already_redeemed"
		case slices.Contains(event.Signals, job.EntryDisplay):
			event.Action, event.EvidenceSource = "entry_display", "probe_entry"
		case slices.Contains(event.Signals, job.EntryUnsampled):
			event.Action, event.EvidenceSource, event.Failure = "entry_attempt", "probe_entry", "not_sampled"
		}
		if _, seen := missing[event.Session]; !seen {
			missing[event.Session] = false
			if steps > 1 {
				gapCandidates = append(gapCandidates, event.Session)
			}
		}
		events = append(events, event)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if len(events) == 0 {
		return &workflowRows{}, nil
	}
	candidateSessions, err := json.Marshal(slices.Collect(maps.Keys(missing)))
	if err != nil {
		return nil, err
	}
	if len(gapCandidates) > 0 {
		// Each selected session has at least one retained candidate. Count all
		// its retained events once, including ordinary noncandidate events, in
		// the same transaction as the candidate and handoff reads.
		encoded, err := json.Marshal(gapCandidates)
		if err != nil {
			return nil, err
		}
		gaps, err := tx.QueryContext(ctx, `SELECT s.id FROM json_each(?) active
 CROSS JOIN sessions s ON s.id=active.value
 WHERE s.steps>(SELECT count(*) FROM events r WHERE r.session_id=s.id)`, string(encoded))
		if err != nil {
			return nil, err
		}
		defer gaps.Close()
		for gaps.Next() {
			var id string
			if err := gaps.Scan(&id); err != nil {
				return nil, err
			}
			missing[id] = true
		}
		if err := gaps.Err(); err != nil {
			return nil, err
		}
		if err := gaps.Close(); err != nil {
			return nil, err
		}
	}
	closed, err := tx.QueryContext(ctx, `SELECT l.id,s.id,l.created,json_extract(l.metadata,'$.reason'),c.sensor_id,c.node_id
 FROM json_each(?) active
 CROSS JOIN sessions s ON s.id=active.value
 CROSS JOIN ssh_connections c ON c.sensor_id=s.sensor_id AND c.session_key=s.session_key
 JOIN ssh_lifecycle l ON l.connection_id=c.id AND l.stage='closed'
 ORDER BY l.created,l.id`, string(candidateSessions))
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
	links, err := tx.QueryContext(ctx, `
 SELECT h.origin_event,h.redeemed_event,source.session_id,COALESCE(target.session_id,''),
        h.destination,h.policy_scope,h.expires_at,r.revoked_at,h.node_id
 FROM workflow_handoffs h JOIN events source ON source.id=h.origin_event
 LEFT JOIN events target ON target.id=h.redeemed_event
 LEFT JOIN workflow_handoff_revocations r USING(origin_event)
`+edgeFilter+" ORDER BY source.created,source.id", args...)
	if err != nil {
		return nil, err
	}
	defer links.Close()
	edges := []workflow.Edge{}
	var candidates []handoffInvestigationCandidate
	for links.Next() {
		var edge workflow.Edge
		var node string
		if err := links.Scan(&edge.OriginEvent, &edge.DestinationEvent, &edge.OriginSession, &edge.DestinationSession,
			&edge.Destination, &edge.PolicyWindow, &edge.Expires, &edge.RevokedAt, &node); err != nil {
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
		if authority != nil && edge.Association == "verified_reference" {
			candidates = append(candidates, handoffInvestigationCandidate{edge.OriginEvent, edge.DestinationEvent, node})
		}
	}
	if err := errors.Join(links.Err(), links.Close()); err != nil {
		return nil, err
	}
	if authority != nil && len(candidates) > 0 {
		supported, err := authority.currentHandoffSupport(ctx, tx, candidates)
		if err != nil {
			return nil, err
		}
		for i := range edges {
			edge := &edges[i]
			if edge.Association == "verified_reference" && !supported[edge.OriginEvent] {
				edge.Association = "investigation_review"
			}
		}
	}
	return &workflowRows{events: events, edges: edges, missing: missing}, nil
}

func qualifiedWorkflowPredicate(predicate, alias string) string {
	return strings.NewReplacer("target IN", alias+"target IN", "instr(signals,", "instr("+alias+"signals,").Replace(predicate)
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
