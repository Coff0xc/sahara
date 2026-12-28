package siemexport

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

type DeliveryConfig struct {
	Directory, URL, ReceiverIP, CredentialFile, CAFile string
	Rate, MaxRequests                                  int
	ReviewID, Decision                                 string
}

type ReceiverResult struct {
	Page     int64  `json:"page"`
	Position int    `json:"position"`
	State    string `json:"state"`
	Reason   string `json:"reason"`
	HTTP     int    `json:"http_status,omitempty"`
	ItemCode int    `json:"item_status,omitempty"`
	Ack      *int64 `json:"ack_id,omitempty"`
	Updated  int64  `json:"updated_ms"`
	ReviewID string `json:"review_id,omitempty"`
}

type DeliveryReport struct {
	State       string           `json:"state"`
	Format      string           `json:"format,omitempty"`
	Receiver    string           `json:"receiver_sha256,omitempty"`
	Local       int64            `json:"local_events"`
	Unscheduled int64            `json:"not_scheduled"`
	Ready       int64            `json:"ready"`
	Sending     int64            `json:"sending"`
	Retry       int64            `json:"retry"`
	AwaitingAck int64            `json:"awaiting_ack"`
	Confirmed   int64            `json:"receiver_confirmed"`
	Manual      int64            `json:"manually_confirmed"`
	Failed      int64            `json:"failed"`
	Review      int64            `json:"review"`
	Next        int64            `json:"next_attempt_ms,omitempty"`
	Requests    int              `json:"requests_this_run"`
	Last        *ReceiverResult  `json:"last_receipt,omitempty"`
	Issues      []ReceiverResult `json:"first_unresolved,omitempty"`
}

func (l *ledger) deliverySummary(ctx context.Context, r Report) (DeliveryReport, error) {
	bad := DeliveryReport{State: "error"}
	if !l.available() {
		return bad, errLocal
	}
	tx, err := l.db.BeginTx(ctx, nil)
	if err != nil {
		return bad, errLocal
	}
	defer tx.Rollback()
	d := DeliveryReport{Format: r.Format, Local: r.Events, Unscheduled: r.Events, State: "not_configured"}
	var present int
	if tx.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_schema WHERE type='table' AND name='delivery_target'").Scan(&present) != nil {
		return bad, errLocal
	}
	if present == 0 {
		return d, nil
	}
	var throttle, next, registered int64
	if tx.QueryRowContext(ctx, `SELECT destination,throttle,
 (SELECT COALESCE(sum(added),0) FROM pages WHERE id<=registered AND pending IS NULL),
 (SELECT COALESCE(sum(added),0) FROM pages WHERE pending IS NULL)
 FROM delivery_target WHERE id=1`).Scan(&d.Receiver, &throttle, &registered, &d.Local) != nil ||
		!digestPattern.MatchString(d.Receiver) {
		return bad, errLocal
	}
	d.Unscheduled = d.Local
	now := time.Now().UnixMilli()
	rows, err := tx.QueryContext(ctx, `SELECT CASE WHEN state='sending' AND due<=? THEN 'review' ELSE state END,
 count(*),min(due) FROM delivery_jobs GROUP BY 1`, now)
	if err != nil {
		return bad, errLocal
	}
	defer rows.Close()
	states := map[string]*int64{"ready": &d.Ready, "sending": &d.Sending, "retry": &d.Retry, "ack": &d.AwaitingAck, "confirmed": &d.Confirmed, "manual": &d.Manual, "failed": &d.Failed, "review": &d.Review}
	for rows.Next() {
		var state string
		var count, due int64
		if rows.Scan(&state, &count, &due) != nil || states[state] == nil {
			return bad, errLocal
		}
		*states[state] = count
		d.Unscheduled -= count
		if state == "ack" || state == "sending" {
			next = due
		}
		if state == "retry" && next == 0 {
			next = due
		}
	}
	if rows.Err() != nil || d.Unscheduled < 0 || d.Local-d.Unscheduled != registered {
		return bad, errLocal
	}
	if d.Ready > 0 && d.AwaitingAck == 0 && d.Sending == 0 {
		next = 0
	}
	if d.Ready+d.Sending+d.Retry+d.AwaitingAck > 0 {
		d.Next = max(next, throttle)
	}
	res, err := tx.QueryContext(ctx, `SELECT page,pos,CASE WHEN state='sending' THEN 'review' ELSE state END,
 CASE WHEN state='sending' THEN 'interrupted' ELSE reason END,http_code,item_code,ack,updated,ticket FROM delivery_jobs
 WHERE state IN ('review','failed','ack') OR state='sending' AND due<=? ORDER BY updated,page,pos LIMIT 20`, now)
	if err != nil {
		return bad, errLocal
	}
	defer res.Close()
	for res.Next() {
		var v ReceiverResult
		var id int64
		if res.Scan(&v.Page, &v.Position, &v.State, &v.Reason, &v.HTTP, &v.ItemCode, &id, &v.Updated, &v.ReviewID) != nil ||
			!validStream(v.ReviewID) || !safeReason(v.Reason) {
			return bad, errLocal
		}
		if id >= 0 {
			v.Ack = &id
		}
		d.Issues = append(d.Issues, v)
	}
	if res.Err() != nil {
		return bad, errLocal
	}
	var v ReceiverResult
	var id int64
	err = tx.QueryRowContext(ctx, `SELECT page,pos,state,reason,http_code,item_code,ack,updated FROM delivery_history
 WHERE state='confirmed' ORDER BY id DESC LIMIT 1`).Scan(&v.Page, &v.Position, &v.State, &v.Reason, &v.HTTP, &v.ItemCode, &id, &v.Updated)
	if err == nil {
		if !safeReason(v.Reason) {
			return bad, errLocal
		}
		if id >= 0 {
			v.Ack = &id
		}
		d.Last = &v
	} else if !errors.Is(err, sql.ErrNoRows) {
		return bad, errLocal
	}
	switch {
	case d.Failed+d.Review > 0:
		d.State = "needs_review"
	case d.Sending > 0:
		d.State = "in_flight"
	case d.Unscheduled+d.Ready+d.Retry+d.AwaitingAck > 0:
		d.State = "pending"
	default:
		d.State = "settled"
	}
	return d, nil
}

