package app

import (
	"context"
	"slices"
	"time"
)

type historyReport struct {
	Format    string          `json:"format"`
	Generated time.Time       `json:"generated_at"`
	Started   time.Time       `json:"history_start"`
	End       time.Time       `json:"history_end_exclusive"`
	Every     int64           `json:"interval_seconds"`
	Slots     int             `json:"planned_slots"`
	First     int             `json:"first_slot"`
	Last      int             `json:"last_slot"`
	Due       int             `json:"open_unsampled_slot,omitempty"`
	Recorded  int             `json:"recorded_slots"`
	Missing   []int           `json:"missing_slots"`
	Closed    bool            `json:"plan_closed"`
	Review    bool            `json:"needs_review"`
	Sites     []historySeries `json:"sites"`
}
type historySeries struct {
	Alias           string         `json:"alias"`
	OK              int            `json:"ok"`
	Warning         int            `json:"warning"`
	Critical        int            `json:"critical"`
	Unknown         int            `json:"unknown"`
	Recovered       int            `json:"observed_returns_to_ok"`
	StorageRestored int            `json:"observed_storage_ready_again"`
	Points          []historyPoint `json:"observations"`
}
type historyPoint struct {
	Slot       int             `json:"slot"`
	Scheduled  int64           `json:"interval_start"`
	Sampled    int64           `json:"sample_start,omitempty"`
	ElapsedMS  *int64          `json:"elapsed_ms"`
	Status     string          `json:"status"`
	Issues     []string        `json:"issues"`
	Version    string          `json:"control_version,omitempty"`
	Schema     int             `json:"schema,omitempty"`
	Snapshot   *observedCenter `json:"snapshot"`
	Transition string          `json:"transition"`
	Limits     []string        `json:"limits"`
	Change     *historyDelta   `json:"change"`
}
type historyDelta struct {
	Primary  *int64   `json:"primary_free_bytes"`
	Replica  *int64   `json:"replica_free_bytes"`
	Ordinary *int64   `json:"ordinary_retained"`
	Agent    *int64   `json:"agent_retained"`
	SSH      *int64   `json:"ssh_lifecycle_retained"`
	Dead     *int64   `json:"dead_letters"`
	Pending  *int64   `json:"pending"`
	Full     *int64   `json:"full_lanes"`
	Offline  *int64   `json:"offline_nodes"`
	Paused   *int64   `json:"paused_nodes"`
	Storage  string   `json:"storage"`
	Appeared []string `json:"new_issues"`
	Cleared  []string `json:"issues_no_longer_observed"`
}

func readingChange(a, b *int64) *int64 {
	if a == nil || b == nil {
		return nil
	}
	value := *b - *a
	return &value
}
func quotaChange(a, b siteQuota) *int64 {
	if a.Limit != b.Limit {
		return nil
	}
	return readingChange(&a.Used, &b.Used)
}
func historyDifference(a, b []string) []string {
	result := []string{}
	for _, v := range a {
		if !slices.Contains(b, v) {
			result = append(result, v)
		}
	}
	return result
}

