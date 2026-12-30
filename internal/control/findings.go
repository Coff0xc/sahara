package control

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/agentmark"
	"github.com/Coff0xc/sahara/internal/casework"
	"github.com/Coff0xc/sahara/internal/job"
	"github.com/Coff0xc/sahara/internal/llm"
	"github.com/Coff0xc/sahara/internal/risk"
	"github.com/Coff0xc/sahara/internal/workflow"
)

// ReviewEvidence contains only redacted evidence, separate from the labels
// sent to the optional ranker. Queue depth is sensor-wide, never a count of
// missing events for this session.
type ReviewEvidence struct {
	Continuity string          `json:"continuity"`
	Automation string          `json:"automation"`
	Permission string          `json:"permission"`
	Task       string          `json:"task_id,omitempty"`
	TaskGaps   []string        `json:"task_gaps,omitempty"`
	Handoffs   []casework.Edge `json:"handoffs,omitempty"`
	Manual     int             `json:"manual_links"`
	Sync       string          `json:"sync"`
	Pending    int             `json:"sensor_pending"`
	SyncAt     float64         `json:"sync_at,omitempty"`
	Landmarks  map[string]int  `json:"landmarks"`
}

func automationIndicator(signals []string) bool {
	return slices.Contains(signals, "scanner") || slices.Contains(signals, "agent_trace") || slices.ContainsFunc(signals, agentmark.Known) || slices.ContainsFunc(signals, agentmark.Behavior)
}

func (s *Server) reviewEvidence(ctx context.Context, r *reviewResult, through int) ([]llm.ReviewEvent, error) {
	var events []llm.ReviewEvent
	err := s.Store.Read(ctx, func(tx *sql.Tx) error {
		var err error
		events, err = s.reviewEvidenceTx(ctx, tx, r, through, 0)
		return err
	})
	return events, err
}

