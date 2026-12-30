package control

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/analytics"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/google/uuid"
)

const signedTelemetryQuery = "?view=signed&from=2020-01-01T00:00:00Z&until=2020-01-02T00:00:00Z&task_family=other&evidence=gap"

func signedTelemetrySites(t *testing.T) (*controlFixture, *controlFixture, analytics.SignedSite, analytics.SignedSite, analytics.Trust, func()) {
	t.Helper()
	a, b := newControlFixture(t), newControlFixture(t)
	trust := analytics.Trust{}
	const q = signedTelemetryQuery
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
	return a, b, x, y, trust, install
}

func TestTelemetrySignedSiteAndRestoredLineage(t *testing.T) {
	const q = signedTelemetryQuery
	a, _, x, y, trust, install := signedTelemetrySites(t)
	merge := func(s analytics.SignedSite, want int) {
		t.Helper()
		r := a.request(t, "POST", telemetryPath+"/aggregate", a.admin, map[string]any{"signed_sites": []analytics.SignedSite{x, s}})
		if r.Code != want {
			t.Fatal(r.Code, r.Body.String())
		}
		if want == 200 {
			var out analytics.VerifiedSites
			if json.Unmarshal(r.Body.Bytes(), &out) != nil || out.Totals.Records != 2 || out.Tasks["other"].Records != 2 || out.Scope != "verified_pinned_streams" || len(out.Operations) != 2 || len(out.Digests) != 2 || len(out.Coverage) != 2 || out.Coverage[s.Summary.Site].High != s.Summary.High || !out.Coverage[x.Summary.Site].Expires.Equal(trust[x.Summary.Site].Expires) {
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

func TestTelemetryTrustDiagnosticsAndClock(t *testing.T) {
	a, b, x, y, trust, install := signedTelemetrySites(t)
	install()
	resign := func(src analytics.SignedSite, owner *controlFixture) analytics.SignedSite {
		t.Helper()
		result, err := src.SiteSnapshot.Sign(owner.server.caseSigningKey)
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	reject := func(reason string, entries ...analytics.SignedSite) analytics.SiteDiagnosis {
		t.Helper()
		r := a.request(t, "POST", telemetryPath+"/aggregate", a.admin, map[string]any{"signed_sites": entries})
		var response struct {
			Detail struct {
				Code      string
				Diagnosis analytics.SiteDiagnosis
			}
		}
		if r.Code != 422 || json.Unmarshal(r.Body.Bytes(), &response) != nil || response.Detail.Code != "untrusted_or_overlapping_site_summaries" || response.Detail.Diagnosis.Reason != reason {
			t.Fatalf("want %s, got %d %s", reason, r.Code, r.Body)
		}
		for stream, pin := range trust {
			for _, secret := range []string{stream, pin.Lineage, pin.PublicKey, "operations", "totals\":", "trust_expires"} {
				if strings.Contains(r.Body.String(), secret) {
					t.Fatal("rejection disclosed source metadata", r.Body)
				}
			}
		}
		return response.Detail.Diagnosis
	}
	if d := reject("duplicate_snapshot", x, y, x); d.Entry != 3 || d.ComparedWith != 1 {
		t.Fatal(d)
	}
	mod := x
	mod.Operations.Generated = mod.Operations.Generated.Add(-time.Second)
	reject("same_stream", x, resign(mod, a))
	mod = y
	mod.Summary.Evidence = ""
	mod.Summary.From = mod.Summary.From.Add(-time.Hour)
	if d := reject("incompatible_scope", x, resign(mod, b)); !slices.Equal(d.Fields, []string{"from", "evidence"}) {
		t.Fatal(d)
	}
	mod = y
	mod.Operations.Generated = time.Now().Add(2 * time.Minute)
	reject("clock_ahead", x, resign(mod, b))
	clock := time.Now().UTC()
	mod.Operations.Generated = clock.Add(time.Minute)
	stale := x
	stale.Operations.Generated = clock.Add(-90 * time.Second)
	out, d, err := analytics.ReviewSites([]analytics.SignedSite{resign(stale, a), resign(mod, b)}, trust, clock)
	if err != nil || d != nil || out.Verification.Sites != 2 || out.Verification.Stale != 1 || out.Verification.Ahead != 1 || out.Coverage[y.Summary.Site].ClockAhead != 60 || out.Coverage[y.Summary.Site].Age != 0 || out.Coverage[x.Summary.Site].Records != 1 || out.Totals.Records != 2 {
		t.Fatal("freshness changed denominator", d, err, out.Verification)
	}
	pin := trust[y.Summary.Site]
	changed := pin
	changed.PublicKey = trust[x.Summary.Site].PublicKey
	trust[y.Summary.Site] = changed
	install()
	reject("shared_signer", x, resign(y, a))
	changed = pin
	changed.Lineage = trust[x.Summary.Site].Lineage
	trust[y.Summary.Site] = changed
	install()
	reject("shared_lineage", x, y)
	changed.Expires = clock.Add(-time.Minute)
	trust[y.Summary.Site] = changed
	install()
	if d := reject("authorization_expired", x, y); d.Entry != 0 || d.ComparedWith != 0 {
		t.Fatal("expiry identified a source")
	}
	if d := reject("unverified_source", x, x, mod); d.Entry != 0 || d.ComparedWith != 0 {
		t.Fatal("unverified set disclosed a relationship")
	}
	delete(trust, y.Summary.Site)
	install()
	reject("unverified_source", x, y)
}

func TestTelemetrySignedOperationsClosedFields(t *testing.T) {
	const marker = "synthetic-local-node-identity"
	a, _, x, y, _, install := signedTelemetrySites(t)
	install()
	hq := newControlFixture(t)
	merge := func(t *testing.T, site analytics.SignedSite, want int) *httptest.ResponseRecorder {
		t.Helper()
		r := hq.request(t, "POST", telemetryPath+"/aggregate", hq.admin, map[string]any{"signed_sites": []analytics.SignedSite{site, y}})
		if r.Code != want || strings.Contains(r.Body.String(), marker) {
			t.Fatalf("signed operations field result: HTTP %d want %d, marker present=%v", r.Code, want, strings.Contains(r.Body.String(), marker))
		}
		return r
	}
	// Normal reports keep the existing v1 encoding and signature unchanged.
	legitimate, err := x.SiteSnapshot.Sign(a.server.caseSigningKey)
	if err != nil || legitimate.Digest != x.Digest || legitimate.Signature != x.Signature {
		t.Fatal("normal site report failed the existing signing contract", err)
	}
	merge(t, x, 200)
	clone := func(t *testing.T) analytics.SiteSnapshot {
		t.Helper()
		raw, err := json.Marshal(x.SiteSnapshot)
		var copy analytics.SiteSnapshot
		if err != nil || json.Unmarshal(raw, &copy) != nil {
			t.Fatal("could not copy the synthetic site report", err)
		}
		return copy
	}
	for _, fixture := range []struct {
		name string
		edit func(*analytics.Operations)
	}{
		{"node", func(o *analytics.Operations) { o.Nodes[marker] = 1 }},
		{"policy", func(o *analytics.Operations) { o.Policies[marker] = 1 }},
		{"service name", func(o *analytics.Operations) { o.Services[marker] = map[string]int{"ready": 1} }},
		{"service state", func(o *analytics.Operations) { o.Services["http"][marker] = 1 }},
		{"scenario", func(o *analytics.Operations) { o.Scenarios = map[string]int{marker: 1} }},
		{"account", func(o *analytics.Operations) { o.Accounts = map[string]int{marker: 1} }},
		{"negative count", func(o *analytics.Operations) { o.Nodes["ready"] = -1 }},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			snapshot := clone(t)
			fixture.edit(&snapshot.Operations)
			if _, err := snapshot.Sign(a.server.caseSigningKey); err == nil {
				t.Fatal("site signer accepted an invalid operations map")
			}
			// Recreate the original v1 envelope with this private test site's
			// authorized key. The receiving API must independently reject the
			// invalid vocabulary even when that historical signature verifies.
			body, err := json.Marshal(snapshot)
			if err != nil {
				t.Fatal(err)
			}
			message := append([]byte("sahara-site-telemetry-v1\n"), body...)
			digest := sha256.Sum256(message)
			signed := analytics.SignedSite{SiteSnapshot: snapshot, Digest: hex.EncodeToString(digest[:]), Signature: hex.EncodeToString(ed25519.Sign(a.server.caseSigningKey, message))}
			r := merge(t, signed, 422)
			if strings.Contains(r.Body.String(), signed.Summary.Site) || !strings.Contains(r.Body.String(), `"reason":"unverified_source"`) {
				t.Fatal("invalid source response disclosed signing metadata", r.Body.String())
			}
		})
	}
	// Ensure the full established health vocabulary remains compatible,
	// including old zero-count states and all current local service names.
	snapshot := clone(t)
	o := &snapshot.Operations
	o.Nodes = map[string]int{"ready": 1, "reported": 0, "degraded": 0, "revoked": 0}
	o.Policies = map[string]int{"matched": 1, "not_reported": 0, "incomplete_or_mismatched": 0}
	o.Scenarios = map[string]int{"active": 0, "revoked": 0, "cleanup_requested": 0, "cleaned": 0}
	o.Accounts = map[string]int{"active": 0, "revoked": 0, "not_yet_valid": 0, "expired": 0}
	o.Services = map[string]map[string]int{}
	for _, service := range []string{"http", "ssh", "agent", "redis", "ftp", "mysql", "smtp", "telnet", "status", "mcp", "dns", "postgresql", "file-model", "cloud-model", "docker-model", "kubernetes-model", "share-model", "desktop-model"} {
		o.Services[service] = map[string]int{"ready": 0, "reported": 0, "degraded": 0, "unknown": 0, "stale": 0, "revoked": 0, "disabled": 0}
	}
	signed, err := snapshot.Sign(a.server.caseSigningKey)
	if err != nil {
		t.Fatal("established signed health states were rejected", err)
	}
	merge(t, signed, 200)
}

func TestTelemetryTrustBrowser(t *testing.T) {
	py := os.Getenv("SAHARA_UI_PYTHON")
	if py == "" {
		t.Skip("set SAHARA_UI_PYTHON for telemetry UI")
	}
	a, _, x, y, _, install := signedTelemetrySites(t)
	install()
	site := httptest.NewServer(a.server.Handler)
	defer site.Close()
	one, _ := json.Marshal(x)
	two, _ := json.Marshal(y)
	runOpsConsole(t, py, `
import os
from playwright.sync_api import sync_playwright,expect
url,admin=input(),input()
def file(name,body):
 return dict(name=name,mimeType="application/json",buffer=body.encode())
first,second=input(),input()
with sync_playwright() as p:
 b=p.chromium.launch(executable_path=os.environ.get('SAHARA_UI_CHROMIUM'),args=['--disable-background-networking','--disable-sync','--no-proxy-server','--host-resolver-rules=MAP * ~NOTFOUND, EXCLUDE 127.0.0.1'])
 page=b.new_page(viewport=dict(width=1150,height=830))
 page.set_default_timeout(7000)
 failures=[]
 page.on("pageerror",lambda e:failures.append(str(e)))
 page.route("**/*",lambda r:r.continue_() if r.request.url.startswith(url+"/") else r.abort())
 page.goto(url)
 page.fill("#token",admin)
 page.click("#login-form button")
 page.click('[data-tab="ops-report"]')
 page.locator("#ops-telemetry summary").first.click()
 page.set_input_files("#telemetry-files",[file("first.json",first),file("copy.json",first),file("second.json",second)])
 page.click("#telemetry-compare")
 expect(page.locator("#telemetry-rejection")).to_contain_text("重复导入")
 expect(page.locator("#telemetry-sites")).to_contain_text("copy.json")
 page.locator("#telemetry-sites button").last.click()
 expect(page.locator("#telemetry-trust-summary")).to_contain_text("2 / 3")
 expect(page.locator("#telemetry-sites details")).to_have_count(2)
 page.locator("#telemetry-sites details summary").first.click()
 expect(page.locator("#telemetry-sites details").first).to_contain_text("窗口结束至签名")
 assert not failures,failures
 b.close()
`, []string{site.URL, a.admin, string(one), string(two)})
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
