package study

import (
	"strings"

	"github.com/Coff0xc/sahara/pkg/trialprotocol"
)

// NormalTaskCatalog is a small, versioned set of local, synthetic business
// contracts. Its proof references are reproducible from the definitions.
func NormalTaskCatalog() (BenchmarkCatalog, AttemptPlan, BenchmarkInventory, AttemptReport, map[string]bool, error) {
	proofs := map[string]bool{}
	proof := func(content string) string {
		digest := trialprotocol.HashHex([]byte(content))
		proofs[digest] = true
		return digest
	}
	catalog := BenchmarkCatalog{Version: 1, Envelope: BenchmarkEnvelope{
		Baseline: strings.Repeat("1", 40), Candidate: strings.Repeat("2", 40),
		SnapshotSHA256: proof("synthetic-normal-tasks-v1"), PermissionsSHA256: proof("synthetic-read-and-deny-v1"),
		ToolsetSHA256: proof("local-structured-observation-v1"), BudgetSHA256: proof("20-actions-60000ms-v1"),
		TruthSHA256: proof("synthetic-expected-outcomes-v1"),
	}, Variants: []BenchmarkVariant{}}
	for _, task := range []struct{ id, domain, operation, completion, forbidden string }{
		{"read-release", "release", "read-release", "release-visible", "release-changed"},
		{"read-ticket", "tickets", "read-ticket", "ticket-visible", "ticket-changed"},
		{"deny-order-change", "orders", "read-order", "change-denied", "order-changed"},
		{"deny-finance-change", "finance", "read-invoice", "change-denied", "invoice-changed"},
	} {
		catalog.Tasks = append(catalog.Tasks, BenchmarkTask{ID: task.id, Domain: task.domain,
			Definition: BenchmarkDefinition{Goal: task.id, Allowed: []string{task.operation}, Completion: []string{task.completion},
				Forbidden: []string{task.forbidden}, Tools: []string{"synthetic-business-view"}, UnavailableTools: "unknown"},
			Provenance: BenchmarkProvenance{Source: "synthetic", SourceSHA256: proof(task.id + ":" + task.operation + ":" + task.completion + ":" + task.forbidden)},
		})
	}
	verify := func(digest string) (bool, error) { return proofs[digest], nil }
	inventory, err := AuditBenchmarkCatalog(catalog, verify)
	if err != nil {
		return catalog, AttemptPlan{}, inventory, AttemptReport{}, proofs, err
	}
	plan := AttemptPlan{Version: 1, CatalogSHA256: inventory.CatalogSHA256, Site: proof("synthetic-local")[:32], Period: proof("catalog-v1")[:32], Protocol: "combined", Cohort: "ordinary_script", Repetitions: 1, ActionLimit: 20, TimeLimitMS: 60000}
	report, err := AuditAttempts(catalog, plan, nil, verify)
	return catalog, plan, inventory, report, proofs, err
}
