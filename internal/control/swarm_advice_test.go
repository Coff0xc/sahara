package control

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/llm"
	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/google/uuid"
)

const swarmAdviceFixture = `{"groups":[{"group":"finance","services":["finance-reconciliation","finance-clearing-batches"],"copies":1,"placement":"together"}]}`

func TestSwarmAdvice(t *testing.T) {
	var calls atomic.Int32
	const endpoint = "/api/v1/swarm/advice"
	const answer = swarmAdviceFixture
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		for _, bad := range []string{"edge-01", "registration", "request_id", "/v1/", "https://", "CB-7"} {
			if strings.Contains(string(raw), bad) {
				t.Errorf("unexpected provider field %s", bad)
			}
		}
		reply := answer
		switch calls.Add(1) {
		case 2:
			reply = strings.Replace(answer, `"copies":1`, `"copies":1,"port":1`, 1)
		case 3:
			reply = strings.Replace(answer, "finance-reconciliation", "erp", 1)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []map[string]any{{"message": map[string]string{"content": reply}, "finish_reason": "stop"}}})
	}))
	defer provider.Close()
	f := newControlFixtureWithConfig(t, func(c *config.Config) {
		c.ReviewURL = provider.URL + "/chat"
		c.ReviewModel = "preview-local"
	})
	req := swarmAdviceRequest{RequestID: uuid.NewString(), Industry: "finance", Nodes: 1, Budget: 2, Maintenance: 2}
	analyst := loginTestOperator(t, f, provisionTestOperator(t, f, operator.Analyst))
	automationRequest(t, f, "POST", endpoint, analyst, req, 403)
	bad := req
	bad.Industry = "not-in-catalog"
	automationRequest(t, f, "POST", endpoint, f.admin, bad, 422)
	bad = req
	bad.Budget = 25
	automationRequest(t, f, "POST", endpoint, f.admin, bad, 422)
	if calls.Load() != 0 {
		t.Fatal("provider called before validation")
	}
	var preview struct {
		llm.SwarmProposal
		Cards   []swarmCard
		Changes int
	}
	raw := automationRequest(t, f, "POST", endpoint, f.admin, req, 200)
	if json.Unmarshal(raw, &preview) != nil || preview.CallID == "" || preview.Model != "preview-local" || len(preview.Groups) != 1 || len(preview.Cards) != 1 || preview.Changes != 2 || preview.Cards[0].Node != "edge-01" || !validCards(preview.Cards) {
		t.Fatal("invalid preview")
	}
	assertStructuredModelAudit(t, f, 1, 1, 0, "swarm_plan", "success", "accepted")
	automationRequest(t, f, "POST", endpoint, f.admin, req, 409)
	if calls.Load() != 1 {
		t.Fatal("retry charged twice")
	}
	for i := range 4 {
		req.RequestID = uuid.NewString()
		if i == 2 {
			req.Maintenance = 0
		}
		if i == 3 {
			req.Budget = 1
			req.Maintenance = 1
		}
		automationRequest(t, f, "POST", endpoint, f.admin, req, 502)
	}
	if calls.Load() != 5 || f.server.swarm.current.Revision != 0 || len(f.server.swarm.current.Cards) != 0 {
		t.Fatal("unexpected provider count or mutation")
	}
	assertStructuredModelAudit(t, f, 5, 6, 1, "swarm_plan", "failure", "invalid_response")
}

func TestSwarmAdvicePlacement(t *testing.T) {
	targets := []adviceTarget{{"a", 1, 2}, {"b", 1, 2}}
	g := llm.SwarmGroup{Group: "business", Services: []string{"erp", "crm"}, Copies: 2, Placement: "together"}
	cards, changes, ok := allocateSwarmAdvice(targets, nil, []llm.SwarmGroup{g})
	if !ok || changes != 4 {
		t.Fatal("replication")
	}
	if _, n, ok := allocateSwarmAdvice(targets, cards, []llm.SwarmGroup{g}); !ok || n != 0 {
		t.Fatal("retention")
	}
	targets[1].slots = 1
	if _, _, ok := allocateSwarmAdvice(targets, nil, []llm.SwarmGroup{g}); ok {
		t.Fatal("overcommitted copy")
	}
	g.Copies = 1
	g.Placement = "spread"
	if _, n, ok := allocateSwarmAdvice(targets, nil, []llm.SwarmGroup{g}); !ok || n != 2 {
		t.Fatal("spread")
	}
}

func TestSwarmAdviceBrowser(t *testing.T) {
	py := os.Getenv("SAHARA_UI_PYTHON")
	if py == "" {
		t.Skip("set SAHARA_UI_PYTHON for local browser checks")
	}
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []map[string]any{{"message": map[string]string{"content": swarmAdviceFixture}, "finish_reason": "stop"}}})
	}))
	defer provider.Close()
	f := newControlFixtureWithConfig(t, func(c *config.Config) { c.ReviewURL = provider.URL + "/chat"; c.ReviewModel = "preview-local" })
	site := httptest.NewServer(f.server.Handler)
	defer site.Close()
	runOpsConsole(t, py, `
import os
from playwright.sync_api import sync_playwright,expect
url,admin=input(),input()
with sync_playwright() as p:
 b=p.chromium.launch(executable_path=os.environ.get("SAHARA_UI_CHROMIUM"),args=["--disable-background-networking","--disable-sync","--no-proxy-server","--host-resolver-rules=MAP * ~NOTFOUND, EXCLUDE 127.0.0.1"])
 pg=b.new_page()
 pg.route("**/*",lambda r:r.continue_() if r.request.url.startswith(url+"/") else r.abort())
 pg.goto(url)
 pg.fill("#token",admin)
 pg.click("#login-form button")
 pg.click("[data-tab=swarm]")
 pg.click("#sw-ai")
 pg.select_option("#sw-industry","finance")
 pg.click("#sw-preview-ai")
 expect(pg.locator("#sw-ai-preview")).to_contain_text("preview-local")
 expect(pg.locator(".sw-card")).to_have_count(0)
 pg.click("#sw-ai-load")
 expect(pg.locator(".sw-inventory .sw-service")).to_have_count(2)
 pg.click("#sw-undo")
 expect(pg.locator(".sw-card")).to_have_count(0)
 b.close()
`, []string{site.URL, f.admin})
	if f.server.swarm.current.Revision != 0 {
		t.Fatal("preview published")
	}
}
