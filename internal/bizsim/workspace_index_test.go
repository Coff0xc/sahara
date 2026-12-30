package bizsim

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestBusinessIndexTailAndPreviews(t *testing.T) {
	const id = "production-backlog"
	var base Workspace
	now := time.Unix(1800000000, 0)
	create := Command{Resource: id, Action: "create", Quantity: 2, RequestID: "one"}
	created := base.Apply(Scene{}, now, create)
	if created.Status != 200 {
		t.Fatal(created)
	}
	advance := Command{Resource: id, ID: created.Record.ID, Revision: 1, Action: "allocate", RequestID: "allocate"}
	branch := base
	got := branch.Apply(Scene{}, now, advance)
	if got.Status != 200 {
		t.Fatal(got)
	}
	rejected := advance
	rejected.RequestID = "old-revision"
	conflict := branch.Apply(Scene{}, now, rejected)
	if conflict.Code != "revision_conflict" {
		t.Fatal(conflict)
	}
	other := create
	other.Resource = "production-work-cell"
	other.RequestID = "two"
	if saved := branch.Apply(Scene{}, now, other); saved.Status != 200 {
		t.Fatal(saved)
	}
	raw, err := json.Marshal(branch)
	if err != nil {
		t.Fatal(err)
	}
	cold := base
	if json.Unmarshal(raw, &cold) != nil || !cold.Restore() || cold.RestoreTail(base) {
		t.Fatal("replaced prefix accepted")
	}
	if !cold.Restore() {
		t.Fatal("cold restore")
	}
	warm := Workspace{Receipts: append(slices.Clip(base.Receipts), cold.Receipts[1:]...)}
	if !warm.RestoreTail(base) {
		t.Fatal("tail restore")
	}
	for _, cmd := range []Command{create, advance, rejected, other, {Resource: id, Action: "history"}, {Resource: id, Action: "list"}} {
		want := cold.Apply(Scene{}, now, cmd)
		got := warm.Apply(Scene{}, now, cmd)
		if !reflect.DeepEqual(got, want) || cmd.RequestID != "" && !got.Replayed {
			t.Fatal(cmd, got, want)
		}
	}
	duplicate := warm
	duplicate.Receipts = append(slices.Clip(warm.Receipts), warm.Receipts[0])
	if duplicate.RestoreTail(base) || duplicate.index != nil {
		t.Fatal("published partial index")
	}
	bad := warm
	bad.Clocks = []businessClock{{Version: 1}, {Version: 1}}
	if bad.RestoreTail(warm) {
		t.Fatal("accepted duplicate clock")
	}
	bad = warm
	bad.Receipts = append(slices.Clip(warm.Receipts), nil)
	if bad.Restore() || bad.RestoreTail(base) {
		t.Fatal("accepted null receipt")
	}
	var wg sync.WaitGroup
	for n := 0; n < 8; n++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			local := base
			result := local.Apply(Scene{}, now, advance)
			if result.Status != 200 || result.Replayed || !local.Valid() {
				t.Error(result)
				return
			}
			result.Record.Fields["scene_version"] = "999"
			local.Committed(id)[0].Fields["scene_version"] = "999"
			if local.Committed(id)[0].Fields["scene_version"] != "0" {
				t.Error("mutated from detached view")
			}
		}()
	}
	wg.Wait()
	if len(base.Receipts) != 1 || !reflect.DeepEqual(base.Committed(id), []Record{*created.Record}) || !base.Valid() {
		t.Fatal("mutated base")
	}
}

func TestBusinessFastRecordBounds(t *testing.T) {
	r := Record{ID: strings.Repeat("a", 48), Resource: "production-backlog", State: strings.Repeat("s", 48), FlowVersion: 1, Revision: 2147483647, Tick: 1<<63 - 1, Quantity: 1000000}
	for _, unit := range []string{"x", "单", "\"", "\\", "&", "<", ">", "\t", "\b", "\u2028", "\u2029"} {
		r.Fields = map[string]string{}
		for n := 0; n < 24; n++ {
			r.Fields[fmt.Sprint(n)] = strings.Repeat(unit, 16)
			wire, err := json.Marshal(r)
			if err != nil || r.valid() != (len(wire) <= maxBusinessRecordSize) {
				t.Fatal(unit, n, len(wire))
			}
		}
	}
	for _, bad := range []string{"\x00", "\r", "\n", "\xff", strings.Repeat("a", 97)} {
		r.Fields = map[string]string{"value": bad}
		if r.valid() {
			t.Fatalf("accepted invalid value %q", bad)
		}
	}
}

func TestBusinessEmptyIndexWire(t *testing.T) {
	var snapshot struct {
		Business Workspace `json:",omitzero"`
	}
	w := &snapshot.Business
	list := Command{Resource: "production-backlog", Action: "list"}
	if got := w.Apply(Scene{}, time.Time{}, list); got.Status != 200 {
		t.Fatal(got)
	}
	if b, err := json.Marshal(snapshot); err != nil || string(b) != "{}" {
		t.Fatalf("index changed snapshot %s", b)
	}
	if err := json.Unmarshal([]byte(`{"clocks":[{"Version":0}]}`), w); err != nil {
		t.Fatal(err)
	}
	if got := w.Apply(Scene{}, time.Time{}, list); got.Code != "invalid_projection" {
		t.Fatal(got)
	}
}
