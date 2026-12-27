package siemexport

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/scenario"
)

var (
	errReceiver = errors.New("require a dedicated HTTPS receiver origin and pinned address")
	errAuth     = errors.New("invalid private receiver credential or CA file")
	elasticKey  = regexp.MustCompile(`^[A-Za-z0-9_-]{1,256}:[A-Za-z0-9_-]{16,256}$`)
)

type receiver struct {
	client             *http.Client
	base, format, auth string
}

// Pin the TCP peer independently of TLS host verification. The transport
// never resolves a hostname or delegates a request to an environment proxy.
func newReceiver(c DeliveryConfig, format, source string) (*receiver, error) {
	base, err := origin(c.URL)
	if err != nil || !strings.HasPrefix(base, "https://") || len(base) > 512 || digest([]byte(base)) == source {
		return nil, errReceiver
	}
	u, _ := url.Parse(base)
	ip, err := netip.ParseAddr(u.Hostname())
	if err != nil {
		ip, err = netip.ParseAddr(c.ReceiverIP)
	} else if c.ReceiverIP != "" && c.ReceiverIP != ip.String() {
		return nil, errReceiver
	}
	if err != nil || ip.Zone() != "" || ip.Is4In6() || !ip.IsGlobalUnicast() && !ip.IsLoopback() {
		return nil, errReceiver
	}
	port := u.Port()
	if port == "" {
		port = "443"
	}
	target := net.JoinHostPort(ip.String(), port)
	cl := client()
	tr := cl.Transport.(*http.Transport)
	dialer := &net.Dialer{Timeout: 8 * time.Second}
	tr.DialContext = func(ctx context.Context, _, _ string) (net.Conn, error) {
		return dialer.DialContext(ctx, "tcp", target)
	}
	if c.CAFile != "" {
		raw, err := receiverFile(c.CAFile, ".pem", 256<<10)
		pool := x509.NewCertPool()
		if err != nil || bytes.Contains(raw, []byte("PRIVATE KEY")) || !pool.AppendCertsFromPEM(raw) {
			return nil, errAuth
		}
		tr.TLSClientConfig.RootCAs = pool
	}
	raw, err := receiverFile(c.CredentialFile, ".token", 1024)
	if err != nil {
		return nil, errAuth
	}
	key := strings.TrimSuffix(strings.TrimSuffix(string(raw), "\n"), "\r")
	var auth string
	switch format {
	case "elastic":
		decoded, err := base64.StdEncoding.Strict().DecodeString(key)
		if err != nil || !elasticKey.Match(decoded) || base64.StdEncoding.EncodeToString(decoded) != key {
			return nil, errAuth
		}
		auth = "ApiKey " + key
	case "splunk":
		if !validStream(strings.ToLower(key)) {
			return nil, errAuth
		}
		auth = "Splunk " + key
	default:
		return nil, errReceiver
	}
	return &receiver{client: cl, base: base, auth: auth, format: format}, nil
}

func receiverFile(path, suffix string, limit int64) ([]byte, error) {
	if filepath.Ext(path) != suffix || privatefile.CheckDirectory(filepath.Dir(path)) != nil {
		return nil, errAuth
	}
	return readPrivate(path, limit)
}

type outcome struct {
	state, reason string
	code          int
	ack           int64
}

type receipt struct {
	httpCode   int
	retryAfter string
	items      []outcome
}

