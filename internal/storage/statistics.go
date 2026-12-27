package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/Coff0xc/sahara/internal/agentstate"
	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/Coff0xc/sahara/pkg/trialprotocol"
)

var errVersion = errors.New("unsupported storage schema")

type Statistics struct {
	Schema   *int              `json:"sqlite_user_version,omitempty"`
	Buckets  map[string]Bucket `json:"buckets"`
	Counters map[string]int64  `json:"counters"`
}

type Bucket struct {
	Count     int64  `json:"count"`
	Capacity  *int64 `json:"capacity"`
	Remaining *int64 `json:"remaining"`
	Expired   *int64 `json:"expired"`
	OldestAge *int64 `json:"oldest_age_seconds"`
}

func newStats() *Statistics {
	return &Statistics{Buckets: map[string]Bucket{}, Counters: map[string]int64{}}
}

type reader struct {
	ctx   context.Context
	db    *sql.DB
	stats *Statistics
	now   time.Time
	err   error
}

// Callers supply fixed aggregate queries. Never return SQL errors, source
// values, object names, event payloads, account records or evidence bytes.
func (r *reader) number(query string, args ...any) int64 {
	var n int64
	if r.err == nil {
		r.err = r.db.QueryRowContext(r.ctx, query, args...).Scan(&n)
	}
	if n < 0 {
		r.err = errVersion
	}
	return n
}

func (r *reader) put(name string, count, limit int64, expired *int64, oldest *int64) {
	b := Bucket{Count: count, Expired: expired, OldestAge: oldest}
	if limit > 0 {
		remaining := max(int64(0), limit-count)
		b.Capacity, b.Remaining = &limit, &remaining
	}
	r.stats.Buckets[name] = b
}

func (r *reader) table(name, table, stamp string, limit int, days int, where string) {
	if r.err != nil {
		return
	}
	query := fmt.Sprintf("SELECT COUNT(*),MIN(%s),COUNT(*) FILTER (WHERE %s<?) FROM %s WHERE %s", stamp, stamp, table, where)
	var count, expired int64
	var oldest sql.NullFloat64
	now := model.Epoch(r.now)
	r.err = r.db.QueryRowContext(r.ctx, query, now-float64(days*86400)).Scan(&count, &oldest, &expired)
	if r.err != nil {
		return
	}
	var age, due *int64
	if days > 0 {
		due = &expired
	}
	if oldest.Valid {
		if oldest.Float64 < 0 || oldest.Float64 > now+300 {
			r.err = errVersion
			return
		}
		seconds := int64(max(0.0, now-oldest.Float64))
		age = &seconds
	}
	r.put(name, count, int64(limit), due, age)
}

func collect(ctx context.Context, db *sql.DB, kind string, cfg config.Config, known bool, now time.Time) (*Statistics, error) {
	r := reader{ctx: ctx, db: db, stats: newStats(), now: now}
	version := int(r.number("PRAGMA user_version"))
	if r.err != nil {
		return nil, r.err
	}
	r.stats.Schema = &version
	versions := map[string]int{"control": store.SchemaVersion, "operators": 1, "agent_state": 1, "trials": 2, "publicai_budget": 1,
		"http_outbox": 0, "ssh_outbox": 0, "agent_outbox": 0, "ai_journal": 0}
	if expected, ok := versions[kind]; !ok || expected != version {
		return nil, errVersion
	}
	if r.number("SELECT COUNT(*) FROM sqlite_schema WHERE type='view' OR sql LIKE 'CREATE VIRTUAL TABLE%'") != 0 {
		return nil, errVersion
	}
	if !known {
		cfg = config.Config{}
	}
	m := r.stats.Counters
	m["page_bytes"] = r.number("PRAGMA page_size")
	m["reusable_pages"] = r.number("PRAGMA freelist_count")
	switch kind {
	case "control":
		r.center(cfg, known)
	case "http_outbox", "ssh_outbox":
		r.outbox(cfg.SpoolLimit)
	case "agent_outbox":
		r.table("pending", "agent_outbox", "created", cfg.SpoolLimit, 0, "1")
		r.table("dead_letter", "agent_deadletter", "failed", cfg.SpoolLimit, 0, "1")
	case "agent_state":
		expired := r.number("SELECT COUNT(*) FROM agent_executions WHERE expires<=?", model.Epoch(now))
		r.put("executions", r.number("SELECT COUNT(*) FROM agent_executions"), agentstate.MaxExecutions, &expired, nil)
		stale := r.number(`SELECT COUNT(*) FROM agent_objects WHERE expires<=?1 OR scope NOT IN
			(SELECT scope FROM agent_executions WHERE expires>?1)`, model.Epoch(now))
		r.put("objects", r.number("SELECT COUNT(*) FROM agent_objects"), agentstate.MaxTotalObjects, &stale, nil)
		r.put("object_bytes", r.number("SELECT COALESCE(SUM(plain_size),0) FROM agent_objects"), agentstate.MaxTotalBytes, nil, nil)
	case "ai_journal":
		limit := r.number("SELECT capacity FROM journal_meta WHERE id=1 AND version=1")
		if limit < 1 || limit > 10000000 {
			return nil, errVersion
		}
		r.put("events", r.number("SELECT COUNT(*) FROM journal_events"), limit, nil, nil)
	case "trials":
		r.trials()
	case "operators":
		r.put("accounts", r.number("SELECT COUNT(*) FROM operators"), operator.MaxUsers, nil, nil)
		m["changes"] = r.number("SELECT COUNT(*) FROM operator_changes")
		m["change_limit_per_account"] = operator.MaxRevisions
		m["accounts_at_change_limit"] = r.number("SELECT COUNT(*) FROM (SELECT 1 FROM operator_changes GROUP BY id HAVING COUNT(*)>=?)", operator.MaxRevisions)
	case "publicai_budget":
		r.publicAI()
	}
	if r.err != nil {
		return nil, r.err
	}
	return r.stats, nil
}

