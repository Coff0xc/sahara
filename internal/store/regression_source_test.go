package store

import (
	"bytes"
	"crypto/ed25519"
	"database/sql"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/casework"
)

func TestRegressionEvidenceCurrentHandoffAuthority(t *testing.T) {
	f := investigationLab(t)
	ctx := t.Context()
	f.issue()
	f.redeem(true)
	record, err := f.OpenCase(ctx, f.h.Origin)
	if err != nil {
		t.Fatal(err)
	}
	pub, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	bundle, err := f.ExportCase(ctx, record.ID, key)
	if err != nil {
		t.Fatal(err)
	}
	if len(bundle.Snapshot.Edges) != 1 || bundle.Snapshot.Edges[0] != (casework.Edge{Origin: f.h.Origin, Destination: f.receipt.ID}) {
		t.Fatal("missing signed handoff fixture", bundle.Snapshot.Edges)
	}
	verify := func(want error) {
		t.Helper()
		err := f.Read(ctx, func(tx *sql.Tx) error {
			return f.VerifyRegressionEvidenceTx(ctx, tx, bundle.Snapshot, []string{f.receipt.ID}, bundle.Snapshot.Edges)
		})
		if !errors.Is(err, want) {
			t.Fatalf("current source: got %v want %v", err, want)
		}
	}
	verify(nil)
	// The original fixture uses synthetic retained metadata, and this test
	// verifies the current relation rather than asserting ciphertext identity.
	var original string
	if err := f.DB.QueryRow("SELECT sealed FROM event_evidence WHERE event_id=?", f.receipt.ID).Scan(&original); err != nil {
		t.Fatal(err)
	}
	searchExec(t, f.Store, "UPDATE event_evidence SET sealed='' WHERE event_id=?", f.receipt.ID)
	verify(ErrRegressionEvidenceUnavailable)
	searchExec(t, f.Store, "UPDATE event_evidence SET sealed=? WHERE event_id=?", original, f.receipt.ID)
	verify(nil)
	// A signed investigation withdrawal suppresses the current association
	// although both observations and the case revision still exist.
	if err := f.WithdrawWorkflowEvidence(ctx, f.h.Origin, 1, time.Unix(110, 0)); err != nil {
		t.Fatal(err)
	}
	verify(ErrRegressionEvidenceChanged)
	var revision, retained int
	if err := f.DB.QueryRow(`SELECT (SELECT revision FROM investigation_cases WHERE id=?),
 (SELECT count(*) FROM event_evidence WHERE event_id IN (?,?))`, record.ID, f.h.Origin, f.receipt.ID).Scan(&revision, &retained); err != nil || revision != record.Revision || retained != 2 {
		t.Fatal("withdrawal changed the test assumptions", revision, retained, err)
	}
	raw, err := json.Marshal(bundle)
	if err != nil {
		t.Fatal(err)
	}
	if verified, err := casework.Verify(bytes.NewReader(raw), pub); err != nil || verified.Digest != bundle.Digest {
		t.Fatal("historical signed case was no longer verifiable", err)
	}
}
