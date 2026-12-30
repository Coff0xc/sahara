package control

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/evidence"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/sourcecontext"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/Coff0xc/sahara/internal/testutil"
	"github.com/google/uuid"
)

type contextFixture struct{ calls atomic.Int64 }

func (*contextFixture) Close() {}
func (d *contextFixture) LookupAt(peer string, observed float64, now time.Time) sourcecontext.Result {
	if peer != "198.51.100.47" || observed <= 0 {
		panic("unexpected lookup outside retained TEST-NET evidence")
	}
	n := d.calls.Add(1)
	country := sourcecontext.Field{Status: "available", BuiltAt: now.Unix(), CountryCode: "ZZ", SHA256Matched: true}
	asn := sourcecontext.Field{Status: "available", BuiltAt: now.Unix(), Number: 64496, Organization: "Synthetic Networks"}
	indicator := sourcecontext.IndicatorResult{Status: "matched", Category: "shared_egress", Confidence: "moderate",
		Observation: "before_publication", PublishedAt: now.Unix(), ExpiresAt: now.Unix() + 86400,
		ValidFrom: now.Unix() - 86400, ValidUntil: now.Unix() + 86400}
	if n == 2 {
		country = sourcecontext.Field{Status: "stale", BuiltAt: now.Add(-91 * 24 * time.Hour).Unix()}
		asn = sourcecontext.Field{Status: "unavailable"}
		indicator = sourcecontext.IndicatorResult{Status: "withdrawn"}
	}
	return sourcecontext.Result{Status: "checked", Country: &country, ASN: &asn, Indicator: &indicator}
}

func pushContextFixture(t *testing.T, f *controlFixture, peer string) (string, string) {
	t.Helper()
	identity, found, err := f.server.Registry.Authenticate(t.Context(), f.node)
	if err != nil || !found {
		t.Fatal("node identity")
	}
	o := model.Observation{EventID: uuid.New(), SensorID: "edge-01-http", SessionKey: strings.Repeat("1", 64), PeerRef: strings.Repeat("2", 24), Transport: "http", Target: "root", Method: "GET", Signals: []model.Signal{}, Respond: true}
	o.Evidence, err = evidence.Capture(identity.EvidenceKey, peer, "http", "GET /", "synthetic input", o.EventID, o.SensorID, nil)
	if err != nil {
		t.Fatal(err)
	}
	res := f.request(t, "POST", "/internal/v1/interact", f.node, o)
	var reply model.Reply
	if res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &reply) != nil {
		t.Fatal(res.Code)
	}
	return reply.SessionID, o.EventID.String()
}

func TestOfflineSourceBoundToOneRetainedSource(t *testing.T) {
	f := newControlFixture(t)
	session, event := pushContextFixture(t, f, "198.51.100.47")
	identity := "/api/v1/sessions/" + session + "/source-identity"
	query := identity + "?context=offline"
	input := map[string]string{"event_id": event}
	if res := f.request(t, "POST", identity, f.admin, nil); res.Code != 200 || strings.Contains(res.Body.String(), "offline_context_enabled") {
		t.Fatal("feature enabled by default")
	}
	fixture := &contextFixture{}
	f.server.sourceContext = fixture
	for _, token := range []string{"", f.node} {
		if res := f.request(t, "POST", query, token, input); res.Code != 401 {
			t.Fatal("source context unauthorized")
		}
	}
	for _, body := range []any{map[string]string{"ip": "198.51.100.47"}, map[string]string{"event_id": event, "ip": "198.51.100.47"}, []any{input}, map[string]string{"event_id": "198.51.100.47"}} {
		if res := f.request(t, "POST", query, f.admin, body); res.Code != 422 {
			t.Fatal("accepted invalid context request", res.Code)
		}
	}
	if res := f.request(t, "POST", query+"&ip=198.51.100.47", f.admin, input); res.Code != 422 {
		t.Fatal("accepted address in query")
	}
	if res := f.request(t, "POST", identity, f.admin, nil); res.Code != 200 || !strings.Contains(res.Body.String(), "offline_context_enabled") || fixture.calls.Load() != 0 {
		t.Fatal("implicit lookup")
	}
	if res := f.request(t, "POST", query, f.admin, map[string]string{"event_id": uuid.NewString()}); res.Code != 200 || !strings.Contains(res.Body.String(), "source_changed") || fixture.calls.Load() != 0 {
		t.Fatal("changed source looked up")
	}
	res := f.request(t, "POST", query, f.admin, input)
	if res.Code != 200 || !strings.Contains(res.Body.String(), "Synthetic Networks") || res.Header().Get("Cache-Control") != "no-store" || strings.Contains(res.Body.String(), "198.51.100.47") || fixture.calls.Load() != 1 {
		t.Fatal("invalid private context response", res.Code)
	}
	for _, route := range []string{"/api/v1/events/export", "/api/v1/audit", "/api/v1/sessions", "/api/v1/sessions/" + session + "/analysis"} {
		reply := f.request(t, "GET", route, f.admin, nil)
		if reply.Code != 200 || strings.Contains(reply.Body.String(), "Synthetic Networks") || strings.Contains(reply.Body.String(), "shared_egress") || strings.Contains(reply.Body.String(), "198.51.100.47") {
			t.Fatal("offline source escaped to another endpoint")
		}
	}
	same, _ := pushContextFixture(t, f, "198.51.100.48")
	if same != session {
		t.Fatal("need two sources in same session")
	}
	res = f.request(t, "POST", query, f.admin, input)
	if res.Code != 200 || !strings.Contains(res.Body.String(), "multiple_sources") || fixture.calls.Load() != 1 {
		t.Fatal("batch lookup allowed")
	}
}

