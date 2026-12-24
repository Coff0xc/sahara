package hivm

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

func TestCaseReplayDriveAndReservation(t *testing.T) {
	manager, host, _, _ := poolTestManager()
	manager.cfg.MaxAssetBytes = 1012
	if err := manager.enable(t.Context()); err != nil {
		t.Fatal(err)
	}
	request := PoolRequest{Task: "case-bcd02ca5-e02c-4e6a-8acb-a8e48be97100",
		BeforeSHA256: strings.Repeat("b", 64), VCPUs: 1, MemoryMiB: 128, Seconds: 30, CaseReplay: true}
	host.beforeLaunch = func(lease PoolLease) {
		wire, err := newCaseDrive(lease.Request)
		if err != nil || len(wire) != 512 {
			t.Fatalf("bad immutable input sector: %d bytes, %v", len(wire), err)
		}
		received, err := ReadCaseDrive(bytes.NewReader(wire))
		if err != nil || received.Task != request.Task || received.Digest != request.BeforeSHA256 {
			t.Fatalf("wrong guest binding: %+v, %v", received, err)
		}
		if _, err := ReadCaseDrive(bytes.NewReader(wire[:511])); err == nil {
			t.Fatal("truncated guest drive accepted")
		}
		wire[0] = '-'
		if _, err := ReadCaseDrive(bytes.NewReader(wire)); err == nil {
			t.Fatal("invalid guest drive accepted")
		}
	}
	decision := poolAssertDecision(t, manager, request, "isolated", "lease_active")
	if decision.Lease.AssetBytes != 1012 {
		t.Fatalf("case drive not included in disk budget: %+v", decision.Lease)
	}
	if again := poolAssertDecision(t, manager, request, "isolated", "existing_lease"); again.Lease.ID != decision.Lease.ID {
		t.Fatal("a retry allocated a different lease")
	}
	if err := manager.retire(t.Context(), decision.Lease.ID, ""); err != nil {
		t.Fatal(err)
	}
	poolAssertDecision(t, manager, request, "protocol", "task_closed")
	request.Task = "not-a-case"
	if _, err := manager.request(context.Background(), request); err == nil {
		t.Fatal("invalid case task accepted")
	}
}
