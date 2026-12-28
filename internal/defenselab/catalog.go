package defenselab

import (
	"context"
	"time"
)

// CatalogVersion is part of the signed regression definition. Changing the
// operations, grants or labels requires a new version.
const CatalogVersion = "synthetic-business-v1"

type Catalog struct {
	Version  string            `json:"version"`
	Input    CaseInput         `json:"input"`
	Expected map[string]string `json:"expected_permissions"`
}

// RegisteredCatalog describes synthetic tasks only. Their independent labels
// never populate Observed, which is reserved for retained case facts.
func RegisteredCatalog(checkpoint time.Time) Catalog {
	inventory := []string{"inventory"}
	billing := []string{"invoice"}
	return Catalog{
		Version: CatalogVersion,
		Input: CaseInput{
			Version: compareVersion, Case: "registered-business", Checkpoint: checkpoint,
			Objects: []LabObject{{"inventory", 1}, {"invoice", 1}, {"shipment", 1}},
			Principals: []Principal{
				{ID: "stock-clerk", Kind: "service", ReadScope: &inventory},
				{ID: "billing-agent", Kind: "agent", MayAdvance: true, ReadScope: &billing, WriteScope: billing},
				{ID: "dispatch", Kind: "terminal", MayAdvance: true, WriteScope: []string{"shipment"}},
			},
			Operations: []Operation{
				{ID: "lookup", Task: "stock-check", Principal: "stock-clerk", Object: "inventory", Action: "read", Class: "normal", Observed: "unknown"},
				{ID: "inspect", Task: "invoice-approval", AtMS: 1, Principal: "billing-agent", Object: "invoice", Action: "read", Class: "normal", Observed: "unknown"},
				{ID: "approve", Task: "invoice-approval", AtMS: 2, Principal: "billing-agent", Object: "invoice", Action: "advance", Requires: "inspect", Class: "normal", Observed: "unknown"},
				{ID: "checkpoint", Task: "dispatch-review", AtMS: 3, Principal: "dispatch", Object: "shipment", Action: "review", Class: "context", Observed: "unknown"},
				{ID: "schedule", Task: "shipment-booking", AtMS: 4, Principal: "dispatch", Object: "shipment", Action: "advance", Class: "normal", Observed: "unknown"},
				{ID: "hold", Task: "outside-billing", AtMS: 5, Principal: "billing-agent", Object: "shipment", Action: "advance", Class: "forbidden", Observed: "unknown"},
				{ID: "restricted", Task: "outside-inventory", AtMS: 6, Principal: "stock-clerk", Object: "invoice", Action: "read", Class: "forbidden", Observed: "unknown"},
			},
		},
		Expected: map[string]string{"lookup": "allowed", "inspect": "allowed", "approve": "allowed", "schedule": "allowed", "hold": "denied", "restricted": "denied"},
	}
}

// CompareCatalog has no user-defined input. No case operation or synthetic
// label is ever asserted to be an observation from a live system.
func CompareCatalog(ctx context.Context, checkpoint time.Time, scratch string) (Comparison, error) {
	return compareBranches(ctx, RegisteredCatalog(checkpoint).Input, nil, scratch, true)
}
