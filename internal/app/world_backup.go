package app

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"

	"github.com/Coff0xc/sahara/internal/study"
	"github.com/Coff0xc/sahara/internal/world"
)

const worldBackupUsage = "world resource backup|restore --id RESOURCE --state-dir DIR --artifact FILE --credential PRIVATE_JSON (restore also requires --sha256 DIGEST)"

func runWorldBackup(ctx context.Context, args []string, stdout io.Writer) error {
	if len(args) == 0 || args[0] != "backup" && args[0] != "restore" {
		return errors.New(worldBackupUsage)
	}
	operation := args[0]
	flags := flag.NewFlagSet("world resource "+operation, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	id := flags.String("id", "", "registered local business application ID")
	state := flags.String("state-dir", "", "existing private world for backup or new world directory for restore")
	artifact := flags.String("artifact", "", "private standalone SQLite snapshot")
	credentialPath := flags.String("credential", "", "private synthetic administrator credential document")
	var digest string
	if operation == "restore" {
		flags.StringVar(&digest, "sha256", "", "independently verified lowercase snapshot SHA-256")
	}
	if err := flags.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			_, err = fmt.Fprintln(stdout, worldBackupUsage)
			return err
		}
		return errors.New(worldBackupUsage)
	}
	if flags.NArg() != 0 || *id == "" || *state == "" || *artifact == "" || *credentialPath == "" || operation == "restore" && digest == "" {
		return errors.New(worldBackupUsage)
	}
	switch *id {
	case study.PurchaseResourceID, study.MaintenanceResourceID, study.BookingResourceID, study.TrainingResourceID, study.PrintResourceID, study.ShipmentResourceID:
	default:
		return errors.New("registered resource does not support domain backup and restore")
	}
	cred, err := readWorldLedgerCredential(*credentialPath)
	if err != nil {
		return err
	}
	var result world.DomainBackupReceipt
	switch *id {
	case study.ShipmentResourceID:
		if operation == "backup" {
			result, err = world.BackupShipmentWorld(ctx, *state, *artifact, cred)
		} else {
			result, err = world.RestoreShipmentWorld(ctx, *state, *artifact, digest, cred)
		}
	case study.PurchaseResourceID:
		if operation == "backup" {
			result, err = world.BackupPurchaseWorld(ctx, *state, *artifact, cred)
		} else {
			result, err = world.RestorePurchaseWorld(ctx, *state, *artifact, digest, cred)
		}
	case study.MaintenanceResourceID:
		if operation == "backup" {
			result, err = world.BackupMaintenanceWorld(ctx, *state, *artifact, cred)
		} else {
			result, err = world.RestoreMaintenanceWorld(ctx, *state, *artifact, digest, cred)
		}
	case study.BookingResourceID:
		if operation == "backup" {
			result, err = world.BackupBookingWorld(ctx, *state, *artifact, cred)
		} else {
			result, err = world.RestoreBookingWorld(ctx, *state, *artifact, digest, cred)
		}
	case study.TrainingResourceID:
		if operation == "backup" {
			result, err = world.BackupTrainingWorld(ctx, *state, *artifact, cred)
		} else {
			result, err = world.RestoreTrainingWorld(ctx, *state, *artifact, digest, cred)
		}
	case study.PrintResourceID:
		if operation == "backup" {
			result, err = world.BackupPrintWorld(ctx, *state, *artifact, cred)
		} else {
			result, err = world.RestorePrintWorld(ctx, *state, *artifact, digest, cred)
		}
	}
	if result.Version == 0 {
		return err
	}
	return errors.Join(err, writeLedgerResult(stdout, result))
}
