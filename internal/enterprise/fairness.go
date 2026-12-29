package enterprise

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"path/filepath"
	"slices"
	"time"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/sqliteutil"
	_ "modernc.org/sqlite"
)

var ErrFairness = errors.New("invalid or conflicting local review work")

type ReviewLimits struct {
	Jobs      int `json:"jobs"`
	Calls     int `json:"selector_calls"`
	RoundMS   int `json:"round_ms"`
	TimeoutMS int `json:"timeout_ms"`
}

type FairRule struct {
	Slot     int    `json:"slot"`
	Version  int    `json:"version"`
	Category string `json:"category"`
	Quota    int    `json:"quota"`
	Daily    int    `json:"daily_selector_limit"`
}

type FairQueue struct {
	db     *sql.DB
	scope  EventScope
	limits ReviewLimits
}

const fairSchema = `
CREATE TABLE fair_home(scope TEXT PRIMARY KEY,limits BLOB NOT NULL,next_slot INTEGER NOT NULL,next_call INTEGER NOT NULL,round INTEGER NOT NULL,clock INTEGER NOT NULL);
CREATE TABLE fair_rules(slot INTEGER NOT NULL,version INTEGER NOT NULL,category TEXT NOT NULL,quota INTEGER NOT NULL,daily INTEGER NOT NULL,scan INTEGER NOT NULL,active INTEGER NOT NULL,mode TEXT NOT NULL,note TEXT NOT NULL,input INTEGER NOT NULL DEFAULT 0,PRIMARY KEY(slot,version));
CREATE UNIQUE INDEX fair_active ON fair_rules(slot) WHERE active=1;
CREATE TABLE fair_events(seq INTEGER PRIMARY KEY,event TEXT UNIQUE NOT NULL,task TEXT NOT NULL,revision INTEGER NOT NULL,category TEXT NOT NULL,proof TEXT NOT NULL,received INTEGER NOT NULL,signal TEXT NOT NULL,UNIQUE(task,revision));
CREATE TABLE fair_work(slot INTEGER NOT NULL,version INTEGER NOT NULL,seq INTEGER NOT NULL REFERENCES fair_events(seq),task TEXT NOT NULL,revision INTEGER NOT NULL,state TEXT NOT NULL,reason TEXT NOT NULL DEFAULT '',failure TEXT NOT NULL DEFAULT '',decision TEXT NOT NULL DEFAULT '',round INTEGER NOT NULL DEFAULT 0,reserved INTEGER NOT NULL DEFAULT 0,day INTEGER NOT NULL DEFAULT 0,deadline INTEGER NOT NULL DEFAULT 0,started INTEGER NOT NULL DEFAULT 0,PRIMARY KEY(slot,version,task,revision),FOREIGN KEY(slot,version) REFERENCES fair_rules(slot,version),UNIQUE(slot,version,seq));
CREATE TRIGGER fair_admitted AFTER INSERT ON fair_work BEGIN
 UPDATE fair_rules SET input=input+1 WHERE slot=NEW.slot AND version=NEW.version;
END;
CREATE INDEX fair_ready ON fair_work(slot,version,state,seq);
CREATE INDEX fair_claim ON fair_work(state,deadline);
CREATE INDEX fair_daily ON fair_work(slot,day) WHERE reserved=1;
`

func (b ReviewLimits) valid() bool {
	return b.Jobs >= 1 && b.Jobs <= 256 && b.Calls >= 0 && b.Calls <= b.Jobs && b.RoundMS >= 10 && b.RoundMS <= 10000 && b.TimeoutMS > 0 && b.TimeoutMS <= b.RoundMS
}

