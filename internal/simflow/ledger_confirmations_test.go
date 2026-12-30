package simflow

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/bizsim"
	"github.com/google/uuid"
)

func TestLedgerConfirmationRecovery(t *testing.T) {
	path := ledgerPath(t)
	first := testLedger(t, path, ledgerRealm)
	code := createWorkspace(t, first)
	testLedgerConfirmation(t, first, code, func(realm string) *Ledger { return testLedger(t, path, realm) })
	// Verify a cold open always checks the complete immutable chain.
	fresh := testLedger(t, path, ledgerRealm)
	if _, err := fresh.db.Exec("UPDATE business_journal_v1 SET entries=x'5b5d' WHERE seq=1"); err != nil || fresh.Check(code) != ErrLedgerUnavailable {
		t.Fatal("damaged prefix accepted")
	}
}

func TestLedgerConfirmationLegacyCenter(t *testing.T) {
	l := testLedger(t, ledgerPath(t), ledgerRealm)
	code := createWorkspace(t, l)
	now := time.Now()
	ref := BusinessConfirmation{Owner: strings.Repeat("c", 64), Generation: 2, Event: uuid.NewString(), At: now}
	owner, err := confirmationOwner(l.realm, ref.Owner)
	if err != nil {
		t.Fatal(err)
	}
	// Simulate other workspaces whose center has not negotiated ACKs.
	if _, err := l.db.Exec(`WITH RECURSIVE n(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM n WHERE i<4096)
		INSERT INTO business_confirmations_v1 SELECT ?,2,printf('%08x-0000-4000-8000-000000000000',i),? FROM n`,
		owner, now.Add(-time.Minute).UnixNano()); err != nil {
		t.Fatal(err)
	}
	cmd := bizsim.Command{Resource: "factory-production-output", Action: "create", Quantity: 2, RequestID: "new-workspace"}
	if r, err := l.ApplyBusinessAtConfirmed(code, bizsim.Scene{}, now, cmd, nil, func() *BusinessConfirmation { return &ref }); err != nil || r.Status != 200 {
		t.Fatalf("legacy backlog blocked a new workspace: %v", err)
	}
	var count int
	if err := l.db.QueryRow("SELECT count(*) FROM business_confirmations_v1 WHERE owner=?", owner).Scan(&count); err != nil || count != 4097 {
		t.Fatal("pending confirmation lost")
	}
}

func TestLedgerJournalAuthority(t *testing.T) {
	path := ledgerPath(t)
	a, b := testLedger(t, path, ledgerRealm), testLedger(t, path, ledgerRealm)
	code := createWorkspace(t, a)
	key := a.key(code)
	cmd := bizsim.Command{Resource: "factory-production-output", Action: "create", RequestID: "batch", Quantity: 4}
	if r, err := a.ApplyBusinessChecked(code, bizsim.Scene{}, cmd, nil); err != nil || r.Status != 200 {
		t.Fatal("seed failed")
	}
	list := bizsim.Command{Resource: cmd.Resource, Action: "history"}
	check := func(count int) {
		t.Helper()
		h, err := a.ApplyBusinessChecked(code, bizsim.Scene{}, list, nil)
		if err != nil || len(h.History) != count {
			t.Fatalf("expected %d revisions, got %d (%v)", count, len(h.History), err)
		}
	}
	check(1)
	cmd.RequestID = "second"
	if r, err := b.ApplyBusinessChecked(code, bizsim.Scene{}, cmd, nil); err != nil || r.Status != 200 {
		t.Fatal("peer append failed")
	}
	// A stale prefix must be retried cold, never used as a fallback.
	slot := &a.cache.slots[key[0]%8]
	slot.head.Hash[0] ^= 1
	check(2)
	if slot.version != 2 || slot.head.Count != 2 {
		t.Fatal("authoritative prefix not restored")
	}
	slot.until = time.Time{}
	check(2)
	if slot.until.IsZero() {
		t.Fatal("expired cache accepted")
	}
	checksum := slot.checksum
	if _, err := b.db.Exec("UPDATE workspaces SET checksum=zeroblob(32) WHERE digest=?", key[:]); err != nil {
		t.Fatal(err)
	}
	if _, err := a.ApplyBusinessChecked(code, bizsim.Scene{}, list, nil); err != ErrLedgerUnavailable || slot.head.Count != 0 {
		t.Fatal("failed authoritative check retained a cached prefix")
	}
	if _, err := b.db.Exec("UPDATE workspaces SET checksum=? WHERE digest=?", checksum[:], key[:]); err != nil {
		t.Fatal(err)
	}
	check(2)
	// An order advances the workspace version without appending a
	// business receipt. A count-only cache would miss a broken block.
	ledgerApply(t, b, code, Command{Action: "create", Item: "SKU-1001", Quantity: 1, RequestID: "order"})
	if _, err := b.db.Exec("UPDATE business_journal_v1 SET entries=x'5b5d' WHERE seq=1"); err != nil {
		t.Fatal(err)
	}
	if _, err := a.ApplyBusinessChecked(code, bizsim.Scene{}, list, nil); err != ErrLedgerUnavailable || slot.head.Count != 0 {
		t.Fatal("corrupt journal masked by cached revision")
	}
}

