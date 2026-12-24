package hivm

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/casework"
	"github.com/Coff0xc/sahara/internal/job"
)

func replayRequest() PoolRequest {
	return PoolRequest{
		Task: "case-98561737-aca5-49d9-83c4-23d568429fae", BeforeSHA256: strings.Repeat("c", 64),
		VCPUs: 1, MemoryMiB: 128, Seconds: 30, CaseReplay: true,
		ReplayWorld: CaseWorld{Protocol: "ssh", Action: job.Preview, Proof: casework.BusinessProof{
			Site: "lab", Asset: "asset-release", Generation: 1, Revision: 2, ReplyStatus: 200,
			State: "reapproved", InventorySHA256: strings.Repeat("a", 64), SourceEvent: strings.Repeat("b", 64),
			PreviousRevision: strings.Repeat("d", 64), EffectiveMS: 1, SnapshotMS: 2,
		}},
	}
}

func TestScopedCaseReplayRejectsAlteredOrForeignReceipt(t *testing.T) {
	lease := PoolLease{ID: strings.Repeat("e", 32), Request: replayRequest()}
	input, err := caseWorldDrive(lease)
	if err != nil {
		t.Fatal(err)
	}
	if int64(len(input)+caseDriveSize) != lease.Request.caseAssetBytes() {
		t.Fatal("budget did not cover both fixed drives")
	}
	var returned bytes.Buffer
	if err := ReplayCaseRead(bytes.NewReader(input), &returned); err != nil {
		t.Fatal(err)
	}
	status, digest := verifyCaseResult(returned.Bytes(), lease)
	if status != caseResultMatched || !validSHA256(digest) {
		t.Fatal("the genuine fixed-frame read did not reconcile")
	}
	t.Logf("input_bytes=%d result_bytes=%d status=%s sha256=%s", len(input), returned.Len(), status, digest)
	foreign := lease
	foreign.ID = strings.Repeat("f", 32)
	if status, _ := verifyCaseResult(returned.Bytes(), foreign); status != caseResultInvalid {
		t.Fatal("a different lease reused the result")
	}
	altered := bytes.Replace(returned.Bytes(), []byte("reapproved"), []byte("withdrawn "), 1)
	if status, _ := verifyCaseResult(altered, lease); status != caseResultInvalid {
		t.Fatal("a modified state reconciled")
	}
	if status, _ := verifyCaseResult(make([]byte, caseDriveSize), lease); status != caseResultMissing {
		t.Fatal("an untouched result drive did not preserve missing evidence")
	}
	if err := ReplayCaseRead(bytes.NewReader(input[:len(input)-1]), &bytes.Buffer{}); err == nil {
		t.Fatal("a truncated state restored")
	}
	withdrawn := bytes.Replace(input, []byte("reapproved"), []byte("withdrawn "), 1)
	if err := ReplayCaseRead(bytes.NewReader(withdrawn), &bytes.Buffer{}); err == nil {
		t.Fatal("a withdrawn state allowed the requested read")
	}
}

func TestScopedReplayDurablyRecordsResultBeforeRemovingStage(t *testing.T) {
	ctx := context.Background()
	manager, host, _, _ := poolTestManager()
	manager.cfg.MaxAssetBytes = 500 + replayRequest().caseAssetBytes()
	if err := manager.enable(ctx); err != nil {
		t.Fatal(err)
	}
	decision, err := manager.request(ctx, replayRequest())
	if err != nil || decision.Lease == nil {
		t.Fatalf("could not reserve replay case: %+v %v", decision, err)
	}
	id := decision.Lease.ID
	if err := manager.retire(ctx, id, strings.Repeat("a", 64)); err == nil {
		t.Fatal("a caller supplied a digest instead of lease evidence")
	}
	captures := 0
	host.capture = func(lease PoolLease) (string, string, error) {
		captures++
		raw, err := caseWorldDrive(lease)
		if err != nil {
			return "", "", err
		}
		var output bytes.Buffer
		if err := ReplayCaseRead(bytes.NewReader(raw), &output); err != nil {
			return "", "", err
		}
		status, digest := verifyCaseResult(output.Bytes(), lease)
		delete(host.running, lease.ID)
		return status, digest, nil
	}
	// A failed cleanup must not discard or overwrite the captured result.
	host.destroyErr = errors.New("cleanup interrupted")
	if err := manager.retire(ctx, id, ""); err != nil {
		t.Fatal(err)
	}
	result := manager.find(id)
	if result.State != "quarantined" || result.CaseResult != caseResultMatched || !result.validCaseResult() {
		t.Fatalf("capture was not retained through a cleanup failure: %+v", result)
	}
	host.destroyErr = nil
	if err := manager.reconcile(ctx, false); err != nil {
		t.Fatal(err)
	}
	if result.State != "destroyed" || captures != 1 || !result.validCaseResult() {
		t.Fatalf("retry deleted or recaptured a retained result: %+v captures=%d", result, captures)
	}
	t.Logf("final_state=%s capture_count=%d status=%s", result.State, captures, result.CaseResult)
}
