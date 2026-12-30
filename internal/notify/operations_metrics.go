package notify

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/Coff0xc/sahara/internal/store"
)

func aggregatePayload(payload string, count int, window, seconds int64) ([]byte, error) {
	if count <= 1 {
		return []byte(payload), nil
	}
	var original map[string]json.RawMessage
	if err := json.Unmarshal([]byte(payload), &original); err != nil || original == nil {
		return nil, errors.New("invalid notification envelope")
	}
	start := window * seconds
	raw, err := json.Marshal(struct {
		Count int   `json:"event_count"`
		Start int64 `json:"window_start"`
		End   int64 `json:"window_end"`
	}{count, start, start + seconds})
	if err != nil {
		return nil, err
	}
	original["aggregation"] = raw
	return json.Marshal(original)
}

func recordMailOutcome(ctx context.Context, tx *sql.Tx, errorClass string) error {
	outcome := strings.TrimPrefix(errorClass, "smtp_")
	if outcome == "" {
		outcome = "accepted"
	}
	if err := store.IncrementNotificationCounter(ctx, tx, "route:"+MailConnectorID+":mail_"+outcome, 1); err != nil {
		return err
	}
	return store.IncrementNotificationCounter(ctx, tx, "mail_"+outcome, 1)
}

func recordDeliveryOutcome(ctx context.Context, tx *sql.Tx, status, errorClass string, code int, delay float64) error {
	switch status {
	case "delivered":
		delay = math.Max(0, delay)
		_, err := tx.ExecContext(ctx, `UPDATE notification_latency SET samples=samples+1,total=total+?1,
 le1=le1+(?1<=1),le5=le5+(?1<=5),le30=le30+(?1<=30),le120=le120+(?1<=120),le600=le600+(?1<=600) WHERE id=1`, delay)
		return err
	case "pending":
		return store.IncrementNotificationCounter(ctx, tx, "retried", 1)
	case "dead_letter":
		reason := "transport"
		switch {
		case strings.HasPrefix(errorClass, "smtp_"):
			reason = "smtp"
		case strings.HasPrefix(errorClass, "handoff_"):
			reason = "handoff"
		case strings.HasPrefix(errorClass, "wecom_"):
			reason = "wecom"
		case errorClass == "payload_invalid":
			reason = "payload"
		case errorClass == "key_unavailable":
			reason = "key"
		case errorClass == "unexpected_receipt":
			reason = "receipt"
		case code == 408 || code == 429 || code >= 500:
			reason = "temporary_http"
		case code != 0:
			reason = "permanent_http"
		}
		return store.IncrementNotificationCounter(ctx, tx, "dead_letter_"+reason, 1)
	default:
		return nil
	}
}