// The scope and round budgets are immutable for a lab file. Only an explicit
// initialization may create one. This database is never the control store.
func OpenFairQueue(ctx context.Context, dir string, s EventScope, initial *ReviewLimits) (*FairQueue, error) {
	if !s.Valid() || s.Tenant != "synthetic" || calendarDirectory(dir) != nil || initial != nil && !initial.valid() {
		return nil, ErrFairness
	}
	path := filepath.Join(dir, "sahara-review-lab.db")
	if initial != nil {
		if err := privatefile.EnsureStateDatabase(path); err != nil {
			return nil, err
		}
	} else if _, err := privatefile.StatRegular(path); err != nil {
		return nil, err
	}
	if err := privatefile.CheckDatabase(path); err != nil {
		return nil, err
	}
	dsn, err := sqliteutil.DSN(path, url.Values{"mode": {"rw"}, "_pragma": {"foreign_keys(ON)", "busy_timeout(3000)", "synchronous(FULL)"}, "_txlock": {"immediate"}})
	if err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	ready := false
	defer func() {
		if !ready {
			db.Close()
		}
	}()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var n int
	if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_schema").Scan(&n); err != nil {
		return nil, err
	}
	if n != 0 && initial != nil {
		return nil, ErrFairness
	}
	if n == 0 && initial != nil {
		if _, err = tx.ExecContext(ctx, fairSchema); err != nil {
			return nil, err
		}
		raw, _ := json.Marshal(initial)
		if _, err = tx.ExecContext(ctx, "INSERT INTO fair_home VALUES(?,?,1,1,0,0)", digest(s), raw); err != nil {
			return nil, err
		}
	}
	var raw []byte
	var limits ReviewLimits
	if tx.QueryRowContext(ctx, "SELECT limits FROM fair_home WHERE scope=?", digest(s)).Scan(&raw) != nil ||
		!strictMaterial(raw, &limits) || !limits.valid() || initial != nil && limits != *initial {
		return nil, ErrFairness
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	// Only opt a newly initialized, private lab queue into WAL after its
	// schema and scope have committed. Never change a reopened legacy
	// queue or a different database, even on a failed initialization.
	if initial != nil {
		if err = activateFairWAL(ctx, db); err != nil {
			return nil, err
		}
	}
	ready = true
	return &FairQueue{db, s, limits}, nil
}

// A concurrent status reader can arrive between the schema commit and the
// exclusive lock required by journal_mode. A lock upgrade may report BUSY
// immediately, even with busy_timeout. Retry only that idempotent pragma,
// never schema creation, admission or a transaction with side effects.
func activateFairWAL(parent context.Context, db *sql.DB) error {
	ctx, cancel := context.WithTimeout(parent, 3*time.Second)
	defer cancel()
	const sqliteBusy = 5
	for delay := 5 * time.Millisecond; ; delay = min(2*delay, 100*time.Millisecond) {
		if err := ctx.Err(); err != nil {
			return err
		}
		var journal string
		err := db.QueryRowContext(ctx, "PRAGMA journal_mode=WAL").Scan(&journal)
		if err == nil {
			var sync int
			if err = db.QueryRowContext(ctx, "PRAGMA synchronous").Scan(&sync); err != nil {
				return err
			}
			if journal != "wal" || sync != 2 {
				return ErrFairness
			}
			return nil
		}
		var code interface{ Code() int }
		if !errors.As(err, &code) || code.Code()&0xff != sqliteBusy {
			return err
		}
		if err = waitFair(ctx, time.Now().Add(delay)); err != nil {
			return err
		}
	}
}

func (q *FairQueue) Close() error { return q.db.Close() }

type fairEvent struct {
	id, task, category, proof, signal string
	received                          int64
	revision                          int
}

