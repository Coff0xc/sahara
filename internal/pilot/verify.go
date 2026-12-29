package pilot

import (
	"slices"
	"time"
)

type RoleTotals struct {
	Ready       int `json:"ready"`
	Unavailable int `json:"unavailable"`
	Unknown     int `json:"unknown"`
}
type Daily struct {
	Ready       int    `json:"ready"`
	Unplanned   int    `json:"unplanned_unavailable"`
	Unknown     int    `json:"unknown"`
	Maintenance int    `json:"maintenance_slots"`
	Refused     int64  `json:"observed_refusals_lower_bound"`
	Day         int    `json:"day"`
	Total       int    `json:"due_slots"`
	Captured    int    `json:"captured"`
	Missing     int    `json:"missing"`
	Witnessed   bool   `json:"witnessed"`
	Head        string `json:"day_sha256"`
}

type Report struct {
	Source             string                 `json:"observed_surface"`
	Interval           int                    `json:"slot_seconds"`
	Format             string                 `json:"format"`
	Plan               string                 `json:"plan_sha256"`
	Scope              string                 `json:"scope"`
	Site               string                 `json:"site"`
	Topology           string                 `json:"topology"`
	Candidate          string                 `json:"candidate_sha256"`
	Configuration      string                 `json:"deployment_manifest_sha256"`
	From               int64                  `json:"start_utc"`
	Until              int64                  `json:"end_utc_exclusive"`
	Status             string                 `json:"status"`
	Issues             []string               `json:"issues"`
	Slots              int                    `json:"scheduled_slots"`
	Due                int                    `json:"due_slots"`
	Captured           int                    `json:"captured"`
	Missing            int                    `json:"missing"`
	Maintenance        int                    `json:"maintenance_slots"`
	MaintenanceDown    int                    `json:"maintenance_unavailable"`
	MaintenanceUnknown int                    `json:"maintenance_unknown"`
	Ready              int                    `json:"ready"`
	Unplanned          int                    `json:"unplanned_unavailable"`
	Unknown            int                    `json:"unknown"`
	Budget             Budget                 `json:"budgets"`
	Refused            int64                  `json:"observed_refusals_lower_bound"`
	MissingCounters    int                    `json:"slots_with_unverified_counters"`
	Resets             int                    `json:"counter_discontinuities"`
	IdentityChanges    int                    `json:"identity_changes"`
	PendingPeak        *int64                 `json:"peak_observed_queue"`
	MinimumFree        *int64                 `json:"minimum_observed_free_bytes"`
	FreeUnknown        int                    `json:"disk_unknown_slots"`
	ProbeP95           *int64                 `json:"probe_p95_ms"`
	ProbeP99           *int64                 `json:"probe_p99_ms"`
	ReadyBPS           *int                   `json:"observed_ready_basis_points"`
	Reasons            map[string]int         `json:"diagnostics"`
	Roles              map[string]*RoleTotals `json:"role_observations"`
	Days               []Daily                `json:"days"`
	RuntimeAttested    bool                   `json:"runtime_independently_attested"`
	EventsReconciled   bool                   `json:"events_reconciled"`
	Gaps               []Gap                  `json:"missing_intervals,omitempty"`
	Assessment         *Assessment            `json:"assessment,omitempty"`
}

type Budget struct {
	Down    int   `json:"max_unplanned_slots"`
	Unknown int   `json:"max_unknown_slots"`
	Refused int64 `json:"max_capacity_refusals"`
}

func (r *Report) issue(code string) {
	if !slices.Contains(r.Issues, code) {
		r.Issues = append(r.Issues, code)
	}
}

func (r *Report) role(role, state string) {
	t := r.Roles[role]
	switch state {
	case "ready":
		t.Ready++
	case "unavailable":
		t.Unavailable++
	default:
		t.Unknown++
	}
}

func (o Observation) State() string {
	if o.Limited {
		return "unavailable"
	}
	status := o.Control
	for _, node := range o.Devices {
		for _, role := range []Queue{node.HTTP, node.SSH} {
			if role.State == "unavailable" {
				return "unavailable"
			}
			if role.State == "unknown" && status == "ready" {
				status = "unknown"
			}
		}
	}
	return status
}

