package hivm

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"time"
)

const vmOverheadMiB = 64

type poolState struct {
	Version      int               `json:"version"`
	ConfigSHA256 string            `json:"config_sha256"`
	Enabled      bool              `json:"enabled"`
	Quarantined  bool              `json:"quarantined"`
	Refusals     map[string]uint64 `json:"refusals"`
	Leases       []PoolLease       `json:"leases"`
}

type poolManager struct {
	cfg   PoolConfig
	host  poolHost
	state poolState
	save  func(poolState) error
	now   func() time.Time
}

func (p *poolManager) event(lease *PoolLease, state, reason string) error {
	lease.State = state
	lease.Events = append(lease.Events, PoolEvent{state, reason, p.now().UTC()})
	return p.save(p.state)
}

func (p *poolManager) fallback(reason string) (PoolDecision, error) {
	p.state.Refusals[reason]++
	return PoolDecision{Tier: "protocol", Reason: reason}, p.save(p.state)
}

func (p *poolManager) request(ctx context.Context, req PoolRequest) (PoolDecision, error) {
	if err := p.cfg.validateRequest(req); err != nil {
		return PoolDecision{}, err
	}
	if p.state.Quarantined {
		return p.fallback("host_quarantined")
	}
	if !p.state.Enabled {
		return p.fallback("pool_disabled")
	}
	if err := p.reconcile(ctx, false); err != nil {
		return PoolDecision{}, err
	}
	if p.state.Quarantined {
		return p.fallback("host_quarantined")
	}
	for i := range p.state.Leases {
		lease := &p.state.Leases[i]
		if lease.Request.Task != req.Task {
			continue
		}
		if lease.Request != req {
			return p.fallback("task_request_conflict")
		}
		if lease.State == "running" {
			return PoolDecision{Tier: "isolated", Reason: "existing_lease", Lease: lease}, nil
		}
		return p.fallback("task_closed")
	}

	assetBytes, err := p.host.Ready(ctx)
	if err != nil || assetBytes < 1 {
		return p.fallback("host_unavailable")
	}
	assetBytes += req.caseAssetBytes()
	lifetime := min(req.Seconds, p.cfg.MaxIdleSeconds)
	if !p.hasCapacity(req, lifetime, assetBytes) {
		return p.fallback("quota_reached")
	}
	if len(p.state.Leases) >= maxRecords {
		return p.fallback("ledger_full")
	}
	boot, err := p.host.BootID()
	if err != nil {
		return p.fallback("host_unavailable")
	}
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return PoolDecision{}, err
	}
	id := hex.EncodeToString(nonce[:])
	if p.find(id) != nil {
		return PoolDecision{}, errors.New("generated lease ID is not unique")
	}
	p.state.Leases = append(p.state.Leases, PoolLease{
		ID: id, Request: req, ImageSHA256: p.cfg.RootFS.SHA256, Expires: p.now().UTC().Add(time.Duration(lifetime) * time.Second),
		Seconds: lifetime, AssetBytes: assetBytes, BootID: boot,
	})
	lease := &p.state.Leases[len(p.state.Leases)-1]
	if err := p.event(lease, "preparing", "reservation_persisted"); err != nil {
		return PoolDecision{}, err
	}
	if err := p.host.Launch(ctx, *lease); err != nil {
		if closeErr := p.finish(ctx, lease, "launch_failed"); closeErr != nil {
			return PoolDecision{}, closeErr
		}
		return p.fallback("launch_failed")
	}
	running, err := p.host.Running(ctx, *lease)
	if err != nil || !running || !p.now().Before(lease.Expires) {
		if closeErr := p.finish(ctx, lease, "unverified_launch"); closeErr != nil {
			return PoolDecision{}, closeErr
		}
		return p.fallback("unverified_launch")
	}
	if err := p.event(lease, "running", "verified_unit_active"); err != nil {
		// The last durable state is preparing. Reconciliation treats an
		// ambiguous start as interrupted. The independently timed unit
		// still has its own hard lifetime even if this process dies now.
		return PoolDecision{}, err
	}
	return PoolDecision{Tier: "isolated", Reason: "lease_active", Lease: lease}, nil
}

