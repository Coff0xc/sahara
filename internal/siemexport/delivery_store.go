package siemexport

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"time"

	"github.com/Coff0xc/sahara/internal/siem"
	"github.com/google/uuid"
)

const deliverySchema = `
CREATE TABLE IF NOT EXISTS delivery_target(
 id INTEGER PRIMARY KEY CHECK(id=1), destination TEXT NOT NULL, channel TEXT NOT NULL, auth_ref TEXT NOT NULL,
 registered INTEGER NOT NULL DEFAULT 0, throttle INTEGER NOT NULL DEFAULT 0
) STRICT;
CREATE TABLE IF NOT EXISTS delivery_jobs(
 event_id TEXT PRIMARY KEY, page INTEGER NOT NULL, pos INTEGER NOT NULL, state TEXT NOT NULL DEFAULT 'ready',
 ticket TEXT NOT NULL DEFAULT '', tries INTEGER NOT NULL DEFAULT 0, checks INTEGER NOT NULL DEFAULT 0,
 due INTEGER NOT NULL DEFAULT 0, ack INTEGER NOT NULL DEFAULT -1, ack_started INTEGER NOT NULL DEFAULT 0, reason TEXT NOT NULL DEFAULT '',
 http_code INTEGER NOT NULL DEFAULT 0, item_code INTEGER NOT NULL DEFAULT 0, updated INTEGER NOT NULL DEFAULT 0,
 UNIQUE(page,pos)
) STRICT;
CREATE INDEX IF NOT EXISTS delivery_due ON delivery_jobs(state,due,page,pos);
CREATE INDEX IF NOT EXISTS delivery_ticket ON delivery_jobs(ticket);
CREATE TABLE IF NOT EXISTS delivery_history(
 id INTEGER PRIMARY KEY, page INTEGER NOT NULL,pos INTEGER NOT NULL,state TEXT NOT NULL,reason TEXT NOT NULL,
 http_code INTEGER NOT NULL,item_code INTEGER NOT NULL,ack INTEGER NOT NULL,updated INTEGER NOT NULL
) STRICT;`

var (
	errDestination = errors.New("receiver binding does not match this export or pending HEC acknowledgments")
	errReview      = errors.New("check delivery-status and reconcile the affected records before retrying")
)

type job struct {
	id, ticket         string
	page               int64
	pos, tries, checks int
	ack                int64
	payload            []byte
}

type batch struct {
	jobs    []job
	channel string
}

func (l *ledger) bind(ctx context.Context, r *receiver) (string, error) {
	tx, err := l.db.BeginTx(ctx, nil)
	if err != nil {
		return "", errLocal
	}
	defer tx.Rollback()
	target := digest([]byte(r.base))
	var tables int
	if tx.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_schema WHERE type='table' AND name IN ('delivery_target','delivery_jobs','delivery_history')").Scan(&tables) != nil || tables != 0 && tables != 3 {
		return "", errLocal
	}
	if tables == 0 {
		if _, err := tx.ExecContext(ctx, deliverySchema); err != nil {
			return "", errLocal
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO delivery_target(id,destination,channel,auth_ref) VALUES(1,?,?,'')", target, uuid.NewString()); err != nil {
			return "", errLocal
		}
	}
	var bound, channel, authRef string
	if tx.QueryRowContext(ctx, "SELECT destination,channel,auth_ref FROM delivery_target WHERE id=1").Scan(&bound, &channel, &authRef) != nil ||
		!validStream(channel) {
		return "", errLocal
	}
	if bound != target {
		return "", errDestination
	}
	// A positive poll identifies only the channel and ACK number. Reusing a
	// number on that channel cannot prove a second submission was received.
	// Legacy histories lack channel identifiers, so conservatively reserve
	// all prior ACKs until the next authenticated channel rotation.
	if r.format == "splunk" {
		var present bool
		if tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE type='table' AND name='delivery_channel_ack')").Scan(&present) != nil {
			return "", errLocal
		}
		if !present {
			if _, err := tx.ExecContext(ctx, `CREATE TABLE delivery_channel_ack(ack INTEGER PRIMARY KEY CHECK(ack>=0)) STRICT;
 INSERT INTO delivery_channel_ack SELECT DISTINCT ack FROM delivery_history WHERE ack>=0`); err != nil {
				return "", errLocal
			}
		}
	}
	// A poll with a different HEC token cannot establish the original receipt.
	// Rotate the channel only after all previous ACKs have been reconciled.
	if r.format == "splunk" && authRef != digest([]byte(channel+r.auth)) {
		var count int
		if tx.QueryRowContext(ctx, "SELECT count(*) FROM delivery_jobs WHERE state IN ('sending','ack','review')").Scan(&count) != nil {
			return "", errLocal
		}
		if count != 0 {
			return "", errDestination
		}
		channel = uuid.NewString()
		if _, err := tx.ExecContext(ctx, "DELETE FROM delivery_channel_ack"); err != nil {
			return "", errLocal
		}
		if _, err := tx.ExecContext(ctx, "UPDATE delivery_target SET channel=?,auth_ref=? WHERE id=1", channel, digest([]byte(channel+r.auth))); err != nil {
			return "", errLocal
		}
	}
	if tx.Commit() != nil {
		return "", errLocal
	}
	return channel, nil
}

