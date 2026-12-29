package control

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Coff0xc/sahara/internal/agentmark"
	"github.com/Coff0xc/sahara/internal/api"
	"github.com/Coff0xc/sahara/internal/llm"
)

// Rules consume the committed observation stream, never the network request.
// A version change creates a fresh watermark and invalidates pending work.
type reviewScope struct {
	Scenario   string `json:"scenario"`
	Node       string `json:"node"`
	Version    int    `json:"version"`
	Revision   int    `json:"revision"`
	Generation int    `json:"generation"`
}
type reviewRule struct {
	Task     string      `json:"task"`
	Enabled  bool        `json:"enabled"`
	Assist   bool        `json:"assist"`
	Triggers []string    `json:"triggers"`
	Scope    reviewScope `json:"scope"`
	Cooldown int         `json:"cooldown"`
}
type reviewState struct {
	Version int                  `json:"version"`
	Cursor  int64                `json:"cursor"`
	Config  reviewRule           `json:"config"`
	Feed    []llm.ReviewAdvisory `json:"-"`
}
type reviewResult struct {
	Focus string `json:"focus"`
	Count int    `json:"count"`
	llm.ActivityReview
	Session  string `json:"session"`
	Protocol string `json:"protocol"`
	Sample   int    `json:"sample"`
	Retained int    `json:"retained"`
	Steps    int    `json:"steps"`
	Related  int    `json:"related"`
}
type reviewRun struct {
	Sequence int64        `json:"sequence"`
	Version  int          `json:"version"`
	Event    string       `json:"event"`
	Trigger  string       `json:"trigger"`
	Created  int64        `json:"created"`
	Scope    reviewScope  `json:"scope"`
	Result   reviewResult `json:"result"`
}
type reviewWorker struct {
	write   sync.Mutex
	enabled atomic.Bool
	busy    atomic.Bool
	inModel atomic.Bool
	last    atomic.Int64
	failed  atomic.Bool
}

const reviewSchema = `CREATE TABLE IF NOT EXISTS review_rules (
 id INTEGER PRIMARY KEY CHECK(id=1),version INTEGER NOT NULL,cursor INTEGER NOT NULL,
 options BLOB NOT NULL,advisories BLOB NOT NULL);
 CREATE TABLE IF NOT EXISTS review_runs (
 seq INTEGER PRIMARY KEY,session TEXT NOT NULL,trigger TEXT NOT NULL,
 event TEXT UNIQUE NOT NULL REFERENCES events(id) ON DELETE CASCADE,
 version INTEGER NOT NULL,created INTEGER NOT NULL,record BLOB NOT NULL);
 CREATE INDEX IF NOT EXISTS review_recent ON review_runs(session,version,trigger,created);`
const reviewLimit = 200

var errReviewVersion = errors.New("review rule or assignment changed")
var errReviewMissing = errors.New("no retained event for this session")

func (s *Server) readReviewState(ctx context.Context) (reviewState, error) {
	st := reviewState{Config: reviewRule{Triggers: []string{"anomaly", "agent", "workflow"}, Cooldown: 60}}
	var exists bool
	if err := s.Store.DB.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE type='table' AND name='review_rules')`).Scan(&exists); err != nil || !exists {
		return st, err
	}
	var rule, feed []byte
	err := s.Store.DB.QueryRowContext(ctx, "SELECT version,cursor,options,advisories FROM review_rules WHERE id=1").Scan(&st.Version, &st.Cursor, &rule, &feed)
	if err != nil {
		return st, err
	}
	if json.Unmarshal(rule, &st.Config) != nil || json.Unmarshal(feed, &st.Feed) != nil || !validReviewRule(st.Config) || st.Version < 1 || st.Cursor < 0 {
		return st, errors.New("invalid review configuration")
	}
	return st, nil
}
func validReviewRule(r reviewRule) bool {
	if !slices.Contains([]string{"", "auto", "trace_origin", "check_event_gap", "review_automation", "review_anomaly"}, r.Task) {
		return false
	}
	if !slices.Contains([]int{0, 60, 300, 900}, r.Cooldown) || len(r.Triggers) < 1 || len(r.Triggers) > 6 {
		return false
	}
	for i, k := range r.Triggers {
		if !slices.Contains([]string{"behavior", "framework", "anomaly", "agent", "workflow", "visit"}, k) || slices.Contains(r.Triggers[:i], k) {
			return false
		}
	}
	return r.Scope == (reviewScope{}) || r.Scope.Scenario != "" && r.Scope.Node != "" && r.Scope.Generation > 0 && r.Scope.Revision > 0 && r.Scope.Version > 0
}

type reviewDB interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func reviewScopeCurrent(ctx context.Context, db reviewDB, x reviewScope) (bool, error) {
	if x == (reviewScope{}) {
		return true, nil
	}
	var ok bool
	err := db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM scenario_assignments a JOIN nodes n ON n.id=a.node_id
 WHERE a.scenario_id=? AND a.node_id=? AND a.version=? AND a.desired_revision=? AND n.version=? AND n.revoked=0
 AND a.applied_revision=a.desired_revision AND a.applied_sha256=a.desired_sha256
 AND NOT EXISTS(SELECT 1 FROM scenario_deployments d WHERE d.scenario_id=a.scenario_id AND d.node_id=a.node_id
 AND d.stage IN ('revoked','cleanup','cleanup_requested')))`, x.Scenario, x.Node, x.Version, x.Revision, x.Generation).Scan(&ok)
	return ok, err
}

