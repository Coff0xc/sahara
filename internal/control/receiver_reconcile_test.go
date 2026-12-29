package control

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/google/uuid"
)

func TestReceiverStageReconciliation(t *testing.T) {
	f := newControlFixture(t)
	const route = "/api/v1/external-observations/reconcile"
	a, b, c := uuid.NewString(), uuid.NewString(), uuid.NewString()
	in := receiverBatch{Receiver: strings.Repeat("a", 64), Authorization: strings.Repeat("b", 64), AsOf: 10000, Deadlines: map[string]int64{"received": 500, "queryable": 1500, "ticket": 2000, "signed": 5000}}
	add := func(event, stage string, at int64, key string) {
		in.Records = append(in.Records, receiverRecord{Event: event, Stage: stage, Time: at, Proof: strings.Repeat(key, 64)})
	}
	add(a, "sent", 100, "1")
	add(a, "received", 200, "2")
	add(a, "received", 200, "2")
	add(a, "received", 250, "3")
	add(a, "queryable", 90, "4")
	add(a, "queryable", 2500, "5")
	in.Records[5].Replaces = in.Records[4].Proof
	add(b, "sent", 200, "6")
	add(b, "received", 300, "7")
	add(b, "received", 310, "8")
	in.Records[8].Withdraw = true
	in.Records[8].Replaces = in.Records[7].Proof
	add(c, "sent", 9900, "9")
	add(c, "signed", 9999, "c")
	analyst := loginTestOperator(t, f, provisionTestOperator(t, f, operator.Analyst))
	if r := f.request(t, "POST", route, analyst, in); r.Code != 403 {
		t.Fatal("unexpected analyst access", r.Code)
	}
	var got receiverReport
	response := f.request(t, "POST", route, f.admin, in)
	if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &got) != nil || got.Sent != 3 || got.Received != 1 || got.Signed != 0 ||
		got.Missing != 1 || *got.MissingRate != 0.5 || *got.DuplicateRate != 0.5 || got.Replays != 1 || got.Corrections != 2 || *got.QueryP95 != 2400 {
		t.Fatal(response.Code, response.Body.String())
	}
	for _, e := range got.Items {
		if e.Event == a && e.State["queryable"] != "late" || e.Event == c && (e.State["received"] != "pending" || e.State["signed"] != "unlinked") {
			t.Fatal("bad stage attribution", e)
		}
	}
	early, late := in, in
	early.AsOf = 500
	early.Records = in.Records[:5]
	late.Records = in.Records[5:]
	request := route + "?series=true"
	var series receiverReport
	if err := json.Unmarshal(automationRequest(t, f, "POST", request, f.admin, []receiverBatch{late, early}, 200), &series); err != nil || series.Files != 2 || series.Batch != got.Batch || series.Corrections != 2 {
		t.Fatal(series, err)
	}
	late.Receiver = strings.Repeat("d", 64)
	automationRequest(t, f, "POST", request, f.admin, []receiverBatch{late, early}, 422)
	add(c, "ticket", 9950, "d")
	if p, ok := in.reconcile(); !ok || p.Signed != 1 || *p.SignedRate != 1.0/3 {
		t.Fatal("ticket signed", p)
	}
	in.Records[5].Event = b
	if r := f.request(t, "POST", route, f.admin, in); r.Code != 422 {
		t.Fatal("cross-event correction accepted", r.Code)
	}
}
