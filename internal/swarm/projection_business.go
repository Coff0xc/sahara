package swarm

// A single storefront funnel. Each checkout represents one basket of three
// items. A-12 is just one SKU and is capped by the received lot.
func (f projectionFrame) commerce(id string) projectionValues {
	sessions := 8600 + f.arrivals*20
	direct, search := sessions*49/100, sessions*35/100
	sales := 324 + f.done*3/4
	pickup := sales / 5
	ready := pickup - pickup*4/5
	sold := 47 + f.progress(137, 18)
	requests := sessions * 5
	hit := 94 - f.pressure/10
	documents := 31640 + f.done/8
	views := 4800 + f.arrivals*3
	switch id {
	case "internet-traffic-channels":
		return projectionValues{"sessions": sessions, "sources.direct": direct, "sources.search": search, "sources.referral": sessions - direct - search}
	case "internet-cdn-traffic":
		return projectionValues{"traffic.requests": requests, "traffic.cache_hits": requests * int64(hit) / 100, "hit_ratio": float64(hit) / 100}
	case "internet-search-index":
		return projectionValues{"documents": documents}
	case "internet-product-feed":
		return projectionValues{"exported": documents, "rejected": 18 + f.arrivals/500}
	case "internet-api-latency":
		return projectionValues{"duration_ms.p50": 5 + f.load/10, "duration_ms.p95": 15 + f.load/5 + f.pressure, "duration_ms.p99": 30 + f.load/4 + 2*f.pressure}
	case "internet-page-vitals":
		return projectionValues{"vitals.lcp_ms": 1080 + 5*f.load + 8*f.pressure, "vitals.inp_ms": 90 + f.load + f.pressure}
	case "internet-ad-inventory":
		return projectionValues{"impressions": 6 * sessions, "clicks": sessions * 9 / 100}
	case "internet-notification-batch":
		return projectionValues{"sent": 587 + f.progress(10, 20), "pending": 10 - f.progress(10, 20)}
	case "internet-content-review":
		return projectionValues{"counts.approved": 21 + f.progress(7, 60), "counts.waiting": 7 - f.progress(7, 60)}
	case "retail-pos-checkouts":
		return projectionValues{"receipts": sales, "active_lanes": min(8, 1+(f.load+f.pressure)/12)}
	case "retail-sales-summary":
		return projectionValues{"receipts": sales, "amount_cny": sales * 75}
	case "retail-basket-analysis":
		return projectionValues{"baskets": sales, "items": 3 * sales}
	case "retail-stock-movement":
		return projectionValues{"sold": sold, "closing": 184 - sold}
	case "retail-pickup-orders":
		return projectionValues{"prepared": pickup, "collected": pickup - ready, "ready": ready}
	case "retail-returns-desk":
		return projectionValues{"cases": sales / 12, "approvals.accepted": sales/12 - 6, "approvals.pending": 6}
	case "retail-loyalty-program":
		return projectionValues{"points.issued": sales * 25, "points.redeemed": sales * 15}
	case "retail-coupon-campaign":
		return projectionValues{"coupons.redeemed": 820 + f.progress(1280, 5)}
	case "media-stream-quality":
		return projectionValues{"views": views, "startup_ms.p95": 750 + 4*f.load + 9*f.pressure, "buffering_pct": float64(5+f.pressure) / 10}
	case "media-engagement-stats":
		return projectionValues{"reactions.likes": views * 9 / 100, "reactions.saves": views * 15 / 1000, "comments": views / 95}
	case "media-subscriber-tiers":
		return projectionValues{"total": 18000 + views/100, "tiers.standard": 14000 + views/100 - views/400, "tiers.plus": 4000 + views/400}
	case "media-ad-breaks":
		return projectionValues{"sold_seconds": 860 + f.progress(580, 20)}
	case "media-editorial-calendar":
		return projectionValues{"articles.ready": 23 + f.progress(11, 150)}
	}
	return nil
}

