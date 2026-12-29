package enterprise

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

	"github.com/Coff0xc/sahara/internal/casework"
	"github.com/Coff0xc/sahara/internal/defensereview"
	"github.com/Coff0xc/sahara/internal/job"
	"github.com/Coff0xc/sahara/internal/operator"
)

const RegressionFormat = "sahara-synthetic-regression-v1"

var ErrRegression = errors.New("synthetic regression evidence unavailable")

type RegressionBaseline struct {
	Format string                  `json:"format"`
	Source string                  `json:"source"`
	Plan   defensereview.BuildPlan `json:"plan"`
	SHA    string                  `json:"plan_sha256"`
	Site   string                  `json:"site_public_hex"`
	Review string                  `json:"review_public_hex"`
	Items  []RegressionMaterial    `json:"materials"`
}

type RegressionMaterial struct {
	Delivery DeliveryRecord           `json:"accepted_source"`
	Control  casework.Bundle          `json:"synthetic_control"`
	Review   defensereview.Audit      `json:"audit"`
	Run      defensereview.Regression `json:"regression"`
}

func RegressionClock() time.Time { return time.Date(2027, 2, 23, 15, 0, 0, 0, time.UTC) }

// A supplemental, normalized read/denial control is a synthetic fixture,
// never an inferred action of the original case. Its business proofs come
// from the same E25 projection as the accepted E35 source. The initial
// approval and the later withdrawal provide two distinct observed revisions.
func (l DeliveryLaboratory) regressionControl(index int) (casework.Snapshot, error) {
	var bad casework.Snapshot
	if index != 0 && index != 6 {
		return bad, ErrRegression
	}
	line := capabilityLines[index/6]
	source := deliveryScenario{site: l.slot, number: index + 1, template: line}
	_, engine, err := calendarObject(l.calendar.Spec, line, l.calendar.Objects[index/6].Input.PlacementUntil)
	if err != nil {
		return bad, err
	}
	start := time.Date(2027, 2, 22, 14, 0, 0, 0, time.UTC)
	snapshot := casework.Snapshot{Case: casework.Case{ID: source.id(5, 0, 0), Anchor: source.id(6, 0, 1), Created: start.Add(5 * time.Minute).UnixMilli(), Revision: 1},
		Related: []casework.Fact{}, Edges: []casework.Edge{}, Gaps: []casework.Gap{}, Reviews: []casework.Review{}}
	for i, offset := range []time.Duration{0, 5 * time.Second, 4 * time.Minute} {
		at := start.Add(offset)
		view, rev := engine.ProjectAt("http", at)
		expected, ok := l.calendar.At(line, at, at)
		if !ok || expected.SourceRef != view.SourceEvent || expected.Revision != rev || expected.Status != view.Status {
			return bad, ErrRegression
		}
		action, status := job.Open, 200
		if i == 1 {
			action, status = job.Submit, 403
		}
		f := casework.ProjectEvent(source.id(6, 0, i+1), source.id(7, 0, 1), "http", i+1, at.UnixMilli(), action, nil)
		f.ScenarioVersion = line + "@1"
		f.Business = casework.ProjectBusiness(job.Object{Revision: rev, Generation: 1, Business: &view}, at.UnixMilli(), status)
		if f.Business == nil {
			return bad, ErrRegression
		}
		if i == 1 {
			f.Decision = "validated_write_denied"
		}
		snapshot.Facts = append(snapshot.Facts, f)
	}
	snapshot.Findings = casework.Evaluate(snapshot.Facts, snapshot.Edges, snapshot.Gaps)
	return snapshot, nil
}

