package store

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

const reviewUsageSchema = "CREATE TABLE IF NOT EXISTS review_usage (id INTEGER PRIMARY KEY CHECK(id=1),day TEXT NOT NULL,calls INTEGER NOT NULL)"

const reviewBudgetSchema = `CREATE TABLE IF NOT EXISTS review_budget(slot INTEGER PRIMARY KEY,day TEXT NOT NULL,calls INTEGER NOT NULL)`

const reviewSchema = `CREATE TABLE IF NOT EXISTS review_rules (
 id INTEGER PRIMARY KEY CHECK(id BETWEEN 1 AND 8),version INTEGER NOT NULL,cursor INTEGER NOT NULL,
 options BLOB NOT NULL,advisories BLOB NOT NULL);
 CREATE TABLE IF NOT EXISTS review_runs (
 slot INTEGER NOT NULL,seq INTEGER NOT NULL,session TEXT NOT NULL,trigger TEXT NOT NULL,
 event TEXT NOT NULL REFERENCES events(id) ON DELETE CASCADE,
 version INTEGER NOT NULL,created INTEGER NOT NULL,record BLOB NOT NULL,
 PRIMARY KEY(slot,seq), UNIQUE(slot,event));
 CREATE INDEX IF NOT EXISTS review_by_slot ON review_runs(slot,session,version,trigger,created);
 CREATE TABLE IF NOT EXISTS review_skips (
 slot INTEGER NOT NULL,seq INTEGER NOT NULL,event TEXT NOT NULL REFERENCES events(id) ON DELETE CASCADE,
 version INTEGER NOT NULL,reason TEXT NOT NULL,PRIMARY KEY(slot,seq));
 CREATE TABLE IF NOT EXISTS review_feedback (
 slot INTEGER NOT NULL,seq INTEGER NOT NULL,outcome TEXT NOT NULL,currency TEXT NOT NULL,cost REAL,
 seconds INTEGER NOT NULL, PRIMARY KEY(slot,seq), FOREIGN KEY(slot,seq) REFERENCES review_runs(slot,seq) ON DELETE CASCADE);`

var ErrReviewVersion = errors.New("review rule or assignment changed")

