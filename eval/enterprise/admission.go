package main

import (
	"bytes"
	"encoding/json"
	"io"

	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/Coff0xc/sahara/internal/swarm"
)

type admissionCheck struct {
	Source          string                          `json:"source"`
	Trial           enterprise.AdmissionTrial       `json:"local_trial"`
	Catalog         string                          `json:"catalog_sha256"`
	Resources       int                             `json:"resources"`
	VerifiedClients int                             `json:"catalog_verified_clients"`
	Passed          int                             `json:"baseline_business_checks_passed"`
	Value           enterprise.AdmissionValueResult `json:"existing_lines"`
	Regression      enterprise.RegressionReport     `json:"frozen_regression"`
	Local           bool                            `json:"local_rehearsal_passed"`
	Decision        string                          `json:"decision"`
	Blockers        []string                        `json:"blockers"`
	Authorized      bool                            `json:"field_authorized"`
}

// Admission is an evaluation, never a provisioning command. A current
// library-wide success cannot stand in for a candidate-specific client
// result, accepted cases or independent task costs.
func evaluateAdmission(trial enterprise.AdmissionTrial, catalog capabilityCatalog, value enterprise.AdmissionValueResult, reg enterprise.RegressionReport) admissionCheck {
	out := admissionCheck{Source: "synthetic", Trial: trial, Catalog: catalog.Digest, Resources: catalog.ResourceCount, VerifiedClients: catalog.VerifiedClients, Value: value, Regression: reg, Decision: "keep_catalog", Blockers: []string{}}
	block := func(name string) { out.Blockers = append(out.Blockers, name) }
	for _, item := range catalog.Cases {
		if item.Passed {
			out.Passed++
		}
	}
	if !catalog.Baseline || len(catalog.Failures) != 0 || len(catalog.Cases) != 12 || out.Passed != 12 {
		block("catalog_or_controls_changed")
	}
	if value.Decision == "insufficient" {
		block("incomplete_task_value")
	}
	if !reg.Pass || reg.Purchase < 6 || reg.Artifact < 6 || reg.Changed != 0 || reg.Blocked != 0 {
		block("regression_failed")
	}
	if !trial.Positive.Visible || trial.Negative.Visible || trial.Expired.Visible || !trial.Restored || trial.Reactivated || !trial.Purged {
		block("lifecycle_incomplete")
	}
	out.Local = len(out.Blockers) == 0
	if value.Preferred != "" && out.Local {
		out.Decision = "deepen_existing"
	}
	// E30's resource catalog currently has no client-to-template approval
	// binding. Never infer a verified template from a resource's group name.
	block("independent_template_client_required")
	if !reg.Current {
		block("trusted_current_revision_required")
	}
	candidateCases := 0
	for _, item := range reg.Items {
		if item.Template == trial.Template && item.Status == "unchanged" && item.Basis != "" {
			candidateCases++
		}
	}
	if candidateCases == 0 {
		block("candidate_signed_cases_missing")
	}
	candidateTasks := 0
	for _, item := range value.Lines {
		if item.Template == trial.Template && item.PerClose != nil {
			candidateTasks += item.Tasks
		}
	}
	if candidateTasks == 0 {
		block("candidate_value_missing")
	}
	if !reg.Authorized || !catalog.Authorized {
		block("independent_field_review_required")
	}
	return out
}

// Input must be the original signed E39 material. Reports or self-asserted
// acceptance flags are deliberately not an input format.
func runAdmission(args []string, in io.Reader, out io.Writer) int {
	if len(args) != 4 || (args[0] != "shipment-review" && args[0] != "training-review") {
		return 2
	}
	var audit bytes.Buffer
	var result enterprise.RegressionReport
	if runRegression([]string{"verify", args[1], args[2], args[3]}, in, &audit) == 2 || json.Unmarshal(audit.Bytes(), &result) != nil {
		return 2
	}
	catalog := buildCapabilityCatalog(swarm.Catalog)
	var err error
	catalog.Cases, err = enterprise.CapabilityCases()
	if err != nil {
		return 2
	}
	batch, err := enterprise.SyntheticValueBatch()
	if err != nil {
		return 2
	}
	value, err := enterprise.CompareAdmissionValue(batch)
	if err != nil {
		return 2
	}
	trial, err := enterprise.RunTemplateTrial(args[0])
	if err != nil {
		return 2
	}
	report := evaluateAdmission(trial, catalog, value, result)
	if json.NewEncoder(out).Encode(report) != nil {
		return 2
	}
	if len(report.Blockers) != 0 {
		return 1
	}
	return 0
}