func freezeRegressionItem(ctx context.Context, l DeliveryLaboratory, index int, record DeliveryRecord, key, reviewer ed25519.PrivateKey) (RegressionMaterial, error) {
	var item RegressionMaterial
	if record.Receipt == nil {
		return item, ErrRegression
	}
	snapshot, err := l.regressionControl(index)
	if err != nil {
		return item, err
	}
	item.Delivery = record
	item.Control, err = casework.Sign(snapshot, key)
	if err != nil {
		return item, err
	}
	who := func(action string, after int64) defensereview.Decision {
		d := defensereview.Decision{Action: action, At: snapshot.Case.Created + after, Actor: "operator:synthetic-analyst", Role: operator.Analyst}
		if action == "approve" || action == "signoff" {
			d.Actor = "operator:synthetic-approver"
			d.Role = operator.Approver
		}
		return d
	}
	id := (deliveryScenario{site: l.slot, number: index + 1}).id(8, 0, 1)
	r, err := defensereview.NewRegression(item.Control, "", "access-control", id, who("create", 1), key)
	if err != nil {
		return item, err
	}
	if r.Plan == nil || r.Status != "pending" || r.Controls == nil {
		return item, ErrRegression
	}
	item.Review, err = defensereview.MakeAudit(item.Control, *r.Plan, reviewer, false)
	if err != nil || item.Review.Result != "cleared_for_offline_regression" {
		return item, ErrRegression
	}
	for i, action := range []string{"approve", "run", "verify", "signoff"} {
		r, err = r.Advance(ctx, item.Control, who(action, int64(i+2)), key)
		if err != nil {
			return item, err
		}
	}
	if r.Status != "signed" || r.Verdict != "pass" || len(r.Details) != 1 {
		return item, ErrRegression
	}
	item.Run = r
	return item, nil
}

// FreezeRegression has no storage side effects. A caller must retain the
// previous plan and obtain approval for a new pin before changing a baseline.
func FreezeRegression(ctx context.Context, key, reviewer ed25519.PrivateKey) (RegressionBaseline, error) {
	var bad RegressionBaseline
	if len(key) != ed25519.PrivateKeySize || len(reviewer) != ed25519.PrivateKeySize {
		return bad, ErrRegression
	}
	site := key.Public().(ed25519.PublicKey)
	audit := reviewer.Public().(ed25519.PublicKey)
	if bytes.Equal(site, audit) {
		return bad, ErrRegression
	}
	result := RegressionBaseline{Format: RegressionFormat, Source: "synthetic", Site: hex.EncodeToString(site), Review: hex.EncodeToString(audit)}
	for slot := 1; slot <= 6; slot++ {
		if err := ctx.Err(); err != nil {
			return bad, err
		}
		l, err := NewDeliveryLaboratory(slot)
		if err != nil {
			return bad, err
		}
		unsigned, err := l.Export(key)
		if err != nil {
			return bad, err
		}
		signed, err := l.Countersign(unsigned, site, reviewer)
		if err != nil {
			return bad, err
		}
		for _, i := range []int{0, 6} {
			m, err := freezeRegressionItem(ctx, l, i, signed[i], key, reviewer)
			if err != nil {
				return bad, err
			}
			result.Items = append(result.Items, m)
			result.Plan.Entries = append(result.Plan.Entries, defensereview.BuildEntry{ID: m.Run.ID, Input: m.Run.InputSHA, Expected: m.Run.Details[0].SHA})
		}
	}
	if !result.Plan.Valid() {
		return bad, ErrRegression
	}
	result.SHA = digest(result.Plan)
	return result, nil
}

func (l DeliveryLaboratory) acceptedSource(index int, record DeliveryRecord, site, review ed25519.PublicKey) string {
	if len(record.Views) != 1 || len(record.Bundles) != 1 || len(record.Manifest.Archive.Sources) != 1 {
		return "missing"
	}
	if len(record.Views[0].Gaps) != 0 || record.Views[0].Receipts != 1 || record.Views[0].Conclusion != "confirmed_business_receipt" {
		return "insufficient"
	}
	if record.Receipt == nil {
		return "unsigned"
	}
	raw, err := json.Marshal(record.Manifest)
	if err != nil {
		return "invalid"
	}
	archive, err := casework.VerifyManifest(bytes.NewReader(raw), deliveryInputs(record), site)
	if err != nil || len(archive.Conflicts) != 0 {
		return "invalid"
	}
	versions, err := l.evidence(index)
	if err != nil || len(versions) != 1 || archive.Sources[0] != deliverySource(versions[0].view) || digest(record.Views[0]) != digest(versions[0].view) || digest(record.Bundles[0].Snapshot) != digest(versions[0].snapshot) {
		return "source_mismatch"
	}
	expected, msg := deliveryBody(record)
	expected.Signature = record.Receipt.Signature
	sig, err := hex.DecodeString(record.Receipt.Signature)
	if err != nil || expected != *record.Receipt || hex.EncodeToString(sig) != expected.Signature || !ed25519.Verify(review, msg, sig) {
		return "invalid_receipt"
	}
	return ""
}
