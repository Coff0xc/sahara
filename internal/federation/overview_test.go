package federation

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/enterprise"
)

func overviewSample() SummaryReview {
	view := SummaryReview{Tenant: "one"}
	for _, x := range []struct {
		region, site, state string
		total, reject       int64
	}{
		{"asia", "workshop", "current", 1000, 20}, {"asia", "hub", "current", 10, 2}, {"europe", "london", "current", 3, 2},
		{"europe", "paris", "stale", 0, 0}, {"america", "north", "missing", 0, 0}, {"america", "south", "conflict", 0, 0},
	} {
		b := enterprise.Binding{Tenant: view.Tenant, Region: x.region, Site: x.site, Residency: x.region}
		row := SummaryRow{Binding: b, Status: x.state}
		if x.state == "current" {
			row.Data = &Summary{Binding: b, Requests: x.total, Rejected: x.reject, Stream: "private-marker"}
		}
		view.Sites = append(view.Sites, row)
	}
	return view
}

func TestRegionalOverviewScopes(t *testing.T) {
	r := overviewSample()
	b := r.Sites[0].Binding
	v, err := OverviewFor(r, b, "headquarters")
	if err != nil || len(v.Regions) != 3 || v.Worst != "europe" || *v.Totals.Requests != 1013 || *v.Totals.Rejected != 24 || v.Totals.Missing != 1 || v.Totals.Conflict != 1 || v.Totals.Stale != 1 || v.Regions[0].Totals.Requests != nil {
		t.Fatal(v, err)
	}
	raw, _ := json.Marshal(v)
	for _, value := range []string{"site_id", "workshop", "private-marker", "site_stream", "heartbeat", "london"} {
		if strings.Contains(string(raw), value) {
			t.Fatal(value)
		}
	}
	v, err = OverviewFor(r, b, "region")
	if err != nil || len(v.Regions) != 1 || v.Regions[0].Region != "asia" || len(v.Regions[0].Sites) != 2 || *v.Totals.Requests != 1010 || *v.Totals.Rejected != 22 {
		t.Fatal(v, err)
	}
	v, err = OverviewFor(r, b, "site")
	if err != nil || len(v.Regions[0].Sites) != 1 || v.Regions[0].Sites[0].Site != "workshop" || *v.Totals.Requests != 1000 {
		t.Fatal(v, err)
	}
	r.Sites[0].Data.Requests = 0
	r.Sites[0].Data.Rejected = 0
	v, err = OverviewFor(r, b, "site")
	if err != nil || v.Worst != "" || v.Totals.Requests == nil || *v.Totals.Requests != 0 {
		t.Fatal(v, err)
	}
	r.Sites[0].Data.Requests = 1 << 53
	if _, err = OverviewFor(r, b, "site"); err == nil {
		t.Fatal("unsafe total")
	}
	b.Tenant = "other"
	if _, err = OverviewFor(r, b, "headquarters"); err != enterprise.ErrScope {
		t.Fatal(err)
	}
}

func BenchmarkRegionalOverview(b *testing.B) {
	r := overviewSample()
	for b.Loop() {
		if _, err := OverviewFor(r, r.Sites[0].Binding, "headquarters"); err != nil {
			b.Fatal(err)
		}
	}
}
