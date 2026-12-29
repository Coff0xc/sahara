package factbench

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"strconv"
	"testing"
)

// Mirror the public inputDigest projection independently. The generator and
// its preregistration tests build with types.go alone, before any policy runs.
func fieldInputHash(t *testing.T, seed int, cases []Case, pool [][]Event) string {
	t.Helper()
	type row struct {
		ID       int     `json:"id"`
		Scenario string  `json:"scenario"`
		Variant  string  `json:"variant"`
		Truth    string  `json:"truth"`
		Events   []Event `json:"events"`
	}
	version := "sahara-alert-evidence-field-v1"
	if pool != nil {
		if len(pool) != len(cases) {
			t.Fatal("reserve length mismatch")
		}
		version = "sahara-alert-reserve-field-v1"
	}
	rows := make([]row, len(cases))
	for i, c := range cases {
		events := c.Events
		if pool != nil {
			events = pool[i]
		}
		rows[i] = row{c.ID, c.Scenario, c.Variant, c.Truth, events}
	}
	raw, err := json.Marshal(struct {
		Version string `json:"version"`
		Seed    int    `json:"seed"`
		Pairs   int    `json:"pairs"`
		Cases   []row  `json:"cases"`
	}{version, seed, len(rows), rows})
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("%x", sha256.Sum256(raw))
}

func fieldInputSeed(t *testing.T) int {
	t.Helper()
	raw, ok := os.LookupEnv("SAHARA_FIELD_SEED")
	if !ok {
		return 1
	}
	seed, err := strconv.Atoi(raw)
	if err != nil || seed < 1 || seed > 2147483647 {
		t.Fatal("invalid SAHARA_FIELD_SEED")
	}
	return seed
}

func TestFieldInputManifest(t *testing.T) {
	seed := fieldInputSeed(t)
	cases, pool := fieldCases(seed, 200), fieldReserve(seed, 200)
	if len(cases) != 200 || len(pool) != 200 {
		t.Fatal("incomplete input")
	}
	initial := fieldInputHash(t, seed, cases, nil)
	reserve := fieldInputHash(t, seed, cases, pool)
	t.Logf("pairs=200 initial_sha256=%s reserve_sha256=%s", initial, reserve)
	if pin := os.Getenv("SAHARA_FIELD_SHA256"); pin != "" && pin != initial {
		t.Fatal("initial manifest changed")
	}
	if pin := os.Getenv("SAHARA_FIELD_RESERVE_SHA256"); pin != "" && pin != reserve {
		t.Fatal("reserve manifest changed")
	}
	fresh := fieldCases(seed, 200)
	if initial != fieldInputHash(t, seed, fresh, nil) || reserve != fieldInputHash(t, seed, fresh, fieldReserve(seed, 200)) {
		t.Fatal("replaying identical inputs changed a digest")
	}
	cases[0].Events[0].ReceivedMS++
	if initial == fieldInputHash(t, seed, cases, nil) || reserve != fieldInputHash(t, seed, cases, pool) {
		t.Fatal("initial event not isolated in initial digest")
	}
	for _, events := range pool {
		if len(events) > 0 {
			events[0].ReceivedMS++
			if reserve == fieldInputHash(t, seed, fresh, pool) {
				t.Fatal("reserve mutation not detected")
			}
			return
		}
	}
	t.Fatal("missing reserve for entire batch")
}

func TestFieldTruthIsolation(t *testing.T) {
	// With identical measurement conditions and opposite latent states,
	// only the reading and its evidence digest may change.
	seed := fieldInputSeed(t)
	installation := fieldLayout(seed)
	for id := 1; id <= 200; id++ {
		low, a := fieldSample(seed, id, false, installation)
		high, b := fieldSample(seed, id, true, installation)
		if low.Truth != "" || high.Truth != "" || low.Scenario != high.Scenario || low.Variant != high.Variant || low.ID != high.ID {
			t.Fatal("state leaked through scenario metadata")
		}
		for _, pair := range [][2][]Event{{low.Events, high.Events}, {a, b}} {
			if len(pair[0]) != len(pair[1]) {
				t.Fatal("delivery volume depends on state")
			}
			for i, x := range pair[0] {
				y := pair[1][i]
				if (x.Signal == y.Signal) != (x.Proof == y.Proof) {
					t.Fatal("evidence hash does not track just the measurement")
				}
				x.Signal, x.Proof = y.Signal, y.Proof
				if x != y {
					t.Fatal("state changed source, timing or delivery order")
				}
			}
		}
	}
}