type ReviewScope struct {
	Scenario   string `json:"scenario"`
	Node       string `json:"node"`
	Version    int    `json:"version"`
	Revision   int    `json:"revision"`
	Generation int    `json:"generation"`
}
type reviewDB interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func reviewScopeCurrent(ctx context.Context, db reviewDB, x ReviewScope) (bool, error) {
	if x == (ReviewScope{}) {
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

// The singleton CHECK and global event uniqueness must change together.
// Preserve the committed cursor and every retained report in slot one.
func (s *Store) MigrateReviews(ctx context.Context) error {
	var legacy bool
	if err := s.DB.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM pragma_table_info('review_runs')) AND NOT EXISTS(SELECT 1 FROM pragma_table_info('review_runs') WHERE name='slot')`).Scan(&legacy); err != nil {
		return err
	}
	if legacy {
		if s.replica != nil {
			return errors.New("migrate legacy review tables on an isolated unpaired snapshot before pairing")
		}
		err := s.Write(ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, `ALTER TABLE review_rules RENAME TO review_rules_v1;
    ALTER TABLE review_runs RENAME TO review_runs_v1;`+reviewSchema+`
    INSERT INTO review_rules SELECT id,version,cursor,options,advisories FROM review_rules_v1;
    INSERT INTO review_runs SELECT 1,seq,session,trigger,event,version,created,record FROM review_runs_v1;
    DROP TABLE review_runs_v1;
    DROP TABLE review_rules_v1;`)
			if err != nil {
				return err
			}
			return s.Audit(ctx, tx, "review_rules_migrated", map[string]any{"slot": 1})
		})
		if err != nil {
			return err
		}
	}
	return nil
}

func packetCitation(ctx context.Context, db reviewDB, id string, version int) (string, error) {
	var exists bool
	if err := db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE name='intelligence_versions')").Scan(&exists); err != nil || !exists {
		return "missing", err
	}
	var raw []byte
	err := db.QueryRowContext(ctx, "SELECT record FROM intelligence_versions WHERE id=? ORDER BY version DESC LIMIT 1", id).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return "missing", nil
	}
	if err != nil {
		return "", err
	}
	var v struct {
		Packet struct {
			Version int
			Status  string
			Expires int64
		}
	}
	if err = json.Unmarshal(raw, &v); err != nil {
		return "", err
	}
	p := v.Packet
	switch {
	case p.Status == "withdrawn":
		return p.Status, nil
	case p.Version != version:
		return "superseded", nil
	case p.Expires <= time.Now().Unix():
		return "expired", nil
	}
	return p.Status, nil
}

func (s *Store) ReviewCitation(ctx context.Context, id string, version int) (string, error) {
	return packetCitation(ctx, s.DB, id, version)
}

func (s *Store) ReviewActive(ctx context.Context, scope ReviewScope) (bool, error) {
	return reviewScopeCurrent(ctx, s.DB, scope)
}

type ReviewRuleRecord struct {
	Slot, Version       int
	Cursor              int64
	Options, Advisories []byte
}

func (s *Store) ReviewRules(ctx context.Context) ([]ReviewRuleRecord, error) {
	var exists bool
	if err := s.DB.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE type='table' AND name='review_rules')`).Scan(&exists); err != nil || !exists {
		return nil, err
	}
	rows, err := s.DB.QueryContext(ctx, "SELECT id,version,cursor,options,advisories FROM review_rules ORDER BY id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []ReviewRuleRecord
	for rows.Next() {
		var r ReviewRuleRecord
		if err = rows.Scan(&r.Slot, &r.Version, &r.Cursor, &r.Options, &r.Advisories); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) ReviewRecords(ctx context.Context, slot int) ([][]byte, error) {
	rows, err := s.DB.QueryContext(ctx, "SELECT record FROM review_runs WHERE slot=? ORDER BY seq DESC LIMIT 30", slot)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result [][]byte
	for rows.Next() {
		var raw []byte
		if err = rows.Scan(&raw); err != nil {
			return nil, err
		}
		result = append(result, raw)
	}
	return result, rows.Err()
}

type RuleChange struct {
	Slot, Expected             int
	Options, Advisories        json.RawMessage
	BacklogMode, BacklogReason string
	BacklogThrough             *int64
}

func (s *Store) SaveReviewRule(ctx context.Context, c RuleChange) error {
	var rule reviewRuleIdentity
	if err := json.Unmarshal(c.Options, &rule); err != nil {
		return err
	}
	// Audit used to receive the typed config. Preserve its canonical member
	// order and integer encoding instead of inserting raw JSON verbatim.
	var config map[string]any
	decoder := json.NewDecoder(bytes.NewReader(c.Options))
	decoder.UseNumber()
	if err := decoder.Decode(&config); err != nil || config == nil {
		return errors.New("invalid review options")
	}
	if c.Advisories != nil && !json.Valid(c.Advisories) {
		return errors.New("invalid advisories")
	}
	return s.Write(ctx, func(tx *sql.Tx) error {
		if err := s.managementSchema(ctx, tx, reviewSchema, "review_rules", "review_runs", "review_skips", "review_feedback"); err != nil {
			return err
		}
		var version int
		var cursor, head int64
		var oldOptions []byte
		feed := []byte("[]")
		err := tx.QueryRowContext(ctx, "SELECT version,cursor,options,advisories FROM review_rules WHERE id=?", c.Slot).Scan(&version, &cursor, &oldOptions, &feed)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if version != c.Expected {
			return ErrReviewVersion
		}
		var previous reviewRuleIdentity
		if version > 0 && json.Unmarshal(oldOptions, &previous) != nil {
			return errors.New("invalid prior review options")
		}
		if rule.Enabled {
			if rule.Packet != "" {
				state, err := packetCitation(ctx, tx, rule.Packet, rule.PacketVersion)
				if err != nil {
					return err
				}
				if state != "reviewed" {
					return ErrReviewVersion
				}
			}
			ok, err := reviewScopeCurrent(ctx, tx, rule.Scope)
			if err != nil {
				return err
			}
			if !ok {
				return ErrReviewVersion
			}
		}
		oldFeed := feed
		if c.Advisories != nil {
			feed = c.Advisories
		}
		if err = tx.QueryRowContext(ctx, "SELECT coalesce((SELECT seq FROM sqlite_sequence WHERE name='siem_offsets'),0)").Scan(&head); err != nil {
			return err
		}
		nextCursor, err := s.reviewDisposition(ctx, tx, c, version, cursor, head, previous, rule, oldFeed, feed)
		if err != nil {
			return err
		}
		// Use UPDATE on replacement so recovery mirrors see the previous row.
		if _, err = tx.ExecContext(ctx, `INSERT INTO review_rules(id,version,cursor,options,advisories)
 VALUES (?,?,?,?,?)
 ON CONFLICT(id) DO UPDATE SET version=excluded.version,cursor=excluded.cursor,options=excluded.options,advisories=excluded.advisories`,
			c.Slot, version+1, nextCursor, []byte(c.Options), feed); err != nil {
			return err
		}
		if err = s.Audit(ctx, tx, "review_rule_updated", map[string]any{"slot": c.Slot, "version": version + 1, "config": config, "feed_replaced": c.Advisories != nil}); err != nil {
			return err
		}
		return s.queueManagement(ctx, tx, ManagementUpdate{Topic: "review", Slot: c.Slot, Revision: version + 1})
	})
}

func (s *Store) ReserveReview(ctx context.Context, slot, dailyCap, reviewLimit int) (bool, error) {
	return s.reserveReview(ctx, slot, dailyCap, reviewLimit, nil)
}

func (s *Store) reserveReview(ctx context.Context, slot, dailyCap, reviewLimit int, reservation *reviewModelReservation) (bool, error) {
	used := false
	err := s.Write(ctx, func(tx *sql.Tx) error {
		day := time.Now().UTC().Format(time.DateOnly)
		manualRequestID := ""
		planRequestID := ""
		if reservation != nil && (reservation.Function == "swarm_plan" || reservation.Function == "scene_generate") {
			planRequestID, _ = ctx.Value(swarmPlanRequestKey{}).(string)
			if reservation.Function == "scene_generate" {
				planRequestID, _ = ctx.Value(sceneRequestKey{}).(string)
			}
			if slot != 0 || dailyCap != 0 || !validModelCallID(planRequestID) {
				return errors.New("missing planning request")
			}
			var usedBefore bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM audit WHERE action='model_call_reserved'
AND json_extract(detail,'$.swarm_request_id')=?)`, planRequestID).Scan(&usedBefore); err != nil {
				return err
			}
			if usedBefore {
				return ErrSwarmPlanDuplicate
			}
		}
		execution, scheduled := ctx.Value(reviewExecutionKey{}).(reviewExecution)
		if scheduled {
			if err := s.checkReviewExecutionTx(ctx, tx, execution, reservation, slot, dailyCap); err != nil {
				return err
			}
		} else if slot > 0 && reservation != nil {
			// Standalone model tools can use a slot without a configured rule.
			// Never let that path bypass ownership of an enabled assisted rule.
			var exists bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE name='review_rules')`).Scan(&exists); err != nil {
				return err
			}
			if exists {
				if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM review_rules WHERE id=?
 AND json_extract(CAST(options AS TEXT),'$.enabled') AND json_extract(CAST(options AS TEXT),'$.assist'))`, slot).Scan(&exists); err != nil {
					return err
				}
				if exists {
					return ErrReviewClaimStale
				}
			}
		}
		if reservation != nil {
			var err error
			manualRequestID, err = s.manualReviewReservationTx(ctx, tx, slot, reservation)
			if err != nil {
				return err
			}
			var exists bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM audit WHERE action IN ('model_call_reserved','model_call')
AND CASE WHEN json_valid(detail) THEN json_extract(detail,'$.call_id') END=?)`, reservation.ID).Scan(&exists); err != nil {
				return err
			}
			if exists {
				return errors.New("duplicate model call reservation")
			}
		}
		if err := s.managementSchema(ctx, tx, reviewUsageSchema, "review_usage"); err != nil {
			return err
		}
		if dailyCap > 0 {
			if err := s.managementSchema(ctx, tx, reviewBudgetSchema, "review_budget"); err != nil {
				return err
			}
		}
		if reservation != nil {
			// The counter may include older, unlinked calls. It must never be
			// smaller than the signed reservations for this day, even after loss
			// or restoration of an optional management table.
			var linked, slotLinked, current int
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*),COALESCE(SUM(json_extract(detail,'$.review_slot')=? AND json_extract(detail,'$.rule_call_budget')>0),0)
FROM audit WHERE action='model_call_reserved' AND json_valid(detail) AND json_extract(detail,'$.function') IN
('review_rank','indicator_screen','pattern_screen','publisher_screen','assistant_plan','assistant_synthesize','swarm_plan','scene_generate') AND json_extract(detail,'$.budget_day')=?`, slot, day).Scan(&linked, &slotLinked); err != nil {
				return err
			}
			if err := tx.QueryRowContext(ctx, `SELECT COALESCE((SELECT calls FROM review_usage WHERE id=1 AND day=?),0)`, day).Scan(&current); err != nil {
				return err
			}
			if current < linked {
				return errors.New("review model budget undercounts signed reservations")
			}
			if dailyCap > 0 {
				var slotCurrent int
				if err := tx.QueryRowContext(ctx, `SELECT COALESCE((SELECT calls FROM review_budget WHERE slot=? AND day=?),0)`, slot, day).Scan(&slotCurrent); err != nil {
					return err
				}
				if slotCurrent < slotLinked {
					return errors.New("review rule budget undercounts signed reservations")
				}
			}
		}
		if dailyCap > 0 {
			var exhausted bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM review_budget WHERE slot=? AND day=? AND calls>=?)`, slot, day, dailyCap).Scan(&exhausted); err != nil || exhausted {
				return err
			}
		}
		result, err := tx.ExecContext(ctx, `INSERT INTO review_usage VALUES(1,?,1) ON CONFLICT(id) DO UPDATE SET
 day=excluded.day,calls=CASE WHEN review_usage.day=excluded.day THEN review_usage.calls+1 ELSE 1 END
 WHERE review_usage.day<>excluded.day OR review_usage.calls<?`, day, reviewLimit)
		if err != nil {
			return err
		}
		n, err := result.RowsAffected()
		used = n == 1
		if err == nil && used && dailyCap > 0 {
			_, err = tx.ExecContext(ctx, `INSERT INTO review_budget VALUES(?,?,1) ON CONFLICT(slot) DO UPDATE SET day=excluded.day,calls=CASE WHEN review_budget.day=excluded.day THEN calls+1 ELSE 1 END`, slot, day)
		}
		if err == nil && used && reservation != nil {
			detail := map[string]any{
				"call_id": reservation.ID, "function": reservation.Function, "model": reservation.Model, "version": 1,
				"budget_day": day, "review_slot": slot, "daily_call_budget": reviewLimit, "rule_call_budget": dailyCap,
			}
			if manualRequestID != "" {
				detail["manual_review_request_id"] = manualRequestID
			}
			if planRequestID != "" {
				detail["swarm_request_id"] = planRequestID
			}
			if scheduled {
				detail["review_version"] = execution.claim.Version
				detail["review_sequence"] = execution.sequence
				detail["review_generation"] = execution.claim.Generation
			}
			err = s.Audit(ctx, tx, "model_call_reserved", detail)
		}
		return err
	})
	return used && err == nil, err
}

