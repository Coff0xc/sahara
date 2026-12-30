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

// validatePoolState checks the portable ledger format without accessing a
// host. Both the protected live ledger reader and offline review use it.
func validatePoolState(state poolState, cfg PoolConfig, configID string) error {
	if state.Version != poolFormat || state.ConfigSHA256 != configID || state.Refusals == nil ||
		state.Leases == nil || len(state.Leases) > maxRecords || (state.Quarantined && state.Enabled) {
		return errors.New("pool ledger version, configuration fingerprint, or status is invalid")
	}
	ids, tasks := make(map[string]bool), make(map[string]bool)
	for _, lease := range state.Leases {
		switch lease.State {
		case "preparing", "running", "finalizing", "quarantined", "destroyed":
		default:
			return errors.New("pool ledger contains an unknown lease status")
		}
		if !leaseID.MatchString(lease.ID) || ids[lease.ID] || tasks[lease.Request.Task] ||
			cfg.validateRequest(lease.Request) != nil || !validBootID(lease.BootID) ||
			lease.ImageSHA256 != cfg.RootFS.SHA256 || lease.Seconds != min(lease.Request.Seconds, cfg.MaxIdleSeconds) ||
			lease.Expires.IsZero() || lease.AssetBytes <= lease.Request.caseAssetBytes() || lease.AssetBytes > cfg.MaxAssetBytes ||
			(lease.AfterSHA256 != "" && !validSHA256(lease.AfterSHA256)) ||
			!lease.validCaseResult() ||
			(lease.State == "quarantined" && !state.Quarantined) {
			return errors.New("pool ledger contains an invalid lease")
		}
		if _, err := verifyLeaseLifecycle(lease); err != nil {
			return errors.New("pool ledger contains invalid lifecycle receipts: " + err.Error())
		}
		ids[lease.ID], tasks[lease.Request.Task] = true, true
	}
	if !state.commitments().within(cfg) {
		return errors.New("pool ledger contains commitments beyond the approved limits")
	}
	return nil
}

// verifyLeaseLifecycle validates every persisted prefix of the lease state
// machine, including a verified destruction receipt before capacity can be
// released. Wall-clock chronology is checked separately by offline acceptance:
// a corrected system clock must not prevent reconciliation of known leases.
func verifyLeaseLifecycle(lease PoolLease) (bool, error) {
	events := lease.Events
	if len(events) < 1 || len(events) > 5 || events[len(events)-1].State != lease.State ||
		events[0].State != "preparing" || events[0].Reason != "reservation_persisted" {
		return false, errors.New("invalid or missing reservation receipt")
	}
	for _, event := range events {
		if event.At.IsZero() {
			return false, errors.New("missing lifecycle receipt timestamp")
		}
	}
	i := 1
	started := i < len(events) && events[i].State == "running"
	if started {
		if events[i].Reason != "verified_unit_active" {
			return false, errors.New("invalid running receipt")
		}
		i++
	}
	if i == len(events) {
		return started, nil
	}
	if events[i].State != "finalizing" {
		return false, errors.New("missing finalization receipt")
	}
	switch events[i].Reason {
	case "operator_stop", "pool_disabled", "interrupted_lifecycle", "lease_expired":
	case "running_unit_unverified":
		if !started {
			return false, errors.New("running unit was never verified")
		}
	case "launch_failed", "unverified_launch":
		if started {
			return false, errors.New("launch failure conflicts with verified running receipt")
		}
	default:
		return false, errors.New("unknown finalization receipt")
	}
	i++
	if i < len(events) && events[i].State == "quarantined" {
		if events[i].Reason != "destruction_unverified" {
			return false, errors.New("invalid quarantine receipt")
		}
		i++
	}
	if i == len(events) {
		return started, nil
	}
	if i != len(events)-1 || events[i].State != "destroyed" || events[i].Reason != "unit_inactive_and_stage_absent" {
		return false, errors.New("verified destruction receipt is missing or not terminal")
	}
	return started, nil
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
			return p.activeDecision(ctx, lease, "existing_lease")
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
	return p.activeDecision(ctx, lease, "lease_active")
}

// A host verification or durable ledger write may complete after the lease
// deadline. Recheck before returning an isolated decision; a stale running
// receipt does not renew the lease or release its resource commitments.
func (p *poolManager) activeDecision(ctx context.Context, lease *PoolLease, reason string) (PoolDecision, error) {
	if p.now().Before(lease.Expires) {
		return PoolDecision{Tier: "isolated", Reason: reason, Lease: lease}, nil
	}
	if err := p.finish(ctx, lease, "lease_expired"); err != nil {
		return PoolDecision{}, err
	}
	if p.state.Quarantined {
		return p.fallback("host_quarantined")
	}
	return p.fallback("lease_expired")
}

func (r *PoolResources) change(req PoolRequest, seconds int, bytes int64, direction int) {
	r.Instances += direction
	r.VCPUs += direction * req.VCPUs
	r.MemoryMiB += direction * (req.MemoryMiB + vmOverheadMiB)
	r.CPUSeconds += direction * req.VCPUs * seconds
	r.AssetBytes += int64(direction) * bytes
}

func (r PoolResources) within(cfg PoolConfig) bool {
	return r.Instances >= 0 && r.Instances <= cfg.MaxInstances && r.VCPUs >= 0 && r.VCPUs <= cfg.MaxVCPUs &&
		r.MemoryMiB >= 0 && r.MemoryMiB <= cfg.MaxMemoryMiB && r.CPUSeconds >= 0 && r.CPUSeconds <= cfg.MaxCPUSeconds &&
		r.AssetBytes >= 0 && r.AssetBytes <= cfg.MaxAssetBytes
}

func (state poolState) commitments() PoolResources {
	var used PoolResources
	for _, lease := range state.Leases {
		if lease.State == "destroyed" {
			continue
		}
		used.change(lease.Request, lease.Seconds, lease.AssetBytes, 1)
	}
	return used
}

func (cfg PoolConfig) resourceLimits() PoolResources {
	return PoolResources{Instances: cfg.MaxInstances, VCPUs: cfg.MaxVCPUs, MemoryMiB: cfg.MaxMemoryMiB,
		CPUSeconds: cfg.MaxCPUSeconds, AssetBytes: cfg.MaxAssetBytes}
}

func (p *poolManager) hasCapacity(req PoolRequest, seconds int, bytes int64) bool {
	used := p.state.commitments()
	used.change(req, seconds, bytes, 1)
	return used.within(p.cfg)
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
				if p.now().Before(lease.Expires) {
					continue
				}
				reason = "lease_expired"
			} else {
				reason = "running_unit_unverified"
			}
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
	return PoolReport{Site: p.cfg.Site, Enabled: p.state.Enabled, Quarantined: p.state.Quarantined, Refusals: p.state.Refusals,
		Leases: p.state.Leases, Reserved: p.state.commitments(), Limits: p.cfg.resourceLimits()}
}
