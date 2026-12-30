package world

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/Coff0xc/sahara/internal/privatefile"
)

func domainBackupTestRoot(t *testing.T) string {
	t.Helper()
	root, err := privatefile.MkdirTemp(t.TempDir(), "backup-")
	if err != nil {
		t.Fatal(err)
	}
	return root
}

func independentBackupDigest(t *testing.T, path string) (string, []byte) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:]), data
}

func absentBackupPath(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("rejected operation created path %s", filepath.Base(path))
	}
}

func assertNoBackupStages(t *testing.T, root string) {
	t.Helper()
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".domain-backup-") || strings.HasPrefix(e.Name(), ".domain-restore-") {
			t.Fatal("private temporary snapshot was not cleaned")
		}
	}
}

func assertBackupPrivate(t *testing.T, root, artifact string, receipt DomainBackupReceipt, tokens map[string]string) (string, []byte) {
	t.Helper()
	if err := privatefile.CheckDirectory(root); err != nil {
		t.Fatal(err)
	}
	info, err := privatefile.StatRegular(artifact)
	if err != nil || info.Size() != receipt.ArtifactBytes {
		t.Fatal("snapshot file was not private or size differs", err)
	}
	digest, data := independentBackupDigest(t, artifact)
	if len(data) == 0 || digest != receipt.ArtifactSHA256 || receipt.Operation != "backup" || receipt.Version != 1 {
		t.Fatal("snapshot receipt did not bind exact standalone bytes")
	}
	metadata, err := json.Marshal(receipt)
	if err != nil {
		t.Fatal(err)
	}
	for _, token := range tokens {
		if bytes.Contains(data, []byte(token)) || bytes.Contains(metadata, []byte(token)) {
			t.Fatal("plaintext credential escaped into artifact or receipt")
		}
	}
	if err := noDomainBackupFiles(artifact, false); err != nil {
		t.Fatal("snapshot has companion files", err)
	}
	return digest, data
}

