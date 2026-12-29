package control

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/swarm"
)

type faultResponseWriter struct {
	*httptest.ResponseRecorder
	short bool
}

func (w faultResponseWriter) Write(p []byte) (int, error) {
	if w.short {
		return len(p) - 1, nil
	}
	return 0, errors.New("private failure details")
}

func TestSwarmReadOutcomes(t *testing.T) {
	f := newControlFixture(t)
	v := registeredRuntime(t, f, "http")
	ctx := t.Context()
	card := swarmCard{Node: "edge-01", Generation: 1, RequirePurchase: true, Services: []string{"erp", "crm"}}
	// A missing binding must block a full rollout. Exercise the missing-bundle
	// response on the explicitly selected trial node instead.
	if err := f.server.commitSwarm(ctx, swarmChange{Cards: []swarmCard{card}}); err == nil {
		t.Fatal("missing bundle passed full rollout")
	}
	if err := f.server.commitSwarm(ctx, swarmChange{Action: "trial", Node: card.Node, Cards: []swarmCard{card}}); err != nil {
		t.Fatal(err)
	}
	sync := func() {
		t.Helper()
		if err := v.Synchronize(ctx); err != nil {
			t.Fatal(err)
		}
	}
	sync()
	want := []struct {
		id, method, state, reason string
		code                      int
	}{
		{"erp", "GET", "render_failed", "binding_unavailable", 503},
		{"crm", "GET", "write_failed", "write_error", 200},
		{"crm", "GET", "write_succeeded", "receipt_unknown", 200},
		{"crm", "GET", "write_failed", "short_write", 200},
		{"crm", "HEAD", "write_succeeded", "receipt_unknown", 200},
	}
	for _, tc := range want {
		svc, _ := swarm.Lookup(tc.id)
		req := httptest.NewRequest(tc.method, svc.Path+"?q=private-input", nil)
		rec := httptest.NewRecorder()
		var w http.ResponseWriter = rec
		if tc.state == "write_failed" {
			w = faultResponseWriter{rec, tc.reason == "short_write"}
		}
		v.Handler().ServeHTTP(w, req)
		if rec.Code != tc.code || tc.method == "HEAD" && rec.Body.Len() != 0 {
			t.Fatalf("%+v: status %d", tc, rec.Code)
		}
	}
	sync()
	res := f.request(t, "GET", "/api/v1/swarm?light=1", f.admin, nil)
	var data struct{ Reports map[string]swarm.Report }
	if res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &data) != nil || strings.Contains(res.Body.String(), "private-input") || strings.Contains(res.Body.String(), "private failure details") {
		t.Fatal("invalid report or leaked request/error text")
	}
	report := data.Reports[card.Node]
	results := report.ReadResults
	if !report.Valid() || results == nil || results.RenderFailed != 1 || results.WriteFailed != 2 || len(results.Recent) != len(want) || report.Counts["erp"] != 0 || report.Counts["crm"] != 2 {
		t.Fatalf("incorrect write counts: %+v, %+v", report, results)
	}
	for i, out := range results.Recent {
		tc := want[i]
		if out.Service != tc.id || out.Revision != 1 || out.Method != tc.method || out.State != tc.state || out.Reason != tc.reason {
			t.Errorf("result %d: %+v want %+v", i, out, tc)
		}
		var count int
		if err := f.server.Store.DB.QueryRowContext(ctx, "SELECT count(*) FROM events e JOIN event_evidence a ON a.event_id=e.id WHERE e.id=?", out.EventID).Scan(&count); err != nil || count != 1 {
			t.Fatalf("result %d has no recorded observation: %v", i, err)
		}
	}
	results.Recent[2].Reason = "confirmed"
	if report.Valid() {
		t.Fatal("an HTTP write cannot establish receipt")
	}
}
