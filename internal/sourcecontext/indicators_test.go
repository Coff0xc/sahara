package sourcecontext

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/privatefile"
)

// Addresses below are arbitrary in-memory fixtures. No resolver, client or
// network calls are involved. The labels are explicitly synthetic.
const fixtureIP = "13.14.15.16"
const fixtureV6 = "2111:1234::1"
const exampleRow = `{"address":"13.14.15.16","status":"active","category":"shared_egress","confidence":"moderate","valid_from":"2026-11-01T00:00:00Z","valid_until":"2026-11-12T00:00:00Z"}`
const exampleDoc = `{"format":"sahara-source-indicators-v1","published_at":"2026-11-07T00:00:00Z","expires_at":"2026-11-21T00:00:00Z","entries":[` + exampleRow + `]}`

func indicatorPrivateDir(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "references")
	if err := privatefile.Mkdir(dir); err != nil {
		t.Fatal(err)
	}
	return dir
}

func indicatorRef(t *testing.T, raw string) (string, string) {
	t.Helper()
	file := filepath.Join(indicatorPrivateDir(t), "feed.indicators.json")
	if err := privatefile.WriteExclusive(file, []byte(raw)); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(raw))
	return file, hex.EncodeToString(sum[:])
}

func TestSourceIndicatorsObservationAndExpiry(t *testing.T) {
	state := indicatorPrivateDir(t)
	add := func(ip string) string { return strings.Replace(exampleRow, fixtureIP, ip, 1) }
	v6 := strings.Replace(add(fixtureV6), "moderate", "low", 1)
	withdrawn := strings.Replace(add("13.14.15.17"), "active", "withdrawn", 1)
	expired := strings.Replace(add("13.14.15.18"), "2026-11-12", "2026-11-07", 1)
	file, pin := indicatorRef(t, strings.Replace(exampleDoc, exampleRow, strings.Join([]string{exampleRow, v6, withdrawn, expired}, ","), 1))
	local := OpenWithIndicators(state, "", "", file, pin)
	defer local.Close()
	clock := func(day int) time.Time { return time.Date(2026, 11, day, 0, 0, 0, 0, time.UTC) }
	now := clock(9)
	summary, err := CheckIndicators(state, file, pin, now)
	if err != nil || summary.Active != 2 || summary.Entries != 4 || summary.Withdrawn != 1 || summary.Expired != 1 || summary.SHA256 != pin {
		t.Fatal("bad aggregate")
	}
	for i, c := range []struct {
		ip               string
		observed         float64
		when             time.Time
		status, relation string
	}{
		{fixtureIP, 0, now, "matched", "unknown"},
		{fixtureIP, math.NaN(), now, "matched", "unknown"},
		{fixtureIP, float64(now.Unix()) + .25, now, "matched", "unknown"},
		{fixtureIP, float64(clock(1).Unix()) - .1, now, "matched", "before_validity"},
		{fixtureIP, float64(clock(1).Unix()), now, "matched", "before_publication"},
		{fixtureIP, float64(clock(7).Unix()) - .01, now, "matched", "before_publication"},
		{"::ffff:" + fixtureIP, float64(clock(7).Unix()), clock(7), "matched", "within_window"},
		{fixtureV6, float64(now.Unix()), now, "matched", "within_window"},
		{fixtureIP, 0, clock(7).Add(-time.Nanosecond), "unavailable", ""},
		{fixtureIP, 0, clock(12).Add(-time.Nanosecond), "matched", "unknown"},
		{fixtureIP, 0, clock(12), "expired", ""},
		{"13.14.15.17", 0, now, "withdrawn", ""},
		{"13.14.15.18", 0, now, "expired", ""},
		{"13.14.15.19", 0, now, "not_found", ""},
		{fixtureIP, 0, clock(21), "stale", ""},
		{"13.14.15.17", 0, clock(21), "stale", ""},
	} {
		out := local.LookupAt(c.ip, c.observed, c.when)
		item := out.Indicator
		if out.Status != "checked" || out.Country != nil || out.ASN != nil || item == nil || item.Status != c.status || item.Observation != c.relation {
			t.Fatalf("case %d wrong status %+v", i, item)
		}
		if c.status == "matched" {
			if item.Category != "shared_egress" || item.Confidence == "" || item.ValidFrom == 0 || item.ValidUntil != clock(12).Unix() {
				t.Fatal("missing context")
			}
		} else if item.Category != "" || item.Confidence != "" || item.ValidFrom != 0 || item.ValidUntil != 0 {
			t.Fatal("suppressed data revealed")
		}
		raw, _ := json.Marshal(out)
		if strings.Contains(string(raw), c.ip) || strings.Contains(string(raw), fixtureIP) || strings.Contains(string(raw), pin) {
			t.Fatal("disclosed input")
		}
	}
	for _, ip := range []string{"127.0.0.1", "10.1.2.3", "2001:db8::1", "198.51.100.1", "::ffff:13.14.15.16%zone", "fe80::1%zone"} {
		if r := local.LookupAt(ip, 0, now); r.Status != "non_public" || r.Indicator != nil {
			t.Fatal("private reference")
		}
	}
	for _, when := range []time.Time{clock(6), clock(21)} {
		if _, err = CheckIndicators(state, file, pin, when); !errors.Is(err, ErrIndicatorWindow) {
			t.Fatal("preflight clock")
		}
	}
	if err = os.Truncate(file, 0); err != nil {
		t.Fatal(err)
	}
	if local.LookupAt(fixtureIP, 0, now).Indicator.Status != "matched" {
		t.Fatal("changed after load")
	}
	local.Close()
	if local.LookupAt(fixtureIP, 0, now).Indicator.Status != "unavailable" {
		t.Fatal("closed")
	}
}

