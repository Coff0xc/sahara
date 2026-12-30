package hivm

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/casework"
	"github.com/Coff0xc/sahara/internal/job"
)

func TestOfflineCaseAcceptanceBindsReviewedLease(t *testing.T) {
	request := replayRequest()
	proof := request.ReplayWorld.Proof
	event := strings.TrimPrefix(request.Task, "case-")
	fact := casework.ProjectEvent(event, "1a2bf127-4299-4fc5-87b2-cd023c82e0d2", "ssh", 1, 3, job.Preview, nil)
	fact.ScenarioVersion, fact.Business = "release-v1", &proof
	snapshot := casework.Snapshot{Case: casework.Case{ID: "1a2bf127-4299-4fc5-87b2-cd023c82e0d3", Anchor: event, Revision: 1, Created: 1}, Facts: []casework.Fact{fact}}
	snapshot.Findings = casework.Evaluate(snapshot.Facts, nil, nil)
	key := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{1}, ed25519.SeedSize))
	signed, err := casework.Sign(snapshot, key)
	if err != nil {
		t.Fatal(err)
	}
	caseJSON, err := json.Marshal(signed)
	if err != nil {
		t.Fatal(err)
	}
	bundle, err := casework.Verify(bytes.NewReader(caseJSON), key.Public().(ed25519.PublicKey))
	if err != nil {
		t.Fatal(err)
	}
	manager, host, now, _ := poolTestManager()
	manager.cfg.MaxAssetBytes = 500 + request.caseAssetBytes()
	preflight, err := PrepareCasePreflight(bundle, manager.cfg, "lab", event, 30)
	if err != nil || preflight.TargetHostVerified {
		t.Fatalf("unexpected preflight: %+v, %v", preflight, err)
	}
	manager.state.ConfigSHA256 = preflight.ConfigSHA256
	if err := manager.enable(t.Context()); err != nil {
		t.Fatal(err)
	}
	lease := poolAssertDecision(t, manager, preflight.Handoff.Request, "isolated", "lease_active").Lease
	host.capture = func(lease PoolLease) (string, string, error) {
		raw, err := caseWorldDrive(lease)
		if err != nil {
			return "", "", err
		}
		var output bytes.Buffer
		if err := ReplayCaseRead(bytes.NewReader(raw), &output); err != nil {
			return "", "", err
		}
		status, digest := verifyCaseResult(output.Bytes(), lease)
		return status, digest, nil
	}
	*now = now.Add(2 * time.Second)
	if err := manager.retire(t.Context(), lease.ID, ""); err != nil {
		t.Fatal(err)
	}
	if err := manager.disable(t.Context()); err != nil {
		t.Fatal(err)
	}
	ledger, err := json.Marshal(manager.state)
	if err != nil {
		t.Fatal(err)
	}
	opts := CaseAcceptanceOptions{Site: "lab", Event: event, Seconds: 30, LeaseID: lease.ID,
		ApprovedHandoffSHA256: preflight.Handoff.Request.BeforeSHA256,
		ManifestSHA256:        preflight.ManifestSHA256, LedgerSHA256: evidenceDigest(ledger)}
	report, err := VerifyCaseAcceptance(bundle, manager.cfg, opts, bytes.NewReader(ledger))
	if err != nil || report.ResultSHA256 != lease.AfterSHA256 || report.BusinessRevision != proof.Revision ||
		!report.SoftwareReceiptVerified || !report.AllCommitmentsClosed || report.TargetHostVerified || !report.TargetHostEvidenceRequired {
		t.Fatalf("synthetic software receipt did not reconcile: %+v, %v", report, err)
	}
	for _, tc := range []struct {
		name   string
		change func(*poolState)
	}{
		{"different revision", func(state *poolState) { state.Leases[0].Request.ReplayWorld.Proof.Revision++ }},
		{"incorrect receipt digest", func(state *poolState) { state.Leases[0].AfterSHA256 = strings.Repeat("f", 64) }},
		{"missing destruction evidence", func(state *poolState) { state.Leases[0].Events[3].Reason = "unverified" }},
		{"pool still enabled", func(state *poolState) { state.Enabled = true }},
		{"overlapping reservations", func(state *poolState) {
			other := state.Leases[0]
			other.ID = strings.Repeat("9", 32)
			other.Request.Task = "case-98561737-aca5-49d9-83c4-23d568429fab"
			state.Leases = append(state.Leases, other)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var state poolState
			if err := json.Unmarshal(ledger, &state); err != nil {
				t.Fatal(err)
			}
			tc.change(&state)
			raw, err := json.Marshal(state)
			if err != nil {
				t.Fatal(err)
			}
			changed := opts
			changed.LedgerSHA256 = evidenceDigest(raw)
			if _, err := VerifyCaseAcceptance(bundle, manager.cfg, changed, bytes.NewReader(raw)); err == nil {
				t.Fatal("inconsistent offline evidence was accepted")
			}
		})
	}
	wrong := opts
	wrong.ManifestSHA256 = strings.Repeat("f", 64)
	if _, err := VerifyCaseAcceptance(bundle, manager.cfg, wrong, bytes.NewReader(ledger)); err == nil {
		t.Fatal("an unapproved preflight manifest was accepted")
	}
	wrong = opts
	wrong.LedgerSHA256 = strings.Repeat("f", 64)
	if _, err := VerifyCaseAcceptance(bundle, manager.cfg, wrong, bytes.NewReader(ledger)); err == nil {
		t.Fatal("a ledger without its independently retained digest was accepted")
	}
}
