package main

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"os"
	"os/signal"

	"github.com/Coff0xc/sahara/internal/casework"
	"github.com/Coff0xc/sahara/internal/hivm"
)

func poolCase(name string, args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("pool "+name, flag.ContinueOnError)
	flags.SetOutput(stderr)
	path := flags.String("case", "", "signed case export")
	keyPath := flags.String("public", "", "trusted case public key")
	event := flags.String("event", "", "primary case event, defaults to the anchor")
	site := flags.String("site", "", "expected site identifier")
	seconds := flags.Int("seconds", 30, "maximum requested lifetime")
	offline := name == "preflight-case" || name == "verify-case"
	replay := flags.Bool("replay", offline, "restore and verify the scoped read in an approved replay guest")
	var config, approval string
	var ledgerPath, ledgerDigest, manifestDigest, leaseID string
	if name == "request-case" {
		flags.StringVar(&config, "config", "/etc/sahara-hivm/pool.json", "root-owned pool configuration")
		flags.StringVar(&approval, "approve-sha256", "", "reviewed handoff digest")
	}
	if offline {
		flags.StringVar(&config, "config", "", "local copy of reviewed pool configuration")
	}
	if name == "verify-case" {
		flags.StringVar(&ledgerPath, "ledger", "", "local copy of the drained pool ledger")
		flags.StringVar(&approval, "approve-sha256", "", "independently approved handoff digest")
		flags.StringVar(&manifestDigest, "manifest-sha256", "", "independently approved preflight manifest digest")
		flags.StringVar(&ledgerDigest, "ledger-sha256", "", "independently retained ledger file digest")
		flags.StringVar(&leaseID, "lease", "", "recorded lease identifier")
	}
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 0 || *path == "" || *keyPath == "" || *site == "" {
		return errors.New("case handoff requires -case, -public and -site")
	}
	if offline && (config == "" || !*replay) {
		return errors.New("offline case verification requires -config and a scoped replay")
	}
	if name == "verify-case" && (ledgerPath == "" || approval == "" || manifestDigest == "" || ledgerDigest == "" || leaseID == "") {
		return errors.New("verify-case requires -ledger, -approve-sha256, -manifest-sha256, -ledger-sha256 and -lease")
	}
	key, err := casework.ReadKey(*keyPath, ed25519.PublicKeySize)
	if err != nil {
		return err
	}
	file, err := os.Open(*path)
	if err != nil {
		return err
	}
	defer file.Close()
	bundle, err := casework.Verify(file, ed25519.PublicKey(key))
	if err != nil {
		return err
	}
	output := json.NewEncoder(stdout)
	if offline {
		cfg, err := hivm.LoadPoolConfigForReview(config)
		if err != nil {
			return err
		}
		if name == "preflight-case" {
			result, err := hivm.PrepareCasePreflight(bundle, cfg, *site, *event, *seconds)
			if err != nil {
				return err
			}
			return output.Encode(result)
		}
		ledger, err := os.Open(ledgerPath)
		if err != nil {
			return err
		}
		defer ledger.Close()
		result, err := hivm.VerifyCaseAcceptance(bundle, cfg, hivm.CaseAcceptanceOptions{
			Site: *site, Event: *event, Seconds: *seconds, ApprovedHandoffSHA256: approval,
			ManifestSHA256: manifestDigest, LedgerSHA256: ledgerDigest, LeaseID: leaseID,
		}, ledger)
		if err != nil {
			return err
		}
		return output.Encode(result)
	}
	prepare := hivm.PrepareCaseHandoff
	if *replay {
		prepare = hivm.PrepareCaseReplay
	}
	plan, err := prepare(bundle, *site, *event, *seconds)
	if err != nil {
		return err
	}
	if name == "preview-case" {
		return output.Encode(plan)
	}
	if approval != plan.Request.BeforeSHA256 {
		return errors.New("handoff digest differs from the approved preview")
	}
	cfg, err := hivm.LoadPoolConfig(config)
	if err != nil {
		return err
	}
	if cfg.Site != plan.Site {
		return errors.New("case handoff and pool configuration belong to different sites")
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	result, err := hivm.RunPool(ctx, cfg, hivm.PoolCommand{Name: "request", Request: plan.Request})
	if err != nil {
		return err
	}
	decision, ok := result.(hivm.PoolDecision)
	if !ok {
		return errors.New("pool returned an unexpected case decision")
	}
	return output.Encode(hivm.CasePoolDecision{Handoff: plan, Decision: decision})
}
