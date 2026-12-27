// Package siemexport writes private offline segments from the read-only
// Sahara feed. Only the separate Deliver operation contacts a receiver.
package siemexport

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/scenario"
	"github.com/Coff0xc/sahara/internal/siem"
	"github.com/google/uuid"
)

const maxPageBytes = 4 << 20

var (
	errToken       = errors.New("private SIEM service account .token file required")
	errURL         = errors.New("use a verified HTTPS origin or a numeric loopback HTTP origin without credentials, query or path")
	errResponse    = errors.New("invalid or unsupported SIEM response")
	errCursor      = errors.New("SIEM cursor mismatch")
	errUnavailable = errors.New("SIEM feed unavailable or retry limit reached")
	tokenPattern   = regexp.MustCompile(`^sa1\.[a-z][a-z0-9-]{0,31}\.[A-Z2-7]{52,90}$`)
	digestPattern  = regexp.MustCompile(`^[a-f0-9]{64}$`)
)

func digest(raw []byte) string { return fmt.Sprintf("%x", sha256.Sum256(raw)) }

func readPrivate(path string, limit int64) ([]byte, error) {
	pre, err := privatefile.StatRegular(path)
	if err != nil || pre.Size() > limit {
		return nil, errLocal
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, errLocal
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !os.SameFile(pre, info) {
		return nil, errLocal
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || int64(len(data)) != pre.Size() {
		return nil, errLocal
	}
	return data, nil
}

func readToken(path string) (string, error) {
	if filepath.Ext(path) != ".token" || privatefile.CheckDirectory(filepath.Dir(path)) != nil {
		return "", errToken
	}
	raw, err := readPrivate(path, 130)
	token := strings.TrimSuffix(strings.TrimSuffix(string(raw), "\n"), "\r")
	if err != nil || len(token) > 128 || !tokenPattern.MatchString(token) {
		return "", errToken
	}
	return token, nil
}

func origin(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Hostname() == "" || u.Path != "" && u.Path != "/" ||
		u.RawPath != "" || u.ForceQuery || u.RawQuery != "" || strings.ContainsAny(raw, "#%\\") || strings.HasSuffix(u.Host, ":") {
		return "", errURL
	}
	if u.Scheme != "https" && !(u.Scheme == "http" && net.ParseIP(u.Hostname()).IsLoopback()) {
		return "", errURL
	}
	if p := u.Port(); p != "" {
		if n, err := strconv.Atoi(p); err != nil || n < 1 || n > 65535 {
			return "", errURL
		}
	}
	return u.Scheme + "://" + strings.ToLower(u.Host), nil
}

func client() *http.Client {
	return &http.Client{
		Timeout:       25 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Transport: &http.Transport{
			TLSClientConfig:    &tls.Config{MinVersion: tls.VersionTLS12},
			DisableCompression: true, MaxResponseHeaderBytes: 32 << 10,
			TLSHandshakeTimeout: 8 * time.Second, IdleConnTimeout: 30 * time.Second,
		},
	}
}

type feed struct {
	cfg    Config
	client *http.Client
	report *Report
	next   time.Time
}

func wait(ctx context.Context, delay time.Duration) error {
	if delay <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func backoff(header string, attempt int) time.Duration {
	delay := time.Second << attempt
	if n, err := strconv.ParseUint(header, 10, 32); err == nil {
		if n > 3600 {
			return -1
		}
		delay = max(delay, time.Duration(n)*time.Second)
	} else if date, err := http.ParseTime(header); err == nil {
		delay = max(delay, time.Until(date))
	}
	if delay > time.Hour {
		return -1
	}
	return delay
}

func (f *feed) fetch(ctx context.Context, stream string, after int64) (siem.Page, error) {
	query := url.Values{"limit": {strconv.Itoa(f.cfg.Limit)}, "after": {strconv.FormatInt(after, 10)}}
	if stream != "" {
		query.Set("stream_id", stream)
	}
	for attempt := 0; ; attempt++ {
		if err := wait(ctx, time.Until(f.next)); err != nil {
			return siem.Page{}, err
		}
		token, err := readToken(f.cfg.TokenFile)
		if err != nil {
			return siem.Page{}, err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, f.cfg.URL+"/api/v1/events/siem?"+query.Encode(), nil)
		if err != nil {
			return siem.Page{}, errURL
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Accept", "application/json")
		f.next = time.Now().Add(time.Minute / time.Duration(f.cfg.Rate))
		f.report.Requests++
		if attempt > 0 {
			f.report.Retries++
		}
		page, header, err := f.request(req, stream, after)
		if ctx.Err() != nil {
			return siem.Page{}, ctx.Err()
		}
		if !errors.Is(err, errUnavailable) || attempt == f.cfg.Retries {
			return page, err
		}
		delay := backoff(header, attempt)
		if delay < 0 {
			return siem.Page{}, errUnavailable
		}
		f.next = maxTime(f.next, time.Now().Add(delay))
	}
}

func maxTime(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

func (f *feed) request(req *http.Request, stream string, after int64) (siem.Page, string, error) {
	var p siem.Page
	resp, err := f.client.Do(req)
	if err != nil {
		return p, "", errUnavailable
	}
	defer resp.Body.Close()
	code := resp.StatusCode
	switch {
	case code == 409:
		return p, "", errCursor
	case code == 408 || code == 429 || code >= 500:
		return p, resp.Header.Get("Retry-After"), errUnavailable
	case code != 200:
		return p, "", fmt.Errorf("SIEM center refused request (HTTP %d)", code)
	}
	if typ, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type")); err != nil || typ != "application/json" {
		return p, "", errResponse
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxPageBytes+1))
	if err != nil {
		return p, "", errUnavailable
	}
	if len(raw) > maxPageBytes || scenario.CheckJSON(raw) != nil || !completeEnvelope(raw) || json.Unmarshal(raw, &p) != nil ||
		!validPage(p, stream, after, f.cfg.Limit) {
		return siem.Page{}, "", errResponse
	}
	return p, "", nil
}

func completeEnvelope(raw []byte) bool {
	var page map[string]json.RawMessage
	if json.Unmarshal(raw, &page) != nil {
		return false
	}
	for _, name := range []string{"schema_version", "stream_id", "next_cursor", "high_watermark", "unavailable_sequences", "has_more", "events"} {
		if value := page[name]; len(value) == 0 || string(value) == "null" {
			return false
		}
	}
	return true
}

func validStream(id string) bool {
	v, err := uuid.Parse(id)
	return err == nil && v != uuid.Nil && v.String() == id
}

func validPage(p siem.Page, stream string, after int64, limit int) bool {
	if p.SchemaVersion != siem.Version || !validStream(p.StreamID) || stream != "" && stream != p.StreamID ||
		p.Events == nil || len(p.Events) > limit || p.NextCursor < after || p.HighWatermark < p.NextCursor ||
		p.HasMore != (p.NextCursor < p.HighWatermark) || p.Missing < 0 || p.Missing != p.NextCursor-after-int64(len(p.Events)) {
		return false
	}
	last := after
	for _, e := range p.Events {
		if !siem.ValidExternal(e) || e.Event.Sequence <= last || e.Event.Sequence > p.NextCursor {
			return false
		}
		last = e.Event.Sequence
	}
	return !p.HasMore || len(p.Events) == limit && last == p.NextCursor
}