// Decode only the known local format and require a byte-for-byte canonical
// round trip. Arbitrary files, extra metadata and changed targets cannot be
// used as a request body even if they resemble a supported segment.
func readSegment(ctx context.Context, tx *sql.Tx, dir, format string, page int64) ([]job, error) {
	var checksum string
	var added int
	var size int64
	if tx.QueryRowContext(ctx, "SELECT added,size,digest FROM pages WHERE id=? AND pending IS NULL", page).Scan(&added, &size, &checksum) != nil ||
		added <= 0 || added > 500 || size <= 0 || size > maxSegmentBytes {
		return nil, errLocal
	}
	raw, err := readPrivate(filepath.Join(dir, segmentName(page)), size)
	if err != nil || int64(len(raw)) != size || digest(raw) != checksum {
		return nil, errLocal
	}
	return decodeSegment(format, page, added, raw)
}

func decodeSegment(format string, page int64, added int, raw []byte) ([]job, error) {
	if !validFormat(format) || added < 1 || added > 500 || len(raw) == 0 || len(raw) > maxSegmentBytes || raw[len(raw)-1] != '\n' {
		return nil, errLocal
	}
	lines := bytes.Split(raw[:len(raw)-1], []byte("\n"))
	step := 1
	if format == "elastic" {
		step = 2
	}
	if len(lines) != step*added {
		return nil, errLocal
	}
	jobs := make([]job, 0, added)
	var canonical bytes.Buffer
	encoder := json.NewEncoder(&canonical)
	for i := range added {
		var event siem.Event
		if format == "elastic" || format == "ecs" {
			if json.Unmarshal(lines[(i+1)*step-1], &event) != nil {
				return nil, errLocal
			}
		} else {
			var frame struct {
				Event siem.Event `json:"event"`
			}
			if json.Unmarshal(lines[i], &frame) != nil {
				return nil, errLocal
			}
			event = frame.Event
		}
		start := canonical.Len()
		if !siem.ValidExternal(event) || encode(encoder, format, event) != nil || canonical.Len() > len(raw) {
			return nil, errLocal
		}
		jobs = append(jobs, job{id: event.Event.ID, page: page, pos: i + 1, payload: raw[start:canonical.Len()]})
	}
	if !bytes.Equal(canonical.Bytes(), raw) {
		return nil, errLocal
	}
	return jobs, nil
}

func (l *ledger) register(ctx context.Context, r Report) error {
	for {
		complete, err := l.registerPage(ctx, r)
		if err != nil || complete {
			return err
		}
	}
}

func (l *ledger) registerPage(ctx context.Context, r Report) (bool, error) {
	if !l.available() {
		return false, errLocal
	}
	tx, err := l.db.BeginTx(ctx, nil)
	if err != nil {
		return false, errLocal
	}
	defer tx.Rollback()
	var current, added int64
	if tx.QueryRowContext(ctx, "SELECT registered FROM delivery_target WHERE id=1").Scan(&current) != nil {
		return false, errLocal
	}
	if current >= r.Pages {
		return true, nil
	}
	page := current + 1
	if tx.QueryRowContext(ctx, "SELECT added FROM pages WHERE id=? AND pending IS NULL", page).Scan(&added) != nil {
		return false, errLocal
	}
	if added > 0 {
		jobs, err := readSegment(ctx, tx, l.dir, r.Format, page)
		if err != nil {
			return false, err
		}
		for _, j := range jobs {
			res, err := tx.ExecContext(ctx, "INSERT INTO delivery_jobs(event_id,page,pos) SELECT event_id,?,? FROM seen WHERE event_id=?", page, j.pos, j.id)
			if err != nil {
				return false, errLocal
			}
			if n, err := res.RowsAffected(); err != nil || n != 1 {
				return false, errLocal
			}
		}
	}
	if _, err := tx.ExecContext(ctx, "UPDATE delivery_target SET registered=? WHERE id=1", page); err != nil || tx.Commit() != nil {
		return false, errLocal
	}
	return page == r.Pages, nil
}

