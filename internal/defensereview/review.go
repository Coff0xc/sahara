// Package defensereview coordinates a bounded offline defense review and a
// separately signed veto or clearance for adding a regression case.
package defensereview

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"maps"
	"slices"
	"strings"

	"github.com/Coff0xc/sahara/internal/canonical"
	"github.com/Coff0xc/sahara/internal/casework"
	"github.com/Coff0xc/sahara/internal/defenselab"
	"github.com/Coff0xc/sahara/internal/job"
)

const auditDomain = "sahara:defense-regression-audit:v1\x00"

var roles = [...]string{"architect", "observer", "investigator", "intelligence", "defender", "auditor"}

type Step struct {
	Role         string    `json:"role"`
	Decision     string    `json:"decision"`
	Inputs       []string  `json:"evidence_event_ids"`
	SourceEvents []string  `json:"source_event_ids,omitempty"`
	Scope        *Scope    `json:"scope,omitempty"`
	Findings     []string  `json:"findings,omitempty"`
	Timeline     []string  `json:"ordered_event_ids,omitempty"`
	Controls     []Control `json:"controls,omitempty"`
	Previous     string    `json:"previous_sha256,omitempty"`
	SHA256       string    `json:"sha256"`
}

type Proposal struct {
	Version   int      `json:"version"`
	Case      string   `json:"case_snapshot_sha256"`
	Event     string   `json:"selected_event_id"`
	Site      string   `json:"site"`
	Inventory string   `json:"inventory_sha256"`
	Steps     []Step   `json:"steps"`
	Reasons   []string `json:"reasons"`
}

type Audit struct {
	Version    int         `json:"version"`
	Role       string      `json:"role"`
	Proposal   string      `json:"proposal_sha256"`
	Case       string      `json:"case_snapshot_sha256"`
	KeyID      string      `json:"key_id"`
	Result     string      `json:"result"`
	Reasons    []string    `json:"reasons"`
	Challenges *Challenges `json:"challenges,omitempty"`
	Signature  string      `json:"signature,omitempty"`
}

func Build(bundle casework.Bundle, selected string) (Proposal, error) {
	i, p, err := startInvestigation(bundle, selected)
	if err != nil {
		return Proposal{}, err
	}
	for len(p.Steps) < len(roles)-1 {
		if err := i.advance(&p); err != nil {
			return Proposal{}, err
		}
	}
	return p, nil
}

// Preserves signed v1 records and permits verified in-flight handoffs to
// upgrade. New signatures are always made from the current investigation.
func legacyProposal(bundle casework.Bundle, selected string, count int) (Proposal, error) {
	evidence, err := inspectReview(bundle, selected)
	if err != nil {
		return Proposal{}, err
	}
	result := evidence.proposal
	for _, role := range roles[:count] {
		if err := appendStep(&result, evidence.step(role)); err != nil {
			return Proposal{}, err
		}
	}
	return result, nil
}

type reviewEvidence struct {
	proposal                Proposal
	events, denied, sources []string
}

func inspectReview(bundle casework.Bundle, selected string) (reviewEvidence, error) {
	history, err := defenselab.ReplayVerifiedCase(bundle, selected)
	if err != nil {
		return reviewEvidence{}, err
	}
	proof := history.SignedCase
	result := Proposal{Version: 1, Case: bundle.Digest, Event: proof.SelectedEvent,
		Site: history.Tenant, Inventory: proof.InventorySHA256, Steps: []Step{}, Reasons: []string{}}
	anchor := slices.IndexFunc(bundle.Snapshot.Facts, func(fact casework.Fact) bool { return fact.ID == result.Event })
	asset := bundle.Snapshot.Facts[anchor].Business.Asset
	events, denied, sources := []string{}, []string{}, map[string]bool{}
	var reads bool
	for _, fact := range bundle.Snapshot.Facts {
		business := fact.Business
		if business == nil || business.Site != result.Site || business.InventorySHA256 != result.Inventory ||
			business.Generation != proof.Generation || fact.ScenarioVersion != proof.ScenarioVersion || business.Asset != asset {
			continue
		}
		events = append(events, fact.ID)
		sources[business.SourceEvent] = true
		if fact.Action == job.Submit && fact.Decision == "validated_write_denied" && business.ReplyStatus == 403 {
			denied = append(denied, fact.ID)
		}
		if operation, ok := proof.Operations[fact.ID]; ok && operation.Action == "read" {
			reads = true
		}
	}
	if len(history.Missing)+len(history.AsKnown.Uncertain)+len(history.Corrected.Uncertain) != 0 ||
		len(history.AsKnown.Objects) != 1 || history.AsKnown.Objects[0].State == "unknown" {
		result.Reasons = append(result.Reasons, "history_incomplete")
	}
	for _, gap := range bundle.Snapshot.Gaps {
		// Only authoritative coverage gaps can block on their own. A missing
		// sealed excerpt does not erase the retained structured receipt.
		if slices.Contains([]string{"event_limit", "sequence_missing", "graph_limit", "anchor_missing",
			"retained_session_missing", "handoff_inconsistent", "permission_decision_missing"}, gap.Code) {
			result.Reasons = append(result.Reasons, "case_coverage_gap")
			break
		}
	}
	if !reads || len(denied) == 0 {
		result.Reasons = append(result.Reasons, "missing_positive_or_denied_control")
	}
	if len(sources) < 2 {
		result.Reasons = append(result.Reasons, "single_business_source")
	}
	return reviewEvidence{result, events, denied, slices.Sorted(maps.Keys(sources))}, nil
}

