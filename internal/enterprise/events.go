package enterprise

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"regexp"
	"sync"
	"time"

	"github.com/Coff0xc/sahara/internal/canonical"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/google/uuid"
)

var (
	ErrEvent      = errors.New("invalid enterprise event")
	ErrEventLimit = errors.New("event reconciliation limit reached")
	eventVisitor  = regexp.MustCompile("^[a-f0-9]{32}$")
)

// EventScope comes from a fixed local binding and a recovery lineage. The
// transport stream UUID changes on restore and is deliberately absent here.
type EventScope struct {
	Binding
	Lineage string `json:"site_lineage"`
}

func (s EventScope) Valid() bool {
	b, err := ParseBinding(s.Key())
	return err == nil && b == s.Binding && validID(s.Lineage)
}

// EventInput wraps the original signed observation without adding any fields
// to it. Identity, visitor references and alert decisions are never wire input.
type EventInput struct {
	Version        int               `json:"version"`
	Origin         string            `json:"origin"`
	Observed       time.Time         `json:"observed_at"`
	Received       time.Time         `json:"received_at"`
	Clock          string            `json:"clock_quality"`
	ErrorMS        *int64            `json:"clock_error_ms,omitempty"`
	ObjectRevision int               `json:"object_revision,omitempty"`
	Result         string            `json:"result"`
	Observation    model.Observation `json:"observation"`
}

// EventEnvelope contains only local, bounded metadata. The event ID addresses
// existing evidence and decisions in the owning site. It never carries the
// sealed payload, session key, source identifier or a response body.
type EventEnvelope struct {
	EventScope
	Version        int       `json:"version"`
	ID             string    `json:"event_id"`
	Fingerprint    string    `json:"fingerprint,omitempty"`
	Node           string    `json:"node_id,omitempty"`
	Zone           string    `json:"zone_id,omitempty"`
	Generation     int       `json:"node_generation,omitempty"`
	Origin         string    `json:"origin"`
	Observed       time.Time `json:"observed_at,omitzero"`
	Received       time.Time `json:"received_at,omitzero"`
	Clock          string    `json:"clock_quality"`
	ErrorMS        *int64    `json:"clock_error_ms,omitempty"`
	ObjectRevision int       `json:"object_revision,omitempty"`
	Action         string    `json:"action"`
	Result         string    `json:"result"`
	EvidenceRef    string    `json:"evidence_ref,omitempty"`
	DecisionRef    string    `json:"decision_ref,omitempty"`
}

// EventAuthority is supplied by the authenticated, post-verification adapter,
// never decoded from the event body. SourceRef and AlertID refer to *actual*
// decisions. Signals or risk levels alone are insufficient to invent either.
type EventAuthority struct {
	Directory  Directory `json:"-"`
	Node       string    `json:"-"`
	Generation int       `json:"-"`
	Origin     string    `json:"-"`
	SourceRef  string    `json:"-"`
	AlertID    string    `json:"-"`
}

type EventReceipt struct {
	Status         string        `json:"status"`
	Event          EventEnvelope `json:"event"`
	ContentDigest  string        `json:"content_digest"`
	RejectedDigest string        `json:"rejected_digest,omitempty"`
}

type EventCounts struct {
	Accepted    int            `json:"accepted"`
	Replayed    int            `json:"replayed"`
	Quarantined int            `json:"quarantined"`
	Visitors    int            `json:"visitors"`
	Alerts      int            `json:"alerts"`
	Origins     map[string]int `json:"origins"`
}

// Each ledger is an isolated bounded reconciliation run. It has no route
// to production ingestion, alert delivery or visitor counters.
type EventLedger struct {
	mu               sync.Mutex
	limit            int
	accepted         map[eventKey]EventReceipt
	visitors, alerts map[eventKey]bool
	counts           EventCounts
}

type eventKey struct {
	tenant, site, lineage, id string
}

func NewEventLedger(limit int) *EventLedger {
	return &EventLedger{
		limit: limit, accepted: make(map[eventKey]EventReceipt), visitors: make(map[eventKey]bool),
		alerts: make(map[eventKey]bool), counts: EventCounts{Origins: make(map[string]int)},
	}
}

func (l *EventLedger) Counts() EventCounts {
	l.mu.Lock()
	defer l.mu.Unlock()
	c := l.counts
	c.Visitors, c.Alerts = len(l.visitors), len(l.alerts)
	c.Origins = make(map[string]int, len(l.counts.Origins))
	for k, v := range l.counts.Origins {
		c.Origins[k] = v
	}
	return c
}

// Event field names are ASCII lower-case snake case. Reject case aliases at
// every level before encoding/json can silently choose the last spelling.
func eventKeysValid(v any) bool {
	switch x := v.(type) {
	case map[string]any:
		for k, val := range x {
			for _, c := range k {
				if c != '_' && (c < 'a' || c > 'z') && (c < '0' || c > '9') {
					return false
				}
			}
			if !eventKeysValid(val) {
				return false
			}
		}
	case []any:
		for _, val := range x {
			if !eventKeysValid(val) {
				return false
			}
		}
	}
	return true
}