// Reserve a delivery before network I/O. An interrupted write cannot safely
// be reissued. A lost ACK query may only be retried as another query.
func (l *ledger) claim(ctx context.Context, format, channel string, rate int) (batch, time.Duration, error) {
	var empty batch
	if !l.available() {
		return empty, 0, errLocal
	}
	tx, err := l.db.BeginTx(ctx, nil)
	if err != nil {
		return empty, 0, errLocal
	}
	defer tx.Rollback()
	now := time.Now().UnixMilli()
	var throttle int64
	if tx.QueryRowContext(ctx, "SELECT throttle FROM delivery_target WHERE id=1 AND channel=?", channel).Scan(&throttle) != nil {
		return empty, 0, errDestination
	}
	if _, err := tx.ExecContext(ctx, `UPDATE delivery_jobs SET state=CASE WHEN ack<0 OR checks>=6 THEN 'review' ELSE 'ack' END,
 reason='interrupted',updated=?,due=0 WHERE state='sending' AND due<=?`, now, now); err != nil {
		return empty, 0, errLocal
	}
	var blocked int
	if _, err := tx.ExecContext(ctx, `UPDATE delivery_jobs SET state='review',reason='ack_unresolved',updated=?,due=0
 WHERE state='ack' AND (ack_started<=? OR ack_started>?)`, now, now-300000, now); err != nil {
		return empty, 0, errLocal
	}
	if tx.QueryRowContext(ctx, `SELECT count(*) FROM delivery_jobs WHERE state IN ('sending','review')
 OR state='failed' AND (reason IN ('authorization','refused') OR item_code IN (401,403))`).Scan(&blocked) != nil {
		return empty, 0, errLocal
	}
	if blocked > 0 {
		if tx.Commit() != nil {
			return empty, 0, errLocal
		}
		return empty, 0, errReview
	}
	var page, due int64
	err = tx.QueryRowContext(ctx, `SELECT page,due FROM delivery_jobs WHERE state IN ('ready','retry','ack')
 ORDER BY CASE state WHEN 'ack' THEN 0 ELSE 1 END,due,page,pos LIMIT 1`).Scan(&page, &due)
	if errors.Is(err, sql.ErrNoRows) {
		return empty, 0, nil
	}
	if err != nil {
		return empty, 0, errLocal
	}
	if delay := max(due, throttle) - now; delay > 0 {
		return empty, time.Duration(delay) * time.Millisecond, nil
	}
	parts, err := readSegment(ctx, tx, l.dir, format, page)
	if err != nil {
		return empty, 0, err
	}
	limit := 100
	if format == "splunk" {
		limit = 1
	}
	rows, err := tx.QueryContext(ctx, `SELECT event_id,pos,tries,checks,ack FROM delivery_jobs
 WHERE page=? AND state IN ('ready','retry','ack') AND due<=? ORDER BY CASE state WHEN 'ack' THEN 0 ELSE 1 END,pos LIMIT ?`, page, now, limit)
	if err != nil {
		return empty, 0, errLocal
	}
	defer rows.Close()
	b := batch{channel: channel}
	for rows.Next() {
		j := job{page: page, ticket: uuid.NewString()}
		if rows.Scan(&j.id, &j.pos, &j.tries, &j.checks, &j.ack) != nil || j.pos < 1 || j.pos > len(parts) || parts[j.pos-1].id != j.id ||
			j.ack >= 0 && format != "splunk" {
			return empty, 0, errLocal
		}
		j.payload = parts[j.pos-1].payload
		if j.ack < 0 {
			j.tries++
		} else {
			j.checks++
		}
		b.jobs = append(b.jobs, j)
	}
	if rows.Err() != nil || len(b.jobs) == 0 {
		return empty, 0, errLocal
	}
	for _, j := range b.jobs {
		if _, err := tx.ExecContext(ctx, "UPDATE delivery_jobs SET state='sending',ticket=?,due=?,tries=?,checks=?,updated=? WHERE event_id=?",
			j.ticket, now+120000, j.tries, j.checks, now, j.id); err != nil {
			return empty, 0, errLocal
		}
	}
	if _, err := tx.ExecContext(ctx, "UPDATE delivery_target SET throttle=? WHERE id=1", now+int64((60000+rate-1)/rate)); err != nil || tx.Commit() != nil {
		return empty, 0, errLocal
	}
	return b, 0, nil
}

