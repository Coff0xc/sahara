// Package notify delivers sanitized security events with durable state and independent approval.
package notify

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/Coff0xc/sahara/internal/fernet"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/google/uuid"
)

type Connector struct {
	ID            string                    `json:"id"`
	Label         string                    `json:"label"`
	URL           string                    `json:"url"`
	Status        string                    `json:"status"`
	Version       int                       `json:"version"`
	Created       float64                   `json:"created"`
	Updated       float64                   `json:"updated"`
	Fingerprint   string                    `json:"destination_sha256,omitempty"`
	Policy        *store.NotificationPolicy `json:"policy,omitempty"`
	Outcomes      map[string]int64          `json:"outcomes,omitempty"`
	LegacyStorage bool                      `json:"legacy_storage,omitempty"`
	Unavailable   bool                      `json:"unavailable,omitempty"`
}
type Input struct {
	HandoffProfile  string                    `json:"handoff_profile,omitempty"`
	MailProfile     string                    `json:"mail_profile,omitempty"`
	Label           string                    `json:"label"`
	URL             string                    `json:"url"`
	Secret          string                    `json:"secret"`
	ExpectedVersion int                       `json:"expected_version"`
	Policy          *store.NotificationPolicy `json:"policy,omitempty"`
}
type Manager struct {
	handoffs   map[string]handoffTarget
	mail       *mailRelay
	mailDial   func(context.Context, string, string) (net.Conn, error)
	mailRoots  *x509.CertPool
	Store      *store.Store
	Client     *http.Client
	PerMinute  int
	wecomAfter atomic.Int64
	wrapping   string
	// Dispatch alone is serialized across local sends. Connector mutations
	// and operator cancellations use the database authority, so a blocked
	// network request cannot hold their authorization or cancellation hostage.
	dispatchMu sync.Mutex
	now        func() time.Time
}

