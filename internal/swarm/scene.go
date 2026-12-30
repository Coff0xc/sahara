package swarm

import (
	"github.com/Coff0xc/sahara/internal/bizsim"
)

// Revision orders activations and withdrawals, independently of catalog
// releases. A preview never crosses this boundary. Active=nil withdraws.
type SceneUpdate struct {
	Revision int           `json:"revision"`
	Unix     int64         `json:"unix"`
	Active   *bizsim.Scene `json:"active,omitempty"`
}

func (u SceneUpdate) Valid() bool {
	return u.Revision >= 0 && u.Unix >= 1577836800 && u.Unix < 4102444800 &&
		(u.Active == nil || u.Revision > 0 && u.Active.Validate() == nil && u.Active.StartUnix <= u.Unix)
}

type SceneReceipt struct {
	Revision int   `json:"revision"`
	Version  int   `json:"version"`
	Tick     int64 `json:"tick"`
}

func (r SceneReceipt) valid() bool {
	return r.Revision >= 0 && r.Version >= 0 && r.Version <= 2147483647 && r.Tick >= 0 && r.Tick <= 410244480 &&
		(r.Version == 0 && r.Tick == 0 || r.Version > 0 && r.Revision > 0)
}

// SceneGroup assigns each published view to its source of simulated load.
// Dedicated fulfillment ledgers do not use these projections.
func SceneGroup(item Service) string {
	switch item.ID {
	case "mes":
		return "manufacturing"
	case "wms":
		return "logistics"
	case "hospitality-service-desk", "itsm", "hr":
		return "support"
	}
	switch item.Group {
	case "factory", "machining", "additive", "electronics", "semiconductor", "textile", "automotive", "packaging", "metals", "mining", "paper", "ics", "historian", "production", "robotics", "maintenance", "process", "quality", "construction", "agriculture":
		return "manufacturing"
	case "logistics", "transport", "supply", "ports", "maritime", "rail", "aviation", "coldchain":
		return "logistics"
	case "hospitality":
		return "hospitality"
	case "gov", "healthcare", "education", "identity", "office":
		return "support"
	case "business", "finance", "retail", "payments", "internet", "media", "web3":
		return "commerce"
	case "fulfillment":
		return ""
	default:
		return "operations"
	}
}
