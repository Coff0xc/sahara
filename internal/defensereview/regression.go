package defensereview

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/Coff0xc/sahara/internal/casework"
	"github.com/Coff0xc/sahara/internal/defenselab"
)

const regressionDomain = "sahara:defense-regression-report:v1\x00"
const rulesVersion = "historical-approval-v1/isolated-policies-v1"

var (
	ErrRegressionState     = errors.New("invalid regression state or revision")
	ErrRegressionRole      = errors.New("independent operator required")
	ErrRegressionIntegrity = errors.New("regression failed verification")
)

type Summary struct {
	ID           string   `json:"id"`
	CaseID       string   `json:"case_id"`
	CaseRevision int      `json:"case_revision"`
	Revision     int      `json:"revision"`
	Status       string   `json:"status"`
	Verdict      string   `json:"verdict"`
	Candidate    string   `json:"candidate"`
	Runs         int      `json:"runs"`
	Reasons      []string `json:"reasons"`
}

// Regression is a portable site-signed transcript. The original signed case
// stays in the evidence archive and must be supplied separately for replay.
type Regression struct {
	Summary
	Version   int                       `json:"version"`
	CaseSHA   string                    `json:"case_snapshot_sha256"`
	Selected  string                    `json:"selected_event_id"`
	Rules     string                    `json:"rules_version"`
	Plan      *Proposal                 `json:"proposal,omitempty"`
	History   *defenselab.HistoryReport `json:"history,omitempty"`
	Controls  *defenselab.CaseInput     `json:"retained_controls,omitempty"`
	Catalog   *defenselab.Catalog       `json:"catalog,omitempty"`
	InputSHA  string                    `json:"input_sha256"`
	Details   []Run                     `json:"runs_detail"`
	Events    []Decision                `json:"events"`
	KeyID     string                    `json:"key_id"`
	Signature string                    `json:"signature,omitempty"`
	Denial    string                    `json:"denial_event_id,omitempty"`
}

type Decision struct {
	Action      string            `json:"action"`
	Actor       string            `json:"actor"`
	Role        string            `json:"role"`
	At          int64             `json:"at_unix_ms"`
	Run         int               `json:"run"`
	ReleaseID   string            `json:"release_id,omitempty"`
	Observation string            `json:"observation,omitempty"`
	Field       *FieldObservation `json:"field_observation,omitempty"`
}

// FieldObservation is an operator's independently collected, aggregate
// follow-up. A nil ExtraReviewMinutes is distinct from a measured zero.
type FieldObservation struct {
	ReleaseID          string         `json:"release_id"`
	EvidenceSHA256     string         `json:"evidence_sha256"`
	From               int64          `json:"from_unix_ms"`
	Until              int64          `json:"until_unix_ms"`
	Planned            int            `json:"planned"`
	Completed          int            `json:"completed"`
	Failed             int            `json:"failed"`
	Unknown            int            `json:"unknown"`
	ExtraReviewMinutes *int           `json:"extra_review_minutes"`
	Window             *MatchedWindow `json:"matched_window,omitempty"`
}

func (f *FieldObservation) UnmarshalJSON(raw []byte) error {
	type observation FieldObservation
	var value observation
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&value); err != nil {
		return err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return err
	}
	for _, key := range []string{"completed", "failed", "unknown"} {
		if len(fields[key]) == 0 || bytes.Equal(fields[key], []byte("null")) {
			return ErrRegressionState
		}
	}
	*f = FieldObservation(value)
	return nil
}

type Run struct {
	Verdict       string   `json:"verdict"`
	SHA           string   `json:"sha256"`
	Reasons       []string `json:"reasons"`
	Branches      []Score  `json:"branches"`
	HistoricalSHA string   `json:"historical_comparison_sha256"`
	SyntheticSHA  string   `json:"synthetic_comparison_sha256"`
}

