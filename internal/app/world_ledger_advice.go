package app

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"time"

	"github.com/Coff0xc/sahara/internal/llm"
	"github.com/Coff0xc/sahara/internal/world"
)

const worldLedgerAdviceUsage = "world ledger advise --state-dir DIR --credential PRIVATE_JSON --goal SYNTHETIC_GOAL --endpoint LOOPBACK_URL --model MODEL [--timeout DURATION]"

func runWorldLedgerAdvice(ctx context.Context, args []string, stdout io.Writer) error {
	return runWorldDomainAdvice(ctx, args, stdout, "world ledger advise", worldLedgerAdviceUsage, func(ctx context.Context, dir string, cred world.LedgerCredential, goal string, cfg llm.AdviceConfig) (any, error) {
		ledger, err := world.OpenLedger(ctx, dir)
		if err != nil {
			return nil, err
		}
		defer ledger.Close()
		return llm.ProposePurchaseAction(ctx, ledger, cred, goal, cfg)
	})
}

func runWorldDomainAdvice(ctx context.Context, args []string, stdout io.Writer, name, usage string,
	propose func(context.Context, string, world.LedgerCredential, string, llm.AdviceConfig) (any, error)) error {
	flags := flag.NewFlagSet(name, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	dir := flags.String("state-dir", "", "private local synthetic world directory")
	credentialPath := flags.String("credential", "", "private actor credential document")
	goal := flags.String("goal", "", "ordinary synthetic business objective without real data or identifiers")
	endpoint := flags.String("endpoint", "", "explicit loopback model endpoint")
	model := flags.String("model", "", "local model alias")
	timeout := flags.Duration("timeout", 5*time.Second, "model call timeout")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			_, err = fmt.Fprintln(stdout, usage)
			return err
		}
		return errors.New(usage)
	}
	if flags.NArg() != 0 || *dir == "" || *credentialPath == "" || *goal == "" || *endpoint == "" || *model == "" {
		return errors.New(usage)
	}
	credential, err := readWorldLedgerCredential(*credentialPath)
	if err != nil {
		return err
	}
	result, err := propose(ctx, *dir, credential, *goal,
		llm.AdviceConfig{Endpoint: *endpoint, Model: *model, Timeout: *timeout})
	if err != nil {
		return err
	}
	return writeLedgerResult(stdout, result)
}
