package analytics

import (
	"context"
	"regexp"
	"slices"
	"sort"
	"time"
	_ "time/tzdata"

	"github.com/Coff0xc/sahara/internal/job"
	"github.com/Coff0xc/sahara/internal/restore"
	"github.com/Coff0xc/sahara/internal/siem"
	ledger "github.com/Coff0xc/sahara/internal/store"
	"github.com/google/uuid"
)

const LateSeconds = 300

type Window struct {
	From     time.Time `json:"from"`
	Until    time.Time `json:"until"`
	Timezone string    `json:"timezone"`
	Bucket   string    `json:"bucket"`
	Node     string    `json:"node_id,omitempty"`
	Protocol string    `json:"protocol,omitempty"`
	Task     string    `json:"task_family,omitempty"`
	Evidence string    `json:"evidence,omitempty"`
}

type TelemetryTotals struct {
	Totals
	Timed int64 `json:"observed_time_available"`
	Late  int64 `json:"late"`
	Ahead int64 `json:"observed_after_receipt"`
}

func (t TelemetryTotals) add(b TelemetryTotals) TelemetryTotals {
	return TelemetryTotals{t.Counts.plus(b.Counts).totals(), t.Timed + b.Timed, t.Late + b.Late, t.Ahead + b.Ahead}
}

type Distribution map[string]TelemetryTotals

type Interval struct {
	Start     time.Time       `json:"start"`
	End       time.Time       `json:"end_exclusive"`
	State     string          `json:"state"`
	Totals    TelemetryTotals `json:"totals"`
	Protocols Distribution    `json:"by_protocol"`
}

// SiteSummary can be shared without node inventory, queue state or event IDs.
type SiteSummary struct {
	Version int `json:"schema_version"`
	Window
	ledger.StreamHealth
	Totals    TelemetryTotals `json:"totals"`
	Protocols Distribution    `json:"by_protocol"`
}

type LowRiskGroup struct {
	Node     string `json:"node_id"`
	Protocol string `json:"protocol"`
	Action   string `json:"action"`
	Records  int64  `json:"records"`
	First    int64  `json:"first_sequence"`
	Last     int64  `json:"last_sequence"`
}

type TelemetryReport struct {
	SiteSummary
	Nodes      Distribution     `json:"by_node"`
	Tasks      Distribution     `json:"by_task_family"`
	Exceptions map[string]int64 `json:"by_risk_reason"`
	Series     []Interval       `json:"series"`
	Repeats    []LowRiskGroup   `json:"repeated_low_risk_groups"`
	Omitted    int              `json:"omitted_groups"`
}

var telemetryZone = regexp.MustCompile(`^(UTC|[A-Za-z][A-Za-z0-9_+-]{0,31}(/[A-Za-z0-9_+-]{1,40}){1,3})$`)

func (w Window) intervals() ([]Interval, error) {
	q := ledger.EventSearch{Protocol: w.Protocol, Node: w.Node}
	if !q.ValidTelemetryScope() || !telemetryZone.MatchString(w.Timezone) ||
		!slices.Contains([]string{"", "job", "restore", "ssh_lifecycle", "other"}, w.Task) ||
		!slices.Contains([]string{"", "complete", "gap"}, w.Evidence) ||
		w.From.Year() < 1970 || w.Until.Year() > 2100 || !w.From.Before(w.Until) ||
		(w.Bucket != "hour" && w.Bucket != "day") || w.Until.Sub(w.From) > 91*24*time.Hour ||
		(w.Bucket == "hour" && w.Until.Sub(w.From) > 31*24*time.Hour) {
		return nil, ErrRange
	}
	loc, err := time.LoadLocation(w.Timezone)
	if err != nil {
		return nil, ErrRange
	}
	var bins []Interval
	for start := w.From.In(loc); start.Before(w.Until); {
		next := time.Date(start.Year(), start.Month(), start.Day()+1, 0, 0, 0, 0, loc)
		if w.Bucket == "hour" {
			// Step through repeated local hours in elapsed time, keeping both offsets.
			next = start.Add(time.Hour - time.Duration(start.Minute())*time.Minute - time.Duration(start.Second())*time.Second - time.Duration(start.Nanosecond()))
		}
		if !next.After(start) {
			return nil, ErrRange
		}
		if next.After(w.Until) {
			next = w.Until.In(loc)
		}
		bins = append(bins, Interval{Start: start, End: next, State: "no_observations", Protocols: Distribution{}})
		start = next
	}
	return bins, nil
}

