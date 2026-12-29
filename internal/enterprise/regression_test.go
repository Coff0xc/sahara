package enterprise

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"
)

const frozenRegressionSHA = "da87e0fa4858b5e30cf44e66894624df0a9c25508fbfac40e0fc6939200e2dec"

func TestRegressionFreeze(t *testing.T) {
	p, k := deliveryKeys(t)
	q, a := deliveryKeys(t)
	frozen, err := FreezeRegression(t.Context(), k, a)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(frozen)
	if err != nil || len(frozen.Items) != 12 || !frozen.Plan.Valid() {
		t.Fatal("invalid materials", err)
	}
	t.Logf("signed positive controls=%d bytes=%d pin=%s", len(frozen.Items), len(raw), frozen.SHA)
	trust := RegressionTrust{frozenRegressionSHA, p, q}
	report, err := CheckRegression(t.Context(), frozen, trust, RegressionClock(), nil)
	if err != nil || !report.Pass || report.Purchase != 6 || report.Artifact != 6 || report.Current || report.Authorized {
		t.Fatal("offline report", err, report)
	}
	for _, r := range report.Items {
		if r.Normal == nil || *r.Normal != 19 || r.Lost == nil || *r.Lost != 0 || r.Check == nil || r.Check.First != nil || r.Basis == "" {
			t.Fatal("control report", r)
		}
	}
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := CheckRegression(cancelled, frozen, trust, RegressionClock(), nil); !errors.Is(err, context.Canceled) {
		t.Fatal("aborted run")
	}
	if exp, err := CheckRegression(t.Context(), frozen, trust, time.UnixMilli(report.Until), nil); err != nil || exp.Pass || exp.Blocked != 12 || exp.Items[0].Status != "expired" {
		t.Fatal("expiry", exp, err)
	}
	copyBefore := digest(frozen)
	for _, tc := range []struct {
		name, status string
		edit         func(*RegressionBaseline)
	}{
		{"missing", "missing", func(b *RegressionBaseline) { b.Items[0].Delivery.Bundles = nil }},
		{"unaccepted", "unsigned", func(b *RegressionBaseline) { b.Items[0].Delivery.Receipt = nil }},
		{"insufficient", "insufficient", func(b *RegressionBaseline) { b.Items[0].Delivery.Views[0].Receipts = 0 }},
		{"untrusted review", "review_rejected", func(b *RegressionBaseline) { b.Items[0].Review.Signature = b.Items[1].Review.Signature }},
		{"different controls", "source_mismatch", func(b *RegressionBaseline) { b.Items[0].Control = b.Items[1].Control }},
		{"changed definition", "invalid", func(b *RegressionBaseline) { b.Items[0].Run.Candidate = "agent-permissions" }},
		{"altered threshold", "", func(b *RegressionBaseline) { b.Plan.MaxChanged = 1 }},
		{"altered pin", "", func(b *RegressionBaseline) { b.Plan.Entries[0].Input = b.Plan.Entries[1].Input; b.SHA = digest(b.Plan) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var b RegressionBaseline
			if err := json.Unmarshal(raw, &b); err != nil {
				t.Fatal(err)
			}
			tc.edit(&b)
			got, err := CheckRegression(t.Context(), b, trust, RegressionClock(), nil)
			if got.Pass || (tc.status == "" && err == nil) || (tc.status != "" && (err != nil || got.Items[0].Status != tc.status)) {
				t.Fatal("rejected for wrong reason", got, err)
			}
		})
	}
	if digest(frozen) != copyBefore {
		t.Fatal("old baseline was rewritten")
	}
}
