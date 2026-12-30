package swarm

func (f projectionFrame) enterprise(id string) projectionValues {
	outage := 1 + f.pressure/10
	sms := 4100 + f.done
	assigned := 15400 + f.progress(4500, 50)
	active := 128 - f.pressure/5
	messages := active * 64
	missing := f.pressure
	switched := 244 + f.progress(76, 80)
	updated := 304 + f.progress(16, 90)
	// Build 42 retains its identity and suite size. Report the two
	// parallel target times and the slower critical path.
	build := 60 + f.load/3 + f.pressure
	covered := 88 + f.progress(9, 300)
	cached := 96 + f.progress(93, 45)
	switch id {
	case "telecom-cell-availability":
		return projectionValues{"sites.available": 224 - outage}
	case "telecom-service-outages":
		return projectionValues{"impact.sites": outage, "impact.minutes": 12 + f.pressure}
	case "telecom-call-quality":
		return projectionValues{"samples": (224 - outage) * 20, "voice.mos": float64(45-f.pressure/10) / 10, "voice.jitter_ms": 5 + f.pressure/5}
	case "telecom-roaming-usage":
		return projectionValues{"sessions": 822 + f.arrivals, "volume_gib": 242 + f.arrivals*3/10}
	case "telecom-sms-delivery":
		return projectionValues{"submitted": sms, "delivered": sms - sms/680, "expired": sms / 680}
	case "telecom-transit-utilization":
		return projectionValues{"inbound_gbps": f.load, "outbound_gbps": f.load / 2}
	case "telecom-number-capacity":
		return projectionValues{"available": 19900 - assigned, "assigned": assigned}
	case "telecom-sim-inventory":
		return projectionValues{"inactive_units": 3000 - f.progress(3000, 50), "dispatched_units": 1200 + f.progress(3000, 50)}
	case "telecom-billing-cycle":
		return projectionValues{"records.accepted": 340200 + f.done, "records.review": 860 + int64(f.Backlog), "export_batches": 41 + f.done/8000}
	case "iot-registry":
		return projectionValues{"active_devices": active}
	case "iot-twins":
		return projectionValues{"current_twins": active, "outdated_twins": 128 - active}
	case "iot-messages":
		return projectionValues{"telemetry_messages": messages}
	case "iot-receipts":
		return projectionValues{"acknowledged_messages": messages - missing, "missing_receipts": missing}
	case "iot-schema":
		return projectionValues{"parsed_messages": messages - 2}
	case "iot-dedup":
		return projectionValues{"unique_messages": messages - 10}
	case "iot-firmware":
		return projectionValues{"current_firmware": 102 + f.progress(26, 180), "earlier_firmware": 26 - f.progress(26, 180)}
	case "edge-rules":
		return projectionValues{"rules_evaluated": messages, "matches": messages / 160}
	case "edge-sites":
		return projectionValues{"connected_sites": 28 - f.pressure/20}
	case "edge-sync":
		return projectionValues{"queued_records": f.Backlog, "last_sync_age_s": 12 + f.pressure}
	case "edge-buffer":
		return projectionValues{"buffered_mib": min(1024, 1+f.Backlog/10)}
	case "edge-uplink":
		return projectionValues{"current_mbps": 4 + f.load/3}
	case "edge-compute":
		return projectionValues{"active_cores": 2 + f.load/10}
	case "edge-jobs":
		return projectionValues{"completed_tasks": 124 + f.done, "pending_tasks": f.Backlog}
	case "edge-updates":
		return projectionValues{"updated_sites": 18 + f.progress(10, 400), "pending_sites": 10 - f.progress(10, 400)}
	case "localstack-rollout":
		return projectionValues{"switched_desktops": switched}
	case "desktop-migration":
		return projectionValues{"migrated": switched, "pending_migration": 320 - switched}
	case "desktop-updates":
		return projectionValues{"updated_devices": updated, "pending_update": 320 - updated}
	case "desktop-support":
		return projectionValues{"tickets_opened": 43 + f.arrivals/20, "tickets_resolved": 39 + f.done/20}
	case "desktop-inventory":
		return projectionValues{"inventoried": 316 + f.progress(4, 210), "unverified": 4 - f.progress(4, 210)}
	case "desktop-refresh":
		return projectionValues{"replacements_done": 38 + f.progress(14, 300)}
	case "localstack-rebuild":
		return projectionValues{"successful_builds": 8 + f.progress(4, 500)}
	case "localstack-certification":
		return projectionValues{"approved_combinations": 7 + f.progress(5, 650), "under_review": 5 - f.progress(5, 650)}
	case "localstack-migration":
		return projectionValues{"migrated_rows": 32000 + f.progress(10000, 1)}
	case "devtools-format":
		return projectionValues{"files_scanned": 182 + f.done, "reformatted": 8 + f.done/24}
	case "devtools-docs":
		return projectionValues{"documented_functions": 168 + f.progress(16, 90)}
	case "devtools-previews":
		return projectionValues{"hot_reloads": 29 + f.done/60}
	case "devtools-lint":
		return projectionValues{"style_warnings": 7 - f.progress(7, 180)}
	case "developer-project-board":
		return projectionValues{"issues.open": 8 + f.Backlog/60, "issues.closed": 51 + f.done/60}
	case "developer-local-builds":
		return projectionValues{"elapsed_sec": build}
	case "developer-code-coverage":
		return projectionValues{"lines.covered": 24 * covered, "percentage": covered}
	case "developer-workspace-storage":
		return projectionValues{"disk.used_gib": 62 + f.progress(58, 350)}
	case "developer-task-schedule":
		return projectionValues{"runs.success": 48 + f.seconds/7200}
	case "ci-quality":
		return projectionValues{"measured_pct": covered}
	case "ci-compile":
		return projectionValues{"windows_s": build, "linux_s": build - 8}
	case "ci-duration":
		return projectionValues{"build_s": build, "tests_s": build + 24}
	case "ci-runners":
		return projectionValues{"busy_runners": min(6, 1+f.load/16)}
	case "ci-queue":
		return projectionValues{"queued_builds": f.Backlog, "median_wait_s": 5 + 2*f.pressure}
	case "ci-cache":
		return projectionValues{"cached_tasks": 24 + f.progress(22, 90), "rebuilt_tasks": 22 - f.progress(22, 90)}
	case "packages-downloads":
		return projectionValues{"downloads": 1478 + f.arrivals}
	case "packages-cache":
		return projectionValues{"cached_archives": cached, "local_mib": cached * 308 / 189}
	case "packages-resolution":
		return projectionValues{"resolution_ms": 300 - cached + f.pressure}
	case "packages-publish":
		return projectionValues{"releases": 18 + f.progress(3, 1800), "release_candidates": 3 - f.progress(3, 1800)}
	}
	return nil
}