// CompletedReviewEvents reads committed results for one rule version within
// the requesting rule's cursor interval. Model-assisted rules may reuse only
// a result recorded as model-assisted, never a fallback.
func (s *Store) CompletedReviewEvents(ctx context.Context, slot, version int, after, through int64, requireModel bool) ([]string, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT event FROM review_runs WHERE slot=? AND version=? AND seq>? AND seq<=? AND (?=0 OR json_extract(CAST(record AS TEXT),'$.result.source')='model')`, slot, version, after, through, requireModel)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var events []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		events = append(events, id)
	}
	return events, rows.Err()
}

func (s *Store) RecentReview(ctx context.Context, slot int, session string, version int, trigger string, since int64) (bool, error) {
	var recent bool
	err := s.DB.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM review_runs WHERE slot=? AND session=? AND version=? AND trigger=? AND created>?)`, slot, session, version, trigger, since).Scan(&recent)
	return recent, err
}

func (s *Store) ReviewVersion(ctx context.Context, slot int) (int, error) {
	var version int
	err := s.DB.QueryRowContext(ctx, "SELECT version FROM review_rules WHERE id=?", slot).Scan(&version)
	return version, err
}

type ReviewSample struct {
	Sequence          int64
	ID, Session       string
	Step              int
	Raw, Node, Sensor string
	Kind, SourceID    string
}

