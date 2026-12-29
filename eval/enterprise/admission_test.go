package main

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/enterprise"
)

func TestAdmissionLinkedRecheck(t *testing.T) {
	var out bytes.Buffer
	if runRegression([]string{"freeze"}, nil, &out) != 0 {
		t.Fatal("freeze")
	}
	frozen := bytes.Clone(out.Bytes())
	var input enterprise.RegressionBaseline
	if json.Unmarshal(frozen, &input) != nil {
		t.Fatal("frozen archive")
	}
	args := []string{"shipment-review", input.SHA, input.Site, input.Review}
	validate := func(data []byte) admissionCheck {
		t.Helper()
		out.Reset()
		if code := runAdmission(args, bytes.NewReader(data), &out); code != 1 {
			t.Fatalf("missing independent evidence exit=%d", code)
		}
		var r admissionCheck
		if json.Unmarshal(out.Bytes(), &r) != nil || r.Authorized || r.VerifiedClients != 0 || r.Resources != 1045 || r.Passed != 12 || len(r.Value.Lines) != 2 || !r.Trial.Purged || r.Decision != "keep_catalog" {
			t.Fatal("unsafe admission")
		}
		for _, reason := range []string{"independent_template_client_required", "candidate_value_missing", "candidate_signed_cases_missing", "trusted_current_revision_required", "independent_field_review_required"} {
			if !slices.Contains(r.Blockers, reason) {
				t.Fatal("missing reason", reason)
			}
		}
		return r
	}
	valid := validate(frozen)
	if !valid.Local || !valid.Regression.Pass || valid.Value.Decision != "no_dominant_line" {
		t.Fatal("local replay")
	}
	t.Logf("resources=%d checks=%d valuation=%s signed=%d local=%t held=%d", valid.Resources, valid.Passed, valid.Value.Decision, valid.Regression.Purchase+valid.Regression.Artifact, valid.Local, len(valid.Blockers))
	input.Items[0].Delivery.Receipt = nil
	stale, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	missing := validate(stale)
	if missing.Local || missing.Regression.Pass || !slices.Contains(missing.Blockers, "regression_failed") {
		t.Fatal("missing receipt did not block")
	}
	for _, bad := range [][]string{
		{"other", input.SHA, input.Site, input.Review},
		{"shipment-review", strings.Repeat("0", 64), input.Site, input.Review},
		{"shipment-review", input.SHA, input.Site, input.Site},
	} {
		out.Reset()
		if runAdmission(bad, bytes.NewReader(frozen), &out) != 2 || out.Len() != 0 {
			t.Fatal("untrusted admission input")
		}
	}
	out.Reset()
	if runAdmission(args, strings.NewReader(`{"verified_client":true,"source":"synthetic","field_authorized":true}`), &out) != 2 || out.Len() != 0 {
		t.Fatal("unverified summary accepted")
	}
}
