package simflow

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/privatefile"
)

const ledgerRealm = "lab-a\x00run-1"

func ledgerPath(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "private")
	if err := privatefile.Mkdir(dir); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(dir, "simulation.db")
}

func testLedger(t *testing.T, path, realm string) *Ledger {
	t.Helper()
	l, err := OpenLedger(path, realm)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := l.Close(); err != nil {
			t.Error(err)
		}
	})
	return l
}

func createWorkspace(t *testing.T, l *Ledger) string {
	t.Helper()
	code, err := l.Create()
	if err != nil || !ValidLedgerCode(code) {
		t.Fatalf("create failed: %v", err)
	}
	return code
}

func ledgerApply(t *testing.T, l *Ledger, code string, c Command) Result {
	t.Helper()
	r, err := l.ApplyChecked(code, c, nil)
	if err != nil {
		t.Fatalf("%s: %v", c.Action, err)
	}
	return r
}

// A separate OS process must be able to commit while the parent is waiting
// for delivery. Supply the code through stdin, never argv or environment.
func TestLedgerProcess(t *testing.T) {
	cmd := Command{Action: "create", Item: "SKU-1001", Quantity: 3, RequestID: "cross-process"}
	if path := os.Getenv("SAHARA_SIMFLOW_TEST_DB"); path != "" {
		code, err := io.ReadAll(io.LimitReader(os.Stdin, 37))
		if err != nil || !ValidLedgerCode(string(code)) {
			t.Fatal("invalid child input")
		}
		l := testLedger(t, path, ledgerRealm)
		r := ledgerApply(t, l, string(code), cmd)
		if r.Status != 200 || r.Replayed {
			t.Fatalf("child write: %+v", r)
		}
		return
	}
	path := ledgerPath(t)
	l := testLedger(t, path, ledgerRealm)
	code := createWorkspace(t, l)
	previewed := 0
	r, err := l.ApplyChecked(code, cmd, func(r Result) error {
		previewed++
		if r.Status != 200 || r.Replayed {
			t.Fatal("unexpected preview")
		}
		child := exec.Command(os.Args[0], "-test.run=^TestLedgerProcess$")
		child.Env = append(os.Environ(), "SAHARA_SIMFLOW_TEST_DB="+path)
		child.Stdin = strings.NewReader(code)
		if out, err := child.CombinedOutput(); err != nil {
			t.Fatalf("child: %v: %s", err, out)
		}
		return nil
	})
	if !errors.Is(err, ErrLedgerConflict) || previewed != 1 || r.Status != 0 {
		t.Fatalf("stale write: %+v %v", r, err)
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	l = testLedger(t, path, ledgerRealm)
	if err := l.Open(code); err != nil {
		t.Fatal(err)
	}
	if r := ledgerApply(t, l, code, cmd); !r.Replayed || r.Order == nil || r.Order.ID != "ORD-0001" {
		t.Fatalf("replay: %+v", r)
	}
	cmd.Quantity++
	if r := ledgerApply(t, l, code, cmd); r.Code != "request_conflict" {
		t.Fatalf("changed request: %+v", r)
	}
	if r := ledgerApply(t, l, code, Command{Action: "list"}); len(r.Orders) != 1 || r.Items[0].Available != 21 || r.Items[0].Reserved != 3 {
		t.Fatalf("inventory: %+v", r)
	}
	if r := ledgerApply(t, l, code, Command{Action: "history"}); len(r.History) != 1 || r.History[0].Sequence != 1 {
		t.Fatalf("history: %+v", r)
	}
}

func TestLedgerIsolationAndDelivery(t *testing.T) {
	path := ledgerPath(t)
	l := testLedger(t, path, ledgerRealm)
	rejected := errors.New("rejected")
	if code, err := l.CreateChecked(func() error { return rejected }); code != "" || !errors.Is(err, rejected) {
		t.Fatal("creation was not rolled back")
	}
	var count int
	if l.db.QueryRow("SELECT count(*) FROM workspaces").Scan(&count) != nil || count != 0 {
		t.Fatal("pending workspace persisted")
	}
	code := createWorkspace(t, l)
	for _, realm := range []string{"lab-b\x00run-1", "lab-a\x00run-2"} {
		other := testLedger(t, path, realm)
		if !errors.Is(other.Check(code), ErrLedgerInvalid) {
			t.Fatal("workspace visible outside realm")
		}
	}
	for _, bad := range []string{"", code + "x", code[:35] + "\n", "sf2." + code[4:]} {
		if ValidLedgerCode(bad) || !errors.Is(l.Check(bad), ErrLedgerInvalid) {
			t.Fatal("accepted malformed code")
		}
	}
	cmd := Command{Action: "create", Item: "SKU-1002", Quantity: 2, RequestID: code}
	if _, err := l.ApplyChecked(code, cmd, func(Result) error { return rejected }); !errors.Is(err, rejected) {
		t.Fatal("callback error lost")
	}
	if r := ledgerApply(t, l, code, Command{Action: "history"}); len(r.History) != 0 {
		t.Fatal("rejection left a history entry")
	}
	cmd.Quantity = 4
	r, err := l.ApplyChecked(code, cmd, func(preview Result) error {
		if preview.Order == nil || preview.Replayed {
			t.Fatal("rejection left a receipt")
		}
		if r := ledgerApply(t, l, code, Command{Action: "list"}); len(r.Orders) != 0 {
			t.Fatal("write visible before delivery")
		}
		preview.Order.Quantity = 99
		preview.NextActions[0] = "corrupted"
		return nil
	})
	if err != nil || r.Order.Quantity != 4 || r.NextActions[0] == "corrupted" {
		t.Fatalf("preview alias: %+v %v", r, err)
	}
	if r := ledgerApply(t, l, createWorkspace(t, l), Command{Action: "list"}); len(r.Orders) != 0 {
		t.Fatal("two workspaces merged")
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil || bytes.Contains(data, []byte(code)) || bytes.Contains(data, []byte(ledgerRealm)) {
		t.Fatal("unexpected ledger plaintext or unreadable file")
	}
	l = testLedger(t, path, ledgerRealm)
	if r := ledgerApply(t, l, code, cmd); !r.Replayed || r.Order.Quantity != 4 {
		t.Fatal("receipt not restored")
	}
}

func TestLedgerRestartParity(t *testing.T) {
	path := ledgerPath(t)
	l := testLedger(t, path, ledgerRealm)
	code := createWorkspace(t, l)
	book := New()
	check := func(c Command) {
		t.Helper()
		want := book.Apply("scope", c)
		got := ledgerApply(t, l, code, c)
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("%s: got %+v want %+v", c.Action, got, want)
		}
	}
	create := Command{Action: "create", Item: "SKU-1001", Quantity: 5, RequestID: "original"}
	check(create)
	fail := Command{Action: "create", Item: "SKU-1001", Quantity: 20, RequestID: "unavailable"}
	check(fail)
	// Build the near-limit fixture in memory to avoid 125 separate fsyncs.
	s, version, err := l.load(code)
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i < maxReceipts-2; i++ {
		cmd := Command{Action: "update", ID: "ORD-0001", Revision: i, Quantity: 1 + i%3, RequestID: fmt.Sprint(i)}
		r := book.Apply("scope", cmd)
		if r.Status != 200 {
			t.Fatal("invalid fixture")
		}
		s.commit(ledgerCommand(cmd), r)
	}
	if err := l.save(l.key(code), version, s); err != nil {
		t.Fatal(err)
	}
	check(Command{Action: "update", ID: "ORD-0001", Revision: maxReceipts - 2, Quantity: 2, RequestID: "last"})
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	l = testLedger(t, path, ledgerRealm)
	check(create)
	check(fail)
	check(Command{Action: "history"})
	check(Command{Action: "list"})
	check(Command{Action: "cancel", ID: "ORD-0001", RequestID: "full"})
	check(Command{Action: "invalid"})
}

func TestLedgerPartialReceiptRestart(t *testing.T) {
	path := ledgerPath(t)
	l := testLedger(t, path, ledgerRealm)
	code := createWorkspace(t, l)
	receive := Command{Action: "receive", ID: "ORD-0001", Revision: 3, Quantity: 2, RequestID: "batch-one"}
	for _, cmd := range []Command{
		{Action: "create", Item: "SKU-1001", Quantity: 7, RequestID: "create"},
		{Action: "confirm", ID: "ORD-0001", Revision: 1, RequestID: "confirm"},
		{Action: "dispatch", ID: "ORD-0001", Revision: 2, RequestID: "dispatch"},
		receive,
	} {
		if r := ledgerApply(t, l, code, cmd); r.Status != 200 {
			t.Fatalf("%s: %+v", cmd.Action, r)
		}
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	l = testLedger(t, path, ledgerRealm)
	if r := ledgerApply(t, l, code, receive); !r.Replayed || r.Order.Received != 2 || r.Order.InTransit != 5 {
		t.Fatalf("lost receipt: %+v", r)
	}
	// A competing connection receives the next batch first. A stale return
	// must neither overwrite it nor consume the return's request ID.
	other := testLedger(t, path, ledgerRealm)
	ret := Command{Action: "return", ID: "ORD-0001", Revision: 4, RequestID: "return"}
	_, err := l.ApplyChecked(code, ret, func(Result) error {
		r := ledgerApply(t, other, code, Command{Action: "receive", ID: "ORD-0001", Revision: 4, Quantity: 1, RequestID: "batch-two"})
		if r.Status != 200 {
			t.Fatalf("second batch: %+v", r)
		}
		return nil
	})
	if !errors.Is(err, ErrLedgerConflict) {
		t.Fatal("accepted stale return")
	}
	ret.Revision++
	if r := ledgerApply(t, l, code, ret); r.Status != 200 || r.Order.Returned != 4 {
		t.Fatalf("return: %+v", r)
	}
	settle := Command{Action: "settle", ID: "ORD-0001", Revision: 6, RequestID: "settle"}
	if r := ledgerApply(t, other, code, settle); r.Status != 200 || r.Order.SettledCents != 3*1299 {
		t.Fatalf("settlement: %+v", r)
	}
	if r := ledgerApply(t, l, code, Command{Action: "list"}); r.Items[0].Available != 21 || r.Orders[0].State != "settled" {
		t.Fatalf("list: %+v", r)
	}
	if r := ledgerApply(t, l, code, Command{Action: "history"}); len(r.History) != 7 || r.History[6].Quantity != 3 {
		t.Fatalf("history: %+v", r)
	}
}

func TestLedgerTerminalReceipts(t *testing.T) {
	path := ledgerPath(t)
	l := testLedger(t, path, ledgerRealm)
	code := createWorkspace(t, l)
	// Prepare 31 finished orders and one awaiting settlement, with all
	// ordinary request slots occupied. Exercise the last write via SQLite.
	s := &session{}
	var first, last Command
	for i := 1; i <= maxOrders; i++ {
		item := "SKU-1001"
		if i > 24 {
			item = "SKU-1002"
		}
		id := fmt.Sprintf("ORD-%04d", i)
		for _, cmd := range []Command{
			{Action: "create", Item: item, Quantity: 1},
			{Action: "confirm", ID: id, Revision: 1},
			{Action: "dispatch", ID: id, Revision: 2},
			{Action: "receive", ID: id, Revision: 3, Quantity: 1},
			{Action: "settle", ID: id, Revision: 4},
		} {
			cmd.RequestID = id + "-" + cmd.Action
			if i == 1 && cmd.Action == "create" {
				first = cmd
			}
			if i == maxOrders && cmd.Action == "settle" {
				last = cmd
				break
			}
			c := ledgerCommand(cmd)
			r := s.preview(c)
			if r.Status != 200 {
				t.Fatalf("%s %s: %+v", id, cmd.Action, r)
			}
			s.commit(c, r)
		}
	}
	if err := l.save(l.key(code), 0, s); err != nil {
		t.Fatal(err)
	}
	if r := ledgerApply(t, l, code, last); r.Status != 200 || r.Replayed {
		t.Fatalf("last settlement: %+v", r)
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	l = testLedger(t, path, ledgerRealm)
	for _, cmd := range []Command{first, last} {
		if r := ledgerApply(t, l, code, cmd); r.Status != 200 || !r.Replayed {
			t.Fatalf("%s lost: %+v", cmd.Action, r)
		}
	}
	restored, _, err := l.load(code)
	if err != nil || len(restored.receipts) != maxReceipts+maxOrders || restored.sequence != 160 {
		t.Fatalf("full snapshot: %v", err)
	}
}

func TestLedgerReservedReceiptRestart(t *testing.T) {
	path := ledgerPath(t)
	l := testLedger(t, path, ledgerRealm)
	code := createWorkspace(t, l)
	s := &session{}
	seed := func(c Command, want string) {
		t.Helper()
		c = ledgerCommand(c)
		r := s.preview(c)
		if r.Code != want {
			t.Fatalf("seed %s: %+v", c.Action, r)
		}
		s.commit(c, r)
	}
	seed(Command{Action: "create", Item: "SKU-1001", Quantity: 2, RequestID: "new"}, "ok")
	seed(Command{Action: "confirm", ID: "ORD-0001", Revision: 1, RequestID: "confirm"}, "ok")
	seed(Command{Action: "dispatch", ID: "ORD-0001", Revision: 2, RequestID: "dispatch"}, "ok")
	bad := Command{Action: "receive", ID: "ORD-0001", Quantity: 3, Revision: 3}
	for i := 0; i < 124; i++ {
		bad.RequestID = fmt.Sprint(i)
		seed(bad, "insufficient_transit")
	}
	if err := l.save(l.key(code), 0, s); err != nil {
		t.Fatal(err)
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	l = testLedger(t, path, ledgerRealm)
	bad.RequestID = "0"
	if r := ledgerApply(t, l, code, bad); !r.Replayed || r.Code != "insufficient_transit" {
		t.Fatalf("lost conflict: %+v", r)
	}
	if r := ledgerApply(t, l, code, Command{Action: "list"}); r.ReceiptsRemaining != 1 || r.ReceiptsReserved != 1 || r.Orders[0].ReceiveMin != 2 {
		t.Fatalf("current minimum: %+v", r)
	}
	if r := ledgerApply(t, l, code, Command{Action: "history"}); r.History[2].Order.ReceiveMin != 1 {
		t.Fatalf("history changed: %+v", r)
	}
	bad.RequestID = "final"
	bad.Quantity = 1
	if r := ledgerApply(t, l, code, bad); r.Code != "receipt_limit" {
		t.Fatalf("spent reserve: %+v", r)
	}
	bad.Quantity = 2
	if r := ledgerApply(t, l, code, bad); r.Status != 200 || r.ReceiptsRemaining != 0 {
		t.Fatalf("full receipt: %+v", r)
	}
	if r := ledgerApply(t, l, code, Command{Action: "settle", ID: "ORD-0001", Revision: 4, RequestID: "done"}); r.Status != 200 {
		t.Fatalf("settle: %+v", r)
	}
}

func TestLedgerExpiryAndCapacity(t *testing.T) {
	l := testLedger(t, ledgerPath(t), ledgerRealm)
	now := time.Now().Truncate(time.Millisecond)
	l.now = func() time.Time { return now }
	code := createWorkspace(t, l)
	// Fill all but the final slot in one transaction.
	if _, err := l.db.Exec(`WITH RECURSIVE slots(n) AS
		(SELECT 1 UNION ALL SELECT n+1 FROM slots WHERE n<?)
		INSERT INTO workspaces SELECT randomblob(32),expires,version,snapshot,checksum FROM workspaces,slots`, maxSessions-2); err != nil {
		t.Fatal(err)
	}
	if got, err := l.CreateChecked(func() error { createWorkspace(t, l); return nil }); got != "" || !errors.Is(err, ErrLedgerCapacity) {
		t.Fatal("lost capacity race")
	}
	if _, err := l.Create(); !errors.Is(err, ErrLedgerCapacity) {
		t.Fatal("capacity not enforced")
	}
	now = now.Add(ledgerTTL - time.Millisecond)
	if l.Check(code) != nil {
		t.Fatal("expired early")
	}
	_, err := l.ApplyChecked(code, Command{Action: "create", Item: "SKU-1001", Quantity: 1}, func(Result) error { now = now.Add(time.Millisecond); return nil })
	if !errors.Is(err, ErrLedgerConflict) || !errors.Is(l.Check(code), ErrLedgerInvalid) {
		t.Fatal("expired write succeeded")
	}
	createWorkspace(t, l)
	var count int
	if l.db.QueryRow("SELECT count(*) FROM workspaces").Scan(&count) != nil || count != 1 {
		t.Fatal("expired data not purged")
	}
}

func TestLedgerRejectsBadState(t *testing.T) {
	path := ledgerPath(t)
	for _, bad := range []struct{ path, realm string }{{path, " "}, {"relative.db", ledgerRealm}, {filepath.Join(path, "file"), ledgerRealm}} {
		if _, err := OpenLedger(bad.path, bad.realm); !errors.Is(err, ErrLedgerUnavailable) {
			t.Fatal("accepted invalid configuration")
		}
	}
	if err := privatefile.WriteExclusive(path+"-wal", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenLedger(path, ledgerRealm); !errors.Is(err, ErrLedgerUnavailable) {
		t.Fatal("accepted orphan sidecar")
	}
	path = ledgerPath(t)
	l := testLedger(t, path, ledgerRealm)
	code := createWorkspace(t, l)
	if _, err := l.db.Exec("UPDATE workspaces SET snapshot=x'7b7d'"); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(l.Check(code), ErrLedgerUnavailable) {
		t.Fatal("accepted corrupted state")
	}
	if _, err := l.db.Exec("PRAGMA user_version=99"); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenLedger(path, ledgerRealm); !errors.Is(err, ErrLedgerUnavailable) {
		t.Fatal("accepted unknown version")
	}
}
