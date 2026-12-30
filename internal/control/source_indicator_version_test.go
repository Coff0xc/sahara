package control

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/sourcecontext"
)

func TestOfflineSourceIndicatorPublicationReplacement(t *testing.T) {
	// Arbitrary synthetic sealed source address fixtures; no network lookup.
	const fixtureAddress = "13.14.15.16"
	const unrelatedAddress = "13.14.15.17"
	folder := filepath.Join(t.TempDir(), "private-reference")
	if err := privatefile.Mkdir(folder); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	start, end := now.Add(-time.Hour), now.Add(time.Hour)
	type publication struct{ path, pin string }
	item := func(address, category, status string, until time.Time) map[string]any {
		return map[string]any{"address": address, "category": category, "status": status, "confidence": "moderate", "valid_from": start, "valid_until": until}
	}
	write := func(name string, rows ...map[string]any) publication {
		t.Helper()
		raw, err := json.Marshal(map[string]any{"format": sourcecontext.IndicatorFormat, "published_at": start, "expires_at": end, "entries": rows})
		path := filepath.Join(folder, name+".indicators.json")
		if err != nil || privatefile.WriteExclusive(path, raw) != nil {
			t.Fatal("cannot write synthetic private publication")
		}
		pin := sha256.Sum256(raw)
		return publication{path, hex.EncodeToString(pin[:])}
	}
	active := write("version-one", item(fixtureAddress, "shared_egress", "active", end))
	withdrawn := write("version-two", item(fixtureAddress, "shared_egress", "withdrawn", now.Add(-time.Minute)))
	conflicting := write("version-three", item(fixtureAddress, "shared_egress", "withdrawn", end), item(fixtureAddress, "automation", "active", end))
	otherOnly := write("version-four", item(unrelatedAddress, "shared_egress", "active", end))
	f := newControlFixtureWithConfig(t, func(cfg *config.Config) {
		cfg.SourceIndicatorsFile, cfg.SourceIndicatorsSHA256 = active.path, active.pin
	})
	session, event := pushContextFixture(t, f, fixtureAddress)
	query := "/api/v1/sessions/" + session + "/source-identity?context=offline"
	check := func(want, category string) {
		t.Helper()
		res := f.request(t, "POST", query, f.admin, map[string]string{"event_id": event})
		var projected sourcecontext.Result
		if res.Code != 200 || res.Header().Get("Cache-Control") != "no-store" || json.Unmarshal(res.Body.Bytes(), &projected) != nil || projected.Indicator == nil {
			t.Fatal("private local result unavailable", res.Code)
		}
		entry := projected.Indicator
		if entry.Status != want || entry.Category != category || want != "matched" && (entry.Confidence != "" || entry.Observation != "" || entry.ValidFrom != 0 || entry.ValidUntil != 0) {
			t.Fatal("incorrect indicator projection", entry.Status, want)
		}
		for _, private := range []string{fixtureAddress, unrelatedAddress, folder, active.pin, withdrawn.pin, conflicting.pin, otherOnly.pin, "peer_ip", "source_ref"} {
			if strings.Contains(res.Body.String(), private) {
				t.Fatal("private reference was disclosed")
			}
		}
		var events int
		if err := f.server.Store.DB.QueryRow(`SELECT COUNT(*) FROM events`).Scan(&events); err != nil || events != 1 {
			t.Fatal("offline read changed the authoritative normal event count", events, err)
		}
		if valid, err := f.server.Store.VerifyAudit(t.Context()); err != nil || !valid {
			t.Fatal("private lookup audit chain invalid", err)
		}
	}
	check("matched", "shared_egress")
	restart := func(next publication) {
		t.Helper()
		if err := f.server.Close(); err != nil {
			t.Fatal(err)
		}
		cfg := f.config
		cfg.SourceIndicatorsFile, cfg.SourceIndicatorsSHA256 = next.path, next.pin
		s, err := New(t.Context(), cfg)
		if err != nil {
			t.Fatal("replacement process startup", err)
		}
		f.server = s
		t.Cleanup(func() { _ = s.Close() })
	}
	restart(withdrawn)
	check("withdrawn", "")
	restart(conflicting)
	check("unavailable", "")
	restart(otherOnly)
	check("not_found", "")
	var signedLookups int
	if err := f.server.Store.DB.QueryRow(`SELECT COUNT(*) FROM audit WHERE action='source_identity_accessed' AND json_extract(detail,'$.offline_context')=1`).Scan(&signedLookups); err != nil || signedLookups != 4 {
		t.Fatal("authenticated local consultation receipts were not preserved", signedLookups, err)
	}
	t.Log("real private pinned publication replacements: matched, withdrawn-expired (withdrawal prior), conflicting duplicate unavailable, unrelated not_found; four signed local consultations, original event unchanged")
}
