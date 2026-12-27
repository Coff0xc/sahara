package nodes

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/fleet"
	"github.com/Coff0xc/sahara/internal/testutil"
)

func fleetPlan(t *testing.T, n int) (fleet.Plan, []string, time.Time) {
	t.Helper()
	now := time.Now().UTC().Truncate(time.Second)
	ca, _ := testutil.FleetTLS(t, now)
	p := fleet.Plan{Format: fleet.PlanFormat, Origin: "https://hub.example.invalid", CA: ca, Minutes: 10}
	keys := make([]string, n)
	for i := range n {
		key, recipient, err := fleet.GenerateKey()
		if err != nil {
			t.Fatal(err)
		}
		keys[i] = key
		p.Nodes = append(p.Nodes, fleet.Target{ID: fmt.Sprintf("edge-%02d", i), Label: fmt.Sprintf("设备 %02d", i), Recipient: recipient})
	}
	return p, keys, now
}

func TestFleetBatchLifecycle(t *testing.T) {
	ctx := t.Context()
	r, db, _ := newRegistry(t, 20)
	p, keys, now := fleetPlan(t, 20)
	b, err := r.PrepareFleet(ctx, p, now)
	if err != nil || !b.Match(p) {
		t.Fatal("prepare", err)
	}
	encoded, _ := json.Marshal(b)
	if len(encoded) > fleet.MaxBatchBytes {
		t.Fatal("batch too large")
	}
	check := func(activate bool, state string) {
		t.Helper()
		s, err := r.CheckFleet(ctx, b, now, activate)
		if err != nil || s.State != state || len(s.Nodes) != len(keys) || s.Digest != b.Digest() {
			t.Fatalf("check %v %q %v", activate, s.State, err)
		}
	}
	check(false, "prepared")
	devices := make([]fleet.Bundle, 0, len(keys))
	for i, d := range b.Nodes {
		x, err := fleet.Open(d.Bundle, keys[i], d.SHA256, d.ID, b.Origin, now)
		if err != nil || x.BatchID != b.BatchID {
			t.Fatal("open", err)
		}
		if _, err := fleet.Open(d.Bundle, keys[(i+1)%len(keys)], d.SHA256, d.ID, b.Origin, now); err == nil {
			t.Fatal("other device opened delivery")
		}
		if _, ok, err := r.Authenticate(ctx, x.SensorToken); err != nil || ok {
			t.Fatal("premature authentication")
		}
		if i > 0 && (devices[0].CorrelationKey != x.CorrelationKey || devices[0].SensorToken == x.SensorToken ||
			devices[0].EvidenceKey == x.EvidenceKey || devices[0].PrivacyKey == x.PrivacyKey || devices[0].PersonaSeed == x.PersonaSeed) {
			t.Fatal("node credentials")
		}
		devices = append(devices, x)
	}
	other, _, _ := newRegistry(t, 20)
	if _, err := other.CheckFleet(ctx, b, now, true); !errors.Is(err, fleet.ErrBatch) {
		t.Fatal("missing prepare anchor", err)
	}
	copyB := b
	copyB.Nodes = append([]fleet.Delivery{}, b.Nodes...)
	copyB.Nodes[0].Label = "changed"
	if _, err := r.CheckFleet(ctx, copyB, now, true); !errors.Is(err, fleet.ErrBatch) {
		t.Fatal("edited package")
	}
	copyB = b
	copyB.Ticket = b.Ticket[:len(b.Ticket)-1]
	if _, err := r.CheckFleet(ctx, copyB, now, true); !errors.Is(err, fleet.ErrBatch) {
		t.Fatal("broken ticket")
	}
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			result, err := r.CheckFleet(ctx, b, now, true)
			if err != nil || result.State != "active" {
				t.Errorf("concurrent retry %v", err)
			}
		})
	}
	wg.Wait()
	check(false, "active")
	var activations int
	if err := db.DB.QueryRowContext(ctx, "SELECT count(*) FROM audit WHERE action='fleet_activated'").Scan(&activations); err != nil || activations != 1 {
		t.Fatal("non-idempotent commit")
	}
	entries, err := db.AuditEntries(ctx)
	if err != nil {
		t.Fatal(err)
	}
	logs, _ := json.Marshal(entries)
	for i, x := range devices {
		identity, ok, err := r.Authenticate(ctx, x.SensorToken)
		if err != nil || !ok || identity.ID != x.ID || identity.EvidenceKey != x.EvidenceKey || identity.PersonaSeed != x.PersonaSeed {
			t.Fatal("device activation", err)
		}
		for _, secret := range []string{keys[i], x.SensorToken, x.PrivacyKey, x.EvidenceKey, x.PersonaSeed, x.CorrelationKey} {
			if bytes.Contains(encoded, []byte(secret)) || bytes.Contains(logs, []byte(secret)) {
				t.Fatal("secret persisted outside device")
			}
		}
	}
	if _, err := r.Credential(ctx, devices[0].ID, 1, false); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Credential(ctx, devices[1].ID, 1, true); err != nil {
		t.Fatal(err)
	}
	check(false, "conflict")
	if _, err := r.CheckFleet(ctx, b, now, true); !errors.Is(err, ErrConflict) {
		t.Fatal("reactivated revoked node")
	}
	if ok, err := db.VerifyAudit(ctx); err != nil || !ok {
		t.Fatal("invalid audit chain")
	}
}

func TestFleetAtomicRejection(t *testing.T) {
	for _, cause := range []string{"late", "capacity", "conflict", "write", "cancel"} {
		t.Run(cause, func(t *testing.T) {
			ctx := t.Context()
			r, db, _ := newRegistry(t, 2)
			p, _, now := fleetPlan(t, 2)
			b, err := r.PrepareFleet(ctx, p, now)
			if err != nil {
				t.Fatal(err)
			}
			expected := 0
			switch cause {
			case "late":
				now = time.Unix(b.Expires, 0)
				if info, err := r.CheckFleet(ctx, b, now, false); err != nil || info.State != "expired" {
					t.Fatal("expiry", err)
				}
			case "capacity":
				createNode(t, r, "unrelated")
				expected = 1
			case "conflict":
				createNode(t, r, p.Nodes[1].ID)
				expected = 1
			case "write":
				if _, err := db.DB.ExecContext(ctx, `CREATE TRIGGER simulated_failure BEFORE INSERT ON nodes WHEN NEW.id='edge-01' BEGIN SELECT RAISE(ABORT,'fixture'); END`); err != nil {
					t.Fatal(err)
				}
			case "cancel":
				cancelled, cancel := context.WithCancel(ctx)
				cancel()
				ctx = cancelled
			}
			if _, err := r.CheckFleet(ctx, b, now, true); err == nil {
				t.Fatal("unexpected activation")
			}
			var n int
			if err := db.DB.QueryRowContext(t.Context(), "SELECT count(*) FROM nodes").Scan(&n); err != nil || n != expected {
				t.Fatal("partial commit", n, err)
			}
			if err := db.DB.QueryRowContext(t.Context(), "SELECT count(*) FROM audit WHERE action='fleet_activated'").Scan(&n); err != nil || n != 0 {
				t.Fatal("false activation", err)
			}
		})
	}
}