const ReviewSampleLimit = 256

func (s *Store) ReviewHead(ctx context.Context) (int64, error) {
	var head int64
	err := s.DB.QueryRowContext(ctx, `SELECT coalesce((SELECT seq FROM sqlite_sequence WHERE name='siem_offsets'),0)`).Scan(&head)
	return head, err
}

func (s *Store) ReviewSamples(ctx context.Context, cursor int64) ([]ReviewSample, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT o.sequence,coalesce(v.id,''),coalesce(v.session_id,''),coalesce(v.seq,0),
 coalesce(v.signals,'[]'),coalesce(e.node_id,''),coalesce(s.sensor_id,''),o.kind,o.source_id
 FROM (SELECT sequence,kind,source_id FROM siem_offsets WHERE sequence>? ORDER BY sequence LIMIT ?) o
 LEFT JOIN events v ON o.kind='interaction' AND v.id=o.source_id
 LEFT JOIN event_evidence e ON e.event_id=v.id
 LEFT JOIN sessions s ON s.id=v.session_id ORDER BY o.sequence`, cursor, ReviewSampleLimit)
	if err != nil {
		return nil, err
	}

	defer rows.Close()
	var samples []ReviewSample
	for rows.Next() {
		var r ReviewSample
		if err = rows.Scan(&r.Sequence, &r.ID, &r.Session, &r.Step, &r.Raw, &r.Node, &r.Sensor, &r.Kind, &r.SourceID); err != nil {
			return nil, err
		}
		samples = append(samples, r)
	}
	return samples, rows.Err()
}

type ReviewCompletion struct {
	Sequence, Created       int64
	Session, Trigger, Event string
	Raw                     []byte
}
type ReviewOmission struct {
	Sequence      int64
	Event, Reason string
}
type ReviewBatch struct {
	Slot, Version int
	Cursor, End   int64
	Scope         ReviewScope
	Completed     []ReviewCompletion
	Skipped       []ReviewOmission
	Gaps          []ReviewStreamGap
	Claim         *ReviewClaim
	Pending       *ReviewPending
}

func (s *Store) CommitReviewBatch(ctx context.Context, b ReviewBatch) error {
	if b.End < b.Cursor || b.End == b.Cursor && b.Pending == nil ||
		b.Pending != nil && (b.Claim == nil || !b.Claim.Assist || b.Pending.Sequence != b.End+1) {
		return ErrReviewVersion
	}
	seen := map[int64]bool{}
	for _, run := range b.Completed {
		if run.Sequence <= b.Cursor || run.Sequence > b.End || seen[run.Sequence] {
			return ErrReviewVersion
		}
		seen[run.Sequence] = true
	}
	for _, item := range b.Skipped {
		if item.Sequence <= b.Cursor || item.Sequence > b.End || seen[item.Sequence] {
			return ErrReviewVersion
		}
		seen[item.Sequence] = true
	}
	return s.Write(ctx, func(tx *sql.Tx) error {
		ok, err := reviewScopeCurrent(ctx, tx, b.Scope)
		if err != nil {
			return err
		}
		if !ok {
			return ErrReviewVersion
		}
		var head int64
		if err := tx.QueryRowContext(ctx, `SELECT coalesce((SELECT seq FROM sqlite_sequence WHERE name='siem_offsets'),0)`).Scan(&head); err != nil {
			return err
		}
		if b.End > head {
			return ErrReviewVersion
		}
		if err := s.requireReviewClaimTx(ctx, tx, b); err != nil {
			return err
		}
		if b.Pending != nil {
			if b.Pending.Sequence > head {
				return ErrReviewVersion
			}
			var retained, mismatch bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM events WHERE id=?),
 EXISTS(SELECT 1 FROM siem_offsets WHERE sequence=? AND (kind<>'interaction' OR source_id<>?))`,
				b.Pending.Event, b.Pending.Sequence, b.Pending.Event).Scan(&retained, &mismatch); err != nil {
				return err
			}
			if mismatch {
				return ErrReviewVersion
			}
			if !retained {
				b.End = b.Pending.Sequence
				if err := s.recordReviewTaskUnavailable(ctx, tx, b, b.Pending.Sequence, b.Pending.Event, "event_removed_before_commit", "selected", ""); err != nil {
					return err
				}
				b.Pending = nil
			} else if err := s.recordReviewPending(ctx, tx, b); err != nil {
				return err
			}
		}
		res, err := tx.ExecContext(ctx, `UPDATE review_rules SET cursor=? WHERE id=? AND version=? AND cursor=?`, b.End, b.Slot, b.Version, b.Cursor)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n != 1 {
			return ErrReviewVersion
		}
		if err := s.recordReviewStreamGaps(ctx, tx, b); err != nil {
			return err
		}
		auditVerified := false
		for _, run := range b.Completed {
			if !json.Valid(run.Raw) {
				return errors.New("invalid review result")
			}
			res, err := tx.ExecContext(ctx, `INSERT INTO review_runs(slot,seq,session,trigger,event,version,created,record)
 SELECT ?,?,?,?,?,?,?,? WHERE EXISTS(SELECT 1 FROM events WHERE id=?)`, b.Slot, run.Sequence, run.Session, run.Trigger, run.Event, b.Version, run.Created, run.Raw, run.Event)
			if err != nil {
				return err
			}
			inserted, err := res.RowsAffected()
			if err != nil {
				return err
			}
			if inserted == 1 {
				if err := s.recordReviewRunEvidence(ctx, tx, b, run, &auditVerified); err != nil {
					return err
				}
			} else if err := s.recordReviewTaskUnavailable(ctx, tx, b, run.Sequence, run.Event, "event_removed_before_commit", "selected", ""); err != nil {
				return err
			}
		}
		for _, item := range b.Skipped {
			res, err := tx.ExecContext(ctx, `INSERT INTO review_skips SELECT ?,?,?,?,? WHERE EXISTS(SELECT 1 FROM events WHERE id=?)`, b.Slot, item.Sequence, item.Event, b.Version, item.Reason, item.Event)
			if err != nil {
				return err
			}
			inserted, err := res.RowsAffected()
			if err != nil {
				return err
			}
			switch {
			case item.Reason == ReviewEvidenceUnavailable:
				err = s.recordReviewTaskUnavailable(ctx, tx, b, item.Sequence, item.Event, item.Reason, "selected", "")
			case item.Reason == ReviewObservationUnavailable:
				err = s.recordReviewTaskUnavailable(ctx, tx, b, item.Sequence, item.Event, item.Reason, "unknown", "")
			case inserted == 0:
				err = s.recordReviewTaskUnavailable(ctx, tx, b, item.Sequence, item.Event, "event_removed_before_skip", "selected", item.Reason)
			}
			if err != nil {
				return err
			}
		}
		if len(b.Skipped) > 0 {
			if _, err := tx.ExecContext(ctx, `DELETE FROM review_skips WHERE slot=? AND seq < (SELECT seq FROM review_skips WHERE slot=? ORDER BY seq DESC LIMIT 1 OFFSET 499)`, b.Slot, b.Slot); err != nil {
				return err
			}
		}
		if len(b.Completed) > 0 {
			if _, err := tx.ExecContext(ctx, `DELETE FROM review_runs WHERE slot=? AND seq < (SELECT seq FROM review_runs WHERE slot=? ORDER BY seq DESC LIMIT 1 OFFSET 499)`, b.Slot, b.Slot); err != nil {
				return err
			}
		}
		if b.Claim != nil {
			return s.releaseReviewClaimTx(ctx, tx, *b.Claim, b.End, b.Pending != nil)
		}
		return nil
	})
}
