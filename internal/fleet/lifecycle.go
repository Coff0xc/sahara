package fleet

import (
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"time"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/enterprise"
)

const LifecycleFormat = "sahara-lifecycle-replay-v1"

var ErrLifecycle = errors.New("invalid lifecycle replay")
var lifecycleID = regexp.MustCompile("^[a-z][a-z0-9_-]{0,62}$")

// LifecycleReplay accepts only approved metadata and redacted receipts. It
// neither receives a device bundle or identity nor contacts a control origin.
// A consistent replay is not proof that an operator signed the source files.
type LifecycleReplay struct {
	Format       string                `json:"format"`
	Goal         string                `json:"goal"`
	Plan         enterprise.PlanReplay `json:"placement"`
	Target       LifecycleTarget       `json:"target"`
	Registration Status                `json:"registration"`
	Materials    LifecycleMaterials    `json:"materials"`
	Receipts     []LifecycleReceipt    `json:"receipts"`
	Retirement   *RetirementEvidence   `json:"retirement,omitempty"`
}

type LifecycleTarget struct {
	Position     string `json:"position_id"`
	Instance     string `json:"instance_id"`
	PlanDigest   string `json:"plan_sha256"`
	BatchID      string `json:"batch_id"`
	BatchDigest  string `json:"batch_sha256"`
	BundleDigest string `json:"bundle_sha256"`
}

type LifecycleMaterials struct {
	PositionReady  int64  `json:"position_ready_at"`
	MaterialsReady int64  `json:"materials_ready_at"`
	Registered     int64  `json:"registered_at"`
	BundleDigest   string `json:"bundle_sha256"`
	CPUs           int    `json:"available_cpus"`
	FreeMiB        int64  `json:"free_mib"`
}

// TargetDigest commits to the plan, position, exact instance including its
// generation, batch and approved artifact. Every retry uses one operation ID.
type LifecycleReceipt struct {
	Operation    string `json:"operation_id"`
	Stage        string `json:"stage"`
	At           int64  `json:"at"`
	Outcome      string `json:"outcome"`
	TargetDigest string `json:"target_sha256"`
	Proof        string `json:"evidence_sha256"`
}

// The legacy site-retire verify output reports a disabled site. Absence of
// instances and management grants needs separate observations after removal.
type RetirementEvidence struct {
	Approval        string     `json:"approval_ref"`
	From            int64      `json:"authorized_from"`
	Until           int64      `json:"expires_at"`
	TargetDigest    string     `json:"target_sha256"`
	ExpectedArchive string     `json:"expected_archive_sha256"`
	VerifiedArchive string     `json:"verified_archive_sha256"`
	Action          string     `json:"action"`
	Disabled        bool       `json:"disabled"`
	Autostart       string     `json:"current_user_autostart"`
	Undelivered     *int       `json:"undelivered"`
	Holds           *int       `json:"active_holds"`
	Revocation      NodeStatus `json:"revocation"`
	ArchivedAt      int64      `json:"archived_at"`
	RevokedAt       int64      `json:"revoked_at"`
	CheckedAt       int64      `json:"checked_at"`
	Instances       *int       `json:"remaining_instances"`
	Grants          *int       `json:"remaining_management_grants"`
}

type LifecycleReport struct {
	Format          string   `json:"format"`
	Source          string   `json:"source"`
	Goal            string   `json:"goal"`
	TargetDigest    string   `json:"target_sha256,omitempty"`
	State           string   `json:"last_confirmed_stage"`
	DuplicateCount  int      `json:"replayed_operations"`
	AppliedCount    int      `json:"distinct_receipts"`
	BusinessSeconds *int64   `json:"recorded_business_seconds,omitempty"`
	Reachability    string   `json:"external_reachability"`
	Authorized      bool     `json:"field_authorized"`
	Executed        bool     `json:"executed"`
	Blockers        []string `json:"blockers"`
}

func (target LifecycleTarget) Digest() string {
	raw, err := json.Marshal(target)
	if err != nil {
		return ""
	}
	return SHA256(raw)
}

