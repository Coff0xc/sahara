package engine

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/job"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/google/uuid"
)

func TestJobPolicyWindow(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "control.db"), strings.Repeat("x", 48))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	e := Engine{Store: db, MaxEvents: 100}
	obs := model.Observation{SensorID: "demo-http", SessionKey: strings.Repeat("a", 64), PeerRef: strings.Repeat("b", 24), Transport: "http", Respond: true, Method: "GET", Target: job.Open, EventID: uuid.New()}
	send := func(o model.Observation, want int) model.Reply {
		t.Helper()
		r, err := e.Interact(ctx, o, "")
		if err != nil || r.Status != want {
			t.Fatalf("%v %+v", err, r)
		}
		return r
	}
	set := func(v, sample int) {
		t.Helper()
		if _, changed, err := db.ChangePolicy(ctx, model.PolicyChange{ExpectedVersion: v, Mode: "adaptive", ChallengeEnabled: true, SamplePercent: sample, TTLSeconds: 300}, ""); err != nil || !changed {
			t.Fatal(err)
		}
	}
	send(obs, 404)
	set(1, 0)
	obs.EventID = uuid.New()
	send(obs, 404)
	set(2, 100)
	obs.EventID = uuid.New()
	r := send(obs, 200)
	if send(obs, 200).Body != r.Body {
		t.Fatal("unstable replay")
	}
	var d struct{ Ticket string }
	if json.Unmarshal([]byte(r.Body), &d) != nil || d.Ticket == "" {
		t.Fatal(r.Body)
	}
	list := obs
	list.Method = "POST"
	list.Target = job.List
	list.EventID = uuid.New()
	list.JobProof, _ = job.Proof(job.List, d.Ticket, "")
	send(list, 200)
	set(3, 100)
	send(obs, 404)
	send(list, 404)
	list.EventID = uuid.New()
	send(list, 409)
	obs.EventID = uuid.New()
	obs.Signals = []model.Signal{job.Denied}
	if obs.Validate() == nil {
		t.Fatal("caller forged a derived signal")
	}
	stats, err := db.Overview(ctx)
	if err != nil {
		t.Fatal(err)
	}
	c := stats["counters"].(map[string]int)
	if c[job.Listed] != 1 || c[job.Offered] != 1 || c[job.Denied] != 0 {
		t.Fatal(c)
	}
	rows, err := db.FilterSessions(ctx, "", 20, 0, "demo", "all", job.Listed)
	if err != nil || len(rows) != 1 {
		t.Fatal(err, len(rows))
	}
}