// Compare only adjacent slots in the selected window. A successful response
// after an unknown interval does not demonstrate when or how service resumed.
func (p *historyPoint) compare(a, b *historyReading) {
	if b == nil {
		p.Transition = "missing"
		return
	}
	p.Status, p.Issues, p.Snapshot = b.Site.Status, b.Site.Issues, b.Site.Snapshot
	p.ElapsedMS = &b.Site.ElapsedMS
	p.Version, p.Schema = b.Version, b.Schema
	if p.Snapshot == nil || p.Status == "unknown" {
		p.Transition = "unverified"
		return
	}
	if b.Version == "" {
		p.Transition = "version_unknown"
		return
	}
	if a == nil {
		return
	}
	if a.Site.Snapshot == nil || a.Site.Status == "unknown" {
		p.Transition = "after_unknown"
		return
	}
	if a.Version == "" {
		p.Transition = "version_unknown"
		return
	}
	if a.Version != b.Version || a.Schema != b.Schema {
		p.Transition = "version_changed"
		return
	}
	left, right := a.Site.Snapshot, b.Site.Snapshot
	if right.Checked <= left.Checked {
		p.Transition = "clock_unconfirmed"
		return
	}
	d := &historyDelta{
		Primary: readingChange(left.PrimaryFree, right.PrimaryFree), Storage: "unchanged",
		Appeared: historyDifference(b.Site.Issues, a.Site.Issues), Cleared: historyDifference(a.Site.Issues, b.Site.Issues),
	}
	p.Change = d
	if left.Minimum != right.Minimum || left.Replica != right.Replica {
		p.Limits = append(p.Limits, "storage_policy_changed")
		d.Storage = "not_comparable"
	} else {
		d.Replica = readingChange(left.ReplicaFree, right.ReplicaFree)
		if !left.Ready && right.Ready {
			d.Storage = "ready_again"
		}
		if left.Ready && !right.Ready {
			d.Storage = "no_longer_ready"
		}
	}
	x, y := left.Readings, right.Readings
	if x == nil || y == nil {
		p.Limits = append(p.Limits, "query_failed")
	} else {
		d.Ordinary, d.Agent, d.SSH = quotaChange(x.Ordinary, y.Ordinary), quotaChange(x.Agent, y.Agent), quotaChange(x.SSH, y.SSH)
		if d.Ordinary == nil || d.Agent == nil || d.SSH == nil {
			p.Limits = append(p.Limits, "quota_changed")
		}
		d.Dead = readingChange(&x.Dead, &y.Dead)
		switch {
		case a.Membership == "" || b.Membership == "":
			p.Limits = append(p.Limits, "queue_unconfirmed")
		case a.Membership != b.Membership:
			p.Limits = append(p.Limits, "collectors_changed")
		default:
			d.Offline, d.Paused = readingChange(&x.Offline, &y.Offline), readingChange(&x.Paused, &y.Paused)
			if b.Oldest <= a.Newest {
				p.Limits = append(p.Limits, "heartbeat_overlap")
			} else {
				d.Pending, d.Full = readingChange(x.Pending, y.Pending), readingChange(x.Full, y.Full)
			}
		}
	}
	switch {
	case len(p.Limits) > 0:
		// A drop in visibility must not look like an issue was cleared.
		d.Cleared = []string{}
		p.Transition = "limited"
	case p.Status == "ok" && a.Site.Status != "ok":
		p.Transition = "observed_clear"
	case p.Status == "ok":
		p.Transition = "steady_ok"
	case a.Site.Status == "ok":
		p.Transition = "new_issue"
	case a.Site.Status == "critical" && p.Status == "warning":
		p.Transition = "improved"
	case a.Site.Status == "warning" && p.Status == "critical":
		p.Transition = "worsened"
	default:
		p.Transition = "ongoing"
	}
}

func (o historyOptions) report(ctx context.Context, now time.Time) (historyReport, error) {
	l, err := o.open(ctx, now, false)
	if err != nil {
		return historyReport{}, err
	}
	defer l.close()
	p := l.plan
	current := p.slot(now.Unix())
	r := historyReport{
		Format: "sahara-sites-history-report-v1", Generated: now.UTC().Truncate(time.Second),
		Started: time.Unix(p.Created, 0).UTC(), End: time.Unix(p.start(p.Slots+1), 0).UTC(),
		Every: p.Every, Slots: p.Slots, Closed: current > p.Slots,
		Missing: []int{}, Sites: make([]historySeries, len(p.Sites)),
	}
	r.Last = min(current, p.Slots)
	if !r.Closed && l.entries[current] == nil {
		r.Due = current
		r.Last--
	}
	if o.through > r.Last {
		return historyReport{}, errHistoryUsage
	}
	if o.through > 0 {
		r.Last = o.through
	}
	if r.Last > 0 {
		r.First = max(1, r.Last-o.last+1)
	}
	r.Review = r.Last-r.First < 1
	for i, t := range p.Sites {
		r.Sites[i] = historySeries{Alias: t.Alias, Points: []historyPoint{}}
	}
	for slot := r.First; slot > 0 && slot <= r.Last; slot++ {
		if err := ctx.Err(); err != nil {
			return historyReport{}, err
		}
		entry := l.entries[slot]
		if entry == nil {
			r.Missing = append(r.Missing, slot)
		} else {
			r.Recorded++
		}
		for i := range p.Sites {
			trend := &r.Sites[i]
			point := historyPoint{Slot: slot, Scheduled: p.start(slot), Status: "missing", Issues: []string{}, Limits: []string{}, Transition: "baseline"}
			var left, right *historyReading
			if slot > r.First {
				if previous := l.entries[slot-1]; previous != nil {
					left = &previous.Sites[i]
				} else {
					point.Transition = "after_gap"
				}
			}
			if entry != nil {
				point.Sampled = entry.Started
				right = &entry.Sites[i]
			}
			point.compare(left, right)
			switch point.Status {
			case "ok":
				trend.OK++
			case "warning":
				trend.Warning++
			case "critical":
				trend.Critical++
			case "unknown":
				trend.Unknown++
			}
			if point.Transition == "observed_clear" {
				trend.Recovered++
			}
			if point.Change != nil && point.Change.Storage == "ready_again" {
				trend.StorageRestored++
			}
			if point.Status != "ok" || point.Transition != "steady_ok" && point.Transition != "baseline" {
				r.Review = true
			}
			trend.Points = append(trend.Points, point)
		}
	}
	if !l.unchanged(ctx) {
		return historyReport{}, errHistoryInput
	}
	return r, nil
}
