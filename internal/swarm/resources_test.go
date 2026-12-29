package swarm

import (
	"encoding/json"
	"math"
	"path"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
)

func TestResourceCatalogCoverage(t *testing.T) {
	groups := GroupNames()
	if len(groups) != len(industries) || len(Catalog) < len(groups)*12 {
		t.Fatalf("%d industries, %d services", len(groups), len(Catalog))
	}
	validID := regexp.MustCompile("^[a-z][a-z0-9-]{0,47}$")
	validPath := regexp.MustCompile("^/[A-Za-z0-9_./-]+$")
	seenIDs, seenPaths := map[string]bool{}, map[string]bool{}
	seenZH, seenEN := map[string]string{}, map[string]string{}
	fieldSets := map[string]string{}
	counts := map[string]int{}
	for _, s := range Catalog {
		if !validID.MatchString(s.ID) || seenIDs[s.ID] || s.ZH == "" || s.EN == "" {
			t.Fatalf("invalid or duplicate service %q", s.ID)
		}
		if !validPath.MatchString(s.Path) || seenPaths[s.Path] || path.Clean(s.Path) != s.Path || strings.HasPrefix(s.Path, "/_sensor/") || s.Path == "/mcp" {
			t.Fatalf("invalid or duplicate path %s", s.Path)
		}
		seenIDs[s.ID], seenPaths[s.Path] = true, true
		if resolved, ok := Lookup(s.ID); !ok || resolved != s || !Valid([]string{s.ID}) {
			t.Fatalf("lookup failed for %s", s.ID)
		}
		if _, ok := groups[s.Group]; !ok {
			if _, base := baseNames[s.Group]; !base {
				t.Fatalf("unknown group %s", s.Group)
			}
			continue
		}
		if seenZH[s.ZH] != "" || seenEN[s.EN] != "" {
			t.Fatalf("ambiguous service label: %s conflicts with %s %s", s.ID, seenZH[s.ZH], seenEN[s.EN])
		}
		seenZH[s.ZH], seenEN[s.EN] = s.ID, s.ID
		slug, found := strings.CutPrefix(s.ID, s.Group+"-")
		if !found || slug == "" || s.Path != "/"+s.Group+"/v1/"+slug {
			t.Fatalf("resource path does not match %s", s.ID)
		}
		counts[s.Group]++
		var fields map[string]json.RawMessage
		if err := json.Unmarshal([]byte(s.Body), &fields); err != nil {
			t.Fatal(err)
		}
		var names []string
		for field := range fields {
			names = append(names, field)
		}
		slices.Sort(names)
		key := strings.Join(names, ",")
		if first, duplicate := fieldSets[key]; duplicate {
			t.Fatalf("identical shapes: %s and %s", first, s.ID)
		}
		fieldSets[key] = s.ID
	}
	for id, labels := range groups {
		if counts[id] < 12 || labels[0] == "" || labels[1] == "" {
			t.Fatalf("incomplete group %s", id)
		}
	}
	// Changing presentation labels must not alter future responses.
	groups["vm"] = [2]string{"", ""}
	if GroupNames()["vm"][0] == "" {
		t.Fatal("mutable shared group map")
	}
	if Valid([]string{"not-a-service"}) || Valid([]string{"vm-templates", "vm-templates"}) || Valid([]string{"/api/v1/namespaces"}) {
		t.Fatal("accepted an invalid program")
	}
}

func TestResourceLanguages(t *testing.T) {
	for _, svc := range Catalog {
		var canonical any
		if err := json.Unmarshal([]byte(svc.Body), &canonical); err != nil {
			t.Fatal(err)
		}
		seen := map[string]bool{}
		for _, lang := range []string{"zh", "en", "ja", "fr", "de", "es"} {
			raw := Render(svc, lang)
			if len(raw) > 4096 || seen[raw] {
				t.Fatalf("invalid locale response %s %s", svc.ID, lang)
			}
			seen[raw] = true
			var decoded any
			if err := json.Unmarshal([]byte(raw), &decoded); err != nil {
				t.Fatal(err)
			}
			rows := []any{decoded}
			if list, ok := decoded.([]any); ok {
				rows = list
			}
			for _, row := range rows {
				object := row.(map[string]any)
				meta := object["snapshot"].(map[string]any)
				if meta["language"] != lang || meta["as_of"] != "2026-06-30T08:00:00Z" ||
					meta["sector"] == "" || meta["access"] == "" {
					t.Fatalf("metadata %s %s: %v", svc.ID, lang, meta)
				}
				delete(object, "snapshot")
			}
			if !reflect.DeepEqual(decoded, canonical) {
				t.Fatalf("source data changed for %s %s", svc.ID, lang)
			}
		}
		if Render(svc, "zh-CN") != Render(svc, "zh") || Render(svc, "JA-jp") != Render(svc, "ja") || Render(svc, "unknown") != Render(svc, "en") {
			t.Fatal(svc.ID)
		}
	}
	if got := Render(Service{ID: "unknown", Body: "demo"}, "zh"); got != "null" {
		t.Fatal("unknown service must not reflect user data")
	}
}

