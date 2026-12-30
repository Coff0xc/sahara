package bizsim

import (
	"slices"
	"strconv"
)

// Keep the original recipe and its partial-progress keys for existing
// journals. New rules never reinterpret an in-flight pre-upgrade batch.
func serviceDomain(base func(ResourceInfo) Recipe) func(ResourceInfo) Recipe {
	return func(info ResourceInfo) Recipe {
		original := base(info)
		if len(original.Steps) == 0 {
			return original
		}
		p := original
		p.Check = nil
		switch info.ID {
		case "agriculture-produce-grading", "education-enrollment", "finance-insurance-reserves", "healthcare-visit-counts", "retail-basket-analysis":
			svcCensus(&p, info.ID)
		case "internet-api-latency", "internet-page-vitals", "media-stream-quality", "web3-rpc-metrics":
			svcMeasurement(&p, info.ID)
		case "internet-cdn-traffic", "internet-traffic-channels", "media-engagement-stats", "media-subscriber-tiers", "web3-mempool-summary":
			svcDistribution(&p, info.ID)
		case "finance", "finance-reconciliation", "payments-reconciliation", "internet-notification-batch", "retail-sales-summary", "construction-quality-checklist", "construction-survey-points", "gov-inspection-plans", "education-assignment-summary", "research-dataset-versions", "research-publication-review", "internet-product-feed":
			svcDiscrepancies(&p, info.ID)
		case "gov-civic-appointments", "finance-branch-queues", "healthcare-clinic-slots", "education-campus-events", "hospitality-restaurant-seating", "research-lab-capacity", "healthcare-theater-bookings", "agriculture-equipment-bookings", "construction-crane-hours":
			svcReservations(&p, info.ID)
		case "payments-channels", "payments-amounts", "payments-daily", "payments-fees", "payments-routing", "payments-settlement", "finance-clearing-batches", "finance-treasury-balance", "payments-reviews", "finance-audit-sampling":
			svcSettlement(&p, info.ID)
		case "retail-stock-movement", "wms", "retail-pickup-orders", "retail-pos-checkouts", "retail-returns-desk", "agriculture-grain-storage", "agriculture-seed-inventory", "agriculture-traceability-lots":
			svcMerchandise(&p, info.ID)
		default:
			svcResourceRules(&p, info.ID)
		}
		guard, check := p.Guard, p.Check
		if len(p.Steps) > len(original.Steps) || guard != nil {
			p.Guard = func(ctx Context, r Record, step Step) bool {
				if r.FlowVersion == 0 {
					_, ok := original.step(&r, step.Action)
					return ok
				}
				return guard == nil || guard(ctx, r, step)
			}
		}
		p.Check = original.Check
		if check != nil {
			p.Check = func(ctx Context, cur *Record, c Command, next *Record) string {
				if original.Check != nil {
					if reason := original.Check(ctx, cur, c, next); reason != "" {
						return reason
					}
				}
				if next.FlowVersion == 0 {
					return ""
				}
				return check(ctx, cur, c, next)
			}
		}
		return p
	}
}

// Added side paths explicitly identify held states. Queue and terminal
// states are free, and a paused batch holds only its outstanding quantity.
func svcAdd(p *Recipe, holds []string, stages ...serviceStage) {
	for _, s := range holds {
		if !slices.Contains(p.Reserved, s) {
			p.Reserved = append(p.Reserved, s)
		}
	}
	for _, s := range stages {
		if p.States[s.step.To] == "" {
			p.States[s.step.To] = s.title
		}
		p.Steps = append(p.Steps, s.step)
	}
}

// Only for integer fields validated by a Step or derived by a check.
// Unset optional counters start at zero.
func svcN(r *Record, key string) int {
	n, _ := strconv.Atoi(r.Fields[key])
	return n
}
func svcSet(r *Record, key string, n int) { r.Fields[key] = strconv.Itoa(n) }

// Check the local pool separately from the global scene capacity. The
// current row replaces its prior reservation on a transfer.
func svcPool(ctx Context, cur, next *Record, limit int, states []string, keys ...string) string {
	n := next.Quantity - svcN(next, "processed")
	for _, other := range ctx.Records {
		if other.ID == cur.ID || !slices.Contains(states, other.State) {
			continue
		}
		same := true
		for _, key := range keys {
			if other.Fields[key] != next.Fields[key] {
				same = false
				break
			}
		}
		if same {
			n += other.Quantity - svcN(&other, "processed")
		}
	}
	if n > limit {
		return "capacity_exceeded"
	}
	return ""
}