func (s *Server) reviewStatus(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	ctx := r.Context()
	st, err := s.readReviewState(ctx)
	if err != nil {
		s.storageError(w, err)
		return
	}
	active, err := reviewScopeCurrent(ctx, s.Store.DB, st.Config.Scope)
	if err != nil {
		s.storageError(w, err)
		return
	}
	runs := []reviewRun{}
	if st.Version > 0 {
		rows, err := s.Store.DB.QueryContext(ctx, `SELECT record FROM review_runs ORDER BY seq DESC LIMIT 30`)
		if err != nil {
			s.storageError(w, err)
			return
		}
		defer rows.Close()
		for rows.Next() {
			var raw []byte
			var run reviewRun
			if err = rows.Scan(&raw); err == nil {
				err = json.Unmarshal(raw, &run)
			}
			if err != nil {
				s.storageError(w, err)
				return
			}
			runs = append(runs, run)
		}
		if err = rows.Err(); err != nil {
			s.storageError(w, err)
			return
		}
	}
	learning, err := s.learningResults(ctx, nil)
	if err != nil {
		s.storageError(w, err)
		return
	}
	api.JSON(w, 200, map[string]any{"learning": learning, "library": s.libraryStatus(), "rule": st, "runs": runs, "advisories": len(st.Feed), "scope_current": active, "model_configured": s.Config.ReviewURL != "" && s.Config.ReviewModel != "", "last_check": s.reviewer.last.Load(), "failed": s.reviewer.failed.Load(), "busy": s.reviewer.busy.Load(), "daily_limit": reviewLimit})
}
func (s *Server) saveReviewRule(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Expected   int                   `json:"expected"`
		Confirm    bool                  `json:"confirm"`
		Config     reviewRule            `json:"config"`
		Advisories *[]llm.ReviewAdvisory `json:"advisories,omitempty"`
	}
	if !api.DecodeJSON(w, r, &input, 270<<10) {
		return
	}
	if !input.Confirm || input.Expected < 0 || !validReviewRule(input.Config) || input.Advisories != nil && llm.ValidateAdvisories(*input.Advisories, time.Now()) != nil {
		api.Error(w, 422, "invalid_review_rule")
		return
	}
	s.reviewer.write.Lock()
	defer s.reviewer.write.Unlock()
	ctx := r.Context()
	err := s.Store.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, reviewSchema); err != nil {
			return err
		}
		var v int
		feed := []byte("[]")
		err := tx.QueryRowContext(ctx, "SELECT version,advisories FROM review_rules WHERE id=1").Scan(&v, &feed)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if v != input.Expected {
			return errReviewVersion
		}
		if input.Config.Enabled {
			ok, err := reviewScopeCurrent(ctx, tx, input.Config.Scope)
			if err != nil {
				return err
			}
			if !ok {
				return errReviewVersion
			}
		}
		if input.Advisories != nil {
			feed, _ = json.Marshal(*input.Advisories)
		}
		raw, _ := json.Marshal(input.Config)
		_, err = tx.ExecContext(ctx, `INSERT OR REPLACE INTO review_rules(id,version,cursor,options,advisories)
 VALUES (1,?,coalesce((SELECT seq FROM sqlite_sequence WHERE name='siem_offsets'),0),?,?)`, v+1, raw, feed)
		if err != nil {
			return err
		}
		return s.Store.Audit(ctx, tx, "review_rule_updated", map[string]any{"version": v + 1, "config": input.Config, "feed_replaced": input.Advisories != nil})
	})
	if errors.Is(err, errReviewVersion) {
		api.Error(w, 409, "review_conflict")
		return
	}
	if err != nil {
		s.storageError(w, err)
		return
	}
	s.reviewer.enabled.Store(input.Config.Enabled)
	api.JSON(w, 200, map[string]int{"version": input.Expected + 1})
}