// Check the exact fleet status projection. A prepared batch, a different
// generation, and a conflict are never evidence of successful enrollment.
func (l LifecycleReplay) registered(pos enterprise.PlanPosition) bool {
	b := l.Registration
	if b.BatchID != l.Target.BatchID || !lowerHex(b.BatchID, 32) || b.Digest != l.Target.BatchDigest || !lowerHex(b.Digest, 64) ||
		b.State != "active" || len(b.Nodes) == 0 || len(b.Nodes) > MaxNodes || b.Created <= 0 || b.Expires <= b.Created ||
		b.Expires-b.Created < 300 || b.Expires-b.Created > int64(MaxValidity/time.Second) || (b.Expires-b.Created)%60 != 0 ||
		l.Materials.Registered < b.Created || l.Materials.Registered >= b.Expires {
		return false
	}
	seen := map[string]bool{}
	found := false
	for _, node := range b.Nodes {
		if !config.ValidNodeID(node.ID) || seen[node.ID] || node.State != "active" || node.Version < 1 {
			return false
		}
		seen[node.ID] = true
		if node.ID == pos.Node && node.Version == pos.Generation {
			found = true
		}
	}
	return found
}

func (l LifecycleReplay) targetPosition(p enterprise.PlanPreview) (enterprise.PlanPosition, bool) {
	for _, pos := range l.Plan.Request.Profile.Positions {
		if pos.Position != l.Target.Position {
			continue
		}
		node, err := l.Plan.Directory.Resolve(p.Binding, pos.Node, pos.Generation)
		if err != nil || pos.Zone != node.Zone {
			continue
		}
		for _, delta := range p.Changes {
			if delta.Zone == pos.Zone && delta.To == l.Target.Instance && delta.To == node.Key+"/"+delta.Service &&
				slices.Contains(pos.Services, delta.Service) && slices.Contains(pos.Capabilities, delta.Service) {
				return pos, true
			}
		}
	}
	return enterprise.PlanPosition{}, false
}

