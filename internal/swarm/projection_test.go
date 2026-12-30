package swarm

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/bizsim"
)

func projectionPlan(demand, capacity int) bizsim.Scene {
	s := bizsim.Scene{Version: 23, Seed: 615, StartUnix: 1800000000, TickSeconds: 30}
	for _, g := range []string{"commerce", "manufacturing", "support", "hospitality", "operations", "logistics"} {
		s.Industries = append(s.Industries, bizsim.Industry{Group: g, Demand: demand, Capacity: capacity})
		s.Events = append(s.Events, bizsim.SceneEvent{Group: g, Tick: 2, Duration: 6, Kind: "slowdown", Percent: 60})
	}
	return s
}

func projectionRead(t *testing.T, item Service, lang string, s bizsim.Scene, tick int64) (map[string]any, bool) {
	t.Helper()
	raw, err := RenderSceneQuery(item, lang, "", s, time.Unix(s.StartUnix+tick*int64(s.TickSeconds), 0))
	var r map[string]any
	if err != nil || json.Unmarshal([]byte(raw), &r) != nil {
		t.Fatalf("%s: %v %s", item.ID, err, raw)
	}
	projected := r["simulation"].(map[string]any)["projected"].(bool)
	delete(r, "simulation")
	return r, projected
}

func TestProjectionCoverage(t *testing.T) {
	groups := map[string]int{}
	changed, dynamic := 0, 0
	s := projectionPlan(83, 52)
	for _, item := range Catalog {
		if item.Group == "fulfillment" || item.ID == "git" {
			continue
		}
		var original map[string]any
		if err := json.Unmarshal([]byte(Render(item, "en")), &original); err != nil {
			t.Fatal(err)
		}
		seen, varies := false, false
		var first map[string]any
		for _, tick := range []int64{0, 4, 12, 72, 144, 720, 60000000} {
			row, projected := projectionRead(t, item, "en", s, tick)
			if projected == reflect.DeepEqual(original, row) || !reflect.DeepEqual(original["snapshot"], row["snapshot"]) {
				t.Fatalf("incorrect projection marker or source metadata %s tick %d", item.ID, tick)
			}
			seen = seen || projected
			if first == nil {
				first = row
			} else if !reflect.DeepEqual(first, row) {
				varies = true
			}
			if tick == 4 {
				delete(row, "snapshot")
				for _, lang := range languages {
					other, ok := projectionRead(t, item, lang, s, tick)
					delete(other, "snapshot")
					if ok != projected || !reflect.DeepEqual(other, row) {
						t.Fatalf("language or read order affected %s/%s", item.ID, lang)
					}
				}
			}
		}
		if seen {
			groups[item.Group]++
			changed++
		}
		if varies {
			dynamic++
		}
		if !varies && seen {
			t.Logf("same within scene: %s", item.ID)
		}
		if !seen && len((projectionFrame{}).values(item)) != 0 {
			t.Logf("baseline match: %s", item.ID)
		}
	}
	t.Logf("%d catalog groups, %d IDs changed from snapshot, %d IDs varied within scene: %v", len(groups), changed, dynamic, groups)
	if len(groups) < 86 || changed < 532 || dynamic < 526 {
		t.Fatal("lost projection coverage")
	}
}

