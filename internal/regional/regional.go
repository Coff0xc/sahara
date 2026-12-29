// Package regional implements the isolated shadow ledger used to compare two
// transaction engines. It never dispatches work or changes a live control DB.
package regional

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strconv"
	"unicode/utf8"

	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/google/uuid"
)

type Backend string

const (
	SQLite   Backend = "sqlite"
	Postgres Backend = "postgres"
)

var (
	ErrLayout    = errors.New("unrecognized regional shadow schema")
	ErrConflict  = errors.New("event fingerprint or case revision conflict")
	ErrIntegrity = errors.New("regional records do not reconcile")
)

type Ledger struct {
	db      *sql.DB
	backend Backend
	writer  Writer
}
type CaseRevision struct {
	ID       string `json:"id"`
	Revision int64  `json:"revision"`
	State    string `json:"state"`
}
type Commit struct {
	Input     enterprise.EventInput
	Authority enterprise.EventAuthority
	Reply     model.Reply
	Case      *CaseRevision
}
type Result struct {
	Event    enterprise.EventEnvelope
	Reply    model.Reply
	Sequence int64
	Replayed bool
}
type Summary struct {
	Events, Sessions, CaseRevisions, Pending int64
	Head                                     string
}

// Event chain domain stays stable across the additive control migration.
const version = "sahara-regional-shadow-v2"
const layoutVersion = "sahara-regional-shadow-v3"

var schema = []string{
	"CREATE TABLE regional_format(id INTEGER PRIMARY KEY CHECK(id=1), version TEXT NOT NULL, layout TEXT NOT NULL)",
	`CREATE TABLE regional_sites(site TEXT PRIMARY KEY, home TEXT NOT NULL, seq BIGINT NOT NULL, head TEXT NOT NULL,
 worker TEXT NOT NULL DEFAULT '', epoch BIGINT NOT NULL DEFAULT 0, deadline_ms BIGINT NOT NULL DEFAULT 0,
 checkpoint BIGINT NOT NULL DEFAULT 0 CHECK(checkpoint>=0 AND checkpoint<=seq))`,
	`CREATE TABLE regional_events(site TEXT NOT NULL REFERENCES regional_sites(site), seq BIGINT NOT NULL,
 event TEXT NOT NULL, content_digest TEXT NOT NULL, envelope TEXT NOT NULL, reply TEXT NOT NULL, session TEXT NOT NULL,
 PRIMARY KEY(site,event), UNIQUE(site,seq))`,
	`CREATE TABLE regional_sessions(site TEXT NOT NULL, session TEXT NOT NULL, session_ref TEXT NOT NULL, received BIGINT NOT NULL, latest BIGINT NOT NULL,
 PRIMARY KEY(site,session), UNIQUE(site,session_ref), FOREIGN KEY(site,latest) REFERENCES regional_events(site,seq))`,
	`CREATE TABLE regional_cases(site TEXT NOT NULL, case_id TEXT NOT NULL, revision BIGINT NOT NULL, state TEXT NOT NULL,
 seq BIGINT NOT NULL, PRIMARY KEY(site,case_id,revision), UNIQUE(site,seq), FOREIGN KEY(site,seq) REFERENCES regional_events(site,seq))`,
	`CREATE TABLE regional_audit(site TEXT NOT NULL, seq BIGINT NOT NULL, digest TEXT NOT NULL,
 PRIMARY KEY(site,seq), FOREIGN KEY(site,seq) REFERENCES regional_events(site,seq))`,
	`CREATE TABLE regional_receipts(site TEXT NOT NULL, seq BIGINT NOT NULL, event TEXT NOT NULL, epoch BIGINT NOT NULL,
 PRIMARY KEY(site,seq), FOREIGN KEY(site,seq) REFERENCES regional_events(site,seq))`,
	`CREATE TABLE regional_outbox(site TEXT NOT NULL, seq BIGINT NOT NULL, event TEXT NOT NULL,
 PRIMARY KEY(site,seq), FOREIGN KEY(site,seq) REFERENCES regional_events(site,seq))`,
}

var controlSchema = []string{
	"ALTER TABLE regional_sites ADD COLUMN controlled INTEGER NOT NULL DEFAULT 0 CHECK(controlled IN (0,1))",
	`CREATE TABLE regional_control(site TEXT PRIMARY KEY REFERENCES regional_sites(site),owner TEXT NOT NULL,term BIGINT NOT NULL,
 target TEXT NOT NULL,revision BIGINT NOT NULL,plan TEXT NOT NULL,trial TEXT NOT NULL,rules BIGINT NOT NULL,head TEXT NOT NULL)`,
	`CREATE TABLE regional_edits(site TEXT NOT NULL REFERENCES regional_control(site), revision BIGINT NOT NULL,
 operation TEXT NOT NULL, request TEXT NOT NULL, result TEXT NOT NULL, PRIMARY KEY(site,revision), UNIQUE(site,operation))`,
}

