package app

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"flag"
	"io"

	"github.com/Coff0xc/sahara/internal/casework"
	"github.com/Coff0xc/sahara/internal/defensereview"
)

func runDefenseReview(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	const usage = "usage: sahara defense-review plan|audit|verify|queue|verify-regression|check"
	if len(args) == 0 {
		return errors.New(usage)
	}
	if args[0] == "queue" {
		return runReviewQueue(ctx, args[1:], stdout, stderr)
	}
	if args[0] == "check" {
		return runDefenseCheck(ctx, args[1:], stdout, stderr)
	}
	flags := flag.NewFlagSet("defense-review "+args[0], flag.ContinueOnError)
	flags.SetOutput(stderr)
	casePath := flags.String("case", "", "signed case bundle")
	casePublic := flags.String("case-public", "", "trusted site case key")
	var event, proposal, auditFile, auditKey string
	var veto bool
	switch args[0] {
	case "verify-regression":
		flags.StringVar(&proposal, "report", "", "site-signed defense regression report")
	case "plan":
		flags.StringVar(&event, "event", "", "retained anchor event")
	case "audit":
		flags.StringVar(&proposal, "proposal", "", "offline regression proposal")
		flags.StringVar(&auditKey, "audit-private", "", "separate auditor seed")
		flags.BoolVar(&veto, "veto", false, "record an independent reviewer veto")
	case "verify":
		flags.StringVar(&proposal, "proposal", "", "offline regression proposal")
		flags.StringVar(&auditFile, "audit", "", "signed independent decision")
		flags.StringVar(&auditKey, "audit-public", "", "separately trusted auditor public key")
	default:
		return errors.New(usage)
	}
	if err := flags.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 0 || *casePath == "" || *casePublic == "" {
		return errors.New("a signed case and its trusted public key are required")
	}
	bundle, err := readVerifiedCase(*casePath, *casePublic)
	if err != nil {
		return err
	}
	output := json.NewEncoder(stdout)
	if args[0] == "verify-regression" {
		var r defensereview.Regression
		if err := readDefenseInput(proposal, &r); err != nil {
			return err
		}
		key, err := casework.ReadKey(*casePublic, ed25519.PublicKeySize)
		if err != nil {
			return err
		}
		if err := r.Verify(ctx, bundle, ed25519.PublicKey(key)); err != nil {
			return err
		}
		return output.Encode(r.Summary)
	}
	if args[0] == "plan" {
		result, err := defensereview.Build(bundle, event)
		if err != nil {
			return err
		}
		return output.Encode(result)
	}
	if proposal == "" || auditKey == "" {
		return errors.New("a proposal and separate auditor key are required")
	}
	var plan defensereview.Proposal
	if err := readDefenseInput(proposal, &plan); err != nil {
		return err
	}
	if args[0] == "audit" {
		key, err := casework.ReadKey(auditKey, ed25519.SeedSize)
		if err != nil {
			return err
		}
		record, err := defensereview.MakeAudit(bundle, plan, ed25519.NewKeyFromSeed(key), veto)
		if err != nil {
			return err
		}
		return output.Encode(record)
	}
	if auditFile == "" {
		return errors.New("a signed independent audit is required")
	}
	var record defensereview.Audit
	if err := readDefenseInput(auditFile, &record); err != nil {
		return err
	}
	key, err := casework.ReadKey(auditKey, ed25519.PublicKeySize)
	if err != nil {
		return err
	}
	if err := defensereview.VerifyAudit(bundle, plan, record, ed25519.PublicKey(key)); err != nil {
		return err
	}
	return output.Encode(record)
}
