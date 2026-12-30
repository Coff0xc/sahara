package bizsim

import (
	"encoding/json"
	"reflect"
	"slices"
	"strconv"
	"testing"
	"time"
)

func TestRecipeIntakeReviewAndDisposition(t *testing.T) {
	const id = "production-backlog"
	s := recipeTestScene()
	p, ok := Profile(id)
	if !ok {
		t.Fatal(id)
	}
	for i := range s.Industries {
		s.Industries[i].Variant = 2
		s.Industries[i].ReviewPercent = 60
	}
	tick := int64(0)
	for tick < 100 && !s.Intake(p.SceneGroup, tick, id).Review {
		tick++
	}
	if tick == 100 {
		t.Fatal("missing quota")
	}
	now := time.Unix(s.StartUnix+tick*10, 0)
	var w Workspace
	list := Command{Resource: id, Action: "list"}
	rows := w.Apply(s, now, list)
	if len(rows.Records) == 0 {
		t.Fatal(rows)
	}
	r := rows.Records[0]
	if r.State != "intake_review" || !slices.Equal(r.NextActions, []string{"inspect", "exception"}) || r.Fields["review_revision"] != "" {
		t.Fatal(r)
	}
	apply := func(action, key string, fields map[string]string) Result {
		return w.Apply(s, now, Command{Resource: id, Action: action, RequestID: key, ID: r.ID, Revision: r.Revision, Fields: fields})
	}
	if got := apply("allocate", "skip", nil); got.Code != "state_conflict" {
		t.Fatal(got)
	}
	if got := apply("inspect", "count", map[string]string{"verified_qty": strconv.Itoa(r.Quantity + 1)}); got.Status != 400 {
		t.Fatal(got)
	}
	rules := intakeByGroup[p.SceneGroup]
	before := w
	stop := apply("exception", "bad", map[string]string{"review_issue": rules.invalid})
	if stop.Status != 200 || !slices.Equal(stop.Record.NextActions, []string{"cancel"}) {
		t.Fatal(stop)
	}
	r.Revision = 2
	if got := apply("resolve", "badfix", map[string]string{"review_remedy": rules.correction}); got.Code != "state_conflict" {
		t.Fatal(got)
	}
	if got := apply("cancel", "close", nil); got.Status != 200 || got.Record.State != "intake_void" || len(got.Record.NextActions) != 0 {
		t.Fatal(got)
	}
	w = before
	r.Revision = 1
	hold := apply("exception", "issue", map[string]string{"review_issue": rules.missing})
	if hold.Status != 200 || hold.Record.State != "intake_hold" || hold.Record.Fields["review_revision"] != "2" {
		t.Fatal(hold)
	}
	replay := apply("exception", "issue", map[string]string{"review_issue": rules.missing})
	if !replay.Replayed || !reflect.DeepEqual(replay.Record, hold.Record) {
		t.Fatal(replay)
	}
	r.Revision = 2
	verified := map[string]string{"verified_qty": strconv.Itoa(r.Quantity)}
	if got := apply("inspect", "skiphold", verified); got.Code != "state_conflict" {
		t.Fatal(got)
	}
	if got := apply("resolve", "wrong", map[string]string{"review_remedy": rules.correction}); got.Code != "invalid_fields" {
		t.Fatal(got)
	}
	got := apply("resolve", "fixed", map[string]string{"review_remedy": rules.supplement})
	if got.Status != 200 || got.Record.State != "intake_review" || got.Record.Fields["review_status"] != "已纠正" {
		t.Fatal(got)
	}
	r.Revision = 3
	if got := apply("allocate", "skipretry", nil); got.Code != "state_conflict" {
		t.Fatal(got)
	}
	// A new policy cannot reopen completed work or waive a pending check.
	raw, err := json.Marshal(w)
	if err != nil || json.Unmarshal(raw, &w) != nil || !w.Restore() {
		t.Fatal("restore")
	}
	s = recipeTestScene()
	s.Version++
	approved := apply("inspect", "approved", verified)
	if approved.Status != 200 || approved.Record.Fields["review_revision"] != "4" || approved.Record.Fields["review_status"] != "通过" || !slices.Contains(approved.Record.NextActions, "allocate") {
		t.Fatal(approved)
	}
	r.Revision = 4
	start := apply("allocate", "start", nil)
	if start.Status != 200 || start.Record.State != "running" || start.Record.Fields["scene_version"] != "3" || !w.Valid() {
		t.Fatal(start)
	}
	s.Version++
	for i := range s.Industries {
		s.Industries[i].Variant = 1
		s.Industries[i].ReviewPercent = 60
	}
	rows = w.Apply(s, now, list)
	for _, v := range rows.Records {
		if v.ID == r.ID && v.State == "running" && v.Revision == 5 {
			return
		}
	}
	t.Fatal("saved record lost after policy change")
}

func TestRecipeIntakeAllDomains(t *testing.T) {
	s := recipeTestScene()
	for i := range s.Industries {
		s.Industries[i].Variant = 3
		s.Industries[i].ReviewPercent = 60
	}
	for _, id := range Resources() {
		p, ok := ProfileSummary(id)
		if !ok {
			continue
		}
		tick := int64(0)
		if !s.Intake(p.SceneGroup, tick, id).Review {
			tick++
		}
		now := time.Unix(s.StartUnix+tick*10, 0)
		var w Workspace
		res := w.Apply(s, now, Command{Resource: id, Action: "list"})
		if len(res.Records) == 0 || res.Records[0].State != "intake_review" {
			t.Errorf("%s missing review %s", id, res.Code)
			continue
		}
		r := res.Records[0]
		checked := w.Apply(s, now, Command{Resource: id, Action: "inspect", ID: r.ID, RequestID: "verify", Revision: r.Revision, Fields: map[string]string{"verified_qty": strconv.Itoa(r.Quantity)}})
		if checked.Status != 200 || checked.Record.Fields["review_status"] != "通过" || checked.Record.FlowVersion != 1 || !w.Valid() {
			t.Errorf("%s %s", id, checked.Code)
		}
	}
}
