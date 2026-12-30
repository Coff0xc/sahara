package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"os"

	"github.com/Coff0xc/sahara/internal/scenario"
	"github.com/Coff0xc/sahara/internal/world"
)

func runWorld(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return errors.New("world requires preview, import, diff, ledger, maintenance, booking, training, print, shipment, or resource")
	}
	switch args[0] {
	case "preview", "import":
		return reviewWorldInput(args, stdout, stderr)
	case "diff":
		return diffWorldInputs(args[1:], stdout, stderr)
	case "ledger":
		return runWorldLedger(ctx, args[1:], stdout, stderr)
	case "maintenance":
		return runWorldMaintenance(ctx, args[1:], stdout, stderr)
	case "booking":
		return runWorldBooking(ctx, args[1:], stdout, stderr)
	case "training":
		return runWorldTraining(ctx, args[1:], stdout, stderr)
	case "print":
		return runWorldPrint(ctx, args[1:], stdout, stderr)
	case "shipment":
		return runWorldShipment(ctx, args[1:], stdout, stderr)
	case "resource":
		return runWorldResource(ctx, args[1:], stdout)
	default:
		return errors.New("world requires preview, import, diff, ledger, maintenance, booking, training, print, shipment, or resource")
	}
}

func reviewWorldInput(args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("world "+args[0], flag.ContinueOnError)
	flags.SetOutput(stderr)
	site := flags.String("site", "", "expected enterprise site")
	basePath := flags.String("spec", "", "previous compiled enterprise scenario specification")
	inputPath := flags.String("input", "", "sanitized asset relationship inventory")
	isImport := args[0] == "import"
	var approval string
	if isImport {
		flags.StringVar(&approval, "approve-sha256", "", "exact digest approved from world preview")
	}
	if err := flags.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 0 || *site == "" || *basePath == "" || *inputPath == "" ||
		isImport && !scenario.ValidTokenHash(approval) {
		return errors.New("world preview and import require --site, --spec, and --input; import also requires --approve-sha256")
	}
	base, err := readScenarioSpec(*basePath)
	if err != nil {
		return err
	}
	input, err := readWorldInput(*inputPath)
	if err != nil {
		return err
	}
	next, frozen, err := scenario.PrepareInventory(base, input, *site)
	if err != nil {
		return err
	}
	rawSpec, err := json.MarshalIndent(next, "", "  ")
	if err != nil {
		return err
	}
	if len(rawSpec)+1 > scenario.MaxSpecBytes {
		return errors.New("compiled spec and inventory exceed the scenario file limit")
	}
	if isImport {
		if frozen.SHA256 != approval {
			return errors.New("inventory no longer matches the approved preview")
		}
		_, err = stdout.Write(append(rawSpec, '\n'))
		return err
	}
	changes, err := scenario.CompareInventories(base, next, *site)
	if err != nil {
		return err
	}
	response := struct {
		Approval world.Frozen `json:"approval"`
		Diff     world.Diff   `json:"diff"`
	}{frozen, changes}
	encoder := json.NewEncoder(stdout)
	encoder.SetIndent("", "  ")
	return encoder.Encode(response)
}

func diffWorldInputs(args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("world diff", flag.ContinueOnError)
	flags.SetOutput(stderr)
	site := flags.String("site", "", "expected enterprise site")
	beforePath := flags.String("before", "", "previous enterprise scenario spec")
	afterPath := flags.String("after", "", "successive enterprise scenario spec")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 0 || *site == "" || *beforePath == "" || *afterPath == "" {
		return errors.New("world diff requires --site, --before, and --after")
	}
	before, err := readScenarioSpec(*beforePath)
	if err != nil {
		return err
	}
	after, err := readScenarioSpec(*afterPath)
	if err != nil {
		return err
	}
	diff, err := scenario.CompareInventories(before, after, *site)
	if err != nil {
		return err
	}
	encoder := json.NewEncoder(stdout)
	encoder.SetIndent("", "  ")
	return encoder.Encode(diff)
}

func readWorldInput(filename string) (world.Input, error) {
	var input world.Input
	const maxBytes = 64 << 10
	info, err := os.Stat(filename)
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxBytes {
		return input, errors.New("inventory input must be a bounded regular file")
	}
	file, err := os.Open(filename)
	if err != nil {
		return input, err
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, maxBytes+1))
	if err != nil || len(raw) > maxBytes {
		return input, errors.New("inventory input is unreadable or oversized")
	}
	if err := scenario.CheckJSON(raw); err != nil {
		return input, err
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&input); err != nil {
		return input, errors.New("inventory input does not match the sanitized schema")
	}
	return input, nil
}
