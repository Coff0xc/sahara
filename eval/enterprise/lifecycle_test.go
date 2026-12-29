package main

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/Coff0xc/sahara/internal/fleet"
)

func lifecycleFixture(tb testing.TB) ([]byte, fleet.LifecycleReplay) {
	tb.Helper()
	data, err := os.ReadFile("lifecycle.synthetic.json")
	if err != nil {
		tb.Fatal(err)
	}
	var sample fleet.LifecycleReplay
	if err = enterprise.Decode(bytes.NewReader(data), &sample); err != nil {
		tb.Fatal(err)
	}
	return data, sample
}

func lifecycleAt(t *testing.T, sample fleet.LifecycleReplay, at int64, block string) fleet.LifecycleReport {
	t.Helper()
	data, err := json.Marshal(sample)
	if err != nil {
		t.Fatal(err)
	}
	var stdout bytes.Buffer
	want := 0
	if block != "" {
		want = 1
	}
	got := runLifecycle(bytes.NewReader(data), &stdout, time.Unix(at, 0).UTC())
	var r fleet.LifecycleReport
	if got != want || json.Unmarshal(stdout.Bytes(), &r) != nil || r.Reachability != "unknown" || r.Executed || r.Authorized ||
		(block == "" && len(r.Blockers) > 0) || (block != "" && (len(r.Blockers) != 1 || r.Blockers[0] != block)) {
		t.Fatalf("exit=%d expected %d, reason=%q, report=%s", got, want, block, stdout.String())
	}
	return r
}

func TestLifecycleRecordedRecovery(t *testing.T) {
	_, sample := lifecycleFixture(t)
	ready := sample.Materials.MaterialsReady
	at := ready + 900
	r := lifecycleAt(t, sample, at, "")
	if r.State != "business_checked" || r.BusinessSeconds == nil || *r.BusinessSeconds != 240 || r.AppliedCount != 4 {
		t.Fatal(r)
	}
	// After a completed installation the original fleet import window may
	// lapse. Starting a new installation after it closes is still prohibited.
	lifecycleAt(t, sample, sample.Registration.Expires+1, "")
	history := sample.Receipts
	sample.Receipts = []fleet.LifecycleReceipt{}
	sample.Goal = "preflight"
	if r = lifecycleAt(t, sample, ready, ""); r.State != "registered" || r.BusinessSeconds != nil {
		t.Fatal(r)
	}
	lifecycleAt(t, sample, sample.Registration.Expires, "installation_window_closed")
	sample.Goal = "business"
	for _, stage := range []string{"registered", "installed", "loaded", "loopback_checked"} {
		if r = lifecycleAt(t, sample, at, "business_check_missing"); r.State != stage || r.BusinessSeconds != nil {
			t.Fatal(r)
		}
		sample.Receipts = append(sample.Receipts, history[len(sample.Receipts)])
	}
	// Resume after a partial journal and replay the original operations.
	sample.Receipts = append(sample.Receipts, history...)
	sample.Receipts = append(sample.Receipts, history...)
	if r = lifecycleAt(t, sample, at, ""); r.AppliedCount != 4 || r.DuplicateCount != 8 || r.State != "business_checked" {
		t.Fatal(r)
	}
	sample.Receipts[4].At++
	lifecycleAt(t, sample, at, "operation_conflict")
}

func TestLifecycleConstraints(t *testing.T) {
	for _, test := range []struct {
		name, reason string
		mutate       func(*fleet.LifecycleReplay)
	}{
		{"materials missing", "readiness_unconfirmed", func(f *fleet.LifecycleReplay) { f.Materials.MaterialsReady = 0 }},
		{"future material", "readiness_unconfirmed", func(f *fleet.LifecycleReplay) { f.Materials.PositionReady += 2000 }},
		{"disk unavailable", "local_disk_insufficient", func(f *fleet.LifecycleReplay) { f.Materials.FreeMiB = 0 }},
		{"site approval", "approval_missing", func(f *fleet.LifecycleReplay) { f.Plan.Request.Profile.Approval = "" }},
		{"position approval", "zone_gaps", func(f *fleet.LifecycleReplay) { f.Plan.Request.Profile.Positions[0].Approval = "" }},
		{"wrong position", "position_unapproved", func(f *fleet.LifecycleReplay) { f.Target.Position = "other" }},
		{"wrong instance", "position_unapproved", func(f *fleet.LifecycleReplay) { f.Target.Instance = "other/site-1/node-1/1/vpn" }},
		{"modified plan", "plan_changed", func(f *fleet.LifecycleReplay) { f.Plan.Request.Targets[0].Asset = "other" }},
		{"altered bundle", "artifact_mismatch", func(f *fleet.LifecycleReplay) { f.Materials.BundleDigest = fleet.SHA256([]byte("other")) }},
		{"different generation", "registration_mismatch", func(f *fleet.LifecycleReplay) { f.Registration.Nodes[0].Version++ }},
		{"revoked node", "registration_mismatch", func(f *fleet.LifecycleReplay) { f.Registration.Nodes[0].State = "revoked" }},
		{"inactive batch", "registration_mismatch", func(f *fleet.LifecycleReplay) { f.Registration.State = "prepared" }},
		{"cross-target proof", "receipt_unbound", func(f *fleet.LifecycleReplay) { f.Receipts[1].TargetDigest = fleet.SHA256([]byte("other")) }},
		{"mixed proofs", "receipt_order_or_proof_conflict", func(f *fleet.LifecycleReplay) { f.Receipts[2].Proof = f.Receipts[1].Proof }},
		{"stage missing", "receipt_order_or_proof_conflict", func(f *fleet.LifecycleReplay) { f.Receipts = append(f.Receipts[:1], f.Receipts[2:]...) }},
		{"clock regression", "receipt_outside_window", func(f *fleet.LifecycleReplay) { f.Receipts[1].At = f.Receipts[0].At - 1 }},
		{"self-check failed", "stage_not_passed", func(f *fleet.LifecycleReplay) { f.Receipts[2].Outcome = "failed" }},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, s := lifecycleFixture(t)
			test.mutate(&s)
			lifecycleAt(t, s, s.Registration.Created+1200, test.reason)
		})
	}
}