func TestDomainPurchaseBackupRestoresVersionIdentityAndBusinessContinuation(t *testing.T) {
	ctx := t.Context()
	ledger, stateDir, tokens := createLedgerFixture(t)
	root := domainBackupTestRoot(t)
	admin, auditor := credential(tokens, "administrator"), credential(tokens, "auditor")
	draft := LedgerCommand{ID: "cmd-draft-backup", Action: LedgerDraft, OrderID: "order-backup", ItemID: "item-paper", Units: 3, Deadline: 1800003600}
	first, err := ledger.Apply(ctx, credential(tokens, "buyer"), draft)
	if err != nil {
		t.Fatal(err)
	}
	commands := []struct {
		actor   string
		command LedgerCommand
	}{
		{"buyer", LedgerCommand{ID: "cmd-submit-backup", Action: LedgerSubmit, ExpectedWorldRevision: 1, OrderID: "order-backup", ExpectedOrderRevision: 1}},
		{"finance", LedgerCommand{ID: "cmd-approved-backup", Action: LedgerApprove, ExpectedWorldRevision: 2, OrderID: "order-backup", ExpectedOrderRevision: 2}},
		{"administrator", LedgerCommand{ID: "cmd-revoked-backup", Action: LedgerRevoke, ExpectedWorldRevision: 3, TargetActor: "actor-buyer-other"}},
	}
	for _, step := range commands {
		if _, err := ledger.Apply(ctx, credential(tokens, step.actor), step.command); err != nil {
			t.Fatal(err)
		}
	}
	before, err := ledger.Verify(ctx, auditor)
	if err != nil || before.Revision != 4 {
		t.Fatal("unexpected checkpoint", before, err)
	}
	artifact := filepath.Join(root, "purchase.db")
	for _, rejected := range []LedgerCredential{auditor, credential(tokens, "buyer"), {Actor: admin.Actor, Token: auditor.Token}} {
		if _, err := BackupPurchaseWorld(ctx, stateDir, artifact, rejected); !errors.Is(err, ErrLedgerPermission) {
			t.Fatal("non-admin or bad credential backed up a world", err)
		}
		absentBackupPath(t, artifact)
	}
	backup, err := BackupPurchaseWorld(ctx, stateDir, artifact, admin)
	if err != nil || backup.Verification != before || backup.Domain != "purchase" {
		t.Fatal("actual backup differs from source checkpoint", backup, err)
	}
	pin, data := assertBackupPrivate(t, root, artifact, backup, tokens)
	if _, err := BackupPurchaseWorld(ctx, stateDir, artifact, admin); !errors.Is(err, ErrLedgerConflict) {
		t.Fatal("existing backup replaced or not refused", err)
	}
	if digest, still := independentBackupDigest(t, artifact); digest != pin || !bytes.Equal(still, data) {
		t.Fatal("rejected backup changed original bytes")
	}
	if _, err := BackupPurchaseWorld(ctx, stateDir, filepath.Join(stateDir, maintenanceDatabase), admin); !errors.Is(err, ErrLedgerConflict) {
		t.Fatal("backup could acquire another live domain filename", err)
	}
	_, _, trainingDir, _ := trainingFixture(t)
	_, _, printingDir, _ := printFixture(t)
	for _, unsafe := range []string{
		filepath.Join(stateDir, trainingDatabase+"-journal"), filepath.Join(stateDir, printDatabase+"-journal"),
		filepath.Join(trainingDir, trainingDatabase+"-journal"), filepath.Join(printingDir, printDatabase+"-journal"),
		filepath.Join(stateDir, shipmentDatabase+"-wal"), filepath.Join(trainingDir, shipmentDatabase+"-journal"),
	} {
		absentBackupPath(t, unsafe)
		if _, err := BackupPurchaseWorld(ctx, stateDir, unsafe, admin); !errors.Is(err, ErrLedgerConflict) {
			t.Fatal("backup could occupy another domain's absent sidecar path", err)
		}
		absentBackupPath(t, unsafe)
	}
	allocate := LedgerCommand{ID: "cmd-allocate-backup", Action: LedgerAllocate, ExpectedWorldRevision: 4, OrderID: "order-backup", ExpectedOrderRevision: 3}
	receive := LedgerCommand{ID: "cmd-receive-backup", Action: LedgerReceive, ExpectedWorldRevision: 5, OrderID: "order-backup", ExpectedOrderRevision: 4}
	for _, command := range []LedgerCommand{allocate, receive} {
		if _, err := ledger.Apply(ctx, credential(tokens, "warehouse"), command); err != nil {
			t.Fatal(err)
		}
	}
	newWorld := filepath.Join(root, "restored-purchase")
	for _, attempt := range []struct {
		pin  string
		cred LedgerCredential
		want error
	}{
		{strings.Repeat("0", 64), admin, ErrLedgerIntegrity},
		{strings.ToUpper(pin), admin, ErrLedgerRule},
		{pin, auditor, ErrLedgerPermission},
		{pin, LedgerCredential{Actor: admin.Actor, Token: auditor.Token}, ErrLedgerPermission},
	} {
		if _, err := RestorePurchaseWorld(ctx, newWorld, artifact, attempt.pin, attempt.cred); !errors.Is(err, attempt.want) {
			t.Fatal("restore did not enforce pin or administrator", err)
		}
		absentBackupPath(t, newWorld)
	}
	if _, err := RestoreMaintenanceWorld(ctx, newWorld, artifact, pin, admin); !errors.Is(err, ErrLedgerIntegrity) {
		t.Fatal("purchase artifact opened as maintenance", err)
	}
	absentBackupPath(t, newWorld)
	ctxCanceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := RestorePurchaseWorld(ctxCanceled, newWorld, artifact, pin, admin); !errors.Is(err, context.Canceled) {
		t.Fatal("canceled restore created state", err)
	}
	absentBackupPath(t, newWorld)
	restored, err := RestorePurchaseWorld(ctx, newWorld, artifact, pin, admin)
	if err != nil || restored.Verification != before || restored.Operation != "restore" || restored.ArtifactSHA256 != pin {
		t.Fatal("restored checkpoint receipt", restored, err)
	}
	if err := privatefile.CheckDirectory(newWorld); err != nil {
		t.Fatal(err)
	}
	if recoveredDigest, _ := independentBackupDigest(t, filepath.Join(newWorld, ledgerDatabase)); recoveredDigest != pin {
		t.Fatal("restored database differs from externally pinned bytes")
	}
	recovered, err := OpenLedger(ctx, newWorld)
	if err != nil {
		t.Fatal(err)
	}
	defer recovered.Close()
	verified, err := recovered.Verify(ctx, auditor)
	if err != nil || verified != before {
		t.Fatal("restored auditor could not independently rebuild", verified, err)
	}
	snapshot, err := recovered.Snapshot(ctx, auditor)
	if err != nil || snapshot.Revision != 4 || snapshot.Budget.ReservedCents != 300 || snapshot.Budget.SpentCents != 0 || snapshot.Orders[0].Status != OrderApproved {
		t.Fatal("restored live state did not match checkpoint", snapshot, err)
	}
	if _, err := recovered.Snapshot(ctx, credential(tokens, "buyer-other")); !errors.Is(err, ErrLedgerPermission) {
		t.Fatal("restoration re-enabled revoked identity", err)
	}
	if replay, err := recovered.Apply(ctx, credential(tokens, "buyer"), draft); err != nil || !reflect.DeepEqual(replay, first) {
		t.Fatal("restored credential/idempotency index did not preserve original receipt", err)
	}
	if _, err := recovered.Apply(ctx, credential(tokens, "buyer"), allocate); !errors.Is(err, ErrLedgerPermission) {
		t.Fatal("restore bypassed warehouse role", err)
	}
	for _, command := range []LedgerCommand{allocate, receive} {
		if _, err := recovered.Apply(ctx, credential(tokens, "warehouse"), command); err != nil {
			t.Fatal("restored world could not continue normal business", err)
		}
	}
	final, err := recovered.Snapshot(ctx, auditor)
	if err != nil || final.Revision != 6 || final.Budget.SpentCents != 300 || final.Items[0].OnHandUnits != 7 || final.Orders[0].Status != OrderReceived {
		t.Fatal("restored actual business continuation", final, err)
	}
	if _, err := RestorePurchaseWorld(ctx, newWorld, artifact, pin, admin); !errors.Is(err, ErrLedgerConflict) {
		t.Fatal("restore overwrote existing active world", err)
	}
	if still, err := recovered.Snapshot(ctx, auditor); err != nil || !reflect.DeepEqual(still, final) {
		t.Fatal("rejected restore changed world", err)
	}
	assertNoBackupStages(t, root)
}

