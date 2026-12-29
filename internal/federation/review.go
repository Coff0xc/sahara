package federation

import (
	"slices"
	"strings"
	"time"
)

// A window is identified by the local calendar date of its opening minute.
// Never subtract 24 elapsed hours to find yesterday in a DST-observing zone.
// A repeated wall hour yields the same ID. Missing wall times never occur.
func (s Site) window(at time.Time) (string, error) {
	if len(s.Maintenance) != 2 || s.Timezone == "" || s.Timezone == "Local" || len(s.Timezone) > 128 {
		return "", ErrInput
	}
	zone, err := time.LoadLocation(s.Timezone)
	if err != nil {
		return "", ErrInput
	}
	for _, v := range s.Maintenance {
		t, err := time.Parse("15:04", v)
		if err != nil || t.Format("15:04") != v {
			return "", ErrInput
		}
	}
	start, end := s.Maintenance[0], s.Maintenance[1]
	if start == end {
		return "", ErrInput
	}
	local := at.In(zone)
	hour := local.Format("15:04")
	if start < end && (hour < start || hour >= end) || start > end && hour >= end && hour < start {
		return "", nil
	}
	year, month, day := local.Date()
	if start > end && hour < end {
		day--
	}
	return time.Date(year, month, day, 0, 0, 0, 0, time.UTC).Format(time.DateOnly), nil
}

func (v ReviewInput) operation(base string, s Site, batch int, at time.Time) (string, string, error) {
	date, err := s.window(at)
	if err != nil || date == "" {
		return date, "", err
	}
	if !s.LastAttempt.IsZero() {
		prior, err := s.window(s.LastAttempt)
		if err != nil {
			return "", "", err
		}
		if !s.LastAttempt.Before(at) || prior == date {
			return date, "", nil
		}
	}
	// Bind regional restrictions but exclude other sites' local metadata.
	// A synthetic receipt must never transfer to a proposed delivery.
	r := v.Local
	r.Sites = nil
	op, err := checksum(struct {
		Domain, Source, Baseline, Date string
		Region                         Region
		Site                           Site
		Batch                          int
	}{"sahara-regional-operation-v1", v.Source, base, date, r, s, batch})
	return date, op, err
}

func (v ReviewInput) gate(baseline string, now time.Time) string {
	b, r := v.Baseline, v.Local
	switch {
	case b.Tenant != r.Tenant || b.Region != r.ID || b.Gateway != r.Gateway:
		return "wrong_destination"
	case b.Protocol != 1 || r.Protocol != 1:
		return "incompatible_protocol"
	case r.Paused:
		return "region_paused"
	case now.Before(b.From) || !now.Before(b.Until) || now.Before(r.From) || !now.Before(r.Until):
		return "outside_authorization"
	case b.Revision == r.Current && baseline == r.Digest:
		return "already_accepted"
	case b.Revision == r.Current:
		return "revision_conflict"
	case b.Revision < r.Current:
		return "stale_revision"
	case b.Revision-1 != r.Current || b.Previous != r.Digest:
		return "missing_predecessor"
	}
	return ""
}

func (v ReviewInput) localGate(s Site, t Target, now time.Time) string {
	switch {
	case s.Site == "" || t.Residency != s.Residency:
		return "site_scope_mismatch"
	case t.Authority != s.Authority || t.Epoch != s.Epoch || !now.Before(s.Lease):
		return "authority_mismatch"
	case t.Expected != s.Current || t.Plan != s.Approved:
		return "site_revision_or_plan_mismatch"
	case s.Delivery == "offline" && !idPattern.MatchString(s.PackageReview):
		return "offline_package_unreviewed"
	case s.LastAttempt.After(now):
		return "clock_inconsistent"
	}
	for _, name := range t.Changes {
		if !slices.Contains(v.Local.Allowed, name) || !slices.Contains(s.Allowed, name) {
			return "change_not_allowed"
		}
	}
	return ""
}