// CB-7 is posted in statements of 100 lines, evenly routed over four
// partitions. Outstanding statements remain in review until completion.
func (f projectionFrame) settlement(id string) projectionValues {
	statements := 28 + f.intake(72, 100)
	lines := 100 * statements
	digital := lines * 65 / 100
	online := digital * (160 + f.seed/4)
	counter := (lines - digital) * 170
	gross := online + counter
	fee := gross / 500
	posted := 2798 + 100*f.progress(72, 100)
	pending := lines - posted
	sample := lines / 20
	claims := 73 + f.arrivals/20
	closed := 52 + f.done/20
	inflow, outflow := 77500+f.arrivals*150, 52800+f.done*110
	height := 82010 + f.done/8
	switch id {
	case "finance-clearing-batches":
		return projectionValues{"lines": lines, "amounts.debit": gross, "amounts.credit": gross}
	case "finance-reconciliation":
		return projectionValues{"total": lines, "matched": posted, "pending_review": pending}
	case "finance-audit-sampling":
		return projectionValues{"population": lines, "sample": sample}
	case "payments-channels":
		return projectionValues{"digital": digital, "counter": lines - digital}
	case "payments-amounts":
		return projectionValues{"digital_cny": online, "counter_cny": counter}
	case "payments-reconciliation":
		return projectionValues{"delayed_entries": pending - 1}
	case "payments-settlement":
		return projectionValues{"posted": posted, "awaiting_post": pending}
	case "payments-routing":
		return projectionValues{"rows_per_partition": lines / 4}
	case "payments-fees":
		return projectionValues{"gross_cny": gross, "fee_cny": fee, "net_cny": gross - fee}
	case "payments-daily":
		return projectionValues{"first_half": lines * 55 / 100, "second_half": lines * 45 / 100}
	case "payments-reviews":
		return projectionValues{"reviewed": sample, "cleared": sample - 1}
	case "payments-statements":
		return projectionValues{"statements": statements}
	case "payments-receipts":
		return projectionValues{"receipts_sent": posted - 2}
	case "payments-refunds":
		return projectionValues{"settled_refunds": 135 + f.progress(3, 160)}
	case "payments-disputes":
		return projectionValues{"resolved": 21 + f.progress(3, 250), "open": 3 - f.progress(3, 250)}
	case "finance-branch-queues":
		return projectionValues{"visitors.waiting": f.Backlog, "visitors.served": 210 + f.done}
	case "finance-insurance-reserves":
		return projectionValues{"claims": claims, "reserved": (claims - closed) * 13500}
	case "finance-claims-review":
		return projectionValues{"claims": claims, "stages.open": claims - closed, "stages.closed": closed}
	case "finance-treasury-balance":
		return projectionValues{"balances.closing": 550000 + inflow - outflow, "inflow": inflow, "outflow": outflow}
	case "web3-chain-head":
		return projectionValues{"height": height, "finalized": height - 2}
	case "web3-block-index":
		return projectionValues{"indexed_height": height - 2}
	case "web3-bridge-checkpoints":
		return projectionValues{"last_finalized": height - 2, "packets.confirmed": 352 + f.done/25, "packets.pending": f.Backlog}
	case "web3-rpc-metrics":
		return projectionValues{"requests": 4200 + f.arrivals*12, "errors": 12 + f.arrivals/200, "p95_ms": 22 + f.load/3 + f.pressure}
	case "web3-mempool-summary":
		return projectionValues{"transactions.pending": f.Backlog, "transactions.queued": f.Demand}
	case "web3-nft-collections":
		return projectionValues{"issued": 248 + f.progress(112, 32)}
	}
	return nil
}

