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
	replay := flags.Bool("replay", false, "restore and verify the scoped read in an approved replay guest")
	var config, approval string
	if name == "request-case" {
		flags.StringVar(&config, "config", "/etc/sahara-hivm/pool.json", "root-owned pool configuration")
		flags.StringVar(&approval, "approve-sha256", "", "reviewed handoff digest")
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
	prepare := hivm.PrepareCaseHandoff
	if *replay {
		prepare = hivm.PrepareCaseReplay
	}
	plan, err := prepare(bundle, *site, *event, *seconds)
	if err != nil {
		return err
	}
	output := json.NewEncoder(stdout)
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
