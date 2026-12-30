package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"os"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/scenario"
	"github.com/Coff0xc/sahara/internal/world"
)

const worldLedgerUsage = "world ledger init|apply|preview|snapshot|history|verify|advise|serve requires --state-dir; init also requires --spec and --tokens; serve requires --bind; other commands require --credential; apply and preview require --command"

func runWorldLedger(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return errors.New(worldLedgerUsage)
	}
	cmd := args[0]
	if cmd == "advise" {
		return runWorldLedgerAdvice(ctx, args[1:], stdout)
	}
	if cmd == "serve" {
		return runWorldLedgerServe(ctx, args[1:], stdout, stderr)
	}
	options, help, err := parseWorldLedgerOptions("world ledger", worldLedgerUsage, cmd, args[1:], stderr)
	if err != nil || help {
		return err
	}
	if cmd == "init" {
		return initializeWorldLedger(ctx, options.dir, options.specPath, options.tokensPath, stdout)
	}
	credential, err := readWorldLedgerCredential(options.credentialPath)
	if err != nil {
		return err
	}
	ledger, err := world.OpenLedger(ctx, options.dir)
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
		command, err := world.DecodeLedgerCommand(raw)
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

type worldLedgerOptions struct {
	dir, specPath, tokensPath, credentialPath, commandPath string
	after, revision                                        int64
	limit                                                  int
}

func parseWorldLedgerOptions(name, usage, cmd string, args []string, stderr io.Writer) (worldLedgerOptions, bool, error) {
	var options worldLedgerOptions
	flags := flag.NewFlagSet(name+" "+cmd, flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.StringVar(&options.dir, "state-dir", "", "private local synthetic world's state directory")
	if cmd == "init" {
		flags.StringVar(&options.specPath, "spec", "", "synthetic ledger genesis specification")
		flags.StringVar(&options.tokensPath, "tokens", "", "private map of local synthetic actors to independently generated tokens")
	} else {
		flags.StringVar(&options.credentialPath, "credential", "", "private local synthetic actor credential file")
		switch cmd {
		case "apply", "preview":
			flags.StringVar(&options.commandPath, "command", "", "typed synthetic business command")
		case "history":
			flags.Int64Var(&options.after, "after", 0, "exclusive event sequence cursor")
			flags.IntVar(&options.limit, "limit", 100, "maximum returned events (1–256)")
		case "replay":
			if name != "world shipment" {
				return options, false, errors.New(usage)
			}
			flags.Int64Var(&options.revision, "revision", -1, "committed revision to reconstruct (0 for genesis)")
		case "snapshot", "verify":
		default:
			return options, false, errors.New(usage)
		}
	}
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return options, true, nil
		}
		return options, false, err
	}
	if flags.NArg() != 0 || options.dir == "" || cmd == "replay" && options.revision < 0 || cmd == "init" && (options.specPath == "" || options.tokensPath == "") ||
		cmd != "init" && options.credentialPath == "" || (cmd == "apply" || cmd == "preview") && options.commandPath == "" {
		return options, false, errors.New(usage)
	}
	return options, false, nil
}

func initializeWorldLedger(ctx context.Context, dir, specPath, tokensPath string, stdout io.Writer) error {
	spec, err := readLedgerDocument[world.LedgerSpec](specPath, 64<<10, false)
	if err != nil {
		return err
	}
	tokens, err := readLedgerDocument[map[string]string](tokensPath, 32<<10, true)
	if err != nil {
		return err
	}
	ledger, err := world.CreateLedger(ctx, dir, spec, tokens)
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
	return errors.New("initialized ledger missing local administrator")
}

func writeLedgerResult(out io.Writer, result any) error {
	encoder := json.NewEncoder(out)
	encoder.SetIndent("", "  ")
	return encoder.Encode(result)
}

func readWorldLedgerCredential(path string) (world.LedgerCredential, error) {
	raw, err := readLedgerBytes(path, 1024, true)
	if err != nil {
		return world.LedgerCredential{}, err
	}
	return world.DecodeLedgerCredential(raw)
}

func readLedgerDocument[T any](path string, maxBytes int64, private bool) (T, error) {
	var value T
	raw, err := readLedgerBytes(path, maxBytes, private)
	if err != nil {
		return value, err
	}
	if err := scenario.CheckJSON(raw); err != nil {
		return value, errors.New("ledger input is invalid JSON")
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&value); err != nil {
		return value, errors.New("ledger input does not match its typed schema")
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return value, errors.New("ledger input must have exactly one JSON document")
	}
	return value, nil
}

func readLedgerBytes(path string, maxBytes int64, private bool) ([]byte, error) {
	var info os.FileInfo
	var err error
	if private {
		info, err = privatefile.StatRegular(path)
	} else {
		info, err = os.Stat(path)
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > maxBytes {
		return nil, errors.New("ledger input must be a bounded regular file with private access for credentials")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil || int64(len(raw)) > maxBytes {
		return nil, errors.New("ledger input is unreadable or oversized")
	}
	return raw, nil
}
