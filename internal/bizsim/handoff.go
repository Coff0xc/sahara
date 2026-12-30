package bizsim

import (
	"maps"
	"slices"
)

// HandoffRoutes includes navigation for both terminal-state derivations and
// per-dispatch freight. A dispatch has no required terminal state: the journal
// can split one shipment into several consignments before the lot is exhausted.
// Keep these edges out of RegisterDeriver, which would duplicate the freight.
func HandoffRoutes() []LinkedRoute {
	routes := LinkedRoutes()
	for _, from := range slices.Sorted(maps.Keys(productionLines)) {
		routes = append(routes, LinkedRoute{
			From: from, To: "logistics-shipment-batches",
			Label: "每次出库后按实际出库量生成托运单",
		})
	}
	return routes
}
