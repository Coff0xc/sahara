package hivm

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

func poolTestConfig() PoolConfig {
	digest := strings.Repeat("a", 64)
	return PoolConfig{
		Version: poolFormat, Site: "lab", StateDir: "/var/lib/test-sahara",
		RunUID: 61234, RunGID: 61234,
		Firecracker:     PoolArtifact{Path: "/var/lib/assets/firecracker", SHA256: digest},
		Kernel:          PoolArtifact{Path: "/var/lib/assets/kernel", SHA256: digest},
		RootFS:          PoolArtifact{Path: "/var/lib/assets/rootfs", SHA256: digest},
		MaxLeaseSeconds: 120, MaxIdleSeconds: 60, MaxInstances: 1, MaxVCPUs: 2,
		MaxMemoryMiB: 512, MaxCPUSeconds: 120, MaxAssetBytes: 1000,
	}
}

func poolTestRequest(task string) PoolRequest {
	return PoolRequest{Task: task, BeforeSHA256: strings.Repeat("b", 64), VCPUs: 1, MemoryMiB: 128, Seconds: 120}
}

type poolTestHost struct {
	bootID                          string
	running                         map[string]bool
	readyErr, launchErr, destroyErr error
	beforeLaunch                    func(PoolLease)
	capture                         func(PoolLease) (string, string, error)
}

func (h *poolTestHost) Ready(context.Context) (int64, error) { return 500, h.readyErr }
func (h *poolTestHost) BootID() (string, error)              { return h.bootID, nil }
func (h *poolTestHost) Launch(_ context.Context, lease PoolLease) error {
	if h.beforeLaunch != nil {
		h.beforeLaunch(lease)
	}
	h.running[lease.ID] = true
	return h.launchErr
}
func (h *poolTestHost) Running(_ context.Context, lease PoolLease) (bool, error) {
	return h.running[lease.ID], nil
}
func (h *poolTestHost) Destroy(_ context.Context, lease PoolLease) error {
	if h.destroyErr != nil {
		return h.destroyErr
	}
	delete(h.running, lease.ID)
	return nil
}

func (h *poolTestHost) CaptureCaseResult(_ context.Context, lease PoolLease) (string, string, error) {
	if h.capture != nil {
		return h.capture(lease)
	}
	return caseResultMissing, "", nil
}

func poolTestManager() (*poolManager, *poolTestHost, *time.Time, *[]string) {
	now := time.Unix(123, 0)
	host := &poolTestHost{bootID: "1a2bf127-4299-4fc5-87b2-cd023c82e0d2", running: make(map[string]bool)}
	var persisted []string
	manager := &poolManager{
		cfg:  poolTestConfig(),
		host: host, state: poolState{Version: poolFormat, Refusals: make(map[string]uint64), Leases: []PoolLease{}},
		now: func() time.Time { return now },
		save: func(state poolState) error {
			if length := len(state.Leases); length > 0 {
				persisted = append(persisted, state.Leases[length-1].State)
			}
			return nil
		},
	}
	return manager, host, &now, &persisted
}

func poolAssertDecision(t *testing.T, manager *poolManager, request PoolRequest, tier, reason string) PoolDecision {
	t.Helper()
	decision, err := manager.request(t.Context(), request)
	if err != nil || decision.Tier != tier || decision.Reason != reason {
		t.Fatalf("got %+v and %v, expected %s and %s", decision, err, tier, reason)
	}
	return decision
}

func TestPoolRequiresEnableAndPersistsIntentBeforeLaunch(t *testing.T) {
	manager, host, now, persisted := poolTestManager()
	request := poolTestRequest("example")
	poolAssertDecision(t, manager, request, "protocol", "pool_disabled")
	if err := manager.enable(t.Context()); err != nil {
		t.Fatal(err)
	}
	host.beforeLaunch = func(lease PoolLease) {
		if lease.State != "preparing" || !slices.Equal(*persisted, []string{"preparing"}) {
			t.Fatalf("launch before durable reservation: lease %+v, log %v", lease, *persisted)
		}
	}
	lease := poolAssertDecision(t, manager, request, "isolated", "lease_active").Lease
	if lease.ImageSHA256 != manager.cfg.RootFS.SHA256 || lease.AssetBytes != 500 ||
		!lease.Expires.Equal(now.Add(time.Minute)) || lease.Seconds != 60 {
		t.Fatalf("incorrect lease reservation: %+v", lease)
	}
	if existing := poolAssertDecision(t, manager, request, "isolated", "existing_lease").Lease; existing.ID != lease.ID {
		t.Fatal("an idempotent request changed the lease ID")
	}
	conflict := request
	conflict.BeforeSHA256 = strings.Repeat("c", 64)
	poolAssertDecision(t, manager, conflict, "protocol", "task_request_conflict")
	poolAssertDecision(t, manager, poolTestRequest("next"), "protocol", "quota_reached")

	*now = now.Add(time.Minute)
	if err := manager.reconcile(t.Context(), false); err != nil || lease.State != "destroyed" || host.running[lease.ID] {
		t.Fatalf("expired lease was not destroyed: %+v, %v", lease, err)
	}
	poolAssertDecision(t, manager, request, "protocol", "task_closed")
	if lease.Events[2].Reason != "lease_expired" || manager.report().Refusals["quota_reached"] != 1 {
		t.Fatalf("reconciliation or refusal audit missing: %+v", manager.report())
	}
}

