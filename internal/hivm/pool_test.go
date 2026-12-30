package hivm

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/privatefile"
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
	beforeRunning                   func(PoolLease)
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
	if h.beforeRunning != nil {
		h.beforeRunning(lease)
	}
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

func TestPoolExpiryDuringHostCheckOrPublication(t *testing.T) {
	t.Run("existing lease host check crosses deadline", func(t *testing.T) {
		manager, host, now, _ := poolTestManager()
		if err := manager.enable(t.Context()); err != nil {
			t.Fatal(err)
		}
		req := poolTestRequest("example")
		lease := poolAssertDecision(t, manager, req, "isolated", "lease_active").Lease
		host.beforeRunning = func(observed PoolLease) { *now = observed.Expires }
		decision := poolAssertDecision(t, manager, req, "protocol", "task_closed")
		if decision.Lease != nil || lease.State != "destroyed" || host.running[lease.ID] || manager.report().Reserved != (PoolResources{}) {
			t.Fatalf("expired lease remained visible or reserved: %+v, %+v", decision, manager.report())
		}
		if lease.Events[2].Reason != "lease_expired" {
			t.Fatal("lost expiration evidence")
		}
	})
	for _, destroyFails := range []bool{false, true} {
		name := "crosses deadline during durable running receipt"
		if destroyFails {
			name += ", destruction uncertain"
		}
		t.Run(name, func(t *testing.T) {
			manager, host, now, _ := poolTestManager()
			configID, err := poolConfigID(manager.cfg)
			if err != nil {
				t.Fatal(err)
			}
			manager.state.ConfigSHA256 = configID
			manager.save = func(state poolState) error {
				if err := validatePoolState(state, manager.cfg, configID); err != nil {
					return err
				}
				if len(state.Leases) > 0 && state.Leases[0].State == "running" {
					*now = state.Leases[0].Expires
				}
				return nil
			}
			if destroyFails {
				host.destroyErr = errors.New("cannot verify destruction")
			}
			if err := manager.enable(t.Context()); err != nil {
				t.Fatal(err)
			}
			reason, state := "lease_expired", "destroyed"
			if destroyFails {
				reason, state = "host_quarantined", "quarantined"
			}
			decision := poolAssertDecision(t, manager, poolTestRequest("example"), "protocol", reason)
			lease := manager.state.Leases[0]
			if decision.Lease != nil || lease.State != state || lease.Events[2].Reason != "lease_expired" ||
				manager.report().Quarantined != destroyFails ||
				(manager.report().Reserved.Instances != 0) != destroyFails {
				t.Fatalf("missing durable expiry or quarantine evidence: %+v, %+v", decision, manager.report())
			}
		})
	}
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

func TestPoolDurableLifecycleAndBudgetRelease(t *testing.T) {
	manager, host, now, _ := poolTestManager()
	configID, err := poolConfigID(manager.cfg)
	if err != nil {
		t.Fatal(err)
	}
	manager.state.ConfigSHA256 = configID
	// This is the same validation performed before actual RunPool writes the
	// next snapshot. Check every phase, including the interrupted prefixes.
	var saved []string
	manager.save = func(state poolState) error {
		if err := validatePoolState(state, manager.cfg, configID); err != nil {
			return err
		}
		for _, lease := range state.Leases {
			if len(saved) == 0 || saved[len(saved)-1] != lease.State {
				saved = append(saved, lease.State)
			}
		}
		return nil
	}
	if err := manager.enable(t.Context()); err != nil {
		t.Fatal(err)
	}
	lease := poolAssertDecision(t, manager, poolTestRequest("example"), "isolated", "lease_active").Lease
	reserved := PoolResources{Instances: 1, VCPUs: 1, MemoryMiB: 192, CPUSeconds: 60, AssetBytes: 500}
	if manager.report().Reserved != reserved || manager.report().Limits != manager.cfg.resourceLimits() {
		t.Fatal("live status does not expose the actual reservation and approved limits")
	}
	// A backwards adjustment to the wall clock cannot prevent stopping the
	// lease or recording its unverified destruction; offline chronology still
	// remains separately subject to review.
	*now = now.Add(-time.Second)
	host.destroyErr = errors.New("destruction not verified")
	if err := manager.retire(t.Context(), lease.ID, ""); err != nil {
		t.Fatal(err)
	}
	if lease.State != "quarantined" || manager.report().Reserved != reserved || !manager.report().Quarantined {
		t.Fatalf("unverified cleanup released capacity: %+v", manager.report())
	}
	poolAssertDecision(t, manager, poolTestRequest("early"), "protocol", "host_quarantined")
	host.destroyErr = nil
	if err := manager.retire(t.Context(), lease.ID, ""); err != nil {
		t.Fatal(err)
	}
	if manager.report().Reserved != (PoolResources{}) || lease.State != "destroyed" {
		t.Fatalf("verified destruction failed to release capacity: %+v", manager.report())
	}
	if !slices.Equal(saved, []string{"preparing", "running", "finalizing", "quarantined", "destroyed"}) {
		t.Fatalf("unexpected durable lifecycle: %v", saved)
	}
	if err := verifyClosedLifecycle(*lease, true, time.Now()); err == nil {
		t.Fatal("offline verifier accepted contradictory wall-clock evidence")
	}
	if err := manager.enable(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestPoolLedgerRejectsInvalidReleaseAndCommitments(t *testing.T) {
	manager, _, now, _ := poolTestManager()
	configID, err := poolConfigID(manager.cfg)
	if err != nil {
		t.Fatal(err)
	}
	manager.state.ConfigSHA256 = configID
	if err := manager.enable(t.Context()); err != nil {
		t.Fatal(err)
	}
	lease := poolAssertDecision(t, manager, poolTestRequest("example"), "isolated", "lease_active").Lease
	active, err := json.Marshal(manager.state)
	if err != nil {
		t.Fatal(err)
	}
	*now = now.Add(time.Second)
	if err := manager.retire(t.Context(), lease.ID, ""); err != nil {
		t.Fatal(err)
	}
	closed, err := json.Marshal(manager.state)
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name   string
		ledger []byte
		change func(*poolState)
	}{
		{"missing reservation receipt", closed, func(s *poolState) { s.Leases[0].Events[0].Reason = "" }},
		{"unverified running receipt", active, func(s *poolState) { s.Leases[0].Events[1].Reason = "unknown" }},
		{"missing timestamp", active, func(s *poolState) { s.Leases[0].Events[1].At = time.Time{} }},
		{"missing finalization", closed, func(s *poolState) { s.Leases[0].Events = append(s.Leases[0].Events[:2], s.Leases[0].Events[3]) }},
		{"running then launch failed", closed, func(s *poolState) { s.Leases[0].Events[2].Reason = "launch_failed" }},
		{"destruction not verified", closed, func(s *poolState) { s.Leases[0].Events[3].Reason = "destruction_unverified" }},
		{"extra terminal receipt", closed, func(s *poolState) { s.Leases[0].Events = append(s.Leases[0].Events, s.Leases[0].Events[3]) }},
		{"overcommitted live reservations", active, func(s *poolState) {
			other := s.Leases[0]
			other.ID = strings.Repeat("d", 32)
			other.Request.Task = "separate-task"
			s.Leases = append(s.Leases, other)
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			var state poolState
			if err := json.Unmarshal(test.ledger, &state); err != nil {
				t.Fatal(err)
			}
			if err := validatePoolState(state, manager.cfg, configID); err != nil {
				t.Fatal("legitimate historical snapshot rejected", err)
			}
			test.change(&state)
			if err := validatePoolState(state, manager.cfg, configID); err == nil {
				t.Fatal("inconsistent lifecycle or budget was accepted by the live ledger validator")
			}
		})
	}
}

func TestPrivatePoolLedgerReviewBindsConfigurationAndState(t *testing.T) {
	manager, _, _, _ := poolTestManager()
	configID, err := poolConfigID(manager.cfg)
	if err != nil {
		t.Fatal(err)
	}
	manager.state.ConfigSHA256 = configID
	if err := manager.enable(t.Context()); err != nil {
		t.Fatal(err)
	}
	poolAssertDecision(t, manager, poolTestRequest("example"), "isolated", "lease_active")
	dir, err := privatefile.MkdirTemp(t.TempDir(), "pool-review-")
	if err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(dir, "pool.json")
	configData, err := json.Marshal(manager.cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := privatefile.WriteExclusive(config, configData); err != nil {
		t.Fatal(err)
	}
	ledger := filepath.Join(dir, "ledger.json")
	raw, err := json.Marshal(manager.state)
	if err != nil {
		t.Fatal(err)
	}
	if err := privatefile.WriteExclusive(ledger, raw); err != nil {
		t.Fatal(err)
	}
	digest := evidenceDigest(raw)
	review, err := ReviewPoolLedgerFiles(config, ledger, digest)
	if err != nil || review.ConfigSHA256 != configID || review.LedgerSHA256 != digest || review.TargetHostVerified ||
		review.RecordedStatus.Reserved != manager.state.commitments() || review.RecordedStatus.Limits != manager.cfg.resourceLimits() {
		t.Fatalf("recorded commitments were not verified: %+v, %v", review, err)
	}
	if _, err := ReviewPoolLedgerFiles(config, ledger, strings.Repeat("0", 64)); err == nil {
		t.Fatal("review accepted a different independently retained digest")
	}
	if _, err := ReviewPoolLedgerFiles(config, dir, digest); err == nil {
		t.Fatal("review accepted a directory as a ledger")
	}
	manager.state.Leases[0].Events[1].Reason = "unverified"
	bad, err := json.Marshal(manager.state)
	if err != nil {
		t.Fatal(err)
	}
	badPath := filepath.Join(dir, "bad-ledger.json")
	if err := privatefile.WriteExclusive(badPath, bad); err != nil {
		t.Fatal(err)
	}
	if _, err := ReviewPoolLedgerFiles(config, badPath, evidenceDigest(bad)); err == nil {
		t.Fatal("an independently pinned invalid lifecycle was accepted")
	}
}