func TestOfflineSourceApprovalAndAudit(t *testing.T) {
	f := newControlFixtureWithConfig(t, func(cfg *config.Config) {
		cfg.RequireEvidenceApproval = true
		cfg.ApproverToken = strings.Repeat("t", 48)
	})
	fixture := &contextFixture{}
	f.server.sourceContext = fixture
	session, event := pushContextFixture(t, f, "198.51.100.47")
	query := "/api/v1/sessions/" + session + "/source-identity?context=offline"
	input := map[string]string{"event_id": event}
	actor := loginTestOperator(t, f, provisionTestOperator(t, f, operator.Evidence))
	reviewer := loginTestOperator(t, f, provisionTestOperator(t, f, operator.Approver))
	analyst := loginTestOperator(t, f, provisionTestOperator(t, f, operator.Analyst))
	for _, token := range []string{f.admin, reviewer, actor, analyst} {
		if res := f.request(t, "POST", query, token, input); res.Code != 403 {
			t.Fatal("approval required", res.Code)
		}
	}
	grant := store.EvidenceRequest{}
	request := store.AccessInput{Resource: "source", Object: session, Reason: "triage"}
	started := f.request(t, "POST", "/api/v1/evidence-requests", actor, request)
	if started.Code != 200 || json.Unmarshal(started.Body.Bytes(), &grant) != nil || grant.ID == "" {
		t.Fatal("approval request")
	}
	decide := "/api/v1/approvals/evidence/" + grant.ID
	if res := f.request(t, "POST", decide+"/approve", reviewer, map[string]int{"expected_version": 1}); res.Code != 200 {
		t.Fatal("review", res.Code)
	}
	if res := f.request(t, "POST", query, actor, input); res.Code != 200 || !strings.Contains(res.Body.String(), "shared_egress") || fixture.calls.Load() != 1 {
		t.Fatal("approved source", res.Code)
	}
	var detail string
	if f.server.Store.DB.QueryRow("SELECT detail FROM audit WHERE action='source_identity_accessed' ORDER BY id DESC LIMIT 1").Scan(&detail) != nil || !strings.Contains(detail, "offline_context") || !strings.Contains(detail, grant.ID) || strings.Contains(detail, "198.51.100.47") || strings.Contains(detail, "Synthetic Networks") || strings.Contains(detail, "shared_egress") {
		t.Fatal("invalid approval receipt")
	}
	if _, err := f.server.Store.DB.Exec("UPDATE event_evidence SET source_ref='unbound' WHERE event_id=?", event); err != nil {
		t.Fatal(err)
	}
	if res := f.request(t, "POST", query, actor, input); res.Code != 503 || fixture.calls.Load() != 1 {
		t.Fatal("unbound source queried")
	}
	if res := f.request(t, "POST", decide+"/revoke", reviewer, map[string]int{"expected_version": 2}); res.Code != 200 {
		t.Fatal("revoke")
	}
	if res := f.request(t, "POST", query, actor, input); res.Code != 403 || fixture.calls.Load() != 1 {
		t.Fatal("revoked approval")
	}
	if ok, err := f.server.Store.VerifyAudit(t.Context()); err != nil || !ok {
		t.Fatal("audit failed")
	}
}

