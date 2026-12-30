package control

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/operator"
)

func scopeFixtureWire(tokens ...byte) string {
	var raw []byte
	for _, n := range tokens {
		raw = append(raw, bytes.Repeat([]byte{n}, 16)...)
	}
	return base64.RawURLEncoding.EncodeToString(raw)
}

func TestLedgerScopeCrossNode(t *testing.T) {
	var m swarmManager
	var nodes []topologyNode
	slots := 1
	for _, id := range []string{"a", "b", "c", "d", "e"} {
		m.exchangeCapacity(id, 1, nil, &slots)
		nodes = append(nodes, topologyNode{ID: id, Registration: "active", RegistrationVersion: 1, Services: []topologyService{{Name: "http", State: "ready", PolicyStatus: "matched"}}})
	}
	now := time.Now()
	plan := func(want string) []swarmCard {
		t.Helper()
		cards, why := m.autoCards(nodes, 5, "manufacturing", now, 0, &swarmAutoCapacity{})
		if why != want {
			t.Fatalf("plan %s, want %s", why, want)
		}
		return cards
	}
	status := func() map[string]*ledgerScopeStatus {
		t.Helper()
		payload := map[string]any{}
		m.addLedgerScopes(payload, httptest.NewRequest("GET", "/api/v1/swarm", nil), nodes, now)
		raw, err := json.Marshal(payload)
		if err != nil || bytes.Contains(raw, []byte(scopeFixtureWire(2, 1))) || bytes.Contains(raw, []byte(scopeFixtureWire(3, 2))) {
			t.Fatal("wire value in management status")
		}
		return payload["ledger_scopes"].(map[string]*ledgerScopeStatus)
	}
	plan("chain_capacity")
	m.observeLedgerScope("a", 1, scopeFixtureWire(1), now)
	m.observeLedgerScope("b", 1, scopeFixtureWire(2, 1), now)
	if status()["a"].State != "alone" {
		t.Fatal("accepted one-way read")
	}
	plan("chain_capacity")
	now = now.Add(time.Second)
	m.observeLedgerScope("a", 1, scopeFixtureWire(3, 2), now)
	m.observeLedgerScope("c", 1, scopeFixtureWire(4, 2), now)
	view := status()
	if view["a"].State != "shared" || !slices.Equal(view["a"].Peers, []string{"b"}) || !slices.Equal(view["b"].Peers, []string{"a"}) || view["c"].State != "alone" || view["d"].State != "unconfirmed" {
		t.Fatal("pairwise scope projection failed")
	}
	cards := plan("ok")
	if !m.autoChainReady(cards, "manufacturing", now) {
		t.Fatal("confirmed cross-node handoff denied")
	}
	nodes[1].DesiredPolicy.Mode = "paused"
	if status()["a"].State != "alone" || status()["b"].State != "unavailable" {
		t.Fatal("paused peer still live")
	}
	nodes[1].DesiredPolicy.Mode = ""
	nodes[1].RegistrationVersion = 2
	if status()["b"].State != "unconfirmed" || len(status()["a"].Peers) != 0 {
		t.Fatal("old registration displayed")
	}
	nodes[1].RegistrationVersion = 1
	now = now.Add(29 * time.Second)
	for _, n := range nodes {
		m.budgets[n.ID] = swarmBudget{1, 1, now}
	}
	m.observeLedgerScope("b", 1, scopeFixtureWire(2, 1), now)
	if status()["b"].State != "stale" || m.autoChainReady(cards, "manufacturing", now) {
		t.Fatal("duplicate renewed expired scope")
	}
	plan("chain_capacity")
	m.observeLedgerScope("b", 1, "-", now)
	if status()["b"].State != "unavailable" {
		t.Fatal("missing immediate withdrawal")
	}
	m.observeLedgerScope("b", 1, "", now)
	if status()["b"].State != "unconfirmed" {
		t.Fatal("legacy sender retained scope")
	}
}

func TestLedgerScopeVisibility(t *testing.T) {
	for _, wire := range []string{"x", scopeFixtureWire(0), scopeFixtureWire(1, 1), scopeFixtureWire(3) + "\n", strings.Repeat("a", 1400)} {
		if validLedgerScope(wire) {
			t.Fatal("malformed scope accepted")
		}
	}
	var m swarmManager
	s := operator.Session{}
	s.Account.Role = operator.Analyst
	ctx := context.WithValue(t.Context(), operatorSessionKey{}, s)
	payload := map[string]any{}
	m.addLedgerScopes(payload, httptest.NewRequestWithContext(ctx, "GET", "/api/v1/swarm", nil), nil, time.Now())
	if len(payload) > 0 {
		t.Fatal("scope visible to non-administrator")
	}
}

func TestLedgerScopeHeartbeat(t *testing.T) {
	f := newControlFixture(t)
	send := func(role, wire string, want int) {
		t.Helper()
		res := f.request(t, "POST", "/internal/v1/heartbeat", f.node, map[string]any{"sensor_id": "edge-01-" + role, "pending": 0, "ledger_scope": wire})
		if res.Code != want {
			t.Fatalf("heartbeat status %d, want %d", res.Code, want)
		}
		if want == 200 {
			var ack struct {
				Version int `json:"ledger_scope_version"`
			}
			if json.Unmarshal(res.Body.Bytes(), &ack) != nil || ack.Version != 1 || strings.Contains(res.Body.String(), wire) {
				t.Fatal("invalid capability acknowledgement")
			}
		}
	}
	send("ssh", scopeFixtureWire(1), 422)
	send("http", "bad", 422)
	send("http", scopeFixtureWire(1), 200)
	for _, q := range []string{"", "?light=1"} {
		res := f.request(t, "GET", "/api/v1/swarm"+q, f.admin, nil)
		var data struct {
			Scopes map[string]ledgerScopeStatus `json:"ledger_scopes"`
		}
		if res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &data) != nil || data.Scopes["edge-01"].State != "unavailable" || strings.Contains(res.Body.String(), scopeFixtureWire(1)) {
			t.Fatal("management status must withhold markers and require capacity")
		}
	}
}