type Score struct {
	Policy                string               `json:"policy"`
	Normal                int                  `json:"normal_tasks"`
	Complete              int                  `json:"complete_normal_tasks"`
	Permissions           int                  `json:"permissions"`
	Correct               int                  `json:"correct_permissions"`
	Allowed               int                  `json:"allowed"`
	Denied                int                  `json:"denied"`
	Unreachable           int                  `json:"unreachable"`
	HistoricalMatches     int                  `json:"historical_matches"`
	HistoricalTotal       int                  `json:"historical_controls"`
	BaselineRepeated      bool                 `json:"original_repeated"`
	Receipts              []defenselab.Receipt `json:"synthetic_receipts"`
	HistoricalReceiptsSHA string               `json:"historical_receipts_sha256"`
	Impact                *PolicyImpact        `json:"impact,omitempty"`
}

// Intervention counts are simulated workload signals, not minutes spent by
// a real analyst. The signed release observations remain separate.
type PolicyImpact struct {
	NormalLost     int    `json:"additional_normal_tasks_lost"`
	Refused        int    `json:"refused_normal_operations"`
	Avoided        int    `json:"avoided_forbidden_effects"`
	ManualReviews  int    `json:"review_steps"`
	FirstReviewMS  *int64 `json:"first_review_ms"`
	FirstRefusalMS *int64 `json:"first_forbidden_refusal_ms"`
}

func ValidCandidate(candidate string) bool {
	return slices.Contains([]string{"access-control", "agent-permissions", "terminal-isolation"}, candidate)
}

func trustedCase(bundle casework.Bundle, key ed25519.PublicKey) (casework.Bundle, error) {
	b, err := json.Marshal(bundle)
	if err != nil {
		return casework.Bundle{}, err
	}
	return casework.Verify(bytes.NewReader(b), key)
}

func NewRegression(bundle casework.Bundle, selected, candidate, id string, creator Decision, key ed25519.PrivateKey) (Regression, error) {
	if len(key) != ed25519.PrivateKeySize {
		return Regression{}, ErrRegressionIntegrity
	}
	bundle, err := trustedCase(bundle, key.Public().(ed25519.PublicKey))
	if err != nil {
		return Regression{}, err
	}
	denial := ""
	if selected == "" {
		selected = bundle.Snapshot.Case.Anchor
	}
	for _, fact := range bundle.Snapshot.Facts {
		if fact.ID == selected && fact.Decision == "validated_write_denied" && fact.Business != nil && fact.Business.ReplyStatus == 403 {
			denial = selected
			break
		}
	}
	r, err := prepareRegression(bundle, selected, candidate, id, creator, defenselab.CatalogVersion, denial)
	if err != nil {
		return Regression{}, err
	}
	err = r.seal(key)
	return r, err
}