// Review returns only the next eligible batch for human review. There is no
// network I/O, publication, automatic rollback or state update. Callers replay
// the original snapshots with receipts describing actual progress.
func (v ReviewInput) Review(now time.Time) (Report, error) {
	if !v.valid() || now.IsZero() || now.UTC().Year() < 1970 || now.UTC().Year() > 9999 {
		return Report{}, ErrInput
	}
	b, r := v.Baseline, v.Local
	sum, err := checksum(b)
	if err != nil {
		return Report{}, err
	}
	out := Report{Format: "sahara-regional-report-v1", Source: v.Source, AsOf: now.UTC(), Region: r.ID, Current: r.Current, Target: b.Revision, Digest: sum, Decisions: []Decision{}}
	out.InputDigest, err = checksum(v)
	if err != nil {
		return Report{}, err
	}
	stop := func(reason string) (Report, error) {
		out.Status = "blocked"
		out.Blocker = reason
		// A bad late receipt invalidates every earlier preview operation.
		for i := range out.Decisions {
			d := &out.Decisions[i]
			d.Operation = ""
			if d.Status != "verified" {
				d.Status = "paused"
			}
		}
		return out, nil
	}
	if reason := v.gate(sum, now); reason != "" {
		if reason == "already_accepted" {
			out.Status = "already_accepted"
			return out, nil
		}
		return stop(reason)
	}
	sites := make(map[string]Site, len(r.Sites))
	for _, s := range r.Sites {
		sites[s.Site] = s
	}
	targets := slices.Clone(b.Targets)
	slices.SortFunc(targets, func(a, b2 Target) int {
		if a.Site == b2.Site {
			return 0
		}
		if a.Site == b.Representative {
			return -1
		}
		if b2.Site == b.Representative {
			return 1
		}
		return strings.Compare(a.Site, b2.Site)
	})
	selected := map[string]bool{}
	for i, t := range targets {
		s := sites[t.Site]
		if reason := v.localGate(s, t, now); reason != "" {
			return stop(reason)
		}
		if _, err := s.window(now); err != nil {
			return Report{}, err
		}
		selected[s.Site] = true
		batch := 0
		if i > 0 {
			batch = 1 + (i-1)/b.BatchSize
		}
		out.Decisions = append(out.Decisions, Decision{Site: s.Site, Batch: batch, Delivery: s.Delivery, Current: s.Current, Target: t.Desired, Status: "awaiting_prior_batch"})
	}
	n := len(r.Sites) - len(targets)
	out.Untargeted = &n
	receipts := map[string]Receipt{}
	for _, rec := range v.Receipts {
		rec.Issued, rec.Completed = rec.Issued.UTC(), rec.Completed.UTC()
		if !selected[rec.Site] {
			return stop("receipt_outside_targets")
		}
		if old, found := receipts[rec.Site]; found && old != rec {
			return stop("receipt_conflict")
		}
		receipts[rec.Site] = rec
	}
	earliest := b.From
	if earliest.Before(r.From) {
		earliest = r.From
	}
	for begin := 0; begin < len(targets); {
		end := begin + 1
		for end < len(targets) && out.Decisions[end].Batch == out.Decisions[begin].Batch {
			end++
		}
		last := earliest
		outstanding, ready := false, false
		for i := begin; i < end; i++ {
			t := targets[i]
			d := &out.Decisions[i]
			s := sites[t.Site]
			rec, exists := receipts[t.Site]
			if !exists {
				outstanding = true
				d.Window, d.Operation, err = v.operation(sum, s, d.Batch, now)
				if err != nil {
					return Report{}, err
				}
				switch {
				case d.Window == "":
					d.Status = "outside_window"
				case d.Operation == "":
					d.Status = "window_already_used"
				default:
					d.Status = "review"
					ready = true
				}
				continue
			}
			delete(receipts, t.Site)
			if rec.Issued.Before(earliest) || rec.Completed.Before(rec.Issued) || rec.Completed.After(now) {
				return stop("invalid_receipt_time")
			}
			date, operation, err := v.operation(sum, s, d.Batch, rec.Issued)
			if err != nil || operation == "" || rec.Operation != operation {
				return stop("receipt_mismatch")
			}
			if rec.Result == "failed" || rec.Result == "declined" {
				return stop("site_rejected")
			}
			if rec.Result != "verified" || rec.Actual != t.Desired || rec.Plan != t.Plan || !rec.Loaded || !rec.SelfTest || !rec.Business {
				return stop("verification_incomplete")
			}
			d.Window, d.Current, d.Status = date, rec.Actual, "verified"
			if last.Before(rec.Completed) {
				last = rec.Completed
			}
		}
		if outstanding {
			if len(receipts) > 0 {
				return stop("receipt_out_of_order")
			}
			out.Status = "waiting"
			if ready {
				out.Status = "review"
			}
			return out, nil
		}
		earliest = last
		begin = end
	}
	out.Status = "complete"
	return out, nil
}
