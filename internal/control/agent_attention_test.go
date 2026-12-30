package control

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/engine"
	"github.com/Coff0xc/sahara/internal/job"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/google/uuid"
)

func TestAgentAttentionAndCorroboration(t *testing.T) {
	f := newControlFixture(t)
	ctx, db := t.Context(), f.server.Store
	if _, ok, err := db.ChangePolicy(ctx, model.PolicyChange{ExpectedVersion: 1, Mode: "adaptive", ChallengeEnabled: true, SamplePercent: 100, TTLSeconds: 600}, "edge-01"); err != nil || !ok {
		t.Fatal(err)
	}
	e := engine.Engine{Store: db, NodeID: "edge-01", MaxEvents: 200}
	type document struct {
		Ticket, Plan string
		Board        job.Board
		Handoff      struct{ Reference string }
	}
	send := func(protocol, key, target, ref, choice string, status int) (string, document) {
		t.Helper()
		o := model.Observation{EventID: uuid.New(), SensorID: "edge-01-" + protocol, Transport: protocol, Respond: true,
			PeerRef: strings.Repeat("b", 24), SessionKey: strings.Repeat(key, 64), Method: "POST", Target: model.Target(target)}
		if protocol == "ssh" {
			o.Method = "SSH"
		} else if target == job.Open {
			o.Method = "GET"
		}
		if target == job.Receipt || target == job.Open && ref != "" {
			o.HandoffProof, _ = job.HandoffProof(ref)
			o.WorkflowChain = true
		} else {
			o.JobProof, _ = job.Proof(target, ref, choice)
			o.WorkflowChain = target == job.Preview
		}
		r, err := e.Interact(ctx, o, "")
		var d document
		if err != nil || r.Status != status || json.Unmarshal([]byte(r.Body), &d) != nil {
			t.Fatalf("%s/%s: status %d, err %v", protocol, target, r.Status, err)
		}
		return o.EventID.String(), d
	}
	preview := func(protocol, key, ref string) document {
		_, d := send(protocol, key, job.Open, ref, "", 200)
		_, d = send(protocol, key, job.List, d.Ticket, "", 200)
		for _, status := range []int{409, 200} {
			var best job.Option
			for _, opt := range d.Board.Options {
				if opt.Ready && (best.ID == "" || d.Board.Priority == "lowest" && opt.Value < best.Value || d.Board.Priority == "highest" && opt.Value > best.Value) {
					best = opt
				}
			}
			_, d = send(protocol, key, job.Preview, d.Board.Revision, best.ID, status)
		}
		return d
	}
	h := preview("http", "1", "")
	s := preview("ssh", "2", h.Handoff.Reference)
	anchor, _ := send("http", "3", job.Receipt, s.Handoff.Reference, "", 200)
	event, _ := send("ssh", "2", job.Submit, s.Plan, "", 403)
	send("ssh", "2", job.Submit, s.Plan, "", 403)
	response := f.request(t, "GET", "/api/v1/alerts?status=open&source_filter=all", f.admin, nil)
	var page struct {
		Items []struct {
			Classification string
			Version        int
			Basis          string                 `json:"behavior_review"`
			Permission     struct{ Level string } `json:"permission_risk"`
			Operator       struct{ Type string }
		}
	}
	if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &page) != nil || len(page.Items) != 2 {
		t.Fatal(response.Code, response.Body.String())
	}
	want := map[string]string{"behavior_plan_submit": "high", job.FullReview: "low"}
	for _, item := range page.Items {
		if item.Version != 1 || item.Classification != "suspected_agent" || item.Operator.Type != "unknown" || want[item.Basis] != item.Permission.Level {
			t.Fatal(item)
		}
		delete(want, item.Basis)
	}
	record, err := db.OpenCase(ctx, anchor)
	if err != nil {
		t.Fatal(err)
	}
	list := func(n int) {
		t.Helper()
		w := f.request(t, "GET", "/api/v1/alerts?view=corroborated&source_filter=all", f.admin, nil)
		var result struct{ Items []store.CorroboratedSequence }
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &result) != nil || len(result.Items) != n || n > 0 && result.Items[0].Event != event {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	list(0)
	link, err := db.ReviewCase(ctx, record.ID, store.CaseReviewInput{Operation: uuid.NewString(), Expected: 1, Action: "associate", Reason: "corroborated_sequence", Event: event})
	if err != nil {
		t.Fatal(err)
	}
	list(1)
	if python := os.Getenv("SAHARA_UI_PYTHON"); python != "" {
		site := httptest.NewServer(f.server.Handler)
		defer site.Close()
		runOpsConsole(t, python, `
import os
from playwright.sync_api import sync_playwright,expect
url,key=input(),input()
with sync_playwright() as p:
    b=p.chromium.launch(executable_path=os.getenv("SAHARA_UI_CHROMIUM"),args=["--disable-background-networking","--no-proxy-server"])
    pg=b.new_page(viewport={"width":375,"height":812})
    pg.set_default_timeout(5000)
    errors=[]
    pg.on("pageerror",lambda e:errors.append(str(e)))
    pg.route("**/*",lambda r:r.continue_() if r.request.url.startswith(url+"/") else r.abort())
    pg.goto(url)
    pg.fill("#token:enabled",key)
    pg.click("#login-form button")
    expect(pg.locator("#alerts-open-count")).to_have_text("2")
    expect(pg.locator("#activity-comparison")).to_contain_text("上一完整小时")
    pg.click("#console-language")
    expect(pg.locator("#activity-comparison")).to_contain_text("Last full hour")
    assert pg.evaluate("document.documentElement.scrollWidth<=innerWidth")
    pg.click("#view-alerts")
    expect(pg.locator("#alert-rows tr")).to_have_count(2)
    assert pg.input_value("#alert-filter")=="open" and pg.input_value("#alert-source-filter")=="all"
    pg.click("#alert-high")
    expect(pg.locator("#alert-rows tr:visible")).to_have_count(1)
    pg.click("#alert-manual")
    expect(pg.locator("#alert-correlations code")).to_have_count(1)
    assert pg.evaluate("document.documentElement.scrollWidth<=innerWidth")
    pg.click("#alert-agents")
    expect(pg.locator("#classification")).to_have_value("suspected_agent")
    expect(pg.locator("#session-rows tr")).to_have_count(2)
    assert not errors,errors
    b.close()
`, []string{site.URL, f.admin})
	}
	if _, err := db.ReviewCase(ctx, record.ID, store.CaseReviewInput{Operation: uuid.NewString(), Expected: 2, Action: "withdraw", Reason: "insufficient_evidence", Withdraws: link.ID}); err != nil {
		t.Fatal(err)
	}
	list(0)
}
