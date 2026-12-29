package enterprise

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"database/sql"
	"encoding/hex"
	"time"

	"github.com/Coff0xc/sahara/internal/casework"
	"github.com/Coff0xc/sahara/internal/defenselab"
	"github.com/Coff0xc/sahara/internal/defensereview"
)

// The pin and both keys are supplied by a different channel from the
// evidence. The lab lease is fixed, callers cannot extend it in the archive.
type RegressionTrust struct {
	PlanSHA        string
	Site, Reviewer ed25519.PublicKey
}

type RegressionResult struct {
	Slot     int                       `json:"site_slot"`
	Template string                    `json:"template"`
	Status   string                    `json:"status"`
	Check    *defensereview.BuildCheck `json:"recomputed,omitempty"`
	Basis    string                    `json:"review_basis,omitempty"`
	Normal   *int                      `json:"normal_tasks,omitempty"`
	Lost     *int                      `json:"normal_lost,omitempty"`
}

type RegressionReport struct {
	Source     string             `json:"source"`
	SHA        string             `json:"plan_sha256"`
	Until      int64              `json:"expires_unix_ms"`
	Items      []RegressionResult `json:"items"`
	Purchase   int                `json:"purchase_unchanged"`
	Artifact   int                `json:"build_unchanged"`
	Blocked    int                `json:"blocked"`
	Changed    int                `json:"changed"`
	Current    bool               `json:"live_source_checked"`
	Pass       bool               `json:"pass"`
	Authorized bool               `json:"field_authorized"`
}

// The optional source is an already-open local store. No path, query,
// transport or user-provided current revision can be supplied in a plan.
type RegressionSource interface {
	RequireEnterpriseHome(context.Context, Binding, bool) error
	Read(context.Context, func(*sql.Tx) error) error
}

func regressionCurrent(ctx context.Context, db RegressionSource, b Binding, pair []RegressionMaterial) error {
	if db == nil || db.RequireEnterpriseHome(ctx, b, false) != nil {
		return ErrScope
	}
	return db.Read(ctx, func(tx *sql.Tx) error {
		var home string
		if err := tx.QueryRowContext(ctx, "SELECT binding FROM enterprise_inventory ORDER BY revision DESC LIMIT 1").Scan(&home); err != nil || home != b.Key() {
			return ErrScope
		}
		for _, item := range pair {
			for _, want := range []casework.Case{item.Delivery.Bundles[0].Snapshot.Case, item.Control.Snapshot.Case} {
				got := casework.Case{ID: want.ID}
				if err := tx.QueryRowContext(ctx, "SELECT anchor_event,revision,created_ms FROM investigation_cases WHERE id=?", want.ID).Scan(&got.Anchor, &got.Revision, &got.Created); err != nil {
					return err
				}
				if got != want {
					return ErrRevision
				}
			}
			var revision int
			var raw []byte
			if err := tx.QueryRowContext(ctx, "SELECT revision,record FROM defense_regressions WHERE id=? AND case_id=?", item.Run.ID, item.Run.CaseID).Scan(&revision, &raw); err != nil {
				return err
			}
			// Require the exact signed regression and case, not just a matching
			// revision counter. The frozen pair was independently verified first.
			var current struct {
				Case   casework.Bundle          `json:"case"`
				Report defensereview.Regression `json:"report"`
			}
			if revision != item.Run.Revision || Decode(bytes.NewReader(raw), &current) != nil || digest(current.Case) != digest(item.Control) || digest(current.Report) != digest(item.Run) {
				return ErrRevision
			}
		}
		return nil
	})
}

