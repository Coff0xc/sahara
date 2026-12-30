package control

import (
	"encoding/base64"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/operator"
)

// A marker is a short-lived, realm-bound receipt, never a workspace ID.
// Keep only the small window needed for overlapping asynchronous heartbeats.
// All fields are private to one site's swarmManager and protected by its mu.
type ledgerMarker [16]byte
type ledgerStamp struct {
	marker ledgerMarker
	at     time.Time
}
type ledgerScopeObservation struct {
	generation int
	at         time.Time
	issued     []ledgerStamp
	retired    []ledgerMarker
	hidden     bool
	seen       map[ledgerMarker]bool
}

func ledgerMarkers(wire string) (ledgerMarker, map[ledgerMarker]bool) {
	if wire == "" || wire == "-" || len(wire) > base64.RawURLEncoding.EncodedLen(16*64) || strings.ContainsAny(wire, "\r\n") {
		return ledgerMarker{}, nil
	}
	raw, err := base64.RawURLEncoding.Strict().DecodeString(wire)
	if err != nil || len(raw) == 0 || len(raw)%16 != 0 {
		return ledgerMarker{}, nil
	}
	self := ledgerMarker(raw[:16])
	markers := make(map[ledgerMarker]bool, len(raw)/16)
	for len(raw) > 0 {
		marker := ledgerMarker(raw[:16])
		if marker == (ledgerMarker{}) || markers[marker] {
			return ledgerMarker{}, nil
		}
		markers[marker] = true
		raw = raw[16:]
	}
	delete(markers, self)
	return self, markers
}

func validLedgerScope(wire string) bool {
	_, seen := ledgerMarkers(wire)
	return wire == "" || wire == "-" || seen != nil
}

func (m *swarmManager) observeLedgerScope(id string, generation int, wire string, now time.Time) {
	self, seen := ledgerMarkers(wire)
	m.mu.Lock()
	defer m.mu.Unlock()
	last := m.scopes[id]
	if generation < 1 || generation < last.generation || (last.generation == generation && now.Before(last.at)) {
		return
	}
	if wire == "" && len(last.issued) == 0 && len(last.retired) == 0 {
		delete(m.scopes, id)
		return
	}
	if m.scopes == nil {
		m.scopes = make(map[string]ledgerScopeObservation)
	}
	for key, o := range m.scopes {
		if now.Sub(o.at) >= 5*time.Minute {
			delete(m.scopes, key)
		}
	}
	o := ledgerScopeObservation{generation: generation, at: now, retired: last.retired, hidden: wire == ""}
	if seen == nil || generation != last.generation {
		// Keep a bounded deny-list across withdrawals. A delayed pre-outage
		// receipt must not restore trust after a DB failure or a re-registration.
		for _, stamp := range last.issued {
			o.retired = append(o.retired, stamp.marker)
		}
		if len(o.retired) > 32 {
			o.retired = o.retired[len(o.retired)-32:]
		}
		last.issued = nil
	}
	if seen == nil || slices.Contains(o.retired, self) {
		if seen == nil || generation != last.generation {
			m.scopes[id] = o
		}
		return
	}
	for i, stamp := range last.issued {
		if stamp.marker != self {
			continue
		}
		// The same committed write may be read on several live probes. Allow
		// its peer set to change, but never reset the original expiry clock.
		if i == 0 && now.Sub(stamp.at) < topologyPolicyFreshFor {
			last.seen = seen
			m.scopes[id] = last
		}
		return
	}
	o.seen = seen
	o.issued = make([]ledgerStamp, 1, min(16, len(last.issued)+1))
	o.issued[0] = ledgerStamp{self, now}
	for _, stamp := range last.issued {
		if now.Sub(stamp.at) >= topologyPolicyFreshFor || len(o.issued) >= 16 {
			break
		}
		o.issued = append(o.issued, stamp)
	}
	m.scopes[id] = o
}

func (o ledgerScopeObservation) observed(other ledgerScopeObservation, now time.Time) time.Time {
	for _, stamp := range other.issued {
		if !now.Before(stamp.at) && now.Sub(stamp.at) < topologyPolicyFreshFor && o.seen[stamp.marker] {
			return stamp.at.Add(topologyPolicyFreshFor)
		}
	}
	return time.Time{}
}