func TestPoolBudgetIsAggregate(t *testing.T) {
	for _, test := range []struct {
		name  string
		limit func(*PoolConfig)
	}{
		{"instance", func(cfg *PoolConfig) { cfg.MaxInstances = 1 }},
		{"cpu", func(cfg *PoolConfig) { cfg.MaxVCPUs = 1 }},
		{"memory", func(cfg *PoolConfig) { cfg.MaxMemoryMiB = 383 }},
		{"cpu seconds", func(cfg *PoolConfig) { cfg.MaxCPUSeconds = 119 }},
		{"staging", func(cfg *PoolConfig) { cfg.MaxAssetBytes = 999 }},
	} {
		t.Run(test.name, func(t *testing.T) {
			manager, _, _, _ := poolTestManager()
			manager.cfg.MaxInstances = 2
			test.limit(&manager.cfg)
			if err := manager.enable(t.Context()); err != nil {
				t.Fatal(err)
			}
			poolAssertDecision(t, manager, poolTestRequest("example"), "isolated", "lease_active")
			poolAssertDecision(t, manager, poolTestRequest("next"), "protocol", "quota_reached")
		})
	}
}

func TestPoolQuarantineRecoversOnlyAfterVerifiedDestructionAndEnable(t *testing.T) {
	manager, host, _, _ := poolTestManager()
	if err := manager.enable(t.Context()); err != nil {
		t.Fatal(err)
	}
	lease := poolAssertDecision(t, manager, poolTestRequest("example"), "isolated", "lease_active").Lease
	host.bootID = "1a2bf127-4299-4fc5-87b2-cd023c82e0d3"
	host.destroyErr = errors.New("could not prove cleanup")
	if err := manager.reconcile(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	if manager.state.Enabled || !manager.state.Quarantined || lease.State != "quarantined" {
		t.Fatalf("unverified cleanup did not quarantine the host: %+v", manager.report())
	}
	if err := manager.enable(t.Context()); err == nil {
		t.Fatal("re-enabled without verified destruction")
	}
	poolAssertDecision(t, manager, poolTestRequest("next"), "protocol", "host_quarantined")
	host.destroyErr = nil
	digest := strings.Repeat("c", 64)
	if err := manager.retire(t.Context(), lease.ID, digest); err != nil || lease.State != "destroyed" || lease.AfterSHA256 != digest {
		t.Fatalf("cleanup and evidence retention failed: %+v, %v", lease, err)
	}
	if err := manager.retire(t.Context(), lease.ID, strings.Repeat("d", 64)); err == nil {
		t.Fatal("allowed mutation of the destroyed lease evidence")
	}
	poolAssertDecision(t, manager, poolTestRequest("next"), "protocol", "host_quarantined")
	if err := manager.enable(t.Context()); err != nil {
		t.Fatal(err)
	}
	if next := poolAssertDecision(t, manager, poolTestRequest("next"), "isolated", "lease_active").Lease; next.BootID != host.bootID {
		t.Fatal("lease lost its host boot binding")
	}
}

func TestPoolCleansUpPartialLaunchAndInterruptedReservation(t *testing.T) {
	manager, host, _, persisted := poolTestManager()
	if err := manager.enable(t.Context()); err != nil {
		t.Fatal(err)
	}
	host.launchErr = errors.New("unit was created but launch result was lost")
	poolAssertDecision(t, manager, poolTestRequest("partial"), "protocol", "launch_failed")
	if !slices.Equal((*persisted)[:3], []string{"preparing", "finalizing", "destroyed"}) || len(host.running) != 0 {
		t.Fatalf("partial launch leaked: %v, %v", *persisted, host.running)
	}
	host.launchErr = nil
	lease := poolAssertDecision(t, manager, poolTestRequest("interrupted"), "isolated", "lease_active").Lease
	lease.State = "preparing" // The last saved phase if the caller died before acknowledging readiness.
	if err := manager.reconcile(t.Context(), false); err != nil || lease.State != "destroyed" || host.running[lease.ID] {
		t.Fatalf("interrupted lease was not reaped: %+v, %v", lease, err)
	}
	host.readyErr = errors.New("no KVM device")
	poolAssertDecision(t, manager, poolTestRequest("unavailable"), "protocol", "host_unavailable")
}

func TestPoolConfigurationAndRequestValidation(t *testing.T) {
	cfg := poolTestConfig()
	if err := cfg.validate(); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	var decoded PoolConfig
	if err := decodePoolJSON(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	for _, malformed := range []string{`{"version":1,"version":2}`, `{"unrecognized":1}`, "{}{}", `[1]`} {
		if err := decodePoolJSON([]byte(malformed), &decoded); err == nil {
			t.Fatalf("accepted malformed pool configuration %q", malformed)
		}
	}
	request := poolTestRequest("unapproved/format")
	if err := cfg.validateRequest(request); err == nil {
		t.Fatal("accepted an unscoped identifier")
	}
	request = poolTestRequest("example")
	request.Seconds = 4
	if err := cfg.validateRequest(request); err == nil {
		t.Fatal("accepted a runtime shorter than the minimum")
	}
	cfg.Firecracker.SHA256 = strings.Repeat("A", 64)
	if err := cfg.validate(); err == nil {
		t.Fatal("accepted a noncanonical approved image digest")
	}
}
