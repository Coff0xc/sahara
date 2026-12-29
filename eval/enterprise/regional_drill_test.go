package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/analytics"
	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/Coff0xc/sahara/internal/federation"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/google/uuid"
)

// One rehearsal uses six independent temporary signing identities and two
// separate durable European checkpoints. No real clock advancement or WAN.
type reconnectSite struct {
	journal    *federation.OfflineJournal
	grant      federation.OfflineGrant
	queued     federation.OfflineItem
	correction federation.SignedSummary
	alias      federation.SignedSummary
}

func drillSigned(t *testing.T, s federation.Summary, key ed25519.PrivateKey) federation.SignedSummary {
	t.Helper()
	signed, err := s.Sign(key)
	if err != nil {
		t.Fatal(err)
	}
	return signed
}

func (a *reconnectSite) step(t *testing.T, n int64, at time.Time, phase string, gate *federation.OfflineGate, enqueue, ack *federation.OfflineItem) federation.OfflineResult {
	t.Helper()
	link := "online"
	if n <= 3 {
		link = "hq_lost"
	}
	result, err := a.journal.Advance(t.Context(), federation.OfflineStep{Index: n, At: at, Link: link, Clock: "trusted", Free: 1 << 30, Gate: gate, Enqueue: enqueue, Ack: ack})
	if err != nil || result.Phase != phase || n <= 3 && !result.Alerts {
		t.Fatal("journal", n, result, err)
	}
	return result
}

func queueRegionalCorrection(t *testing.T, old federation.SignedSummary, key ed25519.PrivateKey, trust analytics.Trust, baseline, authority string, now time.Time) *reconnectSite {
	t.Helper()
	s := old.Summary
	original := s.Stream
	s.Stream = uuid.NewString()
	trust[s.Stream] = trust[original]
	alias := drillSigned(t, s, key)
	s.Revision++
	s.Previous = alias.Digest
	s.Generated = now.Add(-20 * time.Second)
	s.Heartbeat = s.Generated.Add(-time.Second)
	correction := drillSigned(t, s, key)
	start := now.Add(-24 * time.Hour)
	a := &reconnectSite{grant: federation.OfflineGrant{Home: s.Binding, Authority: authority, Epoch: 1, Lease: now.Add(time.Hour), Revision: 1, Baseline: baseline,
		Approval: "synthetic", Confirmed: start, Until: now.Add(time.Hour), OfflineSeconds: 30 * 3600, SettleSeconds: 30, MinimumFree: 1, Capacity: 4, Alerts: true},
		queued: federation.OfflineItem{Sequence: 1, Kind: "summary", Digest: correction.Digest}, correction: correction, alias: alias}
	var secret [32]byte
	if _, err := rand.Read(secret[:]); err != nil {
		t.Fatal(err)
	}
	dir, err := privatefile.MkdirTemp(t.TempDir(), "sahara-drill-")
	if err != nil {
		t.Fatal(err)
	}
	open := func(create bool) *federation.OfflineJournal {
		j, err := federation.OpenOffline(t.Context(), dir, secret, a.grant, create)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { j.Close() })
		return j
	}
	a.journal = open(true)
	a.step(t, 1, start, "autonomous", nil, nil, nil)
	a.step(t, 2, s.Generated, "autonomous", nil, &a.queued, nil)
	if err := a.journal.Close(); err != nil {
		t.Fatal(err)
	}
	a.journal = open(false)
	if state := a.step(t, 3, now, "autonomous", nil, nil, nil); state.Pending != 1 || state.Cursor != 0 {
		t.Fatal("lost pending correction", state)
	}
	gate := federation.OfflineGate{Home: a.grant.Home, Authority: a.grant.Authority, Epoch: a.grant.Epoch, Revision: 0, Baseline: a.grant.Baseline, Revocations: "clear"}
	if stale := a.step(t, 4, now.Add(time.Second), "paused", &gate, nil, nil); stale.Reason != "version_mismatch" || stale.Cursor != 0 || stale.Next != nil {
		t.Fatal(stale)
	}
	gate.Revision = a.grant.Revision
	fresh := a.step(t, 5, now.Add(2*time.Second), "reconciled", &gate, nil, nil)
	if fresh.Next == nil || *fresh.Next != a.queued || fresh.Cursor != 0 {
		t.Fatal("wrong correction on reconnect", fresh)
	}
	return a
}

