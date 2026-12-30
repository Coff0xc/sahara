package hivm

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"time"

	"github.com/Coff0xc/sahara/internal/casework"
)

const maxPoolLedgerBytes = 32 << 20

// A preflight manifest freezes the reviewed case and approved pool limits.
// Host artifact sizes, availability and independent KVM evidence are outside
// this offline check.
type CasePreflight struct {
	Version            int         `json:"version"`
	Handoff            CaseHandoff `json:"handoff"`
	ConfigSHA256       string      `json:"config_sha256"`
	EffectiveSeconds   int         `json:"effective_seconds"`
	ReservedCPUSeconds int         `json:"reserved_cpu_seconds"`
	ReservedMemoryMiB  int         `json:"reserved_memory_mib"`
	CaseFrameBytes     int64       `json:"case_frame_bytes"`
	ManifestSHA256     string      `json:"manifest_sha256,omitempty"`
	TargetHostVerified bool        `json:"target_host_verified"`
}

// PrepareCasePreflight accepts a case bundle verified with its trusted key.
// The manifest digest must be retained independently when approving the run.
func PrepareCasePreflight(bundle casework.Bundle, cfg PoolConfig, site, event string, seconds int) (CasePreflight, error) {
	if err := cfg.validate(); err != nil {
		return CasePreflight{}, err
	}
	if cfg.Site != site {
		return CasePreflight{}, errors.New("case and reviewed pool configuration belong to different sites")
	}
	plan, err := PrepareCaseReplay(bundle, site, event, seconds)
	if err != nil {
		return CasePreflight{}, err
	}
	if err := cfg.validateRequest(plan.Request); err != nil {
		return CasePreflight{}, err
	}
	lifetime := min(plan.Request.Seconds, cfg.MaxIdleSeconds)
	var reservation PoolResources
	// A live host must also reserve at least one byte for approved artifacts.
	reservation.change(plan.Request, lifetime, plan.Request.caseAssetBytes()+1, 1)
	if !reservation.within(cfg) {
		return CasePreflight{}, errors.New("scoped case exceeds the reviewed pool budget")
	}
	configID, err := poolConfigID(cfg)
	if err != nil {
		return CasePreflight{}, err
	}
	report := CasePreflight{Version: 1, Handoff: plan, ConfigSHA256: configID,
		EffectiveSeconds: lifetime, ReservedCPUSeconds: reservation.CPUSeconds,
		ReservedMemoryMiB: reservation.MemoryMiB, CaseFrameBytes: plan.Request.caseAssetBytes()}
	raw, err := json.Marshal(report)
	if err != nil {
		return CasePreflight{}, err
	}
	report.ManifestSHA256 = evidenceDigest(raw)
	return report, nil
}

type CaseAcceptanceOptions struct {
	Site                  string
	Event                 string
	Seconds               int
	ApprovedHandoffSHA256 string
	ManifestSHA256        string
	LedgerSHA256          string
	LeaseID               string
}

// CaseAcceptance confirms consistency of an independently pinned ledger and
// the approved scoped receipt. It cannot attest that a real guest booted or
// produced the ledger: target-host acceptance requires independent evidence.
type CaseAcceptance struct {
	Version                    int       `json:"version"`
	Site                       string    `json:"site"`
	CaseSnapshotSHA256         string    `json:"case_snapshot_sha256"`
	Event                      string    `json:"event_id"`
	BusinessRevision           int       `json:"business_revision"`
	DeploymentGeneration       int       `json:"deployment_generation"`
	HandoffSHA256              string    `json:"handoff_sha256"`
	ConfigSHA256               string    `json:"config_sha256"`
	ManifestSHA256             string    `json:"manifest_sha256"`
	LedgerSHA256               string    `json:"ledger_sha256"`
	Lease                      string    `json:"lease"`
	ImageSHA256                string    `json:"image_sha256"`
	ResultSHA256               string    `json:"result_sha256"`
	EffectiveSeconds           int       `json:"effective_seconds"`
	ReservedCPUSeconds         int       `json:"reserved_cpu_seconds"`
	ReservedMemoryMiB          int       `json:"reserved_memory_mib"`
	ReservedAssetBytes         int64     `json:"reserved_asset_bytes"`
	Expires                    time.Time `json:"expires"`
	DestroyedAt                time.Time `json:"destroyed_at"`
	SoftwareReceiptVerified    bool      `json:"software_receipt_verified"`
	AllCommitmentsClosed       bool      `json:"all_commitments_closed"`
	TargetHostVerified         bool      `json:"target_host_verified"`
	TargetHostEvidenceRequired bool      `json:"target_host_evidence_required"`
}

