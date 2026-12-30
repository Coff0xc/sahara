package regional

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/store"
	"github.com/google/uuid"
)

// Called by the local two-server rehearsal. It reads a checked cut and a
// witness reference from its parent, never a DSN, site or arbitrary payload.
func TestRegionalSwitch(t *testing.T) {
	step := os.Getenv("SAHARA_REHEARSAL_PHASE")
	if step == "" {
		t.Skip("isolated physical PostgreSQL pair only: scripts/test_regional_ha.py")
	}
	type historyWitness struct {
		Manifest HistoryManifest
		Probes   []Commit
		Report   HistoryReport
		Claim    *historicalReviewClaim
	}
	var req struct {
		History historyWitness
		Cut     Cut
		Witness string
	}
	if json.NewDecoder(os.Stdin).Decode(&req) != nil {
		t.Fatal("missing rehearsal input")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	db := postgresDB(t)
	root, err := Open(ctx, db, Postgres)
	if err != nil {
		t.Fatal(err)
	}
	s, in := syntheticCommit()
	archive := postgresDB(t)
	archive.SetMaxOpenConns(1)
	if step == "seed" {
		if _, err := archive.ExecContext(ctx, "CREATE SCHEMA lab_history"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := archive.ExecContext(ctx, "SET search_path TO lab_history"); err != nil {
		t.Fatal(err)
	}
	key := strings.Repeat("s", 48)
	audit := &store.Store{AuditKey: []byte(key)}
	if step == "seed" {
		f := historySource(t, true, true, key)
		rep, err := ImportHistory(ctx, f.src, archive, Postgres, s, f.pin, audit, f.probes)
		if err != nil || rep.Rechecked || rep.Tables != 87 || rep.Rows != 92 || rep.Replies != 2 || f.claim == nil || verifyHistoricalReviewClaim(ctx, archive, *f.claim) != nil {
			t.Fatal("seed history", err)
		}
		rep.Rechecked = true
		req.History = historyWitness{Manifest: f.pin, Probes: f.probes, Report: rep, Claim: f.claim}
		payload, err := json.Marshal(req.History)
		if err != nil {
			t.Fatal(err)
		}
		fmt.Printf("HISTORY %s\n", payload)
	}
	// EventAuthority is deliberately never on the JSON wire. Reattach the
	// locally fixed synthetic directory, never a transport assertion.
	for i := range req.History.Probes {
		req.History.Probes[i].Authority = in.Authority
	}
	// Check the independently pinned archive before any action, including
	// activation and the standby's promotion preflight.
	rep, err := VerifyHistory(ctx, archive, Postgres, s, req.History.Manifest, audit, req.History.Probes)
	claimTable, hasClaim := req.History.Manifest.Tables["review_readonly_claims"]
	if err != nil || rep != req.History.Report || rep.Tables != 87 || rep.Rows != 92 || rep.Replies != 2 || !hasClaim || claimTable.Rows != 1 || req.History.Claim == nil || verifyHistoricalReviewClaim(ctx, archive, *req.History.Claim) != nil {
		t.Fatal("replicated history", err)
	}

	snapshot := func() Cut {
		t.Helper()
		c, err := root.Snapshot(ctx, s)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	if step == "seed" {
		if _, err = root.Enroll(ctx, s, ownerA, uuid.NewString()); err != nil {
			t.Fatal(err)
		}
	} else if step != "recover" && step != "inspect" && snapshot() != req.Cut {
		t.Fatal("cut differs")
	}
	a := boundLedger(t, root, Writer{s, ownerA, 1})
	b := boundLedger(t, root, Writer{s, ownerB, 2})
	c := boundLedger(t, root, Writer{s, ownerA, 3})
	apply := func(l *Ledger, seq int64, repeat bool) {
		t.Helper()
		value := in
		value.Input.Observation.EventID[15] = byte(seq)
		value.Case = nil
		switch seq {
		case 1:
			value.Case = in.Case
		case 2:
			value.Case = &CaseRevision{ID: in.Case.ID, Revision: 2, State: "closed"}
		case 4:
			value.Case = &CaseRevision{ID: in.Case.ID, Revision: 3, State: "revoked"}
		}
		result, err := l.Accept(ctx, s, value)
		if err != nil || result.Replayed != repeat || result.Sequence != seq || result.Reply != in.Reply {
			t.Fatal("wrong acknowledgement", seq, err)
		}
		if !repeat {
			return
		}
		value.Input.Observation.Method = "HEAD"
		if _, err = l.Accept(ctx, s, value); !errors.Is(err, ErrConflict) {
			t.Fatal("conflict not rejected", err)
		}
	}
	stale := func(l *Ledger) {
		t.Helper()
		if _, err = l.Accept(ctx, s, in); !errors.Is(err, ErrFenced) {
			t.Fatal("obsolete owner", err)
		}
		if _, err = l.Acquire(ctx, s, uuid.NewString(), time.Second); !errors.Is(err, ErrFenced) {
			t.Fatal("obsolete worker claim", err)
		}
	}
	switch step {
	case "seed":
		apply(a, 1, false)
		if _, _, err = a.Update(ctx, Change{Operation: uuid.NewString(), Expected: 1, Action: "rules", Cursor: 1}); err != nil {
			t.Fatal(err)
		}
		token, err := a.Acquire(ctx, s, ownerA, 3*time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		if err = a.Apply(ctx, token, 1); err != nil {
			t.Fatal(err)
		}
	case "replica-down":
		apply(a, 2, false)
	case "controller-exit":
		apply(a, 3, false)
		os.Exit(43)
	case "recover":
		apply(a, 3, true)
	case "inspect":
		// A read-only standby must never grant the previous writer a transaction.
		var recovery bool
		if db.QueryRowContext(ctx, "SELECT pg_is_in_recovery()").Scan(&recovery) != nil || !recovery {
			t.Fatal("not a standby")
		}
		if _, err = a.Accept(ctx, s, in); err == nil {
			t.Fatal("standby allowed write")
		}
	case "takeover":
		if !validID(req.Witness) {
			t.Fatal("fencing proof absent")
		}
		// The promoted server is still quarantined. Fence the old generation on
		// this isolated copy after confirming the former host has stopped.
		frozen, err := a.Freeze(ctx, req.Cut, ownerB, uuid.NewString())
		if err != nil {
			t.Fatal(err)
		}
		if _, err = root.Activate(ctx, frozen, ownerB, uuid.NewString(), req.Witness); err != nil {
			t.Fatal(err)
		}
		stale(a)
		if err = a.Apply(ctx, Lease{Scope: s, Epoch: 2, Worker: ownerA}, 2); !errors.Is(err, ErrFenced) {
			t.Fatal("obsolete checkpoint", err)
		}
		apply(b, 4, false)
		apply(b, 4, true)
		token, err := b.Acquire(ctx, s, ownerB, 3*time.Minute)
		if err != nil || token.Position != 1 {
			t.Fatal("resume at new primary", err)
		}
		for seq := int64(2); seq <= 4; seq++ {
			if err = b.Apply(ctx, token, seq); err != nil {
				t.Fatal(err)
			}
		}
	case "freeze":
		if _, err = b.Freeze(ctx, req.Cut, ownerA, uuid.NewString()); err != nil {
			t.Fatal(err)
		}
		stale(b)
	case "return":
		if _, err = root.Activate(ctx, req.Cut, ownerA, uuid.NewString(), req.Witness); err != nil {
			t.Fatal(err)
		}
		stale(a)
		stale(b)
		for i := int64(1); i <= 4; i++ {
			apply(c, i, true)
		}
		apply(c, 5, false)
		apply(c, 5, true)
		token, err := c.Acquire(ctx, s, uuid.NewString(), time.Minute)
		if err != nil || token.Position != 4 {
			t.Fatal("return checkpoint", err)
		}
		if err = c.Apply(ctx, token, 5); err != nil {
			t.Fatal(err)
		}
		end := snapshot()
		if end.Summary.Events != 5 || end.Summary.CaseRevisions != 3 || end.Summary.Pending != 0 || end.Position != 5 || end.Control.Term != 3 || end.Control.Rules != 1 {
			t.Fatal("return reconciliation", end)
		}
	default:
		t.Fatal("invalid phase")
	}
	raw, _ := json.Marshal(snapshot())
	fmt.Printf("CUT %s\n", raw)
}