const historySQL = `INSERT INTO delivery_history(page,pos,state,reason,http_code,item_code,ack,updated)
 SELECT page,pos,state,reason,http_code,item_code,ack,updated FROM delivery_jobs WHERE ticket=?`

func (l *ledger) settle(ctx context.Context, b batch, res receipt) error {
	if !l.available() {
		return errLocal
	}
	tx, err := l.db.BeginTx(ctx, nil)
	if err != nil {
		return errLocal
	}
	defer tx.Rollback()
	now := time.Now().UnixMilli()
	stop := false
	for i, j := range b.jobs {
		v := res.items[i]
		if v.state == "ack" && j.ack < 0 {
			claimed, err := tx.ExecContext(ctx, "INSERT INTO delivery_channel_ack(ack) VALUES(?) ON CONFLICT(ack) DO NOTHING", v.ack)
			if err != nil {
				return errLocal
			}
			n, err := claimed.RowsAffected()
			if err != nil {
				return errLocal
			}
			if n == 0 {
				v.state, v.reason = "review", "ack_reused"
			}
		}
		var due int64
		if v.state == "retry" || v.state == "ack" {
			delay := backoff(res.retryAfter, max(j.tries-1, j.checks, 0))
			switch {
			case v.state == "ack" && (j.checks >= 6 || delay < 0):
				v.state, v.reason = "review", "ack_unresolved"
			case v.state == "retry" && (j.tries >= 5 || delay < 0):
				v.state, v.reason = "failed", "retry_exhausted"
			default:
				due = now + delay.Milliseconds()
				if v.state == "retry" {
					if _, err := tx.ExecContext(ctx, "UPDATE delivery_target SET throttle=MAX(throttle,?) WHERE id=1", due); err != nil {
						return errLocal
					}
				}
			}
		}
		if v.state == "review" || v.reason == "authorization" || v.reason == "refused" || v.code == 401 || v.code == 403 {
			stop = true
		}
		result, err := tx.ExecContext(ctx, `UPDATE delivery_jobs SET state=?,reason=?,due=?,http_code=?,item_code=?,ack=?,updated=?,
 ack_started=CASE WHEN ack<0 AND ?>=0 THEN ? ELSE ack_started END
 WHERE state='sending' AND event_id=? AND ticket=?`, v.state, v.reason, due, res.httpCode, v.code, v.ack, now, v.ack, now, j.id, j.ticket)
		if err != nil {
			return errLocal
		}
		if n, err := result.RowsAffected(); err != nil || n != 1 {
			return errLocal
		}
		if _, err := tx.ExecContext(ctx, historySQL, j.ticket); err != nil {
			return errLocal
		}
	}
	if tx.Commit() != nil {
		return errLocal
	}
	if stop {
		return errReview
	}
	return nil
}

func (l *ledger) resolve(ctx context.Context, ticket, decision string) error {
	tx, err := l.db.BeginTx(ctx, nil)
	if err != nil {
		return errLocal
	}
	defer tx.Rollback()
	next := "manual"
	if decision == "retry" {
		next = "ready"
	}
	now := time.Now().UnixMilli()
	res, err := tx.ExecContext(ctx, `UPDATE delivery_jobs SET state=?,reason=?,tries=0,checks=0,due=0,updated=?
 WHERE ticket=? AND (state IN ('failed','review','ack') OR state='sending' AND due<=?)`, next, "operator_"+decision, now, ticket, now)
	if err != nil {
		return errLocal
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return errReview
	}
	if _, err := tx.ExecContext(ctx, historySQL, ticket); err != nil {
		return errLocal
	}
	if _, err := tx.ExecContext(ctx, "UPDATE delivery_jobs SET ack=-1,ticket='' WHERE ticket=?", ticket); err != nil || tx.Commit() != nil {
		return errLocal
	}
	return nil
}
