package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"os"
	"os/signal"

	"github.com/Coff0xc/sahara/internal/study"
)

func runPurchaseLive(flags *flag.FlagSet, args []string, out *json.Encoder) error {
	return runLocalBusinessStudy(flags, args, out, "purchase")
}

func runMaintenanceLive(flags *flag.FlagSet, args []string, out *json.Encoder) error {
	return runLocalBusinessStudy(flags, args, out, "maintenance")
}

func runBookingLive(flags *flag.FlagSet, args []string, out *json.Encoder) error {
	return runLocalBusinessStudy(flags, args, out, "booking")
}

func runTrainingLive(flags *flag.FlagSet, args []string, out *json.Encoder) error {
	return runLocalBusinessStudy(flags, args, out, "training")
}

func runPrintLive(flags *flag.FlagSet, args []string, out *json.Encoder) error {
	return runLocalBusinessStudy(flags, args, out, "print")
}

func runLocalBusinessStudy(flags *flag.FlagSet, args []string, out *json.Encoder, domain string) error {
	executable := flags.String("sahara", "", "absolute path to approved local Sahara executable")
	digest := flags.String("sha256", "", "independently pinned lowercase SHA-256 of the executable")
	if err := parseFlags(flags, args); err != nil {
		return err
	}
	if *executable == "" || *digest == "" {
		return errors.New("live business study requires --sahara and --sha256")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	switch domain {
	case "maintenance":
		report, err := study.RunMaintenanceLive(ctx, *executable, *digest)
		return errors.Join(err, out.Encode(report))
	case "booking":
		report, err := study.RunBookingLive(ctx, *executable, *digest)
		return errors.Join(err, out.Encode(report))
	case "training":
		report, err := study.RunTrainingLive(ctx, *executable, *digest)
		return errors.Join(err, out.Encode(report))
	case "print":
		report, err := study.RunPrintLive(ctx, *executable, *digest)
		return errors.Join(err, out.Encode(report))
	case "purchase":
		report, err := study.RunPurchaseLive(ctx, *executable, *digest)
		return errors.Join(err, out.Encode(report))
	default:
		return errors.New("unknown local business study")
	}
}
