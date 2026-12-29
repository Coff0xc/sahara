package regional

import (
	"errors"
	"github.com/google/uuid"
	"testing"
	"time"
)

func TestRegionalReceiptHead(t *testing.T) {
	ctx := t.Context()
	s, c := syntheticCommit()
	db := sqliteDB(t)
	l, err := Open(ctx, db, SQLite)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := l.Enroll(ctx, s, ownerA, uuid.NewString())
	if err != nil {
		t.Fatal(err)
	}
	a := boundLedger(t, l, cfg.Writer)
	for seq := byte(1); seq <= 2; seq++ {
		event := c
		event.Input.Observation.EventID[15] = seq
		if seq == 2 {
			event.Case = nil
		}
		if _, err = a.Accept(ctx, s, event); err != nil {
			t.Fatal(err)
		}
	}
	token, err := a.Acquire(ctx, s, ownerA, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if err = a.Apply(ctx, token, 1); err != nil {
		t.Fatal(err)
	}
	base, err := l.Snapshot(ctx, s)
	if err != nil {
		t.Fatal(err)
	}
	if err = a.Apply(ctx, token, 2); err != nil {
		t.Fatal(err)
	}
	_, err = a.Freeze(ctx, base, ownerB, uuid.NewString())
	t.Logf("old checkpoint rejected=%v err=%v", errors.Is(err, ErrConflict), err)
	if !errors.Is(err, ErrConflict) {
		t.Fatal("stale cut")
	}
	final, err := l.Snapshot(ctx, s)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("final epoch=%d position=%d", final.Epoch, final.Position)

	if token.Epoch < 2 || !validSHA(final.ReceiptHead) || final.ReceiptHead == base.ReceiptHead {
		t.Fatal("missing receipt binding")
	}
	change := func(epoch int64) {
		t.Helper()
		if _, err := db.ExecContext(ctx, "UPDATE regional_receipts SET epoch=$1 WHERE seq=1", epoch); err != nil {
			t.Fatal(err)
		}
	}
	change(token.Epoch - 1)
	altered, err := l.Snapshot(ctx, s)
	if err != nil || altered.ReceiptHead == final.ReceiptHead || altered.Position != final.Position {
		t.Fatal("receipt replacement missed", err)
	}
	if _, err = a.Freeze(ctx, final, ownerB, uuid.NewString()); !errors.Is(err, ErrConflict) {
		t.Fatal("accepted altered receipt", err)
	}
	change(token.Epoch)
	frozen, err := a.Freeze(ctx, final, ownerB, uuid.NewString())
	if err != nil || frozen.ReceiptHead != final.ReceiptHead {
		t.Fatal("freeze", err)
	}
	change(token.Epoch - 1)
	if _, err = l.Activate(ctx, frozen, ownerB, uuid.NewString(), uuid.NewString()); !errors.Is(err, ErrConflict) {
		t.Fatal("activation accepted altered receipt", err)
	}
	change(token.Epoch)
	if _, err = l.Activate(ctx, frozen, ownerB, uuid.NewString(), uuid.NewString()); err != nil {
		t.Fatal("restore", err)
	}
}