func classifyReview(w ClassificationWindow, samples []ClassificationSample, now time.Time) ([]fairEvent, error) {
	report, err := ClassifyEvents(w, samples, now)
	if err != nil || report.Quarantined > 0 || len(report.Gaps) > 0 || report.MonitorFailures > 0 || w.Scope.Tenant != "synthetic" {
		return nil, ErrFairness
	}
	byID := map[string]ClassificationSample{}
	for _, row := range samples {
		e := row.Activity
		if row.Authority != nil || e.Origin != "exercise" && e.Origin != "test" || e.ObjectRevision < 1 || e.Received.Before(e.Observed) {
			return nil, ErrFairness
		}
		id := e.Observation.EventID.String()
		if _, found := byID[id]; !found {
			byID[id] = row
		}
	}
	var events []fairEvent
	for _, group := range report.Groups {
		for _, ref := range group.Index {
			sample := byID[ref.EventID]
			e := sample.Activity
			key := digest([3]string{e.Observation.SensorID, e.Observation.SessionKey, group.Code})
			// Receipt time and redelivery identifiers cannot create chargeable
			// work. A changed fact for the same task revision is a conflict.
			sample.Activity.Received = time.Time{}
			sample.Activity.Observation.EventID = [16]byte{}
			signals, err := json.Marshal(e.Observation.Signals)
			if err != nil {
				return nil, err
			}
			events = append(events, fairEvent{ref.EventID, key, group.Category, digest(sample), string(signals), ref.Received.UnixMilli(), e.ObjectRevision})
		}
	}
	slices.SortStableFunc(events, func(a, b fairEvent) int {
		if a.received < b.received {
			return -1
		}
		if b.received < a.received {
			return 1
		}
		return 0
	})
	return events, nil
}

func (q *FairQueue) Ingest(ctx context.Context, w ClassificationWindow, samples []ClassificationSample, now time.Time) error {
	if q.scope != w.Scope {
		return ErrScope
	}
	events, err := classifyReview(w, samples, now)
	if err != nil {
		return err
	}
	return q.enqueue(ctx, events)
}

func (q *FairQueue) enqueue(ctx context.Context, events []fairEvent) error {
	tx, err := q.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, e := range events {
		result, err := tx.ExecContext(ctx, "INSERT INTO fair_events(event,task,revision,category,proof,received,signal) VALUES(?,?,?,?,?,?,?) ON CONFLICT DO NOTHING", e.id, e.task, e.revision, e.category, e.proof, e.received, e.signal)
		if err != nil {
			return err
		}
		if n, err := result.RowsAffected(); err != nil {
			return err
		} else if n == 0 {
			var bad int
			if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM fair_events WHERE (event=? OR (task=? AND revision=?)) AND (proof<>? OR task<>? OR revision<>? OR event<>?)", e.id, e.task, e.revision, e.proof, e.task, e.revision, e.id).Scan(&bad); err != nil || bad != 0 {
				return ErrFairness
			}
		}
	}
	var end int
	if err = tx.QueryRowContext(ctx, "SELECT coalesce(max(seq),0) FROM fair_events").Scan(&end); err != nil || end > 100000 {
		return ErrFairness
	}
	// Drive the rowid range from each active rule. Otherwise SQLite can
	// rebuild an automatic category index over all prior events per input.
	if _, err = tx.ExecContext(ctx, `INSERT INTO fair_work(slot,version,seq,task,revision,state)
        SELECT r.slot,r.version,e.seq,e.task,e.revision,'waiting'
        FROM fair_rules r CROSS JOIN fair_events e NOT INDEXED
        WHERE r.active=1 AND e.seq>r.scan AND e.category=r.category`); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "UPDATE fair_rules SET scan=? WHERE active=1", end); err != nil {
		return err
	}
	return tx.Commit()
}