func (s *Server) reserveModel(ctx context.Context) (bool, error) {
	used := false
	err := s.Store.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, "CREATE TABLE IF NOT EXISTS review_usage (id INTEGER PRIMARY KEY CHECK(id=1),day TEXT NOT NULL,calls INTEGER NOT NULL)"); err != nil {
			return err
		}
		result, err := tx.ExecContext(ctx, `INSERT INTO review_usage VALUES(1,?,1) ON CONFLICT(id) DO UPDATE SET
 day=excluded.day,calls=CASE WHEN review_usage.day=excluded.day THEN review_usage.calls+1 ELSE 1 END
 WHERE review_usage.day<>excluded.day OR review_usage.calls<?`, time.Now().UTC().Format("2006-01-02"), reviewLimit)
		if err != nil {
			return err
		}
		n, err := result.RowsAffected()
		used = n == 1
		return err
	})
	return used, err
}

// No model endpoint, raw input, prompt, source address or arbitrary action
// is accepted from the browser. Usage is reserved before leaving the DB.
func (s *Server) reviewAdvice(ctx context.Context, events []llm.ReviewEvent, protocol string, feed []llm.ReviewAdvisory, assist bool) (llm.ActivityReview, error) {
	var cfg llm.AdviceConfig
	reason := ""
	if assist && s.Config.ReviewURL != "" && s.Config.ReviewModel != "" {
		if !s.reviewer.inModel.CompareAndSwap(false, true) {
			reason = "busy"
		} else {
			defer s.reviewer.inModel.Store(false)
			used, err := s.reserveModel(ctx)
			if err != nil {
				return llm.ActivityReview{}, err
			}
			if used {
				cfg = llm.AdviceConfig{Endpoint: s.Config.ReviewURL, Model: s.Config.ReviewModel, Timeout: 3 * time.Second}
			} else {
				reason = "daily_limit"
			}
		}
	}
	result, err := llm.ReviewActivity(ctx, events, protocol, feed, cfg)
	if reason != "" {
		result.Reason = reason
	}
	return result, err
}

func (s *Server) reviewSession(ctx context.Context, id string, through int, feed []llm.ReviewAdvisory, assist bool, task string) (reviewResult, error) {
	var result reviewResult
	result.Session = id
	err := s.Store.DB.QueryRowContext(ctx, "SELECT transport,steps FROM sessions WHERE id=?", id).Scan(&result.Protocol, &result.Steps)
	if errors.Is(err, sql.ErrNoRows) {
		return result, errReviewMissing
	}
	if err != nil {
		return result, err
	}
	if through > 0 {
		result.Steps = min(result.Steps, through)
	}
	rows, err := s.Store.DB.QueryContext(ctx, `SELECT id,created,signals,count(*) OVER() FROM events WHERE session_id=? AND seq<=? ORDER BY seq DESC LIMIT 64`, id, result.Steps)
	if err != nil {
		return result, err
	}
	var events []llm.ReviewEvent
	for rows.Next() {
		var e llm.ReviewEvent
		var raw string
		if err = rows.Scan(&e.ID, &e.Created, &raw, &result.Retained); err == nil {
			err = json.Unmarshal([]byte(raw), &e.Signals)
		}
		if err != nil {
			rows.Close()
			return result, err
		}
		events = append(events, e)
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return result, err
	}
	if len(events) == 0 {
		return result, errReviewMissing
	}
	slices.Reverse(events)
	result.Sample = len(events)
	if result.Sample < result.Steps {
		events = append(events, llm.ReviewEvent{})
	}
	result.ActivityReview, err = s.reviewAdvice(ctx, events, result.Protocol, feed, assist)
	if err != nil {
		return result, err
	}
	// The selected task can only run a bounded read or an aggregation on
	// the retained sample. A ranking never becomes a command or URL.
	result.Focus = task
	if task == "" || task == "auto" {
		result.Focus = result.Tasks[0]
	}
	switch result.Focus {
	case "check_event_gap":
		result.Count = max(0, result.Steps-result.Retained)
	case "review_before":
		result.Count = len(result.Before)
	case "review_after":
		result.Count = len(result.After)
	case "review_automation", "review_anomaly":
		for _, event := range events {
			if event.ID == "" {
				continue
			}
			if result.Focus == "review_automation" && reviewTrigger([]string{"agent"}, event.Signals) != "" || result.Focus == "review_anomaly" && reviewTrigger([]string{"anomaly"}, event.Signals) != "" {
				result.Count++
			}
		}
	case "review_alternative":
		for _, event := range events {
			if event.ID != "" && reviewTrigger([]string{"anomaly", "agent", "workflow"}, event.Signals) == "" {
				result.Count++
			}
		}
	case "trace_origin":
		err = s.Store.DB.QueryRowContext(ctx, `SELECT count(*) FROM (
 SELECT DISTINCT v.session_id FROM event_evidence p JOIN events v ON v.id=p.event_id
 WHERE p.source_ref IN (SELECT DISTINCT e.source_ref FROM events t JOIN event_evidence e ON e.event_id=t.id
 WHERE t.session_id=? AND t.seq<=? AND e.source_ref<>'' LIMIT 8)
 AND v.session_id<>? LIMIT 20)`, id, result.Steps, id).Scan(&result.Related)
		result.Count = result.Related
	}
	return result, err
}