func drillSummaryReview(t *testing.T, w federation.SummaryWindow, signed []federation.SignedSummary, trust analytics.Trust, now time.Time) federation.SummaryReview {
	t.Helper()
	raw, err := json.Marshal(signed)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"peer_ip", "session_key", "evidence", "model_input", "node_id", "credential_id", "approval_ref"} {
		if bytes.Contains(raw, []byte(`"`+key+`"`)) {
			t.Fatal("forbidden transfer", key)
		}
		bad := bytes.Replace(raw, []byte(`"summary":{`), []byte(`"summary":{"`+key+`":"private-marker",`), 1)
		if _, err = federation.ReadSignedSummaries(bytes.NewReader(bad)); !errors.Is(err, federation.ErrSummary) {
			t.Fatal("extra field accepted", key)
		}
	}
	input, err := federation.ReadSignedSummaries(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	review, err := federation.ReviewSummaries(w, input, trust, now)
	if err != nil {
		t.Fatal(err)
	}
	return review
}

// Establish the previously accepted EU baseline independently. The rejected
// next proposal must never be substituted for a known valid local grant.
func priorEuropeanBaseline(t *testing.T, v federation.ReviewInput, initialPlans []string, start time.Time) string {
	t.Helper()
	v.Local.Sites = slices.Clone(v.Local.Sites)
	v.Baseline.Targets = slices.Clone(v.Baseline.Targets)
	v.Baseline.Change = "initial-eu"
	for i, plan := range initialPlans {
		v.Local.Sites[i].Current = 1
		v.Local.Sites[i].Approved = plan
		v.Baseline.Targets[i].Expected = 1
		v.Baseline.Targets[i].Desired = 2
		v.Baseline.Targets[i].Plan = plan
	}
	when := start.Add(-24 * time.Hour)
	for i, plan := range initialPlans {
		report, err := v.Review(when)
		if err != nil || report.Status != "review" || len(report.Decisions) != 2 || report.Decisions[i].Operation == "" {
			t.Fatal("prior regional review", report, err)
		}
		d := report.Decisions[i]
		v.Receipts = append(v.Receipts, federation.Receipt{Site: d.Site, Operation: d.Operation, Issued: when, Completed: when.Add(time.Minute), Result: "verified", Actual: d.Target, Plan: plan, Loaded: true, SelfTest: true, Business: true})
		when = when.Add(2 * time.Minute)
	}
	done, err := v.Review(when)
	if err != nil || done.Status != "complete" || done.Authorized {
		t.Fatal("prior approval", done, err)
	}
	return done.Digest
}

