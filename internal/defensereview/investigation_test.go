package defensereview

import (
	"bytes"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/canonical"
	"github.com/Coff0xc/sahara/internal/casework"
	"github.com/Coff0xc/sahara/internal/workflow"
)

func resign(t *testing.T, b casework.Bundle, signer ed25519.PrivateKey) casework.Bundle {
	t.Helper()
	s := b.Snapshot
	s.Findings = casework.Evaluate(s.Facts, s.Edges, s.Gaps)
	out, err := casework.Sign(s, signer)
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	out, err = casework.Verify(bytes.NewReader(data), signer.Public().(ed25519.PublicKey))
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestInvestigationFollowsSignedHandoffsAndExcludesDisconnectedDenials(t *testing.T) {
	pub, signer := testKeys(t)
	auditKey, auditor := testKeys(t)
	b := signedFixture(t, pub, signer, true)
	facts := b.Snapshot.Facts
	facts[2].Session = "10000000-0000-4000-8000-000000000099"
	facts[2].Sequence = 1
	facts[1].Stages = []string{workflow.Issuance}
	facts[2].Stages = []string{workflow.Redemption}
	b = resign(t, b, signer)
	p, err := Build(b, "")
	if err != nil || !slices.Contains(p.Reasons, "missing_positive_or_denied_control") || p.Steps[0].Scope.Excluded != 1 ||
		p.Steps[4].Decision != "request_missing_evidence" {
		t.Fatalf("unlinked submit counted: %+v %v", p, err)
	}
	veto, err := MakeAudit(b, p, auditor, false)
	if err != nil || veto.Result != "vetoed" || veto.Challenges.BenignAlternative != "routine_backup_plausible" {
		t.Fatal(veto, err)
	}
	b.Snapshot.Edges = []casework.Edge{{Origin: facts[1].ID, Destination: facts[2].ID}}
	slices.Reverse(b.Snapshot.Facts)
	b = resign(t, b, signer)
	p, err = Build(b, "")
	if err != nil || len(p.Reasons) > 0 || len(p.Steps[0].Scope.Sessions) != 2 || len(p.Steps[4].Controls) != 1 ||
		p.Steps[4].Controls[0] != (Control{Read: facts[1].ID, Denied: facts[2].ID}) ||
		!slices.Equal(p.Steps[2].Timeline, []string{facts[0].ID, facts[1].ID, facts[2].ID}) {
		t.Fatal(p, err)
	}
	a, err := MakeAudit(b, p, auditor, false)
	if err != nil || VerifyAudit(b, p, a, auditKey) != nil || a.Challenges.Association != "verified_handoff_component" {
		t.Fatal(a, err)
	}
	a.Challenges.Attribution = "definite_actor"
	if VerifyAudit(b, p, a, auditKey) == nil {
		t.Fatal("accepted altered assessment")
	}
	p.Steps[4].Controls[0].Read = facts[0].ID
	if _, err := MakeAudit(b, p, auditor, false); err == nil {
		t.Fatal("auditor trusted an altered control")
	}
}

func TestInvestigationChecksBeyondAnchor(t *testing.T) {
	pub, signer := testKeys(t)
	for _, change := range []func(*casework.Fact){
		func(f *casework.Fact) { f.Sequence++ },
		func(f *casework.Fact) {
			f.Business.SourceEvent = strings.Repeat("b", 64)
			f.Business.PreviousRevision = ""
			f.Business.Revision = 1
			f.Business.EffectiveMS = 1000
		},
		func(f *casework.Fact) {
			f.Business.SourceEvent = strings.Repeat("d", 64)
			f.Business.Revision = 4
			f.Business.EffectiveMS = 2090
		},
	} {
		b := signedFixture(t, pub, signer, true)
		change(&b.Snapshot.Facts[2])
		p, err := Build(resign(t, b, signer), "")
		if err != nil || !slices.Contains(p.Reasons, "case_coverage_gap") || len(p.Steps[1].Findings) == 0 || len(p.Steps[4].Controls) != 0 {
			t.Fatal(p, err)
		}
	}
}

func TestConflictingRevisionRejectedBeforeReview(t *testing.T) {
	pub, signer := testKeys(t)
	b := signedFixture(t, pub, signer, true)
	b.Snapshot.Facts[2].Business.SourceEvent = strings.Repeat("e", 64)
	if _, err := Build(resign(t, b, signer), ""); err == nil || !strings.Contains(err.Error(), "conflicting event identifiers") {
		t.Fatal(err)
	}
}

func TestV1QueueUpgradeAndArchivedAudit(t *testing.T) {
	ctx := t.Context()
	pub, signer := testKeys(t)
	auditKey, auditor := testKeys(t)
	b := signedFixture(t, pub, signer, true)
	p, err := legacyProposal(b, "", 5)
	if err != nil {
		t.Fatal(err)
	}
	digest, err := sum(p)
	if err != nil {
		t.Fatal(err)
	}
	a := Audit{Version: 1, Role: "auditor", Proposal: digest, Case: b.Digest, KeyID: hexSHA(auditKey), Result: "cleared_for_offline_regression", Reasons: p.Reasons}
	raw, err := canonical.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	a.Signature = hex.EncodeToString(ed25519.Sign(auditor, append([]byte(auditDomain), raw...)))
	if err := VerifyAudit(b, p, a, auditKey); err != nil {
		t.Fatal(err)
	}
	if _, err := MakeAudit(b, p, auditor, false); err == nil {
		t.Fatal("new audit downgraded to v1")
	}
	q, err := OpenQueue(ctx, filepath.Join(t.TempDir(), "review.db"), "northwind", pub, auditKey, true)
	if err != nil {
		t.Fatal(err)
	}
	defer q.Close()
	wire, err := json.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	s, err := q.Enqueue(ctx, wire, "")
	if err != nil {
		t.Fatal(err)
	}
	plan, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = q.db.ExecContext(ctx, "UPDATE review_tasks SET stage=5,proposal=? WHERE id=?", plan, s.ID); err != nil {
		t.Fatal(err)
	}
	if ok, err := q.WorkOnce(ctx, "auditor", auditor); !ok || err != nil {
		t.Fatal(err)
	}
	s, err = q.Status(ctx, s.ID)
	if err != nil || s.State != "cleared_for_offline_regression" || s.Proposal.Version != 2 || s.Audit.Challenges == nil {
		t.Fatal(s, err)
	}
}
