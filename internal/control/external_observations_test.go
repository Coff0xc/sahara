package control

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/siemimport"
)

const obsSource = "a1000000-0000-4000-8000-000000000001"
const obsAuth = "a1000000-0000-4000-8000-000000000002"
const obsEvent = "a1000000-0000-4000-8000-000000000003"
const obsEvent2 = "a1000000-0000-4000-8000-000000000004"

func TestProjectedObservationReferences(t *testing.T) {
	for _, test := range []struct {
		format, fields, protocol, outcome string
	}{
		{"cowrie-v1", `"timestamp":"2026-03-03T08:00:00+08:00","protocol":"SSH","eventid":"cowrie.login.failed"`, "ssh", "failure"},
		{"tpot-v1", `"@timestamp":"2026-03-03T00:00:00Z","network.protocol":"HTTP","event.outcome":"success"`, "http", "success"},
		{"hfish-v1", `"attack_time":1772496000,"service_type":"RDP"`, "rdp", "unknown"},
	} {
		t.Run(test.format, func(t *testing.T) {
			f := newControlFixture(t)
			url := externalBase + "/import?source=" + obsSource + "&authorization=" + obsAuth + "&approved=true&format=" + test.format
			payload := json.RawMessage(`{"schema_version":1,"source_id":"` + obsSource + `","authorization_id":"` + obsAuth + `","first_sequence":1,"through_sequence":2,"events":[{"sequence":2,"event_id":"` + obsEvent + `",` + test.fields + `}]}`)
			for _, bad := range []string{
				strings.Replace(string(payload), `"sequence":2`, `"sequence":2,"message":"unapproved"`, 1),
				strings.Replace(string(payload), `"sequence":2`, `"sequence":2,"sequence":2`, 1),
				strings.Replace(string(payload), obsAuth, obsEvent2, 1),
				strings.Replace(string(payload), `"sequence":2`, `"sequence":3`, 1),
			} {
				if r := f.request(t, "POST", url, f.admin, json.RawMessage(bad)); r.Code != 422 {
					t.Fatal("invalid projection admitted", r.Code)
				}
			}
			var receipt siemimport.Receipt
			for _, replay := range []bool{false, true} {
				r := f.request(t, "POST", url, f.admin, payload)
				if r.Code != 201 || json.Unmarshal(r.Body.Bytes(), &receipt) != nil || receipt.Replay != replay || receipt.Accepted != 1 || receipt.Missing != 1 {
					t.Fatal(r.Code, r.Body.String())
				}
			}
			r := f.request(t, "GET", externalBase+"/"+obsSource+"/records/"+obsEvent, f.admin, nil)
			fill := json.RawMessage(`{"schema_version":1,"source_id":"` + obsSource + `","authorization_id":"` + obsAuth + `","first_sequence":1,"through_sequence":1,"events":[{"sequence":1,"event_id":"` + obsEvent2 + `",` + test.fields + `}]}`)
			if res := f.request(t, "POST", url+"&supplement=true&preview=true", f.admin, fill); res.Code != 200 || !strings.Contains(res.Body.String(), receipt.SHA256) {
				t.Fatal("preview", res.Code, res.Body)
			}
			if res := f.request(t, "GET", externalBase+"/"+obsSource+"/records/"+obsEvent2, f.admin, nil); res.Code != 404 {
				t.Fatal("preview persisted")
			}
			for _, replay := range []bool{false, true} {
				res := f.request(t, "POST", url+"&supplement=true", f.admin, fill)
				var back siemimport.Receipt
				if res.Code != 201 || json.Unmarshal(res.Body.Bytes(), &back) != nil || back.Replay != replay || back.Parent != receipt.SHA256 || back.SHA256 == receipt.SHA256 {
					t.Fatal("supplement", res.Code, res.Body)
				}
			}
			var extra siemimport.Reference
			res := f.request(t, "GET", externalBase+"/"+obsSource+"/records/"+obsEvent2, f.admin, nil)
			if res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &extra) != nil || extra.Receipt.Parent != receipt.SHA256 || extra.Observation.Outcome != test.outcome {
				t.Fatal(res.Code, res.Body)
			}
			var ref siemimport.Reference
			if r.Code != 200 || json.Unmarshal(r.Body.Bytes(), &ref) != nil || ref.Receipt.SHA256 != receipt.SHA256 || ref.Observation == nil ||
				ref.Observation.Protocol != test.protocol || ref.Observation.Outcome != test.outcome || ref.Observation.Observed.Unix() != 1772496000 {
				t.Fatal(r.Code, r.Body.String())
			}
		})
	}
}