func (q *FairQueue) Change(ctx context.Context, r FairRule, mode, note string) error {
	if r.Slot < 1 || r.Slot > 8 || r.Version < 1 || r.Version > 64 || r.Quota < 1 || r.Quota > 64 || r.Daily < 0 || r.Daily > 100000 ||
		!slices.Contains(classificationCategories[:], r.Category) || !slices.Contains([]string{"resume", "recheck", "skip"}, mode) ||
		mode == "skip" && !calendarLabel(note) || mode != "skip" && note != "" {
		return ErrFairness
	}
	tx, err := q.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var old, scan, blocked int
	var category string
	err = tx.QueryRowContext(ctx, "SELECT version,category FROM fair_rules WHERE slot=? AND active=1", r.Slot).Scan(&old, &category)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if r.Version != old+1 || mode != "skip" && old != 0 && category != r.Category {
		return ErrFairness
	}
	if err = tx.QueryRowContext(ctx, "SELECT coalesce(max(seq),0) FROM fair_events").Scan(&scan); err != nil {
		return err
	}
	// A first rule must explicitly include history or explain its exclusion.
	if old == 0 && scan > 0 && mode == "resume" {
		return ErrFairness
	}
	if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM fair_work WHERE slot=? AND state IN ('running','failed')", r.Slot).Scan(&blocked); err != nil || blocked != 0 {
		return ErrFairness
	}
	if _, err = tx.ExecContext(ctx, "UPDATE fair_rules SET active=0 WHERE slot=?", r.Slot); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO fair_rules VALUES(?,?,?,?,?,?,1,?,?,0)", r.Slot, r.Version, r.Category, r.Quota, r.Daily, scan, mode, note); err != nil {
		return err
	}
	switch mode {
	case "resume":
		_, err = tx.ExecContext(ctx, `INSERT INTO fair_work(slot,version,seq,task,revision,state)
            SELECT slot,?,seq,task,revision,'waiting' FROM fair_work WHERE slot=? AND version=? AND state='waiting'`, r.Version, r.Slot, old)
	case "recheck":
		_, err = tx.ExecContext(ctx, `INSERT INTO fair_work(slot,version,seq,task,revision,state)
            SELECT ?,?,seq,task,revision,'waiting' FROM fair_events WHERE category=?`, r.Slot, r.Version, r.Category)
	case "skip":
		if old == 0 {
			_, err = tx.ExecContext(ctx, `INSERT INTO fair_work(slot,version,seq,task,revision,state,reason)
                SELECT ?,?,seq,task,revision,'skipped',? FROM fair_events WHERE category=?`, r.Slot, r.Version, note, r.Category)
		}
	}
	if err != nil {
		return err
	}
	state, reason := "transferred", mode
	if mode == "skip" {
		state, reason = "skipped", note
	}
	if _, err = tx.ExecContext(ctx, "UPDATE fair_work SET state=?,reason=? WHERE slot=? AND version=? AND state='waiting'", state, reason, r.Slot, old); err != nil {
		return err
	}
	return tx.Commit()
}

type FairRequest struct {
	Source     string                 `json:"source"`
	Action     string                 `json:"action"`
	Scope      *EventScope            `json:"scope,omitempty"`
	Limits     *ReviewLimits          `json:"limits,omitempty"`
	Rule       *FairRule              `json:"rule,omitempty"`
	Mode       string                 `json:"mode,omitempty"`
	Note       string                 `json:"note,omitempty"`
	Window     *ClassificationWindow  `json:"window,omitempty"`
	Samples    []ClassificationSample `json:"samples,omitempty"`
	Resolution *FairResolution        `json:"resolution,omitempty"`
}

// Require an exact wire shape to reject aliases, nulls and ignored fields.
func ReadFairRequest(in io.Reader) (FairRequest, error) {
	raw, err := io.ReadAll(io.LimitReader(in, (1<<20)+1))
	var r FairRequest
	if err != nil || !strictMaterial(raw, &r) || r.Source != "synthetic" {
		return FairRequest{}, ErrFairness
	}
	if (r.Action == "exercise" || r.Action == "exercise-paced") && r.Scope == nil {
		if digest(r) == digest(FairRequest{Source: r.Source, Action: r.Action}) {
			return r, nil
		}
		return FairRequest{}, ErrFairness
	}
	if r.Scope == nil || !r.Scope.Valid() || r.Scope.Tenant != "synthetic" {
		return FairRequest{}, ErrFairness
	}
	switch r.Action {
	case "init", "change", "ingest", "tick", "resolve", "status":
	default:
		return FairRequest{}, ErrFairness
	}
	if (r.Action == "init") != (r.Limits != nil) || (r.Action == "change") != (r.Rule != nil) ||
		(r.Action == "change") != (r.Mode != "") || (r.Mode == "skip") != (r.Note != "") ||
		(r.Action == "ingest") != (r.Window != nil) || (r.Action == "ingest") != (len(r.Samples) > 0) ||
		(r.Action == "resolve") != (r.Resolution != nil) {
		return FairRequest{}, ErrFairness
	}
	return r, nil
}
