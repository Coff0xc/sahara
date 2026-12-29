package enterprise

import (
	"bytes"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"io"
	"slices"

	"github.com/Coff0xc/sahara/internal/casework"
)

// Case signatures and the ordered archive are the existing casework
// formats. A recipient's independent signature accepts exactly one complete
// evidence revision, including its prior views and local attachments.
type DeliveryReceipt struct {
	Case      string `json:"case_id"`
	Version   int    `json:"evidence_revision"`
	Manifest  string `json:"manifest_sha256"`
	SignedAt  int64  `json:"signed_unix_ms"`
	Signature string `json:"signature"`
}

type DeliveryRecord struct {
	Views    []DeliveryView    `json:"views"`
	Bundles  []casework.Bundle `json:"bundles"`
	Manifest casework.Manifest `json:"manifest"`
	Receipt  *DeliveryReceipt  `json:"receipt,omitempty"`
}

type DeliveryDecision struct {
	Views []DeliveryView `json:"views"`
	State string         `json:"status"`
}

type DeliveryReport struct {
	Format          string             `json:"format"`
	Scope           Binding            `json:"scope"`
	FieldAuthorized bool               `json:"field_authorized"`
	Cases           []DeliveryDecision `json:"cases"`
	Signed          int                `json:"signed_synthetic"`
	Pending         int                `json:"missing_signatures"`
	Held            int                `json:"held"`
}

func deliveryInputs(r DeliveryRecord) casework.ArchiveInputs {
	open := func(v any) (io.ReadCloser, error) {
		raw, err := json.Marshal(v)
		if err != nil {
			return nil, ErrDelivery
		}
		return io.NopCloser(bytes.NewReader(raw)), nil
	}
	return casework.ArchiveInputs{Segments: len(r.Bundles), Attachments: len(r.Views),
		Segment:    func(i int) (io.ReadCloser, error) { return open(r.Bundles[i]) },
		Attachment: func(i int) (io.ReadCloser, error) { return open(r.Views[i]) },
	}
}

func deliverySource(view DeliveryView) casework.SourceRef {
	return casework.SourceRef{Kind: "trial_report", SourceID: view.Source, CaseID: view.Case, EventID: view.Anchor, Observed: view.Known, Collected: view.Known, TimeBasis: "center_utc", Scope: "synthetic", SHA256: digest(view)}
}

func (l DeliveryLaboratory) Export(site ed25519.PrivateKey) ([]DeliveryRecord, error) {
	if len(site) != ed25519.PrivateKeySize {
		return nil, ErrDelivery
	}
	var records []DeliveryRecord
	for i := 0; i < 12; i++ {
		versions, err := l.evidence(i)
		if err != nil {
			return nil, err
		}
		var r DeliveryRecord
		var refs []casework.SourceRef
		for _, v := range versions {
			b, err := casework.Sign(v.snapshot, site)
			if err != nil {
				return nil, err
			}
			r.Views = append(r.Views, v.view)
			r.Bundles = append(r.Bundles, b)
			refs = append(refs, deliverySource(v.view))
		}
		r.Manifest, err = casework.SignManifest(deliveryInputs(r), refs, site.Public().(ed25519.PublicKey), site)
		if err != nil {
			return nil, err
		}
		records = append(records, r)
	}
	return records, nil
}

func deliveryBody(r DeliveryRecord) (DeliveryReceipt, []byte) {
	last := r.Views[len(r.Views)-1]
	rc := DeliveryReceipt{Case: last.Case, Version: last.Version, Manifest: digest(r.Manifest), SignedAt: last.Known + 30000}
	return rc, []byte("sahara:synthetic-delivery-receipt:v1\x00" + digest(rc))
}

// Verify requires two externally selected public keys and a local site.
// It replays the deterministic synthetic source instead of trusting
// findings, completeness flags or data embedded in an export.
func (l DeliveryLaboratory) Verify(records []DeliveryRecord, site, recipient ed25519.PublicKey) (DeliveryReport, error) {
	var bad DeliveryReport
	if len(records) != 12 || len(site) != ed25519.PublicKeySize || len(recipient) != ed25519.PublicKeySize || bytes.Equal(site, recipient) {
		return bad, ErrDelivery
	}
	out := DeliveryReport{Format: DeliveryFormat, Scope: l.calendar.Binding}
	for i, r := range records {
		if len(r.Views) < 1 || len(r.Views) > 2 || len(r.Views) != len(r.Bundles) || len(r.Views) != len(r.Manifest.Archive.Sources) {
			return bad, ErrDelivery
		}
		raw, err := json.Marshal(r.Manifest)
		if err != nil {
			return bad, ErrDelivery
		}
		archive, err := casework.VerifyManifest(bytes.NewReader(raw), deliveryInputs(r), site)
		if err != nil || len(archive.Conflicts) != 0 {
			return bad, ErrDelivery
		}
		versions, err := l.evidence(i)
		if err != nil || len(versions) != len(r.Views) {
			return bad, ErrDelivery
		}
		item := DeliveryDecision{State: "insufficient_evidence"}
		for j, v := range versions {
			if archive.Sources[j] != deliverySource(v.view) || digest(r.Views[j]) != digest(v.view) || digest(r.Bundles[j].Snapshot) != digest(v.snapshot) {
				return bad, ErrDelivery
			}
			item.Views = append(item.Views, v.view)
		}
		last := item.Views[len(item.Views)-1]
		switch {
		case last.Conclusion != "confirmed_business_receipt" || last.Receipts != 1 || len(last.Gaps) != 0:
			if r.Receipt != nil {
				return bad, ErrDelivery
			}
			out.Held++
		case r.Receipt == nil:
			item.State = "awaiting_signature"
			out.Pending++
		default:
			want, payload := deliveryBody(r)
			want.Signature = r.Receipt.Signature
			signature, err := hex.DecodeString(want.Signature)
			if err != nil || hex.EncodeToString(signature) != want.Signature || *r.Receipt != want || !ed25519.Verify(recipient, payload, signature) {
				return bad, ErrDelivery
			}
			item.State = "signed_synthetic"
			out.Signed++
		}
		out.Cases = append(out.Cases, item)
	}
	return out, nil
}

// Countersign is separate from export. Incomplete cases are preserved
// without receipts. Retrying a verified receipt creates no additional row.
func (l DeliveryLaboratory) Countersign(records []DeliveryRecord, site ed25519.PublicKey, recipient ed25519.PrivateKey) ([]DeliveryRecord, error) {
	if len(recipient) != ed25519.PrivateKeySize {
		return nil, ErrDelivery
	}
	report, err := l.Verify(records, site, recipient.Public().(ed25519.PublicKey))
	if err != nil {
		return nil, err
	}
	out := slices.Clone(records)
	for i, d := range report.Cases {
		if d.State != "awaiting_signature" {
			continue
		}
		receipt, payload := deliveryBody(out[i])
		receipt.Signature = hex.EncodeToString(ed25519.Sign(recipient, payload))
		out[i].Receipt = &receipt
	}
	return out, nil
}
