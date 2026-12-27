package notify

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Coff0xc/sahara/internal/canonical"
	"github.com/Coff0xc/sahara/internal/store"
)

// One fixed connector per center. The secret only becomes a query parameter
// on the final outbound POST, never on a user supplied destination.
const WeComConnectorID = "7ad82790-1951-4f61-b044-09defdb0caae"
const wecomEndpoint = "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key="
const wecomInterval = 3*time.Second + time.Millisecond

var wecomKey = regexp.MustCompile(`^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)
var wecomPrivateLabel = regexp.MustCompile(`(?i)([0-9a-f]{8}-?[0-9a-f]{4}-?[0-9a-f]{4}-?[0-9a-f]{4}-?[0-9a-f]{12}|key\s*=|qyapi\.weixin\.qq\.com|://|[?&@])`)
var wecomOutcomes = []string{"accepted", "busy", "limited", "rejected", "receipt_unknown"}

func isWeCom(p *store.NotificationPolicy) bool {
	return p != nil && p.Template == "wecom"
}

func validWeCom(input Input) bool {
	return input.URL == "" && input.MailProfile == "" && input.HandoffProfile == "" &&
		wecomKey.MatchString(input.Secret) && !wecomPrivateLabel.MatchString(input.Label)
}

func (m *Manager) wecomLimit() int { return min(m.PerMinute, 20) }

func (m *Manager) wecomDeadline() float64 { return float64(m.wecomAfter.Load()) / 1e9 }

func (m *Manager) pauseWeCom(seconds int) {
	m.wecomAfter.Store(m.now().Add(max(wecomInterval, time.Duration(min(seconds, 3600))*time.Second)).UnixNano())
}

func wecomText(text string) ([]byte, error) {
	if !utf8.ValidString(text) || len(text) == 0 || len(text) > 2048 {
		return nil, errPayload
	}
	return json.Marshal(map[string]any{"msgtype": "text", "text": map[string]string{"content": text}})
}

// Require a typed success. Extra response attributes are discarded and never
// used to infer acceptance. Reject case aliases, duplicate keys and null.
func wecomCode(raw []byte) (int, bool) {
	if len(raw) == 0 || len(raw) > 4096 || !utf8.Valid(raw) || canonical.ValidateUniqueJSONKeys(raw) != nil {
		return 0, false
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil {
		return 0, false
	}
	for name := range fields {
		if name != "errcode" && strings.EqualFold(name, "errcode") {
			return 0, false
		}
	}
	var code *int
	if json.Unmarshal(fields["errcode"], &code) != nil || code == nil {
		return 0, false
	}
	return *code, true
}

func (m *Manager) sendWeCom(ctx context.Context, key, body []byte) (class string, permanent bool, delay int) {
	defer func() { m.pauseWeCom(delay) }()
	if !wecomKey.Match(key) {
		return "key_unavailable", true, 0
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, wecomEndpoint+string(key), bytes.NewReader(body))
	if err != nil {
		return "key_unavailable", true, 0
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	response, err := m.Client.Do(req)
	// Transport errors may contain the complete destination. The receiver
	// might have accepted the post before the connection was interrupted.
	if err != nil {
		return "wecom_receipt_unknown", true, 0
	}
	raw, readErr := io.ReadAll(io.LimitReader(response.Body, 4097))
	defer clear(raw)
	closeErr := response.Body.Close()
	if response.StatusCode == 429 {
		return "wecom_limited", false, max(60, retryDelay(response.Header.Get("Retry-After"), m.now()))
	}
	if response.StatusCode >= 400 && response.StatusCode < 500 && response.StatusCode != 408 {
		return "wecom_rejected", true, 0
	}
	if response.StatusCode != 200 || readErr != nil || closeErr != nil {
		return "wecom_receipt_unknown", true, 0
	}
	code, ok := wecomCode(raw)
	if !ok {
		return "wecom_receipt_unknown", true, 0
	}
	switch code {
	case 0:
		return "", false, 0
	case -1:
		return "wecom_busy", false, 0
	case 45009, 45033:
		return "wecom_limited", false, 60
	default:
		return "wecom_rejected", true, 0
	}
}

func recordWeCom(ctx context.Context, tx *sql.Tx, class string) error {
	if class == "" {
		class = "wecom_accepted"
	}
	return store.IncrementNotificationCounter(ctx, tx, "route:"+WeComConnectorID+":"+class, 1)
}

// A receiver's explicit cooldown applies to the entire destination, even
// when the failed delivery is canceled or the center is restarted. The
// monotonically increasing high-water mark is separate from per-route totals.
func (m *Manager) rememberWeComPause(ctx context.Context, tx *sql.Tx) error {
	until := (m.wecomAfter.Load() + 999999) / 1000000
	_, err := tx.ExecContext(ctx, `INSERT INTO notification_counters(name,total)
 VALUES('wecom_pause_until_ms',?) ON CONFLICT(name) DO UPDATE SET total=MAX(total,excluded.total)`, until)
	return err
}