func New(database *store.Store, allowedCIDRs string) (*Manager, error) {
	wrapping, err := fernet.WrapKey(string(database.AuditKey))
	if err != nil {
		return nil, err
	}
	allowed := []netip.Prefix{}
	for _, raw := range strings.Split(allowedCIDRs, ",") {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		prefix, err := netip.ParsePrefix(strings.TrimSpace(raw))
		if err != nil {
			return nil, errors.New("invalid webhook allowed CIDR")
		}
		allowed = append(allowed, prefix)
	}
	dialer := &net.Dialer{Timeout: 3 * time.Second}
	transport := &http.Transport{Proxy: nil, TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12}, TLSHandshakeTimeout: 3 * time.Second, ResponseHeaderTimeout: 5 * time.Second, MaxResponseHeaderBytes: 16 << 10, DisableKeepAlives: true,
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(address)
			if err != nil {
				return nil, err
			}
			addresses, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
			if err != nil {
				return nil, err
			}
			if len(addresses) == 0 {
				return nil, errors.New("webhook DNS returned no address")
			}
			for _, ip := range addresses {
				if !AllowedAddress(ip, allowed) {
					return nil, errors.New("webhook destination denied")
				}
			}
			// Dial the validated address directly so DNS cannot change between check and connect.
			return dialer.DialContext(ctx, network, net.JoinHostPort(addresses[0].String(), port))
		}}
	m := &Manager{Store: database, wrapping: wrapping, now: time.Now, PerMinute: 30, mailDial: transport.DialContext, Client: &http.Client{Transport: transport, Timeout: 8 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	// A previous process could have sent a message immediately before exit.
	m.pauseWeCom(0)
	return m, nil
}
func AllowedAddress(ip netip.Addr, allowed []netip.Prefix) bool {
	ip = ip.Unmap()
	if !ip.IsValid() || !ip.IsGlobalUnicast() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsMulticast() || ip.IsUnspecified() {
		return false
	}
	if ip == netip.MustParseAddr("169.254.169.254") || ip == netip.MustParseAddr("100.100.100.200") {
		return false
	}
	for _, prefix := range allowed {
		if prefix.Contains(ip) {
			return true
		}
	}
	if ip.IsPrivate() {
		return false
	}
	for _, cidr := range []string{"100.64.0.0/10", "192.0.0.0/24", "192.0.2.0/24", "198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24", "240.0.0.0/4", "2001:db8::/32"} {
		if netip.MustParsePrefix(cidr).Contains(ip) {
			return false
		}
	}
	return true
}
func Validate(input Input) error {
	if input.Policy != nil && input.Policy.Validate() != nil {
		return store.ErrNotificationPolicy
	}
	if input.ExpectedVersion < 0 || !utf8.ValidString(input.Secret) || strings.TrimSpace(input.Label) == "" || len(input.Label) > 64 || !utf8.ValidString(input.Label) || strings.ContainsAny(input.Label, "\x00\r\n") {
		return errors.New("invalid connector settings")
	}
	if isWeCom(input.Policy) {
		if !validWeCom(input) {
			return store.ErrNotificationPolicy
		}
		return nil
	}
	if isHandoff(input.Policy) {
		if _, err := hex.DecodeString(input.HandoffProfile); err != nil || len(input.HandoffProfile) != 64 || input.URL != "" || input.Secret != "" || input.MailProfile != "" {
			return store.ErrNotificationPolicy
		}
		return nil
	}
	if input.HandoffProfile != "" {
		return store.ErrNotificationPolicy
	}
	if isEmail(input.Policy) {
		if _, err := hex.DecodeString(input.MailProfile); err != nil || len(input.MailProfile) != 64 || input.URL != "" || input.Secret != "" {
			return store.ErrNotificationPolicy
		}
		return nil
	}
	if input.MailProfile != "" || !validDestination(input.URL, input.Policy, input.Secret) {
		return errors.New("webhook requires HTTPS URL without credentials, query or fragment")
	}
	return nil
}
func (value *Manager) Save(ctx context.Context, id string, input Input) (Connector, error) {
	if _, err := uuid.Parse(id); err != nil {
		return Connector{}, errors.New("invalid connector identity")
	}
	if err := Validate(input); err != nil {
		return Connector{}, err
	}
	vault, err := fernet.ParseKey(value.wrapping)
	if err != nil {
		return Connector{}, err
	}
	route, secret, err := value.sealDestination(vault, id, input)
	if err != nil {
		return Connector{}, err
	}
	result := Connector{ID: id, Label: input.Label, URL: route.Origin, Fingerprint: route.Fingerprint, Policy: route.Policy, Status: "pending_approval", Version: input.ExpectedVersion + 1}
	err = value.Store.Write(ctx, func(tx *sql.Tx) error {
		at := value.now()
		if input.Policy != nil && input.Policy.ValidateSubmission(at) != nil {
			return store.ErrNotificationPolicy
		}
		now := epoch(at)
		result.Created, result.Updated = now, now
		var version int
		err := tx.QueryRowContext(ctx, "SELECT version,created FROM connectors WHERE id=?", id).Scan(&version, &result.Created)
		if errors.Is(err, sql.ErrNoRows) {
			if input.ExpectedVersion != 0 {
				return store.ErrStateConflict
			}
			var count int
			if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM connectors").Scan(&count); err != nil {
				return err
			}
			if count >= 20 {
				return store.ErrOperationCapacity
			}
		} else if err != nil {
			return err
		} else if version != input.ExpectedVersion {
			return store.ErrStateConflict
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO connectors(id,label,url,secret,status,version,created,updated) VALUES(?,?,?,?,'pending_approval',?,?,?)
 ON CONFLICT(id) DO UPDATE SET label=excluded.label,url=excluded.url,secret=excluded.secret,status='pending_approval',version=excluded.version,updated=excluded.updated`, id, input.Label, route.Encode(), secret, result.Version, result.Created, now); err != nil {
			return err
		}
		// Old deliveries must never move to a newly edited destination.
		if _, err := tx.ExecContext(ctx, `UPDATE notification_deliveries SET status='retraction_failed',updated=? WHERE id IN
 (SELECT retraction_of FROM notification_deliveries WHERE connector_id=? AND retraction_of<>'' AND status IN ('pending','sending','dead_letter','replay_approval'))`, now, id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "UPDATE notification_deliveries SET status='canceled',lease_until=0,lease_token='',updated=? WHERE connector_id=? AND status IN ('pending','sending','dead_letter','replay_approval')", now, id); err != nil {
			return err
		}
		return value.Store.Audit(ctx, tx, "connector_submitted", connectorAudit(id, result.Version, route))
	})
	return result, err
}
func (value *Manager) List(ctx context.Context) ([]Connector, error) {
	items := []Connector{}
	err := value.Store.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, "SELECT id,label,url,status,version,created,updated FROM connectors ORDER BY created DESC")
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var item Connector
			if err := rows.Scan(&item.ID, &item.Label, &item.URL, &item.Status, &item.Version, &item.Created, &item.Updated); err != nil {
				return err
			}
			route, legacy, err := store.ParseNotificationRoute(item.URL)
			if legacy {
				route, err = routeFor(item.URL, nil)
			}
			item.URL, item.Fingerprint, item.Policy, item.LegacyStorage, item.Unavailable = route.Origin, route.Fingerprint, route.Policy, legacy, err != nil
			item.Outcomes = make(map[string]int64)
			items = append(items, item)
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return err
		}
		counters, err := tx.QueryContext(ctx, "SELECT name,total FROM notification_counters WHERE name LIKE 'route:%'")
		if err != nil {
			return err
		}
		defer counters.Close()
		for counters.Next() {
			var name string
			var count int64
			if err := counters.Scan(&name, &count); err != nil {
				return err
			}
			raw, ok := strings.CutPrefix(name, "route:")
			id, outcome, found := strings.Cut(raw, ":")
			if !ok || !found {
				continue
			}
			for i := range items {
				if items[i].ID == id {
					items[i].Outcomes[outcome] = count
					break
				}
			}
		}
		return counters.Err()
	})
	return items, err
}
func (value *Manager) Transition(ctx context.Context, id, action string, expected int) error {
	return value.Store.Write(ctx, func(tx *sql.Tx) error {
		at := value.now()
		now := epoch(at)
		var version int
		var status, descriptor, sealed string
		if err := tx.QueryRowContext(ctx, "SELECT version,status,url,secret FROM connectors WHERE id=?", id).Scan(&version, &status, &descriptor, &sealed); errors.Is(err, sql.ErrNoRows) {
			return store.ErrOperationMissing
		} else if err != nil {
			return err
		}
		if version != expected {
			return store.ErrStateConflict
		}
		next := ""
		detail := map[string]any{"connector_id": id, "version": version + 1}
		switch action {
		case "approve":
			if status != "pending_approval" {
				return store.ErrStateConflict
			}
			vault, err := fernet.ParseKey(value.wrapping)
			if err != nil {
				return err
			}
			_, key, policy, err := value.openDestination(vault, id, version, descriptor, sealed)
			clear(key)
			if err != nil || (policy != nil && policy.ValidateSubmission(at) != nil) {
				return store.ErrStateConflict
			}
			route, legacy, err := store.ParseNotificationRoute(descriptor)
			if legacy {
				route, err = routeFor(descriptor, nil)
			}
			if err != nil {
				return store.ErrStateConflict
			}
			detail = connectorAudit(id, version+1, route)
			next = "active"
		case "reject":
			if status != "pending_approval" {
				return store.ErrStateConflict
			}
			next = "rejected"
		case "revoke":
			next = "revoked"
		case "mail_profile_changed":
			if id != MailConnectorID || (status != "active" && status != "pending_approval") {
				return store.ErrStateConflict
			}
			next = "revoked"
		case "handoff_profile_changed":
			if handoffChannel(id) == "" || (status != "active" && status != "pending_approval") {
				return store.ErrStateConflict
			}
			next = "revoked"
		default:
			return errors.New("invalid connector transition")
		}
		if _, err := tx.ExecContext(ctx, "UPDATE connectors SET status=?,version=version+1,updated=? WHERE id=?", next, now, id); err != nil {
			return err
		}
		if next != "active" {
			if _, err := tx.ExecContext(ctx, `UPDATE notification_deliveries SET status='retraction_failed',updated=? WHERE id IN
 (SELECT retraction_of FROM notification_deliveries WHERE connector_id=? AND retraction_of<>'' AND status IN ('pending','sending','dead_letter','replay_approval'))`, now, id); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, "UPDATE notification_deliveries SET status='canceled',lease_until=0,lease_token='',updated=? WHERE connector_id=? AND status IN ('pending','sending','dead_letter','replay_approval')", now, id); err != nil {
				return err
			}
		}
		return value.Store.Audit(ctx, tx, "connector_"+action, detail)
	})
}
func (value *Manager) Start(ctx context.Context) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if err := value.Dispatch(ctx); err != nil {
					slog.Error("notification_dispatch_failed", "component", "notifications", "error_class", "storage")
				}
			}
		}
	}()
	return done
}
func (value *Manager) Close() { value.Client.CloseIdleConnections() }

type Delivery struct {
	Handoff          *HandoffLink   `json:"handoff,omitempty"`
	Lease            *DeliveryLease `json:"lease,omitempty"`
	ID               string         `json:"id"`
	ConnectorID      string         `json:"connector_id"`
	EventID          string         `json:"event_id"`
	Status           string         `json:"status"`
	Attempts         int            `json:"attempts"`
	ErrorClass       string         `json:"error_class"`
	NextAttempt      float64        `json:"next_attempt"`
	Updated          float64        `json:"updated"`
	ConnectorVersion int            `json:"connector_version"`
	RetractionOf     string         `json:"retraction_of,omitempty"`
	EventCount       int            `json:"event_count"`
}

// Lease is a live database observation, not evidence that a receiver has
// accepted a request or that the worker is still running. Only the digest
// is exposed to correlate with authenticated claim/outcome audit records.
type DeliveryLease struct {
	State    string  `json:"state"`
	Deadline float64 `json:"deadline,omitempty"`
	Checked  float64 `json:"checked_at"`
	SHA256   string  `json:"sha256,omitempty"`
}

func (value *Manager) Deliveries(ctx context.Context, statusFilter ...string) ([]Delivery, error) {
	filter := ""
	if len(statusFilter) > 0 {
		filter = statusFilter[0]
	}
	items, _, err := value.DeliveryPage(ctx, filter, 200, "")
	return items, err
}

var ErrDeliveryPage = errors.New("invalid notification delivery page")

type deliveryCursor struct {
	Status  string  `json:"status"`
	Updated float64 `json:"updated"`
	ID      string  `json:"id"`
}

// DeliveryPage continues after a stable (updated DESC, id ASC) pair. Newer
// arrivals do not shift later pages. This is a live view, not a frozen export.
func (value *Manager) DeliveryPage(ctx context.Context, filter string, limit int, cursor string) ([]Delivery, string, error) {
	switch filter {
	case "", "pending", "sending", "delivered", "dead_letter", "canceled", "replay_approval", "retraction_pending", "retracted", "retraction_failed":
	default:
		return nil, "", ErrDeliveryPage
	}
	if limit < 1 || limit > 200 || len(cursor) > 1024 {
		return nil, "", ErrDeliveryPage
	}
	var after deliveryCursor
	if cursor != "" {
		raw, err := base64.RawURLEncoding.DecodeString(cursor)
		if err != nil || json.Unmarshal(raw, &after) != nil || after.Status != filter || after.Updated <= 0 ||
			after.ID == "" || len(after.ID) > 200 || strings.ContainsAny(after.ID, "\x00\r\n") {
			return nil, "", ErrDeliveryPage
		}
	}
	rows, err := value.Store.DB.QueryContext(ctx, `SELECT d.id,d.connector_id,d.event_id,d.status,d.attempts,d.error_class,d.next_attempt,d.updated,d.connector_version,
 d.retraction_of,COALESCE(g.event_count,1),d.lease_until,d.lease_token,
 EXISTS(SELECT 1 FROM connectors c WHERE c.id=d.connector_id AND c.version=d.connector_version AND c.status='active')
 FROM notification_deliveries d LEFT JOIN notification_groups g ON g.delivery_id=d.id
 WHERE (?1='' OR d.status=?1) AND (?2='' OR d.updated<?3 OR (d.updated=?3 AND d.id>?2))
 ORDER BY d.updated DESC,d.id LIMIT ?4`, filter, after.ID, after.Updated, limit+1)
	if err != nil {
		return nil, "", err
	}
	defer rows.Close()
	items := []Delivery{}
	checked := epoch(value.now())
	for rows.Next() {
		var item Delivery
		var deadline float64
		var token string
		var active bool
		if err := rows.Scan(&item.ID, &item.ConnectorID, &item.EventID, &item.Status, &item.Attempts, &item.ErrorClass, &item.NextAttempt, &item.Updated, &item.ConnectorVersion, &item.RetractionOf, &item.EventCount, &deadline, &token, &active); err != nil {
			return nil, "", err
		}
		if item.Status == "sending" {
			item.Lease = &DeliveryLease{State: "unverified", Checked: checked, SHA256: dispatchLeaseDigest(token)}
			if active && item.Lease.SHA256 != "" && deadline > 0 && deadline < 253402300800 {
				item.Lease.Deadline = deadline
				item.Lease.State = "expired"
				if deadline > checked {
					item.Lease.State = "active"
				}
			}
		}
		if channel := handoffChannel(item.ConnectorID); channel != "" {
			link := makeHandoffLink(value.Store.AuditKey, channel, item.ID, item.EventID, item.RetractionOf)
			item.Handoff = &link
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil || len(items) <= limit {
		return items, "", err
	}
	last := items[limit-1]
	raw, err := json.Marshal(deliveryCursor{Status: filter, Updated: last.Updated, ID: last.ID})
	if err != nil {
		return nil, "", err
	}
	return items[:limit], base64.RawURLEncoding.EncodeToString(raw), nil
}
func (value *Manager) Dispatch(ctx context.Context) error {
	value.dispatchMu.Lock()
	defer value.dispatchMu.Unlock()
	{
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var id, connector, event, payload, endpoint, sealed, retractionOf, previousStatus, previousLeaseToken string
		var mailUncertain, wecomUncertain, slackUncertain bool
		leaseToken := uuid.NewString()
		leaseDigest := dispatchLeaseDigest(leaseToken)
		var attempts, eventCount, connectorVersion int
		var created float64
		var window int64
		err := value.Store.Write(ctx, func(tx *sql.Tx) error {
			// Sample after writer admission and transaction start. An older
			// queue wait must not consume the new worker's lease or charge
			// a previous connector rate window.
			now := epoch(value.now())
			minute := int64(now) / 60
			err := tx.QueryRowContext(ctx, `SELECT d.id,d.connector_id,d.event_id,e.payload,c.url,c.secret,d.attempts,d.retraction_of,
 d.created,COALESCE(g.event_count,1),COALESCE(g.window,0),d.connector_version,d.status,d.lease_token
 FROM notification_deliveries d JOIN connectors c ON c.id=d.connector_id JOIN notification_events e ON e.id=d.event_id
 LEFT JOIN notification_groups g ON g.delivery_id=d.id
 LEFT JOIN notification_rate rate ON rate.connector_id=c.id AND rate.minute>=?3
 LEFT JOIN notification_counters pause ON pause.name='wecom_pause_until_ms'
 WHERE c.status='active' AND c.version=d.connector_version AND ((d.status='pending' AND d.next_attempt<=?1) OR
 (d.status='sending' AND d.lease_until<=?2)) AND COALESCE(rate.used,0)<CASE WHEN c.id=?5 THEN ?6 WHEN c.id=?7 THEN ?8 ELSE ?4 END
 AND (c.id<>?7 OR ?1>=MAX(?9,COALESCE(pause.total,0)/1000.0))
 ORDER BY CASE d.status WHEN 'sending' THEN d.lease_until ELSE d.next_attempt END,d.id LIMIT 1`,
				now, now, minute, value.PerMinute, MailConnectorID, value.mailLimit(), WeComConnectorID, value.wecomLimit(), value.wecomDeadline()).Scan(&id, &connector, &event, &payload, &endpoint, &sealed, &attempts,
				&retractionOf, &created, &eventCount, &window, &connectorVersion, &previousStatus, &previousLeaseToken)
			if err != nil {
				return err
			}
			// SMTP, Slack and WeCom may have accepted a message before a crash.
			// With no idempotency guarantee, require manual replay.
			mailUncertain = connector == MailConnectorID && previousStatus == "sending"
			wecomUncertain = connector == WeComConnectorID && previousStatus == "sending"
			if previousStatus == "sending" {
				route, _, err := store.ParseNotificationRoute(endpoint)
				if err != nil {
					return err
				}
				slackUncertain = route.Policy != nil && route.Policy.Template == "slack"
			}
			if attempts >= 8 || mailUncertain || wecomUncertain || slackUncertain {
				class := "attempts_exhausted"
				if mailUncertain {
					class = "smtp_receipt_unknown"
				}
				if wecomUncertain {
					class = "wecom_receipt_unknown"
				}
				if slackUncertain {
					class = "unexpected_receipt"
				}
				_, err := tx.ExecContext(ctx, "UPDATE notification_deliveries SET status='dead_letter',lease_until=0,lease_token='',error_class=?,updated=? WHERE id=?", class, now, id)
				if err == nil && retractionOf != "" {
					_, err = tx.ExecContext(ctx, "UPDATE notification_deliveries SET status='retraction_failed',updated=? WHERE id=?", now, retractionOf)
				}
				if err != nil {
					return err
				}
				detail := map[string]any{"delivery_id": id, "attempt": attempts, "error_class": class,
					"connector_version": connectorVersion, "previous_state": previousStatus}
				if previous := dispatchLeaseDigest(previousLeaseToken); previous != "" {
					detail["lease_sha256"] = previous
				}
				action := "notification_claim_exhausted"
				if mailUncertain {
					if err := recordMailOutcome(ctx, tx, class); err != nil {
						return err
					}
					action = "notification_mail_interrupted"
				}
				if wecomUncertain {
					if err := recordWeCom(ctx, tx, class); err != nil {
						return err
					}
					action = "notification_wecom_interrupted"
				}
				if slackUncertain {
					action = "notification_slack_interrupted"
				}
				if err := value.Store.Audit(ctx, tx, action, detail); err != nil {
					return err
				}
				return store.IncrementNotificationCounter(ctx, tx, "dead_letter_lease_expired", 1)
			}
			var chargedMinute int64
			if err := tx.QueryRowContext(ctx, `INSERT INTO notification_rate(connector_id,minute,used) VALUES(?,?,1)
 ON CONFLICT(connector_id) DO UPDATE SET used=CASE WHEN minute>=excluded.minute THEN used+1 ELSE 1 END,
 minute=MAX(minute,excluded.minute) RETURNING minute`, connector, minute).Scan(&chargedMinute); err != nil {
				return err
			}
			frozen, err := tx.ExecContext(ctx, "UPDATE notification_groups SET closed=1 WHERE delivery_id=? AND closed=0", id)
			if err != nil {
				return err
			}
			if eventCount > 1 {
				changed, err := frozen.RowsAffected()
				if err != nil {
					return err
				}
				if changed > 0 {
					if err := value.Store.Audit(ctx, tx, "notification_group_frozen", map[string]any{"connector_id": connector, "version": connectorVersion, "delivery_id": id, "event_count": eventCount, "merged": eventCount - 1}); err != nil {
						return err
					}
				}
			}
			deadline := now + notificationLeaseDuration.Seconds()
			claim, err := tx.ExecContext(ctx, "UPDATE notification_deliveries SET status='sending',attempts=attempts+1,lease_until=?,lease_token=?,updated=? WHERE id=?", deadline, leaseToken, now, id)
			if err != nil {
				return err
			}
			if changed, err := claim.RowsAffected(); err != nil || changed != 1 {
				return store.ErrStateConflict
			}
			detail := map[string]any{"delivery_id": id, "lease_sha256": leaseDigest, "attempt_reservation": attempts + 1,
				"connector_version": connectorVersion, "granted_at": now, "lease_until": deadline, "rate_minute": chargedMinute,
				"previous_state": previousStatus}
			if previous := dispatchLeaseDigest(previousLeaseToken); previous != "" && previousStatus == "sending" {
				detail["supersedes_lease_sha256"] = previous
			}
			return value.Store.Audit(ctx, tx, "notification_claimed", detail)
		})
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if attempts >= 8 || mailUncertain || wecomUncertain || slackUncertain {
			return nil
		}
		vault, err := fernet.ParseKey(value.wrapping)
		if err != nil {
			return err
		}
		endpoint, key, policy, keyErr := value.openDestination(vault, connector, connectorVersion-1, endpoint, sealed)
		defer clear(key)
		var link HandoffLink
		var receipt handoffResult
		if isHandoff(policy) {
			link = makeHandoffLink(value.Store.AuditKey, policy.Template, id, event, retractionOf)
		}
		body, bodyErr := renderPayload(policy, payload, eventCount, window, link)
		slack := policy != nil && policy.Template == "slack"
		code := 0
		errorClass := "key_unavailable"
		retryAfter := 0
		accepted, permanent := false, false
		sendAttempted := false
		sendCtx := ctx
		if keyErr == nil && bodyErr == nil {
			remaining, err := value.dispatchLeaseRemaining(ctx, id, leaseToken, connectorVersion)
			if err != nil {
				return value.releaseUndispatchedClaim(ctx, id, leaseToken, attempts+1, err)
			}
			var cancel context.CancelFunc
			sendCtx, cancel = context.WithTimeout(ctx, remaining)
			defer cancel()
		}
		switch {
		case bodyErr != nil:
			errorClass = "payload_invalid"
		case keyErr == nil && isHandoff(policy):
			sendAttempted = true
			receipt = value.sendHandoff(sendCtx, connector, link, body)
			errorClass, permanent, retryAfter = receipt.class, receipt.permanent, receipt.delay
			accepted = errorClass == ""
		case keyErr == nil && isEmail(policy):
			sendAttempted = true
			errorClass, permanent = value.sendMail(sendCtx, id, created, body)
			accepted = errorClass == ""
		case keyErr == nil && isWeCom(policy):
			sendAttempted = true
			errorClass, permanent, retryAfter = value.sendWeCom(sendCtx, key, body)
			accepted = errorClass == ""
			permanent = permanent || attempts >= 3
		case keyErr != nil && (connector == MailConnectorID || connector == WeComConnectorID || handoffChannel(connector) != ""):
			permanent = true
		case keyErr == nil:
			request, requestErr := http.NewRequestWithContext(sendCtx, "POST", endpoint, bytes.NewReader(body))
			if requestErr != nil {
				errorClass, permanent = "destination_invalid", true
				break
			}
			timestamp := strconv.FormatInt(value.now().Unix(), 10)
			request.Header.Set("Content-Type", "application/json")
			if !slack {
				request.Header.Set("Idempotency-Key", id)
				request.Header.Set("X-Sahara-Event-ID", event)
				request.Header.Set("X-Sahara-Timestamp", timestamp)
				request.Header.Set("X-Sahara-Signature", "sha256="+Signature(key, timestamp, id, body))
			}
			sendAttempted = true
			response, sendErr := value.Client.Do(request)
			errorClass = "transport"
			if sendErr != nil && slack {
				// A lost reply may follow an accepted Slack post. There is no
				// idempotency key to make automatically replaying it safe.
				errorClass = "unexpected_receipt"
			} else if sendErr == nil {
				code = response.StatusCode
				retryAfter = retryDelay(response.Header.Get("Retry-After"), value.now())
				responseBody, readErr := io.ReadAll(io.LimitReader(response.Body, 4097))
				closeErr := response.Body.Close()
				if slack && code >= 300 {
					// Keep explicit refusal and backoff even with a truncated
					// diagnostic body. Its text is neither required nor stored.
					errorClass = fmt.Sprintf("http_%d", code)
				} else if slack && (readErr != nil || closeErr != nil || code != 200 || len(responseBody) > 4096 || strings.TrimSpace(string(responseBody)) != "ok") {
					code = 0
					errorClass = "unexpected_receipt"
				} else if readErr != nil || closeErr != nil {
					code = 0
					errorClass = "response_read"
				} else {
					errorClass = fmt.Sprintf("http_%d", code)
				}
				clear(responseBody)
			}
		}
		status := "pending"
		completedAt := epoch(value.now())
		next := completedAt + float64(uint64(1)<<uint(attempts+1))*5
		if retryAfter > 0 {
			if retryAfter > 3600 {
				retryAfter = 3600
			}
			if completedAt+float64(retryAfter) > next {
				next = completedAt + float64(retryAfter)
			}
		}
		if accepted || (code >= 200 && code < 300) {
			status = "delivered"
			errorClass = ""
		} else if permanent || bodyErr != nil || errorClass == "unexpected_receipt" || attempts+1 >= 8 || (code >= 300 && code < 500 && code != 408 && code != 429) {
			status = "dead_letter"
		}
		// A known result should survive caller/shutdown cancellation for
		// every destination. Only this bounded settlement is detached from
		// the send context. The transaction still fences by current token.
		settle, cancel := context.WithTimeout(context.WithoutCancel(ctx), notificationSettleBudget)
		defer cancel()
		err = value.Store.Write(settle, func(tx *sql.Tx) error {
			result, err := tx.ExecContext(settle, "UPDATE notification_deliveries SET status=?,next_attempt=?,lease_until=0,lease_token='',error_class=?,updated=? WHERE id=? AND status='sending' AND lease_token=?", status, next, errorClass, epoch(value.now()), id, leaseToken)
			if err != nil {
				return err
			}
			changed, err := result.RowsAffected()
			if err != nil {
				return err
			}
			if changed == 0 {
				observed := "not_sent"
				if sendAttempted {
					switch status {
					case "delivered":
						observed = "accepted"
					case "pending":
						observed = "retryable_failure"
					default:
						observed = "permanent_failure"
					}
				}
				detail := map[string]any{"lease_sha256": leaseDigest, "connector_version": connectorVersion, "observed_at": completedAt}
				if isHandoff(policy) && sendAttempted {
					bindHandoffAttempt(detail, link, receipt, body)
				}
				return value.recordSupersededOutcome(settle, tx, id, attempts+1, observed, errorClass, sendAttempted, detail)
			}
			if retractionOf != "" && (status == "delivered" || status == "dead_letter") {
				originalStatus := "retracted"
				if status == "dead_letter" {
					originalStatus = "retraction_failed"
				}
				if _, err := tx.ExecContext(settle, "UPDATE notification_deliveries SET status=?,updated=? WHERE id=?", originalStatus, epoch(value.now()), retractionOf); err != nil {
					return err
				}
			}
			if err := recordDeliveryOutcome(settle, tx, status, errorClass, code, epoch(value.now())-created); err != nil {
				return err
			}
			detail := map[string]any{"delivery_id": id, "status": status, "attempt": attempts + 1, "error_class": errorClass,
				"send_attempted": sendAttempted, "lease_sha256": leaseDigest, "connector_version": connectorVersion, "observed_at": completedAt}
			if isWeCom(policy) {
				detail["template"] = "wecom"
				if errorClass == "wecom_limited" {
					if err := value.rememberWeComPause(settle, tx); err != nil {
						return err
					}
				}
				if err := recordWeCom(settle, tx, errorClass); err != nil {
					return err
				}
			}
			if isHandoff(policy) {
				if err := recordHandoff(settle, tx, link, receipt, body, status, errorClass, detail); err != nil {
					return err
				}
			}
			if isEmail(policy) {
				detail["template"] = "email"
				if err := recordMailOutcome(settle, tx, errorClass); err != nil {
					return err
				}
			}
			return value.Store.Audit(settle, tx, "notification_attempt", detail)
		})
		if err != nil {
			return err
		}
	}
	return nil
}
func Signature(key []byte, timestamp, id string, payload []byte) string {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(timestamp + "." + id + "."))
	mac.Write(payload)
	return hex.EncodeToString(mac.Sum(nil))
}
func (value *Manager) ChangeDelivery(ctx context.Context, id, action string, approve bool) error {
	return value.Store.Write(ctx, func(tx *sql.Tx) error {
		var status, connector, event, retractionOf string
		var version, attempts int
		if err := tx.QueryRowContext(ctx, "SELECT status,connector_id,event_id,connector_version,attempts,retraction_of FROM notification_deliveries WHERE id=?", id).Scan(&status, &connector, &event, &version, &attempts, &retractionOf); errors.Is(err, sql.ErrNoRows) {
			return store.ErrOperationMissing
		} else if err != nil {
			return err
		}
		now := epoch(value.now())
		next := ""
		switch action {
		case "replay":
			if approve {
				if status != "replay_approval" {
					return store.ErrStateConflict
				}
				var active int
				if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM connectors WHERE id=? AND version=? AND status='active'", connector, version).Scan(&active); err != nil {
					return err
				}
				if active != 1 {
					return store.ErrStateConflict
				}
				next = "pending"
				attempts = 0
				if retractionOf != "" {
					if _, err := tx.ExecContext(ctx, "UPDATE notification_deliveries SET status='retraction_pending',updated=? WHERE id=?", now, retractionOf); err != nil {
						return err
					}
				}
			} else {
				if status != "dead_letter" {
					return store.ErrStateConflict
				}
				next = "replay_approval"
			}
		case "reject":
			if !approve || status != "replay_approval" {
				return store.ErrStateConflict
			}
			next = "dead_letter"
		case "cancel":
			if approve {
				return errors.New("cancel is an operator action")
			}
			if retractionOf != "" {
				return store.ErrStateConflict
			}
			if status == "canceled" || status == "retraction_pending" || status == "retracted" || status == "retraction_failed" {
				return nil
			}
			next = "canceled"
			// An attempted delivery can already exist at the receiver even if its
			// response was lost. Always retract it using the original idempotency key.
			if attempts > 0 || status == "delivered" {
				var active int
				if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM connectors WHERE id=? AND version=? AND status='active'", connector, version).Scan(&active); err != nil {
					return err
				}
				if active != 1 {
					return store.ErrStateConflict
				}
				retractionID := "retract:" + id
				payload, err := json.Marshal(map[string]any{"schema_version": 1, "id": retractionID, "type": "event.retracted", "created": now, "data": map[string]any{"original_event_id": event, "original_delivery_id": id}})
				if err != nil {
					return err
				}
				count, err := store.NotificationBacklog(ctx, tx)
				if err != nil {
					return err
				}
				if count >= store.NotificationBacklogLimit {
					return store.ErrOperationCapacity
				}
				if _, err := tx.ExecContext(ctx, "INSERT INTO notification_events(id,kind,payload,created) VALUES(?,'event.retracted',?,?)", retractionID, string(payload), now); err != nil {
					return err
				}
				if _, err := tx.ExecContext(ctx, `INSERT INTO notification_deliveries(id,connector_id,event_id,status,next_attempt,created,updated,connector_version,retraction_of)
 VALUES(?,?,?,'pending',?,?,?,?,?)`, connector+":"+retractionID, connector, retractionID, now, now, now, version, id); err != nil {
					return err
				}
				next = "retraction_pending"
			}
		default:
			return errors.New("invalid delivery transition")
		}
		if _, err := tx.ExecContext(ctx, "UPDATE notification_deliveries SET status=?,attempts=?,lease_until=0,lease_token='',next_attempt=?,updated=? WHERE id=?", next, attempts, now, now, id); err != nil {
			return err
		}
		return value.Store.Audit(ctx, tx, "notification_"+action, map[string]any{"delivery_id": id, "approved": approve, "status": next})
	})
}

func retryDelay(raw string, now time.Time) int {
	if seconds, err := strconv.Atoi(raw); err == nil {
		return max(0, min(seconds, 3600))
	}
	if date, err := http.ParseTime(raw); err == nil {
		return max(0, min(int(date.Sub(now).Seconds()), 3600))
	}
	return 0
}
func epoch(t time.Time) float64 { return float64(t.UnixNano()) / 1e9 }
func (value *Manager) Metrics(ctx context.Context) (map[string]int, error) {
	rows, err := value.Store.DB.QueryContext(ctx, "SELECT status,COUNT(*) FROM notification_deliveries GROUP BY status")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := map[string]int{}
	for rows.Next() {
		var status string
		var count int
		if err := rows.Scan(&status, &count); err != nil {
			return nil, err
		}
		result[status] = count
	}
	return result, rows.Err()
}
