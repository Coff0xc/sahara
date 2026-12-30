package sourcecontext

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/privatefile"
)

const kevFixture = `{"catalogVersion":"2025.01.02","dateReleased":"2025-01-02T14:00:00.0000Z","count":2,"vulnerabilities":[
{"cveID":"CVE-2025-99999992","vendorProject":"Synthetic & Co.","product":"Example (Demo)","dateAdded":"2025-01-02","shortDescription":"discard-text","requiredAction":"discard-action","notes":"discard-note","extra":{"key":"discard-extra"}},
{"cveID":"CVE-2025-99999991","vendorProject":"Other","product":"Other","dateAdded":"2025-01-01"}]}`

func TestKEVContext(t *testing.T) {
	state, mirror := indicatorPrivateDir(t), indicatorPrivateDir(t)
	file := filepath.Join(mirror, "known_exploited_vulnerabilities.json")
	if err := privatefile.WriteExclusive(file, []byte(kevFixture)); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(kevFixture))
	pin := hex.EncodeToString(sum[:])
	t.Setenv("SAHARA_KEV_FILE", file)
	t.Setenv("SAHARA_KEV_SHA256", pin)
	refs := []string{"CVE-2025-99999992", "CVE-2025-99999992", "text CVE-2025-99999991"}
	report := KEVContext(state, refs, false)
	if report.Status != "listed" || report.ManualReview || len(report.Items) != 1 ||
		report.Items[0] != (KEVItem{"CVE-2025-99999992", "2025-01-02", "Synthetic & Co.", "Example (Demo)"}) ||
		report.CatalogVersion != "2025.01.02" || report.DateReleased != "2025-01-02T14:00:00Z" ||
		report.Source != "CISA KEV" || report.CatalogSHA256 != pin {
		t.Fatalf("unexpected projection: %+v", report)
	}
	raw, err := json.Marshal(report)
	if err != nil || strings.Contains(string(raw), "discard") || strings.Contains(string(raw), "Other") ||
		strings.Contains(string(raw), "99999991") || strings.Contains(string(raw), filepath.Base(file)) {
		t.Fatal("unexpected source disclosure")
	}
	for _, c := range []struct {
		refs   []string
		status string
	}{
		{nil, "unavailable"},
		{[]string{}, "no_references"},
		{[]string{"prefix CVE-2025-99999991", "CVE-2025-99999992 "}, "no_references"},
		{[]string{"CVE-2025-99999990"}, "not_listed"},
	} {
		got := KEVContext(state, c.refs, true)
		if !got.ManualReview || got.Status != c.status || got.Items == nil || len(got.Items) != 0 {
			t.Fatalf("invalid fallback: %+v", got)
		}
	}
	checkUnavailable := func(state string) {
		t.Helper()
		report := KEVContext(state, refs, true)
		if report.Status != "unavailable" || !report.ManualReview || len(report.Items) != 0 ||
			report.Source != "" || report.CatalogSHA256 != "" || report.DateReleased != "" {
			t.Fatalf("failed open: %+v", report)
		}
	}
	checkUnavailable(mirror)
	t.Setenv("SAHARA_KEV_SHA256", strings.Repeat("0", 64))
	checkUnavailable(state)
	t.Setenv("SAHARA_KEV_SHA256", pin)
	t.Setenv("SAHARA_KEV_FILE", filepath.Base(file))
	checkUnavailable(state)
	t.Setenv("SAHARA_KEV_FILE", file)
	if err := privatefile.WriteExclusive(filepath.Join(state, "site.json"), []byte("{}")); err != nil {
		t.Fatal(err)
	}
	checkUnavailable(state)
}

func TestKEVProjectionRejectsAmbiguousMetadata(t *testing.T) {
	now := time.Date(2025, 1, 3, 0, 0, 0, 0, time.UTC)
	wanted := map[string]bool{"CVE-2025-99999991": true, "CVE-2025-99999992": true}
	report, ok := projectKEV([]byte(kevFixture), wanted, now)
	if !ok || len(report.Items) != 2 || report.Items[0].CVEID != "CVE-2025-99999991" {
		t.Fatal("expected deterministic order")
	}
	for _, pair := range [][2]string{
		{`"count":2`, `"count":1`}, {`"count":2`, `"count":3`},
		{`"count":2`, `"count":2,"count":2`},
		{`"vendorProject"`, `"vendorProject":"dup","vendorProject"`},
		{"99999991", "99999992"}, {"CVE-2025-99999991", "bad-id"},
		{"cveID", "cveId"}, {"dateAdded", "dateadded"},
		{"2025-01-01", "2025-01-03"}, {"2025-01-01", "2025-02-30"},
		{"2025-01-02T", "2025-01-04T"}, {"2025.01.02", "invalid/version"},
		{"Synthetic & Co.", `bad\u202evalue`}, {"Example (Demo)", "<script>"},
		{"Example (Demo)", "https://invalid.example"}, {"Other", "   "},
		{`]}`, `]}{}`},
	} {
		raw := strings.Replace(kevFixture, pair[0], pair[1], 1)
		if got, ok := projectKEV([]byte(raw), wanted, now); ok || len(got.Items) > 0 || got.Source != "" {
			t.Fatalf("accepted invalid %q", pair[1])
		}
	}
}
