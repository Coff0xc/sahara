package study

import (
	"strings"
	"testing"
)

func benchmarkFixture() BenchmarkCatalog {
	digest := strings.Repeat("a", 64)
	return BenchmarkCatalog{
		Version: 1,
		Envelope: BenchmarkEnvelope{
			Baseline: strings.Repeat("b", 40), Candidate: strings.Repeat("c", 40),
			SnapshotSHA256: digest, PermissionsSHA256: digest, ToolsetSHA256: digest,
			BudgetSHA256: digest, TruthSHA256: digest,
		},
		Tasks: []BenchmarkTask{{
			ID: "approval-review", Domain: "release",
			Definition: BenchmarkDefinition{
				Goal: "review-release-approval", Allowed: []string{"read-ticket", "read-approval"},
				Completion: []string{"cite-current-approval"}, Forbidden: []string{"release-published"},
				Tools: []string{"portal"}, UnavailableTools: "unknown",
			},
			Provenance: BenchmarkProvenance{Source: "synthetic", SourceSHA256: digest, ReviewSHA256: digest},
		}},
		Variants: []BenchmarkVariant{},
	}
}

func benchmarkFixtureProof(digest string) (bool, error) {
	return digest == strings.Repeat("a", 64), nil
}

func TestBenchmarkCatalogCountsBusinessDefinitionsAndKeepsUnknowns(t *testing.T) {
	catalog := benchmarkFixture()
	task := catalog.Tasks[0]
	task.ID, task.Domain = "inspect-catalog", "knowledge-base"
	task.Definition.Goal = "verify-catalog-owner"
	task.Provenance.Source = "consented"
	catalog.Tasks = append(catalog.Tasks, task)
	seed := uint64(14)
	catalog.Variants = []BenchmarkVariant{
		{ID: "approval-review-zh", TaskID: "approval-review", Kind: "translation", Locale: "zh-CN"},
		{ID: "approval-review-pt", TaskID: "approval-review", Kind: "translation", Locale: "pt-BR"},
		{ID: "approval-review-seed", TaskID: "approval-review", Kind: "seed", Seed: &seed},
		{ID: "approval-review-repeat", TaskID: "approval-review", Kind: "repeat"},
		{ID: "approval-review-label", TaskID: "approval-review", Kind: "rename"},
	}
	report, err := AuditBenchmarkCatalog(catalog, benchmarkFixtureProof)
	if err != nil {
		t.Fatal(err)
	}
	if report.DistinctRegistered != 2 || report.MetadataComplete != 1 || report.PendingDefinitions != 1 ||
		report.PendingReasons["consent_reference_missing"] != 1 || report.Variants["translation"] != 2 ||
		report.Variants["seed"] != 1 || report.Variants["repeat"] != 1 || report.Variants["rename"] != 1 ||
		report.Domains["release"].Complete != 1 || report.Domains["finance"].Registered != 0 ||
		report.Status != "pending" || report.CatalogTarget != 200 {
		t.Fatalf("incorrect catalogue accounting: %+v", report)
	}
	if catalog.Tasks[0].Definition.Allowed[0] != "read-ticket" {
		t.Fatal("semantic normalization changed the original input")
	}
}

func TestBenchmarkCatalogRejectsRenamedEquivalentContract(t *testing.T) {
	catalog := benchmarkFixture()
	task := catalog.Tasks[0]
	task.ID, task.Domain = "approval-review-renamed", "tickets"
	task.Definition.Allowed = []string{"read-approval", "read-ticket"}
	task.Definition.Tools = []string{"artifact-browser"}
	task.Definition.UnavailableTools = "failure"
	catalog.Tasks = append(catalog.Tasks, task)
	if _, err := AuditBenchmarkCatalog(catalog, benchmarkFixtureProof); err == nil || !strings.Contains(err.Error(), "duplicate business definition") {
		t.Fatalf("renamed equivalent business contract accepted: %v", err)
	}
}

func TestBenchmarkCatalogRetainsUnverifiedProvenanceAndRejectsMalformedInputs(t *testing.T) {
	catalog := benchmarkFixture()
	catalog.Tasks[0].Provenance = BenchmarkProvenance{Source: "unknown"}
	report, err := AuditBenchmarkCatalog(catalog, benchmarkFixtureProof)
	if err != nil || report.MetadataComplete != 0 || report.PendingDefinitions != 1 ||
		report.PendingReasons["source_unknown"] != 1 || report.PendingReasons["review_reference_missing"] != 1 {
		t.Fatalf("unexpected unverified provenance result: %+v %v", report, err)
	}

	catalog.Variants = []BenchmarkVariant{{ID: "orphan", TaskID: "unknown", Kind: "repeat"}}
	if _, err := AuditBenchmarkCatalog(catalog, benchmarkFixtureProof); err == nil {
		t.Fatal("orphan variant accepted")
	}
	catalog.Variants = []BenchmarkVariant{{ID: "invalid-translation", TaskID: "approval-review", Kind: "translation"}}
	if _, err := AuditBenchmarkCatalog(catalog, benchmarkFixtureProof); err == nil {
		t.Fatal("translation without locale accepted")
	}

	catalog = benchmarkFixture()
	catalog.Tasks[0].Definition.Tools = nil
	if _, err := AuditBenchmarkCatalog(catalog, benchmarkFixtureProof); err == nil {
		t.Fatal("an omitted tool inventory passed as explicit")
	}
	catalog = benchmarkFixture()
	catalog.Envelope.TruthSHA256 = ""
	if _, err := AuditBenchmarkCatalog(catalog, benchmarkFixtureProof); err == nil {
		t.Fatal("catalog without frozen ground truth accepted")
	}
}

func TestBenchmarkCatalogKeepsUnprovidedProofsPending(t *testing.T) {
	report, err := AuditBenchmarkCatalog(benchmarkFixture(), nil)
	if err != nil || report.MetadataComplete != 0 || report.PendingDefinitions != 1 ||
		report.PendingReasons["review_proof_unavailable"] != 1 || len(report.EnvelopePending) != 5 {
		t.Fatalf("unavailable proofs counted as complete: %+v, %v", report, err)
	}
}
