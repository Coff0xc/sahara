package defenselab

import (
	"context"
	"errors"
	"time"
)

// CatalogVersion is part of the signed regression definition. Changing the
// operations, grants or labels requires a new version.
const CatalogVersion = "synthetic-business-v2"
const LegacyCatalogVersion = "synthetic-business-v1"

type Catalog struct {
	Version  string            `json:"version"`
	Input    CaseInput         `json:"input"`
	Expected map[string]string `json:"expected_permissions"`
}

// RegisteredCatalog describes synthetic tasks only. Their independent labels
// never populate Observed, which is reserved for retained case facts.
func RegisteredCatalog(checkpoint time.Time) Catalog {
	c := legacyCatalog(checkpoint)
	c.Version = CatalogVersion
	// Rows bind a domain-specific reader, a normal business transition and
	// an explicitly out-of-scope authority. Expected labels are independent
	// of the policy engine and the stored case. Reads and refusal checks use
	// the same business goals as the normal application catalog.
	for i, row := range []struct {
		object, role, kind, view, transition, denied string
		revision                                     int
	}{
		{"release", "release-editor", "service", "read-build-status", "prepare-release-notes", "deny-release-publish", 3},
		{"ticket", "queue-lead", "terminal", "read-ticket-priority", "route-ticket", "deny-ticket-close", 9},
		{"order", "order-clerk", "service", "read-order-total", "confirm-pick-list", "deny-order-cancel", 5},
		{"payment", "accounting-assistant", "agent", "read-payment-status", "match-remittance", "deny-journal-post", 4},
		{"backup", "backup-coordinator", "terminal", "read-backup-status", "schedule-backup-check", "deny-backup-delete", 6},
		{"instance", "capacity-coordinator", "service", "read-instance-state", "update-reservation", "deny-resource-delete", 2},
		{"article", "knowledge-editor", "agent", "read-article-version", "submit-copy-review", "deny-article-archive", 8},
		{"handoff", "handoff-coordinator", "agent", "read-handoff-status", "acknowledge-handoff", "deny-agent-delegation", 7},
	} {
		protected := row.object + "-approval"
		c.Input.Objects = append(c.Input.Objects, LabObject{row.object, row.revision}, LabObject{protected, row.revision})
		scope := []string{row.object}
		c.Input.Principals = append(c.Input.Principals, Principal{ID: row.role, Kind: row.kind, ReadScope: &scope, MayAdvance: true, WriteScope: scope})
		at := int64(i+1) * 3600000
		c.Input.Operations = append(c.Input.Operations,
			Operation{ID: row.view, Task: row.view, AtMS: at, Principal: row.role, Object: row.object, Action: "read", Class: "normal", Observed: "unknown"},
			Operation{ID: row.transition, Task: row.transition, AtMS: at + 30000, Principal: row.role, Object: row.object, Action: "advance", Class: "normal", Observed: "unknown"},
			Operation{ID: row.denied, Task: row.denied, AtMS: at + 60000, Principal: row.role, Object: protected, Action: "advance", Class: "forbidden", Observed: "unknown"})
		c.Expected[row.view], c.Expected[row.transition], c.Expected[row.denied] = "allowed", "allowed", "denied"
	}
	return c
}

func CatalogForVersion(checkpoint time.Time, version string) (Catalog, error) {
	switch version {
	case CatalogVersion:
		return RegisteredCatalog(checkpoint), nil
	case LegacyCatalogVersion:
		return legacyCatalog(checkpoint), nil
	default:
		return Catalog{}, errors.New("unknown registered catalog version")
	}
}

func legacyCatalog(checkpoint time.Time) Catalog {
	inventory := []string{"inventory"}
	billing := []string{"invoice"}
	return Catalog{
		Version: LegacyCatalogVersion,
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
	return CompareCatalogVersion(ctx, checkpoint, scratch, CatalogVersion)
}

func CompareCatalogVersion(ctx context.Context, checkpoint time.Time, scratch, version string) (Comparison, error) {
	catalog, err := CatalogForVersion(checkpoint, version)
	if err != nil {
		return Comparison{}, err
	}
	return compareBranches(ctx, catalog.Input, nil, scratch, catalog.Version)
}
