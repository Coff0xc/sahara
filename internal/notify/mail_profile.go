package notify

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/storage"
	"github.com/Coff0xc/sahara/internal/store"
)

// A single fixed connector makes the per-minute budget apply to the whole
// mail profile, including retries, replays, corrections and new revisions.
const MailConnectorID = "351c793a-2a73-44c6-82d1-39b89753a460"

var (
	ErrMailSettings = errors.New("invalid notification mail settings or private *.mail.json file")
	mailDomainLabel = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	mailLocalPart   = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_+.-]{0,63}$`)
)

type mailRelay struct {
	domain, relay, from, to string
	username, password      string
	perMinute               int
	fingerprint             string
}

type MailStatus struct {
	Configured  bool   `json:"configured"`
	ConnectorID string `json:"connector_id"`
	Domain      string `json:"domain,omitempty"`
	Fingerprint string `json:"fingerprint,omitempty"`
	PerMinute   int    `json:"max_per_minute,omitempty"`
}

func (m *Manager) MailStatus() MailStatus {
	s := MailStatus{ConnectorID: MailConnectorID}
	if r := m.mail; r != nil {
		s.Configured = true
		s.Domain = r.domain
		s.Fingerprint = r.fingerprint
		s.PerMinute = min(m.PerMinute, r.perMinute)
	}
	return s
}

func isEmail(policy *store.NotificationPolicy) bool {
	return policy != nil && policy.Template == "email"
}

func (m *Manager) mailLimit() int {
	if m.mail == nil {
		return m.PerMinute
	}
	return min(m.PerMinute, m.mail.perMinute)
}

func validDomain(s string) bool {
	if len(s) > 253 || net.ParseIP(s) != nil {
		return false
	}
	labels := strings.Split(s, ".")
	if len(labels) < 2 || strings.Trim(labels[len(labels)-1], "0123456789") == "" {
		return false
	}
	for _, label := range labels {
		if !mailDomainLabel.MatchString(label) {
			return false
		}
	}
	return true
}

func validMailbox(s, domain string) bool {
	local, host, ok := strings.Cut(s, "@")
	return ok && len(s) <= 254 && host == domain && mailLocalPart.MatchString(local) && !strings.HasSuffix(local, ".") && !strings.Contains(local, "..")
}

func readMailProfile(path string, key []byte) (*mailRelay, error) {
	data := readNotificationFile(path, ".mail.json")
	defer clear(data)
	if len(data) == 0 {
		return nil, ErrMailSettings
	}
	return parseMailProfile(data, key)
}

func readNotificationFile(path, suffix string) []byte {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || strings.HasPrefix(filepath.FromSlash(path), `\\`) ||
		strings.Contains(path[len(filepath.VolumeName(path)):], ":") || !strings.HasSuffix(path, suffix) ||
		privatefile.CheckDirectory(filepath.Dir(path)) != nil {
		return nil
	}
	f, err := storage.OpenPrivate(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 16385))
	if err != nil || len(data) > 16384 || !utf8.Valid(data) {
		clear(data)
		return nil
	}
	return data
}

// Only this flat, case-sensitive schema is accepted. No URL, certificate
// bypass, alternate port, template body or secondary recipient is an option.
func parseMailProfile(data, key []byte) (*mailRelay, error) {
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	if first, err := d.Token(); err != nil || first != json.Delim('{') {
		return nil, ErrMailSettings
	}
	var r mailRelay
	fields := map[string]*string{"domain": &r.domain, "relay": &r.relay, "from": &r.from, "to": &r.to, "username": &r.username, "password": &r.password}
	for d.More() {
		field, err := d.Token()
		k, ok := field.(string)
		if err != nil || !ok {
			return nil, ErrMailSettings
		}
		v, err := d.Token()
		if err != nil {
			return nil, ErrMailSettings
		}
		if k == "max_per_minute" {
			n, ok := v.(json.Number)
			if !ok || r.perMinute != 0 {
				return nil, ErrMailSettings
			}
			limit, err := n.Int64()
			if err != nil || limit < 1 || limit > 60 {
				return nil, ErrMailSettings
			}
			r.perMinute = int(limit)
			continue
		}
		dst := fields[k]
		s, ok := v.(string)
		if !ok || dst == nil || s == "" || strings.IndexFunc(s, func(c rune) bool { return c < 32 || c > 126 }) >= 0 {
			return nil, ErrMailSettings
		}
		*dst = s
		delete(fields, k)
	}
	if last, err := d.Token(); err != nil || last != json.Delim('}') {
		return nil, ErrMailSettings
	}
	if _, err := d.Token(); err != io.EOF || !validDomain(r.domain) || !validDomain(r.relay) ||
		(r.relay != r.domain && !strings.HasSuffix(r.relay, "."+r.domain)) ||
		!validMailbox(r.from, r.domain) || !validMailbox(r.to, r.domain) || strings.EqualFold(r.from, r.to) ||
		r.perMinute == 0 || (r.username == "") != (r.password == "") || len(r.username) > 128 || len(r.password) > 256 ||
		strings.TrimSpace(r.username) != r.username || (r.password != "" && strings.TrimSpace(r.password) == "") {
		return nil, ErrMailSettings
	}
	// Bind approval to the exact private file without publishing a hash
	// that could be used to check guesses for its contents.
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte("sahara/notification-mail/v1\x00"))
	mac.Write(data)
	r.fingerprint = hex.EncodeToString(mac.Sum(nil))
	return &r, nil
}

// ConfigureMail runs once at startup before the dispatcher or API is exposed.
// Removal or rotation never silently retargets an approved queue.
func (m *Manager) ConfigureMail(ctx context.Context, path string) error {
	var relay *mailRelay
	if path != "" {
		var err error
		relay, err = readMailProfile(path, m.Store.AuditKey)
		if err != nil {
			return err
		}
	}
	m.mail = relay
	var descriptor string
	var version int
	err := m.Store.DB.QueryRowContext(ctx, `SELECT url,version FROM connectors WHERE id=? AND status IN ('active','pending_approval')`, MailConnectorID).Scan(&descriptor, &version)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	route, _, err := store.ParseNotificationRoute(descriptor)
	if err == nil && (!isEmail(route.Policy) || (relay != nil && route.Fingerprint == relay.fingerprint && route.Origin == "mail://"+relay.domain)) {
		return nil
	}
	return m.Transition(ctx, MailConnectorID, "mail_profile_changed", version)
}