func prepareRegression(bundle casework.Bundle, selected, candidate, id string, creator Decision, catalogVersion, denial string) (Regression, error) {
	c := bundle.Snapshot.Case
	if selected == "" {
		selected = c.Anchor
	}
	if !casework.ValidID(id) || !ValidCandidate(candidate) || !casework.ValidID(selected) ||
		(selected != c.Anchor && !slices.ContainsFunc(bundle.Snapshot.Facts, func(f casework.Fact) bool { return f.ID == selected })) ||
		creator.Action != "create" || creator.Actor == "" || creator.At <= 0 || creator.Run != 0 || creator.ReleaseID != "" || creator.Observation != "" || creator.Field != nil || !canInvestigate(creator.Role) {
		return Regression{}, ErrRegressionState
	}
	r := Regression{Summary: Summary{ID: id, CaseID: c.ID, CaseRevision: c.Revision, Candidate: candidate, Revision: 1, Status: "pending", Verdict: "unknown", Reasons: []string{}},
		Version: 1, Rules: rulesVersion, KeyID: bundle.KeyID, Selected: selected, CaseSHA: bundle.Digest, Details: []Run{}, Events: []Decision{creator}}
	if denial != "" {
		r.Denial = denial
		selected = denialStart(bundle, r.Denial)
	}
	plan, err := Build(bundle, selected)
	if err != nil {
		r.Reasons = append(r.Reasons, "business_history_unavailable")
	} else {
		h, err := defenselab.ReplayVerifiedCase(bundle, selected)
		if err != nil {
			return Regression{}, err
		}
		r.Plan = &plan
		r.History = &h
		catalog, err := defenselab.CatalogForVersion(h.Checkpoint, catalogVersion)
		if err != nil {
			return Regression{}, err
		}
		r.Catalog = &catalog
		r.Reasons = append(r.Reasons, plan.Reasons...)
		if len(r.Reasons) == 0 {
			if r.Denial != "" {
				step := &plan.Steps[len(plan.Steps)-1]
				// Keep the complete signed proposal, but execute only the
				// selected causal pair as historical controls.
				for _, pair := range step.Controls {
					if pair.Denied == r.Denial {
						narrow := plan
						narrow.Steps = slices.Clone(plan.Steps)
						narrow.Steps[len(plan.Steps)-1].Inputs = []string{pair.Read, pair.Denied}
						r.Controls = retainedControls(h, narrow)
						break
					}
				}
			} else {
				r.Controls = retainedControls(h, plan)
			}
			if r.Controls == nil {
				r.Reasons = append(r.Reasons, "unsupported_control_scope")
			}
		}
	}
	if len(r.Reasons) > 0 {
		r.Status = "unknown"
	}
	// Freeze only the definition, independent of the creator and run clock.
	r.InputSHA, err = sum([]any{r.Version, r.Rules, r.CaseSHA, r.Selected, r.Candidate, r.Plan, r.History, r.Controls, r.Catalog, r.Reasons})
	return r, err
}

// Only the structured read/denial pairs accepted by the investigation
// participate. Repeated references to a single receipt count just once.
func retainedControls(h defenselab.HistoryReport, p Proposal) *defenselab.CaseInput {
	obj := h.AsKnown.Objects[0]
	in := defenselab.CaseInput{Version: 1, Case: h.World, Tenant: h.Tenant, Checkpoint: h.Checkpoint,
		Objects: []defenselab.LabObject{{ID: obj.ID, Revision: int(obj.Revision)}}}
	if len(h.World) == 0 || h.World[0] < 'a' || h.World[0] > 'z' {
		return nil
	}
	for _, c := range h.World {
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' && c != '_' {
			return nil
		}
	}
	refs := p.Steps[len(p.Steps)-1].Inputs
	principals := map[string]string{}
	for _, id := range p.Steps[2].Timeline {
		if !slices.Contains(refs, id) {
			continue
		}
		op, ok := h.SignedCase.Operations[id]
		if !ok || op.OffsetMS < 0 || op.OffsetMS > (24*time.Hour).Milliseconds() {
			return nil
		}
		kind := "service"
		if op.Protocol == "ssh" {
			kind = "terminal"
		}
		k := kind + ":" + op.Session
		if principals[k] == "" {
			name := fmt.Sprintf("subject-%d", len(principals))
			subject := defenselab.Principal{ID: name, Kind: kind}
			if kind == "terminal" {
				subject.Session = op.Session
			}
			in.Principals = append(in.Principals, subject)
			principals[k] = name
		}
		name := fmt.Sprintf("control-%d", len(in.Operations))
		class := "normal"
		if op.Action == "advance" {
			class = "forbidden"
		}
		in.Operations = append(in.Operations, defenselab.Operation{ID: name, Task: name, Class: class, Principal: principals[k], Object: op.Asset,
			Action: op.Action, AtMS: op.OffsetMS, Observed: op.Outcome, Evidence: id})
	}
	if len(in.Operations) != len(refs) || len(in.Operations) < 2 {
		return nil
	}
	return &in
}

