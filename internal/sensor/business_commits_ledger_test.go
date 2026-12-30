package sensor

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"testing"

	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/swarm"
)

func TestBusinessCommitSharedReviewRestart(t *testing.T) {
	fixture := newSensorFixture(t, false, 120)
	v := fixture.runtime
	cfg := simulationConfig(t)
	var err error
	v.simFlow, err = openSimFlow(cfg)
	if err != nil {
		t.Fatal(err)
	}
	item, _ := swarm.Lookup("hospitality-linen-inventory")
	scene := syntheticSceneUpdate()
	for i := range scene.Active.Industries {
		scene.Active.Industries[i].Variant = 1
		scene.Active.Industries[i].ReviewPercent = 60
	}
	p := &swarm.Program{Generation: 1, Revision: 2, Services: []string{item.ID}, Scene: scene}
	v.swarm.apply(p, v.now())
	w := fulfillmentHTTP(t, v, "", item.Path+"?action=list", "", 200)
	var start businessReply
	if json.Unmarshal(w.Body.Bytes(), &start) != nil || len(w.Result().Cookies()) != 1 {
		t.Fatal("missing session")
	}
	cookie := w.Result().Cookies()[0].String()
	ws := businessHTTP(t, v, cookie, item.Path, fmt.Sprintf(`{"action":"workspace_create","workspace_version":%q}`, start.Version), 200)
	rows := businessHTTP(t, v, cookie, item.Path+"?action=list", "", 200)
	var id string
	var quantity int
	for _, r := range rows.Records {
		if r.State == "intake_review" {
			id, quantity = r.ID, r.Quantity
			break
		}
	}
	if id == "" || !ws.Shared {
		t.Fatal("missing shared review")
	}
	post := func(rev int, action, field, value string) businessReply {
		t.Helper()
		body := fmt.Sprintf(`{"action":%q,"request_id":%q,"workspace_version":%q,"id":%q,"revision":%d,"fields":{%q:%q}}`, action, action, ws.Version, id, rev, field, value)
		return businessHTTP(t, v, cookie, item.Path, body, 200)
	}
	post(1, "exception", "review_issue", "预约规模不符")
	post(2, "resolve", "review_remedy", "重新核对接待名额")
	post(3, "inspect", "verified_qty", strconv.Itoa(quantity))
	if !post(3, "inspect", "verified_qty", strconv.Itoa(quantity)).Replayed {
		t.Fatal("review replay failed")
	}
	batch := v.businessCommitBatch()
	if batch == nil || !batch.Valid() || len(batch.Events) != 3 || len(batch.ledger) != 3 || len(batch.outbox) != 0 {
		t.Fatal("expected only the three committed ledger events")
	}
	expected := map[string]bool{"intake_hold": true, "intake_remedy": true, "intake_review": true}
	for _, event := range batch.Events {
		var data string
		var saved struct {
			Flow *model.SimFlow `json:"simflow"`
		}
		if fixture.database.DB.QueryRow("SELECT response FROM events WHERE id=? AND target='simflow'", event).Scan(&data) != nil ||
			json.Unmarshal([]byte(data), &saved) != nil || saved.Flow == nil || !expected[saved.Flow.Action] {
			t.Fatal("unexpected or duplicated evidence action")
		}
		delete(expected, saved.Flow.Action)
	}

	// Restart with no outbox or session state, before any acknowledgement.
	if err := v.simFlow.Close(); err != nil {
		t.Fatal(err)
	}
	v.simFlow = nil
	ledger, err := openSimFlow(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer ledger.Close()
	restarted := &Runtime{Config: v.Config, now: v.now, simFlow: ledger}
	restarted.swarm.apply(p, v.now())
	restarted.Config.NodeID += "other"
	if restarted.businessCommitBatch() != nil {
		t.Fatal("another node inherited receipts")
	}
	restarted.acknowledgeBusinessCommits(batch)
	restarted.Config = v.Config
	got := restarted.businessCommitBatch()
	if got == nil || !slices.Equal(got.Events, batch.Events) {
		t.Fatal("restart lost shared confirmations")
	}
	// A reference already present in an old outbox must be sent only
	// once and acknowledged in both stores. A full local backlog must not
	// crowd out the ledger or the fallback queue.
	restarted.Outbox = v.Outbox
	duplicate := testBusinessFlow()
	duplicate.AdmittedEvent = batch.Events[0]
	restarted.confirmBusiness(duplicate, p.Generation)
	for range swarm.MaxBusinessCommits {
		restarted.confirmBusiness(testBusinessFlow(), p.Generation)
	}
	restarted.Outbox = nil
	fallback := testBusinessFlow()
	restarted.confirmBusiness(fallback, p.Generation)
	restarted.Outbox = v.Outbox
	got = restarted.businessCommitBatch()
	if got == nil || !got.Valid() || len(got.Events) != swarm.MaxBusinessCommits ||
		len(got.ledger) != 3 || !slices.Contains(got.Events, fallback.AdmittedEvent) ||
		!slices.Contains(got.outbox, duplicate.AdmittedEvent) {
		t.Fatal("mixed delivery lost or duplicated receipts")
	}
	later := testBusinessFlow()
	restarted.confirmBusiness(later, p.Generation)
	restarted.acknowledgeBusinessCommits(got)
	restarted.acknowledgeBusinessCommits(got)
	left := restarted.businessCommitBatch()
	if left == nil || len(left.Events) != 5 || !slices.Contains(left.Events, later.AdmittedEvent) ||
		slices.ContainsFunc(left.Events, func(id string) bool { return slices.Contains(got.Events, id) }) {
		t.Fatal("inexact acknowledgement")
	}
}