// Open owns neither db nor its lifetime. Bootstrap must run before admitting
// workers, on a dedicated empty database/schema. Never upgrade a control DB.
func Open(ctx context.Context, db *sql.DB, b Backend) (*Ledger, error) {
	if db == nil || b != SQLite && b != Postgres {
		return nil, ErrLayout
	}
	q := "SELECT name FROM sqlite_schema WHERE type IN ('table','view') AND name NOT GLOB 'sqlite_*' ORDER BY name"
	if b == Postgres {
		q = "SELECT table_name FROM information_schema.tables WHERE table_schema=current_schema() ORDER BY table_name"
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	allowed := map[string]bool{"regional_control": true, "regional_edits": true, "regional_format": true, "regional_sites": true, "regional_events": true, "regional_sessions": true, "regional_cases": true, "regional_audit": true, "regional_outbox": true, "regional_receipts": true}
	for rows.Next() {
		var name string
		if err = rows.Scan(&name); err != nil {
			return nil, err
		}
		if !allowed[name] {
			return nil, ErrLayout
		}
		delete(allowed, name)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	fresh := len(allowed) == len(schema)+2
	if fresh {
		for _, stmt := range schema {
			if _, err = tx.ExecContext(ctx, stmt); err != nil {
				return nil, err
			}
		}
	} else {
		legacy := len(allowed) == 2 && allowed["regional_control"] && allowed["regional_edits"]
		if len(allowed) != 0 && !legacy {
			return nil, ErrLayout
		}
		var v, saved string
		layout, err := schemaDigest(ctx, tx, b)
		if err != nil {
			return nil, err
		}
		if err = tx.QueryRowContext(ctx, "SELECT version,layout FROM regional_format WHERE id=1").Scan(&v, &saved); err != nil || saved != layout || (legacy && v != version) || (!legacy && v != layoutVersion) {
			return nil, ErrLayout
		}
		if !legacy {
			if err = tx.Commit(); err != nil {
				return nil, err
			}
			return &Ledger{db: db, backend: b}, nil
		}
	}
	// Only a verified disposable v2 ledger can reach this in-place migration.
	// The marker and DDL commit in the same transaction.
	for _, stmt := range controlSchema {
		if _, err = tx.ExecContext(ctx, stmt); err != nil {
			return nil, err
		}
	}
	layout, err := schemaDigest(ctx, tx, b)
	if err != nil {
		return nil, err
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO regional_format(id,version,layout) VALUES(1,$1,$2) ON CONFLICT(id) DO UPDATE SET version=excluded.version,layout=excluded.layout", layoutVersion, layout); err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	return &Ledger{db: db, backend: b}, nil
}

func partition(s enterprise.EventScope) string {
	return s.Tenant + "/" + s.Site + "/" + s.Lineage
}
func validID(raw string) bool {
	id, err := uuid.Parse(raw)
	return err == nil && id != uuid.Nil && raw == id.String()
}
func validCase(c *CaseRevision) bool {
	return c == nil || (validID(c.ID) && c.Revision > 0 && (c.State == "open" || c.State == "closed" || c.State == "revoked"))
}

// Each component is length-delimited. The digest detects divergence during
// replay. This chain is not a replacement for the signed production audit.
func chain(prior, site, home string, seq int64, fp, envelope, reply, sessionRef string, c *CaseRevision) string {
	amendment := ""
	if c != nil {
		amendment = c.ID + "/" + strconv.FormatInt(c.Revision, 10) + "/" + c.State
	}
	h := sha256.New()
	for _, part := range []string{version, prior, site, home, strconv.FormatInt(seq, 10), fp, envelope, reply, sessionRef, amendment} {
		h.Write([]byte(strconv.Itoa(len(part)) + ":"))
		h.Write([]byte(part))
	}
	return hex.EncodeToString(h.Sum(nil))
}

func (l *Ledger) begin(ctx context.Context, read bool) (*sql.Tx, error) {
	var opts *sql.TxOptions
	if l.backend == Postgres {
		opts = &sql.TxOptions{Isolation: sql.LevelReadCommitted}
		if read {
			opts = &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true}
		}
	}
	return l.db.BeginTx(ctx, opts)
}

func validReply(v model.Reply) bool {
	return v.Validate() == nil && validID(v.SessionID) && utf8.ValidString(v.Body) && utf8.ValidString(v.ScenarioVersion)
}

// Accept reuses E09's verified observation and fingerprint. Only the first
// delivery's receiver-assigned time, decision, case and reply take effect.
func (l *Ledger) Accept(ctx context.Context, s enterprise.EventScope, in Commit) (Result, error) {
	return l.accept(ctx, s, in, nil)
}

func (l *Ledger) accept(ctx context.Context, s enterprise.EventScope, in Commit, expected *int64) (Result, error) {
	var zero Result
	r, err := enterprise.NewEventLedger(1).RecordVerified(s, in.Input, in.Authority)
	if err != nil {
		return zero, err
	}
	if in.Input.Observation.Lifecycle != nil || !validReply(in.Reply) || !validCase(in.Case) {
		return zero, enterprise.ErrEvent
	}
	env, err := json.Marshal(r.Event)
	if err != nil {
		return zero, err
	}
	body, err := json.Marshal(in.Reply)
	if err != nil || len(body) > 1<<20 {
		return zero, enterprise.ErrEvent
	}
	tx, err := l.begin(ctx, false)
	if err != nil {
		return zero, err
	}
	defer tx.Rollback()
	site := partition(s)
	// The first statement acquires SQLite's writer. PostgreSQL additionally
	// locks the single home row so different sites can advance independently.
	if _, err = tx.ExecContext(ctx, `INSERT INTO regional_sites(site,home,seq,head) VALUES($1,$2,0,'') ON CONFLICT(site) DO NOTHING`, site, s.Binding.Key()); err != nil {
		return zero, err
	}
	q := "SELECT home,seq,head,controlled FROM regional_sites WHERE site=$1"
	if l.backend == Postgres {
		q += " FOR UPDATE"
	}
	var home, prev string
	var last, controlled int64
	if err = tx.QueryRowContext(ctx, q, site).Scan(&home, &last, &prev, &controlled); err != nil {
		return zero, err
	}
	if home != s.Binding.Key() {
		return zero, enterprise.ErrScope
	}
	cfg, err := l.verifyWriter(ctx, tx, s, controlled)
	if err != nil {
		return zero, err
	}
	old, err := readEvent(tx.QueryRowContext(ctx, eventQuery+"AND e.event=$2", site, r.Event.ID), s)
	if err == nil {
		if old.Sequence > last || (old.Sequence == last && old.digest != prev) {
			return zero, ErrIntegrity
		}
		if old.fp != r.ContentDigest {
			return zero, ErrConflict
		}
		old.Replayed = true
		return old.Result, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return zero, err
	}
	if expected != nil && cfg.Revision != *expected {
		return zero, ErrConflict
	}
	// A v23 session belongs to exactly one (sensor, session key) pair.
	// Keep only a site-scoped digest. Never retain the raw key in the shadow.
	o := in.Input.Observation
	material, err := json.Marshal([3]string{site, o.SensorID, o.SessionKey})
	if err != nil {
		return zero, err
	}
	sum := sha256.Sum256(material)
	sessionRef := hex.EncodeToString(sum[:])
	var collision bool
	err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM regional_sessions
 WHERE site=$1 AND ((session=$2 AND session_ref<>$3) OR (session<>$2 AND session_ref=$3)))`, site, in.Reply.SessionID, sessionRef).Scan(&collision)
	if err != nil {
		return zero, err
	}
	if collision {
		return zero, ErrConflict
	}
	seq := last + 1
	if seq <= 0 {
		return zero, ErrIntegrity
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO regional_events(site,seq,event,content_digest,envelope,reply,session) VALUES($1,$2,$3,$4,$5,$6,$7)`, site, seq, r.Event.ID, r.ContentDigest, string(env), string(body), in.Reply.SessionID); err != nil {
		return zero, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO regional_sessions(site,session,received,latest,session_ref) VALUES($1,$2,1,$3,$4)
 ON CONFLICT(site,session) DO UPDATE SET received=regional_sessions.received+1,latest=excluded.latest`, site, in.Reply.SessionID, seq, sessionRef); err != nil {
		return zero, err
	}
	if c := in.Case; c != nil {
		var current int64
		if err = tx.QueryRowContext(ctx, "SELECT COALESCE(MAX(revision),0) FROM regional_cases WHERE site=$1 AND case_id=$2", site, c.ID).Scan(&current); err != nil {
			return zero, err
		}
		if c.Revision != current+1 {
			return zero, ErrConflict
		}
		if _, err = tx.ExecContext(ctx, "INSERT INTO regional_cases(site,case_id,revision,state,seq) VALUES($1,$2,$3,$4,$5)", site, c.ID, c.Revision, c.State, seq); err != nil {
			return zero, err
		}
	}
	head := chain(prev, site, home, seq, r.ContentDigest, string(env), string(body), sessionRef, in.Case)
	if _, err = tx.ExecContext(ctx, "INSERT INTO regional_audit(site,seq,digest) VALUES($1,$2,$3)", site, seq, head); err != nil {
		return zero, err
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO regional_outbox(site,seq,event) VALUES($1,$2,$3)", site, seq, r.Event.ID); err != nil {
		return zero, err
	}
	changed, err := tx.ExecContext(ctx, "UPDATE regional_sites SET seq=$1,head=$2 WHERE site=$3 AND seq=$4", seq, head, site, last)
	if err != nil {
		return zero, err
	}
	if n, err := changed.RowsAffected(); err != nil || n != 1 {
		return zero, ErrConflict
	}
	if err = tx.Commit(); err != nil {
		return zero, err
	}
	return Result{Event: r.Event, Reply: in.Reply, Sequence: seq}, nil
}