func VerifyCaseAcceptance(bundle casework.Bundle, cfg PoolConfig, opts CaseAcceptanceOptions, ledger io.Reader) (CaseAcceptance, error) {
	preflight, err := PrepareCasePreflight(bundle, cfg, opts.Site, opts.Event, opts.Seconds)
	if err != nil {
		return CaseAcceptance{}, err
	}
	if opts.ApprovedHandoffSHA256 != preflight.Handoff.Request.BeforeSHA256 || opts.ManifestSHA256 != preflight.ManifestSHA256 {
		return CaseAcceptance{}, errors.New("case or target manifest differs from the approved preflight")
	}
	if !leaseID.MatchString(opts.LeaseID) {
		return CaseAcceptance{}, errors.New("independent ledger digest and lease identifier are required")
	}
	state, err := readReviewedPoolState(ledger, cfg, preflight.ConfigSHA256, opts.LedgerSHA256)
	if err != nil {
		return CaseAcceptance{}, err
	}
	if state.Enabled || state.Quarantined {
		return CaseAcceptance{}, errors.New("offline acceptance requires a disabled, non-quarantined pool")
	}
	var selected *PoolLease
	var boundaries []reservationBoundary
	now := time.Now().UTC()
	for i := range state.Leases {
		lease := &state.Leases[i]
		if lease.ID == opts.LeaseID {
			selected = lease
			if lease.Request != preflight.Handoff.Request {
				return CaseAcceptance{}, errors.New("lease request differs from the approved case, revision or budget")
			}
		}
		if err := verifyClosedLifecycle(*lease, lease.ID == opts.LeaseID, now); err != nil {
			return CaseAcceptance{}, fmt.Errorf("lease %s: %w", lease.ID, err)
		}
		boundaries = append(boundaries, reservationBoundary{lease.Events[0].At, lease, true},
			reservationBoundary{lease.Events[len(lease.Events)-1].At, lease, false})
	}
	if selected == nil {
		return CaseAcceptance{}, errors.New("approved lease is absent from the reviewed ledger")
	}
	if err := verifyReservationHistory(cfg, boundaries); err != nil {
		return CaseAcceptance{}, err
	}
	if err := verifyRecordedResult(*selected); err != nil {
		return CaseAcceptance{}, err
	}
	return CaseAcceptance{Version: 1, Site: opts.Site, CaseSnapshotSHA256: preflight.Handoff.Snapshot,
		Event: preflight.Handoff.Event, BusinessRevision: preflight.Handoff.Revision,
		DeploymentGeneration: preflight.Handoff.Generation, HandoffSHA256: opts.ApprovedHandoffSHA256,
		ConfigSHA256: preflight.ConfigSHA256, ManifestSHA256: preflight.ManifestSHA256, LedgerSHA256: opts.LedgerSHA256,
		Lease: selected.ID, ImageSHA256: selected.ImageSHA256, ResultSHA256: selected.AfterSHA256,
		EffectiveSeconds: selected.Seconds, ReservedCPUSeconds: preflight.ReservedCPUSeconds,
		ReservedMemoryMiB: preflight.ReservedMemoryMiB, ReservedAssetBytes: selected.AssetBytes,
		Expires: selected.Expires, DestroyedAt: selected.Events[len(selected.Events)-1].At,
		SoftwareReceiptVerified: true, AllCommitmentsClosed: true, TargetHostEvidenceRequired: true}, nil
}

func verifyClosedLifecycle(lease PoolLease, requireRunning bool, now time.Time) error {
	events := lease.Events
	started, err := verifyLeaseLifecycle(lease)
	if err != nil {
		return err
	}
	if lease.State != "destroyed" || (requireRunning && !started) {
		return errors.New("unresolved commitment or missing required running receipt")
	}
	reservationTime := lease.Expires.Add(-time.Duration(lease.Seconds) * time.Second)
	if events[0].At.Before(reservationTime) || !events[0].At.Before(lease.Expires) ||
		lease.AssetBytes <= lease.Request.caseAssetBytes() {
		return errors.New("invalid lease expiry or reserved asset evidence")
	}
	for i, event := range events {
		if event.At.IsZero() || event.At.After(now) || (i > 0 && event.At.Before(events[i-1].At)) {
			return errors.New("lease receipts are missing trustworthy chronology")
		}
	}
	finalizing := 1
	if started {
		if !events[1].At.Before(lease.Expires) {
			return errors.New("lease expired before verified start")
		}
		finalizing++
	}
	if events[finalizing].Reason == "lease_expired" && events[finalizing].At.Before(lease.Expires) {
		return errors.New("expiration receipt precedes lease expiry")
	}
	return nil
}

type reservationBoundary struct {
	at    time.Time
	lease *PoolLease
	start bool
}

func verifyReservationHistory(cfg PoolConfig, boundaries []reservationBoundary) error {
	sort.Slice(boundaries, func(i, j int) bool {
		a, b := boundaries[i], boundaries[j]
		if a.at.Equal(b.at) {
			// Conservatively count reservations that share a timestamp.
			// Their order cannot be established from the ledger alone.
			return a.start && !b.start
		}
		return a.at.Before(b.at)
	})
	var used PoolResources
	for _, boundary := range boundaries {
		direction := -1
		if boundary.start {
			direction = 1
		}
		lease := boundary.lease
		used.change(lease.Request, lease.Seconds, lease.AssetBytes, direction)
		if !used.within(cfg) {
			return errors.New("recorded aggregate reservations exceed the approved pool budget")
		}
	}
	if used != (PoolResources{}) {
		return errors.New("recorded reservations leave unresolved commitments")
	}
	return nil
}

// The guest's fixed frame is deterministic for a scoped lease. Recreate only
// its expected receipt and compare the previously recorded matched digest.
// This verifies correspondence of the recorded result, not its physical origin.
func verifyRecordedResult(lease PoolLease) error {
	if !lease.Request.replayEnabled() || lease.CaseResult != caseResultMatched {
		return errors.New("scoped read has no matched result receipt")
	}
	binding := CaseDrive{Version: 1, Task: lease.Request.Task, Digest: lease.Request.BeforeSHA256}
	frame := caseWorldFrame{Lease: lease.ID, World: lease.Request.ReplayWorld}
	expected, err := restoreScopedRead(binding, frame)
	if err != nil {
		return err
	}
	var raw [caseDriveSize]byte
	if err := encodeCaseFrame(raw[:], expected); err != nil {
		return err
	}
	if lease.AfterSHA256 != evidenceDigest(raw[:]) {
		return errors.New("recorded result digest differs from the scoped lease receipt")
	}
	return nil
}

func evidenceDigest(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}