// Replay accepts an original Observation or a v2 non-visitor activity.
// The old wire format did not authenticate the origin, generation or clocks.
func (l *EventLedger) Replay(s EventScope, raw []byte) (EventReceipt, error) {
	var obj map[string]any
	if len(raw) > 1<<20 || json.Unmarshal(raw, &obj) != nil || !eventKeysValid(obj) {
		return EventReceipt{}, ErrEvent
	}
	var e EventInput
	if _, wrapped := obj["version"]; wrapped {
		if Decode(bytes.NewReader(raw), &e) != nil || e.Version != 2 || e.Origin == "interaction" {
			return EventReceipt{}, ErrEvent
		}
	} else {
		if Decode(bytes.NewReader(raw), &e.Observation) != nil {
			return EventReceipt{}, ErrEvent
		}
		e.Version, e.Origin, e.Clock, e.Result = 1, "unknown", "unknown", "unknown"
	}
	return l.record(s, e, nil)
}

// RecordVerified accepts an observation after the local identity, evidence
// and effective activity policy have been verified by the control service.
func (l *EventLedger) RecordVerified(s EventScope, e EventInput, auth EventAuthority) (EventReceipt, error) {
	if e.Version != 2 || e.Origin != auth.Origin || auth.Directory.Revision < 1 {
		return EventReceipt{}, ErrEvent
	}
	return l.record(s, e, &auth)
}

func eventValid(e EventInput) bool {
	if e.Observation.Validate() != nil || e.ObjectRevision < 0 {
		return false
	}
	if e.Version == 1 {
		return true
	}
	if e.Observed.IsZero() || e.Received.IsZero() || e.Observed.Unix() < 0 || e.Received.Unix() < 0 || e.Observed.UTC().Year() > 9999 || e.Received.UTC().Year() > 9999 {
		return false
	}
	switch e.Clock {
	case "synchronized", "uncertain":
		if e.ErrorMS == nil || *e.ErrorMS < 0 {
			return false
		}
	case "unknown":
		if e.ErrorMS != nil {
			return false
		}
	default:
		return false
	}
	switch e.Result {
	case "success", "denied", "failure", "unknown":
	default:
		return false
	}
	switch e.Origin {
	case "interaction", "operations", "generation", "test", "inspection", "exercise", "unknown":
		return true
	}
	return false
}

func (l *EventLedger) record(s EventScope, e EventInput, auth *EventAuthority) (EventReceipt, error) {
	if !s.Valid() || !eventValid(e) {
		return EventReceipt{}, ErrEvent
	}
	obs := e.Observation
	// Keep the exact digest used by Engine.InteractDelivery and SSH lifecycle.
	body, err := canonical.Marshal(obs)
	if err != nil {
		return EventReceipt{}, ErrEvent
	}
	fp := sha256.Sum256(body)
	ev := EventEnvelope{EventScope: s, Version: 2, ID: obs.EventID.String(), Fingerprint: hex.EncodeToString(fp[:]),
		Origin: e.Origin, Observed: e.Observed.UTC(), Received: e.Received.UTC(), Clock: e.Clock,
		ObjectRevision: e.ObjectRevision, Action: string(obs.Target), Result: e.Result}
	if e.ErrorMS != nil {
		v := *e.ErrorMS
		ev.ErrorMS = &v
	}
	if auth != nil {
		n, err := auth.Directory.Resolve(s.Binding, auth.Node, auth.Generation)
		if err != nil || obs.SensorID != n.Node+"-"+obs.Transport && !(model.LureTransport(obs.Transport) && obs.SensorID == n.Node+"-http") {
			return EventReceipt{}, ErrScope
		}
		ev.Node, ev.Zone, ev.Generation = n.Node, n.Zone, n.Generation
		if obs.Evidence != "" {
			ev.EvidenceRef = ev.ID
		}
		if auth.SourceRef != "" && (obs.Evidence == "" || !eventVisitor.MatchString(auth.SourceRef)) {
			return EventReceipt{}, ErrEvent
		}
		if auth.AlertID != "" {
			id, err := uuid.Parse(auth.AlertID)
			if err != nil || id == uuid.Nil || id.String() != auth.AlertID {
				return EventReceipt{}, ErrEvent
			}
			ev.DecisionRef = auth.AlertID
		}
	}
	// Receipt time is assigned by a receiver, not by the original sender.
	// A later redelivery must return the stored decision and first timestamp.
	content := ev
	content.Received = time.Time{}
	content.DecisionRef = ""
	result := EventReceipt{Status: "accepted", Event: ev, ContentDigest: digest(content)}
	key := eventKey{s.Tenant, s.Site, s.Lineage, ev.ID}
	l.mu.Lock()
	defer l.mu.Unlock()
	if old, ok := l.accepted[key]; ok {
		if old.Event.Binding != s.Binding {
			return EventReceipt{}, ErrScope
		}
		if old.ContentDigest == result.ContentDigest {
			old.Status = "replayed"
			l.counts.Replayed++
		} else {
			old.Status = "quarantined"
			old.RejectedDigest = result.ContentDigest
			l.counts.Quarantined++
		}
		return copyReceipt(old), nil
	}
	if len(l.accepted) >= l.limit {
		return EventReceipt{}, ErrEventLimit
	}
	l.accepted[key] = result
	l.counts.Accepted++
	l.counts.Origins[e.Origin]++
	if auth != nil && e.Origin == "interaction" {
		if auth.SourceRef != "" {
			key.id = auth.SourceRef
			l.visitors[key] = true
		}
		if auth.AlertID != "" {
			key.id = auth.AlertID
			l.alerts[key] = true
		}
	}
	return copyReceipt(result), nil
}

func copyReceipt(r EventReceipt) EventReceipt {
	if r.Event.ErrorMS != nil {
		v := *r.Event.ErrorMS
		r.Event.ErrorMS = &v
	}
	return r
}
