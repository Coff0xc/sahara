package quarantine

import "time"

func matches(item Sample, q Request, now time.Time) bool {
	if q.EventID != "" && item.EventID != q.EventID || q.SHA256 != "" && item.SHA256 != q.SHA256 {
		return false
	}
	switch q.Filter {
	case "retained":
		return !item.Expired
	case "pending":
		return item.Review == "pending"
	case "held":
		return item.Hold
	case "due":
		return !item.Expired && !item.Due.After(now)
	case "eligible":
		return item.Eligible
	case "expired":
		return item.Expired
	default:
		return q.Filter == "all"
	}
}

func (l *ledger) report(q Request, now time.Time) (Report, error) {
	r := Report{Format: format, Action: q.Action, Vault: l.vault, Head: l.head, CheckedAt: now,
		LedgerEntries: l.sequence, Capacity: l.capacity, Retention: l.retention, Retained: len(l.live),
		RetainedBytes: l.used, Held: l.held, Pending: l.pending, Expired: len(l.items) - len(l.live),
		BodiesVerified: len(l.live)}
	r.RemainingSlots = MaxSamples - len(l.items)
	r.FreeChanges = MaxChanges - l.sequence - len(l.live) - l.held - l.pending
	if q.Action == "list" {
		if !q.AsOf.IsZero() {
			if q.AsOf.Before(l.last) || q.AsOf.After(now) {
				return Report{}, ErrTime
			}
			now = q.AsOf.UTC()
		}
		r.AsOf = &now
	}
	if q.ID != "" {
		item := l.items[q.ID]
		if item == nil {
			return Report{}, ErrState
		}
		snap := item.snapshot(now)
		r.Sample = &snap
		if q.Action == "show" {
			r.History = item.changes
		}
	}
	for i := len(l.order) - 1; i >= 0; i-- {
		item := l.order[i].snapshot(now)
		if !item.Expired {
			switch item.Review {
			case "pending":
				r.OldestPending = &item.Imported
			case "benign":
				r.Benign++
			case "suspicious":
				r.Suspicious++
			case "inconclusive":
				r.Inconclusive++
			}
			if !item.Due.After(now) {
				r.Due++
				if !item.Eligible {
					r.Blocked++
				}
			} else if r.NextDue == nil || item.Due.Before(*r.NextDue) {
				r.NextDue = &item.Due
			}
		}
		if item.Eligible {
			r.Eligible++
		}
		if q.Action == "list" && matches(item, q, now) {
			r.Matches++
			if r.Matches > q.Offset && len(r.Items) < q.Limit {
				r.Items = append(r.Items, item)
			}
		}
	}
	if r.Matches < q.Offset {
		return Report{}, ErrRequest
	}
	if r.Matches > q.Offset+q.Limit {
		r.NextOffset = q.Offset + q.Limit
	}
	return r, nil
}