func (e reviewEvidence) step(role string) Step {
	switch role {
	case "architect":
		return Step{Role: role, Decision: "bind_versioned_inventory", Inputs: []string{e.proposal.Event}}
	case "observer":
		return Step{Role: role, Decision: "record_retained_coverage", Inputs: e.events}
	case "investigator":
		return Step{Role: role, Decision: "retain_verified_submit_denials", Inputs: e.denied}
	case "intelligence":
		return Step{Role: role, Decision: "deduplicate_business_sources", Inputs: e.events, SourceEvents: e.sources}
	default: // defender
		return Step{Role: role, Decision: "propose_offline_regression", Inputs: e.denied}
	}
}

func appendStep(result *Proposal, step Step) error {
	step.Inputs = slices.Sorted(slices.Values(step.Inputs))
	if step.Inputs == nil {
		step.Inputs = []string{}
	}
	if len(result.Steps) > 0 {
		step.Previous = result.Steps[len(result.Steps)-1].SHA256
	}
	digest, err := sum(step)
	if err != nil {
		return err
	}
	step.SHA256 = digest
	result.Steps = append(result.Steps, step)
	return nil
}

func sum(value any) (string, error) {
	encoded, err := canonical.Marshal(value)
	if err != nil {
		return "", err
	}
	return hexSHA(encoded), nil
}

func hexSHA(raw []byte) string {
	digest := sha256.Sum256(raw)
	return hex.EncodeToString(digest[:])
}

func ValidateProposal(bundle casework.Bundle, proposal Proposal) (Proposal, string, error) {
	recomputed, err := Build(bundle, proposal.Event)
	if err != nil {
		return Proposal{}, "", err
	}
	return compareProposal(recomputed, proposal)
}

func compareProposal(recomputed, proposal Proposal) (Proposal, string, error) {
	expected, err := sum(recomputed)
	if err != nil {
		return Proposal{}, "", err
	}
	actual, err := sum(proposal)
	if err != nil {
		return Proposal{}, "", err
	}
	if expected != actual {
		return Proposal{}, "", errors.New("proposal disagrees with independently reconstructed evidence")
	}
	return recomputed, expected, nil
}

func MakeAudit(bundle casework.Bundle, proposal Proposal, key ed25519.PrivateKey, veto bool) (Audit, error) {
	if len(key) != ed25519.PrivateKeySize {
		return Audit{}, errors.New("invalid auditor key")
	}
	public := key.Public().(ed25519.PublicKey)
	id := hexSHA(public)
	if id == bundle.KeyID {
		return Audit{}, errors.New("auditor must use a different trusted identity from the case signer")
	}
	recomputed, digest, err := ValidateProposal(bundle, proposal)
	if err != nil {
		return Audit{}, err
	}
	reasons := recomputed.Reasons
	if veto {
		reasons = append(reasons, "reviewer_veto")
	}
	record := Audit{Version: 2, Challenges: challenge(recomputed), Role: "auditor", Proposal: digest, Case: bundle.Digest,
		KeyID: id, Result: "cleared_for_offline_regression", Reasons: reasons}
	if len(reasons) > 0 {
		record.Result = "vetoed"
	}
	raw, err := canonical.Marshal(record)
	if err != nil {
		return Audit{}, err
	}
	record.Signature = hex.EncodeToString(ed25519.Sign(key, append([]byte(auditDomain), raw...)))
	return record, nil
}

// VerifyAudit checks the separate signer and independently checks the policy
// floor. A valid signature alone is insufficient to clear an incomplete case.
func VerifyAudit(bundle casework.Bundle, proposal Proposal, record Audit, key ed25519.PublicKey) error {
	if err := verifyAudit(bundle, proposal, record, key); err != nil {
		return err
	}
	if record.Result == "vetoed" {
		return errors.New("offline regression vetoed: " + strings.Join(record.Reasons, ", "))
	}
	return nil
}

func verifyAudit(bundle casework.Bundle, proposal Proposal, record Audit, key ed25519.PublicKey) error {
	if len(key) != ed25519.PublicKeySize || hexSHA(key) != record.KeyID || record.KeyID == bundle.KeyID {
		return errors.New("untrusted or non-independent auditor")
	}
	recomputed, err := Build(bundle, proposal.Event)
	if err != nil {
		return err
	}
	if proposal.Version == 1 {
		if record.Result == "cleared_for_offline_regression" && len(recomputed.Reasons) != 0 {
			return errors.New("legacy clearance fails current evidence requirements")
		}
		recomputed, err = legacyProposal(bundle, proposal.Event, len(roles)-1)
		if err != nil {
			return err
		}
		if record.Challenges != nil {
			return errors.New("unexpected challenges on a legacy audit")
		}
	} else if record.Challenges == nil || *record.Challenges != *challenge(recomputed) {
		return errors.New("audit does not match reconstructed challenges")
	}
	_, digest, err := compareProposal(recomputed, proposal)
	if err != nil {
		return err
	}
	if record.Version != recomputed.Version || record.Role != "auditor" || record.Proposal != digest || record.Case != bundle.Digest {
		return errors.New("audit does not match the proposed case")
	}
	signature, err := hex.DecodeString(record.Signature)
	if err != nil || hex.EncodeToString(signature) != record.Signature {
		return errors.New("invalid audit signature")
	}
	record.Signature = ""
	raw, err := canonical.Marshal(record)
	if err != nil || !ed25519.Verify(key, append([]byte(auditDomain), raw...), signature) {
		return errors.New("invalid audit signature")
	}
	want := slices.Clone(recomputed.Reasons)
	if slices.Contains(record.Reasons, "reviewer_veto") {
		want = append(want, "reviewer_veto")
	}
	if !slices.Equal(want, record.Reasons) ||
		(len(want) == 0 && record.Result != "cleared_for_offline_regression") ||
		(len(want) != 0 && record.Result != "vetoed") {
		return errors.New("audit disagrees with the independently checked policy floor")
	}
	return nil
}
