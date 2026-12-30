package swarm

func (f projectionFrame) cloud(id string) projectionValues {
	// One autoscaling group in west. Instances use four vCPUs. Keep
	// spend within 1,000 CNY after fixed reservation and storage charges.
	desired := 4 + f.load/5
	running := 36 + desired
	failing := f.pressure / 35
	compute := 420 + 14*desired
	objects := 14000 + f.done
	copied := objects - min(500, int64(f.Backlog))
	replicas := 2 + f.load*6/100
	pending := min(4, f.Backlog)
	pods := 10 + replicas
	cores := 57 + 2*replicas
	calls := int64(10000 + 100*f.Demand)
	errors := int64(8 + f.pressure)
	traces := calls / 10
	spans := 4*traces + 218
	alerts := 24 + f.arrivals/20
	resolved := 21 + f.done/20
	containers := 4 + f.load/13
	used := 110 + f.load
	guests := 28 + f.load*16/100
	switch id {
	case "cloud-compute-instances":
		return projectionValues{"instances.running": running, "instances.stopped": 60 - running}
	case "cloud-vpc-networks":
		return projectionValues{"connected_instances": running - 6}
	case "cloud-service-quotas":
		return projectionValues{"vcpu.used": running * 4}
	case "cloud-load-balancers":
		return projectionValues{"backends.total": desired, "backends.healthy": desired - failing}
	case "cloud-autoscaling-groups":
		return projectionValues{"capacity.desired": desired}
	case "cloud-billing-estimate":
		return projectionValues{"costs.compute": compute, "costs.total": compute + 131}
	case "cloud-function-metrics":
		return projectionValues{"invocations": 2456 + f.arrivals*2, "duration_ms.mean": 85 + f.load + f.pressure}
	case "cloud-message-queues":
		return projectionValues{"messages.ready": f.Backlog, "messages.inflight": min(12, f.Completed)}
	case "cloudops-compute-cost":
		return projectionValues{"ondemand_cny": compute - 420}
	case "cloudops-spend":
		return projectionValues{"spent_cny": compute + 131, "balance_cny": 869 - compute}
	case "cloudops-zone-spread":
		return projectionValues{"west_a": desired / 2, "west_b": desired - desired/2}
	case "cloudops-health-check":
		return projectionValues{"passing": desired - failing, "failing": failing}
	case "cloudops-burst":
		return projectionValues{"before": 4, "added": desired - 4, "after": desired}
	case "cloudops-egress":
		return projectionValues{"interzone_gib": 318 + f.done/20, "external_gib": 124 + f.done/50}
	case "cloudops-commitment":
		return projectionValues{"utilized_hours": 720 + f.progress(80, 120)}
	case "objectstore-bucket":
		return projectionValues{"objects": objects, "size_gib": (objects*35 + 1023) / 1024}
	case "objectstore-classes":
		return projectionValues{"standard": objects - 2000}
	case "objectstore-versions":
		return projectionValues{"live_versions": objects}
	case "objectstore-replication":
		return projectionValues{"replicated": copied, "unsynced": objects - copied}
	case "objectstore-requests":
		return projectionValues{"object_reads": 8710 + f.arrivals*10, "listings": 132 + f.arrivals/20}
	case "objectstore-inventory":
		return projectionValues{"latest_rows": objects}
	case "objectstore-integrity":
		return projectionValues{"checked": objects}
	case "objectstore-distribution":
		return projectionValues{"larger": objects - 3200}
	case "k8s-pods":
		return projectionValues{"pods.running": pods, "pods.pending": pending, "pods.total": pods + pending}
	case "k8s-deployments":
		return projectionValues{"replicas.available": replicas, "replicas.desired": replicas}
	case "k8s-services":
		return projectionValues{"endpoints": replicas}
	case "k8s-horizontal-scaling":
		return projectionValues{"replicas.current": replicas}
	case "k8s-resource-quotas":
		return projectionValues{"cpu.used": 16 + 2*replicas}
	case "kubeops-placement":
		return projectionValues{"scheduled": pods, "unscheduled": pending}
	case "kubeops-allocatable":
		return projectionValues{"assigned_cores": cores, "remaining_cores": 96 - cores}
	case "kubeops-rollout":
		return projectionValues{"updated_replicas": replicas}
	case "kubeops-disruption":
		return projectionValues{"min_available": replicas - 1}
	case "kubeops-autoscale":
		return projectionValues{"observed_cpu_pct": f.load, "recommended": replicas}
	case "kubeops-volume-usage":
		return projectionValues{"used_gib": 179 + f.progress(121, 130), "unused_gib": 121 - f.progress(121, 130)}
	case "mesh-proxies":
		return projectionValues{"sidecars": replicas, "ready_proxies": replicas}
	case "mesh-config-sync":
		return projectionValues{"synced_proxies": replicas}
	case "middleware-instances":
		return projectionValues{"instances": replicas, "available_instances": replicas}
	case "middleware-threads":
		return projectionValues{"occupied_workers": min(64, f.Completed)}
	case "middleware-pools":
		return projectionValues{"checked_out": min(40, f.Completed/2)}
	case "middleware-heap":
		return projectionValues{"live_mib": 768 + 12*f.load}
	case "middleware-transactions":
		return projectionValues{"committed": 7120 + f.done, "rolled_back": 8 + f.done/600}
	case "middleware-timers":
		return projectionValues{"overdue_timers": min(28, f.Backlog)}
	case "mesh-routes":
		return projectionValues{"stable_calls": calls * 95 / 100, "preview_calls": calls / 20}
	case "mesh-outcomes":
		return projectionValues{"calls": calls, "ok": calls - 42 - errors, "server_errors": errors}
	case "mesh-duration":
		return projectionValues{"median_ms": 16 + f.load/4, "p99_ms": 115 + 2*f.pressure + f.load}
	case "mesh-traces":
		return projectionValues{"sampled_traces": traces, "spans": spans}
	case "observability-traces":
		return projectionValues{"traces": traces}
	case "observability-spans":
		return projectionValues{"total_spans": spans, "error_spans": errors}
	case "observability-sampling":
		return projectionValues{"recorded": traces, "skipped": calls - traces}
	case "observability-alerts":
		return projectionValues{"fired": alerts, "resolved_alerts": resolved, "active_alerts": alerts - resolved}
	case "observability-routing":
		return projectionValues{"delivered_alerts": alerts - 1}
	case "observability-logs":
		return projectionValues{"log_lines": calls * 60, "indexed_mib": calls * 60 / 850}
	case "docker-containers":
		return projectionValues{"count": containers + 2, "states.running": containers}
	case "runtime-sandboxes":
		return projectionValues{"active_sandboxes": containers}
	case "docker-volumes":
		return projectionValues{"space_gib.used": used}
	case "docker-disk-usage":
		return projectionValues{"usage_gib.volumes": used}
	case "docker-container-stats":
		return projectionValues{"cpu_percent": f.load, "memory_mib.current": 160 + 3*f.load}
	case "docker-health-checks":
		return projectionValues{"checks.passing": 120 - f.pressure/10}
	case "runtime-memory":
		return projectionValues{"rss_mib": containers * (160 + 3*f.load)}
	case "runtime-startup":
		return projectionValues{"starts": 26 + f.done/120, "startup_p95_ms": 700 + 6*f.load + 5*f.pressure}
	case "runtime-pulls":
		return projectionValues{"pulls": 30 + f.done/120, "local_hits": 24 + f.done/150}
	case "vm-guest-inventory":
		return projectionValues{"guests.powered_on": guests, "guests.powered_off": 44 - guests}
	case "vm-availability-groups":
		return projectionValues{"protected_guests": guests}
	case "vm-virtual-switches":
		return projectionValues{"ports.used": guests + 19}
	case "vm-disk-latency":
		return projectionValues{"iops": 1000 + 10*f.Completed, "latency_ms.read": 2 + f.pressure/20, "latency_ms.write": 4 + f.pressure/10}
	case "vm-replication-jobs":
		return projectionValues{"last_replica_age_min": 12 + f.pressure, "delta_mib": 40 + f.load}
	}
	return nil
}

