package control

import (
	"encoding/base64"
	"net/http"
	"slices"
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
	seen       map[ledgerMarker]bool
}

func ledgerMarkers(wire string) []ledgerMarker {
	if len(wire) > base64.RawURLEncoding.EncodedLen(16*64) {
		return nil
	}
	raw, err := base64.RawURLEncoding.Strict().DecodeString(wire)
	if err != nil || len(raw) == 0 || len(raw)%16 != 0 || base64.RawURLEncoding.EncodeToString(raw) != wire {
		return nil
	}
	markers := make([]ledgerMarker, 0, len(raw)/16)
	for len(raw) > 0 {
		marker := ledgerMarker(raw[:16])
		if marker == (ledgerMarker{}) || slices.Contains(markers, marker) {
			return nil
		}
		markers = append(markers, marker)
		raw = raw[16:]
	}
	return markers
}

func validLedgerScope(wire string) bool {
	return wire == "" || wire == "-" || ledgerMarkers(wire) != nil
}

func (m *swarmManager) observeLedgerScope(id string, generation int, wire string, now time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	last := m.scopes[id]
	if generation < 1 || generation < last.generation || (last.generation == generation && now.Before(last.at)) {
		return
	}
	if wire == "" {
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
	o := ledgerScopeObservation{generation: generation, at: now}
	if markers := ledgerMarkers(wire); len(markers) > 0 {
		// Retries of the same write cannot renew a lease. Only an independently
		// committed probe generates a new local marker.
		if generation == last.generation && slices.ContainsFunc(last.issued, func(s ledgerStamp) bool {
			return s.marker == markers[0]
		}) {
			return
		}
		o.issued = []ledgerStamp{{markers[0], now}}
		o.seen = make(map[ledgerMarker]bool, len(markers)-1)
		for _, token := range markers[1:] {
			o.seen[token] = true
		}
		if generation == last.generation {
			for _, stamp := range last.issued {
				if now.Sub(stamp.at) >= topologyPolicyFreshFor || len(o.issued) >= 16 {
					break
				}
				o.issued = append(o.issued, stamp)
			}
		}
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
	return m.ledgerExpiry(a, b, now).After(now)
}

type ledgerScopeStatus struct {
	State     string   `json:"state"`
	Peers     []string `json:"peers"`
	At        int64    `json:"at"`
	ExpiresAt int64    `json:"expires_at"`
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
		display := &ledgerScopeStatus{State: "unconfirmed", Peers: []string{}}
		out[n.ID] = display
		o, ok := m.scopes[n.ID]
		if !ok || o.generation != n.RegistrationVersion {
			continue
		}
		display.At, display.ExpiresAt = o.at.Unix(), o.at.Add(topologyPolicyFreshFor).Unix()
		switch {
		case now.Before(o.at) || now.Sub(o.at) >= topologyPolicyFreshFor:
			display.State = "stale"
		case len(o.issued) == 0 || m.autoTarget(n, now).Reason != "available":
			display.State = "unavailable"
		default:
			display.State = "alone"
			live = append(live, swarmCard{Node: n.ID, Generation: o.generation})
		}
	}
	for i, a := range live {
		for _, b := range live[i+1:] {
			until := m.ledgerExpiry(a, b, now).Unix()
			if until <= now.Unix() {
				continue
			}
			for _, pair := range [][2]string{{a.Node, b.Node}, {b.Node, a.Node}} {
				d := out[pair[0]]
				d.State = "shared"
				d.Peers = append(d.Peers, pair[1])
				d.ExpiresAt = min(d.ExpiresAt, until)
			}
		}
		slices.Sort(out[a.Node].Peers)
	}
	status["ledger_scopes"] = out
}