func (r *reader) center(cfg config.Config, known bool) {
	m := r.stats.Counters
	r.table("events", "events", "created", cfg.MaxEvents, cfg.RetentionDays, "1")
	r.table("agent_events", "agent_events", "created", cfg.MaxEvents, cfg.RetentionDays, "1")
	r.table("ssh_lifecycle", "ssh_lifecycle", "created", cfg.SSHLifecycleMaxEvents, cfg.RetentionDays, "1")
	r.table("sessions", "sessions", "last_seen", 0, cfg.RetentionDays, "1")
	r.table("terminal_notifications", "notification_deliveries", "updated", 0, cfg.RetentionDays, "status IN ('delivered','canceled','retracted')")
	r.table("protected_notifications", "notification_deliveries", "updated", store.NotificationBacklogLimit, 0, "status NOT IN ('delivered','canceled','retracted')")
	r.table("notification_events", "notification_events", "created", 0, 0, "1")
	r.table("audit", "audit", "created", 0, 0, "1")
	r.put("nodes", r.number("SELECT COUNT(*) FROM nodes"), int64(cfg.MaxNodes), nil, nil)
	// Fixed write-side limits in store/decoys.go, store/cases.go and notify/notify.go.
	r.put("decoys", r.number("SELECT COUNT(*) FROM decoys"), 1000, nil, nil)
	r.put("investigations", r.number("SELECT COUNT(*) FROM investigation_cases"), 10000, nil, nil)
	m["case_assignment_changes"] = r.number("SELECT COUNT(*) FROM investigation_case_assignment_history")
	m["assignment_limit_per_case"] = store.MaxCaseAssignments
	m["cases_at_assignment_limit"] = r.number("SELECT COUNT(*) FROM investigation_case_assignments WHERE version>=?", store.MaxCaseAssignments)
	expired := r.number("SELECT COUNT(*) FROM evidence_access_requests WHERE expires<=?", r.now.Unix())
	r.put("evidence_requests", r.number("SELECT COUNT(*) FROM evidence_access_requests"), store.MaxEvidenceRequests, &expired, nil)
	r.put("connectors", r.number("SELECT COUNT(*) FROM connectors"), 20, nil, nil)
	m["notification_capacity_omissions"] = r.number("SELECT COALESCE(SUM(total),0) FROM notification_counters WHERE name='omitted_capacity'")
	m["dead_letters"] = r.number("SELECT COUNT(*) FROM notification_deliveries WHERE status='dead_letter'")
	m["encrypted_evidence"] = r.number("SELECT COUNT(*) FROM event_evidence")
	m["calls_today"] = r.number("SELECT COALESCE(SUM(calls),0) FROM budget WHERE day=?", r.now.Format(time.DateOnly))
	m["expired_budget_rows"] = r.number("SELECT COUNT(*) FROM budget WHERE day<?", r.now.AddDate(0, 0, -2).Format(time.DateOnly))
	m["paired"] = r.number("SELECT EXISTS(SELECT 1 FROM recovery_pair)")
	if known {
		// Prune first removes expired final deliveries, then orphaned notification events.
		cutoff := model.Epoch(r.now) - float64(cfg.RetentionDays*86400)
		m["expired_notification_events"] = r.number(`SELECT COUNT(*) FROM notification_events WHERE created<?1 AND id NOT IN
		(SELECT event_id FROM notification_deliveries WHERE updated>=?1 OR status NOT IN ('delivered','canceled','retracted'))`, cutoff)
		m["retention_days"] = int64(cfg.RetentionDays)
		m["retention_archive_required"] = 0
		if cfg.RetentionArchiveRequired {
			m["retention_archive_required"] = 1
		}
		m["minimum_disk_bytes"] = int64(cfg.MinimumDiskMB) << 20
		m["ssh_limit_per_node"] = int64(cfg.SSHLifecycleMaxEventsPerNode)
		m["nodes_at_ssh_limit"] = r.number(`SELECT COUNT(*) FROM (SELECT 1 FROM ssh_lifecycle l
			JOIN ssh_connections c ON c.id=l.connection_id GROUP BY c.node_id HAVING COUNT(*)>=?)`, cfg.SSHLifecycleMaxEventsPerNode)
		m["llm_daily_call_limit"] = int64(cfg.LLMDailyCalls)
	}
}