func TestFieldSourceIsolation(t *testing.T) {
	seed := fieldInputSeed(t)
	for _, p := range [][2]int{{0, 200}, {1, 11}, {1, 201}} {
		if c, q := fieldInputs(p[0], p[1]); c != nil || q != nil {
			t.Fatal("invalid request accepted")
		}
	}
	cases, pool := fieldInputs(seed, 200)
	for _, n := range []int{12, 48, 199} {
		if !reflect.DeepEqual(cases[:n], fieldCases(seed, n)) || !reflect.DeepEqual(pool[:n], fieldReserve(seed, n)) {
			t.Fatal("count changed the sample prefix")
		}
	}
	installed := fieldLayout(seed)
	names := map[string]bool{}
	for _, reader := range installed {
		names[reader.origin] = true
	}
	counts := map[string]int{}
	for i, c := range cases {
		if !reflect.DeepEqual(c, Case{ID: i + 1, Scenario: c.Scenario, Variant: c.Variant, Truth: c.Truth, Events: c.Events}) {
			t.Fatal("incorrect ID or prefilled outcome fields")
		}
		counts[c.Truth]++
		if len(c.Events) == 0 || pool[i] == nil {
			t.Fatal("invalid empty input encoding")
		}
		n, prev := 0, 0
		seen := map[string]Event{}
		live := map[string]bool{}
		proof := map[string]string{}
		for part, events := range [][]Event{c.Events, pool[i]} {
			for _, e := range events {
				n++
				if e.ID != n || e.ReceivedMS <= prev || e.ObservedMS < 1 || e.ObservedMS > 2000 || e.ReceivedMS <= e.ObservedMS {
					t.Fatal("invalid event order")
				}
				prev = e.ReceivedMS
				if !names[e.Origin] || (e.Signal != "normal" && e.Signal != "anomaly") {
					t.Fatal("invalid observation")
				}
				if e.Channel != "relay" && e.Channel != "sensor" && e.Channel != "archive" {
					t.Fatal("invalid channel")
				}
				if raw, err := hex.DecodeString(e.Proof); err != nil || len(raw) != sha256.Size {
					t.Fatal("invalid proof digest")
				}
				if part == 0 {
					live[e.Origin] = true
				} else if live[e.Origin] {
					t.Fatal("reader reused across partitions")
				}
				if old, ok := seen[e.Origin]; ok {
					if old.Signal != e.Signal || old.Proof != e.Proof || old.ObservedMS != e.ObservedMS || old.Channel == e.Channel {
						t.Fatal("forwarding changed the original reading")
					}
				} else {
					if e.Channel == "relay" || proof[e.Proof] != "" {
						t.Fatal("invalid upstream observation")
					}
					seen[e.Origin] = e
					proof[e.Proof] = e.Origin
				}
			}
		}
		if len(live) > 5 || len(seen)-len(live) > 4 {
			t.Fatal("invalid source allocation")
		}
	}
	if counts["anomaly"] != 100 || counts["normal"] != 100 {
		t.Fatal("invalid full-batch balance")
	}
}

func TestFieldFamilyKey(t *testing.T) {
	seed := fieldInputSeed(t)
	layout := fieldLayout(seed)
	key := fieldFamilies(seed)
	if len(key) != len(layout) || !reflect.DeepEqual(key, fieldFamilies(seed)) || fieldFamilies(0) != nil {
		t.Fatal("invalid scoring key")
	}
	counts := map[string]int{}
	for i, reader := range layout {
		name := fmt.Sprintf("source-%d", i+1)
		if name != reader.origin || key[name] != fmt.Sprintf("family-%d", reader.family) {
			t.Fatal("incorrect group assignment")
		}
		counts[key[name]]++
	}
	if !reflect.DeepEqual(counts, map[string]int{"family-1": 3, "family-2": 2, "family-3": 2, "family-4": 1}) {
		t.Fatal("incorrect assignment of singleton or shared readers")
	}
	cases, pool := fieldInputs(seed, 200)
	clear(key)
	if len(fieldFamilies(seed)) != 8 || !reflect.DeepEqual(fieldCases(seed, 200), cases) || !reflect.DeepEqual(fieldReserve(seed, 200), pool) {
		t.Fatal("mutable scoring state changed the input")
	}
	for i, c := range cases {
		for _, events := range [][]Event{c.Events, pool[i]} {
			for _, e := range events {
				if e != (Event{ID: e.ID, ObservedMS: e.ObservedMS, ReceivedMS: e.ReceivedMS, Channel: e.Channel, Origin: e.Origin, Signal: e.Signal, Proof: e.Proof}) {
					t.Fatal("unexpected event metadata")
				}
			}
		}
	}
}

func TestFieldConditions(t *testing.T) {
	// A fixed fixture exercises all generation mechanisms without using
	// registered outcomes as a filter for the independent draw.
	const seed = 1
	layout := fieldLayout(seed)
	if fieldLayout(2147483647) == layout || fieldLayout(seed) != layout {
		t.Fatal("unstable or constant installation")
	}
	var low, high bool
	for _, s := range layout {
		low = low || s.spread < 24
		high = high || s.spread >= 65
	}
	if !low || !high {
		t.Fatal("missing calibration differences")
	}
	counts := map[string]int{}
	var liveStall, reserveStall, empty, late, repeated bool
	for id := 1; id <= 200; id++ {
		env := fieldEnvironment(seed, id)
		if env != fieldEnvironment(seed, id-(id-1)%5) {
			t.Fatal("regime changed inside five-sample period")
		}
		c, pool := fieldSample(seed, id, id%2 == 0, layout)
		if c.Scenario != env.name {
			t.Fatal("invalid scenario label")
		}
		counts[c.Scenario]++
		empty = empty || len(pool) == 0
		for part, events := range [][]Event{c.Events, pool} {
			for _, e := range events {
				late = late || part == 0 && e.ReceivedMS-e.ObservedMS > 1000
				repeated = repeated || e.Channel == "relay"
				for i, s := range layout {
					if s.origin != e.Origin {
						continue
					}
					pinned := env.name == "family_stall" && s.family == env.family || env.name == "reader_stall" && i == env.reader
					if pinned {
						if (e.Signal == "anomaly") != (env.held > 0) {
							t.Fatal("stalled reader changed measurement")
						}
						liveStall = liveStall || part == 0
						reserveStall = reserveStall || part == 1
					}
				}
			}
		}
	}
	if !reflect.DeepEqual(counts, map[string]int{"steady_network": 80, "common_drift": 40, "family_stall": 40, "reader_stall": 40}) {
		t.Fatal("incorrect schedule")
	}
	if !liveStall || !reserveStall || !empty || !late || !repeated {
		t.Fatal("public fixture lacks expected coverage")
	}
}
