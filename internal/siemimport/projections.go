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
	raw, err := io.ReadAll(io.LimitReader(input, MaxBytes+1))
	if err != nil || len(raw) > MaxBytes || canonical.ValidateUniqueJSONKeys(raw) != nil {
		return nil, ErrInput
	}
	envelope, ok := exactFields(raw, "schema_version", "source_id", "authorization_id", "first_sequence", "through_sequence", "events")
	var rows []json.RawMessage
	if !ok || json.Unmarshal(envelope["events"], &rows) != nil || rows == nil || len(rows) > maxRecords {
		return nil, ErrInput
	}
	events := make([]Event, len(rows))
	for i, row := range rows {
		entry, ok := exactFields(row, fields...)
		if !ok {
			return nil, ErrInput
		}
		e := &events[i]
		var protocol string
		if json.Unmarshal(entry["event_id"], &e.ID) != nil || json.Unmarshal(entry["sequence"], &e.Sequence) != nil ||
			json.Unmarshal(entry[fields[3]], &protocol) != nil || protocol == "" {
			return nil, ErrInput
		}
		e.Protocol = strings.ToLower(protocol)
		e.Outcome = "unknown"
		if format == "hfish-v1" {
			var seconds *int64
			if json.Unmarshal(entry["attack_time"], &seconds) != nil || seconds == nil || *seconds < 0 || *seconds > 4133980799 {
				return nil, ErrInput
			}
			e.Observed = time.Unix(*seconds, 0).UTC()
			// An alert alone cannot establish a login or operation outcome.
		} else {
			var value string
			if json.Unmarshal(entry[fields[2]], &e.Observed) != nil || json.Unmarshal(entry[fields[4]], &value) != nil || value == "" {
				return nil, ErrInput
			}
			if format == "cowrie-v1" {
				if e.Protocol != "ssh" && e.Protocol != "telnet" {
					return nil, ErrInput
				}
				switch value {
				case "cowrie.login.success":
					e.Outcome = "success"
				case "cowrie.login.failed":
					e.Outcome = "failure"
				case "cowrie.session.connect", "cowrie.session.closed":
				default:
					return nil, ErrInput
				}
			} else {
				e.Outcome = value
			}
		}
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