func safeReason(reason string) bool {
	switch reason {
	case "request_error", "ack_unavailable", "transport_unknown", "ack_authorization", "authorization",
		"refused", "invalid_receipt", "ack_pending", "hec_ack", "rate_limited", "hec_no_ack",
		"hec_accepted", "bulk_index", "shard_failure", "bulk_rejected", "bulk_busy",
		"ack_unresolved", "ack_reused", "retry_exhausted", "interrupted", "operator_received", "operator_retry":
		return true
	}
	return false
}

func DeliveryStatus(ctx context.Context, dir string) (DeliveryReport, error) {
	bad := DeliveryReport{State: "error"}
	l, err := openLedger(ctx, dir, "", "", true)
	if err != nil {
		return bad, err
	}
	defer l.db.Close()
	var r Report
	if err := l.inspect(ctx, true, &r); err != nil {
		return bad, err
	}
	return l.deliverySummary(ctx, r)
}

// Deliver is intentionally distinct from Pull. Review decisions are local
// operations and never send a request in the same invocation.
func Deliver(ctx context.Context, c DeliveryConfig) (DeliveryReport, error) {
	bad := DeliveryReport{State: "error"}
	manual := c.ReviewID != "" || c.Decision != ""
	if c.Directory == "" || manual && (c.URL != "" || c.ReceiverIP != "" || c.CredentialFile != "" || c.CAFile != "" ||
		!validStream(c.ReviewID) || c.Decision != "received" && c.Decision != "retry") ||
		!manual && (c.MaxRequests < 1 || c.MaxRequests > 1000 || c.Rate < 1 || c.Rate > 120) {
		return bad, errors.New("invalid SIEM delivery options")
	}
	l, err := openLedger(ctx, c.Directory, "", "", false)
	if err != nil {
		return bad, err
	}
	defer l.db.Close()
	var report Report
	if err := l.inspect(ctx, true, &report); err != nil {
		return bad, err
	}
	if report.Pending || report.Format != "elastic" && report.Format != "splunk" {
		return bad, errors.New("require a complete verified elastic or splunk export")
	}
	var requests int
	if manual {
		err = l.resolve(ctx, c.ReviewID, c.Decision)
	} else {
		r, e := newReceiver(c, report.Format, report.Origin)
		if e != nil {
			return bad, e
		}
		defer r.client.CloseIdleConnections()
		channel, e := l.bind(ctx, r)
		if e != nil {
			return bad, e
		}
		if err := l.register(ctx, report); err != nil {
			return bad, err
		}
		if _, err := l.deliverySummary(ctx, report); err != nil {
			return bad, err
		}
		for requests < c.MaxRequests {
			b, delay, e := l.claim(ctx, r.format, channel, c.Rate)
			if e != nil {
				err = e
				break
			}
			if len(b.jobs) == 0 {
				if delay <= 0 || delay > 3*time.Second {
					break
				}
				if err = wait(ctx, delay); err != nil {
					break
				}
				continue
			}
			requests++
			res := r.send(ctx, b.jobs, b.channel)
			finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			err = l.settle(finish, b, res)
			cancel()
			if err != nil || ctx.Err() != nil {
				break
			}
		}
	}
	end, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	d, e := l.deliverySummary(end, report)
	if e != nil {
		return bad, e
	}
	d.Requests = requests
	if !manual && (d.Failed+d.Review) > 0 && err == nil {
		err = errReview
	}
	if errors.Is(ctx.Err(), context.Canceled) && errors.Is(err, context.Canceled) {
		err = nil
		d.State = "stopped"
	}
	return d, err
}
