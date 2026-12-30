package swarm

func (f projectionFrame) projects(id string) projectionValues {
	// Ten graded, non-rejected items to a package.
	packs := 30 + f.progress(90, 24)
	reject := 8 + packs/10
	first := packs * 7
	area := 44 + 2*f.intake(12, 180)
	frames := 940 + f.done/4
	lifts := 25 + f.progress(29, 90)
	paid := f.progress(160, 75)
	switch id {
	case "agriculture-crop-plans":
		return projectionValues{"allocated_ha": area}
	case "agriculture-harvest-estimate":
		return projectionValues{"area_ha": area, "estimate_tonnes": area * 11 / 2}
	case "agriculture-grain-storage":
		return projectionValues{"stored_tonnes": min(area*11/2, 174+f.progress(146, 60))}
	case "agriculture-equipment-bookings":
		return projectionValues{"reserved_hours": 22 + f.intake(10, 100)}
	case "agriculture-produce-grading":
		return projectionValues{"units": packs*10 + reject, "grades.first": first, "grades.second": packs*10 - first, "grades.reject": reject}
	case "agriculture-traceability-lots":
		return projectionValues{"packages": packs}
	case "agriculture-seed-inventory":
		return projectionValues{"bags": 107 - f.progress(107, 240), "weight_kg": 20 * (107 - f.progress(107, 240))}
	case "construction-crane-hours":
		return projectionValues{"lifts": lifts, "hours.active": float64(lifts) / 6, "hours.idle": float64(54-lifts) / 6}
	case "construction-budget-lines":
		return projectionValues{"committed_cny": 3210000 + min(99, paid)*10000, "paid_cny": 2400000 + paid*10000}
	case "construction-survey-points":
		return projectionValues{"points.verified": 232 + f.progress(8, 160)}
	case "construction-quality-checklist":
		return projectionValues{"checks.passed": 131 + f.progress(8, 180), "checks.pending": 8 - f.progress(8, 180)}
	case "construction-change-orders":
		return projectionValues{"changes_approved": 5 + f.progress(2, 700)}
	case "research-observation-runs":
		return projectionValues{"frames": frames}
	case "research-sample-archive":
		return projectionValues{"files": frames, "volume_gib": (frames*74 + 1023) / 1024}
	case "research-dataset-versions":
		return projectionValues{"records": frames}
	case "research-notebook-index":
		return projectionValues{"review.complete": 15 + f.progress(2, 800), "review.open": 2 - f.progress(2, 800)}
	case "research-grant-ledger":
		return projectionValues{"funds.spent_cny": 627000 + f.progress(273, 60)*1000}
	case "research-compute-awards":
		return projectionValues{"used_core_hours": 8820 + f.progress(3180, 8)}
	case "research-lab-capacity":
		return projectionValues{"workstations_busy": 3 + f.load*15/100}
	case "research-publication-review":
		return projectionValues{"decisions.accepted": 3 + f.progress(5, 1200), "decisions.pending": 5 - f.progress(5, 1200)}
	}
	return nil
}

