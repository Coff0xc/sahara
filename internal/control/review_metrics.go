package control

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strconv"

	"github.com/Coff0xc/sahara/internal/api"
	"github.com/Coff0xc/sahara/internal/llm"
	"github.com/Coff0xc/sahara/internal/store"
)

func (s *Server) initReviews(ctx context.Context) error {
	if err := s.managementStore().MigrateReviews(ctx); err != nil {
		return err
	}
	return s.reloadReviews(ctx)
}

func reviewSlot(w http.ResponseWriter, r *http.Request) (int, bool) {
	raw := r.URL.Query().Get("slot")
	if raw == "" {
		return 1, true
	}
	slot, err := strconv.Atoi(raw)
	if err != nil || slot < 1 || slot > 8 {
		api.Error(w, 422, "invalid_slot")
		return 0, false
	}
	return slot, true
}

type reviewSkip struct {
	Sequence int64  `json:"sequence"`
	Event    string `json:"event"`
	Version  int    `json:"version"`
	Reason   string `json:"reason"`
}
type reviewVote struct {
	Slot     int      `json:"slot"`
	Sequence int64    `json:"sequence"`
	Outcome  string   `json:"outcome"`
	Currency string   `json:"currency"`
	Cost     *float64 `json:"cost"`
	Seconds  int      `json:"seconds"`
}
type reviewStats struct {
	Checks      []advisoryDecision              `json:"advisory_checks"`
	Pending     int64                           `json:"pending"`
	Backlog     reviewBacklogRange              `json:"backlog"`
	Unavailable []store.ReviewUnavailableRecord `json:"unavailable"`
	Skips       []reviewSkip                    `json:"skips"`
	Feedback    map[int64]reviewVote            `json:"feedback"`
}

type reviewBacklogRange struct {
	From     int64 `json:"from_exclusive"`
	Through  int64 `json:"through_inclusive"`
	Retained int64 `json:"retained_offsets"`
}

func (s *Server) reviewBacklog(ctx context.Context, st reviewState) (reviewBacklogRange, error) {
	result := reviewBacklogRange{From: st.Cursor}
	err := s.Store.DB.QueryRowContext(ctx, `SELECT coalesce((SELECT seq FROM sqlite_sequence WHERE name='siem_offsets'),0),
 (SELECT count(*) FROM (SELECT 1 FROM siem_offsets WHERE sequence>? LIMIT 10001))`, st.Cursor).Scan(&result.Through, &result.Retained)
	return result, err
}

func (s *Server) reviewStats(ctx context.Context, st reviewState) (reviewStats, error) {
	out := reviewStats{Feedback: map[int64]reviewVote{}}
	if st.Version == 0 {
		return out, nil
	}
	db := s.Store.DB
	backlog, err := s.reviewBacklog(ctx, st)
	if err != nil {
		return out, err
	}
	out.Backlog, out.Pending = backlog, backlog.Retained
	out.Unavailable, err = s.Store.ReviewUnavailable(ctx, st.Slot)
	if err != nil {
		return out, err
	}
	rows, err := db.QueryContext(ctx, `SELECT seq,event,version,reason FROM review_skips WHERE slot=? ORDER BY seq DESC LIMIT 30`, st.Slot)
	if err != nil {
		return out, err
	}
	for rows.Next() {
		var skip reviewSkip
		if err := rows.Scan(&skip.Sequence, &skip.Event, &skip.Version, &skip.Reason); err != nil {
			rows.Close()
			return out, err
		}
		out.Skips = append(out.Skips, skip)
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return out, err
	}
	rows, err = db.QueryContext(ctx, `SELECT slot,seq,outcome,currency,cost,seconds FROM review_feedback WHERE slot=? AND seq IN (SELECT seq FROM review_runs WHERE slot=? ORDER BY seq DESC LIMIT 30)`, st.Slot, st.Slot)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var v reviewVote
		if err = rows.Scan(&v.Slot, &v.Sequence, &v.Outcome, &v.Currency, &v.Cost, &v.Seconds); err != nil {
			return out, err
		}
		out.Feedback[v.Sequence] = v
	}
	if err = rows.Err(); err != nil {
		return out, err
	}
	var exists bool
	if err := db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE name='advisory_checks')").Scan(&exists); err != nil || !exists {
		return out, err
	}
	rows, err = db.QueryContext(ctx, `SELECT c.body FROM advisory_checks c JOIN review_runs r USING(slot,seq) WHERE c.slot=? AND r.version=? AND c.seq IN (SELECT seq FROM review_runs WHERE slot=? ORDER BY seq DESC LIMIT 30)`, st.Slot, st.Version, st.Slot)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var raw []byte
		var d advisoryDecision
		if err = rows.Scan(&raw); err != nil {
			return out, err
		}
		if err = json.Unmarshal(raw, &d); err != nil {
			return out, err
		}
		out.Checks = append(out.Checks, d)
	}
	return out, rows.Err()
}

func reviewNodeMatches(target, node, sensor string) bool {
	if target == "" {
		return true
	}
	if node != "" {
		return node == target
	}
	return sensor == target+"-http" || sensor == target+"-ssh"
}

