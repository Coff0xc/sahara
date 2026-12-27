package nodes

import (
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/fleet"
)

func newRecoveryTest(t *testing.T) (*Registry, fleet.Recovery, time.Time) {
	t.Helper()
	r, _, _ := newRegistry(t, 2)
	p, _, now := fleetPlan(t, 2)
	b, err := r.PrepareFleet(t.Context(), p, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.WitnessFleet(t.Context(), b, now); err == nil {
		t.Fatal("accepted unactivated batch")
	}
	if _, err := r.CheckFleet(t.Context(), b, now, true); err != nil {
		t.Fatal(err)
	}
	w, err := r.WitnessFleet(t.Context(), b, now)
	if err != nil {
		t.Fatal(err)
	}
	request := fleet.Recovery{Batch: b, Witness: w, ID: b.Nodes[0].ID, Source: b.Nodes[0].SHA256, Archive: fleet.SHA256([]byte("archive")), Destination: fleet.SHA256([]byte("root-1")), Phase: "prepare"}
	return r, request, now
}

func TestFleetRecoveryConditionalRotation(t *testing.T) {
	ctx := t.Context()
	r, req, now := newRecoveryTest(t)
	if _, err := r.RecoverFleet(ctx, req, now.Add(fleet.WitnessLifetime)); err == nil {
		t.Fatal("accepted expired witness")
	}
	if _, err := r.RecoverFleet(ctx, req, now.Add(-time.Second)); err == nil {
		t.Fatal("accepted future witness")
	}
	proposal, err := r.RecoverFleet(ctx, req, now)
	if err != nil || proposal.State != "prepared" {
		t.Fatal(err)
	}
	if _, ok, err := r.Authenticate(ctx, proposal.Token); ok || err != nil {
		t.Fatal("premature activation")
	}
	req.Phase, req.Ticket, req.Delivery = "commit", proposal.Ticket, fleet.SHA256([]byte("first sealed delivery"))
	bad := req
	bad.Archive = fleet.SHA256([]byte("unconfirmed"))
	if _, err := r.RecoverFleet(ctx, bad, now); err == nil {
		t.Fatal("changed archive")
	}
	bad = req
	bad.Destination = fleet.SHA256([]byte("other"))
	if _, err := r.RecoverFleet(ctx, bad, now); err == nil {
		t.Fatal("changed destination")
	}
	if _, err := r.RecoverFleet(ctx, req, now.Add(10*time.Minute)); err == nil {
		t.Fatal("expired proposal")
	}
	reply, err := r.RecoverFleet(ctx, req, now)
	if err != nil || reply.Version != 2 || reply.State != "active" {
		t.Fatal("activate", err)
	}
	if _, ok, err := r.Authenticate(ctx, proposal.Token); !ok || err != nil {
		t.Fatal("invalid replacement")
	}
	if _, err := r.RecoverFleet(ctx, req, now); err == nil {
		t.Fatal("accepted duplicate commit")
	}
	req.Phase, req.Ticket = "check", ""
	if _, err := r.RecoverFleet(ctx, req, now); err != nil {
		t.Fatal("unconfirmed activation", err)
	}
	req.Phase, req.Source, req.Delivery = "prepare", req.Delivery, ""
	if _, err := r.RecoverFleet(ctx, req, now); err == nil {
		t.Fatal("reused old custody for new generation")
	}
	req.Witness, err = r.WitnessFleet(ctx, req.Batch, now)
	if err != nil {
		t.Fatal(err)
	}
	proposal, err = r.RecoverFleet(ctx, req, now)
	if err != nil {
		t.Fatal("new backup generation rejected", err)
	}
	req.Phase, req.Ticket, req.Delivery = "commit", proposal.Ticket, fleet.SHA256([]byte("second sealed delivery"))
	if _, err := r.Credential(ctx, req.ID, 2, false); err != nil {
		t.Fatal(err)
	}
	if _, err := r.RecoverFleet(ctx, req, now); err == nil {
		t.Fatal("concurrent revocation was overwritten")
	}
	if _, ok, err := r.Authenticate(ctx, proposal.Token); ok || err != nil {
		t.Fatal("revoked proposal activated")
	}
}

func TestFleetRecoveryRequiresCompleteHistory(t *testing.T) {
	for _, mode := range []string{"older-checkpoint", "broken-prefix", "stale-row", "wrong-hub"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			r, request, now := newRecoveryTest(t)
			db := r.Store.DB
			var err error
			switch mode {
			case "older-checkpoint":
				_, err = db.ExecContext(ctx, "DELETE FROM audit WHERE id=?", request.Witness.Sequence)
			case "broken-prefix":
				_, err = db.ExecContext(ctx, "UPDATE audit SET detail='{}' WHERE id=1")
			case "stale-row":
				var hash string
				if err := db.QueryRowContext(ctx, "SELECT token_hash FROM nodes WHERE id=?", request.ID).Scan(&hash); err != nil {
					t.Fatal(err)
				}
				if _, err := r.Credential(ctx, request.ID, 1, false); err != nil {
					t.Fatal(err)
				}
				_, err = db.ExecContext(ctx, "UPDATE nodes SET token_hash=?,revoked=0,version=1 WHERE id=?", hash, request.ID)
			case "wrong-hub":
				r, _, _ = newRegistry(t, 2)
			}
			if err != nil {
				t.Fatal(err)
			}
			if _, err := r.RecoverFleet(ctx, request, now); err == nil {
				t.Fatal("accepted inconsistent authority")
			}
		})
	}
}