func (f projectionFrame) utilities(id string) projectionValues {
	demand := 60000 + 220*f.Demand
	gap := 300 + 12*f.pressure
	stored := 3400 - 15*f.load
	overdue := 50 + f.pressure
	generation := 1000 + 10*(f.load/2)
	charging := min(12, 1+f.load/9)
	water := 18000 + 64*f.Completed
	loss := water / 22
	seats := 140 + 5*f.load
	air := 2400 + seats*9
	switch id {
	case "energy-grid-load":
		return projectionValues{"load_kw.actual": demand, "load_kw.forecast": demand + gap}
	case "grid-feeders":
		return projectionValues{"north_kw": demand * 44 / 100, "south_kw": demand - demand*44/100}
	case "grid-forecast-error":
		return projectionValues{"forecast_kw": demand + gap, "actual_kw": demand, "shortfall_kw": gap}
	case "energy-meter-coverage":
		return projectionValues{"meters.reporting": 19000 - overdue}
	case "grid-meter-gaps":
		return projectionValues{"overdue": overdue, "reporting": 19000 - overdue}
	case "energy-battery-storage":
		return projectionValues{"stored_kwh": stored, "charge_percent": projectionPercent(stored, 4000)}
	case "grid-storage-headroom":
		return projectionValues{"stored_kwh": stored, "available_kwh": 4000 - stored}
	case "energy-thermal-generation":
		return projectionValues{"generation_mwh": generation, "fuel_tonnes": generation * 3 / 10}
	case "energy-emissions-balance":
		return projectionValues{"volume_mwh": generation, "quantity_tonnes": float64(generation*63) / 100}
	case "energy-charging-stations":
		return projectionValues{"ports.occupied": charging, "ports.idle": 12 - charging}
	case "energy-line-inspections":
		return projectionValues{"completed_km": 77 + f.progress(5, 140)}
	case "grid-line-loss":
		return projectionValues{"input_kwh": demand / 4, "losses_kwh": demand / 200, "delivered_kwh": demand/4 - demand/200}
	case "utilities-water-supply":
		return projectionValues{"daily_m3.supplied": water, "daily_m3.metered": water - loss, "daily_m3.loss": loss}
	case "water-intake":
		return projectionValues{"intake_m3": water + 800}
	case "water-balance":
		return projectionValues{"output_m3": water}
	case "water-supply-zones":
		return projectionValues{"east_m3": water * 57 / 100, "west_m3": water - water*57/100}
	case "water-meters":
		return projectionValues{"combined_m3": water - loss}
	case "water-leak-review":
		return projectionValues{"confirmed_loss_m3": loss * 7 / 10, "unexplained_m3": loss - loss*7/10}
	case "water-pumping":
		return projectionValues{"active_pumps": 1 + f.load*3/100, "reserve_pumps": 3 - f.load*3/100}
	case "utilities-billing-statements":
		return projectionValues{"statements.settled": 2940 + f.progress(260, 36)}
	case "utilities-pipe-surveys":
		return projectionValues{"length_km.surveyed": 172 + f.progress(13, 200)}
	case "utilities-meter-installations":
		return projectionValues{"installations.completed": 130 + f.progress(10, 180)}
	case "utilities-wastewater-treatment":
		return projectionValues{"processed_m3": water + 7800}
	case "building-occupancy":
		return projectionValues{"occupied_seats": seats}
	case "building-airflow":
		return projectionValues{"supply_m3_h": air, "return_m3_h": air - 3*seats, "outdoor_m3_h": 3 * seats}
	case "building-chiller":
		return projectionValues{"cooling_kw": 250 + 5*f.load, "input_kw": 50 + f.load}
	case "building-lighting":
		return projectionValues{"lit": min(80, 10+seats/9)}
	case "building-lifts":
		return projectionValues{"trips_today": 328 + f.done/20}
	case "building-service-round":
		return projectionValues{"visited": 65 + f.progress(17, 120)}
	}
	return nil
}

