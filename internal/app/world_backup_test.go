package app

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/study"
	"github.com/Coff0xc/sahara/internal/world"
)

func TestWorldResourceBackupRestoreCLI(t *testing.T) {
	for _, domain := range []string{"purchase", "maintenance", "booking", "training", "print", "shipment"} {
		t.Run(domain, func(t *testing.T) {
			ctx := t.Context()
			root, err := privatefile.MkdirTemp(t.TempDir(), "resource-recovery-")
			if err != nil {
				t.Fatal(err)
			}
			state := filepath.Join(root, "source")
			artifact := filepath.Join(root, "business.snapshot")
			restored := filepath.Join(root, "restored")
			var spec any
			var first, continuation any
			var roles []world.LedgerRole
			var cli, resource, wrongResource, firstRole, nextRole string
			actors := []world.LedgerActorSpec{}
			tokens := map[string]string{}
			switch domain {
			case "shipment":
				cli, resource, wrongResource = "shipment", study.ShipmentResourceID, study.PurchaseResourceID
				example, steps := study.ShipmentExample("world-cli-backup")
				for _, actor := range example.Actors {
					roles = append(roles, actor.Role)
				}
				spec, first, continuation = example, steps[0].Command, steps[1].Command
				firstRole, nextRole = "buyer", "warehouse"
			case "purchase":
				cli, resource, wrongResource = "ledger", study.PurchaseResourceID, study.MaintenanceResourceID
				roles = []world.LedgerRole{world.LedgerBuyer, world.LedgerFinance, world.LedgerWarehouse, world.LedgerScheduler, world.LedgerAdmin, world.LedgerAuditor}
				firstRole, nextRole = "buyer", "buyer"
				first = world.LedgerCommand{ID: "cmd-backup-first", Action: world.LedgerDraft, OrderID: "order-first", ItemID: "item-paper", Units: 2, Deadline: 1800001000}
				continuation = world.LedgerCommand{ID: "cmd-backup-next", Action: world.LedgerSubmit, ExpectedWorldRevision: 1, OrderID: "order-first", ExpectedOrderRevision: 1}
			case "maintenance":
				cli, resource, wrongResource = "maintenance", study.MaintenanceResourceID, study.PurchaseResourceID
				roles = []world.LedgerRole{"requester", "planner", "technician", "verifier", world.LedgerScheduler, world.LedgerAdmin, world.LedgerAuditor}
				firstRole, nextRole = "requester", "planner"
				first = world.MaintenanceCommand{ID: "cmd-backup-first", Action: world.MaintenanceRequest, TicketID: "ticket-first", AssetID: "asset-facility", Kind: world.MaintenanceCorrective, Minutes: 5, Deadline: 1800001000}
				continuation = world.MaintenanceCommand{ID: "cmd-backup-next", Action: world.MaintenanceApprove, ExpectedWorldRevision: 1, TicketID: "ticket-first", ExpectedTicketRevision: 1}
			case "booking":
				cli, resource, wrongResource = "booking", study.BookingResourceID, study.PurchaseResourceID
				roles = []world.LedgerRole{world.BookingGuest, world.BookingReservation, world.BookingFrontdesk, world.BookingHousekeeping, world.LedgerScheduler, world.LedgerAdmin, world.LedgerAuditor}
				firstRole, nextRole = "guest", "reservation"
				first = world.BookingCommand{ID: "cmd-backup-first", Action: world.BookingRequest, BookingID: "booking-first", RoomID: "room-first", Arrival: 1800086400, Departure: 1800172800, Occupants: 1}
				continuation = world.BookingCommand{ID: "cmd-backup-next", Action: world.BookingConfirm, ExpectedWorldRevision: 1, BookingID: "booking-first", ExpectedBookingRevision: 1}
			case "training":
				cli, resource, wrongResource = "training", study.TrainingResourceID, study.PrintResourceID
				roles = []world.LedgerRole{world.TrainingLearner, world.TrainingRegistrar, world.TrainingInstructor, world.TrainingAssessor, world.LedgerScheduler, world.LedgerAdmin, world.LedgerAuditor}
				firstRole, nextRole = "learner", "registrar"
				first = world.TrainingCommand{ID: "cmd-backup-first", Action: world.TrainingRequest, EnrollmentID: "enrollment-first", CourseID: "course-first"}
				continuation = world.TrainingCommand{ID: "cmd-backup-next", Action: world.TrainingApprove, ExpectedWorldRevision: 1, EnrollmentID: "enrollment-first", ExpectedEnrollmentRevision: 1}
			case "print":
				cli, resource, wrongResource = "print", study.PrintResourceID, study.TrainingResourceID
				roles = []world.LedgerRole{world.PrintCustomer, world.PrintPlanner, world.PrintOperator, world.PrintQuality, world.PrintDispatch, world.LedgerScheduler, world.LedgerAdmin, world.LedgerAuditor}
				firstRole, nextRole = "customer", "planner"
				first = world.PrintCommand{ID: "cmd-backup-first", Action: world.PrintRequest, OrderID: "order-first", ProductID: "product-first", Units: 2, Deadline: 1800003600}
				continuation = world.PrintCommand{ID: "cmd-backup-next", Action: world.PrintApprove, ExpectedWorldRevision: 1, OrderID: "order-first", ExpectedOrderRevision: 1}
			}
			write := func(name string, value any) string {
				t.Helper()
				data, err := json.Marshal(value)
				if err != nil {
					t.Fatal(err)
				}
				path := filepath.Join(root, name)
				if err := privatefile.WriteExclusive(path, data); err != nil {
					t.Fatal(err)
				}
				return path
			}
			credentials := map[string]string{}
			for index, role := range roles {
				id := "actor-" + string(role)
				actor := world.LedgerActorSpec{ID: id, Role: role}
				actors = append(actors, actor)
				token := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{byte(index + 1)}, 32))
				tokens[id] = token
				credentials[string(role)] = write(id+".json", world.LedgerCredential{Actor: id, Token: token})
			}
			switch domain {
			case "purchase":
				spec = world.LedgerSpec{Version: world.LedgerVersion, WorldID: "world-cli-backup", Site: "synthetic", Clock: 1800000000, BudgetCents: 1000,
					Items: []world.LedgerItemSpec{{ID: "item-paper", OnHandUnits: 10, UnitCents: 100}}, Actors: actors}
			case "maintenance":
				maintenanceActors := []world.MaintenanceActorSpec{}
				for _, actor := range actors {
					m := world.MaintenanceActorSpec{LedgerActorSpec: actor}
					if actor.Role == "technician" {
						m.Trade = "facility"
					}
					maintenanceActors = append(maintenanceActors, m)
				}
				spec = world.MaintenanceSpec{Version: world.MaintenanceVersion, WorldID: "world-cli-backup", Site: "synthetic", Clock: 1800000000,
					Assets: []world.MaintenanceAssetSpec{{ID: "asset-facility", Trade: "facility", InspectionInterval: 86400}}, Actors: maintenanceActors}
			case "booking":
				bookingActors := []world.BookingActorSpec{}
				for _, actor := range actors {
					b := world.BookingActorSpec{LedgerActorSpec: actor}
					if actor.Role == world.BookingGuest {
						b.CreditCents = 20000
					}
					bookingActors = append(bookingActors, b)
				}
				spec = world.BookingSpec{Version: world.BookingVersion, WorldID: "world-cli-backup", Site: "synthetic", Clock: 1800000000,
					Rooms: []world.BookingRoomSpec{{ID: "room-first", Class: "standard", Capacity: 2, NightlyRateCents: 10000}}, Actors: bookingActors}
			case "training":
				spec = world.TrainingSpec{Version: world.TrainingVersion, WorldID: "world-cli-backup", Site: "synthetic", Clock: 1800000000, Actors: actors,
					Courses: []world.TrainingCourseSpec{{ID: "course-first", Capacity: 1, Starts: 1800003600, Ends: 1800007200, InstructorID: "actor-instructor", AssessorID: "actor-assessor", PassPercent: 70, Modules: []world.TrainingModuleSpec{{ID: "module-first", MinMinutes: 5}}}}}
			case "print":
				spec = world.PrintSpec{Version: world.PrintVersion, WorldID: "world-cli-backup", Site: "synthetic", Clock: 1800000000, Actors: actors,
					Materials: []world.PrintMaterialSpec{{ID: "material-paper", Sheets: 100}}, Products: []world.PrintProductSpec{{ID: "product-first", MaterialID: "material-paper", LineClass: "format-a", SheetsPerUnit: 2, MinutesPerUnit: 5}}, Lines: []world.PrintLineSpec{{ID: "line-first", Class: "format-a", OperatorID: "actor-operator"}}}
			}
			invoke := func(want error, args ...string) []byte {
				t.Helper()
				var output, diag bytes.Buffer
				err := Run(ctx, append([]string{"world"}, args...), &output, &diag)
				if !errors.Is(err, want) || want != nil && output.Len() > 0 {
					t.Fatalf("%v: %v, %s", args[:min(2, len(args))], err, diag.String())
				}
				for _, token := range tokens {
					if bytes.Contains(output.Bytes(), []byte(token)) || bytes.Contains(diag.Bytes(), []byte(token)) || err != nil && strings.Contains(err.Error(), token) {
						t.Fatal("credential leaked in CLI response")
					}
				}
				return output.Bytes()
			}
			invoke(nil, cli, "init", "--state-dir", state, "--spec", write("spec.json", spec), "--tokens", write("tokens.json", tokens))
			firstPath, continuationPath := write("first.json", first), write("continuation.json", continuation)
			firstReceipt := invoke(nil, cli, "apply", "--state-dir", state, "--credential", credentials[firstRole], "--command", firstPath)
			for _, database := range []string{"training-ledger.db", "printing-ledger.db", "shipment-ledger.db"} {
				for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
					invoke(world.ErrLedgerConflict, "resource", "backup", "--id", resource, "--state-dir", state, "--artifact", filepath.Join(state, database+suffix), "--credential", credentials["administrator"])
				}
			}
			before := invoke(nil, cli, "verify", "--state-dir", state, "--credential", credentials["auditor"])
			backupArgs := []string{"resource", "backup", "--id", resource, "--state-dir", state, "--artifact", artifact, "--credential"}
			invoke(world.ErrLedgerPermission, append(backupArgs, credentials["auditor"])...)
			if _, err := os.Lstat(artifact); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("unauthorized backup created artifact")
			}
			var backup world.DomainBackupReceipt
			if err := json.Unmarshal(invoke(nil, append(backupArgs, credentials["administrator"])...), &backup); err != nil || backup.Verification.Revision != 1 {
				t.Fatal("CLI backup receipt", err)
			}
			data, err := os.ReadFile(artifact)
			if err != nil {
				t.Fatal(err)
			}
			sha := sha256.Sum256(data)
			pin := hex.EncodeToString(sha[:])
			if pin != backup.ArtifactSHA256 || int64(len(data)) != backup.ArtifactBytes {
				t.Fatal("CLI backup digest differed from independent file hash")
			}
			for _, token := range tokens {
				if bytes.Contains(data, []byte(token)) {
					t.Fatal("plaintext credentials in snapshot")
				}
			}
			restoreArgs := func(id, digest, role string) []string {
				return []string{"resource", "restore", "--id", id, "--state-dir", restored, "--artifact", artifact, "--credential", credentials[role], "--sha256", digest}
			}
			invoke(world.ErrLedgerIntegrity, restoreArgs(resource, strings.Repeat("0", 64), "administrator")...)
			invoke(world.ErrLedgerIntegrity, restoreArgs(wrongResource, pin, "administrator")...)
			invoke(world.ErrLedgerPermission, restoreArgs(resource, pin, "auditor")...)
			if _, err := os.Lstat(restored); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("rejected restore published a world")
			}
			var restore world.DomainBackupReceipt
			if err := json.Unmarshal(invoke(nil, restoreArgs(resource, pin, "administrator")...), &restore); err != nil || restore.Verification != backup.Verification {
				t.Fatal("CLI restore did not reproduce backup", err)
			}
			invoke(world.ErrLedgerConflict, restoreArgs(resource, pin, "administrator")...)
			if verified := invoke(nil, cli, "verify", "--state-dir", restored, "--credential", credentials["auditor"]); !bytes.Equal(verified, before) {
				t.Fatal("CLI independent verification of restored state differs")
			}
			if replay := invoke(nil, cli, "apply", "--state-dir", restored, "--credential", credentials[firstRole], "--command", firstPath); !bytes.Equal(replay, firstReceipt) {
				t.Fatal("CLI restored operation identity was not durable")
			}
			invoke(nil, cli, "apply", "--state-dir", restored, "--credential", credentials[nextRole], "--command", continuationPath)
			var final world.LedgerVerification
			if err := json.Unmarshal(invoke(nil, cli, "verify", "--state-dir", restored, "--credential", credentials["auditor"]), &final); err != nil || final.Revision != 2 {
				t.Fatal("CLI restored world could not continue", final, err)
			}
			if source := invoke(nil, cli, "verify", "--state-dir", state, "--credential", credentials["auditor"]); !bytes.Equal(source, before) {
				t.Fatal("CLI restore changed source world")
			}
		})
	}
}