func TestExternalObservationAPI(t *testing.T) {
	f := newControlFixture(t)
	analyst := loginTestOperator(t, f, provisionTestOperator(t, f, operator.Analyst))
	auditor := loginTestOperator(t, f, provisionTestOperator(t, f, operator.Auditor))
	approver := loginTestOperator(t, f, provisionTestOperator(t, f, operator.Approver))
	list := externalBase + "/sources"
	endpoint := externalBase + "/import?source=" + obsSource + "&authorization=" + obsAuth + "&approved=true"
	recordPath := externalBase + "/" + obsSource + "/records"
	exact := recordPath + "/" + obsEvent
	now := time.Now()
	batch := siemimport.Batch{Version: 1, Source: obsSource, Authorization: obsAuth, First: 1, Through: 3, Events: []siemimport.Event{
		{ID: obsEvent, Sequence: 1, Observed: now, Protocol: "http", Outcome: "success"},
		{ID: obsEvent2, Sequence: 3, Observed: now, Protocol: "ssh", Outcome: "success"},
	}}
	for _, token := range []string{analyst, auditor} {
		if r := f.request(t, "GET", list, token, nil); r.Code != 200 || r.Header().Get("Cache-Control") != "no-store" {
			t.Fatal(r.Code, r.Body.String())
		}
		if r := f.request(t, "POST", endpoint, token, batch); r.Code != 403 {
			t.Fatal(r.Code, r.Body.String())
		}
		if r := f.request(t, "POST", externalBase+"/prune?confirmed=true", token, nil); r.Code != 403 {
			t.Fatal(r.Code, r.Body.String())
		}
	}
	if r := f.request(t, "GET", list, approver, nil); r.Code != 403 {
		t.Fatal(r.Code, r.Body.String())
	}
	if r := f.request(t, "POST", endpoint+"&directory=outside", f.admin, batch); r.Code != 422 {
		t.Fatal(r.Code, r.Body.String())
	}
	if r := f.request(t, "POST", endpoint, f.admin, batch); r.Code != 201 {
		t.Fatal(r.Code, r.Body.String())
	}
	if r := f.request(t, "POST", endpoint, f.admin, batch); r.Code != 201 || !strings.Contains(r.Body.String(), `"replay":true`) {
		t.Fatal(r.Code, r.Body.String())
	}
	page := f.request(t, "GET", recordPath+"?limit=1", analyst, nil)
	var records siemimport.RecordPage
	if page.Code != 200 || json.Unmarshal(page.Body.Bytes(), &records) != nil || len(records.Items) != 1 || records.Next != 1 {
		t.Fatal(page.Code, page.Body.String())
	}
	page = f.request(t, "GET", recordPath+"?limit=1&after=1", analyst, nil)
	if page.Code != 200 || json.Unmarshal(page.Body.Bytes(), &records) != nil || len(records.Items) != 1 || records.Items[0].ID != obsEvent2 {
		t.Fatal(page.Code, page.Body.String())
	}
	before := f.request(t, "GET", exact, auditor, nil)
	var ref siemimport.Reference
	if before.Code != 200 || json.Unmarshal(before.Body.Bytes(), &ref) != nil || ref.State != "retained" || ref.Receipt.Verification != "retained_digest_verified" {
		t.Fatal(before.Code, before.Body.String())
	}
	pruned, err := f.server.pruneExternal(t.Context(), now.AddDate(0, 0, f.config.RetentionDays+1))
	if err != nil || pruned.Records != 2 {
		t.Fatal(pruned, err)
	}
	after := f.request(t, "GET", exact, analyst, nil)
	if after.Code != 200 || json.Unmarshal(after.Body.Bytes(), &ref) != nil || ref.State != "retention_pruned" || strings.Contains(after.Body.String(), `"observation":`) {
		t.Fatal(after.Code, after.Body.String())
	}
	sources := f.request(t, "GET", list, auditor, nil)
	var sp siemimport.SourcePage
	if sources.Code != 200 || json.Unmarshal(sources.Body.Bytes(), &sp) != nil || len(sp.Items) != 1 || sp.Items[0].Pruned != 2 || sp.Items[0].Missing != 1 || sp.Items[0].Retained != 0 {
		t.Fatal(sources.Code, sources.Body.String())
	}
	batch.First, batch.Through = 4, 4
	batch.Events = batch.Events[:1]
	batch.Events[0].Sequence = 4
	if r := f.request(t, "POST", endpoint, f.admin, batch); r.Code != 409 {
		t.Fatal(r.Code, r.Body.String())
	}
	f.server.Config.RetentionArchiveRequired = true
	if r := f.request(t, "POST", externalBase+"/prune?confirmed=true", f.admin, nil); r.Code != 409 {
		t.Fatal(r.Code, r.Body.String())
	}
	var n int
	if err := f.server.Store.DB.QueryRow("SELECT count(*) FROM audit WHERE action='external_observation_retention_pruned'").Scan(&n); err != nil || n != 1 {
		t.Fatal(n, err)
	}
}
