package control

import (
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/analytics"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/google/uuid"
)

func TestTelemetrySignedSiteAndRestoredLineage(t *testing.T) {
	a, b := newControlFixture(t), newControlFixture(t)
	trust := analytics.Trust{}
	const q = "?view=signed&from=2020-01-01T00:00:00Z&until=2020-01-02T00:00:00Z&task_family=other&evidence=gap"
	if r := a.request(t, "GET", telemetryPath+q, a.admin, nil); r.Code != 503 {
		t.Fatal(r.Code)
	}
	read := func(f *controlFixture) analytics.SignedSite {
		pub, key, err := ed25519.GenerateKey(nil)
		if err != nil {
			t.Fatal(err)
		}
		f.server.caseSigningKey = key
		id := insertSyntheticSearchEvent(t, f, strings.Repeat("b", 64))
		if _, err := f.server.Store.DB.Exec("UPDATE events SET created=1577836800 WHERE id=?", id); err != nil {
			t.Fatal(err)
		}
		r := f.request(t, "GET", telemetryPath+q, f.admin, nil)
		var signed analytics.SignedSite
		if r.Code != 200 || json.Unmarshal(r.Body.Bytes(), &signed) != nil || strings.Contains(r.Body.String(), "edge-01") || signed.Summary.Totals.Records != 1 || signed.Operations.Nodes["degraded"] != 1 || signed.Operations.Services["postgresql"]["unknown"] != 1 {
			t.Fatal(r.Code, r.Body.String())
		}
		trust[signed.Summary.Site] = analytics.SitePin{PublicKey: hex.EncodeToString(pub), Lineage: uuid.NewString(), Expires: time.Now().Add(time.Hour)}
		return signed
	}
	x, y := read(a), read(b)
	install := func() {
		p := filepath.Join(t.TempDir(), "pins.json")
		raw, _ := json.Marshal(trust)
		if err := privatefile.WriteExclusive(p, raw); err != nil {
			t.Fatal(err)
		}
		t.Setenv("TRAP_TELEMETRY_TRUST_FILE", p)
	}
	merge := func(s analytics.SignedSite, want int) {
		t.Helper()
		r := a.request(t, "POST", telemetryPath+"/aggregate", a.admin, map[string]any{"signed_sites": []analytics.SignedSite{x, s}})
		if r.Code != want {
			t.Fatal(r.Code, r.Body.String())
		}
		if want == 200 {
			var out analytics.VerifiedSites
			if json.Unmarshal(r.Body.Bytes(), &out) != nil || out.Totals.Records != 2 || out.Tasks["other"].Records != 2 || out.Scope != "verified_pinned_streams" || len(out.Operations) != 2 || len(out.Digests) != 2 {
				t.Fatal(r.Body.String())
			}
		}
	}
	t.Setenv("TRAP_TELEMETRY_TRUST_FILE", "")
	merge(y, 503)
	install()
	merge(y, 200)
	merge(x, 422)
	tampered := y
	tampered.Operations.RequiresSSO = true
	merge(tampered, 422)
	tampered = y
	tampered.Summary.Protocol = ""
	tampered.Summary.Task = ""
	merge(tampered, 422)
	pin := trust[y.Summary.Site]
	pin.Lineage = trust[x.Summary.Site].Lineage
	trust[y.Summary.Site] = pin
	install()
	merge(y, 422)
	pin.Lineage = uuid.NewString()
	pin.Expires = time.Now().Add(-time.Minute)
	trust[y.Summary.Site] = pin
	install()
	merge(y, 422)
	if got := readTelemetry(t, a, "?evidence=complete"); got.Totals.Records != 0 {
		t.Fatal(got.Totals)
	}
	for _, query := range []string{"?task_family=unknown", "?evidence=none", q + "&node_id=edge-01"} {
		if r := a.request(t, "GET", telemetryPath+query, a.admin, nil); r.Code != 422 {
			t.Fatal(query, r.Code)
		}
	}
}

func TestTelemetryDurableIngressRestartAndBoundary(t *testing.T) {
	f := newControlFixture(t)
	m := &f.server.telemetryMeter
	start := time.Now().UTC()
	for i := 0; i < 259; i++ {
		r := ingressReceipt{state: uint8(i % 5), capacity: i%5 == 0, stream: true, timed: true, late: true}
		if m.record(r) {
			f.server.tryFlushIngress()
		}
	}
	before := readTelemetry(t, f, "?until="+time.Now().UTC().Add(time.Second).Format(time.RFC3339Nano)).Stages.Ingress
	if before.Persisted != 256 || before.Received != 259 || before.Received != before.Refused+before.Failed+before.Accepted+before.Duplicates {
		t.Fatal(before)
	}
	until := time.Now().UTC()
	if err := f.server.Close(); err != nil {
		t.Fatal(err)
	}
	restarted, err := New(t.Context(), f.config)
	if err != nil {
		t.Fatal(err)
	}
	defer restarted.Close()
	f.server = restarted
	read := func(from, to time.Time) ingressTotals {
		return readTelemetry(t, f, "?from="+from.Format(time.RFC3339Nano)+"&until="+to.Format(time.RFC3339Nano)).Stages.Ingress
	}
	v := read(start, until)
	if v.Received != 259 || v.Persisted != 259 || v.Ack != before.Ack || v.Late != before.Late || v.Capacity != before.Capacity || v.State != "complete" {
		t.Fatal(v)
	}
	restarted.telemetryMeter.record(ingressReceipt{state: admittedIngress})
	// Use an exclusive upper bound strictly after the last completion, even on coarse clocks.
	end := time.Unix(0, restarted.telemetryMeter.receipts[0].at+1).UTC()
	for time.Now().Before(end) {
		time.Sleep(time.Microsecond)
	}
	all := read(start, end)
	if all.Received != 260 || all.Persisted != 259 || all.State != "partial" || all.CoverageGaps != 1 {
		t.Fatal(all)
	}
	if after := read(until, end); after.Received != 1 || after.Persisted != 0 {
		t.Fatal(after)
	}
}