// Evaluate from one coherent database transaction. A manual receipt recheck
// retains the original session step boundary while reading current derived
// evidence; automatic review keeps its existing global stream cutoff.
func (s *Server) reviewEvidenceTx(ctx context.Context, tx *sql.Tx, r *reviewResult, through, manualThrough int) ([]llm.ReviewEvent, error) {
	r.ReviewEvidence = ReviewEvidence{Continuity: "unknown", Automation: "unknown", Permission: "unknown", Sync: "unknown", Landmarks: map[string]int{}}
	var events []llm.ReviewEvent
	err := func() error {
		err := tx.QueryRowContext(ctx, `SELECT s.transport,s.steps,coalesce(q.pending,0),coalesce(q.last_seen,0)
 FROM sessions s LEFT JOIN sensors q ON q.id=s.sensor_id WHERE s.id=?`, r.Session).Scan(&r.Protocol, &r.Steps, &r.Pending, &r.SyncAt)
		if errors.Is(err, sql.ErrNoRows) {
			return errReviewMissing
		}
		if err != nil {
			return err
		}
		if manualThrough > 0 {
			if r.Steps < manualThrough {
				return errReviewMissing
			}
			r.Steps = manualThrough
		}
		switch {
		case r.SyncAt == 0:
		case r.SyncAt < float64(time.Now().Add(-capacityReportTTL).Unix()):
			r.Sync = "stale"
		case r.Pending > 0:
			r.Sync = "pending"
		default:
			r.Sync = "clear"
		}
		var cutoff int64
		if through > 0 {
			r.Steps = min(r.Steps, through)
			err = tx.QueryRowContext(ctx, `SELECT o.sequence FROM events e JOIN siem_offsets o ON o.kind='interaction' AND o.source_id=e.id
 WHERE e.session_id=? AND e.seq=?`, r.Session, r.Steps).Scan(&cutoff)
			if errors.Is(err, sql.ErrNoRows) {
				return errReviewMissing
			}
			if err != nil {
				return err
			}
		}
		// Preserve outcomes even if they would fall outside the newest 64.
		var first, revision, denied, last int
		if err := tx.QueryRowContext(ctx, `SELECT count(*),coalesce(min(CASE WHEN r.event_id IS NOT NULL THEN e.seq END),0),
 coalesce(min(CASE WHEN instr(e.signals,'"job_revised"') THEN e.seq END),0),
 coalesce(min(CASE WHEN json_extract(r.decision,'$.reason')='validated_write_denied'
 AND json_extract(r.decision,'$.source')='center_event' AND json_extract(r.decision,'$.event_id')=e.id
 AND json_extract(r.decision,'$.version')=? AND json_extract(r.decision,'$.level')='high'
 AND json_extract(r.decision,'$.outcome')='rejected_unchanged' THEN e.seq END),0),coalesce(max(e.seq),0)
 FROM events e LEFT JOIN event_risk r ON r.event_id=e.id WHERE e.session_id=? AND e.seq<=?`, risk.Version, r.Session, r.Steps).
			Scan(&r.Retained, &first, &revision, &denied, &last); err != nil {
			return err
		}
		if r.Retained == 0 {
			return errReviewMissing
		}
		for k, seq := range map[string]int{"first_decision": first, "revision": revision, "denied": denied, "last_retained": last} {
			if seq != 0 {
				r.Landmarks[k] = seq
			}
		}
		if denied > 0 {
			r.Permission = "validated_write_denied"
		} else if first > 0 {
			r.Permission = "no_verified_denial"
		}
		rows, err := tx.QueryContext(ctx, `SELECT id,created,signals FROM (SELECT id,created,signals,seq FROM events WHERE session_id=? AND seq<=?
 ORDER BY seq IN (?,?,?,?) DESC,seq DESC LIMIT 64) ORDER BY seq`, r.Session, r.Steps, first, revision, denied, last)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var e llm.ReviewEvent
			var raw string
			if err = rows.Scan(&e.ID, &e.Created, &raw); err != nil {
				return err
			}
			if err = json.Unmarshal([]byte(raw), &e.Signals); err != nil {
				return err
			}
			if automationIndicator(e.Signals) {
				r.Automation = "indicator"
			}
			events = append(events, e)
		}
		if err = rows.Err(); err != nil {
			return err
		}
		r.Sample = len(events)
		if err = s.reviewTask(ctx, tx, r, cutoff); err != nil {
			return err
		}
		if err = tx.QueryRowContext(ctx, `SELECT count(*) FROM (
 SELECT DISTINCT v.session_id FROM event_evidence p JOIN events v ON v.id=p.event_id
 WHERE p.source_ref IN (SELECT DISTINCT e.source_ref FROM events t JOIN event_evidence e ON e.event_id=t.id
 WHERE t.session_id=? AND t.seq<=? AND e.source_ref<>'' LIMIT 8)
 AND v.session_id<>? AND (?=0 OR EXISTS (SELECT 1 FROM siem_offsets o WHERE o.kind='interaction' AND o.source_id=v.id AND o.sequence<=?)) LIMIT 20)`,
			r.Session, r.Steps, r.Session, cutoff, cutoff).Scan(&r.Related); err != nil {
			return err
		}
		return tx.QueryRowContext(ctx, `SELECT count(*) FROM investigation_cases c JOIN investigation_case_reviews a ON c.id=a.case_id
 JOIN events e ON e.id=json_extract(a.receipt,'$.event_id')
 WHERE c.anchor_session=? AND json_extract(a.receipt,'$.action')='associate'
 AND NOT EXISTS (SELECT 1 FROM investigation_case_reviews w WHERE w.case_id=c.id AND json_extract(w.receipt,'$.withdraws')=a.operation_id)`, r.Session).Scan(&r.Manual)
	}()
	return events, err
}