type review struct {
	seen      []string
	previous  map[string]Counter
	latencies []int64
}

func (v *review) record(r *Report, p Plan, o Observation, scheduled bool) error {
	status := o.State()
	if scheduled {
		r.Maintenance++
		if status == "unavailable" {
			r.MaintenanceDown++
		} else if status == "unknown" {
			r.MaintenanceUnknown++
		}
	} else {
		switch status {
		case "ready":
			r.Ready++
		case "unavailable":
			r.Unplanned++
		default:
			r.Unknown++
		}
	}
	r.Reasons[o.Reason]++
	if o.Reason == "membership" || o.Reason == "configuration" || o.Reason == "version" || o.Reason == "superseded" {
		r.issue(o.Reason)
	}
	if o.Free == nil {
		r.FreeUnknown++
	} else if r.MinimumFree == nil || *o.Free < *r.MinimumFree {
		r.MinimumFree = o.Free
	}
	r.role("control", o.Control)
	ids := make([]string, 0, len(o.Devices))
	unknown := false
	for _, member := range o.Devices {
		ids = append(ids, member.Identity)
		for _, kind := range []string{"http", "ssh"} {
			q := member.HTTP
			if kind == "ssh" {
				q = member.SSH
			}
			r.role(kind, q.State)
			if q.Pending != nil && (r.PendingPeak == nil || *q.Pending > *r.PendingPeak) {
				r.PendingPeak = q.Pending
			}
			if q.Recovery == nil {
				unknown = true
				continue
			}
			key := member.Identity + "/" + kind
			current := *q.Recovery
			if prev, ok := v.previous[key]; ok {
				if current.SinceUS != prev.SinceUS || current.Refused < prev.Refused {
					r.Resets++
				} else {
					delta := current.Refused - prev.Refused
					if r.Refused > (1<<62)-delta {
						return ErrHistory
					}
					r.Refused += delta
				}
			}
			v.previous[key] = current
		}
	}
	if len(ids) == 0 {
		unknown = true
		for range p.Spec.Nodes {
			r.role("http", "unknown")
			r.role("ssh", "unknown")
		}
	} else if v.seen == nil {
		v.seen = ids
	} else if !slices.Equal(ids, v.seen) {
		r.IdentityChanges++
		v.seen = ids
		for key := range v.previous {
			if !slices.Contains(ids, key[:32]) {
				delete(v.previous, key)
			}
		}
	}
	if unknown {
		r.MissingCounters++
	}
	return nil
}

type ReadDayFiles func(day int) (records, receipt []byte, err error)

