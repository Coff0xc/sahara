package regional

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/Coff0xc/sahara/internal/enterprise"
)

const eventQuery = `SELECT e.seq,e.event,e.content_digest,e.envelope,e.reply,e.session,COALESCE(x.session_ref,''),
 COALESCE(a.digest,''),COALESCE(o.event,''),COALESCE(p.digest,''),
 COALESCE(c.case_id,''),COALESCE(c.revision,0),COALESCE(c.state,''),
 COALESCE(r.event,''),COALESCE(r.epoch,0)
 FROM regional_events e
 LEFT JOIN regional_sessions x ON x.site=e.site AND x.session=e.session
 LEFT JOIN regional_audit a ON a.site=e.site AND a.seq=e.seq
 LEFT JOIN regional_audit p ON p.site=e.site AND p.seq=e.seq-1
 LEFT JOIN regional_outbox o ON o.site=e.site AND o.seq=e.seq
 LEFT JOIN regional_cases c ON c.site=e.site AND c.seq=e.seq
 LEFT JOIN regional_receipts r ON r.site=e.site AND r.seq=e.seq
 WHERE e.site=$1 `

type storedEvent struct {
	Result
	fp, digest, prior       string
	caseRevision, confirmed bool
	epoch                   int64
}

// Recheck the stored decision before every retry as well as during a full
// reconciliation. A syntactically valid but changed reply is not a replay.
func readEvent(row interface{ Scan(...any) error }, s enterprise.EventScope) (storedEvent, error) {
	var rec storedEvent
	var id, env, body, session, pending, receipt string
	var c CaseRevision
	var sessionRef string
	if err := row.Scan(&rec.Sequence, &id, &rec.fp, &env, &body, &session, &sessionRef, &rec.digest, &pending, &rec.prior, &c.ID, &c.Revision, &c.State, &receipt, &rec.epoch); err != nil {
		return rec, err
	}
	var amendment *CaseRevision
	if c != (CaseRevision{}) {
		amendment = &c
		rec.caseRevision = true
	}
	rec.confirmed = receipt != ""
	if len(sessionRef) != 64 || rec.Sequence < 1 || (rec.Sequence == 1) != (rec.prior == "") || pending != id ||
		(rec.confirmed && (receipt != id || rec.epoch < 1)) || !validCase(amendment) || !validID(id) ||
		json.Unmarshal([]byte(env), &rec.Event) != nil || rec.Event.ID != id || rec.Event.EventScope != s ||
		json.Unmarshal([]byte(body), &rec.Reply) != nil || rec.Reply.SessionID != session || !validReply(rec.Reply) ||
		rec.digest != chain(rec.prior, partition(s), s.Binding.Key(), rec.Sequence, rec.fp, env, body, sessionRef, amendment) {
		return storedEvent{}, ErrIntegrity
	}
	return rec, nil
}

// Check takes a consistent snapshot including every derived row. No original
// input, body or source identifier is exported in the comparison report.
func (l *Ledger) Check(ctx context.Context, s enterprise.EventScope) (Summary, error) {
	var fail Summary
	if !s.Valid() {
		return fail, enterprise.ErrScope
	}
	tx, err := l.begin(ctx, true)
	if err != nil {
		return fail, err
	}
	defer tx.Rollback()
	return l.check(ctx, tx, s, nil)
}

func (l *Ledger) check(ctx context.Context, tx *sql.Tx, s enterprise.EventScope, cut *Cut) (Summary, error) {
	var fail, report Summary
	var err error
	site := partition(s)
	var home, wantHead string
	var want, position, epoch int64
	err = tx.QueryRowContext(ctx, "SELECT home,seq,head,checkpoint,epoch FROM regional_sites WHERE site=$1", site).Scan(&home, &want, &wantHead, &position, &epoch)
	if errors.Is(err, sql.ErrNoRows) {
		var dangling bool
		err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM regional_events WHERE site=$1
 UNION ALL SELECT 1 FROM regional_sessions WHERE site=$1
 UNION ALL SELECT 1 FROM regional_audit WHERE site=$1
 UNION ALL SELECT 1 FROM regional_cases WHERE site=$1
 UNION ALL SELECT 1 FROM regional_outbox WHERE site=$1
 UNION ALL SELECT 1 FROM regional_receipts WHERE site=$1)`, site).Scan(&dangling)
		if err != nil {
			return fail, err
		}
		if dangling {
			return fail, ErrIntegrity
		}
		return fail, nil
	}
	if err != nil {
		return fail, err
	}
	if home != s.Binding.Key() {
		return fail, enterprise.ErrScope
	}
	if position < 0 || position > want {
		return fail, ErrIntegrity
	}
	rows, err := tx.QueryContext(ctx, eventQuery+"ORDER BY e.seq", site)
	if err != nil {
		return fail, err
	}
	defer rows.Close()
	// Reuse this consistent scan for handover. The event digest binds
	// the individual event and reply. Checkpoint alone does not prove
	// which worker generation acknowledged each preceding event.
	var head string
	if cut != nil {
		head = editHash([3]string{"sahara-regional-receipts-v1", site, home})
	}
	var priorEpoch int64
	for rows.Next() {
		rec, err := readEvent(rows, s)
		if err != nil {
			return fail, err
		}
		if rec.Sequence != report.Events+1 || rec.prior != report.Head || rec.confirmed != (rec.Sequence <= position) || rec.epoch > epoch {
			return fail, ErrIntegrity
		}
		if rec.caseRevision {
			report.CaseRevisions++
		}
		if !rec.confirmed {
			report.Pending++
		} else {
			if rec.epoch < priorEpoch {
				return fail, ErrIntegrity
			}
			if cut != nil {
				head = editHash(struct {
					Prior, Event, Digest string
					Sequence, Epoch      int64
				}{head, rec.Event.ID, rec.digest, rec.Sequence, rec.epoch})
			}
			priorEpoch = rec.epoch
		}
		report.Head = rec.digest
		report.Events++
	}
	if err = rows.Err(); err != nil {
		return fail, err
	}
	if report.Head != wantHead || report.Events != want {
		return fail, ErrIntegrity
	}
	const counts = `SELECT
 (SELECT count(*) FROM regional_events WHERE site=$1),
 (SELECT count(*) FROM regional_audit WHERE site=$1),
 (SELECT count(*) FROM regional_outbox WHERE site=$1),
 (SELECT count(*) FROM regional_receipts WHERE site=$1),
 (SELECT count(*) FROM regional_cases WHERE site=$1),
 (SELECT count(*) FROM regional_sessions WHERE site=$1),
 (SELECT count(DISTINCT session) FROM regional_events WHERE site=$1),
 (SELECT count(*) FROM regional_sessions s JOIN
 (SELECT session,COUNT(*) AS n,MAX(seq) AS last_seq FROM regional_events WHERE site=$1 GROUP BY session) e
 ON e.session=s.session AND e.n=s.received AND e.last_seq=s.latest WHERE s.site=$1)`
	var events, audits, pending, confirmed, cases, distinct, matched int64
	if err = tx.QueryRowContext(ctx, counts, site).Scan(&events, &audits, &pending, &confirmed, &cases, &report.Sessions, &distinct, &matched); err != nil {
		return fail, err
	}
	if events != want || audits != want || pending != want || confirmed != position || cases != report.CaseRevisions || distinct != report.Sessions || matched != distinct {
		return fail, ErrIntegrity
	}
	if cut != nil {
		cut.Position, cut.Epoch, cut.ReceiptHead = position, epoch, head
	}
	return report, nil
}
