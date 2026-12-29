package control

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Coff0xc/sahara/internal/swarm"
)

func TestSwarmDeployment(t *testing.T) {
	f := newControlFixture(t)
	v := registeredRuntime(t, f, "http")
	service, _ := swarm.Lookup("erp")
	card := swarmCard{Node: "edge-01", Generation: 1, Language: "auto", X: 25, Y: 160, Services: []string{service.ID, "crm"}}
	publish := func(version int, confirmed bool, cards []swarmCard, token string, status int) {
		t.Helper()
		res := f.request(t, http.MethodPut, "/api/v1/swarm", token, map[string]any{"expected": version, "confirm": confirmed, "cards": cards})
		if res.Code != status {
			t.Fatalf("publish %d want %d: %s", res.Code, status, res.Body)
		}
	}
	apply := func() {
		t.Helper()
		if err := v.Synchronize(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	visit := func(method string) *httptest.ResponseRecorder {
		t.Helper()
		out := httptest.NewRecorder()
		req := httptest.NewRequest(method, service.Path+"?event=%3Ctool_call%3E", nil)
		req.Header.Set("Accept-Language", "de;q=0.1, fr-CA;q=0.8, en;q=0")
		v.Handler().ServeHTTP(out, req)
		return out
	}
	publish(0, true, []swarmCard{card}, f.node, 401)
	publish(0, false, []swarmCard{card}, f.admin, 422)
	publish(0, true, []swarmCard{card, card}, f.admin, 422)
	invalid := card
	invalid.Services = []string{"unlisted"}
	publish(0, true, []swarmCard{invalid}, f.admin, 422)
	invalid = card
	invalid.Generation = 2
	publish(0, true, []swarmCard{invalid}, f.admin, 409)
	publish(0, true, []swarmCard{card}, f.admin, 200)
	publish(0, true, []swarmCard{card}, f.admin, 409)
	apply()
	res := visit("GET")
	if res.Code != 200 || res.Header().Get("Content-Language") != "fr" || !json.Valid(res.Body.Bytes()) {
		t.Fatalf("read: %d %v %s", res.Code, res.Header(), res.Body)
	}
	if res := visit("POST"); res.Code != 405 {
		t.Fatalf("write: %d", res.Code)
	}
	if res := visit("HEAD"); res.Code != 200 || res.Body.Len() != 0 {
		t.Fatalf("HEAD: %d", res.Code)
	}
	apply()
	var traces int
	if err := f.server.Store.DB.QueryRowContext(t.Context(), "SELECT count(*) FROM events WHERE instr(signals, 'agent_trace') > 0").Scan(&traces); err != nil || traces < 1 {
		t.Fatal("expected passive tool marker in retained events", traces, err)
	}
	var site struct {
		Plan    swarmPlan
		Reports map[string]swarmObservation
	}
	r := f.request(t, "GET", "/api/v1/swarm", f.admin, nil)
	if err := json.Unmarshal(r.Body.Bytes(), &site); err != nil || site.Plan.Revision != 1 || site.Reports[card.Node].Counts[service.ID] != 2 {
		t.Fatalf("receipt: %v %v %v", err, site.Plan, site.Reports)
	}
	restored := &Server{Store: f.server.Store}
	if err := restored.loadSwarm(t.Context()); err != nil || restored.swarm.current.Revision != 1 || len(restored.swarm.current.Cards) != 1 {
		t.Fatal("persistent plan", err)
	}
	if len(restored.swarm.exchange(card.Node, 2, nil).Services) > 0 {
		t.Fatal("stale node generation received deployment")
	}
	publish(1, true, []swarmCard{}, f.admin, 200)
	apply()
	if res := visit("GET"); res.Header().Get("Content-Language") != "" || res.Code == 200 {
		t.Fatalf("withdraw: %d %s", res.Code, res.Body)
	}
	if ok, err := f.server.Store.VerifyAudit(t.Context()); err != nil || !ok {
		t.Fatal("audit", err)
	}
}