func (r *receiver) send(ctx context.Context, work []job, channel string) receipt {
	ack := work[0].ack
	poll := ack >= 0
	var body bytes.Buffer
	path, media := "/services/collector/event", "application/json"
	if poll {
		path = "/services/collector/ack"
		_ = json.NewEncoder(&body).Encode(map[string][]int64{"acks": {ack}})
	} else {
		if r.format == "elastic" {
			path, media = "/_bulk", "application/x-ndjson"
		}
		for _, j := range work {
			body.Write(j.payload)
		}
	}
	res := receipt{items: make([]outcome, len(work))}
	all := func(state, reason string) receipt {
		for i := range res.items {
			res.items[i] = outcome{state: state, reason: reason, ack: ack}
		}
		return res
	}
	req, err := http.NewRequestWithContext(ctx, "POST", r.base+path, &body)
	if err != nil {
		return all("review", "request_error")
	}
	req.GetBody = nil
	req.Header.Set("Authorization", r.auth)
	req.Header.Set("Content-Type", media)
	req.Header.Set("Accept", "application/json")
	if r.format == "splunk" {
		req.Header.Set("X-Splunk-Request-Channel", channel)
	}
	resp, err := r.client.Do(req)
	if err != nil {
		if poll {
			return all("ack", "ack_unavailable")
		}
		return all("review", "transport_unknown")
	}
	defer resp.Body.Close()
	res.httpCode = resp.StatusCode
	res.retryAfter = resp.Header.Get("Retry-After")
	if resp.StatusCode == 401 || resp.StatusCode == 403 {
		if poll {
			return all("review", "ack_authorization")
		}
		return all("failed", "authorization")
	}
	if poll && resp.StatusCode != 200 {
		return all("ack", "ack_unavailable")
	}
	if !poll && (resp.StatusCode == 400 || resp.StatusCode == 404 || resp.StatusCode == 413) {
		return all("failed", "refused")
	}
	content, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxPageBytes+1))
	if err != nil || len(raw) > maxPageBytes || content != "application/json" || scenario.CheckJSON(raw) != nil {
		if poll {
			return all("ack", "ack_unavailable")
		}
		return all("review", "invalid_receipt")
	}
	if poll {
		var data struct {
			Acks map[string]*bool `json:"acks"`
		}
		if json.Unmarshal(raw, &data) != nil || len(data.Acks) != 1 {
			return all("ack", "ack_unavailable")
		}
		ok := data.Acks[strconv.FormatInt(ack, 10)]
		if ok == nil || !*ok {
			return all("ack", "ack_pending")
		}
		return all("confirmed", "hec_ack")
	}
	if r.format == "elastic" {
		if resp.StatusCode == 429 {
			return all("retry", "rate_limited")
		}
		if resp.StatusCode != 200 || !parseBulk(raw, work, res.items) {
			return all("review", "invalid_receipt")
		}
		return res
	}
	var data struct {
		Code  *int        `json:"code"`
		AckID json.Number `json:"ackId"`
	}
	if json.Unmarshal(raw, &data) != nil {
		return all("review", "invalid_receipt")
	}
	if data.Code != nil && resp.StatusCode == 429 && (*data.Code == 26 || *data.Code == 27) && data.AckID == "" {
		return all("retry", "rate_limited")
	}
	id, err := data.AckID.Int64()
	if resp.StatusCode != 200 || data.Code != nil && *data.Code != 0 && *data.Code != 24 && *data.Code != 25 || err != nil || id < 0 {
		return all("review", "hec_no_ack")
	}
	res.items[0] = outcome{state: "ack", reason: "hec_accepted", ack: id}
	return res
}

// A 200 Bulk response can contain failures. Validate position, operation,
// document ID, index and each result before trusting any partial receipt.
func parseBulk(raw []byte, work []job, out []outcome) bool {
	type item struct {
		ID     string         `json:"_id"`
		Index  string         `json:"_index"`
		Status int            `json:"status"`
		Result string         `json:"result"`
		Error  map[string]any `json:"error"`
		Shards struct {
			Failed int `json:"failed"`
		} `json:"_shards"`
	}
	var data struct {
		Errors *bool             `json:"errors"`
		Items  []map[string]item `json:"items"`
	}
	if json.Unmarshal(raw, &data) != nil || data.Errors == nil || len(data.Items) != len(work) {
		return false
	}
	anyFailure := false
	for i, row := range data.Items {
		v := row["index"]
		if len(row) != 1 || v.ID != work[i].id || v.Index != "sahara-events" {
			return false
		}
		result := outcome{code: v.Status, ack: -1}
		switch {
		case (v.Status == 201 && v.Result == "created" || v.Status == 200 && v.Result == "updated") && v.Error == nil:
			result.state, result.reason = "confirmed", "bulk_index"
			if v.Shards.Failed != 0 {
				result.state, result.reason = "review", "shard_failure"
			}
		case v.Status >= 400 && v.Status < 600 && v.Error != nil && v.Result == "":
			anyFailure = true
			result.state, result.reason = "failed", "bulk_rejected"
			if v.Status == 429 || v.Status == 503 {
				result.state, result.reason = "retry", "bulk_busy"
			}
		default:
			return false
		}
		out[i] = result
	}
	return anyFailure == *data.Errors
}