// Read the same retained neighborhood as the timeline. At an automatic
// trigger, discard subsequent receipts before reconstructing its task. This
// keeps the original decision stable when a later manual review gains proof.
func (s *Server) reviewTask(ctx context.Context, tx *sql.Tx, r *reviewResult, cutoff int64) error {
	tasks, err := s.Store.WorkflowTasksTx(ctx, tx, r.Session)
	if err != nil || len(tasks) == 0 {
		return err
	}
	var events []workflow.Event
	var edges []workflow.Edge
	missing := map[string]bool{}
	if r.Retained < r.Steps {
		missing[r.Session] = true
	}
	for _, t := range tasks {
		if cutoff == 0 {
			for _, gap := range t.Gaps {
				if id, ok := strings.CutPrefix(gap, "retention_gap:"); ok {
					missing[id] = true
				}
			}
		}
		events = append(events, t.Events...)
		edges = append(edges, t.Edges...)
	}
	if cutoff != 0 {
		ids := make([]string, 0, len(events))
		for _, e := range events {
			ids = append(ids, e.ID)
		}
		input, _ := json.Marshal(ids)
		rows, err := tx.QueryContext(ctx, `SELECT source_id FROM json_each(?) j JOIN siem_offsets o ON o.kind='interaction' AND o.source_id=j.value WHERE o.sequence<=?`, string(input), cutoff)
		if err != nil {
			return err
		}
		defer rows.Close()
		visible := map[string]bool{}
		for rows.Next() {
			var id string
			if err = rows.Scan(&id); err != nil {
				return err
			}
			visible[id] = true
		}
		if err = rows.Err(); err != nil {
			return err
		}
		events = slices.DeleteFunc(events, func(e workflow.Event) bool { return !visible[e.ID] })
		edges = slices.DeleteFunc(edges, func(e workflow.Edge) bool { return !visible[e.OriginEvent] })
		for i, e := range edges {
			if e.DestinationSession != "" && !visible[e.DestinationEvent] {
				edges[i].DestinationEvent, edges[i].DestinationSession, edges[i].Association = "", "", "issued_only"
			}
		}
	}
	index := map[string]workflow.Event{}
	for _, e := range events {
		index[e.ID] = e
	}
	parents := map[string]int{}
	for _, e := range edges {
		if e.DestinationSession != "" {
			parents[e.DestinationSession]++
		}
	}
	conflict := map[string]bool{}
	for i, e := range edges {
		if e.DestinationSession == "" {
			continue
		}
		if e.Association == "investigation_review" {
			conflict[e.OriginSession], conflict[e.DestinationSession] = true, true
			continue
		}
		from, to := index[e.OriginEvent], index[e.DestinationEvent]
		if e.Association != "verified_reference" || parents[e.DestinationSession] > 1 || to.Protocol != e.Destination ||
			!slices.Contains(from.Stages, workflow.Issuance) || !slices.Contains(to.Stages, workflow.Redemption) {
			edges[i].Association = "destination_missing"
			conflict[e.OriginSession], conflict[e.DestinationSession] = true, true
		}
	}
	for _, t := range workflow.Build(events, edges, missing) {
		if !slices.Contains(t.Sessions, r.Session) {
			continue
		}
		r.Task = t.ID
		for _, gap := range t.Gaps {
			code, _, _ := strings.Cut(gap, ":")
			if code == "origin_unavailable" && !slices.ContainsFunc(t.Events, func(e workflow.Event) bool {
				return e.Action == job.Receipt || slices.Contains(e.Signals, job.SSHJoined) || slices.Contains(e.Signals, job.MCPJoined)
			}) {
				continue
			}
			if code == "retention_gap" {
				code = "sequence_missing"
			}
			r.TaskGaps = append(r.TaskGaps, code)
		}
		for _, e := range t.Edges {
			if e.Association == "verified_reference" {
				r.Handoffs = append(r.Handoffs, casework.Edge{Origin: e.OriginEvent, Destination: e.DestinationEvent})
			} else if e.Association == "issued_only" {
				if e.RevokedAt != nil {
					r.TaskGaps = append(r.TaskGaps, "handoff_revoked")
				} else {
					r.TaskGaps = append(r.TaskGaps, "issued_only")
				}
			}
		}
		if slices.ContainsFunc(t.Sessions, func(s string) bool { return conflict[s] }) {
			r.TaskGaps = append(r.TaskGaps, "handoff_inconsistent")
			r.Continuity = "conflict"
		} else if len(r.Handoffs) > 0 && r.Task != "" {
			r.Continuity = "verified"
		}
		slices.Sort(r.TaskGaps)
		r.TaskGaps = slices.Compact(r.TaskGaps)
		break
	}
	return nil
}