func (s *Server) manualReview(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	id, ok := pathUUID(w, r)
	if !ok {
		return
	}
	var in struct {
		Confirm bool `json:"confirm"`
	}
	if !api.DecodeJSON(w, r, &in, 1024) {
		return
	}
	if !in.Confirm {
		api.Error(w, 422, "review_confirmation")
		return
	}
	ctx := r.Context()
	st, err := s.readReviewState(ctx)
	if err != nil {
		s.storageError(w, err)
		return
	}
	result, err := s.reviewSession(ctx, id, 0, st.Feed, true, "auto")
	if errors.Is(err, errReviewMissing) {
		api.Error(w, 404, "no_retained_events")
		return
	}
	if err == nil {
		err = s.Store.Write(ctx, func(tx *sql.Tx) error {
			return s.Store.Audit(ctx, tx, "session_reviewed", map[string]any{"session_id": id, "source": result.Source, "rule": st.Version})
		})
	}
	if err != nil {
		s.storageError(w, err)
		return
	}
	api.JSON(w, 200, result)
}

// Consume at most one bounded page per tick. Only completed batches advance the
// watermark. Model I/O never runs inside a write transaction or on ingestion.
func (s *Server) reviewLoop(ctx context.Context, done chan<- struct{}) {
	defer close(done)
	timer := time.NewTicker(5 * time.Second)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			if !s.reviewer.enabled.Load() {
				continue
			}
			err := s.reviewBatch(ctx)
			if ctx.Err() != nil {
				return
			}
			s.reviewer.last.Store(time.Now().Unix())
			if errors.Is(err, errReviewVersion) {
				continue
			}
			if err != nil && !s.reviewer.failed.Swap(true) {
				slog.Warn("automatic review paused at last committed position")
			}
			if err == nil {
				s.reviewer.failed.Store(false)
			}
		}
	}
}

