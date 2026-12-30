package operator

import (
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
)

func fixtureManagedAdmin(t *testing.T, r Registry, id string, now time.Time) Session {
	t.Helper()
	a, err := r.Apply(t.Context(), Mutation{ID: id, Action: "enroll", Role: Administrator, Lifetime: time.Hour,
		Identity: Identity{Issuer: "https://localhost", ClientID: "test-client", Subject: id}}, now)
	if err != nil {
		t.Fatal(err)
	}
	var sessions Sessions
	manager, _, err := sessions.StartOIDC(a, now, now.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	return manager
}

func TestManagedOperatorLifecycle(t *testing.T) {
	r, fixture, now := newRegistry(t)
	ctx := t.Context()
	a, err := r.Apply(ctx, fixture, now)
	if err != nil {
		t.Fatal(err)
	}
	manager := fixtureManagedAdmin(t, r, "manager", now)
	other := fixtureManagedAdmin(t, r, "other-manager", now)
	var sessions Sessions
	_, targetToken, err := sessions.Start(a, now)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{manager.Account.ID, other.Account.ID} {
		if _, err := r.ApplyManaged(ctx, manager, ManagedMutation{ID: id, Action: "suspend", RequestID: uuid.NewString(), ExpectedRevision: 1}, now); !errors.Is(err, ErrManagementDenied) {
			t.Fatal("administrator target", err)
		}
	}
	if _, err := r.ApplyManaged(ctx, manager, ManagedMutation{ID: a.ID, Action: "role", Role: Administrator, RequestID: uuid.NewString(), ExpectedRevision: 1}, now); !errors.Is(err, ErrConflict) {
		t.Fatal("administrator role", err)
	}
	for i, action := range []string{"suspend", "resume", "role", "revoke"} {
		req := ManagedMutation{ID: a.ID, Action: action, RequestID: uuid.NewString(), ExpectedRevision: i + 1}
		if action == "role" {
			req.Role = Auditor
		}
		out, err := r.ApplyManaged(ctx, manager, req, now)
		if err != nil || out.Replayed || out.Change.Revision != i+2 || out.Change.Management == nil || out.Change.Management.ManagerID != manager.Account.ID || out.Change.Management.ManagerReference != manager.Reference || out.Change.Management.RequestID != req.RequestID {
			t.Fatalf("%s: invalid result %v", action, err)
		}
		if _, err := sessions.Verify(ctx, r, targetToken, now); !errors.Is(err, ErrInvalid) {
			t.Fatal("obsolete login", err)
		}
		replayed, err := r.ApplyManaged(ctx, manager, req, now)
		if err != nil || !replayed.Replayed || replayed.Change.Revision != out.Change.Revision || replayed.Current.Revision != out.Current.Revision || *replayed.Change.Management != *out.Change.Management {
			t.Fatal("exact replay", err)
		}
		if _, err := r.ApplyManaged(ctx, other, req, now); !errors.Is(err, ErrConflict) {
			t.Fatal("unrelated manager replay", err)
		}
		changed := req
		changed.ExpectedRevision++
		if _, err := r.ApplyManaged(ctx, manager, changed, now); !errors.Is(err, ErrConflict) {
			t.Fatal("changed replay", err)
		}
	}
	history, err := r.History(ctx, a.ID)
	if err != nil || len(history) != 5 || history[0].Management != nil || history[1].Status != "suspended" || history[2].Status != "active" || history[3].Role != Auditor || history[4].Status != "revoked" {
		t.Fatal("independent transition history", err)
	}
	if _, err := r.Apply(ctx, Mutation{ID: manager.Account.ID, Action: "suspend", Revision: 1}, now); err != nil {
		t.Fatal(err)
	}
	if _, err := r.ApplyManaged(ctx, manager, ManagedMutation{ID: a.ID, Action: "resume", RequestID: uuid.NewString(), ExpectedRevision: 5}, now); !errors.Is(err, ErrManagementDenied) {
		t.Fatal("stale management grant", err)
	}
}

func TestManagedOperatorConcurrentChange(t *testing.T) {
	r, fixture, now := newRegistry(t)
	a, err := r.Apply(t.Context(), fixture, now)
	if err != nil {
		t.Fatal(err)
	}
	manager := fixtureManagedAdmin(t, r, "manager", now)
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for _, action := range []string{"suspend", "revoke"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := r.ApplyManaged(t.Context(), manager, ManagedMutation{ID: a.ID, Action: action, RequestID: uuid.NewString(), ExpectedRevision: 1}, now)
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	var ok, conflict int
	for err := range errs {
		switch {
		case err == nil:
			ok++
		case errors.Is(err, ErrConflict):
			conflict++
		default:
			t.Fatal(err)
		}
	}
	if ok != 1 || conflict != 1 {
		t.Fatal("competing revisions", ok, conflict)
	}
	history, err := r.History(t.Context(), a.ID)
	if err != nil || len(history) != 2 {
		t.Fatal("unexpected committed versions", err)
	}
}
