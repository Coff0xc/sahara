package main

import (
	"bytes"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/enterprise"
)

func TestSyntheticScopes(t *testing.T) {
	raw, err := os.ReadFile("scope.synthetic.json")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	var out bytes.Buffer
	if run(bytes.NewReader(raw), &out, now) != 0 || !strings.Contains(out.String(), `"field_authorized":false`) {
		t.Fatal(out.String())
	}
	var s enterprise.Scope
	if err = enterprise.Decode(bytes.NewReader(raw), &s); err != nil || len(s.Sites) != 3 {
		t.Fatal(err)
	}
	reports, err := s.Check(now)
	if err != nil || reports[0].MinQueue != 90000 || reports[0].MinRate != 100 {
		t.Fatal(reports, err)
	}
	for _, tc := range []struct {
		code string
		edit func(*enterprise.Site)
	}{
		{"authorization_missing", func(p *enterprise.Site) { p.Approval = "" }},
		{"authorization_window_invalid", func(p *enterprise.Site) { p.ValidUntil = now }},
		{"capacity_unknown", func(p *enterprise.Site) { p.Budget.EventBytes = 0 }},
		{"destination_0_unapproved", func(p *enterprise.Site) { p.Destinations[0].Approval = "" }},
		{"destination_0_field_forbidden", func(p *enterprise.Site) { p.Destinations[0].Fields = []string{"raw"} }},
		{"queue_insufficient", func(p *enterprise.Site) { p.Budget.Burst = 1 }},
		{"drain_rate_insufficient", func(p *enterprise.Site) { p.Budget.Burst = 1 }},
		{"disk_insufficient", func(p *enterprise.Site) { p.Budget.Available = 1 }},
		{"load_out_of_range", func(p *enterprise.Site) { p.Budget.Rate = 1 << 62 }},
		{"independent_review_missing", func(p *enterprise.Site) { p.Observer = p.Reviewer }},
		{"required_service_uncovered", func(p *enterprise.Site) { p.Placements = nil }},
		{"maintenance_invalid", func(p *enterprise.Site) { p.Maintenance = nil }},
		{"offline_authorization_short", func(p *enterprise.Site) { p.OfflineSeconds = 10 }},
	} {
		t.Run(tc.code, func(t *testing.T) {
			var candidate enterprise.Scope
			if err := enterprise.Decode(bytes.NewReader(raw), &candidate); err != nil {
				t.Fatal(err)
			}
			tc.edit(&candidate.Sites[0])
			reports, err := candidate.Check(now)
			if err != nil || !slices.Contains(reports[0].Blockers, tc.code) || len(reports[1].Blockers) > 0 {
				t.Fatal(reports, err)
			}
			encoded, _ := json.Marshal(candidate)
			if run(bytes.NewReader(encoded), &out, now) != 1 {
				t.Fatal("blocked scope returned success")
			}
		})
	}
	for _, bad := range []string{"", string(raw) + "{}", `{"private":"x",` + string(raw[1:]), `{"revision":1,` + string(raw[1:])} {
		if run(strings.NewReader(bad), &out, now) != 2 {
			t.Fatal("accepted invalid metadata")
		}
	}
}

func BenchmarkScope(b *testing.B) {
	raw, err := os.ReadFile("scope.synthetic.json")
	if err != nil {
		b.Fatal(err)
	}
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for b.Loop() {
		var s enterprise.Scope
		if err = enterprise.Decode(bytes.NewReader(raw), &s); err != nil {
			b.Fatal(err)
		}
		if _, err = s.Check(now); err != nil {
			b.Fatal(err)
		}
	}
}
