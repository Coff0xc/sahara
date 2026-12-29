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
func auditInputHash(t *testing.T, seed int, cases []Case, pool [][]Event) string {
	t.Helper()
	type row struct {
		ID       int     `json:"id"`
		Scenario string  `json:"scenario"`
		Variant  string  `json:"variant"`
		Truth    string  `json:"truth"`
		Events   []Event `json:"events"`
	}
	version := "sahara-alert-evidence-audit-v1"
	if pool != nil {
		if len(pool) != len(cases) {
			t.Fatal("reserve length mismatch")
		}
		version = "sahara-alert-reserve-audit-v1"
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

func auditInputSeed(t *testing.T) int {
	t.Helper()
	raw, ok := os.LookupEnv("SAHARA_AUDIT_SEED")
	if !ok {
		return 1
	}
	seed, err := strconv.Atoi(raw)
	if err != nil || seed < 1 || seed > 2147483647 {
		t.Fatal("invalid SAHARA_AUDIT_SEED")
	}
	return seed
}

func TestAuditInputManifest(t *testing.T) {
	seed := auditInputSeed(t)
	cases, pool := auditCases(seed, 200), auditReserve(seed, 200)
	if len(cases) != 200 || len(pool) != 200 {
		t.Fatal("incomplete input")
	}
	initial := auditInputHash(t, seed, cases, nil)
	reserve := auditInputHash(t, seed, cases, pool)
	t.Logf("pairs=200 initial_sha256=%s reserve_sha256=%s", initial, reserve)
	if pin := os.Getenv("SAHARA_AUDIT_SHA256"); pin != "" && pin != initial {
		t.Fatal("initial manifest changed")
	}
	if pin := os.Getenv("SAHARA_AUDIT_RESERVE_SHA256"); pin != "" && pin != reserve {
		t.Fatal("reserve manifest changed")
	}
	fresh := auditCases(seed, 200)
	if initial != auditInputHash(t, seed, fresh, nil) || reserve != auditInputHash(t, seed, fresh, auditReserve(seed, 200)) {
		t.Fatal("replaying identical inputs changed a digest")
	}
	cases[0].Events[0].ReceivedMS++
	if initial == auditInputHash(t, seed, cases, nil) || reserve != auditInputHash(t, seed, cases, pool) {
		t.Fatal("initial event not isolated in initial digest")
	}
	for _, events := range pool {
		if len(events) > 0 {
			events[0].ReceivedMS++
			if reserve == auditInputHash(t, seed, fresh, pool) {
				t.Fatal("reserve mutation not detected")
			}
			return
		}
	}
	t.Fatal("missing reserve for entire batch")
}

func TestAuditTruthIsolation(t *testing.T) {
	// With identical measurement conditions and opposite latent states,
	// only the reading and its evidence digest may change.
	seed := auditInputSeed(t)
	installation := auditInstallation(seed)
	for id := 1; id <= 200; id++ {
		low, a := auditSample(seed, id, false, installation)
		high, b := auditSample(seed, id, true, installation)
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

func TestAuditSourceIsolation(t *testing.T) {
	seed := auditInputSeed(t)
	for _, p := range [][2]int{{0, 200}, {1, 11}, {1, 201}} {
		if c, q := auditInputs(p[0], p[1]); c != nil || q != nil {
			t.Fatal("invalid request accepted")
		}
	}
	cases, pool := auditInputs(seed, 200)
	for _, n := range []int{12, 48, 199} {
		if !reflect.DeepEqual(cases[:n], auditCases(seed, n)) || !reflect.DeepEqual(pool[:n], auditReserve(seed, n)) {
			t.Fatal("count changed the sample prefix")
		}
	}
	installed := auditInstallation(seed)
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
				if e.ID != n || e.ReceivedMS <= prev || e.ObservedMS < 1 || e.ObservedMS > 1800 || e.ReceivedMS <= e.ObservedMS {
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

// Exercise common and independent error mechanisms on a fixed public fixture.
// Do not use registered outcomes to select, adjust or reject a draw.
func TestAuditInstallation(t *testing.T) {
	const seed = 1
	readers := auditInstallation(seed)
	if readers != auditInstallation(seed) || readers == auditInstallation(2147483647) {
		t.Fatal("installation not reproducible across a batch")
	}
	families := [3]int{}
	var low, high bool
	for _, r := range readers {
		families[r.upstream]++
		low = low || r.errorPermille < 110
		high = high || r.errorPermille >= 310
	}
	if families != [3]int{3, 3, 2} || !low || !high {
		t.Fatal("missing group or quality differences")
	}
	// Set independent error to zero. Each disturbed upstream should now
	// agree across its members. In the routine setting all readers agree.
	clean := readers
	groups := map[string]int{}
	for i, r := range clean {
		groups[r.origin] = r.upstream
		clean[i].errorPermille = 0
	}
	var changed, shared, empty, repeated, delayed bool
	for id := 1; id <= 200; id++ {
		c, pool := auditSample(seed, id, false, clean)
		noisy, more := auditSample(seed, id, false, readers)
		if len(c.Events) != len(noisy.Events) || len(pool) != len(more) {
			t.Fatal("calibration altered acquisition")
		}
		empty = empty || len(pool) == 0
		first := map[int]string{}
		for part, pair := range [][2][]Event{{c.Events, noisy.Events}, {pool, more}} {
			for i, e := range pair[0] {
				changed = changed || e.Signal != pair[1][i].Signal
				repeated = repeated || e.Channel == "relay"
				delayed = delayed || part == 0 && e.ReceivedMS-e.ObservedMS > 1000
				if c.Scenario == "routine_sampling" && e.Signal != "normal" {
					t.Fatal("unexpected noise in clean control")
				}
				if c.Scenario != "upstream_shift" {
					continue
				}
				g := groups[e.Origin]
				if prior := first[g]; prior != "" && prior != e.Signal {
					t.Fatal("upstream reading diverged without independent noise")
				}
				if part == 0 {
					first[g] = e.Signal
				} else if first[g] == "anomaly" {
					shared = true
				}
			}
		}
	}
	if !changed || !shared || !empty || !repeated || !delayed {
		t.Fatal("missing synthesis mechanism in public fixture")
	}
}
