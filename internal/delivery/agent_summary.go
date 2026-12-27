package delivery

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/Coff0xc/sahara/internal/canonical"
	"github.com/Coff0xc/sahara/internal/model"
)

type deadReader interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

// AgentDeadSummary is the entire node-to-control contract. No free-form
// reason, timestamp or queue identifier is allowed in this report.
type AgentDeadSummary struct {
	Total      int `json:"total"`
	Limit      int `json:"limit"`
	Invalid    int `json:"invalid"`
	Control400 int `json:"control_400"`
	Control409 int `json:"control_409"`
	Control422 int `json:"control_422"`
	Other      int `json:"other"`
	UnderHour  int `json:"under_hour"`
	UnderDay   int `json:"under_day"`
	Older      int `json:"older"`
	UnknownAge int `json:"unknown_age"`
}

func (s *AgentDeadSummary) UnmarshalJSON(raw []byte) error {
	var values map[string]*int
	var decoded AgentDeadSummary
	fields := map[string]*int{
		"total": &decoded.Total, "limit": &decoded.Limit, "invalid": &decoded.Invalid,
		"control_400": &decoded.Control400, "control_409": &decoded.Control409, "control_422": &decoded.Control422,
		"other": &decoded.Other, "under_hour": &decoded.UnderHour, "under_day": &decoded.UnderDay,
		"older": &decoded.Older, "unknown_age": &decoded.UnknownAge,
	}
	if len(raw) > 4096 || canonical.ValidateUniqueJSONKeys(raw) != nil || json.Unmarshal(raw, &values) != nil || len(values) != len(fields) {
		return errors.New("invalid agent dead-letter summary fields")
	}
	for key, field := range fields {
		if values[key] == nil {
			return errors.New("missing agent dead-letter summary field")
		}
		*field = *values[key]
	}
	*s = decoded
	return nil
}

func (s AgentDeadSummary) Valid() bool {
	if s.Limit < 1 || s.Limit > 100000 || s.Total < 0 || s.Total > 100000 {
		return false
	}
	// A reduced configured limit may be below the retained inventory.
	for _, n := range []int{s.Invalid, s.Control400, s.Control409, s.Control422, s.Other, s.UnderHour, s.UnderDay, s.Older, s.UnknownAge} {
		if n < 0 || n > s.Total {
			return false
		}
	}
	return s.Invalid+s.Control400+s.Control409+s.Control422+s.Other == s.Total && s.UnderHour+s.UnderDay+s.Older+s.UnknownAge == s.Total
}

func (o *AgentOutbox) DeadSummary(ctx context.Context, now time.Time) (AgentDeadSummary, error) {
	return deadSummary(ctx, o.DB, now, o.deadLimit())
}

func (o *AgentOutbox) deadLimit() int {
	if o.DeadLetterLimit > 0 {
		return o.DeadLetterLimit
	}
	return o.Limit
}

func deadSummary(ctx context.Context, db deadReader, now time.Time, limit int) (AgentDeadSummary, error) {
	const query = `SELECT count(*),count(*) FILTER (WHERE reason='stored_payload_invalid'),
 count(*) FILTER (WHERE reason='control_400'),count(*) FILTER (WHERE reason='control_409'),
 count(*) FILTER (WHERE reason='control_422'),
 count(*) FILTER (WHERE failed>?1-3600 AND failed<=?1),
 count(*) FILTER (WHERE failed>?1-86400 AND failed<=?1-3600),
 count(*) FILTER (WHERE failed>0 AND failed<=?1-86400)
 FROM agent_deadletter`
	s := AgentDeadSummary{Limit: limit}
	err := db.QueryRowContext(ctx, query, model.Epoch(now)).Scan(&s.Total, &s.Invalid, &s.Control400, &s.Control409, &s.Control422, &s.UnderHour, &s.UnderDay, &s.Older)
	if err != nil {
		return AgentDeadSummary{}, err
	}
	s.Other = s.Total - s.Invalid - s.Control400 - s.Control409 - s.Control422
	s.UnknownAge = s.Total - s.UnderHour - s.UnderDay - s.Older
	return s, nil
}
