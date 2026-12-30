package bizsim

import (
	"crypto/sha256"
	"encoding/hex"
	"maps"
	"slices"
	"strconv"
	"strings"
)

// LinkedRoute describes a local handoff, never a network destination.
// State is the terminal state required on the source record.
type LinkedRoute struct {
	From  string `json:"from"`
	To    string `json:"to"`
	State string `json:"state"`
	Label string `json:"label"`
}

// Each target has exactly one source resource. The workspace's per-resource
// limit therefore bounds pending handoffs without a second queue or cursor.
var linkedRoutes = []LinkedRoute{
	{"production-backlog", "production-lot-transfer", "completed", "整批完工后生成转运单"},
	{"production-lot-transfer", "quality-inspection-plan", "received", "转运签收后生成整批检验单"},
	{"production-work-cell", "quality-surface", "completed", "工序完工后转外观检测"},
	{"electronics-reflow", "electronics-optical", "completed", "过板完成后转光学检测"},
	{"retail-stock-movement", "supply-replenishment", "received", "调拨签收后按原发出仓缺口补回同货品"},
	{"supply-replenishment", "logistics-manifest-review", "ready", "补货备齐后生成发往原仓区的装运清单"},
	{"retail-returns-desk", "supply-returns", "isolated", "隔离退货转逆向物流"},
	{"supply-allocation", "supply-packing", "released", "配货全部发料后转装箱"},
	{"supply-packing", "supply-dispatch", "packed", "装箱复核通过后生成发运交接单"},
	{"gov-civic-appointments", "gov-permit-register", "completed", "预约办结后按每个名额登记一件事项"},
	{"gov-permit-register", "gov-records-archive", "registered", "事项登记后按一件一卷归档"},
	{"healthcare-clinic-slots", "healthcare-visit-counts", "completed", "预约履约后按名额汇总服务人次"},
	{"backup-database", "backup-checks", "sealed", "备份封存后逐份复核可读性"},
	{"warehouse-extract", "warehouse-cleanse", "delivered", "抽取批次签收后转清洗"},
	{roomInventory, "hospitality-linen-inventory", "ready", "退房清扫完成后每间交接一套布草"},
}

// LinkedRoutes returns the same compiled relations used for reconstruction.
// Callers must still filter for the services published in their own scope.
func LinkedRoutes() []LinkedRoute { return slices.Clone(linkedRoutes) }

var linkedByTarget = make(map[string]LinkedRoute)
var linkedTargets = make(map[string]string)

func init() {
	for _, route := range linkedRoutes {
		if linkedByTarget[route.To].From != "" || linkedTargets[route.From] != "" {
			panic("bizsim: ambiguous handoff " + route.From)
		}
		linkedByTarget[route.To] = route
		linkedTargets[route.From] = route.To
	}
	for start := range linkedTargets {
		for at := linkedTargets[start]; at != ""; at = linkedTargets[at] {
			if at == start {
				panic("bizsim: cyclic handoff " + start)
			}
		}
	}
	for target := range linkedByTarget {
		var sources []string
		for at := linkedByTarget[target].From; at != ""; at = linkedByTarget[at].From {
			sources = append(sources, at)
		}
		RegisterDerivationSources(target, sources...)
	}
	RegisterDeriver(deriveLinked, slices.Collect(maps.Keys(linkedByTarget))...)
}

// A revision, request key, scene clock or viewing node is not part of
// business identity. A serviced handoff always supersedes its virtual row.
func linkedID(source Record, target string) string {
	digest := sha256.Sum256([]byte(source.Resource + "\x00" + source.ID + "\x00" + target))
	return "LINK-" + hex.EncodeToString(digest[:16])
}

func linkedQuantity(source Record) int {
	if source.Resource == roomInventory {
		// A completed room turnover produces one set even for a multi-night stay.
		return 1
	}
	return source.Quantity
}

