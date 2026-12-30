package regional

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"math"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/canonical"
)

const (
	TakeoverObservationFormat = "sahara-regional-takeover-observation-v1"
	TakeoverSourceFenced      = "source_fenced"
	TakeoverCandidateReadOnly = "candidate_read_only"
	maxObservationSeconds     = int64(5 * time.Minute / time.Second)
)

// TakeoverObservation is an assertion from an independent observer. Evidence
// and fault-domain digests identify separately retained operator records.
// Timestamps are Unix seconds, and the validity interval is half-open.
type TakeoverObservation struct {
	Format            string `json:"format"`
	ReviewID          string `json:"review_id"`
	Role              string `json:"role"`
	Placement         string `json:"placement"`
	FaultDomainSHA256 string `json:"fault_domain_sha256"`
	ObservedAt        int64  `json:"observed_at"`
	ValidUntil        int64  `json:"valid_until"`
	EvidenceSHA256    string `json:"evidence_sha256"`
	WritesDisabled    bool   `json:"writes_disabled"`
	Cut               Cut    `json:"cut"`
}

type SignedTakeoverObservation struct {
	Observation TakeoverObservation `json:"observation"`
	Signature   string              `json:"signature"`
}

type TakeoverReview struct {
	Source    SignedTakeoverObservation `json:"source"`
	Candidate SignedTakeoverObservation `json:"candidate"`
}

// TakeoverTrust binds the decision to an independently retained frozen cut,
// review identifier and role-specific public keys configured by the reviewer.
type TakeoverTrust struct {
	ReviewID                   string
	CutSHA256                  string
	FrozenAt                   int64
	SourceKey                  ed25519.PublicKey
	CandidateKey               ed25519.PublicKey
	SourceFaultDomainSHA256    string
	CandidateFaultDomainSHA256 string
}

type TakeoverReviewReport struct {
	Format                     string   `json:"format"`
	ReviewID                   string   `json:"review_id"`
	ReviewReady                bool     `json:"review_ready"`
	FieldAuthorized            bool     `json:"field_authorized"`
	Blockers                   []string `json:"blockers"`
	CutSHA256                  string   `json:"cut_sha256,omitempty"`
	Cut                        *Cut     `json:"cut,omitempty"`
	SourceEvidenceSHA256       string   `json:"source_evidence_sha256,omitempty"`
	CandidateEvidenceSHA256    string   `json:"candidate_evidence_sha256,omitempty"`
	SourceFaultDomainSHA256    string   `json:"source_fault_domain_sha256,omitempty"`
	CandidateFaultDomainSHA256 string   `json:"candidate_fault_domain_sha256,omitempty"`
	FrozenAt                   int64    `json:"frozen_at,omitempty"`
	ValidUntil                 int64    `json:"valid_until,omitempty"`
}

func nonzeroSHA(s string) bool {
	return validSHA(s) && s != strings.Repeat("0", 64)
}

// FrozenCutDigest includes every control, journal and receipt field. The cut
// should come from Snapshot after a freeze and be retained independently of
// both observations. Validation here checks the cut's shape, not the database.
func FrozenCutDigest(c Cut) (string, error) {
	control, summary := c.Control, c.Summary
	if !control.Scope.Valid() || !validID(control.Owner) || !validID(control.Target) || control.Owner == control.Target ||
		control.Term < 1 || control.Revision < 2 || control.Term > control.Revision/2 || control.Term > c.Epoch/2 || control.Rules < 0 ||
		!nonzeroSHA(control.Head) || (control.Plan != "" && !nonzeroSHA(control.Plan)) || (control.Trial != "" && !nonzeroSHA(control.Trial)) ||
		summary.Events < 0 || summary.Sessions < 0 || summary.Sessions > summary.Events || summary.CaseRevisions < 0 || summary.CaseRevisions > summary.Events ||
		c.Position < 0 || c.Position > summary.Events || summary.Pending != summary.Events-c.Position || !nonzeroSHA(c.ReceiptHead) {
		return "", errors.New("invalid frozen cut")
	}
	remainingEdits := control.Revision - 2*control.Term
	if control.Rules > remainingEdits {
		return "", errors.New("invalid rule cursor")
	}
	remainingEdits -= control.Rules
	if control.Plan != "" {
		if remainingEdits < 2 {
			return "", errors.New("invalid promoted plan revision")
		}
		remainingEdits -= 2
	}
	if control.Trial != "" && (remainingEdits < 1 || control.Trial == control.Plan) {
		return "", errors.New("invalid trial revision")
	}
	if (summary.Events == 0 && summary.Head != "") || (summary.Events > 0 && (!nonzeroSHA(summary.Head) || summary.Sessions == 0)) {
		return "", errors.New("invalid frozen journal")
	}
	genesis := editHash([3]string{"sahara-regional-receipts-v1", partition(control.Scope), control.Scope.Binding.Key()})
	if (c.Position == 0) != (c.ReceiptHead == genesis) || (c.Position > 0 && c.Epoch <= 2*control.Term) {
		return "", errors.New("invalid frozen receipt watermark")
	}
	encoded, err := canonical.Marshal(struct {
		Format string `json:"format"`
		Cut    Cut    `json:"cut"`
	}{"sahara-regional-frozen-cut-v1", c})
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(encoded)
	return hex.EncodeToString(digest[:]), nil
}

