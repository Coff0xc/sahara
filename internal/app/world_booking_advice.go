package app

import (
	"context"
	"io"

	"github.com/Coff0xc/sahara/internal/llm"
	"github.com/Coff0xc/sahara/internal/world"
)

const worldBookingAdviceUsage = "world booking advise --state-dir DIR --credential PRIVATE_JSON --goal SYNTHETIC_GOAL --endpoint LOOPBACK_URL --model MODEL [--timeout DURATION]"

func runWorldBookingAdvice(ctx context.Context, args []string, stdout io.Writer) error {
	return runWorldDomainAdvice(ctx, args, stdout, "world booking advise", worldBookingAdviceUsage, func(ctx context.Context, dir string, cred world.LedgerCredential, goal string, cfg llm.AdviceConfig) (any, error) {
		ledger, err := world.OpenBooking(ctx, dir)
		if err != nil {
			return nil, err
		}
		defer ledger.Close()
		return llm.ProposeBookingAction(ctx, ledger, cred, goal, cfg)
	})
}
