package operator

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/privatefile"
)

func newRegistry(t *testing.T) (Registry, Mutation, time.Time) {
	t.Helper()
	state := filepath.Join(t.TempDir(), "operators #1")
	parent := filepath.Join(t.TempDir(), "client")
	for _, dir := range []string{state, parent} {
		if err := privatefile.Mkdir(dir); err != nil {
			t.Fatal(err)
		}
	}
	return Registry{state, strings.Repeat("a", 48)}, Mutation{
		Action: "create", ID: "test-1", Role: Analyst, Lifetime: 24 * time.Hour,
		Output: filepath.Join(parent, "operator.token"), Password: []byte("synthetic test fixture only"),
	}, time.Now().UTC().Truncate(time.Second)
}
func keyFrom(t *testing.T, path string) string {
	t.Helper()
	if _, err := privatefile.StatRegular(path); err != nil {
		t.Fatal(err)
	}
	p, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(p))
}
func TestRegistryLifecycle(t *testing.T) {
	r, m, now := newRegistry(t)
	ctx := t.Context()
	if items, err := r.List(ctx, now); err != nil || len(items) != 0 {
		t.Fatal(items, err)
	}
	a, err := r.Apply(ctx, m, now)
	if err != nil || a.Revision != 1 {
		t.Fatal(a, err)
	}
	key := keyFrom(t, m.Output)
	if _, err := r.Authenticate(ctx, key, []byte("unrelated test value"), now); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := r.Authenticate(ctx, key, m.Password, now.Add(-time.Second)); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := r.Authenticate(ctx, key, m.Password, now.Add(24*time.Hour)); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	got, err := r.Authenticate(ctx, key, m.Password, now)
	if err != nil || got != a {
		t.Fatal(got, err)
	}
	var sessions Sessions
	_, token, err := sessions.Start(a, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sessions.Verify(ctx, r, token, now); err != nil {
		t.Fatal(err)
	}
	for i, action := range []string{"suspend", "resume", "role", "rotate", "revoke"} {
		edit := Mutation{ID: m.ID, Action: action, Revision: i + 1}
		switch action {
		case "role":
			edit.Role = Auditor
		case "rotate":
			edit.Output = m.Output + ".token"
			edit.Password = []byte("new synthetic fixture only")
			edit.Lifetime = m.Lifetime
		}
		account, err := r.Apply(ctx, edit, now)
		if err != nil || account.Revision != i+2 {
			t.Fatal(account, err)
		}
		if _, err = sessions.Verify(ctx, r, token, now); !errors.Is(err, ErrInvalid) {
			t.Fatalf("%s session still valid: %v", action, err)
		}
		if action == "rotate" {
			if _, err := r.Authenticate(ctx, key, m.Password, now); !errors.Is(err, ErrInvalid) {
				t.Fatal(err)
			}
			key = keyFrom(t, edit.Output)
			m.Password = edit.Password
		}
		got, err := r.Authenticate(ctx, key, m.Password, now)
		if action == "suspend" || action == "revoke" {
			if !errors.Is(err, ErrInvalid) {
				t.Fatal(action, err)
			}
		} else {
			if err != nil || got != account {
				t.Fatal(action, err)
			}
			_, token, err = sessions.Start(got, now)
			if err != nil {
				t.Fatal(err)
			}
		}
	}
	history, err := r.History(ctx, m.ID)
	if err != nil || len(history) != 6 || history[4].Role != Auditor || history[5].Status != "revoked" {
		t.Fatal(history, err)
	}
	if _, err = r.Apply(ctx, Mutation{ID: m.ID, Revision: 6, Action: "resume"}, now); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	items, err := r.List(ctx, now)
	if err != nil || len(items) != 1 || items[0].Status != "revoked" {
		t.Fatal(items, err)
	}
}
func TestRegistryIntegrityAndEdits(t *testing.T) {
	r, m, now := newRegistry(t)
	ctx := t.Context()
	if _, err := r.Apply(ctx, m, now); err != nil {
		t.Fatal(err)
	}
	old := keyFrom(t, m.Output)
	m.Action, m.Revision = "rotate", 1
	m.Role = ""
	if _, err := r.Apply(ctx, m, now); err == nil {
		t.Fatal("overwrote private key")
	}
	if keyFrom(t, m.Output) != old {
		t.Fatal("key changed on failed update")
	}
	other := Registry{r.StateDir, strings.Repeat("b", 48)}
	if _, err := other.List(ctx, now); !errors.Is(err, ErrIntegrity) {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	results := make(chan error, 2)
	for _, role := range []string{Auditor, Evidence} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := r.Apply(ctx, Mutation{Action: "role", ID: m.ID, Revision: 1, Role: role}, now)
			results <- err
		}()
	}
	wg.Wait()
	e1, e2 := <-results, <-results
	if (e1 == nil) == (e2 == nil) || !errors.Is(errors.Join(e1, e2), ErrConflict) {
		t.Fatal(e1, e2)
	}
	db, err := r.open(ctx, true, false)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.ExecContext(ctx, "DELETE FROM operator_changes WHERE revision=1"); err != nil {
		t.Fatal(err)
	}
	if _, err = r.History(ctx, m.ID); !errors.Is(err, ErrIntegrity) {
		t.Fatal(err)
	}
	if _, err = r.Apply(ctx, Mutation{ID: m.ID, Action: "suspend", Revision: 2}, now); !errors.Is(err, ErrIntegrity) {
		t.Fatal(err)
	}
	if _, err = db.ExecContext(ctx, "UPDATE operators SET revision=revision+1"); err != nil {
		t.Fatal(err)
	}
	if _, err = r.Authenticate(ctx, old, m.Password, now); !errors.Is(err, ErrIntegrity) {
		t.Fatal(err)
	}
}
func TestSessionBounds(t *testing.T) {
	r, m, now := newRegistry(t)
	ctx := t.Context()
	a, err := r.Apply(ctx, m, now)
	if err != nil {
		t.Fatal(err)
	}
	var s Sessions
	var tokens []string
	for i := 0; i <= perAccount; i++ {
		_, token, err := s.Start(a, now.Add(time.Duration(i)*time.Second))
		if err != nil {
			t.Fatal(err)
		}
		tokens = append(tokens, token)
	}
	if _, ok := s.End(tokens[0]); ok {
		t.Fatal("oldest session not evicted")
	}
	key := tokens[1]
	for i := 1; i < 24; i++ {
		if _, err := s.Verify(ctx, r, key, now.Add(time.Duration(i)*20*time.Minute)); err != nil {
			t.Fatal(i, err)
		}
	}
	if _, err := s.Verify(ctx, r, key, now.Add(8*time.Hour+time.Second)); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := s.Verify(ctx, r, tokens[2], now.Add(IdleLifetime+2*time.Second)); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	var restarted Sessions
	if _, err := restarted.Verify(ctx, r, tokens[3], now.Add(time.Minute)); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
}
func TestOperatorInvalidMutations(t *testing.T) {
	_, m, _ := newRegistry(t)
	for _, edit := range []func(*Mutation){
		func(v *Mutation) { v.Password = []byte("too short") }, func(v *Mutation) { v.Password = []byte(strings.Repeat("界", 25)) },
		func(v *Mutation) { v.Role = "admin" }, func(v *Mutation) { v.ID = "../bad" }, func(v *Mutation) { v.Output = "public.txt" },
		func(v *Mutation) { v.Lifetime = 2 * time.Second }, func(v *Mutation) { v.Password = []byte("synthetic test\nsentinel") },
	} {
		v := m
		edit(&v)
		if err := v.validate(); err == nil {
			t.Fatal("accepted invalid account")
		}
	}
}