// WO-18 / B-1149 runs once. The first shift is closed. Give the second
// shift the remainder, hold nonconforming units and only pack accepted ones.
func (f projectionFrame) production(id string) projectionValues {
	made := 145 + f.progress(55, 12)
	rejected := made / 45
	accepted := made - rejected
	kits := min(200, made+15)
	motor := 18 + f.load/5
	hours := 3200 + min(300, int(f.seconds/3600))
	repairs := 14 + f.progress(2, 500)
	picks := 1200 + 10*f.Completed
	feed := 4200 + 25*f.Completed
	output := 4*feed - 400
	switch id {
	case "mes":
		return projectionValues{"lines.units": made}
	case "factory-production-output":
		return projectionValues{"produced": made, "accepted": accepted, "rework": rejected}
	case "factory-quality-inspections":
		return projectionValues{"inspected": made, "defects.surface": rejected - 1}
	case "factory-tool-life":
		return projectionValues{"cycles.current": 780 + made - 145}
	case "factory-machine-hours":
		return projectionValues{"hours.running": 10.5 + float64(made-145)*1.5/55}
	case "factory-plant-efficiency":
		return projectionValues{"produced_daily": 4305 + made, "utilization_pct": projectionPercent(4305+made, 5000)}
	case "factory-agv-fleet":
		return projectionValues{"vehicles.moving": 1 + f.load/10, "vehicles.idle": 10 - f.load/10}
	case "production-shift-log":
		return projectionValues{"shift_b": made - 88}
	case "production-backlog":
		return projectionValues{"completed": made, "outstanding": 200 - made}
	case "production-kit-issue":
		return projectionValues{"kits_issued": kits, "unused_kits": kits - made}
	case "production-lot-transfer":
		return projectionValues{"units_transferred": made}
	case "production-packing":
		return projectionValues{"full_cartons": accepted / 10, "loose_units": accepted % 10}
	case "production-work-cell":
		return projectionValues{"queued_parts": min(200-made, f.Backlog), "processing_parts": min(6, 200-made-min(200-made, f.Backlog))}
	case "quality-inspection-plan":
		return projectionValues{"required_checks": made, "completed_checks": made}
	case "quality-surface":
		return projectionValues{"scratch": rejected - 2}
	case "quality-fit-check":
		return projectionValues{"compatible": made - 1}
	case "quality-nonconforming":
		return projectionValues{"visual": rejected - 1, "rejected": rejected}
	case "quality-disposition":
		return projectionValues{"awaiting_repair": rejected - 1}
	case "quality-release":
		return projectionValues{"released": accepted, "held": rejected}
	case "quality-traceability":
		return projectionValues{"serialized_units": made}
	case "quality-certificates":
		return projectionValues{"certified_units": accepted}
	case "ics-motor-load":
		return projectionValues{"measured_kw": motor}
	case "historian-trend-window":
		return projectionValues{"min": motor - 4, "max": motor + 2, "latest": motor}
	case "ics-drive-hours":
		return projectionValues{"operating_h": hours}
	case "maintenance-service-due":
		return projectionValues{"elapsed_h": hours, "remaining_h": 3500 - hours}
	case "ics-fieldbus":
		return projectionValues{"frames": 45600 + f.arrivals*12, "retries": 24 + f.arrivals/160}
	case "ics-io-quality":
		return projectionValues{"good": 191 - f.pressure/20, "uncertain": 1 + f.pressure/20}
	case "ics-alarm-summary":
		return projectionValues{"raised": 23 + f.arrivals/100, "acknowledged": 20 + f.done/100, "pending": 3 + f.arrivals/100 - f.done/100}
	case "historian-quality-flags":
		return projectionValues{"valid": 69110 - f.pressure, "suspect": 10 + f.pressure}
	case "historian-backfill":
		return projectionValues{"completed_jobs": 3 + f.progress(1, 1000)}
	case "maintenance-inspection-round":
		return projectionValues{"checked": 18 + f.progress(3, 170)}
	case "maintenance-repair-tickets":
		return projectionValues{"closed": repairs, "active": 16 - repairs}
	case "maintenance-repair-time":
		return projectionValues{"completed_repairs": repairs, "repair_h": float64(repairs) * 2.5}
	case "maintenance-labor":
		return projectionValues{"corrective_h": float64(repairs) * 2.5}
	case "robotics-gripper":
		return projectionValues{"grasps": picks + 2, "misses": 2}
	case "robotics-vision":
		return projectionValues{"frames": (picks + 2) * 2}
	case "robotics-pick-rate":
		return projectionValues{"picks": picks}
	case "robotics-arm-runtime":
		return projectionValues{"motion_min": 220 + f.Completed, "idle_min": 140 - f.Completed}
	case "robotics-mobile-fleet":
		return projectionValues{"travelling": 1 + f.load*7/100, "charging": 7 - f.load*7/100}
	case "process-material-flow":
		return projectionValues{"feed_kg_h": feed}
	case "process-mass-balance":
		return projectionValues{"input_kg": 4 * feed, "product_kg": output}
	case "process-batch-yield":
		return projectionValues{"finished_t": float64(output) / 1000}
	case "process-bagging":
		return projectionValues{"bags": output / 25}
	case "process-weighbridge":
		return projectionValues{"dispatched_kg": output}
	}
	return nil
}