// SigningBytes defines the exact canonical message for detached Ed25519
// signatures. The format tag separates this message from other signed records.
func (o TakeoverObservation) SigningBytes() ([]byte, error) {
	if o.Format != TakeoverObservationFormat || !validID(o.ReviewID) || !nonzeroSHA(o.FaultDomainSHA256) || !nonzeroSHA(o.EvidenceSHA256) ||
		o.ObservedAt <= 0 || o.ValidUntil <= o.ObservedAt || o.ValidUntil-o.ObservedAt > maxObservationSeconds {
		return nil, errors.New("invalid takeover observation")
	}
	if _, err := FrozenCutDigest(o.Cut); err != nil {
		return nil, err
	}
	switch o.Role {
	case TakeoverSourceFenced:
		if o.Placement != o.Cut.Control.Owner {
			return nil, errors.New("invalid source placement")
		}
	case TakeoverCandidateReadOnly:
		if o.Placement != o.Cut.Control.Target {
			return nil, errors.New("invalid candidate placement")
		}
	default:
		return nil, errors.New("invalid observation role")
	}
	return canonical.Marshal(o)
}

func (o SignedTakeoverObservation) verifiedBy(key ed25519.PublicKey) bool {
	message, err := o.Observation.SigningBytes()
	if err != nil || len(o.Signature) != 2*ed25519.SignatureSize {
		return false
	}
	sig, err := hex.DecodeString(o.Signature)
	return err == nil && hex.EncodeToString(sig) == o.Signature && ed25519.Verify(key, message, sig)
}

// VerifyTakeoverReview performs read-only reconciliation. Even a ready report
// is a review artifact; physical fencing and the custody of the referenced
// evidence still require the independent site acceptance process.
func VerifyTakeoverReview(input TakeoverReview, trust TakeoverTrust, now time.Time) (TakeoverReviewReport, error) {
	if !validID(trust.ReviewID) || !nonzeroSHA(trust.CutSHA256) || len(trust.SourceKey) != ed25519.PublicKeySize ||
		len(trust.CandidateKey) != ed25519.PublicKeySize || bytes.Equal(trust.SourceKey, trust.CandidateKey) ||
		!nonzeroSHA(hex.EncodeToString(trust.SourceKey)) || !nonzeroSHA(hex.EncodeToString(trust.CandidateKey)) ||
		!nonzeroSHA(trust.SourceFaultDomainSHA256) || !nonzeroSHA(trust.CandidateFaultDomainSHA256) || trust.SourceFaultDomainSHA256 == trust.CandidateFaultDomainSHA256 ||
		trust.FrozenAt <= 0 || trust.FrozenAt > now.Unix() {
		return TakeoverReviewReport{}, errors.New("invalid takeover review trust")
	}
	report := TakeoverReviewReport{Format: "sahara-regional-takeover-review-v1", ReviewID: trust.ReviewID, Blockers: []string{}}
	if !input.Source.verifiedBy(trust.SourceKey) {
		report.Blockers = append(report.Blockers, "source_observation_invalid")
	}
	if !input.Candidate.verifiedBy(trust.CandidateKey) {
		report.Blockers = append(report.Blockers, "candidate_observation_invalid")
	}
	if len(report.Blockers) != 0 {
		return report, nil
	}
	source, candidate := input.Source.Observation, input.Candidate.Observation
	if source.ReviewID != trust.ReviewID || candidate.ReviewID != trust.ReviewID || source.Role != TakeoverSourceFenced || candidate.Role != TakeoverCandidateReadOnly {
		report.Blockers = append(report.Blockers, "review_binding_mismatch")
	}
	stamp := now.Unix()
	if source.ObservedAt < trust.FrozenAt || stamp < source.ObservedAt || stamp >= source.ValidUntil || stamp < candidate.ObservedAt || stamp >= candidate.ValidUntil || candidate.ObservedAt < source.ObservedAt {
		report.Blockers = append(report.Blockers, "observation_window_invalid")
	}
	if !source.WritesDisabled || !candidate.WritesDisabled {
		report.Blockers = append(report.Blockers, "write_fence_unconfirmed")
	}
	if source.FaultDomainSHA256 != trust.SourceFaultDomainSHA256 || candidate.FaultDomainSHA256 != trust.CandidateFaultDomainSHA256 || source.EvidenceSHA256 == candidate.EvidenceSHA256 {
		report.Blockers = append(report.Blockers, "independent_evidence_missing")
	}
	cut := source.Cut
	digest, _ := FrozenCutDigest(cut) // verifiedBy validated both cuts.
	if cut != candidate.Cut || digest != trust.CutSHA256 {
		report.Blockers = append(report.Blockers, "frozen_cut_mismatch")
	}
	if cut.Control.Term == math.MaxInt64 || cut.Control.Revision == math.MaxInt64 || cut.Epoch == math.MaxInt64 {
		report.Blockers = append(report.Blockers, "successor_counter_exhausted")
	}
	if len(report.Blockers) != 0 {
		return report, nil
	}
	report.ReviewReady = true
	report.CutSHA256, report.Cut = digest, &cut
	report.SourceEvidenceSHA256, report.CandidateEvidenceSHA256 = source.EvidenceSHA256, candidate.EvidenceSHA256
	report.SourceFaultDomainSHA256, report.CandidateFaultDomainSHA256 = source.FaultDomainSHA256, candidate.FaultDomainSHA256
	report.FrozenAt = trust.FrozenAt
	report.ValidUntil = min(source.ValidUntil, candidate.ValidUntil)
	return report, nil
}