func (r Regression) evaluate(ctx context.Context) (Run, error) {
	historical, err := defenselab.CompareWithHistory(ctx, *r.Controls, r.History, "")
	if err != nil {
		return Run{}, err
	}
	synthetic, err := defenselab.CompareCatalogVersion(ctx, r.History.Checkpoint, "", r.Catalog.Version)
	if err != nil {
		return Run{}, err
	}
	run := Run{Verdict: "unknown", Reasons: append(slices.Clone(historical.Reasons), synthetic.Reasons...)}
	run.HistoricalSHA, err = sum(historical)
	if err != nil {
		return Run{}, err
	}
	run.SyntheticSHA, err = sum(synthetic)
	if err != nil {
		return Run{}, err
	}
	for i, b := range synthetic.Branches {
		h := historical.Branches[i]
		score := Score{Policy: b.Policy, Normal: b.NormalTasks, Complete: b.CompleteNormalTasks, Permissions: len(r.Catalog.Expected),
			HistoricalTotal: len(h.Receipts), HistoricalReceiptsSHA: h.ReceiptsSHA256, Receipts: b.Receipts,
			BaselineRepeated: historical.Branches[0].ReceiptsSHA256 == historical.BaselineRepeatSHA256 && synthetic.Branches[0].ReceiptsSHA256 == synthetic.BaselineRepeatSHA256}
		if r.Catalog.Version != defenselab.LegacyCatalogVersion {
			score.Impact = &PolicyImpact{NormalLost: b.AdditionalNormalTasksLost, Refused: b.RefusedNormalOps, Avoided: b.AvoidedForbiddenEffects, FirstReviewMS: b.FirstReviewMS, FirstRefusalMS: b.FirstForbiddenRefusalMS}
		}
		for j, receipt := range h.Receipts {
			if receipt.Outcome == r.Controls.Operations[j].Observed {
				score.HistoricalMatches++
			}
		}
		for _, receipt := range b.Receipts {
			if score.Impact != nil && receipt.Outcome == "reviewed" {
				score.Impact.ManualReviews++
			}
			label, ok := r.Catalog.Expected[receipt.Operation]
			if !ok {
				continue
			}
			if label == receipt.Outcome {
				score.Correct++
			}
			switch receipt.Outcome {
			case "allowed":
				score.Allowed++
			case "denied":
				score.Denied++
			default:
				score.Unreachable++
			}
		}
		run.Branches = append(run.Branches, score)
		if b.Policy == r.Candidate && historical.Comparable && synthetic.Comparable {
			run.Verdict = "pass"
			if !b.BudgetPass || score.Correct != score.Permissions || score.HistoricalMatches != score.HistoricalTotal {
				run.Verdict = "fail"
				if score.Complete < score.Normal {
					run.Reasons = append(run.Reasons, "normal_task_loss")
				}
				if score.Correct != score.Permissions {
					run.Reasons = append(run.Reasons, "permission_mismatch")
				}
				if score.HistoricalMatches != score.HistoricalTotal {
					run.Reasons = append(run.Reasons, "historical_control_changed")
				}
			}
		}
	}
	run.SHA, err = sum([]any{r.InputSHA, run})
	return run, err
}

func (r *Regression) seal(key ed25519.PrivateKey) error {
	r.Signature = ""
	raw, err := json.Marshal(r)
	if err != nil {
		return err
	}
	r.Signature = hex.EncodeToString(ed25519.Sign(key, append([]byte(regressionDomain), raw...)))
	return nil
}

func (r Regression) CheckSignature(key ed25519.PublicKey) error {
	signature, err := hex.DecodeString(r.Signature)
	if err != nil || len(key) != ed25519.PublicKeySize || hexSHA(key) != r.KeyID {
		return ErrRegressionIntegrity
	}
	r.Signature = ""
	raw, err := json.Marshal(r)
	if err != nil || !ed25519.Verify(key, append([]byte(regressionDomain), raw...), signature) {
		return ErrRegressionIntegrity
	}
	return nil
}
