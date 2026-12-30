package sensor

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/swarm"
	"github.com/google/uuid"
)

func testBusinessFlow() *model.SimFlow {
	return &model.SimFlow{Entry: "http", Kind: "business", Group: "hospitality", Action: "create", Status: 200, Code: "ok", AdmittedEvent: uuid.NewString()}
}

func TestBusinessCommitHeartbeat(t *testing.T) {
	now := time.Unix(1800000500, 0)
	v := &Runtime{Config: config.Config{SensorID: "edge-http", NodeID: "edge", SwarmSlots: 1}, now: func() time.Time { return now }}
	p := swarm.Program{Generation: 4, Revision: 7, Services: []string{"hospitality-linen-inventory"}}
	v.swarm.apply(&p, now)
	first, second := testBusinessFlow(), testBusinessFlow()
	second.Entry = "mcp"
	v.confirmBusiness(first, 4)
	v.confirmBusiness(first, 4)
	for _, change := range []func(*model.SimFlow){
		func(f *model.SimFlow) { f.Action = "list" },
		func(f *model.SimFlow) { f.Action = "history" },
		func(f *model.SimFlow) { f.Replayed = true },
		func(f *model.SimFlow) { f.Status = 409; f.Code = "rule_conflict" },
		func(f *model.SimFlow) { f.AdmittedEvent = "" },
	} {
		f := testBusinessFlow()
		change(f)
		v.confirmBusiness(f, 4)
	}
	v.confirmBusiness(testBusinessFlow(), 3)
	if encoded, _ := json.Marshal(first); strings.Contains(string(encoded), first.AdmittedEvent) {
		t.Fatal("local reference included in evidence")
	}
	var calls atomic.Int32
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body heartbeatInput
		if json.NewDecoder(r.Body).Decode(&body) != nil {
			t.Error("invalid heartbeat")
			w.WriteHeader(400)
			return
		}
		b := body.BusinessCommits
		if body.LedgerScope != "" {
			t.Error("unverified ledger scope sent")
		}
		ack := map[string]any{"status": "ok", "swarm": p, "business_commits_version": 1}
		switch calls.Add(1) {
		case 1, 3, 7:
			if b != nil {
				t.Error("unnegotiated, downgraded or already acknowledged reference sent")
			}
			ack["business_commits_ack"] = true
		case 2, 4, 5:
			if b == nil || !b.Valid() || b.Generation != 4 || !slices.Equal(b.Events, []string{first.AdmittedEvent}) {
				t.Error("wrong batch or lost unacknowledged commit")
			}
			switch calls.Load() {
			case 2:
				w.WriteHeader(422)
				return
			case 4:
				// An acknowledgement with an ambiguous key must not
				// discard the pending batch.
				ack["business_commits_ack"] = true
				ack["BUSINESS_COMMITS_ACK"] = false
			case 5:
				v.confirmBusiness(second, 4)
				ack["business_commits_ack"] = true
			}
		case 6:
			if b == nil || !slices.Equal(b.Events, []string{second.AdmittedEvent}) {
				t.Error("concurrent commit lost")
			}
			ack["business_commits_ack"] = true
		default:
			t.Error("unexpected retry")
		}
		if calls.Load() < 7 {
			ack["ledger_scope_version"] = 1
		}
		_ = json.NewEncoder(w).Encode(ack)
	}))
	defer hub.Close()
	v.Client, v.Config.ControlURL = hub.Client(), hub.URL
	for i := range 6 {
		if err := v.sendHeartbeat(t.Context(), heartbeatInput{SensorID: v.Config.SensorID, LedgerScope: "stale"}); err != nil {
			t.Fatal(err)
		}
		if v.reportLedgerScope != (i < 5) {
			t.Fatal("ledger scope negotiation or downgrade failed")
		}
	}
	if calls.Load() != 7 || v.businessCommitBatch() != nil {
		t.Fatal("acknowledgement failed")
	}
}

func TestBusinessCommitBatchLimits(t *testing.T) {
	now := time.Unix(1800000500, 0)
	v := &Runtime{now: func() time.Time { return now }}
	p := &swarm.Program{Generation: 1, Revision: 1, Services: []string{"hospitality-linen-inventory"}}
	v.swarm.apply(p, now)
	for range swarm.MaxBusinessCommits + 1 {
		v.confirmBusiness(testBusinessFlow(), 1)
	}
	b := v.businessCommitBatch()
	if b == nil || !b.Valid() || len(b.Events) != swarm.MaxBusinessCommits {
		t.Fatal("unbounded batch")
	}
	v.acknowledgeBusinessCommits(b)
	if next := v.businessCommitBatch(); next == nil || len(next.Events) != 1 {
		t.Fatal("tail removed")
	}
	now = now.Add(time.Hour)
	if v.businessCommitBatch() != nil {
		t.Fatal("expired confirmation")
	}
	v.confirmBusiness(testBusinessFlow(), 1)
	p.Generation++
	v.swarm.apply(p, now)
	if v.businessCommitBatch() != nil {
		t.Fatal("old generation visible")
	}
	for _, invalid := range []swarm.BusinessCommits{
		{}, {Generation: 1, Events: []string{uuid.Nil.String()}},
		{Generation: 1, Events: []string{"invalid"}},
		{Generation: 1, Events: []string{b.Events[0], b.Events[0]}},
		{Generation: 1, Events: append(b.Events, uuid.NewString())},
	} {
		if invalid.Valid() {
			t.Fatal("invalid batch accepted")
		}
	}
}
