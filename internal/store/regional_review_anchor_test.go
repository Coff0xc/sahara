package store

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/google/uuid"
)

func TestRegionalReviewAnchorCAS(t *testing.T) {
	ctx := t.Context()
	db, err := Open(ctx, filepath.Join(t.TempDir(), "regional-confirmation.db"), strings.Repeat("k", 48))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	identity := RegionalReviewIdentity{Format: "sahara-regional-review-authority-v1", ID: uuid.NewString(), Backend: "postgres",
		Scope: enterprise.EventScope{Binding: enterprise.Binding{Tenant: "synthetic", Site: "site-a", Region: "region-a", Residency: "local"}, Lineage: "recovery-a"}}
	genesis := RegionalReviewAnchor{RegionalReviewIdentity: identity, Head: strings.Repeat("1", 64)}
	first := RegionalReviewAnchor{RegionalReviewIdentity: identity, Head: strings.Repeat("2", 64), Sequence: 1}
	second := RegionalReviewAnchor{RegionalReviewIdentity: identity, Head: strings.Repeat("3", 64), Sequence: 2}
	if p, err := db.RegionalReviewAnchor(ctx); err != nil || p != nil {
		t.Fatal("unexpected anchor", err)
	}
	if err := db.ConfirmRegionalReviewAnchor(ctx, nil, genesis, nil); err != nil {
		t.Fatal(err)
	}
	if err := db.ConfirmRegionalReviewAnchor(ctx, &genesis, first, nil); err != nil {
		t.Fatal(err)
	}
	if err := db.ConfirmRegionalReviewAnchor(ctx, &genesis, second, nil); !errors.Is(err, ErrRegionalReviewAnchorChanged) {
		t.Fatal("stale confirmation CAS accepted", err)
	}
	if err := db.ConfirmRegionalReviewAnchor(ctx, &first, second, func() error { return ErrRegionalReviewAnchor }); !errors.Is(err, ErrRegionalReviewAnchor) {
		t.Fatal("authorization changed before local checkpoint", err)
	}
	if p, err := db.RegionalReviewAnchor(ctx); err != nil || p == nil || *p != first {
		t.Fatal("failed confirmation advanced", err)
	}
	if err := db.ConfirmRegionalReviewAnchor(ctx, &first, second, nil); err != nil {
		t.Fatal(err)
	}
	if err := db.ConfirmRegionalReviewAnchor(ctx, &second, second, nil); err != nil {
		t.Fatal("already confirmed checkpoint", err)
	}
	wrong := second
	wrong.ID = uuid.NewString()
	for _, invalid := range []RegionalReviewAnchor{genesis, wrong, {RegionalReviewIdentity: identity, Head: strings.Repeat("4", 64), Sequence: second.Sequence}} {
		if err := db.ConfirmRegionalReviewAnchor(ctx, &second, invalid, nil); !errors.Is(err, ErrRegionalReviewAnchor) {
			t.Fatal("invalid confirmation accepted", err)
		}
	}
	if p, err := db.RegionalReviewAnchor(ctx); err != nil || p == nil || *p != second {
		t.Fatal("latest independent checkpoint", err)
	}
	var count int
	if err := db.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM audit WHERE action=?`, regionalReviewCheckpointAction).Scan(&count); err != nil || count != 3 {
		t.Fatal("duplicate or missing signed checkpoints", count, err)
	}
	if verified, err := db.VerifyAudit(ctx); err != nil || !verified {
		t.Fatal("audit verification", err)
	}
}

func TestRegionalReviewAnchorReplicaRestore(t *testing.T) {
	ctx := t.Context()
	key := strings.Repeat("z", 48)
	primary := filepath.Join(t.TempDir(), "primary.db")
	replica := filepath.Join(t.TempDir(), "paired.db")
	db, err := OpenWriter(ctx, primary, key, replica)
	if err != nil {
		t.Fatal(err)
	}
	identity := RegionalReviewIdentity{Format: "sahara-regional-review-authority-v1", ID: uuid.NewString(), Backend: "postgres",
		Scope: enterprise.EventScope{Binding: enterprise.Binding{Tenant: "synthetic", Site: "site-a", Region: "region-a", Residency: "local"}, Lineage: "recovery-a"}}
	genesis := RegionalReviewAnchor{RegionalReviewIdentity: identity, Head: strings.Repeat("a", 64)}
	receipt := RegionalReviewAnchor{RegionalReviewIdentity: identity, Head: strings.Repeat("b", 64), Sequence: 1}
	if err := db.ConfirmRegionalReviewAnchor(ctx, nil, genesis, nil); err != nil {
		db.Close()
		t.Fatal(err)
	}
	if err := db.ConfirmRegionalReviewAnchor(ctx, &genesis, receipt, nil); err != nil || !db.ReplicaReady() {
		db.Close()
		t.Fatal("paired receipt", err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	restoredPath := filepath.Join(t.TempDir(), "restored.db")
	if err := MaterializeReplica(ctx, replica, restoredPath, key); err != nil {
		t.Fatal(err)
	}
	restored, err := Open(ctx, restoredPath, key)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	read, err := restored.RegionalReviewAnchor(ctx)
	if err != nil || read == nil || *read != receipt {
		t.Fatal("paired recovered acknowledgement mismatched", err)
	}
	if err := restored.ConfirmRegionalReviewAnchor(ctx, &genesis, receipt, nil); !errors.Is(err, ErrRegionalReviewAnchorChanged) {
		t.Fatal("restored authority reaccepted stale local checkpoint", err)
	}
}