func TestOfflineSourceConsole(t *testing.T) {
	python := os.Getenv("SAHARA_UI_PYTHON")
	if python == "" {
		t.Skip("set SAHARA_UI_PYTHON for local browser integration")
	}
	f := newControlFixture(t)
	f.server.Config.SourceIndicatorsFile = "fixture.indicators.json"
	fixture := &contextFixture{}
	f.server.sourceContext = fixture
	pushContextFixture(t, f, "198.51.100.47")
	hub := httptest.NewServer(f.server.Handler)
	defer hub.Close()
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, python, "-B", "testdata/source_context_console.py")
	cmd.Stdin = strings.NewReader(hub.URL + "\n" + f.admin + "\n")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("source console: %v %s", err, out)
	}
	if fixture.calls.Load() != 2 {
		t.Fatal("unexpected implicit lookups")
	}
}

func TestOfflineSourceConfiguration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "private-source.mmdb")
	f := newControlFixtureWithConfig(t, func(cfg *config.Config) { cfg.GeoIPCountryDB = path })
	if f.server.sourceContext == nil {
		t.Fatal("missing optional support status")
	}
	bad := f.config
	bad.GeoIPASNDB = path
	if err := bad.Validate(); err == nil || strings.Contains(err.Error(), path) {
		t.Fatal("duplicate database path accepted or disclosed")
	}
	bad = f.config
	bad.GeoIPCountryDB = "relative.mmdb"
	if bad.Validate() == nil {
		t.Fatal("relative path accepted")
	}
}