// A lower numbered rule can satisfy a duplicate read for the exact same
// committed event. Ignore superseded runs and model fallbacks.
func sameReview(a, b reviewState) bool {
	return a.Slot > b.Slot && a.Config.Packet == b.Config.Packet && a.Config.PacketVersion == b.Config.PacketVersion && b.Config.Enabled && a.Config.Scope == b.Config.Scope && a.Config.Task == b.Config.Task && a.Config.Assist == b.Config.Assist && reflect.DeepEqual(a.Feed, b.Feed)
}
func (s *Server) completedReviews(ctx context.Context, st reviewState, end int64) (map[string]string, error) {
	states, err := s.reviewStates(ctx)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, other := range states {
		if !sameReview(st, other) {
			continue
		}
		events, err := s.managementStore().CompletedReviewEvents(ctx, other.Slot, other.Version, st.Cursor, end, st.Config.Assist)
		if err != nil {
			return nil, err
		}
		for _, id := range events {
			if out[id] == "" {
				out[id] = fmt.Sprintf("merged #%d v%d", other.Slot, other.Version)
			}
		}
	}
	return out, nil
}

func (s *Server) previewReviewRule(w http.ResponseWriter, r *http.Request, slot int, cfg reviewRule, feed *[]llm.ReviewAdvisory) {
	ctx := r.Context()
	states, err := s.reviewStates(ctx)
	if err != nil {
		s.storageError(w, err)
		return
	}
	var others []reviewState
	for _, st := range states {
		if st.Slot == slot || !st.Config.Enabled {
			continue
		}
		ok, err := s.managementStore().ReviewActive(ctx, st.Config.Scope)
		if err != nil {
			s.storageError(w, err)
			return
		}
		if ok {
			others = append(others, st)
		}
	}
	candidate := reviewAt(states, slot)
	backlog, err := s.reviewBacklog(ctx, candidate)
	if err != nil {
		s.storageError(w, err)
		return
	}
	rows, err := s.Store.DB.QueryContext(ctx, `SELECT v.signals,coalesce(e.node_id,''),s.sensor_id FROM
  (SELECT kind,source_id FROM siem_offsets ORDER BY sequence DESC LIMIT 256) o
  JOIN events v ON o.kind='interaction' AND v.id=o.source_id
  JOIN sessions s ON s.id=v.session_id LEFT JOIN event_evidence e ON e.event_id=v.id`)
	if err != nil {
		s.storageError(w, err)
		return
	}
	defer rows.Close()
	scanned, matched := 0, 0
	overlap := map[int]int{}
	candidate.Config = cfg
	if feed != nil {
		candidate.Feed = *feed
	}
	mergeable := 0
	for rows.Next() {
		var raw, node, sensor string
		var signals []string
		if err := rows.Scan(&raw, &node, &sensor); err != nil {
			s.storageError(w, err)
			return
		}
		scanned++
		if !reviewNodeMatches(cfg.Scope.Node, node, sensor) {
			continue
		}
		if err := json.Unmarshal([]byte(raw), &signals); err != nil {
			s.storageError(w, err)
			return
		}
		if reviewTrigger(cfg.Triggers, signals) == "" {
			continue
		}
		matched++
		canMerge := false
		for _, st := range others {
			if reviewNodeMatches(st.Config.Scope.Node, node, sensor) && reviewTrigger(st.Config.Triggers, signals) != "" {
				overlap[st.Slot]++
				canMerge = canMerge || sameReview(candidate, st)
			}
		}
		if canMerge {
			mergeable++
		}
	}
	if err := rows.Err(); err != nil {
		s.storageError(w, err)
		return
	}
	api.JSON(w, 200, map[string]any{"scanned": scanned, "matched": matched, "overlap": overlap, "mergeable": mergeable, "backlog": backlog})
}

func (s *Server) reviewFeedback(w http.ResponseWriter, r *http.Request) {
	var in reviewVote
	if !api.DecodeJSON(w, r, &in, 2048) {
		return
	}
	if !slices.Contains([]string{"adopted", "corrected", "unknown"}, in.Outcome) || in.Slot < 1 || in.Slot > 8 || in.Sequence <= 0 || in.Seconds < 0 || in.Seconds > 86400 ||
		in.Cost == nil && in.Currency != "" || in.Cost != nil && (*in.Cost < 0 || *in.Cost > 1000000 || !slices.Contains([]string{"CNY", "USD", "EUR"}, in.Currency)) {
		api.Error(w, 422, "invalid_feedback")
		return
	}
	ctx := r.Context()
	states, err := s.reviewStates(ctx)
	if err != nil {
		s.storageError(w, err)
		return
	}
	if reviewAt(states, in.Slot).Version == 0 {
		api.Error(w, 404, "missing_rule")
		return
	}
	err = s.Store.Write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `INSERT INTO review_feedback SELECT slot,seq,?,?,?,? FROM review_runs WHERE slot=? AND seq=? AND (? IS NULL OR json_extract(CAST(record AS TEXT),'$.result.reserved')=1) ON CONFLICT(slot,seq) DO NOTHING`, in.Outcome, in.Currency, in.Cost, in.Seconds, in.Slot, in.Sequence, in.Cost)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return errReviewVersion
		}
		return s.Store.Audit(ctx, tx, "review_feedback", map[string]any{"slot": in.Slot, "sequence": in.Sequence, "outcome": in.Outcome})
	})
	if errors.Is(err, errReviewVersion) {
		api.Error(w, 409, "feedback_conflict")
		return
	}
	if err != nil {
		s.storageError(w, err)
		return
	}
	api.JSON(w, 200, in)
}
