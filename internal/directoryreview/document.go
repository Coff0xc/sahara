// Package directoryreview compares an application-scoped directory export or
// independently approved fixed LDAP subject to existing local OIDC grants.
// Directory and local authorization records remain read-only.
package directoryreview

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/google/uuid"
)

const (
	MaxInput     = 1 << 20
	Format       = "sahara-directory-review-v1"
	SourceFormat = "sahara-directory-snapshot-v1"
)

var errInvalidDocument = errors.New("invalid directory snapshot")

type snapshot struct {
	source, issuer, client string
	captured               time.Time
	entries                []entry
}

type entry struct {
	object          uuid.UUID
	subject         string
	enabled         *bool
	expirationKnown bool
	expiration      time.Time
}

// Token parsing rejects duplicate, extra and case-folded field names. Only
// the exact scalar contract and the one bounded array can be consumed.
func object(d *json.Decoder, fields map[string]func() bool) bool {
	if tok, err := d.Token(); err != nil || tok != json.Delim('{') {
		return false
	}
	for d.More() {
		tok, err := d.Token()
		key, ok := tok.(string)
		if err != nil || !ok || fields[key] == nil || !fields[key]() {
			return false
		}
		delete(fields, key)
	}
	tok, err := d.Token()
	return err == nil && tok == json.Delim('}') && len(fields) == 0
}

func ascii(d *json.Decoder, dest *string, limit int) func() bool {
	return func() bool {
		tok, err := d.Token()
		s, ok := tok.(string)
		if err != nil || !ok || len(s) == 0 || len(s) > limit {
			return false
		}
		for _, c := range s {
			if c < 0x21 || c > 0x7e {
				return false
			}
		}
		*dest = s
		return true
	}
}

func utc(value string) (time.Time, bool) {
	const layout = "2006-01-02T15:04:05Z"
	t, err := time.Parse(layout, value)
	return t, err == nil && t.Year() > 1 && t.Format(layout) == value
}

func readEntry(d *json.Decoder) (entry, bool) {
	var e entry
	var id, expiration string
	ok := object(d, map[string]func() bool{
		"entry_uuid": ascii(d, &id, 36),
		"sub":        ascii(d, &e.subject, 255),
		"enabled": func() bool {
			tok, err := d.Token()
			if err != nil {
				return false
			}
			if tok == nil { // Unknown must not become disabled.
				return true
			}
			value, ok := tok.(bool)
			e.enabled = &value
			return ok
		},
		"expires_at": ascii(d, &expiration, 20),
	})
	if !ok {
		return entry{}, false
	}
	u, err := uuid.Parse(id)
	if err != nil || u == uuid.Nil || !strings.EqualFold(u.String(), id) {
		return entry{}, false
	}
	e.object = u
	e.expirationKnown = expiration != "unknown"
	if e.expirationKnown && expiration != "never" {
		if e.expiration, ok = utc(expiration); !ok {
			return entry{}, false
		}
	}
	return e, true
}

func parse(raw []byte) (snapshot, error) {
	if len(raw) == 0 || len(raw) > MaxInput || !utf8.Valid(raw) {
		return snapshot{}, errInvalidDocument
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	var s snapshot
	var format, captured string
	ok := object(d, map[string]func() bool{
		"format":      ascii(d, &format, len(SourceFormat)),
		"source":      ascii(d, &s.source, 4),
		"captured_at": ascii(d, &captured, 20),
		"issuer":      ascii(d, &s.issuer, 1024),
		"client_id":   ascii(d, &s.client, 256),
		"rows": func() bool {
			if tok, err := d.Token(); err != nil || tok != json.Delim('[') {
				return false
			}
			for d.More() {
				if len(s.entries) >= operator.MaxUsers {
					return false
				}
				item, ok := readEntry(d)
				if !ok {
					return false
				}
				s.entries = append(s.entries, item)
			}
			tok, err := d.Token()
			return err == nil && tok == json.Delim(']')
		},
	})
	if !ok || format != SourceFormat || (s.source != "ad" && s.source != "ldap") ||
		!strings.HasPrefix(s.issuer, "https://") || len(s.issuer) == len("https://") {
		return snapshot{}, errInvalidDocument
	}
	if _, err := d.Token(); !errors.Is(err, io.EOF) {
		return snapshot{}, errInvalidDocument
	}
	if s.captured, ok = utc(captured); !ok {
		return snapshot{}, errInvalidDocument
	}
	return s, nil
}
