package control

import (
	"slices"
	"sync"

	"github.com/Coff0xc/sahara/internal/bizsim"
	"github.com/Coff0xc/sahara/internal/swarm"
)

type swarmBusinessProfile struct {
	Object   string   `json:"object"`
	Unit     string   `json:"unit"`
	Capacity int      `json:"capacity"`
	Steps    []string `json:"steps"`
}

// Metadata is compiled into the local catalog. No customer records, runtime
// counts, tenant identifiers or workspace codes are exposed here.
var swarmBusinessProfiles = sync.OnceValue(func() map[string]swarmBusinessProfile {
	profiles := make(map[string]swarmBusinessProfile)
	for _, item := range swarm.Catalog {
		if !bizsim.Registered(item.ID) {
			continue
		}
		var p swarmBusinessProfile
		if recipe, ok := bizsim.Profile(item.ID); ok {
			p.Object, p.Unit, p.Capacity = recipe.Object, recipe.Unit, recipe.Capacity
			for _, step := range recipe.Steps {
				if !slices.Contains(p.Steps, step.Label) {
					p.Steps = append(p.Steps, step.Label)
				}
			}
		} else {
			// Legacy reducers have per-warehouse or per-room limits instead
			// of a single recipe capacity. Leave that field at zero.
			switch bizsim.Canonical(item.ID) {
			case "factory-production-output", "machining-jobs", "electronics-boards", "automotive-sequence":
				p = swarmBusinessProfile{"生产批次", "件", 0, []string{"投产", "质检", "返修", "复检", "入库", "出库"}}
			case "logistics-shipment-batches", "coldchain-consignment":
				p = swarmBusinessProfile{"托运单", "件", 0, []string{"建单", "配车", "发车", "交接", "签收", "异常登记", "异常处理"}}
			case "hospitality-room-inventory":
				p = swarmBusinessProfile{"客房预订", "晚", 0, []string{"预订", "分房", "入住", "续住", "退房", "清扫", "取消"}}
			case "hospitality-service-desk", "gov-service-requests":
				p = swarmBusinessProfile{"服务工单", "件", 0, []string{"受理", "分派", "升级", "解决", "回访", "重开"}}
			default:
				continue
			}
		}
		profiles[item.ID] = p
	}
	return profiles
})

const shipmentTarget = "logistics-shipment-batches"

// The original dispatch adapter derives a freight record on each committed
// ship, including partial shipments. It is not a terminal-state recipe.
func swarmBusinessRoutes() []bizsim.LinkedRoute {
	routes := bizsim.LinkedRoutes()
	for _, from := range []string{"factory-production-output", "machining-jobs", "electronics-boards", "automotive-sequence"} {
		routes = append(routes, bizsim.LinkedRoute{From: from, To: shipmentTarget, Label: "每次出库后按实际出库量生成托运单"})
	}
	return slices.DeleteFunc(routes, func(route bizsim.LinkedRoute) bool {
		return !bizsim.Registered(route.From) || !bizsim.Registered(route.To)
	})
}

type swarmAutoTemplate struct {
	Industry  string   `json:"industry"`
	Minimum   int      `json:"minimum"`
	Services  []string `json:"services"`
	Chain     []string `json:"chain"`
	Available bool     `json:"available"`
}

var swarmAutoGroups = []string{"manufacturing", "logistics", "hospitality", "support", "commerce", "operations"}

const swarmAutoMinimum = 5 // access, office, primary, downstream, metrics

func swarmAutoTemplates() []swarmAutoTemplate {
	routes := swarmBusinessRoutes()
	templates := make([]swarmAutoTemplate, 0, len(swarmAutoGroups))
	for _, group := range swarmAutoGroups {
		ids := swarmAutoServices(group)
		core := swarmAutoCores[group]
		t := swarmAutoTemplate{Industry: group, Minimum: swarmAutoMinimum, Services: ids, Chain: []string{core[0], core[1]}}
		t.Available = swarm.Valid(ids) && slices.ContainsFunc(routes, func(r bizsim.LinkedRoute) bool { return r.From == core[0] && r.To == core[1] })
		templates = append(templates, t)
	}
	return templates
}
