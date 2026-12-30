package swarm

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/bizsim"
)

func catalogScenePlan() bizsim.Scene {
	s := bizsim.Scene{Version: 11, Seed: 776, StartUnix: 1800000000, TickSeconds: 20, Events: []bizsim.SceneEvent{
		{Group: "commerce", Kind: "surge", Duration: 8, Percent: 40},
		{Group: "logistics", Kind: "slowdown", Tick: 3, Duration: 4, Percent: 60, Parent: 1},
	}}
	for _, g := range []string{"manufacturing", "logistics", "hospitality", "support", "commerce", "operations"} {
		s.Industries = append(s.Industries, bizsim.Industry{Group: g, Demand: 72, Capacity: 74})
	}
	return s
}

func TestSceneCatalogCoverage(t *testing.T) {
	s := catalogScenePlan()
	now := time.Unix(s.StartUnix+60, 0)
	groups := map[string]int{}
	for _, item := range Catalog {
		old := Render(item, "de")
		cur, err := RenderSceneQuery(item, "de", "", s, now)
		if err != nil || !json.Valid([]byte(cur)) {
			t.Fatal(item.ID, err)
		}
		if item.Group == "fulfillment" {
			if cur != old {
				t.Fatal("ledger modified", item.ID)
			}
			continue
		}
		var rec struct {
			Snapshot map[string]string `json:"snapshot"`
			Window   sceneWindow       `json:"simulation"`
		}
		if item.ID == "git" {
			if !strings.HasPrefix(cur, "[") || !strings.HasSuffix(cur, "]") {
				t.Fatal("git array lost")
			}
			cur = cur[1 : len(cur)-1]
		}
		if err := json.Unmarshal([]byte(cur), &rec); err != nil {
			t.Fatal(item.ID, err)
		}
		w := rec.Window
		if !w.Simulated || w.Tick != 3 || w.Version != 11 || w.Group != SceneGroup(item) || w.AsOf != now.UTC().Format(time.RFC3339) ||
			w.Flow.Capacity <= 0 || w.Opening+w.Flow.Demand != w.Flow.Completed+w.Flow.Backlog ||
			rec.Snapshot["language"] != "de" || rec.Snapshot["as_of"] != "2026-06-30T08:00:00Z" {
			t.Fatal(item.ID, rec)
		}
		groups[w.Group]++
		if item.ID == "sso" && w.Projected {
			t.Fatal("static metadata presented as projected")
		}
		if (item.ID == "retail-sales-summary" || item.ID == "internet-traffic-channels") && !w.Projected {
			t.Fatal("expected rule", item.ID)
		}
		if w.Group == "logistics" && (w.Event == nil || w.Event.Parent == nil || w.Event.Parent.Group != "commerce" || w.Event.Parent.Flow.Kind != "surge") {
			t.Fatal(item.ID, w)
		}
	}
	if len(groups) != 6 {
		t.Fatal(groups)
	}
}

func TestSceneCatalogContinuity(t *testing.T) {
	s := catalogScenePlan()
	at := func(tick int64) time.Time { return time.Unix(s.StartUnix+tick*20, 0) }
	get := func(tick int64, lang string) (int64, sceneWindow) {
		t.Helper()
		item, ok := Lookup("retail-sales-summary")
		raw, err := RenderSceneQuery(item, lang, "", s, at(tick))
		var row struct {
			Receipts int64       `json:"receipts"`
			Amount   int64       `json:"amount_cny"`
			Window   sceneWindow `json:"simulation"`
		}
		if !ok || err != nil || json.Unmarshal([]byte(raw), &row) != nil || row.Receipts <= 0 || row.Amount != row.Receipts*75 {
			t.Fatal("sales", raw, err)
		}
		return row.Receipts, row.Window
	}
	first, _ := get(3, "zh")
	next, _ := get(4, "zh")
	repeat, _ := get(3, "ja")
	if first >= next || repeat != first {
		t.Fatal("read order or language changed the projection")
	}
	w := windowAt(s, "logistics", bizsim.SceneCycle+3)
	if w.Event == nil || w.Event.Parent == nil || w.Event.Parent.Start != bizsim.SceneCycle || w.Event.Start != bizsim.SceneCycle+3 {
		t.Fatal("wrong cycle", w)
	}
	item, _ := Lookup("fulfillment-orders")
	for _, query := range []string{"revision=1", "revision=999999", "status=other"} {
		old, e1 := RenderQuery(item, "zh", query)
		body, e2 := RenderSceneQuery(item, "zh", query, s, at(3))
		if body != old || e1 != e2 {
			t.Fatal("historical query changed", query)
		}
	}
	item, _ = Lookup("retail-sales-summary")
	invalid := s.Clone()
	invalid.Events[0].Kind = "invalid"
	for _, scene := range []bizsim.Scene{{}, invalid} {
		body, err := RenderSceneQuery(item, "zh", "", scene, at(3))
		if err != nil || body != Render(item, "zh") {
			t.Fatal("fallback changed")
		}
	}
}

func TestSceneReceiptValidation(t *testing.T) {
	s := catalogScenePlan()
	if !(SceneUpdate{Revision: 3, Unix: s.StartUnix, Active: &s}).Valid() || (SceneUpdate{Revision: 3, Unix: s.StartUnix - 1, Active: &s}).Valid() {
		t.Fatal("update validity")
	}
	for _, c := range []SceneReceipt{{Revision: -1}, {Tick: 1}, {Version: 1}, {Revision: 1, Version: 3, Tick: -1}} {
		if (Report{Scene: &c, Generation: 1}).Valid() {
			t.Fatal(c)
		}
	}
}