// Carry only closed business facts. In particular, target seed defaults
// must never substitute a different item or bin for a signed transfer.
func linkedFields(r Record) (map[string]string, bool) {
	out := map[string]string{}
	pick := func(key string, allowed ...string) bool {
		value := r.Fields[key]
		if !slices.Contains(allowed, value) {
			return false
		}
		out[key] = value
		return true
	}
	number := func(key string, min, max int) bool {
		value := r.Fields[key]
		n, err := strconv.Atoi(value)
		if err != nil || n < min || n > max || strconv.Itoa(n) != value {
			return false
		}
		out[key] = value
		return true
	}
	complete := r.Fields["processed"] == strconv.Itoa(r.Quantity) && r.Fields["remaining"] == "0"
	zone := func() bool { return pick("zone", "常规区", "周转区") }
	slot := func() bool { return pick("slot", "第一场", "第二场", "第三场") }
	packing := func() bool { return zone() && pick("pick", "整单清单", "合并清单") }
	switch r.Resource {
	case "production-work-cell", "production-backlog":
		return out, complete
	case "electronics-reflow":
		return out, complete && number("passes", 2*r.Quantity, 2*r.Quantity)
	case "production-lot-transfer":
		return out, true
	case "retail-stock-movement", "supply-replenishment":
		return out, complete && pick("sku", "A-12", "B-14", "C-16") && zone()
	case "retail-returns-desk":
		return out, pick("condition", "包装破损", "待鉴别")
	case "supply-allocation":
		return out, complete && packing()
	case "supply-packing":
		if r.Fields["source_id"] != "" && !packing() {
			return nil, false
		}
		if !pick("pack_size", "6", "12", "24") {
			return nil, false
		}
		size, _ := strconv.Atoi(out["pack_size"])
		count := (r.Quantity + size - 1) / size
		return out, number("counted", count, count)
	case "gov-civic-appointments", "healthcare-clinic-slots":
		return out, slot()
	case "gov-permit-register":
		return out, (r.Fields["source_id"] == "" || slot()) && pick("docs", "齐全")
	case "backup-database":
		return out, complete && number("copies", 1, 3) && number("retention_days", 7, 90)
	case "warehouse-extract":
		return out, complete && pick("order", "顺序", "并行") && number("confirmed", r.Quantity, r.Quantity)
	case roomInventory:
		return out, pick("room_type", "standard", "suite")
	}
	return nil, false
}

func sameLinkedFields(fields, expected map[string]string) bool {
	for k, v := range expected {
		if fields[k] != v {
			return false
		}
	}
	return true
}

// Only committed terminal facts can transfer quantity. For a second hop,
// verify the persisted parent chain before forwarding an earlier handoff.
func linkedSource(source Record, route LinkedRoute, byKey map[[2]string]Record) bool {
	for {
		if !businessToken.MatchString(source.ID) || source.Resource != route.From || source.State != route.State || source.Quantity < 1 ||
			source.Revision < 2 || len(source.NextActions) != 0 {
			return false
		}
		if !strings.HasPrefix(source.ID, "LINK-") {
			return source.Fields["source_resource"] == "" && source.Fields["source_id"] == ""
		}
		parent, ok := byKey[[2]string{source.Fields["source_resource"], source.Fields["source_id"]}]
		if !ok || linkedID(parent, source.Resource) != source.ID || linkedQuantity(parent) != source.Quantity {
			return false
		}
		inherited, valid := linkedFields(parent)
		if !valid || !sameLinkedFields(source.Fields, inherited) {
			return false
		}
		route = linkedByTarget[source.Resource]
		source = parent
	}
}

func deriveLinked(ctx Context, facts []Record) []Record {
	route, ok := linkedByTarget[ctx.Resource]
	if !ok {
		return nil
	}
	// Index only this chain's ancestors and the persisted destination.
	// Other business domains may have hundreds of unrelated records.
	resources := map[string]bool{ctx.Resource: true}
	for parent := linkedByTarget[route.From].From; parent != ""; parent = linkedByTarget[parent].From {
		resources[parent] = true
	}
	byKey := make(map[[2]string]Record)
	for _, r := range facts {
		if resources[r.Resource] {
			byKey[[2]string{r.Resource, r.ID}] = r
		}
	}
	var rows []Record
	for _, source := range facts {
		if source.Resource != route.From || !linkedSource(source, route, byKey) {
			continue
		}
		id := linkedID(source, ctx.Resource)
		if _, exists := byKey[[2]string{ctx.Resource, id}]; exists {
			continue
		}
		fields, valid := linkedFields(source)
		if !valid {
			continue
		}
		if next, ok := Derived(ctx, source, id, linkedQuantity(source)); ok {
			maps.Copy(next.Fields, fields)
			rows = append(rows, next)
		}
	}
	return rows
}