func TestDomainMaintenanceBackupRestoresInProgressWorkAndRoleChecks(t *testing.T) {
	ctx := t.Context()
	ledger, stateDir, tokens := maintenanceFixture(t)
	root := domainBackupTestRoot(t)
	admin, auditor := credential(tokens, "administrator"), credential(tokens, "auditor")
	now := int64(1800000000)
	steps := []struct {
		actor   string
		command MaintenanceCommand
	}{
		{"requester", MaintenanceCommand{ID: "cmd-repair-request", Action: MaintenanceRequest, TicketID: "ticket-one", AssetID: "asset-a", Kind: MaintenanceCorrective, Minutes: 5, Deadline: now + 3600}},
		{"planner", MaintenanceCommand{ID: "cmd-repair-approve", Action: MaintenanceApprove, ExpectedWorldRevision: 1, TicketID: "ticket-one", ExpectedTicketRevision: 1}},
		{"planner", MaintenanceCommand{ID: "cmd-repair-schedule", Action: MaintenanceSchedule, ExpectedWorldRevision: 2, TicketID: "ticket-one", ExpectedTicketRevision: 2, TechnicianID: "actor-technician", Start: now}},
		{"technician", MaintenanceCommand{ID: "cmd-repair-start", Action: MaintenanceStart, ExpectedWorldRevision: 3, TicketID: "ticket-one", ExpectedTicketRevision: 3}},
	}
	for _, entry := range steps {
		if _, err := ledger.Apply(ctx, credential(tokens, entry.actor), entry.command); err != nil {
			t.Fatal(err)
		}
	}
	checkpoint, err := ledger.Verify(ctx, auditor)
	if err != nil || checkpoint.Revision != 4 {
		t.Fatal(checkpoint, err)
	}
	artifact := filepath.Join(root, "maintenance.snapshot")
	backup, err := BackupMaintenanceWorld(ctx, stateDir, artifact, admin)
	if err != nil || backup.Verification != checkpoint || backup.Domain != "maintenance" {
		t.Fatal("maintenance backup receipt", backup, err)
	}
	pin, _ := assertBackupPrivate(t, root, artifact, backup, tokens)
	newWorld := filepath.Join(root, "restored-maintenance")
	if _, err := RestorePurchaseWorld(ctx, newWorld, artifact, pin, admin); !errors.Is(err, ErrLedgerIntegrity) {
		t.Fatal("maintenance snapshot accepted in procurement system", err)
	}
	absentBackupPath(t, newWorld)
	if _, err := RestoreMaintenanceWorld(ctx, newWorld, artifact, pin, auditor); !errors.Is(err, ErrLedgerPermission) {
		t.Fatal("read-only auditor was allowed to restore", err)
	}
	absentBackupPath(t, newWorld)
	if restore, err := RestoreMaintenanceWorld(ctx, newWorld, artifact, pin, admin); err != nil || restore.Verification != checkpoint {
		t.Fatal("maintenance restore", restore, err)
	}
	recovered, err := OpenMaintenance(ctx, newWorld)
	if err != nil {
		t.Fatal(err)
	}
	defer recovered.Close()
	state, err := recovered.Snapshot(ctx, auditor)
	if err != nil || state.Revision != 4 || state.Assets[0].Serviceable || state.Tickets[0].Status != MaintenanceActive {
		t.Fatal("actual maintenance booking state lost", state, err)
	}
	if _, err := recovered.Apply(ctx, credential(tokens, "scheduler"), MaintenanceCommand{ID: "cmd-repair-elapsed", Action: MaintenanceAdvance, ExpectedWorldRevision: 4, AdvanceTo: now + 300}); err != nil {
		t.Fatal(err)
	}
	if _, err := recovered.Apply(ctx, credential(tokens, "technician"), MaintenanceCommand{ID: "cmd-repair-finished", Action: MaintenanceFinish, ExpectedWorldRevision: 5, TicketID: "ticket-one", ExpectedTicketRevision: 4, WorkMinutes: 5}); err != nil {
		t.Fatal(err)
	}
	accept := MaintenanceCommand{ID: "cmd-repair-reviewed", Action: MaintenanceAccept, ExpectedWorldRevision: 6, TicketID: "ticket-one", ExpectedTicketRevision: 5}
	if _, err := recovered.Apply(ctx, credential(tokens, "technician"), accept); !errors.Is(err, ErrLedgerPermission) {
		t.Fatal("restored actor self-approved work", err)
	}
	if _, err := recovered.Apply(ctx, credential(tokens, "verifier"), accept); err != nil {
		t.Fatal(err)
	}
	final, err := recovered.Snapshot(ctx, auditor)
	if err != nil || final.Revision != 7 || !final.Assets[0].Serviceable || final.Assets[0].CompletedJobs != 1 || final.Tickets[0].Status != MaintenanceCompleted {
		t.Fatal("restored maintenance workflow failed", final, err)
	}
	if source, err := ledger.Snapshot(ctx, auditor); err != nil || !reflect.DeepEqual(source, state) {
		t.Fatal("restored world changed original maintenance authority", err)
	}
	assertNoBackupStages(t, root)
}

