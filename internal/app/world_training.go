package app

import (
	"context"
	"errors"
	"io"

	"github.com/Coff0xc/sahara/internal/world"
)

const worldTrainingUsage = "world training init|apply|preview|snapshot|history|verify|serve requires --state-dir; init also requires --spec and --tokens; serve requires --bind; other commands require --credential; apply and preview require --command"

func runWorldTraining(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return errors.New(worldTrainingUsage)
	}
	cmd := args[0]
	if cmd == "serve" {
		return serveWorldDomain(ctx, args[1:], stdout, stderr, "world training", "local_synthetic_training", func(ctx context.Context, dir, bind string) (*world.LedgerHTTPServer, func() error, error) {
			ledger, err := world.OpenTraining(ctx, dir)
			if err != nil {
				return nil, nil, err
			}
			server, err := world.ListenTrainingHTTP(ledger, bind)
			if err != nil {
				_ = ledger.Close()
				return nil, nil, err
			}
			return server, ledger.Close, nil
		})
	}
	options, help, err := parseWorldLedgerOptions("world training", worldTrainingUsage, cmd, args[1:], stderr)
	if err != nil || help {
		return err
	}
	if cmd == "init" {
		return initializeWorldTraining(ctx, options, stdout)
	}
	credential, err := readWorldLedgerCredential(options.credentialPath)
	if err != nil {
		return err
	}
	ledger, err := world.OpenTraining(ctx, options.dir)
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
		command, err := world.DecodeTrainingCommand(raw)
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
	case "verify":
		result, err = ledger.Verify(ctx, credential)
	}
	if err != nil {
		return err
	}
	return writeLedgerResult(stdout, result)
}

func initializeWorldTraining(ctx context.Context, options worldLedgerOptions, stdout io.Writer) error {
	raw, err := readLedgerBytes(options.specPath, 64<<10, false)
	if err != nil {
		return err
	}
	spec, err := world.DecodeTrainingSpec(raw)
	if err != nil {
		return err
	}
	tokens, err := readLedgerDocument[map[string]string](options.tokensPath, 32<<10, true)
	if err != nil {
		return err
	}
	ledger, err := world.CreateTraining(ctx, options.dir, spec, tokens)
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
	return errors.New("training ledger missing local administrator")
}