func (p *poolManager) hasCapacity(req PoolRequest, seconds int, bytes int64) bool {
	instances, cpus, memory, cpuSeconds := 1, req.VCPUs, req.MemoryMiB+vmOverheadMiB, req.VCPUs*seconds
	for _, lease := range p.state.Leases {
		if lease.State == "destroyed" {
			continue
		}
		instances++
		cpus += lease.Request.VCPUs
		memory += lease.Request.MemoryMiB + vmOverheadMiB
		cpuSeconds += lease.Request.VCPUs * lease.Seconds
		bytes += lease.AssetBytes
	}
	return instances <= p.cfg.MaxInstances && cpus <= p.cfg.MaxVCPUs && memory <= p.cfg.MaxMemoryMiB &&
		cpuSeconds <= p.cfg.MaxCPUSeconds && bytes <= p.cfg.MaxAssetBytes
}

func (p *poolManager) find(id string) *PoolLease {
	for i := range p.state.Leases {
		if p.state.Leases[i].ID == id {
			return &p.state.Leases[i]
		}
	}
	return nil
}

func (p *poolManager) retire(ctx context.Context, id, digest string) error {
	if !leaseID.MatchString(id) || (digest != "" && !validSHA256(digest)) {
		return errors.New("invalid lease identifier or object digest")
	}
	lease := p.find(id)
	if lease == nil {
		return errors.New("unknown lease")
	}
	if lease.Request.replayEnabled() && digest != "" {
		return errors.New("scoped replay results are captured from the stopped lease")
	}
	if lease.State == "destroyed" {
		if digest != "" && digest != lease.AfterSHA256 {
			return errors.New("destroyed lease evidence is immutable")
		}
		return nil
	}
	if digest != "" && digest != lease.AfterSHA256 {
		if lease.AfterSHA256 != "" {
			return errors.New("after digest already recorded")
		}
		lease.AfterSHA256 = digest
		if err := p.save(p.state); err != nil {
			return err
		}
	}
	return p.finish(ctx, lease, "operator_stop")
}

func (p *poolManager) finish(ctx context.Context, lease *PoolLease, reason string) error {
	if lease.State != "finalizing" && lease.State != "quarantined" {
		if err := p.event(lease, "finalizing", reason); err != nil {
			return err
		}
	}
	if lease.Request.replayEnabled() && lease.CaseResult == "" {
		result, digest, err := p.host.CaptureCaseResult(ctx, *lease)
		if err != nil {
			return p.quarantine(lease)
		}
		lease.CaseResult, lease.AfterSHA256 = result, digest
		if err := p.save(p.state); err != nil {
			return err
		}
	}
	if err := p.host.Destroy(ctx, *lease); err != nil {
		return p.quarantine(lease)
	}
	return p.event(lease, "destroyed", "unit_inactive_and_stage_absent")
}

func (p *poolManager) quarantine(lease *PoolLease) error {
	p.state.Quarantined = true
	p.state.Enabled = false
	if lease.State == "quarantined" {
		return nil
	}
	return p.event(lease, "quarantined", "destruction_unverified")
}

func (p *poolManager) reconcile(ctx context.Context, drain bool) error {
	for i := range p.state.Leases {
		lease := &p.state.Leases[i]
		if lease.State == "destroyed" {
			continue
		}
		reason := "interrupted_lifecycle"
		if drain || !p.state.Enabled {
			reason = "pool_disabled"
		} else if !p.now().Before(lease.Expires) {
			reason = "lease_expired"
		} else if lease.State == "running" {
			boot, bootErr := p.host.BootID()
			running, err := p.host.Running(ctx, *lease)
			if bootErr == nil && boot == lease.BootID && err == nil && running {
				continue
			}
			reason = "running_unit_unverified"
		}
		if err := p.finish(ctx, lease, reason); err != nil {
			return err
		}
	}
	return nil
}

func (p *poolManager) enable(ctx context.Context) error {
	if err := p.reconcile(ctx, !p.state.Enabled); err != nil {
		return err
	}
	for _, lease := range p.state.Leases {
		if lease.State == "quarantined" {
			return errors.New("host is quarantined pending verified destruction")
		}
	}
	if _, err := p.host.Ready(ctx); err != nil {
		return err
	}
	p.state.Quarantined = false
	p.state.Enabled = true
	return p.save(p.state)
}

func (p *poolManager) disable(ctx context.Context) error {
	p.state.Enabled = false
	if err := p.save(p.state); err != nil {
		return err
	}
	return p.reconcile(ctx, true)
}

func (p *poolManager) report() PoolReport {
	return PoolReport{Site: p.cfg.Site, Enabled: p.state.Enabled, Quarantined: p.state.Quarantined, Refusals: p.state.Refusals, Leases: p.state.Leases}
}