func TestDomainBookingBackupPreservesOccupiedRoomCreditAndCheckout(t *testing.T) {
	ctx := t.Context()
	ledger, spec, stateDir, tokens := bookingFixture(t)
	root := domainBackupTestRoot(t)
	admin, auditor := credential(tokens, "administrator"), credential(tokens, "auditor")
	arrival := spec.Clock + bookingNightSeconds
	departure := arrival + 2*bookingNightSeconds
	request := BookingCommand{ID: "cmd-reservation-backup", Action: BookingRequest, BookingID: "booking-stay", RoomID: "room-a", Arrival: arrival, Departure: departure, Occupants: 2}
	first, err := ledger.Apply(ctx, credential(tokens, "guest"), request)
	if err != nil {
		t.Fatal(err)
	}
	steps := []struct {
		actor   string
		command BookingCommand
	}{
		{"reservation", BookingCommand{ID: "cmd-confirm-backup", Action: BookingConfirm, ExpectedWorldRevision: 1, BookingID: "booking-stay", ExpectedBookingRevision: 1}},
		{"scheduler", BookingCommand{ID: "cmd-arrival-backup", Action: BookingAdvance, ExpectedWorldRevision: 2, AdvanceTo: arrival}},
		{"frontdesk", BookingCommand{ID: "cmd-checkin-backup", Action: BookingCheckIn, ExpectedWorldRevision: 3, BookingID: "booking-stay", ExpectedBookingRevision: 2}},
	}
	for _, step := range steps {
		if _, err := ledger.Apply(ctx, credential(tokens, step.actor), step.command); err != nil {
			t.Fatal(err)
		}
	}
	checkpoint, err := ledger.Verify(ctx, auditor)
	if err != nil || checkpoint.Revision != 4 {
		t.Fatal("unexpected occupied checkpoint", checkpoint, err)
	}
	artifact := filepath.Join(root, "booking.snapshot")
	backup, err := BackupBookingWorld(ctx, stateDir, artifact, admin)
	if err != nil || backup.Verification != checkpoint || backup.Domain != "booking" {
		t.Fatal("booking backup", backup, err)
	}
	pin, _ := assertBackupPrivate(t, root, artifact, backup, tokens)
	target := filepath.Join(root, "restored-booking")
	if _, err := RestorePurchaseWorld(ctx, target, artifact, pin, admin); !errors.Is(err, ErrLedgerIntegrity) {
		t.Fatal("hotel state misclassified as purchasing", err)
	}
	if _, err := RestoreMaintenanceWorld(ctx, target, artifact, pin, admin); !errors.Is(err, ErrLedgerIntegrity) {
		t.Fatal("hotel state misclassified as maintenance", err)
	}
	absentBackupPath(t, target)
	if restore, err := RestoreBookingWorld(ctx, target, artifact, pin, admin); err != nil || restore.Verification != checkpoint {
		t.Fatal("restored booking verification differs", restore, err)
	}
	recovered, err := OpenBooking(ctx, target)
	if err != nil {
		t.Fatal(err)
	}
	defer recovered.Close()
	state, err := recovered.Snapshot(ctx, auditor)
	if err != nil {
		t.Fatal(err)
	}
	guest := state.Actors[state.actorIndex("actor-guest")]
	if state.Revision != 4 || state.Bookings[0].Status != BookingCheckedIn || state.Rooms[0].Condition != BookingRoomOccupied || guest.HeldCents != 20000 || guest.SpentCents != 0 {
		t.Fatal("occupied room or guest credit was lost", state)
	}
	if retry, err := recovered.Apply(ctx, credential(tokens, "guest"), request); err != nil || !reflect.DeepEqual(retry, first) {
		t.Fatal("restored booking idempotency failed", err)
	}
	if _, err := recovered.Apply(ctx, credential(tokens, "scheduler"), BookingCommand{ID: "cmd-departure-backup", Action: BookingAdvance, ExpectedWorldRevision: 4, AdvanceTo: departure}); err != nil {
		t.Fatal(err)
	}
	checkout := BookingCommand{ID: "cmd-checkout-backup", Action: BookingCheckOut, ExpectedWorldRevision: 5, BookingID: "booking-stay", ExpectedBookingRevision: 3}
	if _, err := recovered.Apply(ctx, credential(tokens, "guest"), checkout); !errors.Is(err, ErrLedgerPermission) {
		t.Fatal("guest acquired front desk authority after restore", err)
	}
	if _, err := recovered.Apply(ctx, credential(tokens, "frontdesk"), checkout); err != nil {
		t.Fatal(err)
	}
	dirty, err := recovered.Snapshot(ctx, auditor)
	if err != nil || dirty.Rooms[0].Condition != BookingRoomDirty || dirty.Bookings[0].Status != BookingCompleted || dirty.Bookings[0].ChargedCents != 20000 {
		t.Fatal("checkout did not settle held credits or mark room dirty", dirty, err)
	}
	if _, err := recovered.Apply(ctx, credential(tokens, "housekeeping"), BookingCommand{ID: "cmd-clean-backup", Action: BookingCleanRoom, ExpectedWorldRevision: 6, RoomID: "room-a", ExpectedRoomRevision: dirty.Rooms[0].Revision}); err != nil {
		t.Fatal(err)
	}
	final, err := recovered.Snapshot(ctx, auditor)
	if err != nil || final.Revision != 7 || final.Rooms[0].Condition != BookingRoomClean || final.Actors[final.actorIndex("actor-guest")].HeldCents != 0 || final.Actors[final.actorIndex("actor-guest")].SpentCents != 20000 {
		t.Fatal("restored checkout and cleaning did not finish", final, err)
	}
	if source, err := ledger.Snapshot(ctx, auditor); err != nil || !reflect.DeepEqual(source, state) {
		t.Fatal("recovered lodging state changed original occupied world", err)
	}
	assertNoBackupStages(t, root)
}

