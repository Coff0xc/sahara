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

// Same ordered input-only projection for each partition. No strategy output
// or assessment field enters either pre-commitment.
type unseenRow struct {
	ID       int     `json:"id"`
	Scenario string  `json:"scenario"`
	Variant  string  `json:"variant"`
	Truth    string  `json:"truth"`
	Events   []Event `json:"events"`
}

func unseenManifest(t *testing.T, seed int, cases []Case, reserve [][]Event) string {
	t.Helper()
	m := struct {
		Version string      `json:"version"`
		Seed    int         `json:"seed"`
		Pairs   int         `json:"pairs"`
		Cases   []unseenRow `json:"cases"`
	}{unseenInputRevision, seed, len(cases), make([]unseenRow, len(cases))}
	if reserve != nil {
		if len(reserve) != len(cases) {
			t.Fatal("mismatched reserve size")
		}
		m.Version = unseenReserveRevision
	}
	for i, c := range cases {
		records := c.Events
		if reserve != nil {
			records = reserve[i]
		}
		m.Cases[i] = unseenRow{c.ID, c.Scenario, c.Variant, c.Truth, records}
	}
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("%x", sha256.Sum256(raw))
}

// A public fixture exercises the generator by default. The custodian can set
// the private seed and both independent pins for the pre-registered trial.
func unseenTestSeed(t *testing.T) int {
	t.Helper()
	value, ok := os.LookupEnv("SAHARA_UNSEEN_SEED")
	if !ok {
		return 1
	}
	n, err := strconv.Atoi(value)
	if err != nil || n < 1 || n > 2147483647 {
		t.Fatal("invalid seed")
	}
	return n
}

func TestUnseenInputManifest(t *testing.T) {
	seed := unseenTestSeed(t)
	cases, pool := unseenCases(seed, 200), unseenReserve(seed, 200)
	if len(cases) != 200 || len(pool) != 200 {
		t.Fatal("incomplete input")
	}
	original := unseenManifest(t, seed, cases, nil)
	reserve := unseenManifest(t, seed, cases, pool)
	if original == reserve || original != unseenManifest(t, seed, unseenCases(seed, 200), nil) || reserve != unseenManifest(t, seed, cases, unseenReserve(seed, 200)) {
		t.Fatal("non-reproducible input")
	}
	if pin := os.Getenv("SAHARA_UNSEEN_SHA256"); pin != "" && pin != original {
		t.Fatal("different initial input")
	}
	if pin := os.Getenv("SAHARA_UNSEEN_RESERVE_SHA256"); pin != "" && pin != reserve {
		t.Fatal("different reserve")
	}
	t.Logf("pairs=200 initial_sha256=%s reserve_sha256=%s", original, reserve)
	cases[0].Events[0].ReceivedMS++
	if original == unseenManifest(t, seed, cases, nil) || reserve != unseenManifest(t, seed, cases, pool) {
		t.Fatal("initial commitment not isolated")
	}
	for _, events := range pool {
		if len(events) > 0 {
			events[0].Signal = unseenOpposite(events[0].Signal)
			if reserve == unseenManifest(t, seed, cases, pool) {
				t.Fatal("reserve commitment ignored signal")
			}
			return
		}
	}
	t.Fatal("reserve entirely absent")
}

func TestUnseenPoolPrefixAndIsolation(t *testing.T) {
	for _, p := range [][2]int{{0, 12}, {1, 11}, {1, 201}} {
		if unseenCases(p[0], p[1]) != nil || unseenReserve(p[0], p[1]) != nil {
			t.Fatal("out-of-bounds input")
		}
	}
	a, b := unseenInputs(2147483647, 200)
	for _, n := range []int{12, 20, 48, 199} {
		if !reflect.DeepEqual(a[:n], unseenCases(2147483647, n)) || !reflect.DeepEqual(b[:n], unseenReserve(2147483647, n)) {
			t.Fatal("case count leaked into assignment")
		}
	}
	if reflect.DeepEqual(a, unseenCases(1, 200)) || reflect.DeepEqual(b, unseenReserve(1, 200)) {
		t.Fatal("seed does not affect both partitions")
	}
}

func TestUnseenObservationCoverage(t *testing.T) {
	samples, pools := unseenInputs(unseenTestSeed(t), 200)
	var strata map[[3]string]bool
	var lostInitial, lostReserve, receivedReserve, shared, late, outOfOrder, relayed, distinctChannels bool
	for i, c := range samples {
		if i%20 == 0 {
			strata = map[[3]string]bool{}
		}
		key := [3]string{c.Scenario, c.Variant, c.Truth}
		if strata[key] || c.ID != i+1 || (c.Truth != "normal" && c.Truth != "anomaly") {
			t.Fatal("invalid assignment")
		}
		strata[key] = true
		if !reflect.DeepEqual(c, Case{ID: c.ID, Scenario: c.Scenario, Variant: c.Variant, Truth: c.Truth, Events: c.Events}) {
			t.Fatal("policy output in inputs")
		}
		if len(c.Events) == 0 || pools[i] == nil {
			t.Fatal("missing observed cohort or undefined reserve")
		}
		lostReserve = lostReserve || len(pools[i]) == 0
		receivedReserve = receivedReserve || len(pools[i]) > 0
		seen := map[string]Event{}
		owner := map[string]int{}
		byProof := map[string]string{}
		id, received := 0, 0
		for partition, events := range [][]Event{c.Events, pools[i]} {
			signals := map[string]bool{}
			lastObservation := 0
			for _, e := range events {
				id++
				proof, err := hex.DecodeString(e.Proof)
				if err != nil || len(proof) != sha256.Size || e.ID != id || e.Origin == "" || e.ObservedMS < 1 || e.ObservedMS >= e.ReceivedMS || e.ReceivedMS <= received || (e.Signal != "normal" && e.Signal != "anomaly") {
					t.Fatal("invalid ordered observation")
				}
				received = e.ReceivedMS
				late = late || partition == 0 && e.ReceivedMS-e.ObservedMS > 1000
				outOfOrder = outOfOrder || e.ObservedMS < lastObservation
				lastObservation = e.ObservedMS
				signals[e.Signal] = true
				if prior, ok := seen[e.Origin]; ok {
					if owner[e.Origin] != partition || prior.Proof != e.Proof || prior.ObservedMS != e.ObservedMS || prior.Signal != e.Signal {
						t.Fatal("origin leaked or record identity changed")
					}
					relayed = relayed || e.Channel == "relay"
					distinctChannels = distinctChannels || prior.Channel != e.Channel
					shared = shared || c.Scenario == "common_record" && e.Channel != "relay" && e.Channel != prior.Channel
				} else {
					if e.Channel == "relay" || byProof[e.Proof] != "" {
						t.Fatal("unbound relay or proof shared between distinct origins")
					}
					seen[e.Origin], owner[e.Origin], byProof[e.Proof] = e, partition, e.Origin
				}
			}
			if partition == 0 {
				if c.Scenario == "independent_dissent" && len(signals) != 2 {
					t.Fatal("lost independent dissent")
				}
				// At least three origins are assigned in non-sparse strata.
				lostInitial = lostInitial || c.Scenario != "sparse_readings" && len(seen) < 3
			}
		}
	}
	if !lostInitial || !lostReserve || !receivedReserve || !shared || !late || !outOfOrder || !relayed || !distinctChannels {
		t.Fatal("missing pressure coverage")
	}
}