func (l DeliveryLaboratory) checkRegressionItem(ctx context.Context, trust RegressionTrust, entry defensereview.BuildEntry, index int, m RegressionMaterial, now time.Time, out *RegressionResult) string {
	if reason := l.acceptedSource(index, m.Delivery, trust.Site, trust.Reviewer); reason != "" {
		return reason
	}
	r := m.Run
	if r.ID == "" || m.Control.Digest == "" || m.Review.Signature == "" {
		return "missing"
	}
	if r.CheckSignature(trust.Site) != nil {
		return "invalid"
	}
	if r.Status == "unknown" || r.Controls == nil || r.Plan == nil || len(r.Reasons) > 0 {
		return "insufficient"
	}
	if r.Status != "signed" || r.Verdict != "pass" || len(r.Events) != 5 || r.Events[4].Action != "signoff" || r.Events[4].At > now.UnixMilli() {
		return "unsigned"
	}
	if r.Candidate != "access-control" || entry.Expected == "" || !entry.Matches(r) || r.Runs != 1 || r.History == nil || r.Catalog == nil {
		return "outdated"
	}
	expected, err := l.regressionControl(index)
	if err != nil || digest(m.Control.Snapshot) != digest(expected) {
		return "source_mismatch"
	}
	if err = defensereview.VerifyAudit(m.Control, *r.Plan, m.Review, trust.Reviewer); err != nil {
		return "review_rejected"
	}
	out.Basis = m.Review.Proposal
	check, err := r.CheckBuild(ctx, m.Control, trust.Site)
	if err != nil {
		return "invalid"
	}
	out.Check = &check
	if check.Status != "unchanged" && check.Status != "changed" {
		return check.Status
	}
	// CheckBuild has already evaluated the active catalog. If its hash
	// equals the signed expectation, the counters below are those results.
	if check.Status == "unchanged" {
		for _, score := range r.Details[0].Branches {
			if score.Policy == r.Candidate && score.Impact != nil {
				out.Normal, out.Lost = &score.Normal, &score.Impact.NormalLost
				if score.Impact.NormalLost != 0 || score.Normal != score.Complete {
					return "normal_task_loss"
				}
				return check.Status
			}
		}
		return "invalid"
	}
	// A changed build must report current normal-task losses instead of
	// silently reporting the pre-approved result.
	scores, err := defenselab.CompareCatalogVersion(ctx, r.History.Checkpoint, "", r.Catalog.Version)
	if err != nil {
		return "invalid"
	}
	for _, s := range scores.Branches {
		if s.Policy == r.Candidate {
			out.Normal, out.Lost = &s.NormalTasks, &s.AdditionalNormalTasksLost
			return check.Status
		}
	}
	return "invalid"
}

// CheckRegression verifies the frozen archive first. A non-nil current map
// requests a second, mandatory check per site in one local transaction.
// A missing site, untrusted binding or changed case blocks that site's pair.
func CheckRegression(ctx context.Context, baseline RegressionBaseline, trust RegressionTrust, now time.Time, current map[Binding]RegressionSource) (RegressionReport, error) {
	var bad RegressionReport
	if ctx.Err() != nil {
		return bad, ctx.Err()
	}
	if baseline.Format != RegressionFormat || baseline.Source != "synthetic" || len(baseline.Items) > 12 || len(baseline.Plan.Entries) != 12 ||
		!baseline.Plan.Valid() || baseline.Plan.MaxChanged != 0 || baseline.SHA != trust.PlanSHA || digest(baseline.Plan) != trust.PlanSHA ||
		len(trust.Site) != ed25519.PublicKeySize || len(trust.Reviewer) != ed25519.PublicKeySize || bytes.Equal(trust.Site, trust.Reviewer) ||
		baseline.Site != hex.EncodeToString(trust.Site) || baseline.Review != hex.EncodeToString(trust.Reviewer) {
		return bad, ErrRegression
	}
	start := time.Date(2027, 2, 22, 14, 6, 0, 0, time.UTC)
	until := start.Add(30 * 24 * time.Hour)
	out := RegressionReport{Source: "synthetic", SHA: trust.PlanSHA, Until: until.UnixMilli(), Current: current != nil}
	for slot := 1; slot <= 6; slot++ {
		l, err := NewDeliveryLaboratory(slot)
		if err != nil {
			return bad, err
		}
		first := (slot - 1) * 2
		for j := 0; j < 2; j++ {
			i := first + j
			row := RegressionResult{Slot: slot, Template: capabilityLines[j]}
			switch {
			case now.Before(start) || !now.Before(until):
				row.Status = "expired"
			case i >= len(baseline.Items):
				row.Status = "missing"
			default:
				row.Status = l.checkRegressionItem(ctx, trust, baseline.Plan.Entries[i], 6*j, baseline.Items[i], now, &row)
			}
			if ctx.Err() != nil {
				return bad, ctx.Err()
			}
			out.Items = append(out.Items, row)
		}
		if current != nil {
			if out.Items[first].Status != "unchanged" || out.Items[first+1].Status != "unchanged" {
				out.Current = false
				continue
			}
			if err := regressionCurrent(ctx, current[l.calendar.Binding], l.calendar.Binding, baseline.Items[first:first+2]); err != nil {
				if ctx.Err() != nil {
					return bad, ctx.Err()
				}
				status := "current_unavailable"
				if err == ErrRevision {
					status = "revision_drift"
				}
				out.Items[first].Status, out.Items[first+1].Status = status, status
				out.Current = false
			}
		}
	}
	for _, r := range out.Items {
		switch r.Status {
		case "unchanged":
			if r.Template == "purchase-review" {
				out.Purchase++
			} else {
				out.Artifact++
			}
		case "changed":
			out.Changed++
		default:
			out.Blocked++
		}
	}
	out.Pass = out.Purchase == 6 && out.Artifact == 6 && out.Blocked == 0 && out.Changed == 0 && (current == nil || out.Current)
	return out, nil
}
