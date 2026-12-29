package siemimport

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/canonical"
)

// NormalizeProjection accepts only an explicitly selected field projection
// of an already de-identified export. It cannot open an external connection
// or ingest native logs containing addresses, messages or account details.
// The generic decoder checks source, authorization, time and sequence after
// conversion, exactly as it does for the native v1 batch.
func NormalizeProjection(input io.Reader, format, source, authorization string) ([]byte, error) {
	return Project(input, format, source, authorization, nil)
}

// ProjectionCheck only exposes the approved mapping and a one-based error
// position. A rejected row must never be echoed back in a diagnostic.
type ProjectionCheck struct {
	Fields []string `json:"fields"`
	Field  string   `json:"invalid_field,omitempty"`
	Row    int      `json:"invalid_row,omitempty"`
}

func Project(input io.Reader, format, source, authorization string, check *ProjectionCheck) ([]byte, error) {
	var fields []string
	switch format {
	case "cowrie-v1":
		fields = []string{"event_id", "sequence", "timestamp", "protocol", "eventid"}
	case "tpot-v1":
		fields = []string{"event_id", "sequence", "@timestamp", "network.protocol", "event.outcome"}
	case "hfish-v1":
		fields = []string{"event_id", "sequence", "attack_time", "service_type"}
	default:
		return nil, ErrInput
	}
	if check != nil {
		check.Fields = fields
	}
	raw, err := io.ReadAll(io.LimitReader(input, MaxBytes+1))
	if err != nil || len(raw) > MaxBytes || canonical.ValidateUniqueJSONKeys(raw) != nil {
		return nil, ErrInput
	}
	envelope, ok := exactFields(raw, "schema_version", "source_id", "authorization_id", "first_sequence", "through_sequence", "events")
	var rows []json.RawMessage
	if !ok || json.Unmarshal(envelope["events"], &rows) != nil || rows == nil || len(rows) > maxRecords {
		return nil, ErrInput
	}
	var first, through int64
	if json.Unmarshal(envelope["first_sequence"], &first) != nil || json.Unmarshal(envelope["through_sequence"], &through) != nil || first < 1 || through < first {
		return nil, ErrInput
	}
	fail := func(field string) ([]byte, error) {
		if check != nil {
			check.Field = field
		}
		return nil, ErrInput
	}
	seen := make(map[string]bool, len(rows))
	var last int64
	events := make([]Event, len(rows))
	for i, row := range rows {
		if check != nil {
			check.Row = i + 1
		}
		entry, ok := exactFields(row, fields...)
		if !ok {
			var keys map[string]json.RawMessage
			if json.Unmarshal(row, &keys) == nil {
				for _, k := range fields {
					if _, ok := keys[k]; !ok {
						return fail(k)
					}
				}
			}
			return fail("fields")
		}
		e := &events[i]
		var protocol string
		if json.Unmarshal(entry["event_id"], &e.ID) != nil || !validID(e.ID) || seen[e.ID] {
			return fail("event_id")
		}
		if json.Unmarshal(entry["sequence"], &e.Sequence) != nil || e.Sequence <= last || e.Sequence < first || e.Sequence > through {
			return fail("sequence")
		}
		if json.Unmarshal(entry[fields[3]], &protocol) != nil || protocol == "" {
			return fail(fields[3])
		}
		e.Protocol = strings.ToLower(protocol)
		e.Outcome = "unknown"
		if format == "hfish-v1" {
			var seconds *int64
			if json.Unmarshal(entry["attack_time"], &seconds) != nil || seconds == nil || *seconds < 0 || *seconds > 4133980799 {
				return fail(fields[2])
			}
			e.Observed = time.Unix(*seconds, 0).UTC()
			// An alert alone cannot establish a login or operation outcome.
		} else {
			var value string
			if json.Unmarshal(entry[fields[2]], &e.Observed) != nil || e.Observed.Year() < 1970 || e.Observed.Year() > 2100 {
				return fail(fields[2])
			}
			if json.Unmarshal(entry[fields[4]], &value) != nil || value == "" {
				return fail(fields[4])
			}
			if format == "cowrie-v1" {
				if e.Protocol != "ssh" && e.Protocol != "telnet" {
					return fail(fields[3])
				}
				switch value {
				case "cowrie.login.success":
					e.Outcome = "success"
				case "cowrie.login.failed":
					e.Outcome = "failure"
				case "cowrie.session.connect", "cowrie.session.closed":
				default:
					return fail(fields[4])
				}
			} else {
				e.Outcome = value
			}
		}
		if !validEvent(*e) {
			control := *e
			control.Outcome = "unknown"
			if !validEvent(control) {
				return fail(fields[3])
			}
			return fail(fields[4])
		}
		seen[e.ID] = true
		last = e.Sequence
	}
	if check != nil {
		check.Row = 0
	}
	envelope["events"], err = json.Marshal(events)
	if err != nil {
		return nil, ErrInput
	}
	converted, err := json.Marshal(envelope)
	if err != nil {
		return nil, ErrInput
	}
	batch, err := Decode(bytes.NewReader(converted), source, authorization)
	if err != nil {
		return nil, err
	}
	return json.Marshal(batch)
}