func TestDomainBackupRejectsCorruptLayoutsHistoryAndCompanions(t *testing.T) {
	ctx := t.Context()
	ledger, stateDir, tokens := createLedgerFixture(t)
	root := domainBackupTestRoot(t)
	admin := credential(tokens, "administrator")
	for n := int64(0); n < 2; n++ {
		if _, err := ledger.Apply(ctx, credential(tokens, "scheduler"), LedgerCommand{ID: fmt.Sprintf("cmd-clock-%d", n), Action: LedgerAdvance, ExpectedWorldRevision: n, AdvanceTo: 1800000001 + n}); err != nil {
			t.Fatal(err)
		}
	}
	artifact := filepath.Join(root, "original.db")
	if _, err := BackupPurchaseWorld(ctx, stateDir, artifact, admin); err != nil {
		t.Fatal(err)
	}
	pin, data := independentBackupDigest(t, artifact)
	for _, mutation := range []struct {
		name string
		sql  string
	}{
		{"layout", "CREATE TABLE unexpected_table (value TEXT)"},
		{"history", "UPDATE ledger_events SET event=json_set(CAST(event AS TEXT),'$.observed_at_unix_nanoseconds',1) WHERE seq=1"},
		{"incomplete", "DELETE FROM ledger_events WHERE seq=1"},
	} {
		path := filepath.Join(root, mutation.name+".db")
		if err := privatefile.WriteExclusive(path, data); err != nil {
			t.Fatal(err)
		}
		db, err := openLedgerDB(ctx, path)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.ExecContext(ctx, mutation.sql); err != nil {
			db.Close()
			t.Fatal(err)
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
		wrongPin, _ := independentBackupDigest(t, path)
		target := filepath.Join(root, "restore-"+mutation.name)
		if wrongPin == pin {
			t.Fatal("test mutation did not change SQLite bytes")
		}
		if _, err := RestorePurchaseWorld(ctx, target, path, wrongPin, admin); !errors.Is(err, ErrLedgerIntegrity) {
			t.Fatal("pinned but invalid domain snapshot accepted", mutation.name, err)
		}
		absentBackupPath(t, target)
	}
	if err := privatefile.WriteExclusive(artifact+"-wal", []byte("orphan fixture")); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(root, "restore-companion")
	if _, err := RestorePurchaseWorld(ctx, target, artifact, pin, admin); err == nil {
		t.Fatal("unexpected SQLite companion accepted")
	}
	absentBackupPath(t, target)
	if err := os.Remove(artifact + "-wal"); err != nil {
		t.Fatal(err)
	}
	if _, err := ledger.db.ExecContext(ctx, "UPDATE ledger_events SET event=json_set(CAST(event AS TEXT),'$.observed_at_unix_nanoseconds',1) WHERE seq=1"); err != nil {
		t.Fatal(err)
	}
	badBackup := filepath.Join(root, "corrupted-live-backup.db")
	if _, err := BackupPurchaseWorld(ctx, stateDir, badBackup, admin); !errors.Is(err, ErrLedgerIntegrity) {
		t.Fatal("backup copied corrupted earlier history", err)
	}
	absentBackupPath(t, badBackup)
	assertNoBackupStages(t, root)
}

func TestDomainBackupConcurrentWriterAndCompetingRestores(t *testing.T) {
	ctx := t.Context()
	ledger, stateDir, tokens := createLedgerFixture(t)
	root := domainBackupTestRoot(t)
	admin, auditor := credential(tokens, "administrator"), credential(tokens, "auditor")
	writer, err := OpenLedger(ctx, stateDir)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	var events []LedgerEvent
	first, err := writer.Apply(ctx, credential(tokens, "scheduler"), LedgerCommand{ID: "cmd-clock-initial", Action: LedgerAdvance, AdvanceTo: 1800000001})
	if err != nil {
		t.Fatal(err)
	}
	events = append(events, first)
	start, done := make(chan struct{}), make(chan error, 1)
	go func() {
		<-start
		for n := int64(1); n <= 16; n++ {
			event, err := writer.Apply(ctx, credential(tokens, "scheduler"), LedgerCommand{ID: fmt.Sprintf("cmd-clock-concurrent-%d", n), Action: LedgerAdvance, ExpectedWorldRevision: n, AdvanceTo: 1800000001 + n})
			if err != nil {
				done <- err
				return
			}
			events = append(events, event)
		}
		done <- nil
	}()
	artifact := filepath.Join(root, "concurrent.db")
	close(start)
	backup, backupErr := BackupPurchaseWorld(ctx, stateDir, artifact, admin)
	if writerErr := <-done; writerErr != nil || backupErr != nil {
		t.Fatal("simultaneous writer and backup", writerErr, backupErr)
	}
	if backup.Verification.Revision < 1 || backup.Verification.Revision > int64(len(events)) || backup.Verification.HeadSHA256 != events[backup.Verification.Revision-1].SHA256 {
		t.Fatal("backup is not a complete committed history prefix", backup.Verification)
	}
	if final, err := ledger.Verify(ctx, auditor); err != nil || final.Revision != 17 {
		t.Fatal("backup altered source authority", final, err)
	}
	pin, _ := independentBackupDigest(t, artifact)
	target := filepath.Join(root, "competed-restore")
	var wg sync.WaitGroup
	results := make(chan error, 2)
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			restored, err := RestorePurchaseWorld(ctx, target, artifact, pin, admin)
			if err == nil && restored.Verification != backup.Verification {
				err = errors.New("competing restore returned another checkpoint")
			}
			results <- err
		}()
	}
	wg.Wait()
	close(results)
	var won, conflicted int
	for err := range results {
		switch {
		case err == nil:
			won++
		case errors.Is(err, ErrLedgerConflict):
			conflicted++
		default:
			t.Fatal(err)
		}
	}
	if won != 1 || conflicted != 1 {
		t.Fatal("competing restores replaced a world", won, conflicted)
	}
	recovered, err := OpenLedger(ctx, target)
	if err != nil {
		t.Fatal(err)
	}
	defer recovered.Close()
	history, err := recovered.History(ctx, auditor, 0, 100)
	if err != nil || !reflect.DeepEqual(history, events[:backup.Verification.Revision]) {
		t.Fatal("restored history is not the actual source's committed prefix", err)
	}
	verified, err := recovered.Verify(ctx, auditor)
	if err != nil || verified != backup.Verification {
		t.Fatal("restored concurrent snapshot did not reproduce history", verified, err)
	}
	assertNoBackupStages(t, root)
}