// Caller holds the swarm lock and applies the normal topology policy filters.
// A current, explicit capacity declaration is necessary on both generations.
func (m *swarmManager) ledgerExpiry(a, b swarmCard, now time.Time) time.Time {
	if a.Node == b.Node {
		return time.Time{}
	}
	for _, c := range []swarmCard{a, b} {
		o, g := m.scopes[c.Node], m.budgets[c.Node]
		if c.Generation < 1 || o.generation != c.Generation || g.generation != c.Generation || !m.declared[c.Node] || g.slots < 1 ||
			now.Before(g.at) || now.Sub(g.at) >= topologyPolicyFreshFor || now.Before(o.at) || now.Sub(o.at) >= topologyPolicyFreshFor {
			return time.Time{}
		}
	}
	x, y := m.scopes[a.Node], m.scopes[b.Node]
	until := x.observed(y, now)
	for _, t := range []time.Time{y.observed(x, now), m.budgets[a.Node].at.Add(topologyPolicyFreshFor), m.budgets[b.Node].at.Add(topologyPolicyFreshFor)} {
		if t.Before(until) {
			until = t
		}
	}
	return until
}

func (m *swarmManager) sameLedger(a, b swarmCard, now time.Time) bool {
	return m.ledgerExpiry(a, b, now).Unix() > now.Unix()
}

type ledgerScopeStatus struct {
	State         string           `json:"state"`
	Reason        string           `json:"reason"`
	Peers         []string         `json:"peers"`
	PeerExpiresAt map[string]int64 `json:"peer_expires_at,omitempty"`
	At            int64            `json:"at"`
	ExpiresAt     int64            `json:"expires_at"`
}

// Called only from the site's authenticated swarm management handler. Never
// project a marker, a database identifier, or an inferred transitive peer.
func (m *swarmManager) addLedgerScopes(status map[string]any, r *http.Request, nodes []topologyNode, now time.Time) {
	if session, ok := r.Context().Value(operatorSessionKey{}).(operator.Session); ok && session.Account.Role != operator.Administrator {
		return
	}
	out := make(map[string]*ledgerScopeStatus, len(nodes))
	var live []swarmCard
	for _, n := range nodes {
		if n.Registration != "active" {
			continue
		}
		display := &ledgerScopeStatus{State: "unconfirmed", Reason: "unconfirmed", Peers: []string{}}
		out[n.ID] = display
		o, ok := m.scopes[n.ID]
		if !ok || o.hidden {
			continue
		}
		if o.generation != n.RegistrationVersion {
			display.Reason = "generation_mismatch"
			continue
		}
		display.At, display.ExpiresAt = o.at.Unix(), o.at.Add(topologyPolicyFreshFor).Unix()
		target := m.autoTarget(n, now)
		switch {
		case now.Before(o.at) || now.Sub(o.at) >= topologyPolicyFreshFor:
			display.State, display.Reason = "stale", "stale"
		case len(o.issued) == 0:
			display.State, display.Reason = "unavailable", "unavailable"
		case target.Reason != "available":
			display.State, display.Reason = "unavailable", target.Reason
		default:
			display.State, display.Reason = "alone", "awaiting_peer"
			display.ExpiresAt = min(display.ExpiresAt, m.budgets[n.ID].at.Add(topologyPolicyFreshFor).Unix())
			live = append(live, swarmCard{Node: n.ID, Generation: o.generation})
		}
	}
	for i, a := range live {
		for _, b := range live[i+1:] {
			// autoTarget already checked both grants. Compare each direction
			// once and keep its specific deadline, not the entire group's.
			x, y := m.scopes[a.Node], m.scopes[b.Node]
			ab, ba := x.observed(y, now).Unix(), y.observed(x, now).Unix()
			until := min(ab, ba, m.budgets[a.Node].at.Add(topologyPolicyFreshFor).Unix(), m.budgets[b.Node].at.Add(topologyPolicyFreshFor).Unix())
			if until <= now.Unix() {
				if (ab > now.Unix()) != (ba > now.Unix()) {
					for _, id := range []string{a.Node, b.Node} {
						if out[id].State == "alone" {
							out[id].Reason = "one_way"
						}
					}
				}
				continue
			}
			for _, pair := range [][2]string{{a.Node, b.Node}, {b.Node, a.Node}} {
				d := out[pair[0]]
				d.State, d.Reason = "shared", "shared"
				if d.PeerExpiresAt == nil {
					d.PeerExpiresAt = make(map[string]int64)
				}
				d.PeerExpiresAt[pair[1]] = until
				d.Peers = append(d.Peers, pair[1])
				d.ExpiresAt = min(d.ExpiresAt, until)
			}
		}
		slices.Sort(out[a.Node].Peers)
	}
	status["ledger_scopes"] = out
}
