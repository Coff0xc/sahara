package operator

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// A locally restored authenticated row is not sufficient authority when
// the independent signed registry history contains a later grant revision.
// These tests operate only on a newly created synthetic private registry.
func TestRegistryAuthorityRejectsPartialGrantRestore(t *testing.T) {
	r, mutation, now := newRegistry(t)
	ctx := t.Context()
	local, err := r.Apply(ctx, mutation, now)
	if err != nil {
		t.Fatal(err)
	}
	key := keyFrom(t, mutation.Output)
	identity := Identity{"https://synthetic.example.invalid/tenant", "client", "opaque-test-admin"}
	federated, err := r.Apply(ctx, Mutation{ID: "synthetic-administrator", Action: "enroll", Role: Administrator, Identity: identity, Lifetime: time.Hour}, now)
	if err != nil {
		t.Fatal(err)
	}
	var sessions Sessions
	_, localToken, err := sessions.Start(local, now)
	if err != nil {
		t.Fatal(err)
	}
	_, federatedToken, err := sessions.StartOIDC(federated, now, now.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	db, err := r.open(ctx, true, false)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	type snapshot struct {
		id, data, mac string
		revision      int
	}
	old := make([]snapshot, 0, 2)
	for _, id := range []string{local.ID, federated.ID} {
		var item snapshot
		item.id = id
		if err := db.QueryRowContext(ctx, "SELECT revision,record,mac FROM operators WHERE id=?", id).Scan(&item.revision, &item.data, &item.mac); err != nil {
			t.Fatal(err)
		}
		old = append(old, item)
	}
	for _, id := range []string{local.ID, federated.ID} {
		if _, err := r.Apply(ctx, Mutation{ID: id, Action: "suspend", Revision: 1}, now); err != nil {
			t.Fatal(err)
		}
	}
	for _, item := range old {
		if _, err := db.ExecContext(ctx, "UPDATE operators SET revision=?,record=?,mac=? WHERE id=?", item.revision, item.data, item.mac, item.id); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := r.Authenticate(ctx, key, mutation.Password, now); !errors.Is(err, ErrIntegrity) {
		t.Fatal("local authority accepted inconsistent restored grant", err)
	}
	if err := r.Current(ctx, local, now); !errors.Is(err, ErrIntegrity) {
		t.Fatal("current authorization accepted inconsistent history", err)
	}
	if _, err := sessions.Verify(ctx, r, localToken, now); !errors.Is(err, ErrIntegrity) {
		t.Fatal("existing local session did not fail closed", err)
	}
	if _, err := r.FederatedAccount(ctx, identity, now); !errors.Is(err, ErrIntegrity) {
		t.Fatal("federated identity accepted inconsistent restored grant", err)
	}
	if _, err := sessions.Verify(ctx, r, federatedToken, now); !errors.Is(err, ErrIntegrity) {
		t.Fatal("existing organization session did not fail closed", err)
	}
	if _, err := r.ActiveLogins(ctx, [32]byte{}, now); !errors.Is(err, ErrIntegrity) {
		t.Fatal("readiness inventory accepted inconsistent grant history", err)
	}
	if _, err := r.List(ctx, now); !errors.Is(err, ErrIntegrity) {
		t.Fatal("operator list accepted inconsistent grant history", err)
	}
	if _, err := r.Apply(ctx, Mutation{ID: local.ID, Action: "role", Role: Auditor, Revision: 1}, now); !errors.Is(err, ErrIntegrity) {
		t.Fatal("mutation accepted outdated signed grant", err)
	}
}

func TestRegistryAuthorityRejectsOrphanHistoryAndSchemaDrift(t *testing.T) {
	r, local, now := newRegistry(t)
	ctx := t.Context()
	id := Identity{"https://synthetic.example.invalid/tenant", "client", "opaque-test-user"}
	a, err := r.Apply(ctx, Mutation{ID: "synthetic-user", Action: "enroll", Role: Analyst, Identity: id, Lifetime: time.Hour}, now)
	if err != nil {
		t.Fatal(err)
	}
	db, err := r.open(ctx, true, false)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.ExecContext(ctx, "DELETE FROM operators WHERE id=?", a.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Active(ctx, a.ID, now); !errors.Is(err, ErrIntegrity) {
		t.Fatal("missing current grant with signed history did not fail integrity", err)
	}
	if _, err := r.List(ctx, now); !errors.Is(err, ErrIntegrity) {
		t.Fatal("orphan authorization history not detected", err)
	}
	if _, err := r.FederatedAccount(ctx, id, now); !errors.Is(err, ErrIntegrity) {
		t.Fatal("orphan organization history not detected", err)
	}
	if _, err := r.Apply(ctx, Mutation{ID: a.ID, Action: "enroll", Role: Analyst, Identity: id, Lifetime: time.Hour}, now); !errors.Is(err, ErrIntegrity) {
		t.Fatal("orphan identity could be enrolled again", err)
	}
	if _, err := r.Apply(ctx, local, now); !errors.Is(err, ErrIntegrity) {
		t.Fatal("inconsistent registry accepted new local user", err)
	}
	if _, err := os.Stat(local.Output); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("rejected account left a credential file")
	}

	other, _, _ := newRegistry(t)
	if _, err := other.Apply(ctx, Mutation{ID: "synthetic-layout", Action: "enroll", Role: Auditor, Identity: Identity{id.Issuer, id.ClientID, "layout"}, Lifetime: time.Hour}, now); err != nil {
		t.Fatal(err)
	}
	changed, err := other.open(ctx, true, false)
	if err != nil {
		t.Fatal(err)
	}
	defer changed.Close()
	if _, err := changed.ExecContext(ctx, "CREATE TABLE unexpected_fixture (value TEXT)"); err != nil {
		t.Fatal(err)
	}
	if _, err := other.List(ctx, now); !errors.Is(err, ErrIntegrity) {
		t.Fatal("unexpected registry schema accepted", err)
	}
	if _, err := other.Active(ctx, "synthetic-layout", now); !errors.Is(err, ErrIntegrity) {
		t.Fatal("authentication accepted unexpected registry schema", err)
	}
}

func TestRegistryConcurrentInitialEnrollmentKeepsV1Authority(t *testing.T) {
	r, _, now := newRegistry(t)
	ctx := t.Context()
	var wg sync.WaitGroup
	results := make(chan error, 6)
	for n := 0; n < 6; n++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			id := fmt.Sprintf("synthetic-%d", n)
			_, err := r.Apply(ctx, Mutation{ID: id, Action: "enroll", Role: Analyst, Lifetime: time.Hour, Identity: Identity{"https://synthetic.example.invalid/tenant", "client", id}}, now)
			results <- err
		}(n)
	}
	wg.Wait()
	close(results)
	for err := range results {
		if err != nil {
			t.Fatal("concurrent initialization rejected independent enrollment", err)
		}
	}
	items, err := r.List(ctx, now)
	if err != nil || len(items) != 6 {
		t.Fatal("initialized registry did not retain all independent signed grants", err)
	}
	// Ensure the preexisting v1 filename and its private access are retained.
	if _, err := os.Stat(filepath.Join(r.StateDir, "operators.db")); err != nil {
		t.Fatal(err)
	}
}