func TestEnterpriseRegionalSignedRecovery(t *testing.T) {
	now := time.Date(2026, 12, 2, 7, 0, 0, 0, time.UTC)
	start := now.Add(-24 * time.Hour)
	plans, err := os.ReadFile("plan.synthetic.json")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile("region.synthetic.json")
	if err != nil {
		t.Fatal(err)
	}
	region, err := federation.Decode(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	region.Local.Sites = region.Local.Sites[:2]
	region.Baseline.Targets = region.Baseline.Targets[:1]
	proposal, err := region.Review(start)
	if err != nil || proposal.Status != "review" || proposal.Authorized || len(proposal.Decisions) != 1 || proposal.Decisions[0].Operation == "" {
		t.Fatal(proposal, err)
	}
	d := proposal.Decisions[0]
	receipt := federation.Receipt{Site: d.Site, Operation: d.Operation, Issued: start, Completed: start.Add(time.Minute), Result: "verified", Actual: d.Target,
		Plan: region.Baseline.Targets[0].Plan, Loaded: true, SelfTest: true, Business: true}
	region.Receipts = []federation.Receipt{receipt, receipt}
	accepted, err := region.Review(now)
	if err != nil || accepted.Status != "complete" || len(accepted.Decisions) != 1 || accepted.Decisions[0].Current != d.Target {
		t.Fatal(accepted, err)
	}
	region.Local.Current, region.Local.Digest = accepted.Target, accepted.Digest
	if repeated, err := region.Review(now); err != nil || repeated.Status != "already_accepted" || len(repeated.Decisions) != 0 {
		t.Fatal("duplicate promotion", repeated, err)
	}

	// Independently establish the European accepted baseline with the
	// European plan digests. It is never the APAC target or its approval.
	euraw := strings.NewReplacer("apac", "eu", "site-1", "eu-1", "site-2", "eu-2").Replace(string(raw))
	europe, err := federation.Decode(strings.NewReader(euraw))
	if err != nil {
		t.Fatal(err)
	}
	europe.Local.Sites = europe.Local.Sites[:2]
	var priorPlans []string
	for i := range europe.Local.Sites {
		europe.Local.Sites[i].Timezone = "Europe/Berlin"
		europe.Local.Sites[i].Maintenance = []string{"06:00", "10:00"}
	}
	roster := federation.SummaryWindow{Tenant: "lab-only", From: start.Add(-time.Hour), Until: start}
	trust := analytics.Trust{}
	var initial []federation.SignedSummary
	var euKeys []ed25519.PrivateKey
	nodes := map[string]bool{}
	changed := 0
	for i, id := range []string{"site-1", "site-2", "eu-1", "eu-2", "na-1", "na-2"} {
		area := []string{"apac", "eu", "na"}[i/2]
		var p enterprise.PlanReplay
		text := strings.NewReplacer("site-1", id, "apac", area).Replace(string(plans))
		if enterprise.Decode(strings.NewReader(text), &p) != nil {
			t.Fatal("site plan", id)
		}
		preview, err := enterprise.CompilePlan(p.Request, p.Directory, enterprise.LocalResources{CPUs: 4, FreeMiB: 4096, DiskFloorMiB: 64}, start)
		if err != nil || !preview.ValidFor(p.Directory) || len(p.Directory.Nodes) != 4 {
			t.Fatal("site preview", id, err)
		}
		if area == "apac" && region.Local.Sites[i].Approved != preview.PlanDigest {
			t.Fatal("APAC plan mismatch")
		}
		if area == "eu" {
			europe.Local.Sites[i-2].Approved = preview.PlanDigest
			europe.Baseline.Targets[i-2].Plan = preview.PlanDigest
			earlier := p
			earlier.Request.Plan, earlier.Directory.Plan = 1, 1
			old, err := enterprise.CompilePlan(earlier.Request, earlier.Directory, enterprise.LocalResources{CPUs: 4, FreeMiB: 4096, DiskFloorMiB: 64}, start.Add(-24*time.Hour))
			if err != nil || !old.ValidFor(earlier.Directory) {
				t.Fatal("old site plan", err)
			}
			priorPlans = append(priorPlans, old.PlanDigest)
		}
		generated := now.Add(-30 * time.Second)
		if area == "eu" {
			generated = start
		}
		data := federation.Summary{Binding: p.Directory.Binding, Stream: uuid.NewString(), From: roster.From, Until: roster.Until, Generated: generated,
			Heartbeat: generated.Add(-time.Second), Revision: 1, ActualRevision: p.Directory.Plan, TargetRevision: p.Directory.Plan}
		if id == d.Site {
			data.ActualRevision, data.TargetRevision = accepted.Decisions[0].Current, d.Target
			changed++
		}
		// Deterministic local synthetic observations. The aggregate must use
		// the two integer denominators, never average site percentages.
		for _, node := range p.Directory.Nodes {
			if _, err = p.Directory.Resolve(data.Binding, node.Node, node.Generation); err != nil || nodes[node.Key] {
				t.Fatal("scope", err)
			}
			nodes[node.Key] = true
			data.Registered++
			data.Healthy++
			for n := range i + 1 {
				data.Requests++
				if area == "eu" && n == 0 {
					data.Rejected++
				}
			}
		}
		pub, key, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		lineage := uuid.NewString()
		trust[data.Stream] = analytics.SitePin{PublicKey: hex.EncodeToString(pub), Lineage: lineage, Expires: now.Add(time.Hour)}
		roster.Sites = append(roster.Sites, federation.SummarySite{Binding: data.Binding, Lineage: lineage, RetentionDays: 7, MaxAgeSeconds: 120})
		initial = append(initial, drillSigned(t, data, key))
		if area == "eu" {
			euKeys = append(euKeys, key)
		} else {
			clear(key)
		}
	}
	if len(nodes) != 24 || changed != 1 {
		t.Fatal(len(nodes), changed)
	}
	prior := priorEuropeanBaseline(t, europe, priorPlans, start)
	europe.Local.Current, europe.Local.Digest = 1, prior
	europe.Baseline.Revision, europe.Baseline.Previous = 2, prior
	europe.Local.Paused = true
	paused, err := europe.Review(start)
	if err != nil || paused.Blocker != "region_paused" || paused.Digest == prior || len(paused.Decisions) != 0 {
		t.Fatal("local rejection", paused, err)
	}
	site := roster.Sites[0].Binding
	local := roster.Sites[2].Binding
	before := drillSummaryReview(t, roster, initial, trust, now)
	stale, err := federation.OverviewFor(before, site, "headquarters")
	if err != nil || stale.Totals.Stale != 2 || stale.Totals.Current != 4 || *stale.Totals.Requests != 56 || *stale.Totals.Rejected != 0 {
		t.Fatal("stale totals", stale, err)
	}
	eu, err := federation.OverviewFor(before, local, "region")
	if err != nil || len(eu.Regions) != 1 || eu.Totals.Requests != nil || eu.Totals.Stale != 2 {
		t.Fatal(eu, err)
	}
	for _, s := range eu.Regions[0].Sites {
		if s.Status != "stale" || s.SiteReading != nil {
			t.Fatal("stale data was exposed")
		}
	}

	connected := slices.Clone(initial)
	var waiting []*reconnectSite
	for i, key := range euKeys {
		a := queueRegionalCorrection(t, initial[i+2], key, trust, prior, europe.Local.Sites[i].Authority, now)
		clear(key)
		waiting = append(waiting, a)
		connected = append(connected, a.alias, a.correction, a.correction)
	}
	// A corrupted transfer must fail before acknowledging either journal.
	bad := slices.Clone(connected)
	bad[len(bad)-1].Summary.Requests++
	if failed, err := federation.ReviewSummaries(roster, bad, trust, now.Add(3*time.Second)); !errors.Is(err, federation.ErrSummary) || len(failed.Sites) > 0 {
		t.Fatal("corrupt transfer accepted", err)
	}
	validAt := now.Add(3 * time.Second)
	review := drillSummaryReview(t, roster, connected, trust, validAt)
	if review.Corrections != 2 || review.Duplicates != 4 {
		t.Fatal("bad correction accounting", review.Corrections, review.Duplicates)
	}
	view, err := federation.OverviewFor(review, site, "headquarters")
	if err != nil || len(view.Regions) != 3 || view.Worst != "eu" || view.Totals.Stale != 0 || view.Totals.Current != 6 ||
		*view.Totals.Requests != 84 || *view.Totals.Rejected != 8 {
		t.Fatal("incorrect total", view, err)
	}
	encoded, _ := json.Marshal(view)
	for _, private := range []string{"site_id", "site_stream", "heartbeat", "private-marker", "node_id", "site-1", "eu-1", "na-1", "signature", "lineage_id"} {
		if bytes.Contains(encoded, []byte(private)) {
			t.Fatal("headquarters saw site data", private)
		}
	}
	for i, row := range review.Sites {
		want := 2
		if i == 0 {
			want = 3
		}
		if row.Status != "current" || row.Data == nil || row.Data.ActualRevision != want || row.Data.TargetRevision != want || row.Data.Registered != 4 {
			t.Fatal("revision drift", row.Site)
		}
	}
	if v, err := federation.OverviewFor(review, local, "region"); err != nil || len(v.Regions) != 1 || v.Regions[0].Region != "eu" ||
		len(v.Regions[0].Sites) != 2 || *v.Totals.Requests != 28 || *v.Totals.Rejected != 8 {
		t.Fatal("regional scope", v, err)
	}
	// Reorder every packet and then deliver a second full copy. The raw
	// duplicate count grows, but all projections and totals stay unchanged.
	again := slices.Concat(connected, connected)
	slices.Reverse(again)
	repeated := drillSummaryReview(t, roster, again, trust, validAt)
	rerun, err := federation.OverviewFor(repeated, site, "headquarters")
	if err != nil || !reflect.DeepEqual(view, rerun) || repeated.Corrections != 2 || repeated.Duplicates != 16 {
		t.Fatal("retry changed totals", err)
	}
	for i, a := range waiting {
		row := review.Sites[i+2]
		if row.Data == nil || !reflect.DeepEqual(*row.Data, a.correction.Summary) {
			t.Fatal("unconfirmed correction")
		}
		if ack := a.step(t, 6, validAt, "settling", nil, nil, &a.queued); ack.Cursor != 1 || ack.Pending != 0 {
			t.Fatal(ack)
		}
		if duplicate := a.step(t, 7, validAt.Add(time.Second), "duplicate_ack", nil, nil, &a.queued); duplicate.Cursor != 1 || duplicate.Pending != 0 {
			t.Fatal(duplicate)
		}
		a.step(t, 8, validAt.Add(30*time.Second), "review_only", nil, nil, nil)
	}
	t.Logf("simulated=24h regions=%d sites=%d nodes=%d selected=%d unchanged=%d stale_before=%d stale_after=%d signed=%d corrections=%d retries=%d requests=%d rejected=%d", len(view.Regions), len(roster.Sites), len(nodes), changed, len(roster.Sites)-changed, stale.Totals.Stale, view.Totals.Stale, len(connected), review.Corrections, repeated.Duplicates, *view.Totals.Requests, *view.Totals.Rejected)
}