func (f projectionFrame) services(id string) projectionValues {
	// Outpatient slots include no-shows; overflow stays on the wait list.
	requests := 213 + f.intake(160, 4)
	scheduled := min(240, requests)
	attended := min(scheduled, 191+f.progress(49, 5))
	visits := attended - attended/25
	beds := 36 + f.load/4
	students := 2450 + f.intake(670, 6)
	partTime := students * 13 / 100
	submitted := 32 + f.intake(14, 20)
	permits := 284 + f.arrivals/10
	approved := 241 + f.done/10
	// HT-6 has 92 continuing stays, 82 sellable rooms for new arrivals
	// and six out for maintenance. Reservations include existing stays.
	bookings := 52 + f.intake(72, 12)
	expected := min(82, bookings)
	arrived := min(expected, 37+f.progress(45, 15))
	occupied := 92 + arrived
	switch id {
	case "healthcare-clinic-slots":
		return projectionValues{"scheduled": scheduled, "waiting_list": requests - scheduled}
	case "healthcare-visit-counts":
		return projectionValues{"visits.completed": visits, "visits.scheduled": scheduled, "no_shows": attended / 25}
	case "healthcare-bed-availability":
		return projectionValues{"beds.occupied": beds, "beds.free": 68 - beds}
	case "healthcare-lab-turnaround":
		return projectionValues{"specimens": visits, "turnaround_min.p50": 30 + f.load/4, "turnaround_min.p95": 64 + f.load/3 + f.pressure}
	case "healthcare-imaging-queue":
		return projectionValues{"queue": 8 + f.Backlog/10, "completed": visits / 8, "average_wait_min": 12 + f.pressure}
	case "healthcare-equipment-cycles":
		return projectionValues{"cycles": 345 + visits/8 - 23}
	case "healthcare-theater-bookings":
		return projectionValues{"booked_hours": 37 + f.intake(11, 80)}
	case "healthcare-referral-network":
		return projectionValues{"referrals.sent": visits / 5, "referrals.received": visits / 9}
	case "healthcare-facility-workorders":
		return projectionValues{"workorders.open": 12 + f.Backlog/10, "workorders.closed": 37 + f.done/10}
	case "education-enrollment":
		return projectionValues{"total": students, "students.full_time": students - partTime, "students.part_time": partTime}
	case "education-library-loans":
		return projectionValues{"borrowed": students / 2, "returned_today": 72 + f.progress(500, 10)}
	case "education-assignment-summary":
		return projectionValues{"submitted": submitted, "reviewed": min(submitted, 30+f.progress(16, 25))}
	case "education-scholarship-funds":
		return projectionValues{"paid_cny": 144000 + 4000*f.progress(9, 200)}
	case "education-residence-capacity":
		return projectionValues{"beds.assigned": min(360, 344+(students-2450)/5)}
	case "education-internship-placements":
		return projectionValues{"filled": 168 + f.progress(14, 130)}
	case "education-campus-events":
		return projectionValues{"registrations": 181 + f.intake(59, 18)}
	case "gov-permit-register":
		return projectionValues{"permits": permits, "counts.approved": approved, "counts.review": permits - approved}
	case "gov-service-requests":
		return projectionValues{"requests": 154 + f.arrivals, "closed": 154 + f.done, "pending": f.Backlog}
	case "gov-civic-appointments":
		return projectionValues{"slots.booked": 173 + f.intake(127, 9)}
	case "gov-grant-plans":
		return projectionValues{"awarded_cny": 1670000 + f.progress(73, 250)*10000}
	case "gov-records-archive":
		return projectionValues{"digitized": 316 + f.progress(112, 40)}
	case "gov-inspection-plans":
		return projectionValues{"visits.completed": 69 + f.progress(13, 160)}
	case "hospitality-room-inventory":
		return projectionValues{"rooms.occupied": occupied, "rooms.available": 174 - occupied}
	case "hospitality-occupancy-trends":
		return projectionValues{"sold_rooms": occupied, "occupancy_pct": projectionPercent(occupied, 174)}
	case "hospitality-booking-summary":
		return projectionValues{"reservations.confirmed": 92 + expected, "reservations.waiting": bookings - expected}
	case "hospitality-checkin-counts":
		return projectionValues{"expected": expected, "arrived": arrived, "remaining": expected - arrived}
	case "hospitality-housekeeping":
		return projectionValues{"tasks.completed": min(72, 22+arrived)}
	case "hospitality-restaurant-seating":
		return projectionValues{"tables.booked": min(28, occupied/6)}
	case "hospitality-linen-inventory":
		return projectionValues{"stock.clean": 1380 - 3*occupied - 128, "stock.in_use": 3 * occupied}
	case "hospitality-service-desk":
		return projectionValues{"requests": 19 + f.arrivals, "resolved": 19 + f.done, "pending": f.Backlog}
	case "hospitality-shuttle-routes":
		return projectionValues{"passengers": min(168, 3*arrived)}
	}
	return nil
}
