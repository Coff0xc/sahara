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

// Freeze only the assignment and received records. Later changes to policy
// report fields must not change the digest of the original holdout inputs.
type holdoutInput struct {
	ID       int     `json:"id"`
	Scenario string  `json:"scenario"`
	Variant  string  `json:"variant"`
	Truth    string  `json:"truth"`
	Events   []Event `json:"events"`
}

func holdoutManifestHash(t *testing.T, seed int, cases []Case) string {
	t.Helper()
	manifest := struct {
		Version string         `json:"version"`
		Seed    int            `json:"seed"`
		Pairs   int            `json:"pairs"`
		Cases   []holdoutInput `json:"cases"`
	}{holdoutInputRevision, seed, len(cases), make([]holdoutInput, len(cases))}
	for i, c := range cases {
		manifest.Cases[i] = holdoutInput{c.ID, c.Scenario, c.Variant, c.Truth, c.Events}
	}
	b, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("%x", sha256.Sum256(b))
}

// A custodian may pass SAHARA_HOLDOUT_SEED only for input commitment and
// independent verification. No policy or scoring function is invoked here.
func TestHoldoutInputManifest(t *testing.T) {
	seed := 1
	if value, ok := os.LookupEnv("SAHARA_HOLDOUT_SEED"); ok {
		n, err := strconv.Atoi(value)
		if err != nil || n < 1 || n > 2147483647 {
			t.Fatal("invalid holdout seed")
		}
		seed = n
	}
	input := holdoutCases(seed, 200)
	if len(input) != 200 {
		t.Fatal("incomplete input")
	}
	got := holdoutManifestHash(t, seed, input)
	if got != holdoutManifestHash(t, seed, holdoutCases(seed, 200)) {
		t.Fatal("not reproducible")
	}
	if pin := os.Getenv("SAHARA_HOLDOUT_SHA256"); pin != "" && got != pin {
		t.Fatal("input differs from precommitted manifest")
	}
	t.Logf("%s pairs=%d input_sha256=%s", holdoutInputRevision, len(input), got)
	input[0].Events[0].ReceivedMS++
	if got == holdoutManifestHash(t, seed, input) {
		t.Fatal("manifest did not bind timing")
	}
}

func TestHoldoutInputIsolationAndCoverage(t *testing.T) {
	if holdoutCases(0, 12) != nil || holdoutCases(1, 11) != nil || holdoutCases(1, 201) != nil {
		t.Fatal("unbounded input parameters")
	}
	samples := holdoutCases(1, 200)
	if len(samples) != 200 || !reflect.DeepEqual(samples[:12], holdoutCases(1, 12)) || !reflect.DeepEqual(samples[:48], holdoutCases(1, 48)) || reflect.DeepEqual(samples, holdoutCases(2147483647, 200)) {
		t.Fatal("broken seed or prefix stability")
	}
	var sameReceipt, sameOrigin, late, reordered, lowCoverage, contradictory bool
	var seen map[[3]string]bool
	for index, c := range samples {
		if index%12 == 0 {
			seen = map[[3]string]bool{}
		}
		key := [3]string{c.Scenario, c.Variant, c.Truth}
		if seen[key] || (c.Truth != "normal" && c.Truth != "anomaly") || c.ID != index+1 {
			t.Fatal("incomplete stratification", index)
		}
		seen[key] = true
		if !reflect.DeepEqual(c, Case{ID: c.ID, Truth: c.Truth, Scenario: c.Scenario, Variant: c.Variant, Events: c.Events}) {
			t.Fatal("input contains policy output")
		}
		if len(c.Events) < 1 || len(c.Events) > 24 {
			t.Fatal("invalid receipt count")
		}
		receipts := map[string]Event{}
		origins := map[string]Event{}
		signals := map[string]bool{}
		for i, e := range c.Events {
			proof, err := hex.DecodeString(e.Proof)
			if err != nil || len(proof) != sha256.Size || e.ID != i+1 || e.ObservedMS < 1 || e.ObservedMS >= e.ReceivedMS || i > 0 && c.Events[i-1].ReceivedMS >= e.ReceivedMS || e.Origin == "" || e.Signal != "normal" && e.Signal != "anomaly" {
				t.Fatal("invalid observation", index, i)
			}
			signals[e.Signal] = true
			late = late || e.ReceivedMS-e.ObservedMS > 1000
			reordered = reordered || i > 0 && e.ObservedMS < c.Events[i-1].ObservedMS
			if original, ok := receipts[e.Proof]; ok {
				if original.Origin != e.Origin || original.Signal != e.Signal || original.ObservedMS != e.ObservedMS || e.Channel != "relay" {
					t.Fatal("invalid forwarded evidence")
				}
				sameReceipt = true
			} else if e.Channel == "relay" {
				t.Fatal("relay has no prior observation")
			}
			if original, ok := origins[e.Origin]; ok {
				if original.Signal != e.Signal {
					t.Fatal("same source changed its signal")
				}
				sameOrigin = sameOrigin || original.Proof != e.Proof
			}
			receipts[e.Proof] = e
			origins[e.Origin] = e
		}
		lowCoverage = lowCoverage || len(origins) < 2
		contradictory = contradictory || len(signals) > 1
	}
	if !sameReceipt || !sameOrigin || !late || !reordered || !lowCoverage || !contradictory {
		t.Fatal("missing delivery condition")
	}
}