func TestLifecycleRetirement(t *testing.T) {
	_, s := lifecycleFixture(t)
	s.Goal = "retire"
	last := s.Receipts[len(s.Receipts)-1].At
	at := last + 600
	lifecycleAt(t, s, at, "retirement_unconfirmed")
	count := func(n int) *int { return &n }
	digest := fleet.SHA256([]byte("synthetic verified archive"))
	base := fleet.RetirementEvidence{
		Approval: "retire-approval", From: last, Until: at + 1, TargetDigest: s.Target.Digest(),
		ExpectedArchive: digest, VerifiedArchive: digest, Action: "verify", Disabled: true, Autostart: "absent",
		Undelivered: count(0), Holds: count(0), Revocation: fleet.NodeStatus{ID: "node-1", State: "revoked", Version: 2},
		ArchivedAt: last + 1, RevokedAt: last + 2, CheckedAt: last + 3, Instances: count(0), Grants: count(0),
	}
	s.Retirement = &base
	if got := lifecycleAt(t, s, at, ""); got.State != "retired" {
		t.Fatal(got)
	}
	for _, test := range []struct {
		name, reason string
		mutate       func(*fleet.RetirementEvidence)
	}{
		{"expired", "retirement_not_authorized", func(r *fleet.RetirementEvidence) { r.Until = at }},
		{"active hold", "evidence_hold_or_unknown", func(r *fleet.RetirementEvidence) { r.Holds = count(1) }},
		{"pending", "delivery_not_settled", func(r *fleet.RetirementEvidence) { r.Undelivered = count(1) }},
		{"archive changed", "archive_or_retirement_unverified", func(r *fleet.RetirementEvidence) { r.VerifiedArchive = fleet.SHA256([]byte("different")) }},
		{"archive late", "retirement_order_invalid", func(r *fleet.RetirementEvidence) { r.ArchivedAt = at }},
		{"unrevoked", "management_not_revoked", func(r *fleet.RetirementEvidence) { r.Revocation.State = "active" }},
		{"old generation", "management_not_revoked", func(r *fleet.RetirementEvidence) { r.Revocation.Version = 1 }},
		{"autostart registered", "autostart_unresolved", func(r *fleet.RetirementEvidence) { r.Autostart = "registered" }},
		{"instances remain", "residual_or_unknown", func(r *fleet.RetirementEvidence) { r.Instances = count(2) }},
		{"grants remain", "residual_or_unknown", func(r *fleet.RetirementEvidence) { r.Grants = count(2) }},
	} {
		t.Run(test.name, func(t *testing.T) {
			copy := base
			test.mutate(&copy)
			s.Retirement = &copy
			if got := lifecycleAt(t, s, at, test.reason); got.State == "retired" {
				t.Fatal(got)
			}
		})
	}
	s.Retirement = &base
	data, _ := json.Marshal(s)
	missing := strings.Replace(string(data), `"active_holds":0,`, "", 1)
	var out bytes.Buffer
	if code := runLifecycle(strings.NewReader(missing), &out, time.Unix(at, 0).UTC()); code != 1 || !strings.Contains(out.String(), "evidence_hold_or_unknown") {
		t.Fatal(code, out.String())
	}
}

func TestLifecycleInputAndOutput(t *testing.T) {
	data, s := lifecycleFixture(t)
	at := time.Unix(s.Registration.Created+3600, 0)
	for _, raw := range []string{"", string(data) + string(data), strings.Repeat(" ", (1<<20)+1),
		strings.Replace(string(data), "{", `{"Goal":"retire",`, 1),
		strings.Replace(string(data), "{", `{"goal":"retire",`, 1),
		strings.Replace(string(data), "{", `{"address":"synthetic.invalid",`, 1),
		strings.Replace(string(data), "{", `{"online_verified":true,`, 1)} {
		var out bytes.Buffer
		if code := runLifecycle(strings.NewReader(raw), &out, at); code != 2 || out.Len() != 0 {
			t.Fatal(code, out.String())
		}
	}
}

func BenchmarkLifecycleReplay(b *testing.B) {
	data, s := lifecycleFixture(b)
	at := time.Unix(s.Registration.Created+3600, 0)
	for b.Loop() {
		if code := runLifecycle(bytes.NewReader(data), io.Discard, at); code != 0 {
			b.Fatal(code)
		}
	}
}