// MetricLines deliberately limits labels to fixed outcome names. The counts
// and buckets survive a restart and are independent of retained queue rows.
func (value *Manager) MetricLines(ctx context.Context) ([]string, error) {
	result := []string{}
	err := value.Store.Read(ctx, func(tx *sql.Tx) error {
		tallies := map[string]int64{}
		rows, err := tx.QueryContext(ctx, "SELECT name,total FROM notification_counters")
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var name string
			var total int64
			if err := rows.Scan(&name, &total); err != nil {
				return err
			}
			tallies[name] = total
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return err
		}
		var count int64
		var total float64
		var buckets [5]int64
		if err := tx.QueryRowContext(ctx, "SELECT samples,total,le1,le5,le30,le120,le600 FROM notification_latency WHERE id=1").
			Scan(&count, &total, &buckets[0], &buckets[1], &buckets[2], &buckets[3], &buckets[4]); err != nil {
			return err
		}
		var failed, rateDelayed int
		var oldest float64
		now := epoch(value.now())
		if err := tx.QueryRowContext(ctx, `
 SELECT COUNT(*),COALESCE(MIN(created),0) FROM notification_deliveries
 WHERE status IN ('dead_letter','replay_approval','retraction_failed') OR (status IN ('pending','sending') AND error_class<>'')`).
			Scan(&failed, &oldest); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM notification_deliveries d
 JOIN connectors c ON c.id=d.connector_id AND c.status='active' AND c.version=d.connector_version
	LEFT JOIN notification_rate rate ON rate.connector_id=c.id AND rate.minute>=?1
 WHERE ((d.status='pending' AND d.next_attempt<=?3) OR (d.status='sending' AND d.lease_until<=?3))
 AND (COALESCE(rate.used,0)>=CASE WHEN c.id=?4 THEN ?5 WHEN c.id=?6 THEN ?7 ELSE ?2 END OR (c.id=?6 AND ?3<?8))`,
			int64(now)/60, value.PerMinute, now, MailConnectorID, value.mailLimit(), WeComConnectorID, value.wecomLimit(),
			max(value.wecomDeadline(), float64(tallies["wecom_pause_until_ms"])/1000)).Scan(&rateDelayed); err != nil {
			return err
		}
		result = append(result,
			"# TYPE sahara_notification_delivered_total counter",
			fmt.Sprintf("sahara_notification_delivered_total %d", count),
			"# TYPE sahara_notification_retries_scheduled_total counter",
			fmt.Sprintf("sahara_notification_retries_scheduled_total %d", tallies["retried"]),
			"# TYPE sahara_notification_aggregated_total counter",
			fmt.Sprintf("sahara_notification_aggregated_total %d", tallies["aggregated"]),
			"# TYPE sahara_notification_omitted_total counter",
			fmt.Sprintf("sahara_notification_omitted_total{reason=\"capacity\"} %d", tallies["omitted_capacity"]),
			"# TYPE sahara_notification_dead_letters_total counter",
		)
		for _, reason := range []string{"lease_expired", "transport", "key", "payload", "temporary_http", "permanent_http", "receipt", "smtp", "handoff", "wecom"} {
			result = append(result, fmt.Sprintf("sahara_notification_dead_letters_total{reason=%q} %d", reason, tallies["dead_letter_"+reason]))
		}
		result = append(result, "# TYPE sahara_notification_superseded_outcomes_total counter",
			fmt.Sprintf("sahara_notification_superseded_outcomes_total %d", tallies["superseded_outcome"]),
			"# TYPE sahara_notification_claim_released_total counter")
		for _, reason := range []string{"lease_elapsed_before_send", "interrupted_before_send", "lease_check_failed"} {
			result = append(result, fmt.Sprintf("sahara_notification_claim_released_total{reason=%q} %d", reason, tallies["claim_released_"+reason]))
		}
		result = append(result, "# TYPE sahara_notification_handoff_total counter")
		for _, channel := range []string{"ticket", "soar"} {
			for _, outcome := range handoffOutcomes {
				result = append(result, fmt.Sprintf("sahara_notification_handoff_total{channel=%q,outcome=%q} %d", channel, outcome, tallies["route:"+handoffID(channel)+":handoff_"+outcome]))
			}
		}
		result = append(result, "# TYPE sahara_notification_wecom_total counter")
		for _, outcome := range wecomOutcomes {
			result = append(result, fmt.Sprintf("sahara_notification_wecom_total{outcome=%q} %d", outcome, tallies["route:"+WeComConnectorID+":wecom_"+outcome]))
		}
		result = append(result, "# TYPE sahara_notification_email_total counter")
		for _, outcome := range []string{"accepted", "transport", "tls", "certificate", "auth", "temporary", "recipient_rejected", "rejected", "receipt_unknown", "payload_invalid"} {
			result = append(result, fmt.Sprintf("sahara_notification_email_total{outcome=%q} %d", outcome, tallies["mail_"+outcome]))
		}
		result = append(result, "# TYPE sahara_notification_suppressed_total counter")
		for _, reason := range []string{"filtered_kind", "below_threshold", "muted", "invalid_route"} {
			result = append(result, fmt.Sprintf("sahara_notification_suppressed_total{reason=%q} %d", reason, tallies[reason]))
		}
		age := float64(0)
		if oldest > 0 {
			age = max(0, now-oldest)
		}
		result = append(result,
			"# TYPE sahara_notification_backlog gauge",
			fmt.Sprintf("sahara_notification_backlog %d", tallies["backlog"]),
			"# TYPE sahara_notification_failed_backlog gauge",
			fmt.Sprintf("sahara_notification_failed_backlog %d", failed),
			"# TYPE sahara_notification_oldest_failed_seconds gauge",
			fmt.Sprintf("sahara_notification_oldest_failed_seconds %.3f", age),
			"# TYPE sahara_notification_rate_delayed gauge",
			fmt.Sprintf("sahara_notification_rate_delayed %d", rateDelayed),
			"# TYPE sahara_notification_delivery_delay_seconds histogram",
		)
		for i, bound := range []string{"1", "5", "30", "120", "600"} {
			result = append(result, fmt.Sprintf("sahara_notification_delivery_delay_seconds_bucket{le=%q} %d", bound, buckets[i]))
		}
		result = append(result, fmt.Sprintf("sahara_notification_delivery_delay_seconds_bucket{le=\"+Inf\"} %d", count),
			fmt.Sprintf("sahara_notification_delivery_delay_seconds_sum %.6f", total),
			fmt.Sprintf("sahara_notification_delivery_delay_seconds_count %d", count))
		return nil
	})
	return result, err
}