func (f projectionFrame) compute(id string) projectionValues {
	// Eight accelerators per running job. Two are due for maintenance.
	jobs := 1 + f.load*14/100
	busy := 8 * jobs
	power := 22 + 5*jobs
	it := power + 103
	facility := it + 56
	delta := 5 + jobs/2
	bandwidth := 196 - f.pressure/2
	latency := 14 + f.pressure/4
	submitted := 1200 + f.done
	served := submitted - submitted/600
	median := 85 + f.load/2
	tail := 2*median + f.pressure
	queries := 900 + f.done/2
	cited := queries * 95 / 100
	// New labelled rows grow in blocks of 40 to preserve the 8:1:1
	// split and four chunks per document. T-72 retains its frozen test set.
	docs := 2500 + 10*f.progress(12, 160)
	rows := docs * 4
	switch id {
	case "compute-gpu-allocation":
		return projectionValues{"slots.busy": busy, "slots.available": 128 - busy}
	case "compute-job-queue":
		return projectionValues{"running": jobs, "waiting": f.Backlog}
	case "compute-fabric-traffic":
		return projectionValues{"throughput_gbps.rx": 20 * jobs, "throughput_gbps.tx": 19 * jobs}
	case "compute-power-budget":
		return projectionValues{"power_kw.current": power}
	case "compute-rack-thermal":
		return projectionValues{"outlet_c": 21 + delta}
	case "compute-collective-benchmark":
		return projectionValues{"bandwidth_gbps": bandwidth, "latency_us": latency}
	case "compute-group-quotas":
		return projectionValues{"gpu_hours.used": 8321 + f.progress(5679, 30)}
	case "compute-job-accounting":
		return projectionValues{"jobs.completed": 132 + f.done/100, "gpu_hours": 10721 + f.done/25}
	case "accelerator-utilization":
		return projectionValues{"active_cards": busy, "occupancy_pct": projectionPercent(busy, 128)}
	case "accelerator-reserve":
		return projectionValues{"spare_cards": 126 - busy}
	case "accelerator-bandwidth":
		return projectionValues{"measured_gbps": bandwidth}
	case "accelerator-latency":
		return projectionValues{"average_us": latency, "worst_us": latency + 13}
	case "accelerator-congestion":
		return projectionValues{"congested_links": f.pressure / 5, "clear_links": 64 - f.pressure/5}
	case "datacenter-power":
		return projectionValues{"it_kw": it, "facility_kw": facility, "pue": float64(facility) / float64(it)}
	case "datacenter-loads":
		return projectionValues{"compute_kw": power}
	case "datacenter-ups":
		return projectionValues{"load_pct": projectionPercent(facility, 400)}
	case "datacenter-airflow":
		return projectionValues{"exhaust_c": 21 + delta, "delta_c": delta}
	case "datacenter-service":
		return projectionValues{"open_tickets": 2 + f.Backlog/30, "median_response_min": 10 + f.pressure}
	case "aiasset-inference-latency":
		return projectionValues{"first_token_ms.p50": median, "first_token_ms.p95": tail, "tokens_per_sec": 100 - f.pressure/2}
	case "inference-first-response":
		return projectionValues{"median_ttft_ms": median, "tail95_ms": tail}
	case "inference-requests":
		return projectionValues{"submitted": submitted, "served": served, "cancelled": submitted - served}
	case "inference-batching":
		return projectionValues{"batches": (submitted + 5) / 6}
	case "inference-queue":
		return projectionValues{"pending_requests": f.Backlog, "wait_p90_ms": 20 + 2*f.pressure}
	case "inference-generation":
		return projectionValues{"generated_units": served * 150}
	case "inference-cache":
		return projectionValues{"lookups": submitted, "hits": submitted * 72 / 100}
	case "inference-kv-capacity":
		return projectionValues{"occupied_blocks": 1000 + 30*f.load}
	case "inference-stop-reasons":
		return projectionValues{"completed": served - served/35, "length_limited": served / 35}
	case "inference-streaming":
		return projectionValues{"streaming": served * 5 / 6, "buffered": served - served*5/6}
	case "rag-queries":
		return projectionValues{"queries": queries, "hybrid": queries * 7 / 9, "semantic": queries - queries*7/9}
	case "rag-candidates":
		return projectionValues{"candidates": queries * 20}
	case "rag-rerank":
		return projectionValues{"shortlisted": queries * 5}
	case "rag-citations":
		return projectionValues{"answers": queries, "cited": cited, "uncited": queries - cited}
	case "rag-corpus":
		return projectionValues{"documents": docs}
	case "rag-freshness":
		return projectionValues{"current_docs": docs - 70}
	case "rag-dedup":
		return projectionValues{"raw_documents": docs + 50}
	case "rag-chunks":
		return projectionValues{"chunks": rows}
	case "rag-embedding":
		return projectionValues{"encoded": rows}
	case "rag-index":
		return projectionValues{"vectors_per_shard": docs}
	case "aiasset-dataset-cards":
		return projectionValues{"rows": rows, "splits.train": rows * 8 / 10, "splits.test": rows / 10, "splits.validation": rows / 10}
	case "aiasset-feature-store":
		return projectionValues{"entities": rows}
	case "aiasset-embedding-index":
		return projectionValues{"vectors": rows}
	case "aiasset-annotation-batches":
		return projectionValues{"reviewed": 478 + f.progress(22, 80)}
	case "mlops-splits":
		return projectionValues{"train_rows": rows * 8 / 10, "test_rows": rows / 10, "validation_rows": rows / 10}
	case "mlops-budget":
		return projectionValues{"gpu_hours": 84 + f.done/90, "total_cny": 12 * (84 + f.done/90)}
	case "mlops-drift":
		return projectionValues{"shifted_features": 1 + f.pressure/20}
	}
	return nil
}
