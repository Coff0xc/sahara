package operator

import (
	"errors"
	"sync"
	"testing"
	"time"
)

func TestCurrentReviewOrdersAccountRevocation(t *testing.T) {
	registry, mutation, now := newRegistry(t)
	mutation.Role = Approver
	account, err := registry.Apply(t.Context(), mutation, now)
	if err != nil {
		t.Fatal(err)
	}
	entered, release := make(chan struct{}), make(chan struct{})
	var released sync.Once
	finish := func() { released.Do(func() { close(release) }) }
	defer finish()
	committed := make(chan error, 1)
	go func() {
		committed <- registry.WithCurrentReview(t.Context(), account, func() error {
			close(entered)
			<-release
			return nil
		})
	}()
	select {
	case <-entered:
	case err := <-committed:
		t.Fatal("review did not obtain registry authority", err)
	case <-time.After(3 * time.Second):
		t.Fatal("review did not enter")
	}
	started := make(chan struct{})
	revoked := make(chan error, 1)
	go func() {
		close(started)
		_, err := registry.Apply(t.Context(), Mutation{ID: account.ID, Revision: account.Revision, Action: "revoke"}, time.Now())
		revoked <- err
	}()
	<-started
	select {
	case err := <-revoked:
		finish()
		t.Fatalf("account changed before review released its authority: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	finish()
	if err := <-committed; err != nil {
		t.Fatal(err)
	}
	if err := <-revoked; err != nil {
		t.Fatal(err)
	}
	called := false
	if err := registry.WithCurrentReview(t.Context(), account, func() error { called = true; return nil }); !errors.Is(err, ErrInvalid) || called {
		t.Fatal("revoked grant allowed another review", err)
	}
}
