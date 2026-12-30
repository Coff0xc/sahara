package sensor

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/evidence"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/swarm"
)

func TestSwarmBusinessVoluntaryDeclaration(t *testing.T) {
	f := newSensorFixture(t, false, 120)
	v := f.runtime
	svc, _ := swarm.Lookup("factory-production-output")
	v.swarm.apply(&swarm.Program{Generation: 1, Revision: 1, Services: []string{svc.ID}}, v.now())
	w := fulfillmentHTTP(t, v, "", svc.Path+"?action=list", "", 200)
	var initial businessReply
	if json.Unmarshal(w.Body.Bytes(), &initial) != nil || initial.Version == "" || len(w.Result().Cookies()) != 1 {
		t.Fatal("missing browser session")
	}
	cookie := w.Result().Cookies()[0].String()
	create := `{"action":"create","request_id":"batch","quantity":2,"workspace_version":"` + initial.Version + `"`
	shared := create + `,"self_language":"match","self_time":"unknown"}`
	for _, raw := range []string{shared, create + "}", shared, strings.Replace(create, "batch", "other", 1) + "}"} {
		reply := fulfillmentHTTP(t, v, cookie, svc.Path, raw, 200)
		if strings.Contains(reply.Body.String(), "self_") {
			t.Fatal("declaration echoed into a business reply")
		}
	}
	history := fulfillmentHTTP(t, v, cookie, svc.Path+"?action=history", "", 200)
	var result businessReply
	if json.Unmarshal(history.Body.Bytes(), &result) != nil || len(result.History) != 2 || strings.Contains(history.Body.String(), "self_") {
		t.Fatal("declaration altered idempotency or appeared in history")
	}
	rows, err := f.database.DB.Query(`SELECT e.response,a.sealed FROM events e JOIN event_evidence a ON a.event_id=e.id
		WHERE e.target='simflow' AND e.method='POST' ORDER BY a.rowid`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	count := 0
	for rows.Next() {
		var response, sealed string
		var event struct {
			Flow *model.SimFlow `json:"simflow"`
		}
		if rows.Scan(&response, &sealed) != nil || json.Unmarshal([]byte(response), &event) != nil || event.Flow == nil {
			t.Fatal("missing preflight event")
		}
		opened, err := evidence.Open(v.Config.EvidenceKey, sealed)
		if err != nil || !event.Flow.MatchesEvidence(opened) || event.Flow.Replayed != (count == 1 || count == 2) {
			t.Fatal("evidence or replay mismatch")
		}
		if count == 0 {
			if event.Flow.SelfLanguage != "match" || event.Flow.SelfTime != "unknown" {
				t.Fatal("missing consented pair")
			}
		} else if strings.Contains(response, "self_") {
			t.Fatal("declaration repeated or retained across submissions")
		}
		count++
	}
	if rows.Err() != nil || count != 4 {
		t.Fatal("unexpected additional or missing preflights")
	}
}