func reviewTrigger(allowed, signals []string) string {
	behavior := slices.ContainsFunc(signals, agentmark.Behavior)
	if behavior && slices.Contains(allowed, "behavior") {
		return "behavior"
	}
	marked := slices.ContainsFunc(signals, agentmark.Known)
	if marked && slices.Contains(allowed, "framework") {
		return "framework"
	}
	for _, rule := range []struct {
		kind string
		keys []string
	}{
		{"anomaly", []string{"sql_probe", "shell_probe", "instruction_override", "planted_credential", "restore_write_attempt", "job_denied"}},
		{"agent", []string{"agent_trace", "semantic_followup", "scanner"}},
		{"workflow", []string{"job_changed", "job_matched", "handoff_ssh_joined", "handoff_mcp_joined", "handoff_review_complete"}},
	} {
		if !slices.Contains(allowed, rule.kind) {
			continue
		}
		if (marked || behavior) && rule.kind == "agent" {
			return "agent"
		}
		for _, key := range rule.keys {
			if slices.Contains(signals, key) {
				return rule.kind
			}
		}
	}
	if slices.Contains(allowed, "visit") {
		return "visit"
	}
	return ""
}
func (s *Server) reviewBatch(ctx context.Context) error {
	if !s.reviewer.busy.CompareAndSwap(false, true) {
		return nil
	}
	defer s.reviewer.busy.Store(false)
	st, err := s.readReviewState(ctx)
	if err != nil || !st.Config.Enabled {
		return err
	}
	ok, err := reviewScopeCurrent(ctx, s.Store.DB, st.Config.Scope)
	if err != nil || !ok {
		return err
	}
	rows, err := s.Store.DB.QueryContext(ctx, `SELECT o.sequence,coalesce(v.id,''),coalesce(v.session_id,''),coalesce(v.seq,0),
 coalesce(v.signals,'[]'),coalesce(e.node_id,''),coalesce(s.sensor_id,'')
 FROM (SELECT sequence,kind,source_id FROM siem_offsets WHERE sequence>? ORDER BY sequence LIMIT 256) o
 LEFT JOIN events v ON o.kind='interaction' AND v.id=o.source_id
 LEFT JOIN event_evidence e ON e.event_id=v.id
 LEFT JOIN sessions s ON s.id=v.session_id ORDER BY o.sequence`, st.Cursor)
	if err != nil {
		return err
	}
	type sample struct {
		sequence             int64
		id, session, trigger string
		step                 int
	}
	var selected []sample
	end := st.Cursor
	for rows.Next() {
		var item sample
		var raw, node, sensor string
		if err = rows.Scan(&item.sequence, &item.id, &item.session, &item.step, &raw, &node, &sensor); err != nil {
			rows.Close()
			return err
		}
		end = item.sequence
		if item.id == "" {
			continue
		}
		if target := st.Config.Scope.Node; target != "" {
			if node != "" && node != target || node == "" && sensor != target+"-http" && sensor != target+"-ssh" {
				continue
			}
		}
		var signals []string
		if err = json.Unmarshal([]byte(raw), &signals); err != nil {
			rows.Close()
			return err
		}
		item.trigger = reviewTrigger(st.Config.Triggers, signals)
		if item.trigger != "" {
			selected = append(selected, item)
		}
	}
	rows.Close()
	if err = rows.Err(); err != nil || end == st.Cursor {
		return err
	}
	now := time.Now().Unix()
	var completed []reviewRun
	seen := map[string]bool{}
	for _, item := range selected {
		if st.Config.Cooldown > 0 {
			key := item.session + "|" + item.trigger
			if seen[key] {
				continue
			}
			seen[key] = true
			var recent bool
			if err = s.Store.DB.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM review_runs WHERE session=? AND version=? AND trigger=? AND created>?)`, item.session, st.Version, item.trigger, now-int64(st.Config.Cooldown)).Scan(&recent); err != nil {
				return err
			}
			if recent {
				continue
			}
		}
		// A preceding model request can outlive its rule. Drop queued
		// work before reserving more usage, and recheck at commit.
		if !s.reviewer.enabled.Load() {
			return errReviewVersion
		}
		var current int
		if err = s.Store.DB.QueryRowContext(ctx, "SELECT version FROM review_rules WHERE id=1").Scan(&current); err != nil {
			return err
		}
		valid, err := reviewScopeCurrent(ctx, s.Store.DB, st.Config.Scope)
		if err != nil {
			return err
		}
		if current != st.Version || !valid {
			return errReviewVersion
		}
		result, err := s.reviewSession(ctx, item.session, item.step, st.Feed, st.Config.Assist, st.Config.Task)
		if errors.Is(err, errReviewMissing) {
			continue
		}
		if err != nil {
			return err
		}
		completed = append(completed, reviewRun{item.sequence, st.Version, item.id, item.trigger, now, st.Config.Scope, result})
		if len(completed) == 4 {
			end = item.sequence
			break
		}
	}
	return s.Store.Write(ctx, func(tx *sql.Tx) error {
		ok, err := reviewScopeCurrent(ctx, tx, st.Config.Scope)
		if err != nil {
			return err
		}
		if !ok {
			return errReviewVersion
		}
		res, err := tx.ExecContext(ctx, `UPDATE review_rules SET cursor=? WHERE id=1 AND version=? AND cursor=?`, end, st.Version, st.Cursor)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n != 1 {
			return errReviewVersion
		}
		for _, run := range completed {
			raw, err := json.Marshal(run)
			if err != nil {
				return err
			}
			_, err = tx.ExecContext(ctx, `INSERT INTO review_runs(seq,session,trigger,event,version,created,record)
 SELECT ?,?,?,?,?,?,? WHERE EXISTS(SELECT 1 FROM events WHERE id=?)`, run.Sequence, run.Result.Session, run.Trigger, run.Event, run.Version, run.Created, raw, run.Event)
			if err != nil {
				return err
			}
		}
		if len(completed) == 0 {
			return nil
		}
		_, err = tx.ExecContext(ctx, `DELETE FROM review_runs WHERE seq < (SELECT seq FROM review_runs ORDER BY seq DESC LIMIT 1 OFFSET 499)`)
		return err
	})
}
