package defensereview

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/casework"
	"github.com/Coff0xc/sahara/internal/job"
)

func testKeys(t *testing.T) (ed25519.PublicKey, ed25519.PrivateKey) {
	t.Helper()
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	return public, private
}

func signedFixture(t *testing.T, trusted ed25519.PublicKey, signer ed25519.PrivateKey, secondRevision bool) casework.Bundle {
	t.Helper()
	first := casework.BusinessProof{Site: "northwind", Asset: "asset-index", Generation: 1, Revision: 1,
		State: "approved", InventorySHA256: strings.Repeat("a", 64), SourceEvent: strings.Repeat("b", 64),
		EffectiveMS: 1000, SnapshotMS: 1000, ReplyStatus: 200}
	second := first
	if secondRevision {
		second.SourceEvent, second.PreviousRevision = strings.Repeat("c", 64), first.SourceEvent
		second.Revision, second.EffectiveMS = 2, 2000
	}
	second.SnapshotMS = 2000
	third := second
	third.SnapshotMS, third.ReplyStatus = 2100, 403
	session := "10000000-0000-4000-8000-000000000000"
	read := casework.Fact{ID: "10000000-0000-4000-8000-000000000001", Session: session, Protocol: "http",
		Sequence: 1, Received: 1000, Action: job.Open, ScenarioVersion: "artifact-search@1", Business: &first}
	anchor := casework.Fact{ID: "10000000-0000-4000-8000-000000000002", Session: session, Protocol: "ssh",
		Sequence: 2, Received: 2000, Action: job.Preview, ScenarioVersion: "artifact-search@1", Business: &second}
	attempt := casework.Fact{ID: "10000000-0000-4000-8000-000000000003", Session: session, Protocol: "http",
		Sequence: 3, Received: 2100, Action: job.Submit, ScenarioVersion: "artifact-search@1",
		Decision: "validated_write_denied", Business: &third}
	snapshot := casework.Snapshot{Case: casework.Case{ID: "10000000-0000-4000-8000-000000000004",
		Anchor: anchor.ID, Created: 3000, Revision: 1}, Facts: []casework.Fact{read, anchor, attempt}}
	snapshot.Findings = casework.Evaluate(snapshot.Facts, snapshot.Edges, snapshot.Gaps)
	bundle, err := casework.Sign(snapshot, signer)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(bundle)
	if err != nil {
		t.Fatal(err)
	}
	verified, err := casework.Verify(bytes.NewReader(raw), trusted)
	if err != nil {
		t.Fatal(err)
	}
	return verified
}

func TestIndependentAuditBindsDecisionToScopedEvidence(t *testing.T) {
	casePublic, signer := testKeys(t)
	auditPublic, auditor := testKeys(t)
	bundle := signedFixture(t, casePublic, signer, true)
	plan, err := Build(bundle, "")
	if err != nil || len(plan.Steps) != 5 || len(plan.Reasons) != 0 || len(plan.Steps[3].SourceEvents) != 2 {
		t.Fatalf("unexpected supported proposal: %+v, %v", plan, err)
	}
	for index, step := range plan.Steps[1:] {
		if step.Previous != plan.Steps[index].SHA256 {
			t.Fatal("missing role handoff")
		}
	}
	if _, err := MakeAudit(bundle, plan, signer, false); err == nil {
		t.Fatal("case signer was allowed to audit its own input")
	}
	cleared, err := MakeAudit(bundle, plan, auditor, false)
	if err != nil || cleared.Result != "cleared_for_offline_regression" {
		t.Fatalf("audit failed: %+v, %v", cleared, err)
	}
	if err := VerifyAudit(bundle, plan, cleared, auditPublic); err != nil {
		t.Fatal(err)
	}
	veto, err := MakeAudit(bundle, plan, auditor, true)
	if err != nil || VerifyAudit(bundle, plan, veto, auditPublic) == nil {
		t.Fatalf("reviewer veto bypassed: %v", err)
	}
	plan.Steps[0].Decision = "change-live-policy"
	if VerifyAudit(bundle, plan, cleared, auditPublic) == nil {
		t.Fatal("tampered proposal accepted")
	}
}

func TestIndependentAuditRejectsSameSourceCorroboration(t *testing.T) {
	casePublic, signer := testKeys(t)
	auditPublic, auditor := testKeys(t)
	bundle := signedFixture(t, casePublic, signer, false)
	plan, err := Build(bundle, "")
	if err != nil || !slices.Equal(plan.Reasons, []string{"single_business_source"}) {
		t.Fatalf("duplicate lineage not identified: %+v, %v", plan, err)
	}
	record, err := MakeAudit(bundle, plan, auditor, false)
	if err != nil || record.Result != "vetoed" {
		t.Fatalf("unexpected outcome: %+v, %v", record, err)
	}
	if err := VerifyAudit(bundle, plan, record, auditPublic); err == nil || !strings.Contains(err.Error(), "single_business_source") {
		t.Fatalf("source veto not enforced: %v", err)
	}
	record.Result = "cleared_for_offline_regression"
	if VerifyAudit(bundle, plan, record, auditPublic) == nil {
		t.Fatal("tampered veto accepted")
	}
}
