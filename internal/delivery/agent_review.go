package delivery

import (
	"bytes"
	"context"
	"crypto/hmac"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"strconv"
	"time"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/insider"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/sqliteutil"
)

var ErrDeadReview = errors.New("agent dead-letter review unavailable or stale")
var ErrDeadRetry = errors.New("agent dead-letter manual requeue not eligible")

// OpenAgentReview never creates or migrates a database. Every mutating
// operation on this handle uses SQLite's immediate writer transaction.
func OpenAgentReview(ctx context.Context, cfg config.Config, readOnly bool) (*AgentOutbox, error) {
	path := filepath.Join(cfg.StateDir, "agent-outbox.db")
	if !cfg.AgentEnabled || cfg.Validate() != nil || cfg.RequireSecrets("agent") != nil || privatefile.CheckDirectory(cfg.StateDir) != nil || privatefile.CheckDatabase(path) != nil {
		return nil, ErrDeadReview
	}
	if f, err := privatefile.StatRegular(path); err != nil || f.Size() == 0 {
		return nil, ErrDeadReview
	}
	dsn, err := outboxReadDSN(path)
	if !readOnly {
		dsn, err = sqliteutil.DSN(path, url.Values{"mode": {"rw"}, "_pragma": {"busy_timeout(5000)", "synchronous(FULL)"}, "_txlock": {"immediate"}})
	}
	if err != nil {
		return nil, ErrDeadReview
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, ErrDeadReview
	}
	db.SetMaxOpenConns(1)
	o := &AgentOutbox{DB: db, Path: path, Limit: cfg.SpoolLimit, DeadLetterLimit: cfg.SpoolLimit}
	o.BindAgent(cfg)
	var tables int
	var mode string
	if len(o.binding) == 0 || db.QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&mode) != nil || mode != "wal" ||
		db.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE type='table' AND name IN('agent_outbox','agent_deadletter','agent_dispatch','agent_hold','agent_review')`).Scan(&tables) != nil || tables != 5 {
		db.Close()
		return nil, ErrDeadReview
	}
	return o, nil
}

type DeadItem struct {
	Ref         string `json:"ref,omitempty"`
	Unsupported bool   `json:"requires_offline_review,omitempty"`
	Reason      string `json:"reason"`
	Age         string `json:"age"`
	Candidate   bool   `json:"requires_center_review"`
}
type DeadPage struct {
	Summary AgentDeadSummary `json:"summary"`
	Held    int              `json:"held_pending"`
	Items   []DeadItem       `json:"items"`
	Next    string           `json:"next,omitempty"`
}
type ReviewEntry struct {
	Occurred int64  `json:"occurred"`
	Action   string `json:"action"`
	Ref      string `json:"ref,omitempty"`
	Digest   string `json:"archive_sha256,omitempty"`
}
type ReviewPage struct {
	Entries []ReviewEntry `json:"entries"`
	Next    string        `json:"next,omitempty"`
}

// Preserve bytes even for malformed JSON, embedded NUL and invalid UTF-8.
// Never return this representation from a UI or a logging endpoint.
type deadOriginal struct {
	ID      []byte  `json:"id"`
	Payload []byte  `json:"payload"`
	Reason  []byte  `json:"reason"`
	Created float64 `json:"created"`
	Failed  float64 `json:"failed"`
}
type deadArchive struct {
	Format   string       `json:"format"`
	Ref      string       `json:"ref"`
	Original deadOriginal `json:"original"`
}

const deadFormat = "sahara-agent-deadletter-v1"
const DeadArchiveLimit = 2 << 20

type deadRow struct {
	deadOriginal
	seq         int64
	stamp       string
	pending     bool
	unsupported bool
}

// Bound each SQLite value before it reaches Go. An oversized or malformed
// database row must not prevent review of the rest of the page.
const selectDead = `SELECT d.rowid,
 CASE WHEN length(CAST(d.id AS BLOB))<=1048576 THEN CAST(d.id AS BLOB) END,
 CASE WHEN length(CAST(d.payload AS BLOB))<=1048576 THEN CAST(d.payload AS BLOB) END,
 CASE WHEN length(CAST(d.reason AS BLOB))<=1048576 THEN CAST(d.reason AS BLOB) END,
 CASE WHEN typeof(d.created) IN ('real','integer') THEN d.created ELSE 0 END,
 CASE WHEN typeof(d.failed) IN ('real','integer') THEN d.failed ELSE 0 END,
 ifnull((SELECT stamp FROM agent_dispatch WHERE id=d.id AND stage='rejected' AND length(stamp)=64),''),
 EXISTS(SELECT 1 FROM agent_outbox WHERE id=d.id),
 d.id IS NULL OR typeof(d.created) NOT IN ('real','integer') OR typeof(d.failed) NOT IN ('real','integer') OR
 length(CAST(d.id AS BLOB))+length(CAST(d.payload AS BLOB))+length(CAST(d.reason AS BLOB))>1048576
 FROM agent_deadletter d `

func (r *deadRow) scan(s interface{ Scan(...any) error }) error {
	if s.Scan(&r.seq, &r.ID, &r.Payload, &r.Reason, &r.Created, &r.Failed, &r.stamp, &r.pending, &r.unsupported) != nil || r.seq <= 0 {
		return ErrDeadReview
	}
	return nil
}

func (o *AgentOutbox) ref(r deadRow) string {
	return fmt.Sprintf("%016x%x", r.seq, agentMAC(o.reviewKey, "row", r.seq, r.deadOriginal))
}
func (o *AgentOutbox) cursor(kind string, id int64) string {
	return fmt.Sprintf("%016x%x", id, agentMAC(o.reviewKey, kind, id))
}
func seqFor(ref string) (int64, error) {
	if len(ref) != 80 {
		return 0, ErrDeadReview
	}
	id, err := strconv.ParseInt(ref[:16], 16, 64)
	if err != nil || id < 1 {
		return 0, ErrDeadReview
	}
	return id, nil
}
func (o *AgentOutbox) after(kind, cursor string, limit int) (int64, error) {
	if len(o.reviewKey) == 0 || limit < 1 || limit > 50 {
		return 0, ErrDeadReview
	}
	if cursor == "" {
		return 0, nil
	}
	id, err := seqFor(cursor)
	if err != nil || o.cursor(kind, id) != cursor {
		return 0, ErrDeadReview
	}
	return id, nil
}

func (o *AgentOutbox) candidate(r deadRow, now time.Time) (insider.Action, bool) {
	if r.pending || string(r.Reason) != "control_422" || len(o.binding) == 0 ||
		r.Created <= 0 || r.Failed < r.Created || r.Failed > model.Epoch(now) || r.Failed < model.Epoch(now.Add(-10*time.Minute)) ||
		r.stamp != o.seal("rejected", string(r.ID), string(r.Payload), r.Created, r.Failed) {
		return insider.Action{}, false
	}
	a, err := decodeStoredAction(string(r.Payload))
	encoded, _ := json.Marshal(a)
	if err != nil || !bytes.Equal(encoded, r.Payload) || a.EventID != string(r.ID) || a.DecoyLocator != "" || a.Validate(now) != nil {
		return insider.Action{}, false
	}
	return a, true
}
func (o *AgentOutbox) item(r deadRow, now time.Time) DeadItem {
	if r.unsupported {
		return DeadItem{Unsupported: true, Reason: "other", Age: "unknown"}
	}
	_, ok := o.candidate(r, now)
	reason := string(r.Reason)
	switch reason {
	case "stored_payload_invalid", "control_400", "control_409", "control_422":
	default:
		reason = "other"
	}
	age := "older"
	switch elapsed := model.Epoch(now) - r.Failed; {
	case r.Failed <= 0 || elapsed < 0:
		age = "unknown"
	case elapsed < 3600:
		age = "under_hour"
	case elapsed < 86400:
		age = "under_day"
	}
	return DeadItem{Ref: o.ref(r), Reason: reason, Age: age, Candidate: ok}
}
func (o *AgentOutbox) ListDead(ctx context.Context, after string, limit int) (DeadPage, error) {
	id, err := o.after("dead", after, limit)
	if err != nil {
		return DeadPage{}, err
	}
	tx, err := o.DB.BeginTx(ctx, nil)
	if err != nil {
		return DeadPage{}, err
	}
	defer tx.Rollback()
	now := time.Now()
	summary, err := deadSummary(ctx, tx, now, o.deadLimit())
	if err != nil {
		return DeadPage{}, err
	}
	page := DeadPage{Summary: summary, Items: []DeadItem{}}
	if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM agent_hold").Scan(&page.Held); err != nil {
		return DeadPage{}, err
	}
	rows, err := tx.QueryContext(ctx, selectDead+" WHERE d.rowid>? ORDER BY d.rowid LIMIT ?", id, limit+1)
	if err != nil {
		return DeadPage{}, err
	}
	defer rows.Close()
	for rows.Next() {
		if len(page.Items) == limit {
			page.Next = o.cursor("dead", id)
			break
		}
		var r deadRow
		if err = r.scan(rows); err != nil {
			return DeadPage{}, err
		}
		page.Items = append(page.Items, o.item(r, now))
		id = r.seq
	}
	if err = errors.Join(rows.Err(), rows.Close()); err != nil {
		return DeadPage{}, err
	}
	return page, nil
}

func (o *AgentOutbox) readOriginal(ctx context.Context, db deadReader, ref string) (deadRow, error) {
	id, err := seqFor(ref)
	if err != nil || len(o.reviewKey) == 0 {
		return deadRow{}, ErrDeadReview
	}
	var r deadRow
	if err = r.scan(db.QueryRowContext(ctx, selectDead+" WHERE d.rowid=?", id)); err != nil || r.unsupported || !hmac.Equal([]byte(ref), []byte(o.ref(r))) {
		return deadRow{}, ErrDeadReview
	}
	return r, nil
}

// ArchiveOriginal must be fed directly into an authenticated encrypted writer.
func (o *AgentOutbox) ArchiveOriginal(ctx context.Context, ref string) ([]byte, error) {
	r, err := o.readOriginal(ctx, o.DB, ref)
	if err != nil {
		return nil, err
	}
	return json.Marshal(deadArchive{deadFormat, ref, r.deadOriginal})
}

// VerifyDeadOriginal validates only the private envelope. A damaged action is
// still a valid archive. Identity and current row checks take place on resolve.
func VerifyDeadOriginal(raw []byte) (string, error) {
	var doc deadArchive
	if len(raw) > DeadArchiveLimit || json.Unmarshal(raw, &doc) != nil || doc.Format != deadFormat {
		return "", ErrDeadReview
	}
	if _, err := seqFor(doc.Ref); err != nil {
		return "", err
	}
	if _, err := hex.DecodeString(doc.Ref); err != nil {
		return "", ErrDeadReview
	}
	canonical, err := json.Marshal(doc)
	if err != nil || !bytes.Equal(canonical, raw) {
		return "", ErrDeadReview
	}
	return doc.Ref, nil
}

func (o *AgentOutbox) recordReview(ctx context.Context, tx *sql.Tx, action, ref, digest, marker string) error {
	entry := ReviewEntry{Occurred: time.Now().Unix(), Action: action, Ref: ref, Digest: digest}
	result, err := tx.ExecContext(ctx, `INSERT INTO agent_review(occurred,action,ref,digest,marker,signature) VALUES(?,?,?,?,?,'')`, entry.Occurred, action, ref, digest, marker)
	if err != nil {
		return err
	}
	seq, err := result.LastInsertId()
	if err != nil {
		return err
	}
	stamp := hex.EncodeToString(agentMAC(o.reviewKey, "audit", seq, entry, marker))
	_, err = tx.ExecContext(ctx, "UPDATE agent_review SET signature=? WHERE seq=?", stamp, seq)
	return err
}
func (o *AgentOutbox) auditEntry(s interface{ Scan(...any) error }) (int64, ReviewEntry, error) {
	var id int64
	var entry ReviewEntry
	var marker, stamp string
	if s.Scan(&id, &entry.Occurred, &entry.Action, &entry.Ref, &entry.Digest, &marker, &stamp) != nil ||
		stamp != hex.EncodeToString(agentMAC(o.reviewKey, "audit", id, entry, marker)) {
		return 0, ReviewEntry{}, ErrDeadReview
	}
	return id, entry, nil
}

const selectReviews = "SELECT seq,occurred,action,ref,digest,marker,signature FROM agent_review "

func (o *AgentOutbox) ListAgentReviews(ctx context.Context, after string, limit int) (ReviewPage, error) {
	id, err := o.after("audit", after, limit)
	if err != nil {
		return ReviewPage{}, err
	}
	rows, err := o.DB.QueryContext(ctx, selectReviews+"WHERE seq>? ORDER BY seq LIMIT ?", id, limit+1)
	if err != nil {
		return ReviewPage{}, err
	}
	defer rows.Close()
	page := ReviewPage{Entries: []ReviewEntry{}}
	for rows.Next() {
		if len(page.Entries) == limit {
			page.Next = o.cursor("audit", id)
			break
		}
		seq, entry, err := o.auditEntry(rows)
		if err != nil {
			return ReviewPage{}, err
		}
		page.Entries = append(page.Entries, entry)
		id = seq
	}
	return page, rows.Err()
}

func (o *AgentOutbox) RecordAgentArchive(ctx context.Context, ref, digest string) error {
	if _, err := hex.DecodeString(digest); err != nil || len(digest) != 64 {
		return ErrDeadReview
	}
	tx, err := o.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = o.readOriginal(ctx, tx, ref); err != nil {
		return err
	}
	if err = o.recordReview(ctx, tx, "archive", ref, digest, ""); err != nil {
		return err
	}
	return tx.Commit()
}

// A read-only central check happens outside the SQLite writer lock. The short
// transaction rechecks the source, provenance, queue and signed archive receipt.
type AgentPreflight func(ctx context.Context, eventID string, observedAt float64) error

func (o *AgentOutbox) ResolveDead(ctx context.Context, ref, digest, decision string, original []byte, preflight AgentPreflight) error {
	if decision != "retire" && decision != "requeue" {
		return ErrDeadReview
	}
	r, err := o.readOriginal(ctx, o.DB, ref)
	if err != nil {
		return err
	}
	check, _ := json.Marshal(deadArchive{deadFormat, ref, r.deadOriginal})
	if !bytes.Equal(original, check) {
		return ErrDeadReview
	}
	receipt := func(db deadReader) error {
		_, _, err := o.auditEntry(db.QueryRowContext(ctx, selectReviews+"WHERE action='archive' AND ref=? AND digest=? ORDER BY seq DESC LIMIT 1", ref, digest))
		return err
	}
	if receipt(o.DB) != nil {
		return ErrDeadReview
	}
	var validated time.Time
	if decision == "requeue" {
		a, ok := o.candidate(r, time.Now())
		if !ok || preflight == nil || preflight(ctx, a.EventID, a.ObservedAt) != nil {
			return ErrDeadRetry
		}
		validated = time.Now()
	}
	tx, err := o.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	r, err = o.readOriginal(ctx, tx, ref)
	if err != nil || receipt(tx) != nil {
		return ErrDeadReview
	}
	id := string(r.ID)
	marker := o.marker(id)
	if decision == "requeue" {
		if _, ok := o.candidate(r, time.Now()); !ok || time.Since(validated) > 3*time.Second {
			return ErrDeadRetry
		}
		var n int
		if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM agent_outbox").Scan(&n); err != nil {
			return err
		}
		if n >= o.Limit {
			return ErrQueueFull
		}
		var seen bool
		if err = tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM agent_review WHERE marker=? AND action IN ('retire','requeue'))", marker).Scan(&seen); err != nil {
			return err
		}
		if seen {
			return ErrDeadRetry
		}
	}
	if r.pending {
		// Retiring the blocked record never authorizes a second payload
		// under the same ID. Move that source to quarantine in its turn.
		if err = o.hold(ctx, tx, id, "stored_payload_invalid", model.Epoch(time.Now())); err != nil {
			return err
		}
	} else {
		if _, err = tx.ExecContext(ctx, "DELETE FROM agent_dispatch WHERE id=?", id); err != nil {
			return err
		}
	}
	if decision == "requeue" {
		if err = o.insertAction(ctx, tx, id, string(r.Payload), r.Created, "manual"); err != nil {
			return err
		}
	}
	result, err := tx.ExecContext(ctx, "DELETE FROM agent_deadletter WHERE rowid=?", r.seq)
	if err != nil {
		return err
	}
	if n, e := result.RowsAffected(); e != nil || n != 1 {
		return ErrDeadReview
	}
	if err = o.recordReview(ctx, tx, decision, ref, digest, marker); err != nil {
		return err
	}
	return tx.Commit()
}
