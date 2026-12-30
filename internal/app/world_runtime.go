package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/storage"
	"github.com/Coff0xc/sahara/internal/study"
	"github.com/Coff0xc/sahara/internal/world"
	"github.com/Coff0xc/sahara/internal/worldruntime"
)

const worldRuntimeUsage = "world resource runtime init|preview|apply|status|history|run --root PRIVATE_DIR (preview/apply --plan FILE; apply --sha256 DIGEST)"

func localRuntimeExecutableSHA() (string, error) {
	path, err := os.Executable()
	if err != nil || !localSelfTestVolume(path) {
		return "", errors.New("runtime requires a local executable")
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() < 1 || info.Size() > 256<<20 {
		return "", errors.New("invalid local runtime executable")
	}
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return "", errors.New("local runtime executable changed on open")
	}
	hash := sha256.New()
	size, err := io.Copy(hash, io.LimitReader(file, (256<<20)+1))
	if err != nil || size != info.Size() {
		return "", errors.New("local runtime executable changed during verification")
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

func localRuntimeRegistry() (worldruntime.Registry, error) {
	sha, err := localRuntimeExecutableSHA()
	if err != nil {
		return worldruntime.Registry{}, err
	}
	catalog := study.LocalBusinessResources()
	resources := make(map[string]bool, len(catalog.Resources))
	for _, resource := range catalog.Resources {
		resources[resource.ID] = true
	}
	return worldruntime.Registry{CatalogSHA256: catalog.SHA256, ExecutableSHA256: sha, Resources: resources, Open: openLocalRuntimeApplication}, nil
}

type runtimeLedger[S, E any] interface {
	Snapshot(context.Context, world.LedgerCredential) (S, error)
	Verify(context.Context, world.LedgerCredential) (world.LedgerVerification, error)
	History(context.Context, world.LedgerCredential, int64, int) ([]E, error)
	Close() error
}

func runtimeApplication[S, E any](ledger runtimeLedger[S, E], listen func(string) (*world.LedgerHTTPServer, error), auditor func(S, string) bool) worldruntime.Application {
	return worldruntime.Application{Close: ledger.Close, Listen: listen, VerifyAuditor: func(ctx context.Context, credential world.LedgerCredential) (world.LedgerVerification, error) {
		state, err := ledger.Snapshot(ctx, credential)
		if err != nil || !auditor(state, credential.Actor) {
			return world.LedgerVerification{}, world.ErrLedgerPermission
		}
		return ledger.Verify(ctx, credential)
	}, VerifyPrefix: func(ctx context.Context, credential world.LedgerCredential, previous world.LedgerVerification) error {
		events, err := ledger.History(ctx, credential, max(0, previous.Revision-1), 1)
		if err != nil {
			return err
		}
		raw, err := json.Marshal(events)
		if err != nil {
			return err
		}
		return worldruntime.VerifyHistoryPrefix(previous, raw)
	}}
}

func ledgerAuditor(actors []world.LedgerActor, id string) bool {
	return slices.ContainsFunc(actors, func(actor world.LedgerActor) bool {
		return actor.ID == id && actor.Active && actor.Role == world.LedgerAuditor
	})
}

func openLocalRuntimeApplication(ctx context.Context, resource, directory string) (worldruntime.Application, error) {
	switch resource {
	case study.ShipmentResourceID:
		return worldruntime.OpenShipmentApplication(ctx, directory)
	case study.PurchaseResourceID:
		ledger, err := world.OpenLedger(ctx, directory)
		if err != nil {
			return worldruntime.Application{}, err
		}
		return runtimeApplication(ledger, func(bind string) (*world.LedgerHTTPServer, error) { return world.ListenLedgerHTTP(ledger, bind) }, func(state world.LedgerState, id string) bool {
			return ledgerAuditor(state.Actors, id)
		}), nil
	case study.MaintenanceResourceID:
		ledger, err := world.OpenMaintenance(ctx, directory)
		if err != nil {
			return worldruntime.Application{}, err
		}
		return runtimeApplication(ledger, func(bind string) (*world.LedgerHTTPServer, error) { return world.ListenMaintenanceHTTP(ledger, bind) }, func(state world.MaintenanceState, id string) bool {
			return slices.ContainsFunc(state.Actors, func(actor world.MaintenanceActor) bool {
				return actor.ID == id && actor.Active && actor.Role == world.LedgerAuditor
			})
		}), nil
	case study.BookingResourceID:
		ledger, err := world.OpenBooking(ctx, directory)
		if err != nil {
			return worldruntime.Application{}, err
		}
		return runtimeApplication(ledger, func(bind string) (*world.LedgerHTTPServer, error) { return world.ListenBookingHTTP(ledger, bind) }, func(state world.BookingState, id string) bool {
			return slices.ContainsFunc(state.Actors, func(actor world.BookingActor) bool {
				return actor.ID == id && actor.Active && actor.Role == world.LedgerAuditor
			})
		}), nil
	case study.TrainingResourceID:
		ledger, err := world.OpenTraining(ctx, directory)
		if err != nil {
			return worldruntime.Application{}, err
		}
		return runtimeApplication(ledger, func(bind string) (*world.LedgerHTTPServer, error) { return world.ListenTrainingHTTP(ledger, bind) }, func(state world.TrainingState, id string) bool {
			return ledgerAuditor(state.Actors, id)
		}), nil
	case study.PrintResourceID:
		ledger, err := world.OpenPrint(ctx, directory)
		if err != nil {
			return worldruntime.Application{}, err
		}
		return runtimeApplication(ledger, func(bind string) (*world.LedgerHTTPServer, error) { return world.ListenPrintHTTP(ledger, bind) }, func(state world.PrintState, id string) bool {
			return ledgerAuditor(state.Actors, id)
		}), nil
	default:
		return worldruntime.Application{}, errors.New("local resource has no runtime adapter")
	}
}

func runtimeControllerHeld(root string, epoch int64) (bool, error) {
	if epoch < 1 {
		return false, nil
	}
	for _, name := range []string{worldruntime.LockName, worldruntime.EpochLockName(epoch)} {
		held, err := runtimeLockHeld(filepath.Join(root, name))
		if err != nil || !held {
			return false, err
		}
	}
	return true, nil
}

func runtimeLockHeld(path string) (bool, error) {
	info, err := privatefile.StatRegular(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	} else if err != nil {
		return false, errors.New("runtime controller epoch marker is not private")
	}
	file, err := storage.OpenPrivate(path)
	if err != nil {
		return false, errors.New("runtime controller marker is not private")
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return false, errors.New("runtime controller marker identity changed")
	}
	if err := lockSiteFile(file, false); err != nil {
		if lockConflict(err) {
			return true, nil
		}
		return false, errors.New("runtime controller lock could not be inspected")
	}
	unlockSiteFile(file)
	return false, nil
}

func runWorldRuntime(ctx context.Context, args []string, stdout io.Writer) error {
	if len(args) == 0 {
		return errors.New(worldRuntimeUsage)
	}
	cmd := args[0]
	flags := flag.NewFlagSet("world resource runtime "+cmd, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	rootPath := flags.String("root", "", "absolute private runtime root")
	var planPath, approved string
	var after int64
	var limit int
	switch cmd {
	case "preview", "apply":
		flags.StringVar(&planPath, "plan", "", "normal synthetic application plan")
		if cmd == "apply" {
			flags.StringVar(&approved, "sha256", "", "independently approved plan digest")
		}
	case "history":
		flags.Int64Var(&after, "after", 0, "last observed event sequence")
		flags.IntVar(&limit, "limit", 100, "maximum observed events")
	case "init", "status", "run":
	default:
		return errors.New(worldRuntimeUsage)
	}
	if err := flags.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			_, err = fmt.Fprintln(stdout, worldRuntimeUsage)
			return err
		}
		return errors.New(worldRuntimeUsage)
	}
	if flags.NArg() != 0 || !filepath.IsAbs(*rootPath) || !localSelfTestVolume(*rootPath) || cmd == "apply" && (approved == "" || planPath == "") || cmd == "preview" && planPath == "" {
		return errors.New(worldRuntimeUsage)
	}
	root := filepath.Clean(*rootPath)
	output := json.NewEncoder(stdout)
	output.SetIndent("", "  ")
	if cmd == "init" {
		if err := worldruntime.Init(ctx, root); err != nil {
			return err
		}
		return output.Encode(map[string]any{"version": 1, "initialized": true})
	}
	store, err := worldruntime.Open(ctx, root)
	if err != nil {
		return err
	}
	defer store.Close()
	switch cmd {
	case "status":
		status, err := store.Status(ctx)
		if err != nil {
			return err
		}
		held, err := runtimeControllerHeld(root, status.Epoch)
		if err != nil {
			return err
		}
		if epoch, err := store.ControllerEpoch(ctx); err != nil {
			return err
		} else if epoch != status.Epoch {
			held = false
		}
		return output.Encode(worldruntime.Describe(status, held, time.Now()))
	case "history":
		history, err := store.History(ctx, after, limit)
		if err != nil {
			return err
		}
		return output.Encode(history)
	case "preview", "apply":
		registry, err := localRuntimeRegistry()
		if err != nil {
			return err
		}
		raw, err := readLedgerBytes(planPath, worldruntime.MaxPlanBytes, false)
		if err != nil {
			return err
		}
		plan, err := worldruntime.DecodePlan(raw)
		if err != nil {
			return err
		}
		initial, err := worldruntime.Prepare(plan)
		if err != nil || cmd == "apply" && initial.SHA256 != approved {
			return errors.New("runtime plan does not match the independently approved digest")
		}
		current, err := store.CurrentPlan(ctx)
		if err != nil {
			return err
		}
		if current != nil && !(plan.Generation == current.Plan.Generation+1 || plan.Generation == current.Plan.Generation && initial.SHA256 == current.SHA256) || current == nil && plan.Generation != 1 {
			return worldruntime.ErrPlanConflict
		}
		prepared, err := registry.Review(ctx, root, plan, time.Now())
		if err != nil {
			return err
		}
		if cmd == "preview" {
			return output.Encode(prepared)
		}
		applied, err := store.Apply(ctx, prepared, approved, time.Now())
		if err != nil {
			return err
		}
		return output.Encode(map[string]any{"applied": applied, "generation": prepared.Plan.Generation, "sha256": prepared.SHA256})
	case "run":
		registry, err := localRuntimeRegistry()
		if err != nil {
			return err
		}
		file, err := storage.OpenPrivate(filepath.Join(root, worldruntime.LockName))
		if err != nil {
			return err
		}
		defer file.Close()
		if err := lockSiteFile(file, true); err != nil {
			return errors.New("local resource runtime already has a controller or its lock is unavailable")
		}
		defer unlockSiteFile(file)
		held, err := file.Stat()
		if err != nil {
			return err
		}
		epoch, err := store.BeginEpoch(ctx)
		if err != nil {
			return err
		}
		epochPath := filepath.Join(root, worldruntime.EpochLockName(epoch))
		if err := privatefile.WriteExclusive(epochPath, []byte("sahara-local-runtime-epoch-v1\n")); err != nil {
			return errors.New("runtime controller epoch marker could not be created")
		}
		epochFile, err := storage.OpenPrivate(epochPath)
		if err != nil {
			return err
		}
		defer epochFile.Close()
		if err := lockSiteFile(epochFile, true); err != nil {
			return errors.New("runtime controller epoch lock unavailable")
		}
		defer unlockSiteFile(epochFile)
		epochHeld, err := epochFile.Stat()
		if err != nil {
			return err
		}
		return (worldruntime.Supervisor{Root: root, Store: store, Registry: registry, Epoch: epoch, CheckOwnership: func() error {
			current, err := privatefile.StatRegular(filepath.Join(root, worldruntime.LockName))
			if err != nil || !os.SameFile(held, current) {
				return worldruntime.ErrControllerFenced
			}
			currentEpoch, err := privatefile.StatRegular(epochPath)
			if err != nil || !os.SameFile(epochHeld, currentEpoch) {
				return worldruntime.ErrControllerFenced
			}
			return nil
		}}).Run(ctx)
	default:
		return errors.New(worldRuntimeUsage)
	}
}