// Verify recalculates all counters from signed, time-ordered raw records. No
// editable aggregate, externally supplied wall clock or synthetic result can
// satisfy the field observation gate. Each UTC day is processed separately.
func Verify(p Plan, pin string, approval []byte, read ReadDayFiles) (Report, error) {
	if p.validate() != nil || !hexID(pin, 64) || VerifyWitness(p, pin, Day{}, approval) != nil {
		return Report{}, ErrTrust
	}
	r := Report{Format: "sahara-pilot-report-v1", Plan: pin, Scope: p.Spec.Scope, Site: p.Spec.Site, Topology: p.Spec.Topology,
		Candidate: p.Spec.Candidate, Configuration: p.Spec.Configuration, From: p.Spec.Start, Until: p.End(), Slots: p.SamplesPerDay() * Days,
		Budget: Budget{p.Spec.MaxDown, p.Spec.MaxUnknown, p.Spec.MaxRefused}, Reasons: map[string]int{},
		Roles: map[string]*RoleTotals{"control": {}, "http": {}, "ssh": {}}, Issues: []string{}}
	v := review{previous: map[string]Counter{}}
	r.Interval = p.Spec.Step
	if p.Spec.Objectives != nil {
		r.Assessment = &Assessment{Objectives: *p.Spec.Objectives, Version: p.Version, Schema: p.Schema}
	}
	r.Source = "managed_role_status"
	if p.Spec.Topology == "split" {
		r.Source = "monitor_health_and_heartbeats"
	}
	now := time.Now().Unix()
	for day := 1; day <= Days; day++ {
		raw, seal, err := read(day)
		if err != nil {
			return Report{}, err
		}
		d, err := ReadDay(p, pin, day, raw)
		if err != nil {
			return Report{}, err
		}
		summary := Daily{Day: day, Captured: len(d.Records), Head: d.Head}
		ready, down, unknown, maintenance, refused := r.Ready, r.Unplanned, r.Unknown, r.Maintenance, r.Refused
		if seal != nil {
			witness, err := authenticated[Receipt](seal, p.Reviewer)
			if err != nil || !witness.valid(p, pin, d, now) {
				return Report{}, ErrTrust
			}
			if witness.Metrics != nil {
				r.Assessment.Days = append(r.Assessment.Days, *witness.Metrics)
			}
			summary.Witnessed = true
		} else if now >= p.Spec.Start+int64(day)*DaySeconds {
			r.issue("missing_day_witness")
		}
		cursor := 0
		for slot := (day - 1) * p.SamplesPerDay(); slot < day*p.SamplesPerDay(); slot++ {
			scheduled := false
			for _, w := range p.Spec.Maintenance {
				if slot >= w.First && slot < w.End {
					scheduled = true
					break
				}
			}
			var o Observation
			if cursor < len(d.Records) && d.Records[cursor].Slot == slot {
				o = d.Records[cursor].Probe
				cursor++
				r.Captured++
				v.latencies = append(v.latencies, o.ElapsedMS)
			} else {
				if now < p.Spec.Start+int64((slot+1)*p.Spec.Step) {
					break
				}
				r.Missing++
				start := p.Spec.Start + int64(slot*p.Spec.Step)
				if last := len(r.Gaps) - 1; last >= 0 && r.Gaps[last].Until == start {
					r.Gaps[last].Until += int64(p.Spec.Step)
				} else {
					r.Gaps = append(r.Gaps, Gap{start, start + int64(p.Spec.Step)})
				}
				summary.Missing++
				o = Observation{Control: "unknown", Reason: "missing"}
			}
			summary.Total++
			r.Due++
			if err := v.record(&r, p, o, scheduled); err != nil {
				return Report{}, err
			}
		}
		if cursor != len(d.Records) {
			return Report{}, ErrHistory
		}
		summary.Ready, summary.Unplanned, summary.Unknown = r.Ready-ready, r.Unplanned-down, r.Unknown-unknown
		summary.Maintenance, summary.Refused = r.Maintenance-maintenance, r.Refused-refused
		r.Days = append(r.Days, summary)
	}
	if n := len(v.latencies); n > 0 {
		slices.Sort(v.latencies)
		r.ProbeP95 = &v.latencies[(95*n+99)/100-1]
		r.ProbeP99 = &v.latencies[(99*n+99)/100-1]
	}
	if n := r.Due - r.Maintenance; n > 0 {
		bps := r.Ready * 10000 / n
		r.ReadyBPS = &bps
	}
	if r.Missing > 0 {
		r.issue("missing_slots")
	}
	if r.Resets > 0 {
		r.issue("counter_reset")
	}
	if r.IdentityChanges > 0 {
		r.issue("membership_changed")
	}
	if r.MissingCounters > 0 {
		r.issue("capacity_counter_unverified")
	}
	if r.FreeUnknown > 0 {
		r.issue("storage_unverified")
	}
	if r.Unplanned > p.Spec.MaxDown {
		r.issue("downtime_budget")
	}
	if r.Unknown > p.Spec.MaxUnknown {
		r.issue("unknown_budget")
	}
	if r.Refused > p.Spec.MaxRefused {
		r.issue("refusal_budget")
	}
	if now < p.End() {
		r.issue("window_open")
	}
	r.Status = "observations_within_budget"
	if len(r.Issues) > 0 {
		r.Status = "incomplete"
	}
	if r.Unplanned > p.Spec.MaxDown || r.Unknown > p.Spec.MaxUnknown || r.Refused > p.Spec.MaxRefused || r.Resets > 0 || r.IdentityChanges > 0 {
		r.Status = "failed"
	}
	if p.Spec.Scope != "field" {
		r.Status = "synthetic"
		r.issue("not_field_evidence")
	}
	if r.Assessment != nil {
		r.assess()
	}
	return r, nil
}