// Lot sizes follow their physical units: 12 parts per tray, four boards
// per panel, 24 packs per carton and six finished reels per parent reel.
func (f projectionFrame) materials(id string) projectionValues {
	trays := 12 + f.progress(8, 90)
	parts := trays * 12
	polished := 32 + f.progress(16, 120)
	panels := 24 + f.progress(26, 48)
	boards := 4 * panels
	defects := boards / 50
	yield := 90 + f.seed%7
	good := 120 * yield
	packaged := good - 160 + f.progress(160, 20)
	rolls := f.progress(60, 40)
	joined := 140 + f.progress(40, 55)
	finished := min(joined, 136+f.progress(44, 60))
	returns := finished / 28
	// Each 35-carton run takes 20 full minutes at 42 packs/minute.
	// The initial run includes the 12 rejected packs.
	cartons := 227 + 35*f.progress(3, 720)
	filled := cartons*24 + 12
	ore := 4200 + 420*f.progress(10, 240)
	concentrate := ore * 41 / 420
	shipped := concentrate * 35 / 41
	wrapped := 72 + f.progress(42, 50)
	sent := wrapped * 3 / 4
	switch id {
	case "machining-jobs":
		return projectionValues{"assigned_parts": parts}
	case "machining-tolerance":
		return projectionValues{"parts_measured": parts}
	case "machining-rework":
		return projectionValues{"first_pass": parts - parts/40, "reworked": parts / 40}
	case "machining-output":
		return projectionValues{"trays": trays}
	case "machining-spindle":
		return projectionValues{"mean_load_pct": 30 + f.load/2, "peak_load_pct": 50 + f.load/2}
	case "machining-chips":
		return projectionValues{"removed_kg": parts * 3 / 10, "recycled_kg": parts*3/10 - 4}
	case "additive-post":
		return projectionValues{"polished_parts": polished, "pending_finish": 48 - polished}
	case "additive-scan":
		return projectionValues{"scanned_parts": polished}
	case "additive-dispatch":
		return projectionValues{"shipped_parts": polished - 4}
	case "additive-failures":
		return projectionValues{"interruptions": f.intake(3, 900), "delay_min": f.intake(3, 900) * 7}
	case "electronics-boards":
		return projectionValues{"panels": panels}
	case "electronics-components":
		return projectionValues{"placements": boards * 120}
	case "electronics-placement":
		return projectionValues{"aligned": boards*120 - 6}
	case "electronics-stencil":
		return projectionValues{"prints": panels, "cleaning_cycles": panels / 10}
	case "electronics-reflow":
		return projectionValues{"panels_processed": panels, "oven_passes": 2 * panels}
	case "electronics-optical":
		return projectionValues{"boards_inspected": boards, "flagged_boards": 2 * defects}
	case "electronics-functional":
		return projectionValues{"tested_boards": boards, "passed_boards": boards - defects}
	case "electronics-repair":
		return projectionValues{"repaired_boards": defects - 1}
	case "electronics-serial":
		return projectionValues{"serials_issued": boards, "labels_reprinted": defects - 1}
	case "electronics-shipment":
		return projectionValues{"shippable_boards": boards - 1}
	case "semiconductor-queue":
		return projectionValues{"lots_waiting": 12 + f.Backlog/20, "lots_in_process": min(39, f.Completed)}
	case "semiconductor-probe":
		return projectionValues{"good_dies": good, "rejected_dies": 12000 - good}
	case "semiconductor-yield":
		return projectionValues{"yield_pct": yield}
	case "semiconductor-assembly":
		return projectionValues{"packaged": packaged, "awaiting_packaging": good - packaged}
	case "semiconductor-bins":
		return projectionValues{"grade_a": packaged * 7 / 8, "grade_b": packaged - packaged*7/8}
	case "textile-loom":
		return projectionValues{"looms_online": 24 - f.pressure/20}
	case "textile-stock":
		return projectionValues{"stocked_rolls": 69 - rolls, "dispatched_rolls": rolls}
	case "textile-color":
		return projectionValues{"swatches": 12 + f.progress(18, 70)}
	case "textile-inspection":
		return projectionValues{"defect_points": 12 + f.progress(9, 110)}
	case "automotive-sequence":
		return projectionValues{"finished_vehicles": finished}
	case "automotive-marriage":
		return projectionValues{"chassis_joined": joined}
	case "automotive-torque":
		return projectionValues{"joints_checked": joined * 4}
	case "automotive-trim":
		return projectionValues{"interior_sets": joined, "completed_trim": finished}
	case "automotive-alignment":
		return projectionValues{"alignment_checks": finished, "adjustments": finished / 25}
	case "automotive-test":
		return projectionValues{"vehicles_tested": finished, "first_pass": finished - returns}
	case "automotive-correction":
		return projectionValues{"returned_to_line": returns, "corrected": returns - 1}
	case "automotive-release":
		return projectionValues{"released_vehicles": finished - 1}
	case "automotive-yard":
		return projectionValues{"yard_entries": finished - 1, "dispatched_vehicles": (finished - 1) * 85 / 100}
	case "packaging-run":
		return projectionValues{"packs_filled": filled}
	case "packaging-film":
		return projectionValues{"film_m": filled / 5}
	case "packaging-seal":
		return projectionValues{"seals_checked": filled}
	case "packaging-labels":
		return projectionValues{"applied_labels": filled - 8}
	case "packaging-codes":
		return projectionValues{"readable_codes": cartons * 24}
	case "packaging-reject":
		return projectionValues{"accepted_packs": cartons * 24}
	case "packaging-cartons":
		return projectionValues{"carton_count": cartons}
	case "packaging-pallets":
		return projectionValues{"full_pallets": cartons / 20, "remainder": cartons % 20}
	case "packaging-throughput":
		return projectionValues{"productive_minutes": filled / 42}
	case "packaging-release":
		return projectionValues{"verified_cartons": cartons - 2}
	case "metals-shipping":
		return projectionValues{"delivered_t": 80 + f.progress(33, 100), "on_hand_t": 33 - f.progress(33, 100)}
	case "metals-scrap":
		return projectionValues{"returned_scrap_kg": 700 + f.progress(300, 10), "waste_kg": 300 - f.progress(300, 10)}
	case "metals-surface":
		return projectionValues{"coils_graded": 6 + f.progress(6, 240)}
	case "mining-ore":
		return projectionValues{"ore_t": ore, "overburden_t": ore * 3 / 2}
	case "mining-haul":
		return projectionValues{"loaded_trips": ore / 70}
	case "mining-crusher":
		return projectionValues{"throughput_t_h": ore / 14}
	case "mining-screens":
		return projectionValues{"fine_t": ore * 59 / 84, "coarse_t": ore * 25 / 84}
	case "mining-concentrate":
		return projectionValues{"concentrate_t": concentrate, "tailings_t": ore - concentrate}
	case "mining-stockpile":
		return projectionValues{"shipped_t": shipped, "ending_t": 1400 + concentrate - shipped}
	case "mining-fleet":
		return projectionValues{"operating_trucks": 16 - f.pressure/20}
	case "mining-restoration":
		return projectionValues{"reclaimed_ha": 14 + f.progress(9, 600)}
	case "paper-packing":
		return projectionValues{"wrapped_reels": wrapped, "remaining_reels": 114 - wrapped}
	case "paper-warehouse":
		return projectionValues{"reels_shipped": sent, "reels_stored": 114 - sent}
	case "paper-breaks":
		return projectionValues{"breaks": 2 + f.intake(4, 1500), "restart_minutes": 10 + 5*f.intake(4, 1500)}
	}
	return nil
}