func (f projectionFrame) data(id string) projectionValues {
	// Ten-minute windows have 80 messages per batch. Late events and
	// failed joins are independent classifications of the same input.
	batches := 600 + 5*f.Demand
	messages := 80 * batches
	consumed := messages - min(messages-20, f.Backlog)
	late := 20 + f.pressure
	joined := messages - 80
	buffered := 40 + f.pressure
	requests := 60000 + 800*f.Demand
	misses := requests * (5 + f.pressure/10) / 100
	clients := 10 + f.load/2
	table := 120 + 2*f.progress(60, 600)
	size := table + 42
	// Stages are cumulative: invalid rows are removed before deduplication.
	rows := 420000 + f.done*100
	invalid := rows / 3200
	duplicates := rows / 480
	unique := rows - invalid - duplicates
	switch id {
	case "messaging-batch":
		return projectionValues{"batches_sent": batches}
	case "messaging-publishers":
		return projectionValues{"messages_in": messages}
	case "messaging-lag":
		return projectionValues{"consumed": consumed, "unread": messages - consumed}
	case "messaging-ack":
		return projectionValues{"confirmed": consumed - 20}
	case "messaging-latency":
		return projectionValues{"delivery_p50_ms": 12 + f.load/8, "delivery_p99_ms": 68 + 2*f.pressure}
	case "streaming-ingest":
		return projectionValues{"input_events": messages, "minute_rate": messages / 10}
	case "streaming-late":
		return projectionValues{"on_time": messages - late, "late": late}
	case "streaming-watermark":
		return projectionValues{"event_lag_s": 6 + f.pressure/3}
	case "streaming-joins":
		return projectionValues{"matching_events": joined}
	case "streaming-sink":
		return projectionValues{"persisted": joined - buffered, "buffered_events": buffered}
	case "streaming-backpressure":
		return projectionValues{"busy_pct": f.load * 3 / 4, "blocked_pct": f.pressure / 4, "idle_pct": 100 - f.load*3/4 - f.pressure/4}
	case "cache-hit-rate":
		return projectionValues{"requests": requests, "hits": requests - misses, "misses": misses}
	case "cache-clients":
		return projectionValues{"connected_clients": 120 + 2*f.load, "blocked_clients": min(120, f.Backlog)}
	case "cache-warming":
		return projectionValues{"prefetched": 18600 + f.progress(1400, 2)}
	case "cache-traffic":
		return projectionValues{"received_mb": requests / 500, "sent_mb": (requests - misses) / 60}
	case "cache-eviction":
		return projectionValues{"evicted": 320 + f.done/30, "expired": 1840 + f.done/12}
	case "database-connections":
		return projectionValues{"active_clients": clients, "idle_clients": 60 - clients}
	case "database-queries":
		return projectionValues{"read_queries": 66000 + misses, "write_queries": 13000 + f.Completed*20}
	case "database-slow":
		return projectionValues{"slow_count": 20 + f.pressure, "longest_ms": 820 + 10*f.pressure}
	case "database-replicas":
		return projectionValues{"slowest_lag_ms": 30 + f.pressure}
	case "database-storage":
		return projectionValues{"table_gib": table}
	case "database-maintenance":
		return projectionValues{"tables_processed": 100 + f.progress(28, 190), "tables_deferred": 28 - f.progress(28, 190)}
	case "backup-database":
		return projectionValues{"source_gib": size}
	case "backup-compression":
		return projectionValues{"original_gib": size, "compressed_gib": size / 2}
	case "backup-copies":
		return projectionValues{"replicated_jobs": 32 + f.progress(10, 500), "replication_pending": 10 - f.progress(10, 500)}
	case "backup-checks":
		return projectionValues{"readable": 30 + f.progress(12, 500), "awaiting_checks": 12 - f.progress(12, 500)}
	case "backup-utilization":
		return projectionValues{"used_tib": 36 + f.progress(12, 2400), "free_tib": 12 - f.progress(12, 2400)}
	case "warehouse-extract":
		return projectionValues{"extracted_rows": rows, "extraction_s": rows / 2500}
	case "warehouse-cleanse":
		return projectionValues{"clean_rows": rows - invalid, "invalid_rows": invalid}
	case "warehouse-dedup":
		return projectionValues{"unique_rows": unique, "duplicates_removed": duplicates}
	case "warehouse-dimensions":
		return projectionValues{"mapped_rows": unique - 100}
	case "warehouse-facts":
		return projectionValues{"newest_rows": unique}
	case "warehouse-reconcile":
		return projectionValues{"input_rows": rows, "loaded_rows": unique, "excluded_rows": rows - unique}
	case "warehouse-aggregation":
		return projectionValues{"refreshed_aggregates": 10 + f.progress(8, 220)}
	case "warehouse-freshness":
		return projectionValues{"refresh_lag_min": 5 + f.pressure/4}
	case "warehouse-usage":
		return projectionValues{"queries_today": 1280 + f.arrivals, "scanned_gib": 2430 + f.arrivals*2}
	}
	return nil
}

