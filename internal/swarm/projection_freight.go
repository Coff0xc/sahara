package swarm

// SH-42 accepts whole pallets until its two assigned trailers close.
// Sorting needs both a sealed load and a complete manifest. Keep the
// original phase vocabulary; a scan can only reveal the next phase.
func (f projectionFrame) shipment() (pallets, verified, phases int) {
	const target = 9
	pallets = 4 + f.intake(target-4, 120)
	verified = min(12*pallets, 36+f.progress(12*target-36, 12))
	phases = 1
	if verified == 12*target {
		phases = 2
		if f.done >= 12*(12*target-36)+120 {
			phases = 3
		}
	}
	return
}

// WH-3 has an existing allocation of 48 units. Issue only free stock.
// VY-24 is already at sea. The scene fixes its cold cargo mix before
// sailing, with three containers per lot and two loggers per container.
func (f projectionFrame) freight(id string) projectionValues {
	issued := 72 + f.progress(32, 40)
	pallets, verified, phases := f.shipment()
	parcels := 12 * pallets
	firstTruck := min(5, pallets) * 12
	received := 1200 + 10*f.Demand
	backlog := min(received, f.Backlog)
	vehicles := 10 + f.load*30/100
	onTime := 245 - f.pressure/3
	returned := 100 + f.progress(37, 60)
	rides := 32600 + 4*f.arrivals
	parking := 100 + f.load*8/5
	gates := 8 + f.load*16/100
	bicycles := 40 - f.load/3
	berthed := 7 + f.progress(5, 180) - f.progress(6, 360)
	trains := 2 + f.progress(4, 360)
	arrived := 1 + f.progress(5, 540)
	unloaded := min(arrived*40, 30+f.progress(210, 15))
	notices := 300 + f.progress(20, 85)
	departures := 98 + f.done/20
	delayed := 12 + f.done/180
	turns := departures - 7
	booked := 28 + f.seed%14
	reefers := 3 * booked
	lots := 20 + f.progress(booked-20, 75)
	switch id {
	case "wms":
		return projectionValues{"items.stock": 129 - (issued - 72)}
	case "supply-stock":
		return projectionValues{"issued": issued, "closing": 156 - issued}
	case "supply-allocation":
		return projectionValues{"free": 104 - issued}
	case "supply-replenishment":
		return projectionValues{"planned_receipts": 24 + issued}
	case "supply-demand":
		return projectionValues{"weekly_units": 140 + f.Demand, "forecast_units": 152 + f.Demand}
	case "supply-returns":
		return projectionValues{"returned_units": 26 + f.done/120, "restocked": 22 + f.done/120}
	case "supply-packing":
		return projectionValues{"pallets": pallets}
	case "supply-dispatch":
		return projectionValues{"first_truck": firstTruck, "second_truck": parcels - firstTruck}
	case "logistics-shipment-batches":
		return projectionValues{"parcels": parcels}
	case "logistics-manifest-review":
		return projectionValues{"parcels": parcels, "verified": verified, "awaiting_review": parcels - verified}
	case "logistics-parcel-tracking":
		return projectionValues{"events": phases}
	case "logistics-fleet-dispatch":
		return projectionValues{"vehicles.assigned": vehicles, "vehicles.available": 41 - vehicles}
	case "logistics-depot-throughput":
		return projectionValues{"hourly.received": received, "hourly.sorted": received - backlog, "backlog": backlog}
	case "logistics-driver-shifts":
		return projectionValues{"shifts.active": vehicles, "shifts.planned": 40 - vehicles}
	case "logistics-delivery-performance":
		return projectionValues{"deliveries.on_time": onTime, "percent": projectionPercent(onTime, 250)}
	case "logistics-pallet-returns":
		return projectionValues{"pallets.returned": returned, "pallets.outstanding": 137 - returned}
	case "logistics-dock-slots":
		return projectionValues{"slots.booked": 48 + f.intake(48, 24)}
	case "logistics-route-plans":
		return projectionValues{"expected_min": 276 + f.pressure}
	case "transport-station-flow":
		return projectionValues{"entries": 13460 + f.arrivals, "exits": 12830 + f.done}
	case "transport-fare-collection":
		return projectionValues{"journeys": rides, "fare_total_cny": 3 * rides}
	case "transport-route-occupancy":
		return projectionValues{"passengers": min(80, 20+f.Demand/2)}
	case "transport-parking-zones":
		return projectionValues{"spaces.used": parking, "spaces.free": 260 - parking}
	case "transport-toll-transactions":
		return projectionValues{"vehicles.light": 4200 + 7*f.arrivals, "vehicles.heavy": 1800 + 3*f.arrivals, "total": 6000 + 10*f.arrivals}
	case "transport-airport-gates":
		return projectionValues{"gates.used": gates, "gates.available": 24 - gates}
	case "transport-bicycle-docks":
		return projectionValues{"bicycles": bicycles, "available_stands": 42 - bicycles}
	case "ports-calls":
		return projectionValues{"berthed": berthed, "departed": 2 + f.progress(6, 360), "waiting": 5 - f.progress(5, 180)}
	case "ports-berths":
		return projectionValues{"occupied_berths": berthed}
	case "ports-yard":
		return projectionValues{"used_teu": 8650 - 80*trains}
	case "ports-gate":
		return projectionValues{"inbound_trucks": 680 + f.arrivals, "outbound_trucks": 652 + f.done}
	case "ports-weighing":
		return projectionValues{"verified_boxes": 990 + f.progress(20, 70), "pending_weighing": 20 - f.progress(20, 70)}
	case "ports-customs":
		return projectionValues{"cleared_declarations": 306 + f.progress(14, 90)}
	case "ports-dwell":
		return projectionValues{"import_avg_h": 28 + f.pressure/5, "export_avg_h": 22 + f.pressure/6}
	case "maritime-delivery":
		return projectionValues{"notices_sent": notices, "outstanding_notices": 320 - notices}
	case "maritime-freight":
		return projectionValues{"settled_bills": 280 + f.progress(40, 80), "unsettled_bills": 40 - f.progress(40, 80)}
	case "maritime-documents":
		return projectionValues{"electronic_bills": 268 + f.progress(52, 40)}
	case "rail-departure":
		return projectionValues{"departed_trains": trains, "queued_trains": 6 - trains}
	case "rail-arrival":
		return projectionValues{"arrived_trains": arrived, "in_transit": trains - arrived}
	case "rail-unload":
		return projectionValues{"unloaded_cars": unloaded, "awaiting_unload": 40*arrived - unloaded}
	case "rail-return":
		return projectionValues{"returned_cars": unloaded * 3 / 4, "awaiting_return": unloaded - unloaded*3/4}
	case "rail-dwell":
		return projectionValues{"mean_dwell_min": 68 + f.pressure}
	case "aviation-movements":
		return projectionValues{"departures": departures, "arrivals": 102 + f.arrivals/20}
	case "aviation-punctuality":
		return projectionValues{"ontime_departures": departures - delayed, "delayed_departures": delayed}
	case "aviation-boarding":
		return projectionValues{"boarded": departures * 155, "boarding_groups": 4 * departures}
	case "aviation-bag-drop":
		return projectionValues{"checked_bags": departures * 149, "oversize": departures * 3 / 2}
	case "aviation-ground-time":
		return projectionValues{"turns": turns, "median_turn_min": 41 + f.pressure/3}
	case "aviation-cleaning":
		return projectionValues{"cabins_serviced": turns}
	case "aviation-transfer":
		return projectionValues{"connected": 2082 + f.progress(18, 100), "retry": 18 - f.progress(18, 100)}
	case "maritime-cargo":
		return projectionValues{"dry_boxes": 1010 - reefers, "refrigerated_boxes": reefers}
	case "coldchain-consignment":
		return projectionValues{"reefer_units": reefers, "lots": booked}
	case "coldchain-sensors":
		return projectionValues{"loggers": reefers * 2}
	case "coldchain-readings":
		return projectionValues{"total_samples": reefers * 2 * 396}
	case "coldchain-handover":
		return projectionValues{"accepted_lots": lots, "lots_on_hold": booked - lots}
	case "coldchain-trucks":
		return projectionValues{"on_route": 1 + lots/2}
	case "coldchain-crossdock":
		return projectionValues{"pallets_forwarded": lots * 8}
	case "coldchain-exceptions":
		return projectionValues{"reviewed_excursions": 3 + f.progress(4, 200)}
	case "coldchain-doors":
		return projectionValues{"door_cycles": 2 * lots, "open_min": lots}
	}
	return nil
}