func testLedgerConfirmation(t *testing.T, a *Ledger, code string, open func(string) *Ledger) {
	t.Helper()
	owner, other := strings.Repeat("a", 64), strings.Repeat("b", 64)
	now := time.Now()
	ref := BusinessConfirmation{Owner: owner, Generation: 7, Event: uuid.NewString(), At: now}
	cmd := bizsim.Command{Resource: "factory-production-output", Action: "create", Quantity: 2, RequestID: "confirmation-a"}
	refs := 0
	submit := func(l *Ledger, check func(bizsim.Result) error) (bizsim.Result, error) {
		return l.ApplyBusinessAtConfirmed(code, bizsim.Scene{}, now, cmd, check, func() *BusinessConfirmation { refs++; return &ref })
	}
	assertPending := func(l *Ledger, who string, generation int, at time.Time, want ...string) {
		t.Helper()
		events, err := l.PendingBusinessCommits(who, generation, at, 24)
		if err != nil || !slices.Equal(events, want) {
			t.Fatalf("unexpected pending confirmations: got %d, expected %d: %v", len(events), len(want), err)
		}
	}
	rejected := errors.New("not admitted")
	if _, err := submit(a, func(bizsim.Result) error { return rejected }); err != rejected || refs != 0 {
		t.Fatal("admission failure not respected")
	}
	if _, err := a.ApplyBusinessAtConfirmed(code, bizsim.Scene{}, now, cmd, nil, func() *BusinessConfirmation { return nil }); err != ErrLedgerUnavailable {
		t.Fatal("missing confirmation did not abort the mutation")
	}
	assertPending(a, owner, 7, now)
	if r, err := submit(a, nil); err != nil || r.Status != 200 || r.Replayed || refs != 1 {
		t.Fatalf("initial commit: %v", err)
	}
	// A new instance must recover before any local outbox handoff.
	b := open(ledgerRealm)
	assertPending(b, owner, 7, now, ref.Event)
	assertPending(b, owner, 7, now.Add(time.Hour))
	assertPending(b, owner, 8, now)
	assertPending(b, other, 7, now)
	assertPending(open("different-tenant"), owner, 7, now)
	if r, err := submit(b, nil); err != nil || !r.Replayed || refs != 1 {
		t.Fatal("replay enqueued twice")
	}
	cmd.RequestID = "confirmation-b"
	if _, err := submit(b, nil); !errors.Is(err, ErrLedgerUnavailable) {
		t.Fatal("duplicate event must roll back the whole second write")
	}
	prior := ref.Event
	ref.Event = uuid.NewString()
	ref.At = now.Add(time.Millisecond)
	if r, err := submit(a, nil); err != nil || r.Status != 200 || r.Replayed {
		t.Fatal("failed commit consumed idempotency key")
	}
	assertPending(b, owner, 7, ref.At, prior, ref.Event)
	if err := b.AcknowledgeBusinessCommits(other, 7, []string{prior}); err != nil {
		t.Fatal("different owner ack:", err)
	}
	if err := b.AcknowledgeBusinessCommits(owner, 8, []string{prior}); err != nil {
		t.Fatal("different generation ack:", err)
	}
	assertPending(a, owner, 7, ref.At, prior, ref.Event)
	if err := b.AcknowledgeBusinessCommits(owner, 7, []string{prior}); err != nil {
		t.Fatal("first ack:", err)
	}
	assertPending(open(ledgerRealm), owner, 7, ref.At, ref.Event)
	if err := a.AcknowledgeBusinessCommits(owner, 7, []string{ref.Event}); err != nil {
		t.Fatal("second ack:", err)
	}
	assertPending(b, owner, 7, ref.At)
}