func (f projectionFrame) system(id string) projectionValues {
	busy := 20 + 3*f.load/4
	idle := 100 - busy
	running := 1 + f.load*31/100
	moves := 80 + f.load
	used := 40 + f.load*3/4
	disk := 310 + f.progress(165, 360)
	files := 420800 + int64(f.progress(82500, 1))
	read, write := 80+2*f.load, 32+f.load
	mhz := 2000 + 20*f.load
	power := 68 + busy*3/2
	rx, tx := 920310+f.arrivals*100, 880101+f.done*100
	switch id {
	case "kernel-uptime":
		return projectionValues{"uptime_s": 864000 + f.seconds}
	case "kernel-cpu-time":
		return projectionValues{"user_pct": busy - busy/4, "system_pct": busy / 4, "idle_pct": idle}
	case "kernel-tasks":
		return projectionValues{"running": running, "sleeping": 328 - running}
	case "kernel-power":
		return projectionValues{"average_w": power}
	case "kernel-thermal":
		return projectionValues{"cpu_c": 38 + busy/3}
	case "kernel-load":
		return projectionValues{"min1": float64(running) * 0.95, "min5": float64(running) * 0.9, "min15": float64(running) * 0.85}
	case "scheduler-idle":
		return projectionValues{"shallow_pct": idle / 3, "deep_pct": idle - idle/3}
	case "scheduler-queues":
		return projectionValues{"queued_tasks": running}
	case "scheduler-migration":
		return projectionValues{"local_moves": moves - moves/20, "remote_moves": moves / 20}
	case "scheduler-balance":
		return projectionValues{"moved_tasks": moves}
	case "scheduler-latency":
		return projectionValues{"wait_p50_us": 40 + f.load, "wait_p99_us": 260 + 5*f.pressure}
	case "scheduler-pressure":
		return projectionValues{"pressure_pct": float64(f.pressure) / 10, "stalled_ms": f.pressure * 60}
	case "memory-capacity":
		return projectionValues{"used_gib": used, "free_gib": 128 - used}
	case "memory-cache":
		return projectionValues{"cached_mib": used * 125, "dirty_mib": 16 + f.load}
	case "memory-pressure":
		return projectionValues{"partial_stall_ms": 80 + 2*f.pressure, "full_stall_ms": f.pressure / 6}
	case "memory-reclaim":
		return projectionValues{"scanned": 1900 + f.done*10, "reclaimed": 1710 + f.done*9}
	case "memory-faults":
		return projectionValues{"minor_faults": 4200 + f.arrivals, "major_faults": 2 + f.arrivals/1000}
	case "netstack-packets":
		return projectionValues{"rx_packets": rx, "tx_packets": tx}
	case "netstack-bytes":
		return projectionValues{"received_mib": rx * 868 / 1048576, "sent_mib": tx * 586 / 1048576}
	case "netstack-tcp":
		return projectionValues{"established": 100 + f.load*2, "time_wait": 30 + f.load}
	case "netstack-backlog":
		return projectionValues{"queued_packets": min(140, f.Backlog)}
	case "netstack-rtt":
		return projectionValues{"rtt_p50_ms": 4 + f.load/20, "rtt_p95_ms": 16 + f.pressure}
	case "netstack-drops":
		return projectionValues{"buffer_drops": 4 + f.arrivals/1400, "queue_drops": 8 + f.arrivals/700}
	case "filesystem-allocation":
		return projectionValues{"used_gib": disk, "free_gib": 500 - disk}
	case "filesystem-inodes":
		return projectionValues{"inodes_used": min(4000000, files)}
	case "filesystem-checks":
		return projectionValues{"checked_objects": min(4000000, files)}
	case "filesystem-writeback":
		return projectionValues{"flushed_pages": 4096 + f.done*16, "pending_pages": min(4096, f.Backlog)}
	case "filesystem-sync":
		return projectionValues{"fsync_count": 600 + f.done, "p95_ms": 5 + f.pressure/5}
	case "blockio-throughput":
		return projectionValues{"read_mib_s": read, "write_mib_s": write}
	case "blockio-iops":
		return projectionValues{"read_iops": read * 16, "write_iops": write * 16}
	case "blockio-queue-depth":
		return projectionValues{"depth_avg": 1 + f.pressure/4, "depth_max": 26 + f.pressure}
	case "blockio-busy":
		return projectionValues{"active_ms": busy * 600}
	case "blockio-latency":
		return projectionValues{"read_us": 980 + 10*f.pressure, "write_us": 2850 + 20*f.pressure}
	case "performance-frequency":
		return projectionValues{"effective_mhz": mhz}
	case "performance-cycles":
		return projectionValues{"million_cycles": mhz}
	case "performance-instructions":
		return projectionValues{"million_instructions": mhz * 3 / 2}
	case "performance-energy":
		return projectionValues{"joules": 60 * power}
	case "performance-syscalls":
		return projectionValues{"calls_per_s": 4000 + 80*f.load, "mean_us": 3 + f.pressure/10}
	case "isolation-cpu":
		return projectionValues{"cores_used": float64(busy) * 8 / 100}
	case "isolation-memory":
		return projectionValues{"resident_gib": used / 4}
	case "isolation-processes":
		return projectionValues{"current_processes": 48 + running}
	case "isolation-pressure":
		return projectionValues{"cpu_delay_ms": 30 + f.pressure, "io_delay_ms": 60 + 2*f.pressure}
	}
	return nil
}
