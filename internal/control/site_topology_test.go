package control

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/model"
)

func TestSiteTopologyCurrentRegistration(t *testing.T) {
	f := newControlFixture(t)
	const path = "/api/v1/site-topology"
	type response struct {
		Sites []struct {
			State string
			Nodes []topologyNode
		}
	}
	read := func() topologyNode {
		t.Helper()
		res := f.request(t, http.MethodGet, path, f.admin, nil)
		if res.Code != http.StatusOK {
			t.Fatalf("topology: %d %s", res.Code, res.Body.String())
		}
		var out response
		if err := json.Unmarshal(res.Body.Bytes(), &out); err != nil || len(out.Sites) != 1 || len(out.Sites[0].Nodes) != 1 {
			t.Fatalf("invalid topology: %+v %v", out, err)
		}
		return out.Sites[0].Nodes[0]
	}
	if out := read(); out.State != "degraded" || out.Services[0].State != "unknown" {
		t.Fatalf("registration without report: %+v", out)
	}
	if got := f.request(t, http.MethodGet, path, f.node, nil); got.Code != http.StatusUnauthorized {
		t.Fatalf("node accessed administrative topology: %d", got.Code)
	}
	for _, name := range []string{"http", "ssh"} {
		got := f.request(t, http.MethodPost, "/internal/v1/heartbeat", f.node, heartbeatInput{
			SensorID: "edge-01-" + name, Workflow: &model.WorkflowCapabilities{Version: "1", Listening: true},
		})
		if got.Code != http.StatusOK {
			t.Fatalf("heartbeat: %d %s", got.Code, got.Body.String())
		}
	}
	if out := read(); out.State != "reported" || out.Services[2].State != "unknown" || out.PolicyReport != "not_reported" {
		t.Fatalf("authenticated reports: %+v", out)
	}
	f.server.terminalMu.Lock()
	sample := f.server.topologySamples["edge-01-http"]
	sample.Seen = time.Now().Add(-2 * time.Minute)
	f.server.topologySamples["edge-01-http"] = sample
	f.server.terminalMu.Unlock()
	if out := read(); out.State != "degraded" || out.Services[0].State != "stale" {
		t.Fatalf("expired report: %+v", out)
	}
	if _, err := f.server.Registry.Credential(t.Context(), "edge-01", 1, true); err != nil {
		t.Fatal(err)
	}
	if out := read(); out.RegistrationVersion != 2 || out.Services[0].State != "unknown" || out.Services[1].State != "unknown" {
		t.Fatalf("rotation did not invalidate previous reports: %+v", out)
	}
	if _, err := f.server.Registry.Credential(t.Context(), "edge-01", 2, false); err != nil {
		t.Fatal(err)
	}
	if out := read(); out.State != "revoked" || out.Services[0].State != "revoked" {
		t.Fatalf("revoked registration: %+v", out)
	}
}
