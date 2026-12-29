package federation

import (
	"math/bits"
	"slices"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/enterprise"
)

// Nil means no current measurements. An explicitly measured zero is distinct.
type OverviewCounts struct {
	Current  int    `json:"current"`
	Missing  int    `json:"missing"`
	Stale    int    `json:"stale"`
	Conflict int    `json:"conflict"`
	Requests *int64 `json:"requests"`
	Rejected *int64 `json:"rejected"`
}

type SiteReading struct {
	Heartbeat  time.Time `json:"heartbeat"`
	Actual     int       `json:"actual_revision"`
	Target     int       `json:"target_revision"`
	Registered int       `json:"registered"`
	Healthy    int       `json:"healthy"`
	QueueAge   *int64    `json:"queue_age_seconds"`
	Requests   int64     `json:"requests"`
	Rejected   int64     `json:"rejected"`
}

type SiteView struct {
	Site   string `json:"site_id"`
	Status string `json:"status"`
	*SiteReading
}

type RegionView struct {
	Region string         `json:"region_id"`
	Totals OverviewCounts `json:"totals"`
	Sites  []SiteView     `json:"sites,omitempty"`
}

type Overview struct {
	Tenant  string         `json:"tenant_id"`
	Level   string         `json:"level"`
	From    time.Time      `json:"from"`
	Until   time.Time      `json:"until"`
	Worst   string         `json:"worst_region,omitempty"`
	Totals  OverviewCounts `json:"totals"`
	Regions []RegionView   `json:"regions"`
}

func (c *OverviewCounts) add(r SummaryRow) error {
	if r.Status != "current" && r.Data != nil {
		return ErrSummary
	}
	switch r.Status {
	case "missing":
		c.Missing++
	case "stale":
		c.Stale++
	case "conflict":
		c.Conflict++
	case "current":
		d := r.Data
		if d == nil || d.Binding != r.Binding || d.Rejected < 0 || d.Requests < d.Rejected {
			return ErrSummary
		}
		if c.Requests == nil {
			c.Requests = new(int64)
			c.Rejected = new(int64)
		}
		// The browser must receive exact integers, not rounded counts.
		if d.Requests > (1<<53)-1-*c.Requests {
			return ErrSummary
		}
		*c.Requests += d.Requests
		*c.Rejected += d.Rejected
		c.Current++
	default:
		return ErrSummary
	}
	return nil
}

// Compare fractions as full integer products without rounding error.
func worse(a, b OverviewCounts) bool {
	if a.Requests == nil || *a.Requests == 0 {
		return false
	}
	if b.Requests == nil || *b.Requests == 0 {
		return true
	}
	ah, al := bits.Mul64(uint64(*a.Rejected), uint64(*b.Requests))
	bh, bl := bits.Mul64(uint64(*b.Rejected), uint64(*a.Requests))
	return ah > bh || ah == bh && al > bl
}

// OverviewFor projects only the signed review prepared by ReviewSummaries.
// Home and level come from the authenticated policy, not the reporting files.
func OverviewFor(review SummaryReview, home enterprise.Binding, level string) (Overview, error) {
	if p, err := enterprise.ParseBinding(home.Key()); err != nil || p != home || review.Tenant != home.Tenant || !slices.Contains([]string{"site", "region", "headquarters"}, level) {
		return Overview{}, enterprise.ErrScope
	}
	out := Overview{Tenant: home.Tenant, Level: level, From: review.From, Until: review.Until, Regions: []RegionView{}}
	regions := map[string]*RegionView{}
	seen := map[string]bool{}
	for _, r := range review.Sites {
		if r.Tenant != home.Tenant || seen[r.Site] {
			return Overview{}, ErrSummary
		}
		seen[r.Site] = true
		if level == "site" && r.Binding != home || level == "region" && r.Region != home.Region {
			continue
		}
		region := regions[r.Region]
		if region == nil {
			region = &RegionView{Region: r.Region}
			regions[r.Region] = region
		}
		if region.Totals.add(r) != nil || out.Totals.add(r) != nil {
			return Overview{}, ErrSummary
		}
		if level == "headquarters" {
			continue
		}
		site := SiteView{Site: r.Site, Status: r.Status}
		if d := r.Data; d != nil {
			site.SiteReading = &SiteReading{Heartbeat: d.Heartbeat, Actual: d.ActualRevision, Target: d.TargetRevision, Registered: d.Registered, Healthy: d.Healthy, QueueAge: d.QueueAgeSeconds, Requests: d.Requests, Rejected: d.Rejected}
		}
		region.Sites = append(region.Sites, site)
	}
	if len(regions) == 0 {
		return Overview{}, enterprise.ErrScope
	}
	for _, region := range regions {
		slices.SortFunc(region.Sites, func(a, b SiteView) int { return strings.Compare(a.Site, b.Site) })
		out.Regions = append(out.Regions, *region)
	}
	slices.SortFunc(out.Regions, func(a, b RegionView) int { return strings.Compare(a.Region, b.Region) })
	var worst OverviewCounts
	for _, region := range out.Regions {
		if worse(region.Totals, worst) {
			out.Worst = region.Region
			worst = region.Totals
		}
	}
	return out, nil
}
