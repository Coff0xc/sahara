package app

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/Coff0xc/sahara/internal/world"
)

const worldShipmentUsage = `sahara world shipment example --dir NEW_LOCAL_DIR
sahara world shipment init --state-dir DIR --spec FILE --tokens PRIVATE_JSON
sahara world shipment preview|apply --state-dir DIR --credential PRIVATE_JSON --command FILE
sahara world shipment snapshot|history|verify --state-dir DIR --credential PRIVATE_JSON
sahara world shipment replay --state-dir DIR --credential PRIVATE_JSON --revision N
sahara world shipment serve --state-dir DIR --bind 127.0.0.1:0

The example creates a private local world without starting a listener.
Use its state directory and the credential and command files in apply_in_order.
Preview and apply request, reserve, dispatch, receive and settle in that order.
With auditor.json, inspect snapshot and history or replay revision 2 for reserved stock.
Revision 0 is the initial state. Replay never changes the current revision.`

func runWorldShipment(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return errors.New(worldShipmentUsage)
	}
	cmd := args[0]
	if len(args) == 1 && (cmd == "--help" || cmd == "-h") {
		_, err := fmt.Fprintln(stdout, worldShipmentUsage)
		return err
	}
	if cmd == "example" {
		return createShipmentExample(ctx, args[1:], stdout, stderr)
	}
	if cmd == "serve" {
		return serveWorldDomain(ctx, args[1:], stdout, stderr, "world shipment", "local_synthetic_shipment", func(ctx context.Context, dir, bind string) (*world.LedgerHTTPServer, func() error, error) {
			ledger, err := world.OpenShipment(ctx, dir)
			if err != nil {
				return nil, nil, err
			}
			server, err := world.ListenShipmentHTTP(ledger, bind)
			if err != nil {
				_ = ledger.Close()
				return nil, nil, err
			}
			return server, ledger.Close, nil
		})
	}
	options, help, err := parseWorldLedgerOptions("world shipment", worldShipmentUsage, cmd, args[1:], stderr)
	if err != nil || help {
		return err
	}
	if cmd == "init" {
		return initializeWorldShipment(ctx, options, stdout)
	}
	credential, err := readWorldLedgerCredential(options.credentialPath)
	if err != nil {
		return err
	}
	ledger, err := world.OpenShipment(ctx, options.dir)
	if err != nil {
		return err
	}
	defer ledger.Close()
	var result any
	switch cmd {
	case "apply", "preview":
		raw, err := readLedgerBytes(options.commandPath, world.MaxLedgerCommandBytes, false)
		if err != nil {
			return err
		}
		command, err := world.DecodeShipmentCommand(raw)
		if err != nil {
			return err
		}
		if cmd == "preview" {
			result, err = ledger.Preview(ctx, credential, command)
		} else {
			result, err = ledger.Apply(ctx, credential, command)
		}
		if err != nil {
			return err
		}
	case "snapshot":
		result, err = ledger.Snapshot(ctx, credential)
	case "history":
		result, err = ledger.History(ctx, credential, options.after, options.limit)
	case "replay":
		result, err = ledger.Replay(ctx, credential, options.revision)
	case "verify":
		result, err = ledger.Verify(ctx, credential)
	}
	if err != nil {
		return err
	}
	return writeLedgerResult(stdout, result)
}

func initializeWorldShipment(ctx context.Context, options worldLedgerOptions, stdout io.Writer) error {
	raw, err := readLedgerBytes(options.specPath, 64<<10, false)
	if err != nil {
		return err
	}
	spec, err := world.DecodeShipmentSpec(raw)
	if err != nil {
		return err
	}
	tokens, err := readLedgerDocument[map[string]string](options.tokensPath, 32<<10, true)
	if err != nil {
		return err
	}
	ledger, err := world.CreateShipment(ctx, options.dir, spec, tokens)
	if err != nil {
		return err
	}
	defer ledger.Close()
	for _, actor := range spec.Actors {
		if actor.Role == world.LedgerAdmin {
			result, err := ledger.Verify(ctx, world.LedgerCredential{Actor: actor.ID, Token: tokens[actor.ID]})
			if err != nil {
				return err
			}
			return writeLedgerResult(stdout, result)
		}
	}
	return errors.New("shipment ledger missing local administrator")
}