func TestProjectionLinkedViews(t *testing.T) {
	for _, s := range []bizsim.Scene{projectionPlan(5, 100), projectionPlan(100, 50), projectionPlan(60, 68)} {
		previous := map[string]float64{}
		for _, tick := range []int64{0, 1, 2, 5, 7, 8, 9, 24, 143, 144, 145, 60000000} {
			records := map[string]map[string]any{}
			n := func(path string) float64 {
				t.Helper()
				parts := strings.Split(path, ".")
				id := parts[0]
				if records[id] == nil {
					item, ok := Lookup(id)
					if !ok {
						t.Fatal(id)
					}
					records[id], _ = projectionRead(t, item, "ja", s, tick)
				}
				var x any = records[id]
				for _, key := range parts[1:] {
					if rows, ok := x.([]any); ok {
						x = rows[0]
					}
					x = x.(map[string]any)[key]
				}
				return x.(float64)
			}
			check := func(name string, got, want float64) {
				t.Helper()
				if got != want {
					t.Fatalf("%s tick %d: %v != %v", name, tick, got, want)
				}
			}
			check("channel total", n("internet-traffic-channels.sessions"), n("internet-traffic-channels.sources.search")+n("internet-traffic-channels.sources.direct")+n("internet-traffic-channels.sources.referral"))
			check("checkout", n("retail-pos-checkouts.receipts"), n("retail-basket-analysis.baskets"))
			check("sales", n("retail-sales-summary.amount_cny"), n("retail-pos-checkouts.receipts")*n("retail-sales-summary.average_cny"))
			check("visits", n("healthcare-visit-counts.visits.scheduled"), n("healthcare-clinic-slots.scheduled"))
			check("students", n("education-enrollment.total"), n("education-enrollment.students.full_time")+n("education-enrollment.students.part_time"))
			check("hotel", n("hospitality-occupancy-trends.sold_rooms"), n("hospitality-room-inventory.rooms.occupied"))
			check("reservations", n("hospitality-booking-summary.reservations.confirmed"), n("hospitality-room-inventory.rooms.occupied")+n("hospitality-checkin-counts.remaining"))
			check("tickets", n("gov-service-requests.requests"), n("gov-service-requests.pending")+n("gov-service-requests.closed"))
			check("queue", n("gov-service-requests.pending"), float64(s.At("support", tick).Backlog))
			check("money", n("finance-clearing-batches.amounts.credit"), n("payments-amounts.digital_cny")+n("payments-amounts.counter_cny"))
			check("settled", n("finance-reconciliation.matched"), n("payments-settlement.posted"))
			check("fees", n("payments-fees.gross_cny"), n("payments-fees.fee_cny")+n("payments-fees.net_cny"))
			check("batch", n("mes.lines.units"), n("factory-quality-inspections.inspected"))
			check("shifts", n("mes.lines.units"), n("production-shift-log.shift_a")+n("production-shift-log.shift_b"))
			check("cartons", n("factory-production-output.accepted"), 10*n("production-packing.full_cartons")+n("production-packing.loose_units"))
			check("manifest", n("logistics-shipment-batches.parcels"), n("logistics-manifest-review.verified")+n("logistics-manifest-review.awaiting_review"))
			check("packing", n("logistics-shipment-batches.parcels"), n("supply-packing.pallets")*n("supply-packing.parcels_per_pallet"))
			check("truck assignment", n("logistics-shipment-batches.parcels"), n("supply-dispatch.first_truck")+n("supply-dispatch.second_truck"))
			scans := n("logistics-parcel-tracking.events")
			check("scans", scans, float64(len(records["logistics-parcel-tracking"]["phases"].([]any))))
			if scans > 1 && (n("logistics-manifest-review.awaiting_review") != 0 || n("logistics-shipment-batches.parcels") != 108) {
				t.Fatalf("released unsealed shipment tick %d", tick)
			}
			check("cold cargo", n("coldchain-consignment.reefer_units"), n("maritime-cargo.refrigerated_boxes"))
			check("vessel", n("maritime-manifest.containers"), n("maritime-cargo.refrigerated_boxes")+n("maritime-cargo.dry_boxes"))
			check("loggers", n("coldchain-sensors.loggers"), 2*n("coldchain-consignment.reefer_units"))
			check("temperature samples", n("coldchain-readings.total_samples"), n("coldchain-sensors.loggers")*n("coldchain-readings.readings_per_logger"))
			check("handover", n("coldchain-consignment.lots"), n("coldchain-handover.accepted_lots")+n("coldchain-handover.lots_on_hold"))
			check("traceability", n("quality-traceability.serialized_units"), n("factory-production-output.produced"))
			check("rail", n("rail-departure.departed_trains"), n("rail-arrival.arrived_trains")+n("rail-arrival.in_transit"))
			check("boards", n("electronics-boards.panels")*4, n("electronics-shipment.shippable_boards")+n("electronics-shipment.withheld"))
			check("packing rate", n("packaging-run.packs_filled"), n("packaging-throughput.productive_minutes")*n("packaging-throughput.packs_per_min"))
			check("ore throughput", n("mining-ore.ore_t"), n("mining-crusher.throughput_t_h")*n("mining-crusher.crushing_hours"))
			check("replicas", n("mesh-proxies.sidecars"), n("k8s-services.endpoints"))
			check("regions", n("cloud-load-balancers.backends.total"), n("cloudops-zone-spread.west_a")+n("cloudops-zone-spread.west_b"))
			check("cost", n("cloud-billing-estimate.costs.total"), n("cloudops-spend.spent_cny"))
			check("stream", n("messaging-publishers.messages_in"), n("streaming-late.late")+n("streaming-late.on_time"))
			check("GPU", n("compute-gpu-allocation.slots.busy"), 8*n("compute-job-queue.running"))
			check("grid", n("energy-grid-load.load_kw.actual"), n("grid-feeders.north_kw")+n("grid-feeders.south_kw"))
			if n("healthcare-clinic-slots.scheduled") > n("healthcare-clinic-slots.slots") ||
				n("healthcare-visit-counts.visits.completed")+n("healthcare-visit-counts.no_shows") > n("healthcare-clinic-slots.scheduled") ||
				n("education-enrollment.total") > n("education-exam-sessions.seats") ||
				n("factory-production-output.produced") > n("factory-work-orders.target_units") ||
				n("retail-sales-summary.receipts") > n("internet-traffic-channels.sessions") ||
				n("cloudops-spend.spent_cny") > n("cloudops-spend.budget_cny") {
				t.Fatal("capacity exceeded", tick)
			}
			for _, field := range []string{"mes.lines.units", "retail-sales-summary.receipts", "education-enrollment.total", "healthcare-visit-counts.visits.completed", "hospitality-checkin-counts.arrived", "gov-service-requests.closed", "finance-reconciliation.matched", "logistics-manifest-review.verified", "web3-chain-head.height"} {
				if value := n(field); value < previous[field] {
					t.Fatalf("%s decreased at %d", field, tick)
				} else {
					previous[field] = value
				}
			}
		}
	}
}