func TestSourceIndicatorsStrictContract(t *testing.T) {
	for n, pair := range [][2]string{
		{"sahara-source-indicators-v1", "new-format"}, {`"entries":`, `"Entries":`}, {`"format":`, `"format":"x","format":`},
		{`"address":`, `"address":"12.2.2.2","address":`}, {`"address":`, `"Address":`}, {`"confidence":`, `"comment":"private","confidence":`},
		{`"moderate"`, `null`}, {"shared_egress", "unbounded"}, {"moderate", "percent"}, {"active", "ACTIVE"},
		{"2026-11-07", "2026-11-21"}, {"2026-11-21", "2026-12-08"}, {"2026-11-07", "2026-02-29"},
		{"2026-11-01", "2026-11-08"}, {"2026-11-12", "2026-11-01"}, {"2026-11-12", "2027-03-01"}, {"00:00:00Z", "00:00:00.000Z"},
		{exampleRow, exampleRow + "," + exampleRow}, {exampleRow, "null"}, {`[` + exampleRow + `]`, "null"},
	} {
		raw := strings.Replace(exampleDoc, pair[0], pair[1], 1)
		if _, err := parseIndicators([]byte(raw)); err != ErrIndicatorFormat {
			t.Fatalf("accepted mutation %d", n)
		}
	}
	for _, ip := range []string{"13.14.15.0/24", "13.14.15.16:443", "::ffff:13.14.15.16", "2111:1234:0:0:0:0:0:1", "::", "127.0.0.1", "10.0.0.1", "239.0.0.5", "192.0.2.1", "2001:db8::1", "invalid.example"} {
		if _, err := parseIndicators([]byte(strings.Replace(exampleDoc, fixtureIP, ip, 1))); err == nil {
			t.Fatal("accepted non-public or non-canonical address")
		}
	}
	for _, doc := range []string{exampleDoc + `{}`, exampleDoc + "\x00", strings.Repeat(" ", maxIndicatorSize+1), "\xff"} {
		if _, err := parseIndicators([]byte(doc)); err == nil {
			t.Fatal("accepted invalid or oversized data")
		}
	}
	if got, err := parseIndicators([]byte(strings.Replace(exampleDoc, exampleRow, "", 1))); err != nil || len(got.entries) != 0 {
		t.Fatal("empty publication")
	}
	var rows []string
	for i := 0; i <= maxIndicators; i++ {
		ip := netip.AddrFrom4([4]byte{13, 14, byte(i >> 8), byte(i)}).String()
		rows = append(rows, strings.Replace(exampleRow, fixtureIP, ip, 1))
	}
	for _, n := range []int{maxIndicators, maxIndicators + 1} {
		got, err := parseIndicators([]byte(strings.Replace(exampleDoc, exampleRow, strings.Join(rows[:n], ","), 1)))
		if (err == nil) != (n == maxIndicators) || err == nil && len(got.entries) != n {
			t.Fatal("entry limit", n)
		}
	}
}

func TestSourceIndicatorsPrivateReferences(t *testing.T) {
	state := indicatorPrivateDir(t)
	file, pin := indicatorRef(t, exampleDoc)
	now := time.Date(2026, 11, 10, 0, 0, 0, 0, time.UTC)
	bad, otherPin := indicatorRef(t, `{"secret":"never print"}`)
	for _, v := range [][3]string{{state, file, strings.Repeat("0", 64)}, {state, file, strings.ToUpper(pin)}, {state, bad, otherPin}, {state, "relative.indicators.json", pin}, {filepath.Dir(file), file, pin}, {state, file + ".bak", pin}} {
		if _, err := CheckIndicators(v[0], v[1], v[2], now); err == nil || strings.Contains(fmt.Sprint(err), "never print") || strings.Contains(fmt.Sprint(err), v[1]) {
			t.Fatal("accepted or disclosed invalid input")
		}
		d := OpenWithIndicators(v[0], "", "", v[1], v[2])
		if d.LookupAt(fixtureIP, 0, now).Indicator.Status != "unavailable" {
			t.Fatal("invalid file not isolated")
		}
		d.Close()
	}
	if d := Open(state, "", ""); d.LookupAt(fixtureIP, 0, now).Indicator != nil {
		t.Fatal("enabled by default")
	}
	db := mmdbFile(t, syntheticDatabase("Country", "", now))
	d := OpenWithIndicators(state, db, "", file, pin)
	if d.LookupAt(fixtureIP, 0, now).Country.Status != "not_found" {
		t.Fatal("independent MMDB")
	}
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 60; j++ {
				v := d.LookupAt(fixtureIP, 0, now).Indicator.Status
				if v != "matched" && v != "unavailable" {
					t.Error("wrong concurrent projection")
					return
				}
			}
		}()
	}
	d.Close()
	wg.Wait()
	if err := os.Link(file, file+".copy"); err == nil {
		if _, err = CheckIndicators(state, file, pin, now); err == nil {
			t.Fatal("accepted hard link")
		}
	}
	managed, managedPin := indicatorRef(t, exampleDoc)
	if err := privatefile.WriteExclusive(filepath.Join(filepath.Dir(managed), "site.json"), []byte("{}")); err != nil {
		t.Fatal(err)
	}
	if _, err := CheckIndicators(state, managed, managedPin, now); err == nil {
		t.Fatal("accepted managed source")
	}
}