func (l LifecycleReplay) Check(now time.Time) (LifecycleReport, error) {
	report := LifecycleReport{Format: "sahara-lifecycle-check-v1", Source: l.Plan.Request.Source, Goal: l.Goal,
		State: "unconfirmed", Reachability: "unknown", Blockers: []string{}}
	bad := func(code string) (LifecycleReport, error) {
		report.Blockers = append(report.Blockers, code)
		return report, nil
	}
	if now.IsZero() || l.Format != LifecycleFormat || (l.Plan.Request.Source != "synthetic" && l.Plan.Request.Source != "proposal") ||
		(l.Goal != "preflight" && l.Goal != "business" && l.Goal != "retire") ||
		l.Receipts == nil || len(l.Receipts) > 256 || l.Goal != "retire" && l.Retirement != nil {
		return LifecycleReport{}, ErrLifecycle
	}
	m := l.Materials
	ready := max(m.Registered, m.PositionReady, m.MaterialsReady)
	if m.Registered <= 0 || m.PositionReady <= 0 || m.MaterialsReady <= 0 || ready > now.Unix() {
		return bad("readiness_unconfirmed")
	}
	// Retirement reviews the historical installation against the original
	// window. It has an independent, current authorization checked below.
	at := now
	if l.Goal == "retire" {
		at = time.Unix(ready, 0)
	}
	plan, err := enterprise.CompilePlan(l.Plan.Request, l.Plan.Directory, enterprise.LocalResources{
		CPUs: m.CPUs, FreeMiB: m.FreeMiB, DiskFloorMiB: int64(config.Defaults().MinimumDiskMB),
	}, at)
	if err != nil {
		return LifecycleReport{}, err
	}
	if len(plan.Blockers) != 0 {
		report.Blockers = plan.Blockers
		return report, nil
	}
	if !plan.ValidFor(l.Plan.Directory) || plan.PlanDigest != l.Target.PlanDigest {
		return bad("plan_changed")
	}
	pos, ok := l.targetPosition(plan)
	if !ok {
		return bad("position_unapproved")
	}
	if !l.registered(pos) {
		return bad("registration_mismatch")
	}
	report.State = "registered"
	if !lowerHex(l.Target.BundleDigest, 64) || l.Target.BundleDigest != m.BundleDigest {
		return bad("artifact_mismatch")
	}
	report.TargetDigest = l.Target.Digest()
	if len(l.Receipts) == 0 && now.Unix() >= l.Registration.Expires {
		return bad("installation_window_closed")
	}
	stages := []string{"installed", "loaded", "loopback_checked", "business_checked"}
	last := ready
	seen := map[string]LifecycleReceipt{}
	proofs := map[string]bool{}
	for _, r := range l.Receipts {
		if !lifecycleID.MatchString(r.Operation) || !lowerHex(r.Proof, 64) || r.TargetDigest != report.TargetDigest {
			return bad("receipt_unbound")
		}
		if old, exists := seen[r.Operation]; exists {
			if r != old {
				return bad("operation_conflict")
			}
			report.DuplicateCount++
			continue
		}
		if len(seen) >= len(stages) || stages[len(seen)] != r.Stage || proofs[r.Proof] {
			return bad("receipt_order_or_proof_conflict")
		}
		recorded := time.Unix(r.At, 0)
		if r.At < last || r.At > now.Unix() || recorded.Before(l.Plan.Request.Profile.From) || !recorded.Before(l.Plan.Request.Profile.Until) {
			return bad("receipt_outside_window")
		}
		if r.Stage == "installed" && r.At >= l.Registration.Expires {
			return bad("installation_window_closed")
		}
		if r.Outcome != "passed" {
			return bad("stage_not_passed")
		}
		seen[r.Operation], proofs[r.Proof], last = r, true, r.At
		report.State = r.Stage
		report.AppliedCount = len(seen)
		if r.Stage == "business_checked" {
			elapsed := r.At - ready
			report.BusinessSeconds = &elapsed
		}
	}
	switch l.Goal {
	case "preflight":
		if len(seen) != 0 {
			return bad("already_installed")
		}
	case "business":
		if len(seen) != len(stages) {
			return bad("business_check_missing")
		}
	case "retire":
		if len(seen) == 0 || l.Retirement == nil {
			return bad("retirement_unconfirmed")
		}
		if reason := l.Retirement.check(pos, report.TargetDigest, last, now.Unix()); reason != "" {
			return bad(reason)
		}
		report.State = "retired"
	}
	return report, nil
}

func (r RetirementEvidence) check(pos enterprise.PlanPosition, target string, last, now int64) string {
	switch {
	case !lifecycleID.MatchString(r.Approval) || r.Approval == pos.Approval || r.From <= 0 || now < r.From || now >= r.Until || r.TargetDigest != target:
		return "retirement_not_authorized"
	case r.Holds == nil || *r.Holds != 0:
		return "evidence_hold_or_unknown"
	case r.Undelivered == nil || *r.Undelivered != 0:
		return "delivery_not_settled"
	case !r.Disabled || r.Action != "verify" || !lowerHex(r.ExpectedArchive, 64) || r.ExpectedArchive != r.VerifiedArchive:
		return "archive_or_retirement_unverified"
	case r.ArchivedAt < max(last, r.From) || r.RevokedAt < r.ArchivedAt || r.CheckedAt < r.RevokedAt || r.CheckedAt > now:
		return "retirement_order_invalid"
	case r.Revocation.ID != pos.Node || r.Revocation.State != "revoked" || r.Revocation.Version <= pos.Generation:
		return "management_not_revoked"
	case r.Autostart != "absent" && r.Autostart != "unsupported":
		return "autostart_unresolved"
	case r.Instances == nil || *r.Instances != 0 || r.Grants == nil || *r.Grants != 0:
		return "residual_or_unknown"
	}
	return ""
}