func TestOfflineSourceGeoReferencePinsSurviveControlRestart(t *testing.T) {
	// The address is a sealed synthetic local observation, never a network target.
	const address = "13.14.15.16"
	now := time.Now().UTC().Truncate(time.Second)
	folder := filepath.Join(t.TempDir(), "private-mmdb")
	if err := privatefile.Mkdir(folder); err != nil {
		t.Fatal(err)
	}
	digest := func(b []byte) string {
		sum := sha256.Sum256(b)
		return hex.EncodeToString(sum[:])
	}
	prefix := [3]byte{13, 14, 15}
	old := testutil.SyntheticMMDB("Country", "", now.Add(-time.Minute), prefix)
	next := testutil.SyntheticMMDB("Country", "", now, prefix)
	asn := testutil.SyntheticMMDB("ASN", "Synthetic Networks", now, prefix)
	countryFile, asnFile := filepath.Join(folder, "country.mmdb"), filepath.Join(folder, "asn.mmdb")
	if privatefile.WriteExclusive(countryFile, old) != nil || privatefile.WriteExclusive(asnFile, asn) != nil {
		t.Fatal("private fixture write failed")
	}
	f := newControlFixtureWithConfig(t, func(cfg *config.Config) {
		cfg.GeoIPCountryDB, cfg.GeoIPCountrySHA256 = countryFile, digest(old)
		cfg.GeoIPASNDB, cfg.GeoIPASNSHA256 = asnFile, digest(asn)
	})
	session, event := pushContextFixture(t, f, address)
	query := "/api/v1/sessions/" + session + "/source-identity?context=offline"
	check := func(status string, built int64, matched bool) {
		t.Helper()
		res := f.request(t, "POST", query, f.admin, map[string]string{"event_id": event})
		var out sourcecontext.Result
		if res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &out) != nil || out.Country == nil || out.ASN == nil ||
			out.Country.Status != status || out.Country.BuiltAt != built || out.Country.SHA256Matched != matched ||
			out.ASN.Status != "available" || !out.ASN.SHA256Matched || out.ASN.Number != 64496 {
			t.Fatal("normal control source reference state mismatch", res.Code, out.Country, out.ASN)
		}
		for _, private := range []string{address, folder, digest(old), digest(next), digest(asn)} {
			if strings.Contains(res.Body.String(), private) {
				t.Fatal("private file or source material escaped the lookup")
			}
		}
		var count int
		if err := f.server.Store.DB.QueryRow("SELECT COUNT(*) FROM events").Scan(&count); err != nil || count != 1 {
			t.Fatal("lookup modified ordinary business history", count, err)
		}
	}
	restart := func(pin string) {
		t.Helper()
		if err := f.server.Close(); err != nil {
			t.Fatal(err)
		}
		cfg := f.config
		cfg.GeoIPCountrySHA256 = pin
		s, err := New(t.Context(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		f.server = s
		t.Cleanup(func() { _ = s.Close() })
	}
	check("available", now.Add(-time.Minute).Unix(), true)
	if err := os.WriteFile(countryFile, next, 0o600); err != nil {
		t.Fatal(err)
	}
	check("available", now.Add(-time.Minute).Unix(), true)
	restart(digest(old))
	check("unavailable", 0, false)
	restart(digest(next))
	check("available", now.Unix(), true)
	if ok, err := f.server.Store.VerifyAudit(t.Context()); err != nil || !ok {
		t.Fatal("audit chain damaged by source-reference rotation", err)
	}
	t.Log("four normal single-source queries; actual pinned MMDB replacement refused at restart, approved replacement accepted, independent ASN remained available")
}

func TestOfflineSourcePinnedIndicatorEvidence(t *testing.T) {
	// The peer string is only part of the synthetic sealed fixture. No network connection.
	const address = "13.14.15.16"
	folder := filepath.Join(t.TempDir(), "offline-reference")
	if err := privatefile.Mkdir(folder); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(folder, "source.indicators.json")
	now := time.Now().UTC().Truncate(time.Second)
	start, end := now.Add(-time.Hour), now.Add(time.Hour)
	data, err := json.Marshal(map[string]any{"format": sourcecontext.IndicatorFormat, "published_at": start, "expires_at": end,
		"entries": []map[string]any{{"address": address, "category": "automation", "status": "active", "confidence": "low", "valid_from": start, "valid_until": end}}})
	if err != nil || privatefile.WriteExclusive(path, data) != nil {
		t.Fatal("fixture")
	}
	sum := sha256.Sum256(data)
	pin := hex.EncodeToString(sum[:])
	for _, mode := range []string{"good", "wrong-pin", "unregistered"} {
		t.Run(mode, func(t *testing.T) {
			f := newControlFixtureWithConfig(t, func(cfg *config.Config) {
				cfg.SourceIndicatorsFile = path
				cfg.SourceIndicatorsSHA256 = pin
				if mode == "wrong-pin" {
					cfg.SourceIndicatorsSHA256 = strings.Repeat("0", 64)
				}
			})
			ip := address
			expected := "matched"
			if mode == "wrong-pin" {
				expected = "unavailable"
			}
			if mode == "unregistered" {
				ip = "13.14.15.17"
				expected = "not_found"
			}
			session, event := pushContextFixture(t, f, ip)
			base := "/api/v1/sessions/" + session + "/source-identity"
			ordinary := f.request(t, "POST", base, f.admin, nil)
			if ordinary.Code != 200 || !strings.Contains(ordinary.Body.String(), `"offline_indicators_enabled":true`) || strings.Contains(ordinary.Body.String(), "automation") {
				t.Fatal("implicit lookup")
			}
			query := base + "?context=offline"
			response := f.request(t, "POST", query, f.admin, map[string]string{"event_id": event})
			var result sourcecontext.Result
			if response.Code != 200 || response.Header().Get("Cache-Control") != "no-store" || json.Unmarshal(response.Body.Bytes(), &result) != nil || result.Indicator == nil ||
				result.Indicator.Status != expected || result.ASN != nil || result.Country != nil {
				t.Fatalf("unexpected pinned result %d %+v", response.Code, result.Indicator)
			}
			if mode == "good" && (result.Indicator.Category != "automation" || result.Indicator.Observation != "within_window") {
				t.Fatal("event time")
			}
			for _, secret := range []string{ip, path, pin, event, "source_ref", "peer_ip"} {
				if strings.Contains(response.Body.String(), secret) {
					t.Fatal("input disclosure")
				}
			}
			if ok, err := f.server.Store.VerifyAudit(t.Context()); err != nil || !ok {
				t.Fatal("audit")
			}
		})
	}
}
