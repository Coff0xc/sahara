package defensereview

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"slices"
	"strings"

	"github.com/Coff0xc/sahara/internal/casework"
	"github.com/Coff0xc/sahara/internal/defenselab"
	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/pkg/trialprotocol"
)

func canInvestigate(role string) bool {
	return role == operator.Analyst || role == operator.Administrator
}

func (r Regression) authorize(d Decision) error {
	if d.Actor == "" || d.At <= 0 || len(r.Events) == 0 || len(r.Events) >= 256 || d.Run != r.Runs ||
		(d.Action != "release" && d.ReleaseID != "") || (d.Action != "followup" && (d.Observation != "" || d.Field != nil)) {
		return ErrRegressionState
	}
	switch d.Action {
	case "approve", "reject", "signoff", "release":
		if d.Role != operator.Approver || !strings.HasPrefix(d.Actor, "operator:") || d.Actor == r.Events[0].Actor {
			return ErrRegressionRole
		}
		for _, e := range r.Events {
			if e.Action == "run" && d.Actor == e.Actor {
				return ErrRegressionRole
			}
		}
	case "run", "followup":
		if !canInvestigate(d.Role) {
			return ErrRegressionRole
		}
	case "verify":
		if !canInvestigate(d.Role) && d.Role != operator.Auditor && d.Role != operator.Approver {
			return ErrRegressionRole
		}
	default:
		return ErrRegressionState
	}
	switch d.Action {
	case "approve", "reject":
		if r.Status != "pending" {
			return ErrRegressionState
		}
	case "run":
		if !slices.Contains([]string{"approved", "completed", "signed", "reviewed"}, r.Status) || r.Runs >= 64 {
			return ErrRegressionState
		}
	case "verify":
		if r.Runs == 0 {
			return ErrRegressionState
		}
	case "signoff":
		if r.Status != "completed" {
			return ErrRegressionState
		}
	case "release":
		if r.Status != "signed" || r.Verdict != "pass" || !casework.ValidID(d.ReleaseID) {
			return ErrRegressionState
		}
		for _, e := range r.Events {
			if e.ReleaseID == d.ReleaseID {
				return ErrRegressionState
			}
		}
	case "followup":
		if r.Status != "released" || !slices.Contains([]string{"confirmed", "ineffective", "unknown"}, d.Observation) {
			return ErrRegressionState
		}
		if f := d.Field; f != nil {
			release := len(r.Events) - 1
			for release >= 0 && r.Events[release].Action != "release" {
				release--
			}
			if release < 0 || r.Events[release].ReleaseID != f.ReleaseID || !trialprotocol.ValidSHA256(f.EvidenceSHA256) ||
				f.From < r.Events[release].At || f.Until <= f.From || f.Until > d.At || f.Planned < 1 || f.Planned > 10000000 ||
				f.Completed < 0 || f.Completed > f.Planned || f.Failed < 0 || f.Failed > f.Planned-f.Completed ||
				f.Unknown != f.Planned-f.Completed-f.Failed || (f.Unknown == f.Planned && d.Observation != "unknown") ||
				(f.ExtraReviewMinutes != nil && (*f.ExtraReviewMinutes < 0 || *f.ExtraReviewMinutes > 10000000)) {
				return ErrRegressionState
			}
			if f.Window != nil && !f.Window.valid(f) {
				return ErrRegressionState
			}
		}
	}
	return nil
}

func (r *Regression) apply(d Decision, run Run) {
	switch d.Action {
	case "approve":
		r.Status = "approved"
	case "reject":
		r.Status = "rejected"
	case "run":
		r.Status = "completed"
		r.Runs++
		d.Run = r.Runs
		r.Details = append(r.Details, run)
		r.Verdict = run.Verdict
		r.Reasons = slices.Clone(run.Reasons)
	case "signoff":
		r.Status = "signed"
	case "release":
		r.Status = "released"
	case "followup":
		r.Status = "reviewed"
	}
	r.Revision++
	r.Events = append(r.Events, d)
}

// Each transition signs a new snapshot. Computation happens before storage,
// so interruption leaves the last committed revision ready for retry.
func (r Regression) Advance(ctx context.Context, bundle casework.Bundle, d Decision, key ed25519.PrivateKey) (Regression, error) {
	if len(key) != ed25519.PrivateKeySize {
		return Regression{}, ErrRegressionIntegrity
	}
	pub := key.Public().(ed25519.PublicKey)
	if err := r.CheckSignature(pub); err != nil {
		return Regression{}, err
	}
	d.Run = r.Runs
	if err := r.authorize(d); err != nil {
		return Regression{}, err
	}
	// One offline execution verifies all prior deterministic results and
	// supplies the next run when requested. Review-only actions never run
	// a not-yet-approved task.
	run, err := r.reconstruct(ctx, bundle, pub, d.Action == "run" || d.Action == "verify" || d.Action == "signoff" || d.Action == "release")
	if err != nil {
		return Regression{}, err
	}
	r.apply(d, run)
	if err := r.seal(key); err != nil {
		return Regression{}, err
	}
	return r, nil
}

func (r Regression) Verify(ctx context.Context, bundle casework.Bundle, key ed25519.PublicKey) error {
	if err := r.CheckSignature(key); err != nil {
		return err
	}
	_, err := r.reconstruct(ctx, bundle, key, r.Runs > 0)
	return err
}

func (r Regression) reconstruct(ctx context.Context, bundle casework.Bundle, key ed25519.PublicKey, evaluate bool) (Run, error) {
	if err := ctx.Err(); err != nil {
		return Run{}, err
	}
	b, err := trustedCase(bundle, key)
	if err != nil || len(r.Events) == 0 {
		return Run{}, ErrRegressionIntegrity
	}
	version := defenselab.CatalogVersion
	if r.Catalog != nil {
		version = r.Catalog.Version
	}
	rebuilt, err := prepareRegression(b, r.Selected, r.Candidate, r.ID, r.Events[0], version, r.Denial)
	if err != nil || rebuilt.InputSHA != r.InputSHA {
		return Run{}, ErrRegressionIntegrity
	}
	var run Run
	for _, d := range r.Events[1:] {
		if d.Action == "run" {
			d.Run--
		}
		if err := rebuilt.authorize(d); err != nil {
			return Run{}, ErrRegressionIntegrity
		}
		if d.Action == "run" {
			if evaluate && run.SHA == "" {
				run, err = rebuilt.evaluate(ctx)
				if err != nil {
					return Run{}, err
				}
			} else if !evaluate {
				if rebuilt.Runs >= len(r.Details) {
					return Run{}, ErrRegressionIntegrity
				}
				run = r.Details[rebuilt.Runs]
			}
		}
		rebuilt.apply(d, run)
	}
	rebuilt.Signature = r.Signature
	got, err := json.Marshal(rebuilt)
	want, e := json.Marshal(r)
	if err != nil || e != nil || !bytes.Equal(got, want) {
		return Run{}, ErrRegressionIntegrity
	}
	if evaluate && run.SHA == "" {
		if rebuilt.Status != "approved" {
			return Run{}, ErrRegressionState
		}
		return rebuilt.evaluate(ctx)
	}
	return run, nil
}
