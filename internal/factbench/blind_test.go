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
func blindInputHash(t *testing.T, seed int, cases []Case, pool [][]Event) string {
	t.Helper()
	type row struct {
		ID       int     `json:"id"`
		Scenario string  `json:"scenario"`
		Variant  string  `json:"variant"`
		Truth    string  `json:"truth"`
		Events   []Event `json:"events"`
	}
	version := "sahara-alert-evidence-blind-v1"
	if pool != nil {
		if len(pool) != len(cases) {
			t.Fatal("reserve length mismatch")
		}
		version = "sahara-alert-reserve-blind-v1"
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

func blindInputSeed(t *testing.T) int {
	t.Helper()
	raw, ok := os.LookupEnv("SAHARA_BLIND_SEED")
	if !ok {
		return 1
	}
	seed, err := strconv.Atoi(raw)
	if err != nil || seed < 1 || seed > 2147483647 {
		t.Fatal("invalid SAHARA_BLIND_SEED")
	}
	return seed
}

func TestBlindInputManifest(t *testing.T) {
	seed := blindInputSeed(t)
	cases, pool := blindCases(seed, 200), blindReserve(seed, 200)
	if len(cases) != 200 || len(pool) != 200 {
		t.Fatal("incomplete input")
	}
	initial := blindInputHash(t, seed, cases, nil)
	reserve := blindInputHash(t, seed, cases, pool)
	t.Logf("pairs=200 initial_sha256=%s reserve_sha256=%s", initial, reserve)
	if pin := os.Getenv("SAHARA_BLIND_SHA256"); pin != "" && pin != initial {
		t.Fatal("initial manifest changed")
	}
	if pin := os.Getenv("SAHARA_BLIND_RESERVE_SHA256"); pin != "" && pin != reserve {
		t.Fatal("reserve manifest changed")
	}
	fresh := blindCases(seed, 200)
	if initial != blindInputHash(t, seed, fresh, nil) || reserve != blindInputHash(t, seed, fresh, blindReserve(seed, 200)) {
		t.Fatal("replaying identical inputs changed a digest")
	}
	cases[0].Events[0].ReceivedMS++
	if initial == blindInputHash(t, seed, cases, nil) || reserve != blindInputHash(t, seed, cases, pool) {
		t.Fatal("initial event not isolated in initial digest")
	}
	for _, events := range pool {
		if len(events) > 0 {
			events[0].ReceivedMS++
			if reserve == blindInputHash(t, seed, fresh, pool) {
				t.Fatal("reserve mutation not detected")
			}
			return
		}
	}
	t.Fatal("missing reserve for entire batch")
}

func TestBlindSamplingGrid(t *testing.T) {
	for _, p := range [][2]int{{0, 200}, {-1, 12}, {1, 11}, {1, 201}} {
		if c, r := blindInputs(p[0], p[1]); c != nil || r != nil {
			t.Fatal("invalid request accepted")
		}
	}
	seed := blindInputSeed(t)
	cases, pool := blindInputs(seed, 200)
	for _, count := range []int{12, 48, 199} {
		if !reflect.DeepEqual(cases[:count], blindCases(seed, count)) || !reflect.DeepEqual(pool[:count], blindReserve(seed, count)) {
			t.Fatal("count changed the sample prefix")
		}
	}
	if _, registered := os.LookupEnv("SAHARA_BLIND_SEED"); !registered {
		if reflect.DeepEqual(cases, blindCases(2147483647, 200)) || reflect.DeepEqual(pool, blindReserve(2147483647, 200)) {
			t.Fatal("seed ignored")
		}
	}
	cells := map[[3]string]bool{}
	for i, c := range cases {
		if !reflect.DeepEqual(c, Case{ID: i + 1, Scenario: c.Scenario, Variant: c.Variant, Truth: c.Truth, Events: c.Events}) {
			t.Fatal("unexpected ID or populated outcome fields")
		}
		switch c.Scenario {
		case "steady_readings", "faint_readings", "positive_drift", "negative_drift", "group_noise":
		default:
			t.Fatal("invalid measurement profile")
		}
		switch c.Variant {
		case "steady_transport", "partial_capture", "late_arrival", "repeated_forwarding":
		default:
			t.Fatal("invalid delivery profile")
		}
		if c.Truth != "normal" && c.Truth != "anomaly" {
			t.Fatal("invalid truth label")
		}
		key := [3]string{c.Scenario, c.Variant, c.Truth}
		if cells[key] {
			t.Fatal("repeated cell in a balanced block")
		}
		cells[key] = true
		if (i+1)%40 == 0 {
			clear(cells)
		}
	}
}

func TestBlindSourceIsolation(t *testing.T) {
	cases, pool := blindInputs(blindInputSeed(t), 200)
	var empty, sparse, late, repeat, disagree bool
	for i, c := range cases {
		if len(c.Events) == 0 || pool[i] == nil {
			t.Fatal("invalid empty input encoding")
		}
		empty = empty || len(pool[i]) == 0
		proofs := map[string]string{}
		initial := map[string]bool{}
		count, prev := 0, 0
		for part, events := range [][]Event{c.Events, pool[i]} {
			seen := map[string]Event{}
			for _, e := range events {
				count++
				if e.ID != count || e.ReceivedMS <= prev || e.ObservedMS < 1 || e.ObservedMS > 1500 || e.ReceivedMS <= e.ObservedMS {
					t.Fatal("invalid event ordering")
				}
				prev = e.ReceivedMS
				if e.Signal != "normal" && e.Signal != "anomaly" || e.Origin == "" {
					t.Fatal("unrecognised source or signal")
				}
				if e.Channel != "relay" && e.Channel != "sensor" && e.Channel != "archive" {
					t.Fatal("unrecognised channel")
				}
				if raw, err := hex.DecodeString(e.Proof); err != nil || len(raw) != sha256.Size {
					t.Fatal("invalid proof digest")
				}
				if part == 0 {
					initial[e.Origin] = true
					late = late || e.ReceivedMS-e.ObservedMS > 1000
					disagree = disagree || e.Signal != c.Events[0].Signal
				} else if initial[e.Origin] {
					t.Fatal("origin reused across partitions")
				}
				if old, ok := seen[e.Origin]; ok {
					if old.Signal != e.Signal || old.ObservedMS != e.ObservedMS || old.Proof != e.Proof || old.Channel == e.Channel {
						t.Fatal("forwarding changed a measurement")
					}
					repeat = true
				} else {
					if e.Channel == "relay" || proofs[e.Proof] != "" {
						t.Fatal("invalid upstream observation")
					}
					seen[e.Origin] = e
					proofs[e.Proof] = e.Origin
				}
			}
			if part == 0 {
				if len(seen) > 5 {
					t.Fatal("unexpected live source")
				}
				sparse = sparse || len(seen) == 1
			} else if len(seen) > 3 {
				t.Fatal("unexpected reserve source")
			}
		}
	}
	// Coverage checks are for a fixed public test fixture only. The registered
	// draw is never rejected or resampled for lacking any particular outcome.
	if _, registered := os.LookupEnv("SAHARA_BLIND_SEED"); !registered && !(empty && sparse && late && repeat && disagree) {
		t.Fatal("public fixture lost coverage of transport or measurement noise")
	}
}