func Telemetry(ctx context.Context, db *ledger.Store, w Window) (TelemetryReport, error) {
	bins, err := w.intervals()
	if err != nil {
		return TelemetryReport{}, err
	}
	out := TelemetryReport{SiteSummary: SiteSummary{Version: 1, Window: w, Protocols: Distribution{}},
		Nodes: Distribution{}, Tasks: Distribution{}, Exceptions: map[string]int64{}, Series: bins, Repeats: []LowRiskGroup{}}
	groups := map[[3]string]LowRiskGroup{}
	out.StreamHealth, err = db.VisitTelemetry(ctx, w.From, w.Until, func(e siem.Event, node string, observed float64) {
		protocol := e.Network.Protocol
		if w.Node != "" && w.Node != node || w.Protocol != "" && w.Protocol != protocol {
			return
		}
		val := TelemetryTotals{Totals: eventCounts(e).totals()}
		family := "other"
		switch {
		case job.Target(e.Event.Action) || e.Event.Action == job.Receipt:
			family = "job"
		case restore.IsTarget(e.Event.Action):
			family = "restore"
		case val.Closures > 0:
			family = "ssh_lifecycle"
		}
		if w.Task != "" && w.Task != family || w.Evidence == "gap" && val.Gaps == 0 || w.Evidence == "complete" && val.Gaps != 0 {
			return
		}
		if observed > 0 {
			val.Timed++
			received := float64(e.Timestamp.UnixNano()) / 1e9
			if received-observed >= LateSeconds {
				val.Late++
			} else if observed > received {
				val.Ahead++
			}
		}
		i := sort.Search(len(bins), func(i int) bool { return bins[i].End.After(e.Timestamp) })
		if i == len(bins) {
			i--
		} // SQLite REAL rounds to the nearest representable epoch.
		bin := &bins[i]
		bin.State = "observed"
		bin.Totals = bin.Totals.add(val)
		bin.Protocols[protocol] = bin.Protocols[protocol].add(val)
		out.Protocols[protocol] = out.Protocols[protocol].add(val)
		out.Nodes[node] = out.Nodes[node].add(val)
		out.Totals = out.Totals.add(val)
		out.Tasks[family] = out.Tasks[family].add(val)
		if risk := e.Sahara.Risk; risk != nil {
			out.Exceptions[risk.Reason]++
		}
		if val.Low == 1 {
			key := [3]string{node, protocol, e.Event.Action}
			group := groups[key]
			if group.Records == 0 {
				group = LowRiskGroup{Node: node, Protocol: protocol, Action: e.Event.Action, First: e.Event.Sequence}
			}
			group.Records++
			group.First = min(group.First, e.Event.Sequence)
			group.Last = max(group.Last, e.Event.Sequence)
			groups[key] = group
		}
	})
	if err != nil {
		return TelemetryReport{}, err
	}
	for _, g := range groups {
		if g.Records > 1 {
			out.Repeats = append(out.Repeats, g)
		}
	}
	sort.Slice(out.Repeats, func(i, j int) bool {
		a, b := out.Repeats[i], out.Repeats[j]
		if a.Records == b.Records {
			return a.First < b.First
		}
		return a.Records > b.Records
	})
	if len(out.Repeats) > 100 {
		out.Omitted = len(out.Repeats) - 100
		out.Repeats = out.Repeats[:100]
	}
	return out, nil
}

type SiteRollup struct {
	Window
	Scope     string                     `json:"scope"`
	Totals    TelemetryTotals            `json:"totals"`
	Protocols Distribution               `json:"by_protocol"`
	Sites     map[string]TelemetryTotals `json:"by_site"`
	Missing   int64                      `json:"unavailable_sequences"`
}

func (s SiteSummary) valid() bool {
	id, err := uuid.Parse(s.Site)
	if err != nil || id == uuid.Nil || id.String() != s.Site || s.Version != 1 || s.High < 0 || s.High > 1<<52 ||
		s.Retained < 0 || s.Retained > s.High || s.Missing != s.High-s.Retained || s.Pruned < 0 || s.Pruned > 1<<52 ||
		s.Archived < 0 || s.Archived > s.Pruned || s.Protocols == nil {
		return false
	}
	var sum TelemetryTotals
	for p, v := range s.Protocols {
		if !slices.Contains(protocols, p) || (s.Protocol != "" && s.Protocol != p) ||
			!v.Counts.valid() || v.Totals != v.Counts.totals() ||
			v.Timed < 0 || v.Timed > v.Closures || (p != "ssh" && v.Closures != 0) ||
			v.Late < 0 || v.Ahead < 0 || v.Ahead > v.Timed || v.Late > v.Timed-v.Ahead ||
			v.Unassessed > v.Gaps || v.Gaps > v.Unassessed+v.NoCapture {
			return false
		}
		sum = sum.add(v)
	}
	return sum == s.Totals && sum.Records <= s.Retained &&
		(s.Evidence != "gap" || sum.Gaps == sum.Records) && (s.Evidence != "complete" || sum.Gaps == 0)
}

// AggregateSites checks arithmetic, window identity and stream uniqueness.
// Provenance and independence of restored ledgers require operator review.
func AggregateSites(sites []SiteSummary) (SiteRollup, error) {
	if len(sites) < 2 || len(sites) > 32 {
		return SiteRollup{}, ErrRange
	}
	w := sites[0].Window
	if _, err := w.intervals(); err != nil {
		return SiteRollup{}, err
	}
	out := SiteRollup{Window: w, Scope: "operator_supplied_streams_unverified", Sites: map[string]TelemetryTotals{}, Protocols: Distribution{}}
	for _, site := range sites {
		if _, dup := out.Sites[site.Site]; dup || !site.valid() || !w.From.Equal(site.From) || !w.Until.Equal(site.Until) ||
			w.Timezone != site.Timezone || w.Bucket != site.Bucket || w.Protocol != site.Protocol || w.Node != site.Node || w.Task != site.Task || w.Evidence != site.Evidence || site.Missing > (1<<53)-1-out.Missing {
			return SiteRollup{}, ErrRange
		}
		out.Sites[site.Site] = site.Totals
		out.Totals = out.Totals.add(site.Totals)
		out.Missing += site.Missing
		for p, v := range site.Protocols {
			out.Protocols[p] = out.Protocols[p].add(v)
		}
	}
	return out, nil
}