// Verify linked records using the same representation sent by the sensor.
func TestResourceBusinessReferences(t *testing.T) {
	sample := func(id string) map[string]any {
		t.Helper()
		svc, ok := Lookup(id)
		var obj map[string]any
		if !ok || json.Unmarshal([]byte(Render(svc, "zh")), &obj) != nil {
			t.Fatalf("missing service %s", id)
		}
		return obj
	}
	field := func(ref string) any {
		t.Helper()
		parts := strings.Split(ref, ".")
		var v any = sample(parts[0])
		for _, p := range parts[1:] {
			v = v.(map[string]any)[p]
			if v == nil {
				t.Fatalf("missing field %s", ref)
			}
		}
		return v
	}
	number := func(ref string) float64 { return field(ref).(float64) }
	equal := func(a, b string) {
		t.Helper()
		if field(a) != field(b) {
			t.Errorf("link mismatch %s/%s", a, b)
		}
	}
	equal("finance-clearing-batches.batch", "finance-reconciliation.batch")
	equal("finance-clearing-batches.batch", "finance-settlement-window.batch")
	equal("finance-clearing-batches.amounts.debit", "finance-clearing-batches.amounts.credit")
	equal("finance-clearing-batches.lines", "finance-audit-sampling.population")
	equal("energy-solar-output.array", "energy-inverter-fleet.array")
	equal("aiasset-training-jobs.model", "aiasset-model-registry.model")
	equal("aiasset-training-jobs.run", "aiasset-evaluation-suite.run")
	equal("aiasset-dataset-cards.rows", "aiasset-embedding-index.vectors")
	equal("compute-gpu-nodes.devices", "compute-gpu-allocation.slots.total")
	equal("compute-gpu-nodes.cluster", "compute-accelerator-health.cluster")
	equal("web3-chain-head.finalized", "web3-block-index.indexed_height")
	equal("cloud-load-balancers.backends.total", "cloud-autoscaling-groups.capacity.desired")
	equal("k8s-deployments.replicas.available", "k8s-services.endpoints")
	equal("k8s-stateful-sets.volume_claims", "k8s-persistent-volumes.claims")
	equal("docker-images.repository", "docker-image-history.repository")
	equal("vm-guest-inventory.guests.powered_on", "vm-availability-groups.protected_guests")
	equal("factory-quality-inspections.inspected", "factory-production-output.produced")
	equal("logistics-manifest-review.shipment", "logistics-shipment-batches.shipment")
	equal("retail-supplier-orders.destination", "logistics-shipment-batches.origin")
	equal("research-observation-runs.frames", "research-dataset-versions.records")
	equal("media-stream-quality.stream", "media-engagement-stats.asset")
	for _, refs := range [][2]string{
		{"ics-motor-load.measured_kw", "historian-trend-window.latest"},
		{"factory-work-orders.batch", "production-dispatch.batch"},
		{"maintenance-service-due.asset", "ics-drive-hours.asset"},
		{"utilities-water-supply.daily_m3.supplied", "water-balance.output_m3"},
		{"kernel-cpu-map.threads", "scheduler-queues.logical_cpus"},
		{"kernel-uptime.host", "netstack-packets.host"},
		{"filesystem-allocation.total_gib", "blockio-mapping.mapped_gib"},
		{"scheduler-fairness.pool", "isolation-cpu.pool"},
		{"k8s-services.endpoints", "mesh-proxies.sidecars"},
		{"mesh-proxies.service", "middleware-instances.service"},
		{"mlops-lineage.run", "aiasset-training-jobs.run"},
		{"rag-embedding.encoded", "aiasset-dataset-cards.rows"},
		{"payments-routing.batch", "finance-clearing-batches.batch"},
		{"ports-container-mix.total_teu", "maritime-manifest.declared_teu"},
		{"ports-intermodal.rail_teu", "rail-interchange.transferred_teu"},
		{"maritime-cargo.refrigerated_boxes", "coldchain-consignment.reefer_units"},
		{"edge-rules.rules_evaluated", "iot-messages.telemetry_messages"},
		{"developer-local-builds.build", "ci-pipeline.build"},
		{"developer-project-board.project", "devtools-editor.project"},
		{"messaging-publishers.messages_in", "streaming-ingest.input_events"},
		{"mesh-traces.spans", "observability-spans.total_spans"},
	} {
		equal(refs[0], refs[1])
	}
	for _, refs := range [][]string{
		{"internet-traffic-channels.sessions", "sources.direct", "sources.search", "sources.referral"},
		{"finance-reconciliation.total", "matched", "pending_review"},
		{"telecom-cell-availability.sites.total", "sites.available", "telecom-service-outages.impact.sites"},
		{"web3-governance-votes.ballots", "votes.yes", "votes.no", "votes.abstain"},
		{"aiasset-dataset-cards.rows", "splits.train", "splits.test", "splits.validation"},
		{"compute-gpu-allocation.slots.total", "slots.busy", "slots.available"},
		{"gov-permit-register.permits", "counts.approved", "counts.review"},
		{"cloud-billing-estimate.costs.total", "costs.compute", "costs.storage"},
		{"k8s-pods.pods.total", "pods.running", "pods.pending"},
		{"docker-containers.count", "states.running", "states.exited"},
		{"vm-guest-inventory.total", "guests.powered_on", "guests.powered_off"},
		{"healthcare-bed-availability.beds.total", "beds.occupied", "beds.cleaning", "beds.free"},
		{"education-enrollment.total", "students.full_time", "students.part_time"},
		{"factory-production-output.produced", "accepted", "rework"},
		{"logistics-manifest-review.parcels", "verified", "awaiting_review"},
		{"transport-parking-zones.spaces.total", "spaces.free", "spaces.used"},
		{"utilities-water-supply.daily_m3.supplied", "daily_m3.loss", "daily_m3.metered"},
		{"agriculture-produce-grading.units", "grades.first", "grades.second", "grades.reject"},
		{"media-subscriber-tiers.total", "tiers.standard", "tiers.plus"},
		{"hospitality-room-inventory.rooms.total", "rooms.occupied", "rooms.available", "rooms.maintenance"},
		{"ics-io-quality.points", "good", "uncertain"},
		{"historian-ingestion.received", "historian-quality-flags.valid", "historian-quality-flags.suspect"},
		{"factory-production-output.produced", "production-shift-log.shift_a", "production-shift-log.shift_b"},
		{"robotics-cell-fleet.arms", "in_service", "spare"},
		{"maintenance-service-due.due_h", "elapsed_h", "remaining_h"},
		{"building-airflow.supply_m3_h", "return_m3_h", "outdoor_m3_h"},
		{"water-intake.intake_m3", "water-balance.output_m3", "water-balance.process_use_m3"},
		{"energy-grid-load.load_kw.actual", "grid-feeders.north_kw", "grid-feeders.south_kw"},
		{"process-mass-balance.input_kg", "product_kg", "residue_kg"},
		{"quality-nonconforming.rejected", "visual", "assembly"},
		{"scheduler-balance.moved_tasks", "scheduler-migration.local_moves", "scheduler-migration.remote_moves"},
		{"memory-capacity.total_gib", "used_gib", "free_gib"},
		{"filesystem-allocation.total_gib", "used_gib", "free_gib"},
		{"kernel-cpu-time.idle_pct", "scheduler-idle.shallow_pct", "scheduler-idle.deep_pct"},
		{"cloud-billing-estimate.costs.compute", "cloudops-compute-cost.reserved_cny", "cloudops-compute-cost.ondemand_cny"},
		{"objectstore-bucket.objects", "objectstore-classes.standard", "objectstore-classes.archive"},
		{"k8s-nodes.allocatable.cores", "kubeops-allocatable.assigned_cores", "kubeops-allocatable.remaining_cores"},
		{"mesh-outcomes.calls", "ok", "client_errors", "server_errors"},
		{"docker-containers.count", "runtime-sandboxes.active_sandboxes", "runtime-sandboxes.retired"},
		{"inference-requests.served", "inference-stop-reasons.completed", "inference-stop-reasons.length_limited"},
		{"rag-queries.queries", "hybrid", "semantic"},
		{"aiasset-dataset-cards.rows", "mlops-splits.train_rows", "mlops-splits.validation_rows", "mlops-splits.test_rows"},
		{"compute-gpu-nodes.devices", "accelerator-layout.training_devices", "accelerator-layout.inference_devices"},
		{"datacenter-power.it_kw", "datacenter-loads.compute_kw", "datacenter-loads.storage_kw", "datacenter-loads.other_it_kw"},
		{"supply-stock.closing", "supply-allocation.reserved", "supply-allocation.held", "supply-allocation.free"},
		{"finance-clearing-batches.amounts.credit", "payments-amounts.digital_cny", "payments-amounts.counter_cny"},
		{"machining-jobs.assigned_parts", "machining-rework.first_pass", "machining-rework.reworked"},
		{"additive-material.issued_g", "remaining_g", "additive-support.support_g", "additive-support.product_g"},
		{"electronics-functional.tested_boards", "electronics-shipment.shippable_boards", "electronics-shipment.withheld"},
		{"semiconductor-die-layout.gross_dies", "semiconductor-probe.good_dies", "semiconductor-probe.rejected_dies"},
		{"textile-weaving.woven_m", "textile-cutting.usable_m", "textile-cutting.trim_m"},
		{"automotive-sequence.finished_vehicles", "automotive-release.released_vehicles", "automotive-release.held_vehicles"},
		{"packaging-run.packs_filled", "packaging-reject.rejected_packs", "packaging-reject.accepted_packs"},
		{"metals-charge.input_t", "metals-cast.cast_t", "metals-cast.slag_t"},
		{"mining-ore.ore_t", "mining-concentrate.concentrate_t", "mining-concentrate.tailings_t"},
		{"paper-sheet.rejects_t", "paper-trim.repulped_t", "paper-trim.disposed_t"},
		{"ports-container-mix.total_teu", "ports-intermodal.road_teu", "ports-intermodal.rail_teu", "ports-intermodal.barge_teu"},
		{"maritime-manifest.containers", "maritime-cargo.dry_boxes", "maritime-cargo.refrigerated_boxes"},
		{"rail-consist.trains", "rail-departure.departed_trains", "rail-departure.queued_trains"},
		{"aviation-movements.departures", "aviation-punctuality.ontime_departures", "aviation-punctuality.delayed_departures"},
		{"coldchain-consignment.lots", "coldchain-handover.accepted_lots", "coldchain-handover.lots_on_hold"},
		{"edge-sites.sites_total", "edge-updates.updated_sites", "edge-updates.pending_sites"},
		{"iot-registry.registered_devices", "iot-classes.meters", "iot-classes.sensors", "iot-classes.displays"},
		{"localstack-rollout.planned_desktops", "desktop-estate.laptops", "desktop-estate.workstations"},
		{"ci-tests.total_cases", "ci-results.successful_cases", "ci-results.omitted_cases"},
		{"packages-inventory.packages", "direct", "transitive"},
		{"messaging-publishers.messages_in", "messaging-lag.consumed", "messaging-lag.unread"},
		{"cache-hit-rate.requests", "hits", "misses"},
		{"database-relations.tables", "database-maintenance.tables_processed", "database-maintenance.tables_deferred"},
		{"warehouse-extract.extracted_rows", "warehouse-reconcile.loaded_rows", "warehouse-reconcile.excluded_rows"},
		{"streaming-ingest.input_events", "streaming-late.on_time", "streaming-late.late"},
		{"backup-compression.original_gib", "database-storage.table_gib", "database-storage.index_gib"},
		{"observability-alerts.fired", "resolved_alerts", "active_alerts"},
	} {
		var total float64
		for _, part := range refs[1:] {
			if !strings.Contains(part, "-") {
				part = strings.Split(refs[0], ".")[0] + "." + part
			}
			total += number(part)
		}
		if actual := number(refs[0]); actual != total {
			t.Errorf("%s = %v, want %v", refs[0], actual, total)
		}
	}
	for _, refs := range [][4]string{
		{"compute-gpu-nodes", "nodes", "devices_per_node", "devices"},
		{"agriculture-harvest-estimate", "area_ha", "yield_tonnes_per_ha", "estimate_tonnes"},
		{"retail-sales-summary", "receipts", "average_cny", "amount_cny"},
		{"finance-fund-valuations", "units", "value_per_unit", "net_value"},
		{"developer-code-coverage", "lines.total", "percentage", "lines.covered"},
		{"historian-ingestion", "points", "samples_per_tag", "received"},
		{"mlops-budget", "gpu_hours", "hourly_cny", "total_cny"},
		{"localstack-platforms", "os_editions", "cpu_families", "combinations"},
	} {
		product := number(refs[0]+"."+refs[1]) * number(refs[0]+"."+refs[2])
		if refs[2] == "percentage" {
			product /= 100
		}
		if product != number(refs[0]+"."+refs[3]) {
			t.Errorf("%s product mismatch", refs[0])
		}
	}
	if math.Round(number("hospitality-occupancy-trends.sold_rooms")*10000/number("hospitality-occupancy-trends.available_rooms"))/100 != number("hospitality-occupancy-trends.occupancy_pct") {
		t.Fatal("occupancy rate")
	}
	line := sample("mes")["lines"].([]any)[0].(map[string]any)
	if line["batch"] != field("factory-production-output.batch") || line["units"] != field("factory-production-output.produced") {
		t.Fatal("MES batch and manufacturing quantities disagree")
	}
	purchase := sample("erp")["orders"].([]any)[0].(map[string]any)
	if purchase["warehouse"] != field("wms.warehouse") || purchase["number"] != field("retail-supplier-orders.order") || purchase["quantity"] != field("retail-supplier-orders.units") {
		t.Fatal("ERP and supplier order disagree")
	}
}