func (r *reader) outbox(limit int) {
	if r.number("SELECT COUNT(*) FROM outbox WHERE lane NOT IN ('ordinary','lifecycle')") != 0 {
		r.err = errVersion
		return
	}
	for _, lane := range []string{"ordinary", "lifecycle"} {
		r.table(lane, "outbox", "created", limit, 0, "lane='"+lane+"'")
		if r.err != nil {
			return
		}
		if r.stats.Buckets[lane].Count != r.number("SELECT depth FROM outbox_depth WHERE lane=?", lane) {
			r.err = errVersion
			return
		}
		r.stats.Counters[lane+"_deferred"] = r.number("SELECT COUNT(*) FROM outbox WHERE lane=? AND available_at>?", lane, model.Epoch(r.now))
		r.stats.Counters[lane+"_retry_attempts"] = r.number("SELECT COALESCE(SUM(attempts),0) FROM outbox WHERE lane=?", lane)
	}
	// These durable counters belong to the whole outbox, not separate lanes.
	r.stats.Counters["capacity_refusals"] = r.number("SELECT capacity_refusals FROM outbox_recovery WHERE id=1")
	r.stats.Counters["live_response_unavailable"] = r.number("SELECT live_response_unavailable FROM outbox_recovery WHERE id=1")
	r.stats.Counters["tracked_since_unix"] = r.number("SELECT CAST(tracked_since AS INTEGER) FROM outbox_recovery WHERE id=1")
}

func (r *reader) trials() {
	if r.err != nil {
		return
	}
	rows, err := r.db.QueryContext(r.ctx, "SELECT json_extract(manifest,'$.expires_at') FROM trials WHERE status='open'")
	if err != nil {
		r.err = err
		return
	}
	var open, due int64
	for rows.Next() {
		var raw string
		if r.err = rows.Scan(&raw); r.err != nil {
			break
		}
		expires, err := time.Parse(time.RFC3339Nano, raw)
		if err != nil {
			r.err = errVersion
			break
		}
		open++
		if !r.now.Before(expires) {
			due++
		}
	}
	if r.err = errors.Join(r.err, rows.Err(), rows.Close()); r.err != nil {
		return
	}
	r.put("open_trials", open, 0, &due, nil)
	r.table("trials", "trials", "created", 0, 0, "1")
	r.table("reports", "trial_reports", "created", 0, 0, "1")
	m := r.stats.Counters
	m["events"] = r.number("SELECT COUNT(*) FROM trial_events")
	m["events_per_trial"] = trialprotocol.MaxEventsPerTrial
	m["trials_at_limit"] = r.number("SELECT COUNT(*) FROM (SELECT 1 FROM trial_events GROUP BY trial_id HAVING COUNT(*)>=?)", trialprotocol.MaxEventsPerTrial)
}

func (r *reader) publicAI() {
	if r.err != nil {
		return
	}
	var day string
	var high int64
	r.err = r.db.QueryRowContext(r.ctx, "SELECT day,high_ns FROM budget_meta WHERE id=1").Scan(&day, &high)
	if r.err != nil {
		return
	}
	if day != time.Unix(0, high).UTC().Format(time.DateOnly) || day > r.now.Format(time.DateOnly) {
		r.err = errVersion
		return
	}
	count := r.number("SELECT COUNT(*) FROM budget_daily")
	var expired int64
	if day < r.now.Format(time.DateOnly) {
		expired = count
	}
	r.put("daily_subjects", count, 4096, &expired, nil)
	r.stats.Counters["daily_calls"] = r.number("SELECT COALESCE(SUM(calls),0) FROM budget_daily WHERE dimension='key' AND ?=?", day, r.now.Format(time.DateOnly))
	r.stats.Counters["daily_tokens"] = r.number("SELECT COALESCE(SUM(tokens),0) FROM budget_daily WHERE dimension='key' AND ?=?", day, r.now.Format(time.DateOnly))
	cutoff := max(r.now.UnixNano(), high) - int64(time.Minute)
	for _, category := range []string{"models", "inference"} {
		old := r.number("SELECT COUNT(*) FROM budget_window WHERE category=? AND latest_ns<=?", category, cutoff)
		r.put(category+"_window", r.number("SELECT COUNT(*) FROM budget_window WHERE category=?", category), 4096, &old, nil)
	}
}
