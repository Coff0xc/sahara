package control

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/Coff0xc/sahara/internal/nodes"
	"github.com/Coff0xc/sahara/internal/sensor"
	"github.com/Coff0xc/sahara/internal/swarm"
)

func capacityServices() []string {
	var services []string
	for _, svc := range swarm.Catalog[25 : 25+swarm.MaxServices] {
		services = append(services, svc.ID)
	}
	return services
}

func TestSwarmCapacityStation(t *testing.T) {
	ctx := t.Context()
	f := newControlFixtureWithConfig(t, func(c *config.Config) { c.MaxNodes = enterprise.PlanNodeLimit })
	slots := swarm.MaxServices
	cards := make([]swarmCard, 0, enterprise.PlanNodeLimit)
	register := func(id string) error {
		_, err := f.server.Registry.Create(ctx, nodes.CreateInput{ID: id, Label: id, ControlURL: "https://hub.example"})
		return err
	}
	for i := 1; i <= enterprise.PlanNodeLimit; i++ {
		id := fmt.Sprintf("edge-%02d", i)
		if i > 1 {
			if err := register(id); err != nil {
				t.Fatal(err)
			}
		}
		cards = append(cards, swarmCard{Node: id, Generation: 1, Services: capacityServices()})
	}
	if !errors.Is(register("edge-over"), nodes.ErrCapacity) || !errors.Is(register(cards[0].Node), nodes.ErrConflict) {
		t.Fatal("registration overcommit")
	}
	const path = "/api/v1/swarm"
	change := swarmChange{Cards: cards, Confirm: true}
	publish := func(status int) {
		t.Helper()
		if r := f.request(t, "PUT", path, f.admin, change); r.Code != status {
			t.Fatalf("publish status %d, want %d", r.Code, status)
		}
	}
	publish(409)
	for _, card := range cards {
		f.server.swarm.exchangeCapacity(card.Node, 1, nil, &slots)
	}
	change.Cards[0].Services[1] = change.Cards[0].Services[0]
	publish(422)
	change.Cards[0].Services = capacityServices()
	publish(200)
	publish(409)
	restored := &Server{Store: f.server.Store}
	if err := restored.loadSwarm(ctx); err != nil {
		t.Fatal(err)
	}
	total := 0
	for _, card := range cards {
		if len(restored.swarm.exchange(card.Node, 1, nil).Services) != 0 {
			t.Fatal("grant survived restart")
		}
		p := restored.swarm.exchangeCapacity(card.Node, 1, nil, &slots)
		if p.Revision != 1 || len(p.Services) != slots {
			t.Fatal("missing assignment")
		}
		total += len(p.Services)
	}
	if total != 4096 {
		t.Fatal(total)
	}
	change.Expected = 1
	change.Cards = []swarmCard{}
	publish(200)
	if ok, err := f.server.Store.VerifyAudit(ctx); err != nil || !ok {
		t.Fatal("audit failure", err)
	}
}

type capacityTransport struct{ handler http.Handler }

func (c capacityTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	w := httptest.NewRecorder()
	r.RemoteAddr = "127.0.0.1:43210"
	c.handler.ServeHTTP(w, r)
	return w.Result(), nil
}

// The real heartbeat codec and route handler run in-process without sockets.
func TestSwarmCapacityLifecycle(t *testing.T) {
	f := newControlFixture(t)
	identity, ok, err := f.server.Registry.Authenticate(t.Context(), f.node)
	if err != nil || !ok {
		t.Fatal("fixture registration")
	}
	cfg := config.Defaults()
	cfg.NodeID, cfg.SensorID = identity.ID, identity.ID+"-http"
	cfg.StateDir, cfg.ControlURL = t.TempDir(), "https://hub.invalid"
	cfg.PersonaSeed, cfg.EvidenceKey = identity.PersonaSeed, identity.EvidenceKey
	cfg.SensorToken, cfg.PrivacyKey = f.node, strings.Repeat("p", 48)
	cfg.SwarmSlots = swarm.MaxServices
	v, err := sensor.NewHTTP(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = v.Close() })
	v.Client.Transport = capacityTransport{f.server.Handler}
	v.WorkflowBuild = Version
	v.SetListening(true)
	syncNode := func() {
		t.Helper()
		if err := v.Synchronize(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	const path = "/api/v1/swarm"
	status := func(limit int, ready bool) {
		t.Helper()
		r := f.request(t, "GET", path+"?light=1", f.admin, nil)
		var got struct {
			Limits map[string]int `json:"service_limits"`
			Ready  map[string]bool
		}
		if r.Code != 200 || json.Unmarshal(r.Body.Bytes(), &got) != nil || len(got.Limits) != 1 || got.Limits[cfg.NodeID] != limit || got.Ready[cfg.NodeID] != ready {
			t.Fatalf("limits %v ready %v", got.Limits, got.Ready)
		}
	}
	syncNode()
	status(swarm.LegacyServices, false)
	syncNode()
	status(swarm.MaxServices, false)
	services := capacityServices()
	change := swarmChange{Confirm: true, Cards: []swarmCard{{Generation: 1, Node: cfg.NodeID, Services: services}}}
	if r := f.request(t, "PUT", path, f.admin, change); r.Code != 200 {
		t.Fatal("publish", r.Code)
	}
	syncNode()
	syncNode()
	status(swarm.MaxServices, true)
	svc, _ := swarm.Lookup(services[len(services)-1])
	visit := func() bool {
		w := httptest.NewRecorder()
		v.Handler().ServeHTTP(w, httptest.NewRequest("GET", svc.Path, nil))
		return w.Code == 200 && w.Header().Get("Content-Language") != "" && json.Valid(w.Body.Bytes())
	}
	if !visit() {
		t.Fatal("64th route missing")
	}
	v.Config.SwarmSlots = 0
	syncNode()
	status(0, false)
	if visit() {
		t.Fatal("disabled route still active")
	}
	change.Expected = 1
	if r := f.request(t, "PUT", path, f.admin, change); r.Code != 409 {
		t.Fatal("disabled node accepted", r.Code)
	}
	change.Confirm, change.Action = false, "preflight"
	var result struct{ OK bool }
	if r := f.request(t, "PUT", path, f.admin, change); r.Code != 200 || json.Unmarshal(r.Body.Bytes(), &result) != nil || result.OK {
		t.Fatal("preflight missed disabled budget")
	}
	v.Config.SwarmSlots = swarm.MaxServices
	syncNode()
	syncNode()
	status(swarm.MaxServices, true)
	change = swarmChange{Expected: 1, Confirm: true, Cards: []swarmCard{}}
	if r := f.request(t, "PUT", path, f.admin, change); r.Code != 200 {
		t.Fatal("withdrawal", r.Code)
	}
	syncNode()
	if visit() {
		t.Fatal("withdrawn route still active")
	}
}

func TestSwarmCapacityGeneration(t *testing.T) {
	m := new(swarmManager)
	slots := swarm.MaxServices
	m.exchangeCapacity("edge", 1, nil, &slots)
	if m.serviceLimit("edge", 1, time.Now().Add(time.Minute)) != swarm.LegacyServices || m.serviceLimit("edge", 2, time.Now()) != swarm.LegacyServices {
		t.Fatal("stale capacity reused")
	}
	zero := 0
	m.exchangeCapacity("edge", 2, nil, &zero)
	m.exchangeCapacity("edge", 1, nil, &slots)
	m.exchange("edge", 2, nil)
	if m.serviceLimit("edge", 2, time.Now().Add(time.Minute)) != 0 {
		t.Fatal("stale heartbeat enlarged capacity")
	}
}
